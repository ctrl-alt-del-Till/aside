package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// locEnv: Konto mit Anmeldung für die Standort-Routen.
type locEnv struct {
	t   *testing.T
	app *App
	h   http.Handler
	uid string
	c   *http.Cookie
}

func newLocEnv(t *testing.T) *locEnv {
	app, h, _ := netApp(t)
	uid := userWithPassword(t, app, "a@example.invalid", true)
	tok, err := app.createSession(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	return &locEnv{t: t, app: app, h: h, uid: uid, c: &http.Cookie{Name: authCookieName, Value: tok}}
}

func (e *locEnv) req(method, path, body string) *httptest.ResponseRecorder {
	return doReq(e.h, method, path, body, reqOpts{way: wayLAN, cookie: e.c})
}

func (e *locEnv) setList(paths ...string) {
	b, _ := json.Marshal(paths)
	if _, err := e.app.db.Exec(context.Background(), `UPDATE users SET custom_locations = $2::jsonb WHERE id = $1`, e.uid, string(b)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *locEnv) item(shelf string) string {
	var id string
	if err := e.app.db.QueryRow(context.Background(), `INSERT INTO collection_items (user_id, artist, title, shelf_location) VALUES ($1, 'K', 'T', $2) RETURNING id::text`, e.uid, shelf).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *locEnv) shelf(id string) string {
	var s string
	_ = e.app.db.QueryRow(context.Background(), `SELECT shelf_location FROM collection_items WHERE id::text = $1`, id).Scan(&s)
	return s
}

func (e *locEnv) list() []string {
	var raw []byte
	_ = e.app.db.QueryRow(context.Background(), `SELECT custom_locations FROM users WHERE id = $1`, e.uid).Scan(&raw)
	var out []string
	_ = json.Unmarshal(raw, &out)
	return out
}

type locResp struct {
	Locations []LocationSummary  `json:"locations"`
	Similar   []SimilarLocations `json:"similar"`
	Path      string             `json:"path"`
	Updated   int                `json:"updated"`
	Code      string             `json:"code"`
	Params    map[string]any     `json:"params"`
}

func (e *locEnv) get() locResp {
	rec := e.req("GET", "/api/collection/locations", "")
	var r locResp
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return r
}

func paths(r locResp) string {
	var p []string
	for _, l := range r.Locations {
		p = append(p, l.Path)
	}
	return strings.Join(p, " | ")
}

func decode(rec *httptest.ResponseRecorder) locResp {
	var r locResp
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return r
}

// Reihenfolge aus der Liste; Orte nur aus Exemplaren am Ende ihrer Ebene.
func TestLocationListOrder(t *testing.T) {
	e := newLocEnv(t)
	e.setList("B", "A", "B / Fach 2", "B / Fach 1")
	e.item("C")
	e.item("A / X")
	e.item("B / Fach 3")
	want := "B | B / Fach 2 | B / Fach 1 | B / Fach 3 | A | A / X | C"
	if got := paths(e.get()); got != want {
		t.Errorf("Reihenfolge:\n%s\nerwartet\n%s", got, want)
	}
}

// Sortieren von Hand und alphabetisch; Orte aus Exemplaren werden aufgenommen.
func TestLocationOrderSave(t *testing.T) {
	e := newLocEnv(t)
	e.setList("Regal 10", "Regal 2")
	e.item("Regal 2 / Fach")
	e.item("Kiste")
	order := `{"paths":["Kiste","Regal 2","Regal 2 / Fach","Regal 10"]}`
	if rec := e.req("PUT", "/api/collection/locations/order", order); rec.Code != 200 {
		t.Fatalf("Sortieren: %d %s", rec.Code, rec.Body.String())
	}
	if got := paths(e.get()); got != "Kiste | Regal 2 | Regal 2 / Fach | Regal 10" {
		t.Errorf("nach dem Sortieren: %s", got)
	}
	if strings.Join(e.list(), "|") != "Kiste|Regal 2|Regal 2 / Fach|Regal 10" {
		t.Errorf("Liste: %v", e.list())
	}
	for _, bad := range []string{
		`{"paths":["Kiste","Regal 2","Regal 10"]}`,                          // fehlt einer
		`{"paths":["Kiste","Regal 2 / Fach","Regal 2","Regal 10"]}`,         // Kind vor Eltern
		`{"paths":["Kiste","Regal 2","Regal 2 / Fach","Regal 10","Neu"]}`,   // unbekannt
		`{"paths":["Kiste","kiste","Regal 2","Regal 2 / Fach","Regal 10"]}`, // doppelt
	} {
		if rec := e.req("PUT", "/api/collection/locations/order", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	if rec := e.req("PUT", "/api/collection/locations/order", `{"alphabetical":true}`); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if got := paths(e.get()); got != "Kiste | Regal 2 | Regal 2 / Fach | Regal 10" {
		t.Errorf("alphabetisch (Zahlen nach Wert): %s", got)
	}
}

// Reine Groß-/Kleinschreibung ist Umbenennen und geht ohne merge.
func TestLocationRenameCaseOnly(t *testing.T) {
	e := newLocEnv(t)
	e.setList("regal links", "regal links / fach 2")
	id := e.item("regal links / fach 2")
	rec := e.req("PUT", "/api/collection/locations/rename", `{"from":"regal links","to":"Regal Links"}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if e.shelf(id) != "Regal Links / fach 2" || strings.Join(e.list(), "|") != "Regal Links|Regal Links / fach 2" {
		t.Errorf("Exemplar %q, Liste %v", e.shelf(id), e.list())
	}
}

// Zusammenführen: nur mit merge; gleichnamige Unterfächer werden vereint;
// die Rückfrage nennt alle Exemplare samt Unterfächern.
func TestLocationMerge(t *testing.T) {
	e := newLocEnv(t)
	e.setList("A", "A / Fach 1", "B", "B / fach 1")
	a1 := e.item("A")
	a2 := e.item("A / Fach 1")
	a3 := e.item("A / Fach 1")
	b1 := e.item("B / fach 1")
	rec := e.req("PUT", "/api/collection/locations/rename", `{"from":"A","to":"b"}`)
	r := decode(rec)
	if rec.Code != http.StatusConflict || r.Code != "location_exists" || r.Params["items"] != float64(3) {
		t.Fatalf("ohne merge: %d %s", rec.Code, rec.Body.String())
	}
	if e.shelf(a2) != "A / Fach 1" {
		t.Fatal("ohne merge wurde etwas geändert")
	}
	rec = e.req("PUT", "/api/collection/locations/rename", `{"from":"A","to":"b","merge":true}`)
	if rec.Code != 200 || decode(rec).Updated != 3 {
		t.Fatalf("mit merge: %d %s", rec.Code, rec.Body.String())
	}
	if e.shelf(a1) != "B" || e.shelf(a2) != "B / fach 1" || e.shelf(a3) != "B / fach 1" || e.shelf(b1) != "B / fach 1" {
		t.Errorf("nach dem Zusammenführen: %q %q %q %q", e.shelf(a1), e.shelf(a2), e.shelf(a3), e.shelf(b1))
	}
	if strings.Join(e.list(), "|") != "B|B / fach 1" {
		t.Errorf("Liste: %v", e.list())
	}
}

// Verschieben, Zusammenführen und move_to in den Ort selbst oder eines seiner
// Unterfächer werden abgelehnt.
func TestLocationIntoItselfRejected(t *testing.T) {
	e := newLocEnv(t)
	e.setList("A", "A / X")
	id := e.item("A / X")
	for _, body := range []string{
		`{"from":"A","to":"A / Neu"}`,
		`{"from":"A","to":"a / x","merge":true}`,
		`{"from":"A / X","to":"A / X / Y"}`,
	} {
		if rec := e.req("PUT", "/api/collection/locations/rename", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	for _, body := range []string{`{"path":"A","move_to":"A / X"}`, `{"path":"A","move_to":"a"}`} {
		if rec := e.req("DELETE", "/api/collection/locations", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	if e.shelf(id) != "A / X" || len(e.list()) != 2 {
		t.Error("abgelehnte Änderung hat etwas geändert")
	}
}

// Löschen: Exemplare aus allen Unterfächern direkt in den Zielort oder ohne
// Standort.
func TestLocationDelete(t *testing.T) {
	e := newLocEnv(t)
	e.setList("A", "A / X", "A / X / Y", "B", "C")
	i1 := e.item("A")
	i2 := e.item("A / X / Y")
	i3 := e.item("C")
	rec := e.req("DELETE", "/api/collection/locations", `{"path":"a","move_to":"b"}`)
	if rec.Code != 200 || decode(rec).Updated != 2 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if e.shelf(i1) != "B" || e.shelf(i2) != "B" {
		t.Errorf("nach dem Löschen: %q %q", e.shelf(i1), e.shelf(i2))
	}
	if strings.Join(e.list(), "|") != "B|C" {
		t.Errorf("Liste: %v", e.list())
	}
	if rec := e.req("DELETE", "/api/collection/locations", `{"path":"C"}`); rec.Code != 200 || e.shelf(i3) != "" {
		t.Errorf("ohne Standort: %d %q", rec.Code, e.shelf(i3))
	}
	if rec := e.req("DELETE", "/api/collection/locations", `{"path":"B","move_to":"Gibt es nicht"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unbekanntes Ziel: %d", rec.Code)
	}
	if rec := e.req("DELETE", "/api/collection/locations", `{"path":"Gibt es nicht"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unbekannter Ort: %d", rec.Code)
	}
}

// Schlägt ein einzelnes Update fehl, wird alles zurückgerollt und gemeldet.
func TestLocationChangesAreAtomic(t *testing.T) {
	e := newLocEnv(t)
	ctx := context.Background()
	e.setList("A", "A / X")
	i1 := e.item("A")
	i2 := e.item("A / X")
	_, err := e.app.db.Exec(ctx, `
		CREATE FUNCTION fail_boom() RETURNS trigger AS $$ BEGIN
			IF NEW.shelf_location LIKE 'BOOM / X%' THEN RAISE EXCEPTION 'Testfehler'; END IF; RETURN NEW; END $$ LANGUAGE plpgsql;
		CREATE TRIGGER boom BEFORE UPDATE ON collection_items FOR EACH ROW EXECUTE FUNCTION fail_boom();`)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/api/collection/locations/rename", `{"from":"A","to":"BOOM"}`},
		{"DELETE", "/api/collection/locations", `{"path":"A / X","move_to":"A"}`},
	} {
		if c.method == "DELETE" {
			_, _ = e.app.db.Exec(ctx, `CREATE OR REPLACE FUNCTION fail_boom() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'Testfehler'; END $$ LANGUAGE plpgsql`)
		}
		rec := e.req(c.method, c.path, c.body)
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "Testfehler") {
			t.Errorf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
		if e.shelf(i1) != "A" || e.shelf(i2) != "A / X" || strings.Join(e.list(), "|") != "A|A / X" {
			t.Errorf("%s: nicht zurückgerollt: %q %q %v", c.path, e.shelf(i1), e.shelf(i2), e.list())
		}
	}
}

// Vorhandene Schreibweise übernehmen: beim Speichern, Anlegen und in der
// Mehrfachbearbeitung.
func TestLocationCanonicalCase(t *testing.T) {
	e := newLocEnv(t)
	e.setList("Regal links", "Regal links / Fach 2")
	rec := e.req("POST", "/api/collection/locations", `{"path":"regal LINKS / fach 2"}`)
	if rec.Code != 200 || decode(rec).Path != "Regal links / Fach 2" || len(e.list()) != 2 {
		t.Errorf("Anlegen: %d %s %v", rec.Code, rec.Body.String(), e.list())
	}
	rec = e.req("POST", "/api/collection", `{"artist":"K","title":"T","shelf_location":"REGAL links / fach 2 / oben"}`)
	var it CollectionItem
	_ = json.Unmarshal(rec.Body.Bytes(), &it)
	if it.ShelfLocation != "Regal links / Fach 2 / oben" {
		t.Errorf("Anlegen eines Exemplars: %q", it.ShelfLocation)
	}
	rec = e.req("POST", "/api/collection/bulk-update", `{"item_ids":["`+it.ID+`"],"shelf_location":"regal links"}`)
	if rec.Code != 200 || e.shelf(it.ID) != "Regal links" {
		t.Errorf("Mehrfachbearbeitung: %d %q", rec.Code, e.shelf(it.ID))
	}
}

// Ähnliche Schreibweisen werden nur vorgeschlagen; „Regal 1“ und „Regal 2“
// gelten nie als ähnlich.
func TestLocationSimilar(t *testing.T) {
	e := newLocEnv(t)
	e.setList("Regal1", "Regal 1", "Regal-1", "Regal 2", "Regal 12", "Kiste / Fach A", "Kiste / FachA")
	r := e.get()
	got := map[string]bool{}
	for _, s := range r.Similar {
		got[strings.Join(s.Paths, "|")] = true
	}
	if !got["Regal1|Regal 1|Regal-1"] || !got["Kiste / Fach A|Kiste / FachA"] || len(r.Similar) != 2 {
		t.Errorf("Vorschläge: %+v", r.Similar)
	}
	if len(e.list()) != 7 {
		t.Error("Vorschlag hat etwas geändert")
	}
	if similarKey("Regal 1") == similarKey("Regal 2") || similarKey("Regal 1") == similarKey("Regal 12") {
		t.Error("Regal 1 gilt als ähnlich zu Regal 2 oder Regal 12")
	}
}

// Liste und Reihenfolge überstehen Sicherung und Wiederherstellung; alte
// Sicherungen mit Standort nur als Text bleiben einspielbar.
func TestLocationsSurviveBackup(t *testing.T) {
	e := newLocEnv(t)
	ctx := context.Background()
	e.setList("Z", "A", "Z / Fach")
	e.item("Z / Fach")
	bf, err := buildBackup(ctx, e.app.db, e.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := marshalBackup(bf)
	e.setList("A")
	if rec := restoreBody(e.app, e.uid, string(data), false); rec.Code != 200 {
		t.Fatalf("Wiederherstellung: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Join(e.list(), "|") != "Z|A|Z / Fach" || paths(e.get()) != "Z | Z / Fach | A" {
		t.Errorf("nach Wiederherstellung: %v / %s", e.list(), paths(e.get()))
	}

	// Alte Sicherung: Standort nur als Text am Exemplar, ohne Liste der Orte.
	var doc map[string]any
	_ = json.Unmarshal(data, &doc)
	doc["format_version"] = 1
	delete(doc["user_settings"].(map[string]any), "custom_locations")
	doc["tables"].(map[string]any)["collection_items"].([]any)[0].(map[string]any)["shelf_location"] = "Altes Regal / Fach 3"
	old, _ := json.Marshal(doc)
	if rec := restoreBody(e.app, e.uid, string(old), false); rec.Code != 200 {
		t.Fatalf("alte Sicherung: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(paths(e.get()), "Altes Regal / Fach 3") {
		t.Errorf("Ort aus alter Sicherung fehlt: %s", paths(e.get()))
	}
}

// „Alles verwerfen“ löscht nur die Zuordnung; Liste und Reihenfolge bleiben,
// Orte nur aus Exemplaren werden vorher aufgenommen.
func TestDiscardKeepsLocations(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	b, _ := json.Marshal([]string{"Regal B", "Regal A"})
	_, _ = e.pool.Exec(ctx, `UPDATE users SET custom_locations = $2::jsonb WHERE id = $1`, e.uid, string(b))
	e.addLocal(localOpts{release: 100, shelf: "Regal A / Fach 1"})
	e.addLocal(localOpts{release: 900, shelf: "Kiste"})
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 100, "Band", "A", day(2020, 1, 1), "", "", "")}
	})
	j := e.preview(syncModeDiscard)
	if rec := e.apply(j, false, "VERWERFEN"); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var raw []byte
	_ = e.pool.QueryRow(ctx, `SELECT custom_locations FROM users WHERE id = $1`, e.uid).Scan(&raw)
	var list []string
	_ = json.Unmarshal(raw, &list)
	if strings.Join(list, "|") != "Regal B|Regal A|Regal A / Fach 1|Kiste" {
		t.Errorf("Liste nach Verwerfen: %v", list)
	}
	if n := e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND shelf_location <> ''`, e.uid); n != 0 {
		t.Errorf("%d Exemplare behalten einen Standort", n)
	}
}

// GET /api/collection/{id} mit ungültiger ID: 404.
func TestGetItemInvalidID(t *testing.T) {
	e := newLocEnv(t)
	for _, id := range []string{"kein-uuid", "1", "00000000-0000-0000-0000-000000000000"} {
		if rec := e.req("GET", "/api/collection/"+id, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", id, rec.Code)
		}
	}
}

// cover_url und thumb_url nur mit https oder als eigener Pfad.
func TestImageURLsSanitized(t *testing.T) {
	for in, want := range map[string]string{
		"https://i.discogs.com/a.jpg": "https://i.discogs.com/a.jpg",
		"/api/photos/abc":             "/api/photos/abc",
		"http://i.discogs.com/a.jpg":  "",
		"javascript:alert(1)":         "",
		"//evil.example/a.png":        "",
		"/\\evil.example/a.png":       "",
		"data:image/png;base64,AAAA":  "",
		"https://":                    "",
	} {
		if got := safeImageURL(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
	e := newLocEnv(t)
	rec := e.req("POST", "/api/collection", `{"artist":"K","title":"T","cover_url":"javascript:alert(1)","thumb_url":"http://x.example/a.png"}`)
	var it CollectionItem
	_ = json.Unmarshal(rec.Body.Bytes(), &it)
	if it.CoverURL != "" || it.ThumbURL != "" {
		t.Errorf("Anlegen: %q %q", it.CoverURL, it.ThumbURL)
	}
	rec = e.req("PUT", "/api/collection/"+it.ID, `{"artist":"K","title":"T","cover_url":"https://i.discogs.com/b.jpg","thumb_url":"//evil.example/x"}`)
	_ = json.Unmarshal(rec.Body.Bytes(), &it)
	if it.CoverURL != "https://i.discogs.com/b.jpg" || it.ThumbURL != "" {
		t.Errorf("Speichern: %d %q %q", rec.Code, it.CoverURL, it.ThumbURL)
	}
	rec = e.req("POST", "/api/wantlist", `{"artist":"W","title":"T","cover_url":"javascript:x"}`)
	if strings.Contains(rec.Body.String(), "javascript:") {
		t.Errorf("Wantlist: %s", rec.Body.String())
	}
}
