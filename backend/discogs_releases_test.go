package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// --- Release-Details (Phase 2b) ---

func (e *syncEnv) linkItem(release, instance int64, shelf string) string {
	e.t.Helper()
	id := e.addLocal(localOpts{release: release, shelf: shelf})
	if _, err := e.pool.Exec(context.Background(), `UPDATE collection_items SET discogs_instance_id = $1 WHERE id = $2`, instance, id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// drain führt Schritte aus, bis der Prozess warten müsste.
func (e *syncEnv) drain(max int) int {
	e.t.Helper()
	ctx := context.Background()
	n := 0
	for i := 0; i < max; i++ {
		if wait := e.app.releaseWorkerStep(ctx, time.Now()); wait > 0 {
			break
		}
		n++
	}
	return n
}

func TestReleaseDetailsLoadedOncePerRelease(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	e.linkItem(100, 1, "")
	e.linkItem(100, 2, "") // Duplikat
	e.linkItem(200, 3, "")
	_, _ = e.pool.Exec(ctx, `INSERT INTO wantlist_items (user_id, artist, title, discogs_release_id) VALUES ($1,'W','Wunsch',300)`, e.uid)
	e.fake.set(func(f *fakeDiscogs) {
		f.releases = map[int64]map[string]any{
			100: fakeRelease(100, "Germany", []string{"Eins"}, "Red Translucent", "4 006381 333931"),
			200: fakeRelease(200, "UK", []string{"Zwei"}, "180 g", "123456789012"),
			300: fakeRelease(300, "US", []string{"Drei"}, "", "999999999999"),
		}
	})
	if err := e.app.syncReleaseQueue(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT COUNT(*) FROM discogs_releases`); n != 3 {
		t.Fatalf("Warteschlange: %d", n)
	}
	e.drain(10)
	for _, rid := range []int64{100, 200, 300} {
		if hits := e.fake.releaseHitCount(rid); hits != 1 {
			t.Errorf("Release %d: %d Abrufe", rid, hits)
		}
	}
	// Weitere Schritte sofort danach laden nichts erneut (gleichmäßig verteilt)
	if e.drain(10) != 0 || e.fake.releaseHitCount(100) != 1 {
		t.Error("unmittelbar erneut geladen")
	}
	// Ausführung unverändert, Labels bereinigt
	var formats, labels string
	_ = e.pool.QueryRow(ctx, `SELECT formats::text, labels::text FROM discogs_releases WHERE release_id = 200`).Scan(&formats, &labels)
	if !strings.Contains(formats, `"text": "180 g"`) || !strings.Contains(labels, `"name": "Label"`) {
		t.Errorf("Formate %s, Labels %s", formats, labels)
	}
	// Release ohne Bezug wird aus der Warteschlange entfernt
	_, _ = e.pool.Exec(ctx, `DELETE FROM wantlist_items WHERE user_id = $1`, e.uid)
	_ = e.app.syncReleaseQueue(ctx)
	if e.count(`SELECT COUNT(*) FROM discogs_releases WHERE release_id = 300`) != 0 {
		t.Error("verwaistes Release nicht entfernt")
	}
}

// Unterbrechbar und fortsetzbar: Pause, Neustart, Fortsetzung ohne Doppelabruf.
func TestReleaseWorkerPauseAndResume(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	for i := int64(1); i <= 4; i++ {
		e.linkItem(100+i, i, "")
	}
	e.fake.set(func(f *fakeDiscogs) {
		f.releases = map[int64]map[string]any{}
		for i := int64(1); i <= 4; i++ {
			f.releases[100+i] = fakeRelease(100+i, "DE", []string{"T"}, "", "1")
		}
	})
	_ = e.app.syncReleaseQueue(ctx)
	e.app.releaseWorkerStep(ctx, time.Now()) // eine geladen
	// Pause
	rec := httptest.NewRecorder()
	e.app.handleReleaseDetailPause(rec, authed(httptest.NewRequest("PUT", "/", strings.NewReader(`{"paused":true}`)), e.uid))
	if wait := e.app.releaseWorkerStep(ctx, time.Now()); wait != releasePausedWait {
		t.Errorf("trotz Pause weitergearbeitet: %v", wait)
	}
	if e.count(`SELECT COUNT(*) FROM discogs_releases WHERE fetched_at IS NOT NULL`) != 1 {
		t.Fatal("Pause wirkt nicht")
	}
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_detail_state SET paused = FALSE`)
	// „Neustart“: neue App-Instanz auf derselben Datenbank
	app2 := newTestApp(t, e.pool)
	app2.cfg.DiscogsAPIBase = e.fake.srv.URL
	for i := 0; i < 10; i++ {
		if app2.releaseWorkerStep(ctx, time.Now()) > 0 {
			break
		}
	}
	for i := int64(1); i <= 4; i++ {
		if hits := e.fake.releaseHitCount(100 + i); hits != 1 {
			t.Errorf("Release %d: %d Abrufe nach Neustart", 100+i, hits)
		}
	}
	// Status
	rec = httptest.NewRecorder()
	e.app.handleReleaseDetailStatus(rec, authed(httptest.NewRequest("GET", "/", nil), e.uid))
	var st map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st["total"] != float64(4) || st["fresh"] != float64(4) || st["paused"] != false {
		t.Errorf("Status: %v", st)
	}
}

// Suche und Scan haben Vorrang: Hintergrund wartet nach interaktiven
// Anfragen, lässt eine Reserve frei und bleibt unter 20 pro Minute.
func TestBackgroundLanePriorityAndBudget(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var slept []time.Duration
	l := newDiscogsLimiter()
	l.now = func() time.Time { return now }
	l.sleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		now = now.Add(d)
		return nil
	}
	ctx := context.Background()

	// 20 Hintergrund-Anfragen gehen ohne Warten, die 21. wartet aufs Fenster
	for i := 0; i < 20; i++ {
		_ = l.waitBackground(ctx)
	}
	if len(slept) != 0 {
		t.Fatalf("zu früh gewartet: %v", slept)
	}
	_ = l.waitBackground(ctx)
	if len(slept) != 1 || slept[0] != time.Minute {
		t.Fatalf("Budget 20/min: %v", slept)
	}

	// Interaktive Anfrage: Hintergrund pausiert 30 Sekunden
	now = now.Add(2 * time.Minute)
	slept = nil
	_ = l.wait(ctx)
	_ = l.waitBackground(ctx)
	if len(slept) == 0 || slept[0] != 30*time.Second {
		t.Fatalf("Vorrang für Interaktion: %v", slept)
	}

	// Reserve: Bei vollem Fenster (bis auf 25 Plätze) wartet der Hintergrund,
	// interaktive Anfragen gehen sofort.
	now = now.Add(2 * time.Minute)
	l.lastInteractive = time.Time{}
	for i := 0; i < l.max-l.reserve; i++ {
		_ = l.waitLane(ctx, laneSync)
	}
	slept = nil
	_ = l.wait(ctx)
	if len(slept) != 0 {
		t.Fatalf("interaktiv musste warten: %v", slept)
	}
	l.lastInteractive = time.Time{}
	_ = l.waitBackground(ctx)
	if len(slept) == 0 {
		t.Fatal("Hintergrund hat die Reserve angegriffen")
	}
}

// Älter als sechs Stunden: nicht anzeigen, beim Öffnen sofort neu laden.
func TestReleaseDetailsStaleHiddenAndRefreshedOnOpen(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	id := e.linkItem(100, 1, "Regal links")
	e.fake.set(func(f *fakeDiscogs) {
		f.releases = map[int64]map[string]any{100: fakeRelease(100, "Germany", []string{"Lied"}, "Gatefold", "1")}
	})
	_ = e.app.syncReleaseQueue(ctx)
	e.drain(5)
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_releases SET fetched_at = NOW() - INTERVAL '7 hours'`)

	list := func() CollectionItem {
		rec := httptest.NewRecorder()
		e.app.handleListCollection(rec, authed(httptest.NewRequest("GET", "/api/collection", nil), e.uid))
		var res struct{ Items []CollectionItem }
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		for _, it := range res.Items {
			if it.ID == id {
				return it
			}
		}
		t.Fatal("Exemplar fehlt")
		return CollectionItem{}
	}
	it := list()
	if it.DiscogsDetails != nil || !it.DiscogsDetailsStale || it.ShelfLocation != "Regal links" {
		t.Fatalf("veraltete Details angezeigt oder Standort fehlt: %+v", it.DiscogsDetails)
	}
	open := func() map[string]any {
		req := authed(httptest.NewRequest("GET", "/", nil), e.uid)
		req.SetPathValue("id", "100")
		rec := httptest.NewRecorder()
		e.app.handleReleaseDetails(rec, req)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return m
	}
	// Discogs gestört: weiterhin nichts anzeigen
	e.fake.set(func(f *fakeDiscogs) { f.releaseStatus = http.StatusBadGateway })
	if m := open(); m["stale"] != true || m["details"] != nil {
		t.Fatalf("bei Störung: %v", m)
	}
	// Discogs wieder da: sofort neu geladen
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_releases SET next_attempt_at = NULL`)
	e.fake.set(func(f *fakeDiscogs) { f.releaseStatus = 0 })
	before := e.fake.releaseHitCount(100)
	if m := open(); m["stale"] != false || m["details"] == nil {
		t.Fatalf("Neuladen beim Öffnen: %v", m)
	}
	if e.fake.releaseHitCount(100) != before+1 {
		t.Error("nicht neu geladen")
	}
	if it := list(); it.DiscogsDetails == nil || it.DiscogsDetails.Country != "Germany" {
		t.Error("frische Details fehlen in der Liste")
	}
	// Fremdes Release: kein Zugriff
	req := authed(httptest.NewRequest("GET", "/", nil), e.uid)
	req.SetPathValue("id", "555")
	rec := httptest.NewRecorder()
	e.app.handleReleaseDetails(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("fremdes Release: %d", rec.Code)
	}
}

// 404: nicht ständig neu versuchen, höchstens einmal am Tag.
func TestRelease404RetriedDaily(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	e.linkItem(404, 1, "")
	_ = e.app.syncReleaseQueue(ctx)
	e.app.releaseWorkerStep(ctx, time.Now())
	var next time.Time
	var status int
	_ = e.pool.QueryRow(ctx, `SELECT next_attempt_at, http_status FROM discogs_releases WHERE release_id = 404`).Scan(&next, &status)
	if status != 404 || time.Until(next) < 23*time.Hour {
		t.Fatalf("404: Status %d, nächster Versuch %v", status, next)
	}
	for i := 0; i < 5; i++ {
		e.app.releaseWorkerStep(ctx, time.Now().Add(time.Duration(i)*time.Hour))
	}
	if e.fake.releaseHitCount(404) != 1 {
		t.Errorf("404 wiederholt: %d Abrufe", e.fake.releaseHitCount(404))
	}
	e.app.releaseWorkerStep(ctx, time.Now().Add(25*time.Hour))
	if e.fake.releaseHitCount(404) != 2 {
		t.Error("nach einem Tag nicht erneut versucht")
	}
	if e.str(`SELECT last_error FROM discogs_detail_state WHERE id = 1`) == "" {
		t.Error("letzter Fehler nicht im Status")
	}
}

// Suche findet Songtitel, Barcode und Matrix aus den Details, auch bei
// doppelten Exemplaren; Land, Ausführung und Tracklist stehen im CSV.
func TestSearchAndCSVUseReleaseDetails(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	a := e.linkItem(100, 1, "Regal links")
	b := e.linkItem(100, 2, "Keller")
	e.linkItem(200, 3, "")
	e.fake.set(func(f *fakeDiscogs) {
		f.releases = map[int64]map[string]any{
			100: fakeRelease(100, "Germany", []string{"Geheimer Song", "Zweites Lied"}, "Red Translucent", "4 006381 333931"),
			200: fakeRelease(200, "UK", []string{"Anderes"}, "", "111111111111"),
		}
	})
	_ = e.app.syncReleaseQueue(ctx)
	e.drain(5)

	search := func(q string) []string {
		rec := httptest.NewRecorder()
		e.app.handleListCollection(rec, authed(httptest.NewRequest("GET", "/api/collection?q="+q, nil), e.uid))
		var res struct{ Items []CollectionItem }
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		var ids []string
		for _, it := range res.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}
	for _, q := range []string{"geheimer", "Geheimer%20Song", "4006381333931", "MX-100", "country:germany", "translucent"} {
		ids := search(q)
		if len(ids) != 2 || !contains(ids, a) || !contains(ids, b) {
			t.Errorf("Suche %q: %v", q, ids)
		}
	}
	// Veraltete Details werden nicht durchsucht
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_releases SET fetched_at = NOW() - INTERVAL '7 hours' WHERE release_id = 100`)
	if ids := search("geheimer"); len(ids) != 0 {
		t.Errorf("veraltete Details durchsucht: %v", ids)
	}
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_releases SET fetched_at = NOW() WHERE release_id = 100`)

	rec := httptest.NewRecorder()
	e.app.handleExportCollection(rec, authed(httptest.NewRequest("GET", "/api/collection/export?format=csv", nil), e.uid))
	r := csv.NewReader(bytes.NewReader(rec.Body.Bytes()[3:]))
	r.Comma = ';'
	recs, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	h := recs[0]
	found := 0
	for _, row := range recs[1:] {
		if row[colIndex(t, h, "Interne ID")] == a {
			found++
			if row[colIndex(t, h, "Land")] != "Germany" || row[colIndex(t, h, "Ausführung")] != "Red Translucent" ||
				!strings.Contains(row[colIndex(t, h, "Tracklist")], "A1 Geheimer Song") || row[colIndex(t, h, "Discogs-Barcodes")] != "4 006381 333931" {
				t.Errorf("CSV-Zeile: %v", row)
			}
		}
	}
	if found != 1 {
		t.Error("Exemplar fehlt im CSV")
	}
}

// --- „Wartet auf Discogs“ und „nur lokal“ ---

func TestPendingLocalItemsMatchingRules(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	created := day(2025, 3, 1)
	// A: wartet, Discogs-Exemplar danach angelegt, gleicher Zustand → automatisch
	A := e.addLocal(localOpts{release: 100, media: "M", sleeve: "M", created: created, pending: &created})
	// B: wartet, Discogs würde Zustand überschreiben → erst nach Bestätigung
	B := e.addLocal(localOpts{release: 200, media: "VG", sleeve: "VG", notes: "lokal", created: created, pending: &created, shelf: "Regal"})
	// C: wartet, Discogs-Exemplar ist älter als das lokale → nur vorschlagen
	C := e.addLocal(localOpts{release: 300, created: created, pending: &created})
	// D: zwei warten, nur ein neues bei Discogs → nur vorschlagen
	e.addLocal(localOpts{release: 400, created: created, pending: &created})
	e.addLocal(localOpts{release: 400, created: created, pending: &created})
	// K: dauerhaft nur lokal; das Discogs-Exemplar wird eigenständig angelegt
	K := e.addLocal(localOpts{release: 500, keepLocal: true, shelf: "Kiste"})
	// W: wartet, nichts bei Discogs
	W := e.addLocal(localOpts{release: 600, created: created, pending: &created})

	after := day(2025, 6, 1)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{
			fakeInstance(1001, 100, "A", "A", after, "Mint (M)", "Mint (M)", ""),
			fakeInstance(2001, 200, "B", "B", after, "Near Mint (NM or M-)", "Very Good Plus (VG+)", ""),
			fakeInstance(3001, 300, "C", "C", day(2020, 1, 1), "", "", ""),
			fakeInstance(4001, 400, "D", "D", after, "", "", ""),
			fakeInstance(5001, 500, "K", "K", after, "", "", ""),
		}
	})
	j := e.preview(syncModeSync)
	p := j.Plan
	if len(p.PendingConfirm) != 1 || p.PendingConfirm[0].Local.ItemID != B || len(p.PendingConfirm[0].Changes) != 3 {
		t.Fatalf("Bestätigung für B erwartet: %+v", p.PendingConfirm)
	}
	issues := map[int64]bool{}
	for _, iss := range p.Issues {
		issues[iss.ReleaseID] = true
	}
	if !issues[300] || !issues[400] || len(issues) != 2 {
		t.Errorf("Vorschläge für 300 und 400 erwartet: %v", issues)
	}
	if len(p.Waiting) != 1 || p.Waiting[0].Local.ItemID != W {
		t.Errorf("wartend: %+v", p.Waiting)
	}
	e.mustApply(j)
	if e.str(`SELECT discogs_instance_id::text FROM collection_items WHERE id = $1`, A) != "1001" {
		t.Error("A nicht automatisch zugeordnet")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1 AND discogs_instance_id IS NULL AND media_condition = 'VG'`, B) != 1 {
		t.Error("B ohne Bestätigung überschrieben")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_release_id = 200`, e.uid) != 1 {
		t.Error("für B wurde trotz Zurückhaltung neu angelegt")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1 AND discogs_instance_id IS NULL`, C) != 1 {
		t.Error("C automatisch zugeordnet")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_instance_id = 5001`, e.uid) != 1 ||
		e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1 AND discogs_instance_id IS NULL AND shelf_location = 'Kiste'`, K) != 1 {
		t.Error("nur lokal: Discogs-Exemplar nicht eigenständig angelegt oder K verändert")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1 AND discogs_pending_since IS NOT NULL AND discogs_local_only_since IS NULL`, W) != 1 {
		t.Error("W hat „wartet auf Discogs“ verloren")
	}

	// B bestätigen
	j = e.preview(syncModeSync)
	body, _ := json.Marshal(map[string]any{"job_id": j.ID, "fingerprint": j.Plan.Fingerprint, "confirm_pending": true})
	rec := httptest.NewRecorder()
	e.app.handleSyncApply(rec, authed(httptest.NewRequest("POST", "/", bytes.NewReader(body)), e.uid))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var inst, media, shelf string
	_ = e.pool.QueryRow(ctx, `SELECT discogs_instance_id::text, media_condition, shelf_location FROM collection_items WHERE id = $1`, B).Scan(&inst, &media, &shelf)
	if inst != "2001" || media != "NM" || shelf != "Regal" {
		t.Errorf("B nach Bestätigung: %s %s %s", inst, media, shelf)
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = ANY($1::uuid[]) AND discogs_pending_since IS NOT NULL`, []string{A, B}) != 0 {
		t.Error("„wartet“ nach Zuordnung nicht entfernt")
	}
}

func TestCreateItemPendingAndStatusEndpoint(t *testing.T) {
	e := setupSync(t)
	create := func(body string) CollectionItem {
		rec := httptest.NewRecorder()
		e.app.handleCreateItem(rec, authed(httptest.NewRequest("POST", "/", strings.NewReader(body)), e.uid))
		if rec.Code != http.StatusCreated {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		var it CollectionItem
		_ = json.Unmarshal(rec.Body.Bytes(), &it)
		return it
	}
	p := create(`{"artist":"A","title":"B","discogs_release_id":123}`)
	if p.DiscogsPendingSince == nil || p.DiscogsKeepLocal {
		t.Errorf("neues Exemplar mit Release: %+v", p)
	}
	k := create(`{"artist":"A","title":"B","discogs_release_id":123,"discogs_keep_local":true}`)
	if k.DiscogsPendingSince != nil || !k.DiscogsKeepLocal {
		t.Errorf("nur lokal: %+v", k)
	}
	n := create(`{"artist":"A","title":"ohne Release"}`)
	if n.DiscogsPendingSince != nil {
		t.Error("ohne Release-ID wartend")
	}
	set := func(id, status string) int {
		req := authed(httptest.NewRequest("PUT", "/", strings.NewReader(`{"status":"`+status+`"}`)), e.uid)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		e.app.handleSetDiscogsStatus(rec, req)
		return rec.Code
	}
	if set(p.ID, "local") != 200 || e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1 AND discogs_keep_local AND discogs_pending_since IS NULL`, p.ID) != 1 {
		t.Error("auf nur lokal stellen")
	}
	if set(p.ID, "pending") != 200 || e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1 AND NOT discogs_keep_local AND discogs_pending_since IS NOT NULL`, p.ID) != 1 {
		t.Error("auf wartet stellen")
	}
	linked := e.linkItem(999, 77, "")
	if set(linked, "local") != http.StatusConflict {
		t.Error("verknüpftes Exemplar umgestellt")
	}
}

// Land, Format und Tracklist verknüpfter Exemplare sind gesperrt.
func TestLockedDetailFieldsForLinkedItems(t *testing.T) {
	e := setupSync(t)
	id := e.linkItem(100, 1, "")
	row := e.pool.QueryRow(context.Background(), `SELECT `+selectItemCols+` FROM collection_items WHERE id = $1`, id)
	it, err := scanCollectionRow(row)
	if err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(c *CollectionItem){
		"Land":      func(c *CollectionItem) { c.Country = "Japan" },
		"Format":    func(c *CollectionItem) { c.FormatDetails = "anders" },
		"Tracklist": func(c *CollectionItem) { c.Tracklist = []Track{{Position: "A1", Title: "X"}} },
	} {
		c := *it
		mod(&c)
		b, _ := json.Marshal(c)
		req := authed(httptest.NewRequest("PUT", "/", bytes.NewReader(b)), e.uid)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		e.app.handleUpdateItem(rec, req)
		if rec.Code != http.StatusConflict {
			t.Errorf("%s ändern: %d", name, rec.Code)
		}
	}
}

// Größe der Liste bei 445 Exemplaren: vollständig, schlank und mit gzip.
func TestListViewSizeAndGzip(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO collection_items (user_id, artist, title, label, catalog_number, country, format_details, genres, styles,
			tracklist, cover_url, thumb_url, discogs_release_id, discogs_master_id, discogs_url, shelf_location, notes, discogs_instance_id)
		SELECT $1, 'Band ' || g, 'Album ' || g, 'Label ' || (g % 40), 'CAT-' || g, 'Germany', 'Vinyl, LP, Album',
			'["Rock","Pop"]', '["Pop Rock","Krautrock"]',
			(SELECT jsonb_agg(jsonb_build_object('position', 'A' || n, 'title', 'Ein ziemlich langer Songtitel Nummer ' || n || ' von ' || g, 'duration', '4:1' || (n % 10))) FROM generate_series(1, 12) n),
			'https://i.discogs.com/' || md5(g::text) || '/cover.jpg', 'https://i.discogs.com/' || md5(g::text) || '/thumb.jpg',
			100000 + g, 50000 + g, 'https://www.discogs.com/release/' || (100000 + g), 'Regal ' || (g % 8), 'Notiz ' || g, g
		FROM generate_series(1, 445) g`, e.uid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO discogs_releases (release_id, country, year, formats, tracklist, labels, identifiers, search_text, fetched_at)
		SELECT 100000 + g, 'Germany', 1977,
			'[{"name":"Vinyl","qty":"1","descriptions":["LP","Album"],"text":"180 g"}]',
			(SELECT jsonb_agg(jsonb_build_object('position', 'A' || n, 'type_', 'track', 'title', 'Ein ziemlich langer Songtitel Nummer ' || n || ' von ' || g, 'duration', '4:1' || (n % 10))) FROM generate_series(1, 12) n),
			'[{"name":"Label","catno":"CAT"}]',
			(SELECT jsonb_agg(jsonb_build_object('type', 'Matrix / Runout', 'value', 'MX-' || g || '-' || n, 'description', 'Side ' || n)) FROM generate_series(1, 6) n),
			'x', NOW()
		FROM generate_series(1, 445) g`); err != nil {
		t.Fatal(err)
	}
	handler := gzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.app.handleListCollection(w, authed(r, e.uid))
	}))
	size := func(path string, gz bool) (int, *httptest.ResponseRecorder) {
		req := httptest.NewRequest("GET", path, nil)
		if gz {
			req.Header.Set("Accept-Encoding", "gzip, deflate, br")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Body.Len(), rec
	}
	full, _ := size("/api/collection", false)
	slim, _ := size("/api/collection?view=list", false)
	fullGz, recGz := size("/api/collection", true)
	slimGz, recSlim := size("/api/collection?view=list", true)
	t.Logf("445 Exemplare: vollständig %d KB, schlank %d KB, vollständig+gzip %d KB, schlank+gzip %d KB",
		full/1024, slim/1024, fullGz/1024, slimGz/1024)
	if recGz.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(recGz.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatal("keine gzip-Antwort")
	}
	if slim > full*6/10 {
		t.Errorf("schlanke Liste kaum kleiner: %d von %d", slim, full)
	}
	if slimGz > slim/4 {
		t.Errorf("gzip wirkt kaum: %d von %d", slimGz, slim)
	}
	// Inhalt bleibt lesbar und durchsuchbar
	zr, err := gzip.NewReader(recSlim.Body)
	if err != nil {
		t.Fatal(err)
	}
	var res struct{ Items []CollectionItem }
	if err := json.NewDecoder(zr).Decode(&res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 445 || !strings.Contains(res.Items[0].SearchExtra, "Songtitel") || !strings.Contains(res.Items[0].SearchExtra, "MX-") ||
		res.Items[0].DiscogsDetails == nil || res.Items[0].DiscogsDetails.Country != "Germany" {
		t.Errorf("schlanke Liste unvollständig: %d, %q", len(res.Items), res.Items[0].SearchExtra)
	}
	// Ohne Accept-Encoding: unkomprimiert
	_, plain := size("/api/collection?view=list", false)
	if plain.Header().Get("Content-Encoding") != "" {
		t.Error("ohne Accept-Encoding komprimiert")
	}
}

// Speichern ohne Tracklist (Detailansicht mit schlanker Liste) behält sie.
func TestUpdateWithoutTracklistKeepsIt(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	for _, linked := range []bool{false, true} {
		id := e.addLocal(localOpts{release: 100, shelf: "alt"})
		_, _ = e.pool.Exec(ctx, `UPDATE collection_items SET tracklist = '[{"position":"A1","title":"Bleibt","duration":"1:00"}]' WHERE id = $1`, id)
		if linked {
			_, _ = e.pool.Exec(ctx, `UPDATE collection_items SET discogs_instance_id = 4711 WHERE id = $1`, id)
		}
		row := e.pool.QueryRow(ctx, `SELECT `+selectItemCols+` FROM collection_items WHERE id = $1`, id)
		it, _ := scanCollectionRow(row)
		b, _ := json.Marshal(it)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		delete(m, "tracklist")
		m["shelf_location"] = "neu"
		b, _ = json.Marshal(m)
		req := authed(httptest.NewRequest("PUT", "/", bytes.NewReader(b)), e.uid)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		e.app.handleUpdateItem(rec, req)
		if rec.Code != 200 {
			t.Fatalf("verknüpft=%v: %d %s", linked, rec.Code, rec.Body.String())
		}
		if e.str(`SELECT tracklist->0->>'title' || '|' || shelf_location FROM collection_items WHERE id = $1`, id) != "Bleibt|neu" {
			t.Errorf("verknüpft=%v: Tracklist verloren oder Standort nicht gespeichert", linked)
		}
	}
}

// Nach dem Hinzufügen steht das Release sofort in der Warteschlange.
func TestCreateFillsReleaseQueueImmediately(t *testing.T) {
	e := setupSync(t)
	rec := httptest.NewRecorder()
	e.app.handleCreateItem(rec, authed(httptest.NewRequest("POST", "/", strings.NewReader(`{"artist":"A","title":"B","discogs_release_id":8080}`)), e.uid))
	if rec.Code != http.StatusCreated {
		t.Fatal(rec.Body.String())
	}
	if e.count(`SELECT COUNT(*) FROM discogs_releases WHERE release_id = 8080`) != 1 {
		t.Error("Release nicht sofort in der Warteschlange")
	}
	// Nach einem Abgleich ebenso
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 9090, "X", "Y", day(2020, 1, 1), "", "", "")}
	})
	e.mustApply(e.preview(syncModeSync))
	if e.count(`SELECT COUNT(*) FROM discogs_releases WHERE release_id = 9090`) != 1 {
		t.Error("Release nach Abgleich nicht sofort in der Warteschlange")
	}
}
