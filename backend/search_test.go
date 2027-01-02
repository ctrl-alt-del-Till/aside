package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestEditDistance(t *testing.T) {
	cases := []struct {
		a, b string
		max  int
		want int
	}{
		{"beatles", "beatles", 1, 0},
		{"beatels", "beatles", 1, 1}, // Vertauschung zählt einfach
		{"abey", "abbey", 1, 1},
		{"metalica", "metallica", 2, 1},
		{"kitten", "sitting", 2, 3}, // mehr als max: max+1
		{"abc", "abcdef", 1, 2},
		{"müller", "mueller", 2, 2},
	}
	for _, c := range cases {
		got := editDistance(c.a, c.b, c.max)
		if got > c.max {
			got = c.max + 1
		}
		if got != min(c.want, c.max+1) {
			t.Errorf("editDistance(%q, %q, %d) = %d, erwartet %d", c.a, c.b, c.max, got, c.want)
		}
	}
}

func TestParseSearchLimits(t *testing.T) {
	long := strings.Repeat("wort ", 5000) + strings.Repeat("ä", 10000)
	p := parseSearch(long)
	if n := len(p.words) + len(p.prefixes); n != searchMaxTerms {
		t.Errorf("%d Teile, erwartet %d", n, searchMaxTerms)
	}
	for _, q := range []string{"?!", "&&&", ";;;", "artist:", "artist: ;", " \u00a0\u3000 ", "…—–"} {
		if p := parseSearch(q); !p.empty {
			t.Errorf("%q: erwartet leere Suche, erhalten %+v", q, p)
		}
	}
	if p := parseSearch("year:abc"); p.empty || len(p.prefixes) != 1 {
		t.Errorf("year:abc soll ein Präfix bleiben (findet nichts): %+v", p)
	}
}

type searchFixture struct {
	app *App
	uid string
	ids map[string]string // Titel -> ID
}

func newSearchFixture(t *testing.T, rows [][3]string) *searchFixture {
	t.Helper()
	pool := testDB(t)
	app := newTestApp(t, pool)
	ctx := context.Background()
	uid := newUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, username, password_hash) VALUES ($1, 'suche2@example.invalid', 's2', 'x')`, uid); err != nil {
		t.Fatal(err)
	}
	f := &searchFixture{app: app, uid: uid, ids: map[string]string{}}
	// Zeilen: Künstler, Titel, Medium; die erste ist die älteste.
	for i, r := range rows {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO collection_items (user_id, artist, title, media_type, created_at)
			VALUES ($1, $2, $3, $4, NOW() - make_interval(secs => $5)) RETURNING id::text`,
			uid, r[0], r[1], r[2], float64(len(rows)-i)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		f.ids[id] = r[1]
	}
	return f
}

func (f *searchFixture) get(t *testing.T, params string) ([]string, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	f.app.handleListCollection(rec, authed(httptest.NewRequest("GET", "/api/collection?"+params, nil), f.uid))
	if rec.Code != 200 {
		t.Fatalf("%s: Status %d: %s", params, rec.Code, rec.Body.String())
	}
	var res struct {
		Items      []CollectionItem
		SearchMode string `json:"search_mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, it := range res.Items {
		titles = append(titles, f.ids[it.ID])
	}
	return titles, res.SearchMode
}

// „Kein genauer Treffer“ gilt für die ganze Sammlung, nicht für die übrigen
// Filter: Schließt ein Filter den genauen Treffer aus, gibt es keine
// toleranten Ersatztreffer.
func TestSearchExactDecidedOnWholeCollection(t *testing.T) {
	f := newSearchFixture(t, [][3]string{
		{"Band A", "Ringo", "vinyl"},
		{"Band B", "Bingo", "cd"},
	})
	got, mode := f.get(t, "q=ringo")
	if strings.Join(got, ",") != "Ringo" || mode != "exact" {
		t.Errorf("ohne Filter: %v %s", got, mode)
	}
	got, mode = f.get(t, "q=ringo&media_type=cd")
	if len(got) != 0 || mode != "exact" {
		t.Errorf("mit Filter cd: %v %s, erwartet keine Treffer und exact", got, mode)
	}
	// Ohne genauen Treffer in der Sammlung: tolerant, auch mit Filter
	got, mode = f.get(t, "q=xingo")
	if mode != "fuzzy" || strings.Join(got, ",") != "Ringo,Bingo" && strings.Join(got, ",") != "Bingo,Ringo" {
		t.Errorf("tolerant: %v %s", got, mode)
	}
	got, mode = f.get(t, "q=xingo&media_type=cd")
	if mode != "fuzzy" || strings.Join(got, ",") != "Bingo" {
		t.Errorf("tolerant mit Filter: %v %s", got, mode)
	}
}

// Erst bewerten und sortieren, dann Limit und Offset.
func TestSearchRankBeforeLimit(t *testing.T) {
	f := newSearchFixture(t, [][3]string{
		{"X", "Ring", "vinyl"},    // ältestes, Stufe 1
		{"X", "Ringo", "vinyl"},   // Stufe 2
		{"X", "Herring", "vinyl"}, // neuestes, Stufe 3
	})
	got, _ := f.get(t, "q=ring")
	if strings.Join(got, ",") != "Ring,Ringo,Herring" {
		t.Errorf("Reihenfolge %v, erwartet Ring,Ringo,Herring", got)
	}
	got, _ = f.get(t, "q=ring&limit=1")
	if strings.Join(got, ",") != "Ring" {
		t.Errorf("limit=1: %v", got)
	}
	got, _ = f.get(t, "q=ring&limit=1&offset=2")
	if strings.Join(got, ",") != "Herring" {
		t.Errorf("offset=2: %v", got)
	}
	// Innerhalb einer Stufe gilt die gewählte Sortierung
	got, _ = f.get(t, "q=x&sort=title_asc")
	if strings.Join(got, ",") != "Herring,Ring,Ringo" {
		t.Errorf("sort=title_asc: %v", got)
	}
	// Sehr lange Suche: kein Fehler
	got, _ = f.get(t, "q="+url.QueryEscape(strings.Repeat("ring ", 3000)))
	if len(got) != 3 {
		t.Errorf("lange Suche: %v", got)
	}
}

// Zeit mit 5000 Exemplaren. Nur grobe Grenze, damit CI nicht zufällig scheitert;
// die gemessenen Werte stehen im Log.
func TestSearchPerformance5000(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	ctx := context.Background()
	uid := newUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, username, password_hash) VALUES ($1, 'suche3@example.invalid', 's3', 'x')`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collection_items (user_id, artist, title, label, catalog_number, notes, genres, tracklist)
		SELECT $1, 'Künstler ' || g, 'Album Nummer ' || g, 'Label ' || (g % 50), 'CAT-' || g, 'Notiz zur Pressung ' || g,
			'["Rock","Jazz"]'::jsonb,
			(SELECT jsonb_agg(jsonb_build_object('position', 'A' || n, 'title', 'Lied ' || n || ' von ' || g, 'duration', '3:00'))
				FROM generate_series(1, 12) n)
		FROM generate_series(1, 5000) g`, uid); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"album 4711", "lied", "kunstler 12", "albun nummer"} {
		start := time.Now()
		rec := httptest.NewRecorder()
		app.handleListCollection(rec, authed(httptest.NewRequest("GET", "/api/collection?view=list&q="+url.QueryEscape(q), nil), uid))
		d := time.Since(start)
		if rec.Code != 200 {
			t.Fatalf("%q: %d", q, rec.Code)
		}
		var res struct {
			Count      int
			SearchMode string `json:"search_mode"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		t.Logf("5000 Exemplare, Suche %q: %d Treffer (%s) in %v", q, res.Count, res.SearchMode, d)
		if d > 20*time.Second {
			t.Errorf("Suche %q dauert %v", q, d)
		}
	}
}

// Der Zwischenspeicher erkennt Änderungen auch ohne updated_at (direkte
// UPDATEs), gelöschte Exemplare und geänderte eigene Felder.
func TestSearchCacheSeesChanges(t *testing.T) {
	f := newSearchFixture(t, [][3]string{{"Alt", "Eins", "vinyl"}, {"Alt", "Zwei", "vinyl"}})
	if got, _ := f.get(t, "q=alt"); len(got) != 2 {
		t.Fatalf("vorher: %v", got)
	}
	ctx := context.Background()
	db := f.app.db
	if _, err := db.Exec(ctx, `UPDATE collection_items SET notes = 'Flohmarktfund' WHERE user_id = $1 AND title = 'Eins'`, f.uid); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.get(t, "q=flohmarktfund"); strings.Join(got, ",") != "Eins" {
		t.Errorf("neue Notiz: %v", got)
	}
	if _, err := db.Exec(ctx, `DELETE FROM collection_items WHERE user_id = $1 AND title = 'Zwei'`, f.uid); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.get(t, "q=alt"); strings.Join(got, ",") != "Eins" {
		t.Errorf("nach Löschen: %v", got)
	}
	fid := newUUID()
	if _, err := db.Exec(ctx, `INSERT INTO custom_fields (id, user_id, name, type, options, position) VALUES ($1, $2, 'Herkunft', 'select', '[{"id":"o1","label":"Erbstück"}]'::jsonb, 0)`, fid, f.uid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE collection_items SET custom_values = jsonb_build_object($2::text, 'o1') WHERE user_id = $1 AND title = 'Eins'`, f.uid, fid); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.get(t, "q=erbstuck"); strings.Join(got, ",") != "Eins" {
		t.Errorf("Option: %v", got)
	}
	if _, err := db.Exec(ctx, `UPDATE custom_fields SET options = '[{"id":"o1","label":"Geschenk"}]'::jsonb WHERE id = $1`, fid); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.get(t, "q=erbstuck"); len(got) != 0 {
		t.Errorf("alter Optionsname gefunden: %v", got)
	}
	if got, _ := f.get(t, "q=geschenk"); strings.Join(got, ",") != "Eins" {
		t.Errorf("neuer Optionsname: %v", got)
	}
	// Originaljahr gehört zur Prüfsumme
	if got, _ := f.get(t, "q=eins+1973"); len(got) != 0 {
		t.Fatalf("vor dem Originaljahr: %v", got)
	}
	if _, err := db.Exec(ctx, `UPDATE collection_items SET original_year = 1973 WHERE user_id = $1 AND title = 'Eins'`, f.uid); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.get(t, "q=eins+1973"); strings.Join(got, ",") != "Eins" {
		t.Errorf("neues Originaljahr: %v", got)
	}
}
