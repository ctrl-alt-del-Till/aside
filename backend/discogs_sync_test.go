package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// --- Hilfen ---

type syncEnv struct {
	t    *testing.T
	app  *App
	pool *pgxpool.Pool
	fake *fakeDiscogs
	uid  string
}

func setupSync(t *testing.T) *syncEnv {
	t.Helper()
	pool := testDB(t)
	app := newTestApp(t, pool)
	fake := newFakeDiscogs(t)
	app.cfg.DiscogsAPIBase = fake.srv.URL
	uid := newUUID()
	enc, err := app.cfg.EncryptString(fakeDiscogsToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO users (id, email, username, password_hash, currency, discogs_username, discogs_personal_token_enc)
		VALUES ($1, 'sync@example.invalid', 'sync', 'x', 'EUR', $2, $3)`, uid, fake.user, enc); err != nil {
		t.Fatal(err)
	}
	return &syncEnv{t: t, app: app, pool: pool, fake: fake, uid: uid}
}

type localOpts struct {
	release              int64
	artist, title        string
	media, sleeve, notes string
	shelf                string
	purchase             bool
	plays                int
	created              time.Time
	pending              *time.Time
	keepLocal            bool
}

func (e *syncEnv) addLocal(o localOpts) string {
	e.t.Helper()
	if o.artist == "" {
		o.artist = "Lokal"
	}
	if o.title == "" {
		o.title = "Album"
	}
	if o.media == "" {
		o.media = "VG+"
	}
	if o.sleeve == "" {
		o.sleeve = "VG+"
	}
	if o.created.IsZero() {
		o.created = time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	var rel any
	if o.release > 0 {
		rel = o.release
	}
	var price any
	if o.purchase {
		price = 19.99
	}
	var id string
	if err := e.pool.QueryRow(context.Background(), `
		INSERT INTO collection_items (user_id, artist, title, discogs_release_id, media_condition, sleeve_condition, notes,
			shelf_location, purchase_price, play_count, created_at, discogs_pending_since, discogs_keep_local)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id::text`,
		e.uid, o.artist, o.title, rel, o.media, o.sleeve, o.notes, o.shelf, price, o.plays, o.created, o.pending, o.keepLocal).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *syncEnv) preview(mode string) *syncJob {
	e.t.Helper()
	lock := e.app.userLock(e.uid)
	lock.Lock()
	e.app.runSyncJob(context.Background(), e.uid, mode, "manual", false, lock)
	j := e.app.getJob(e.uid)
	if j == nil || j.Phase != "vorschau" {
		e.t.Fatalf("keine Vorschau: %+v", j)
	}
	return j
}

func (e *syncEnv) apply(j *syncJob, confirmDeletes bool, word string) *httptest.ResponseRecorder {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"job_id": j.ID, "fingerprint": j.Plan.Fingerprint, "confirm_deletes": confirmDeletes, "confirm_word": word})
	rec := httptest.NewRecorder()
	e.app.handleSyncApply(rec, authed(httptest.NewRequest("POST", "/api/discogs/sync/apply", bytes.NewReader(body)), e.uid))
	return rec
}

func (e *syncEnv) mustApply(j *syncJob) {
	e.t.Helper()
	if rec := e.apply(j, false, ""); rec.Code != 200 {
		e.t.Fatalf("Einspielen: %d %s", rec.Code, rec.Body.String())
	}
}

func (e *syncEnv) autoRun() *syncJob {
	e.t.Helper()
	lock := e.app.userLock(e.uid)
	lock.Lock()
	e.app.runSyncJob(context.Background(), e.uid, syncModeSync, "auto", true, lock)
	return e.app.getJob(e.uid)
}

func (e *syncEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (e *syncEnv) str(q string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&s); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (e *syncEnv) linked() int {
	return e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_instance_id IS NOT NULL`, e.uid)
}

func day(y, m, d int) time.Time { return time.Date(y, time.Month(m), d, 12, 0, 0, 0, time.UTC) }

// --- Schreibsperre und Rate-Limit ---

func TestDiscogsWriteModeBlocksWrites(t *testing.T) {
	fake := newFakeDiscogs(t)
	app := &App{cfg: &Config{DiscogsAPIBase: fake.srv.URL, DiscogsUserAgent: "aside-test"}, httpClient: &http.Client{Timeout: 5 * time.Second}, discogsLimiter: newDiscogsLimiter()}
	da := discogsAuth{Mode: "user_token", PersonalToken: fakeDiscogsToken, DiscogsUser: fake.user}
	ctx := context.Background()
	writes := []struct{ method, url string }{
		{http.MethodPost, discogsAPIBase + "/users/x/collection/folders/1/releases/1"},
		{http.MethodPost, discogsAPIBase + "/marketplace/listings"},
		{http.MethodPut, discogsAPIBase + "/users/x/wants/1"},
		{http.MethodDelete, discogsAPIBase + "/marketplace/listings/5"},
	}
	for _, mode := range []string{"", discogsWriteOff, discogsWriteDryRun} {
		app.cfg.DiscogsWriteMode = mode
		for _, w := range writes {
			if _, _, err := app.discogsRequestJSON(ctx, w.method, w.url, map[string]string{"a": "b"}, da); !errors.Is(err, ErrDiscogsWriteBlocked) {
				t.Errorf("Modus %q, %s %s: erwartet Sperre, erhalten %v", mode, w.method, w.url, err)
			}
			if _, _, err := app.discogsRequest(ctx, w.method, w.url, da); !errors.Is(err, ErrDiscogsWriteBlocked) {
				t.Errorf("Modus %q, %s ohne Body: erwartet Sperre", mode, w.method)
			}
		}
	}
	if n := fake.writeCount(); n != 0 {
		t.Fatalf("%d Schreibzugriffe erreichten den Server", n)
	}
	// Lesen bleibt erlaubt
	app.cfg.DiscogsWriteMode = discogsWriteOff
	if _, code, err := app.discogsRequest(ctx, http.MethodGet, discogsAPIBase+"/users/"+fake.user+"/collection/fields", da); err != nil || code != 200 {
		t.Errorf("GET: %d %v", code, err)
	}
	// Nur mit on geht ein Schreibzugriff durch
	app.cfg.DiscogsWriteMode = discogsWriteOn
	if _, _, err := app.discogsRequest(ctx, http.MethodPost, writes[0].url, da); err != nil {
		t.Fatal(err)
	}
	if fake.writeCount() != 1 {
		t.Error("Modus on: Schreibzugriff erwartet")
	}
}

// Ungültige Werte für DISCOGS_WRITE_MODE gelten als off.
func TestWriteModeConfigDefaultsToOff(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x/y_test")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123")
	t.Setenv("UPLOADS_DIR", t.TempDir())
	for in, want := range map[string]string{"": "off", "ON": "on", "dry-run": "dry-run", "yes": "off", "true": "off"} {
		t.Setenv("DISCOGS_WRITE_MODE", in)
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DiscogsWriteMode != want {
			t.Errorf("DISCOGS_WRITE_MODE=%q ergibt %q, erwartet %q", in, cfg.DiscogsWriteMode, want)
		}
	}
}

func TestDiscogsLimiterWindowAndHeaders(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var slept []time.Duration
	l := newDiscogsLimiter()
	l.max = 3
	l.now = func() time.Time { return now }
	l.sleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		now = now.Add(d)
		return nil
	}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		_ = l.wait(ctx)
	}
	if len(slept) != 0 {
		t.Fatalf("zu früh gewartet: %v", slept)
	}
	_ = l.wait(ctx) // vierte Anfrage im selben Fenster
	if len(slept) != 1 || slept[0] != time.Minute {
		t.Fatalf("erwartet 1 Minute Wartezeit, erhalten %v", slept)
	}
	// Header: Limit kleiner als angenommen
	h := http.Header{}
	h.Set("X-Discogs-Ratelimit", "2")
	l.observe(h, 200)
	if l.max != 1 {
		t.Errorf("max = %d", l.max)
	}
	// 429 mit Retry-After
	h = http.Header{}
	h.Set("Retry-After", "7")
	if d := l.observe(h, http.StatusTooManyRequests); d != 7*time.Second {
		t.Errorf("Retry-After: %v", d)
	}
	slept = nil
	_ = l.wait(ctx)
	if len(slept) == 0 || slept[0] < 7*time.Second {
		t.Errorf("nach 429 nicht gewartet: %v", slept)
	}
}

func TestDiscogs429IsRetried(t *testing.T) {
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 10, "A", "B", day(2020, 1, 1), "", "", "")}
		f.send429 = 2
	})
	da := e.app.getDiscogsAuth(context.Background(), e.uid)
	snap, err := e.app.fetchDiscogsSnapshot(context.Background(), da)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Instances) != 1 {
		t.Fatalf("Exemplare: %d", len(snap.Instances))
	}
}

// --- Laden ---

func TestSnapshotPagingAndInconsistency(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	var insts []dcInstance
	for i := int64(1); i <= 7; i++ {
		insts = append(insts, fakeInstance(i, 100+i, "A", "T", day(2020, 1, int(i)), "", "", ""))
	}
	e.fake.set(func(f *fakeDiscogs) { f.instances = insts; f.perPage = 3 })
	da := e.app.getDiscogsAuth(ctx, e.uid)
	snap, err := e.app.fetchDiscogsSnapshot(ctx, da)
	if err != nil || len(snap.Instances) != 7 {
		t.Fatalf("Seiten: %v, %d", err, len(snap.Instances))
	}
	if n := e.fake.countPath("/collection/folders/0/releases"); n != 3 {
		t.Errorf("erwartet 3 Seitenabrufe, %d", n)
	}

	// Sammlung ändert sich während des Ladens (einmal): verwerfen und neu laden
	once := true
	e.fake.set(func(f *fakeDiscogs) {
		f.afterPage = func(f *fakeDiscogs, path string, page int) {
			if once && page == 1 {
				once = false
				f.instances = append(f.instances, fakeInstance(99, 999, "Neu", "Neu", day(2025, 1, 1), "", "", ""))
			}
		}
	})
	snap, err = e.app.fetchDiscogsSnapshot(ctx, da)
	if err != nil || len(snap.Instances) != 8 {
		t.Fatalf("nach Änderung beim Laden: %v, %d", err, len(snap.Instances))
	}

	// Doppelte instance_id zwischen den Seiten: dauerhaft inkonsistent
	e.fake.set(func(f *fakeDiscogs) {
		f.afterPage = nil
		f.instances = append(f.instances, f.instances[0])
	})
	if _, err := e.app.fetchDiscogsSnapshot(ctx, da); !errors.Is(err, errDiscogsInconsistent) {
		t.Fatalf("doppelte instance_id: erwartet Fehler, erhalten %v", err)
	}
}

// Abbruch mitten im Laden ändert nichts (Abnahme 2a).
func TestSyncAbortDuringLoadChangesNothing(t *testing.T) {
	e := setupSync(t)
	a := e.addLocal(localOpts{release: 101, shelf: "Regal"})
	var insts []dcInstance
	for i := int64(1); i <= 7; i++ {
		insts = append(insts, fakeInstance(i, 100+i, "A", "T", day(2020, 1, int(i)), "", "", ""))
	}
	e.fake.set(func(f *fakeDiscogs) { f.instances = insts; f.perPage = 3 })
	e.mustApply(e.preview(syncModeSync))
	before := snapshot(t, e.pool, e.uid)

	// Discogs ändert sich, aber Seite 2 schlägt beim Laden fehl
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = f.instances[2:] // zwei würden gelöscht
		f.instances = append(f.instances, fakeInstance(50, 500, "Neu", "Neu", day(2025, 1, 1), "", "", ""))
		f.failPath = "/users/" + f.user + "/collection/folders/0/releases"
		f.failPage = 2
	})
	j := e.autoRun()
	if j.Phase != "fehler" || (j.Error == nil || j.Error.Code != "sync_load_failed" || !strings.Contains(j.Error.Text, "nichts geändert")) {
		t.Fatalf("erwartet Fehler, erhalten %+v", j)
	}
	compareSnapshots(t, "nach Abbruch", before, snapshot(t, e.pool, e.uid))
	if e.str(`SELECT last_error FROM discogs_sync_state WHERE user_id = $1`, e.uid) == "" {
		t.Error("Fehler nicht im Status vermerkt")
	}
	if e.str(`SELECT shelf_location FROM collection_items WHERE id = $1`, a) != "Regal" {
		t.Error("lokale Daten verändert")
	}
	// Auch die Vorschau scheitert sauber
	lock := e.app.userLock(e.uid)
	lock.Lock()
	e.app.runSyncJob(context.Background(), e.uid, syncModeSync, "manual", false, lock)
	if e.app.getJob(e.uid).Phase != "fehler" {
		t.Error("Vorschau trotz Ladefehler")
	}
}

// --- Erster Abgleich, Duplikate, lokale Daten (Abnahme 2a) ---

func TestSyncInitialMatchingDuplicatesAndLocalData(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()

	A := e.addLocal(localOpts{release: 100, title: "A", media: "VG", sleeve: "VG", shelf: "Regal A"})
	B := e.addLocal(localOpts{release: 200, title: "B", plays: 5})
	C := e.addLocal(localOpts{release: 300, title: "C", media: "NM", sleeve: "VG+", notes: "Erstpressung", shelf: "Regal C", purchase: true})
	D := e.addLocal(localOpts{release: 400, title: "D", media: "VG", sleeve: "VG", shelf: "Regal D"})
	E := e.addLocal(localOpts{release: 500, title: "E", shelf: "Regal E"})
	G := e.addLocal(localOpts{title: "Ohne Release"})
	// Foto und Playlist für A
	if _, err := e.pool.Exec(ctx, `INSERT INTO item_photos (item_id, user_id, filename) VALUES ($1, $2, $3)`, A, e.uid, e.uid+"/a.jpg"); err != nil {
		t.Fatal(err)
	}
	ids, _ := json.Marshal([]string{A})
	if _, err := e.pool.Exec(ctx, `INSERT INTO playlists (user_id, name, item_ids) VALUES ($1, 'Lieblinge', $2::jsonb)`, e.uid, string(ids)); err != nil {
		t.Fatal(err)
	}

	e.fake.set(func(f *fakeDiscogs) {
		f.perPage = 3
		f.instances = []dcInstance{
			fakeInstance(1001, 100, "Band", "A", day(2021, 1, 1), "Very Good Plus (VG+)", "Very Good Plus (VG+)", ""),
			fakeInstance(2001, 200, "Band", "B", day(2020, 1, 1), "Very Good (VG)", "Very Good (VG)", ""),
			fakeInstance(2002, 200, "Band", "B", day(2022, 1, 1), "Near Mint (NM or M-)", "Very Good Plus (VG+)", ""),
			fakeInstance(3001, 300, "Band", "C", day(2019, 1, 1), "Near Mint (NM or M-)", "Very Good Plus (VG+)", "Erstpressung"),
			fakeInstance(3002, 300, "Band", "C", day(2023, 1, 1), "Very Good (VG)", "Very Good (VG)", ""),
			fakeInstance(4001, 400, "Band", "D", day(2018, 1, 1), "Mint (M)", "Mint (M)", ""),
			fakeInstance(4002, 400, "Band", "D", day(2024, 1, 1), "Very Good Plus (VG+)", "Mint (M)", ""),
			fakeInstance(6001, 600, "Band", "F", day(2024, 6, 1), "", "", ""),
		}
		f.instances[7].Notes = append(f.instances[7].Notes, dcNote{FieldID: 4, Value: "Rot marmoriert"})
		f.instances[7].Rating = 4
		f.instances[7].FolderID = 7
	})

	// Vorschau ändert nichts
	before := snapshot(t, e.pool, e.uid)
	j := e.preview(syncModeSync)
	compareSnapshots(t, "Vorschau", before, snapshot(t, e.pool, e.uid))
	p := j.Plan
	reasons := map[string]string{}
	for _, u := range p.Updates {
		reasons[u.ItemID] = u.Match.Code
	}
	if reasons[A] != "match_only_copy" || reasons[B] != "match_newest" || reasons[C] != "match_condition_notes" {
		t.Errorf("Zuordnungsgründe: %v", reasons)
	}
	if len(p.Creates) != 3 || len(p.Issues) != 1 || p.Issues[0].ReleaseID != 400 || len(p.Issues[0].Instances) != 2 {
		t.Fatalf("Plan: %d neu, Fälle %+v", len(p.Creates), p.Issues)
	}
	if len(p.LocalOnly) != 2 {
		t.Errorf("nur lokal: %+v", p.LocalOnly)
	}
	// Automatik erst nach bestätigter Vorschau
	if e.count(`SELECT COUNT(*) FROM discogs_sync_state WHERE user_id = $1 AND auto_enabled`, e.uid) != 0 {
		t.Error("Automatik vor Bestätigung aktiv")
	}
	e.mustApply(j)
	if e.count(`SELECT COUNT(*) FROM discogs_sync_state WHERE user_id = $1 AND auto_enabled`, e.uid) != 1 {
		t.Error("Automatik nach Bestätigung nicht aktiv")
	}
	files, _ := e.app.listUserBackups(e.uid)
	if len(files) != 1 || !strings.HasPrefix(files[0].Name, "aside-vor-abgleich-") {
		t.Errorf("Sicherung vor dem Abgleich fehlt: %+v", files)
	}

	// B nimmt das neueste Exemplar (2002), 2001 wird neu angelegt: Duplikat
	if e.str(`SELECT discogs_instance_id::text FROM collection_items WHERE id = $1`, B) != "2002" {
		t.Error("B falsch zugeordnet")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_release_id = 200`, e.uid) != 2 {
		t.Error("Duplikat von B fehlt")
	}
	if e.str(`SELECT discogs_instance_id::text FROM collection_items WHERE id = $1`, C) != "3001" {
		t.Error("C falsch zugeordnet")
	}
	// D ist unklar: nicht zugeordnet, nichts angelegt
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_release_id = 400`, e.uid) != 1 {
		t.Error("bei unklarem Fall wurde angelegt")
	}
	// Lokale Daten bleiben, Discogs-Werte kommen an
	var shelf, media, title string
	_ = e.pool.QueryRow(ctx, `SELECT shelf_location, media_condition, title FROM collection_items WHERE id = $1`, A).Scan(&shelf, &media, &title)
	if shelf != "Regal A" || media != "VG+" {
		t.Errorf("A: Standort %q, Zustand %q", shelf, media)
	}
	if e.count(`SELECT COUNT(*) FROM item_photos WHERE item_id = $1`, A) != 1 {
		t.Error("Foto von A verloren")
	}
	if e.count(`SELECT COUNT(*) FROM playlists WHERE user_id = $1 AND item_ids @> jsonb_build_array($2::text)`, e.uid, A) != 1 {
		t.Error("Playlist von A verloren")
	}
	if e.count(`SELECT play_count FROM collection_items WHERE id = $1`, B) != 5 {
		t.Error("Abspielzähler von B verloren")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1 AND purchase_price = 19.99`, C) != 1 {
		t.Error("Kaufdaten von C verloren")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = ANY($1::uuid[]) AND discogs_local_only_since IS NOT NULL`, []string{E, G}) != 2 {
		t.Error("E und G nicht als „nicht bei Discogs“ markiert")
	}
	var f6 string
	_ = e.pool.QueryRow(ctx, `SELECT discogs_fields->>'4' || '|' || discogs_rating || '|' || discogs_folder_id FROM collection_items WHERE discogs_instance_id = 6001`).Scan(&f6)
	if f6 != "Rot marmoriert|4|7" {
		t.Errorf("eigenes Feld, Bewertung, Ordner: %q", f6)
	}

	// Zweiter Lauf ändert nichts
	before = snapshot(t, e.pool, e.uid)
	j = e.preview(syncModeSync)
	if n := j.Plan.changeCount(); n != 0 {
		t.Fatalf("zweiter Lauf: %d Änderungen: %+v", n, j.Plan.Updates)
	}
	e.mustApply(j)
	compareSnapshots(t, "zweiter Lauf", before, snapshot(t, e.pool, e.uid))

	// Unklaren Fall D entscheiden: 4001 gehört zu D, 4002 wird danach neu angelegt
	body, _ := json.Marshal(map[string]any{"instance_id": 4001, "item_id": D})
	rec := httptest.NewRecorder()
	e.app.handleSyncDecision(rec, authed(httptest.NewRequest("POST", "/", bytes.NewReader(body)), e.uid))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	e.autoRun()
	if e.str(`SELECT discogs_instance_id::text FROM collection_items WHERE id = $1`, D) != "4001" {
		t.Error("Entscheidung nicht übernommen")
	}
	if e.str(`SELECT shelf_location FROM collection_items WHERE id = $1`, D) != "Regal D" {
		t.Error("Standort von D verloren")
	}

	// Abnahme: Anzahl wie Discogs, Duplikate vorhanden, weiterer Lauf ändert nichts
	if got := e.linked(); got != 8 {
		t.Errorf("verknüpfte Exemplare %d, Discogs 8", got)
	}
	if e.count(`SELECT COUNT(*) FROM (SELECT discogs_release_id FROM collection_items WHERE user_id = $1 AND discogs_instance_id IS NOT NULL GROUP BY 1 HAVING COUNT(*) > 1) d`, e.uid) != 3 {
		t.Error("erwartet 3 Releases mit Duplikaten")
	}
	before = snapshot(t, e.pool, e.uid)
	j = e.autoRun()
	if j.Phase != "fertig" || j.Plan.changeCount() != 0 {
		t.Errorf("letzter Lauf: %s, %d Änderungen", j.Phase, j.Plan.changeCount())
	}
	compareSnapshots(t, "letzter Lauf", before, snapshot(t, e.pool, e.uid))
	if e.count(`SELECT COUNT(*) FROM discogs_match_decisions WHERE user_id = $1`, e.uid) != 0 {
		t.Error("Entscheidung nicht verbraucht")
	}
	if e.fake.writeCount() != 0 {
		t.Error("Schreibzugriff zu Discogs")
	}
}

// Als „nicht bei Discogs“ markierte Exemplare werden später nur vorgeschlagen.
func TestLocalOnlyIsSuggestedNotAutoMatched(t *testing.T) {
	e := setupSync(t)
	E := e.addLocal(localOpts{release: 500})
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 100, "X", "Y", day(2020, 1, 1), "", "", "")}
	})
	e.mustApply(e.preview(syncModeSync))
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1 AND discogs_local_only_since IS NOT NULL`, E) != 1 {
		t.Fatal("nicht markiert")
	}
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = append(f.instances, fakeInstance(5001, 500, "X", "E", day(2025, 1, 1), "", "", ""))
	})
	j := e.autoRun()
	if len(j.Plan.Issues) != 1 || j.Plan.Issues[0].Reason.Code != "issue_flagged" {
		t.Fatalf("Vorschlag erwartet: %+v", j.Plan.Issues)
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_release_id = 500`, e.uid) != 1 {
		t.Error("doppelt angelegt statt vorgeschlagen")
	}
}

// --- Löschen, Schwelle, Papierkorb ---

func TestSyncDeleteRulesAndTrash(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	var insts []dcInstance
	for i := int64(1); i <= 9; i++ {
		insts = append(insts, fakeInstance(i, 100+i, "A", "T", day(2020, 1, int(i)), "", "", ""))
	}
	e.fake.set(func(f *fakeDiscogs) { f.instances = insts })
	e.mustApply(e.preview(syncModeSync))
	if e.linked() != 9 {
		t.Fatal("Ausgangslage")
	}
	first := e.str(`SELECT id::text FROM collection_items WHERE discogs_instance_id = 1`)
	_, _ = e.pool.Exec(ctx, `UPDATE collection_items SET shelf_location = 'Kiste' WHERE id = $1`, first)
	_, _ = e.pool.Exec(ctx, `INSERT INTO item_photos (item_id, user_id, filename) VALUES ($1, $2, 'x.jpg')`, first, e.uid)

	// Ein Exemplar verschwindet: wird gelöscht und landet im Papierkorb
	e.fake.set(func(f *fakeDiscogs) { f.instances = f.instances[1:] })
	e.autoRun()
	if e.linked() != 8 || e.count(`SELECT COUNT(*) FROM trash_items WHERE user_id = $1`, e.uid) != 1 {
		t.Fatal("Löschen in den Papierkorb fehlgeschlagen")
	}

	// Papierkorb: wiederherstellen samt Foto, ohne Discogs-Verknüpfung
	trashID := e.str(`SELECT id::text FROM trash_items WHERE user_id = $1`, e.uid)
	req := authed(httptest.NewRequest("POST", "/api/trash/"+trashID+"/restore", nil), e.uid)
	req.SetPathValue("id", trashID)
	rec := httptest.NewRecorder()
	e.app.handleRestoreTrash(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var shelf string
	var inst *int64
	var localOnly *time.Time
	_ = e.pool.QueryRow(ctx, `SELECT shelf_location, discogs_instance_id, discogs_local_only_since FROM collection_items WHERE id = $1`, first).Scan(&shelf, &inst, &localOnly)
	if shelf != "Kiste" || inst != nil || localOnly == nil || e.count(`SELECT COUNT(*) FROM item_photos WHERE item_id = $1`, first) != 1 {
		t.Errorf("Wiederherstellung: %q %v %v", shelf, inst, localOnly)
	}
	// Ein weiterer Lauf löscht das wiederhergestellte Exemplar nicht
	e.autoRun()
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1`, first) != 1 {
		t.Error("wiederhergestelltes Exemplar wieder gelöscht")
	}

	// Sechs verschwinden auf einmal: nicht automatisch löschen
	e.fake.set(func(f *fakeDiscogs) { f.instances = f.instances[6:] })
	j := e.autoRun()
	if j.Plan.DeleteBlocked == nil || j.Plan.DeleteBlocked.Code != "delete_blocked_many" || e.linked() != 8 {
		t.Fatalf("Schwelle greift nicht: %v, %d", j.Plan.DeleteBlocked, e.linked())
	}
	// Nach Bestätigung
	j = e.preview(syncModeSync)
	if rec := e.apply(j, true, ""); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.linked() != 2 {
		t.Errorf("nach Bestätigung: %d", e.linked())
	}

	// Discogs meldet 0: nie automatisch löschen, auch nicht mit Bestätigung
	e.fake.set(func(f *fakeDiscogs) { f.instances = nil })
	e.autoRun()
	j = e.preview(syncModeSync)
	if rec := e.apply(j, true, ""); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.linked() != 2 {
		t.Errorf("bei 0 Exemplaren gelöscht: %d übrig", e.linked())
	}

	// Papierkorb wird nach 30 Tagen geleert
	_, _ = e.pool.Exec(ctx, `UPDATE trash_items SET created_at = NOW() - INTERVAL '31 days' WHERE user_id = $1`, e.uid)
	e.app.discogsSchedulerTick(ctx, time.Now())
	if e.count(`SELECT COUNT(*) FROM trash_items WHERE user_id = $1`, e.uid) != 0 {
		t.Error("Papierkorb nicht geleert")
	}
}

// --- Planer ---

func TestSchedulerRunsOnlyWhenEnabledAndDue(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 100, "A", "T", day(2020, 1, 1), "", "", "")}
	})
	e.app.discogsSchedulerTick(ctx, time.Now())
	if e.linked() != 0 {
		t.Fatal("Automatik ohne bestätigte Vorschau")
	}
	e.mustApply(e.preview(syncModeSync))
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = append(f.instances, fakeInstance(2, 200, "B", "T", day(2021, 1, 1), "", "", ""))
	})
	e.app.discogsSchedulerTick(ctx, time.Now())
	if e.linked() != 1 {
		t.Fatal("Lauf vor Ablauf von 4 Stunden")
	}
	e.app.discogsSchedulerTick(ctx, time.Now().Add(4*time.Hour+time.Minute))
	if e.linked() != 2 {
		t.Fatal("fälliger Lauf nicht ausgeführt")
	}
}

// --- Neu einlesen und Alles verwerfen ---

func TestReimportKeepsLocalDataAndIDs(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	A := e.addLocal(localOpts{release: 100, shelf: "Regal A", purchase: true})
	L := e.addLocal(localOpts{release: 900, shelf: "Nur lokal"})
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 100, "Band", "Titel", day(2020, 1, 1), "Mint (M)", "", "")}
	})
	e.mustApply(e.preview(syncModeSync))
	// Discogs-Wert lokal verfälscht, lokale Daten gesetzt
	_, _ = e.pool.Exec(ctx, `UPDATE collection_items SET title = 'Verfälscht', discogs_fields = '{"99":"alt"}' WHERE id = $1`, A)

	j := e.preview(syncModeReimport)
	found := false
	for _, lo := range j.Plan.LocalOnly {
		if lo.Local.ItemID == L {
			found = true
		}
	}
	if !found {
		t.Error("nur lokales Exemplar nicht einzeln aufgelistet")
	}
	e.mustApply(j)
	var title, shelf, fields string
	_ = e.pool.QueryRow(ctx, `SELECT title, shelf_location, discogs_fields::text FROM collection_items WHERE id = $1`, A).Scan(&title, &shelf, &fields)
	if title != "Titel" || shelf != "Regal A" || fields != `{"1": "Mint (M)"}` {
		t.Errorf("Neu einlesen: %q %q %s", title, shelf, fields)
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1`, L) != 1 {
		t.Error("nur lokales Exemplar gelöscht")
	}
	files, _ := e.app.listUserBackups(e.uid)
	if !strings.HasPrefix(files[0].Name, "aside-vor-neueinlesen-") {
		t.Errorf("Sicherung fehlt: %+v", files)
	}
}

func TestDiscardAll(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	A := e.addLocal(localOpts{release: 100, shelf: "Regal A"})
	e.addLocal(localOpts{release: 900})
	photo := filepath.Join(e.app.cfg.UploadsDir, e.uid, "a.jpg")
	_ = os.MkdirAll(filepath.Dir(photo), 0o700)
	_ = os.WriteFile(photo, []byte("jpg"), 0o600)
	_, _ = e.pool.Exec(ctx, `INSERT INTO item_photos (item_id, user_id, filename) VALUES ($1, $2, $3)`, A, e.uid, e.uid+"/a.jpg")
	_, _ = e.pool.Exec(ctx, `INSERT INTO playlists (user_id, name) VALUES ($1, 'P')`, e.uid)
	_, _ = e.pool.Exec(ctx, `INSERT INTO wantlist_items (user_id, artist, title) VALUES ($1, 'W', 'Wunsch')`, e.uid)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{
			fakeInstance(1, 100, "Band", "A", day(2020, 1, 1), "", "", ""),
			fakeInstance(2, 100, "Band", "A", day(2021, 1, 1), "", "", ""),
			fakeInstance(3, 300, "Band", "C", day(2022, 1, 1), "", "", ""),
		}
	})
	j := e.preview(syncModeDiscard)
	if j.Plan.DiscardPlaylists != 1 || j.Plan.DiscardPhotos != 1 || len(j.Plan.LocalOnly) != 2 || len(j.Plan.Deletes) != 2 {
		t.Fatalf("Vorschau: %+v", j.Plan)
	}
	if rec := e.apply(j, false, "verwerfen"); rec.Code != http.StatusBadRequest {
		t.Fatalf("ohne Bestätigungswort: %d", rec.Code)
	}
	if rec := e.apply(j, false, "VERWERFEN"); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1`, e.uid) != 3 || e.linked() != 3 {
		t.Error("Anzahl nach Verwerfen")
	}
	if e.count(`SELECT COUNT(*) FROM playlists WHERE user_id = $1`, e.uid) != 0 || e.count(`SELECT COUNT(*) FROM item_photos WHERE user_id = $1`, e.uid) != 0 {
		t.Error("Playlists oder Foto-Zeilen übrig")
	}
	if !fileExists(photo) {
		t.Error("Fotodatei gelöscht")
	}
	if e.count(`SELECT COUNT(*) FROM wantlist_items WHERE user_id = $1`, e.uid) != 1 {
		t.Error("Wantlist verändert")
	}
	if e.count(`SELECT COUNT(*) FROM trash_items WHERE user_id = $1`, e.uid) != 0 {
		t.Error("Verworfenes im Papierkorb")
	}
	if e.str(`SELECT discogs_personal_token_enc FROM users WHERE id = $1`, e.uid) == "" {
		t.Error("Discogs-Token verloren")
	}
	files, _ := e.app.listUserBackups(e.uid)
	if len(files) == 0 || !strings.HasPrefix(files[0].Name, "aside-vor-verwerfen-") {
		t.Errorf("Sicherung fehlt: %+v", files)
	}
}

func TestApplyRejectsChangedState(t *testing.T) {
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 100, "A", "T", day(2020, 1, 1), "", "", "")}
	})
	j := e.preview(syncModeSync)
	e.addLocal(localOpts{release: 100, shelf: "neu dazwischen"})
	if rec := e.apply(j, false, ""); rec.Code != http.StatusConflict {
		t.Fatalf("erwartet 409, erhalten %d %s", rec.Code, rec.Body.String())
	}
	if e.linked() != 0 {
		t.Error("trotz Konflikt eingespielt")
	}
}

// --- Wantlist ---

func TestWantlistSync(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	var w900, w901 string
	_ = e.pool.QueryRow(ctx, `INSERT INTO wantlist_items (user_id, artist, title, discogs_release_id, priority, target_price) VALUES ($1,'x','alt',900,'high',25) RETURNING id::text`, e.uid).Scan(&w900)
	_ = e.pool.QueryRow(ctx, `INSERT INTO wantlist_items (user_id, artist, title, discogs_release_id) VALUES ($1,'x','manuell',901) RETURNING id::text`, e.uid).Scan(&w901)
	e.fake.set(func(f *fakeDiscogs) {
		f.wants = []dcWant{fakeWant(900, "Neunhundert", "dringend", 5), fakeWant(902, "Neu", "", 0)}
	})
	e.mustApply(e.preview(syncModeSync))
	var title, notes, prio string
	_ = e.pool.QueryRow(ctx, `SELECT title, discogs_notes, priority FROM wantlist_items WHERE id = $1`, w900).Scan(&title, &notes, &prio)
	if title != "Neunhundert" || notes != "dringend" || prio != "high" {
		t.Errorf("Wantlist-Update: %q %q %q", title, notes, prio)
	}
	if e.count(`SELECT COUNT(*) FROM wantlist_items WHERE user_id = $1`, e.uid) != 3 {
		t.Error("Wantlist-Anzahl")
	}
	// Zweiter Lauf ändert nichts
	if j := e.preview(syncModeSync); j.Plan.changeCount() != 0 {
		t.Errorf("zweiter Lauf: %d", j.Plan.changeCount())
	}
	// 900 verschwindet bei Discogs: lokal in den Papierkorb, 901 (nie bei Discogs) bleibt
	e.fake.set(func(f *fakeDiscogs) { f.wants = f.wants[1:] })
	e.autoRun()
	if e.count(`SELECT COUNT(*) FROM wantlist_items WHERE id = $1`, w900) != 0 || e.count(`SELECT COUNT(*) FROM wantlist_items WHERE id = $1`, w901) != 1 {
		t.Error("Wantlist-Löschregeln")
	}
	if e.count(`SELECT COUNT(*) FROM trash_items WHERE kind = 'wantlist_item'`) != 1 {
		t.Error("Wantlist-Eintrag nicht im Papierkorb")
	}
}

// --- Feldzuordnung ---

func TestFieldMapByNameAndMissing(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	A := e.addLocal(localOpts{release: 100, media: "G", sleeve: "G", notes: "lokal"})
	e.fake.set(func(f *fakeDiscogs) {
		f.fields[0].Name = "Zustand Platte"
		f.fields[1].Name = "Zustand Cover"
		f.fields[2].Name = "Bemerkung"
		f.instances = []dcInstance{fakeInstance(1, 100, "A", "T", day(2020, 1, 1), "Mint (M)", "Mint (M)", "von Discogs")}
	})
	j := e.preview(syncModeSync)
	if len(j.Plan.FieldMap.Missing) != 3 {
		t.Fatalf("fehlende Felder: %v", j.Plan.FieldMap.Missing)
	}
	e.mustApply(j)
	var media, notes string
	_ = e.pool.QueryRow(ctx, `SELECT media_condition, notes FROM collection_items WHERE id = $1`, A).Scan(&media, &notes)
	if media != "G" || notes != "lokal" {
		t.Errorf("ohne Zuordnung überschrieben: %q %q", media, notes)
	}
	// In den Einstellungen zuordnen
	rec := httptest.NewRecorder()
	e.app.handleSetFieldMap(rec, authed(httptest.NewRequest("PUT", "/", strings.NewReader(`{"media":1,"sleeve":2,"notes":3}`)), e.uid))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	e.autoRun()
	_ = e.pool.QueryRow(ctx, `SELECT media_condition, notes FROM collection_items WHERE id = $1`, A).Scan(&media, &notes)
	if media != "M" || notes != "von Discogs" {
		t.Errorf("mit Zuordnung: %q %q", media, notes)
	}
}

// --- Sperre der Discogs-Felder ---

func TestLockedFieldsForLinkedItems(t *testing.T) {
	e := setupSync(t)
	A := e.addLocal(localOpts{release: 100})
	U := e.addLocal(localOpts{title: "Unverknüpft"})
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 100, "A", "T", day(2020, 1, 1), "Mint (M)", "Mint (M)", "Discogs-Notiz")}
	})
	e.mustApply(e.preview(syncModeSync))

	get := func(id string) CollectionItem {
		row := e.pool.QueryRow(context.Background(), `SELECT `+selectItemCols+` FROM collection_items WHERE id = $1`, id)
		it, err := scanCollectionRow(row)
		if err != nil {
			t.Fatal(err)
		}
		return *it
	}
	put := func(id string, it CollectionItem) int {
		b, _ := json.Marshal(it)
		req := authed(httptest.NewRequest("PUT", "/api/collection/"+id, bytes.NewReader(b)), e.uid)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		e.app.handleUpdateItem(rec, req)
		return rec.Code
	}
	it := get(A)
	it.ShelfLocation = "Neu"
	if code := put(A, it); code != 200 {
		t.Errorf("lokales Feld ändern: %d", code)
	}
	for name, mod := range map[string]func(c *CollectionItem){
		"Zustand": func(c *CollectionItem) { c.MediaCondition = "G" },
		"Hülle":   func(c *CollectionItem) { c.SleeveCondition = "G" },
		"Notizen": func(c *CollectionItem) { c.Notes = "anders" },
		"Release": func(c *CollectionItem) { x := int64(5); c.DiscogsReleaseID = &x },
	} {
		c := get(A)
		mod(&c)
		if code := put(A, c); code != http.StatusConflict {
			t.Errorf("%s ändern: erwartet 409, erhalten %d", name, code)
		}
	}
	if get(A).MediaCondition != "M" {
		t.Error("Zustand trotz Sperre geändert")
	}
	u := get(U)
	u.MediaCondition, u.Notes = "G", "frei"
	if code := put(U, u); code != 200 {
		t.Errorf("unverknüpftes Exemplar: %d", code)
	}
	// Löschen und Release neu verknüpfen gesperrt
	req := authed(httptest.NewRequest("DELETE", "/", nil), e.uid)
	req.SetPathValue("id", A)
	rec := httptest.NewRecorder()
	e.app.handleDeleteItem(rec, req)
	if rec.Code != http.StatusConflict {
		t.Errorf("Löschen verknüpft: %d", rec.Code)
	}
	// Mehrfachbearbeitung ändert nur Standort und Gruppen
	body := `{"item_ids":["` + A + `"],"shelf_location":"Kiste","add_circle":"Lounge"}`
	rec = httptest.NewRecorder()
	e.app.handleBulkUpdateItems(rec, authed(httptest.NewRequest("POST", "/", strings.NewReader(body)), e.uid))
	if rec.Code != 200 || get(A).MediaCondition != "M" || get(A).Notes != "Discogs-Notiz" {
		t.Errorf("Mehrfachbearbeitung: %d", rec.Code)
	}
}

// --- Wiederherstellung und Abgleich ---

func TestRestoreResetsAutoSyncAndKeepsMissingTables(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 100, "A", "T", day(2020, 1, 1), "", "", "")}
	})
	e.mustApply(e.preview(syncModeSync))
	bf, err := buildBackup(ctx, e.pool, e.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Datei im Format 1: ohne die neuen Tabellen
	bf.FormatVersion = 1
	for _, tbl := range []string{"discogs_folders", "discogs_fields", "trash_items"} {
		delete(bf.Tables, tbl)
	}
	data, _ := marshalBackup(bf)
	_, _ = e.pool.Exec(ctx, `INSERT INTO trash_items (user_id, kind, item_id, data) VALUES ($1, 'collection_item', gen_random_uuid(), '{}')`, e.uid)
	folders := e.count(`SELECT COUNT(*) FROM discogs_folders WHERE user_id = $1`, e.uid)

	rec := httptest.NewRecorder()
	e.app.handleRestorePreview(rec, authed(httptest.NewRequest("POST", "/", bytes.NewReader(data)), e.uid))
	var prev RestorePreview
	_ = json.Unmarshal(rec.Body.Bytes(), &prev)
	notIn := 0
	for _, tp := range prev.Tables {
		if tp.NotInBackup {
			notIn++
		}
	}
	if notIn != 3 {
		t.Errorf("Vorschau zeigt fehlende Tabellen nicht: %+v", prev.Tables)
	}
	rec = httptest.NewRecorder()
	e.app.handleRestore(rec, authed(httptest.NewRequest("POST", "/", bytes.NewReader(data)), e.uid))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.count(`SELECT COUNT(*) FROM trash_items WHERE user_id = $1`, e.uid) != 1 || e.count(`SELECT COUNT(*) FROM discogs_folders WHERE user_id = $1`, e.uid) != folders {
		t.Error("fehlende Tabellen wurden verändert")
	}
	if e.count(`SELECT COUNT(*) FROM discogs_sync_state WHERE user_id = $1 AND auto_enabled`, e.uid) != 0 {
		t.Error("Automatik nach Wiederherstellung noch aktiv")
	}
	rec = httptest.NewRecorder()
	e.app.handleSyncRun(rec, authed(httptest.NewRequest("POST", "/", nil), e.uid))
	if rec.Code != http.StatusConflict {
		t.Errorf("Jetzt abgleichen ohne neue Vorschau: %d", rec.Code)
	}
}

// Abgleich und Wiederherstellung laufen nie gleichzeitig.
func TestSyncAndRestoreAreExclusive(t *testing.T) {
	e := setupSync(t)
	lock := e.app.userLock(e.uid)
	lock.Lock()
	defer lock.Unlock()
	rec := httptest.NewRecorder()
	e.app.handleRestore(rec, authed(httptest.NewRequest("POST", "/", strings.NewReader(`{}`)), e.uid))
	if rec.Code != http.StatusConflict {
		t.Errorf("Wiederherstellung während Abgleich: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	e.app.handleSyncPreview(rec, authed(httptest.NewRequest("POST", "/", strings.NewReader(`{"mode":"sync"}`)), e.uid))
	if rec.Code != http.StatusConflict {
		t.Errorf("zweiter Abgleich: %d", rec.Code)
	}
}

// Status- und Plan-Endpunkt liefern, was die Oberfläche erwartet.
func TestSyncStatusAndPlanEndpoints(t *testing.T) {
	e := setupSync(t)
	e.addLocal(localOpts{release: 100, shelf: "R"})
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{
			fakeInstance(1, 100, "A", "T", day(2020, 1, 1), "", "", ""),
			fakeInstance(2, 100, "A", "T", day(2021, 1, 1), "", "", ""),
		}
	})
	j := e.preview(syncModeSync)
	get := func(h http.HandlerFunc) map[string]any {
		rec := httptest.NewRecorder()
		h(rec, authed(httptest.NewRequest("GET", "/", nil), e.uid))
		if rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return m
	}
	st := get(e.app.handleSyncStatus)
	job, _ := st["job"].(map[string]any)
	if st["connected"] != true || st["write_mode"] != "off" || job["phase"] != "vorschau" || job["fingerprint"] != j.Plan.Fingerprint {
		t.Errorf("Status: %v", st)
	}
	if counts, _ := job["counts"].(map[string]any); counts["issues"] != float64(1) {
		t.Errorf("Zähler: %v", job["counts"])
	}
	pl := get(e.app.handleSyncPlan)
	plan, _ := pl["plan"].(map[string]any)
	issues, _ := plan["issues"].([]any)
	if pl["job_id"] != j.ID || len(issues) != 1 {
		t.Errorf("Plan: %v", pl)
	}
	e.mustApply(j)
	st = get(e.app.handleSyncStatus)
	if st["auto_enabled"] != true || st["stale"] != false || st["last_run"] == nil || len(st["fields"].([]any)) != 4 {
		t.Errorf("Status nach Einspielen: %v", st)
	}
}

// --- Review PR #2 ---

// Entscheidungen werden in fester Reihenfolge verarbeitet: Plan und
// Prüfsumme sind bei gleicher Eingabe immer gleich (reine Funktion).
func TestPlanDeterministicWithDecisions(t *testing.T) {
	snap := &discogsSnapshot{Fields: newFakeDiscogs(t).fields}
	var local []localItem
	decisions := map[int64]string{}
	for i := int64(1); i <= 5; i++ {
		rid := 100 + i
		// je Release zwei Discogs-Exemplare und ein lokales mit Standort: unklar ohne Entscheidung
		snap.Instances = append(snap.Instances,
			fakeInstance(i*10+1, rid, "A", "T", day(2020, 1, int(i)), "Mint (M)", "", ""),
			fakeInstance(i*10+2, rid, "A", "T", day(2021, 1, int(i)), "Very Good (VG)", "", ""))
		id := newUUID()
		r := rid
		local = append(local, localItem{ID: id, CreatedAt: day(2019, 1, 1), ShelfLocation: "Regal", LocalData: []string{"Standort"},
			Owned: ownedFields{ReleaseID: &r, Artist: "A", Title: "T", MediaCondition: "G", Genres: []string{}, Styles: []string{}, Fields: map[string]string{}}})
		decisions[i*10+1] = id
	}
	// Zwei Entscheidungen für dasselbe lokale Exemplar: Ergebnis darf nicht zufällig sein
	decisions[22] = local[0].ID
	fm := resolveFieldMap(snap.Fields, nil)
	in := planInput{Mode: syncModeSync, Snap: snap, Local: local, Decisions: decisions, FieldMap: fm}
	first := computePlan(in)
	if len(first.Updates) != 5 || len(first.Issues) != 0 {
		t.Fatalf("Entscheidungen nicht übernommen: %d Updates, %d Fälle", len(first.Updates), len(first.Issues))
	}
	for k := 0; k < 100; k++ {
		p := computePlan(in)
		if p.Fingerprint != first.Fingerprint {
			t.Fatalf("Lauf %d: Prüfsumme %s statt %s", k, p.Fingerprint, first.Fingerprint)
		}
		for i := range p.Updates {
			if p.Updates[i].ItemID != first.Updates[i].ItemID || p.Updates[i].InstanceID != first.Updates[i].InstanceID {
				t.Fatalf("Lauf %d: Reihenfolge der Updates weicht ab", k)
			}
		}
	}
}

// Mehrere Entscheidungen über HTTP speichern, Vorschau, Übernehmen klappt.
func TestMultipleDecisionsPreviewAndApply(t *testing.T) {
	e := setupSync(t)
	var locals []string
	var insts []dcInstance
	for i := int64(1); i <= 5; i++ {
		rid := 100 + i
		locals = append(locals, e.addLocal(localOpts{release: rid, media: "G", shelf: "Keller / Regal 2"}))
		insts = append(insts,
			fakeInstance(i*10+1, rid, "A", "T", day(2020, 1, int(i)), "Mint (M)", "", ""),
			fakeInstance(i*10+2, rid, "A", "T", day(2021, 1, int(i)), "Very Good (VG)", "", ""))
	}
	e.fake.set(func(f *fakeDiscogs) { f.instances = insts })
	j := e.preview(syncModeSync)
	if len(j.Plan.Issues) != 5 {
		t.Fatalf("erwartet 5 unklare Fälle, %d", len(j.Plan.Issues))
	}
	if loc := j.Plan.Issues[0].LocalItems[0].ShelfLocation; loc != "Keller / Regal 2" {
		t.Errorf("Standort im unklaren Fall: %q", loc)
	}
	e.mustApply(j)
	for round := 0; round < 3; round++ {
		// Entscheidungen für alle fünf Fälle, dazu eine „neu anlegen“
		for i, id := range locals {
			body, _ := json.Marshal(map[string]any{"instance_id": int64(i+1)*10 + 1, "item_id": id})
			rec := httptest.NewRecorder()
			e.app.handleSyncDecision(rec, authed(httptest.NewRequest("POST", "/", bytes.NewReader(body)), e.uid))
			if rec.Code != 200 {
				t.Fatal(rec.Body.String())
			}
		}
		j = e.preview(syncModeSync)
		if len(j.Plan.Issues) != 0 && round == 0 {
			t.Fatalf("Fälle trotz Entscheidungen: %+v", j.Plan.Issues)
		}
		if rec := e.apply(j, false, ""); rec.Code != 200 {
			t.Fatalf("Runde %d: Übernehmen %d %s", round, rec.Code, rec.Body.String())
		}
	}
	if e.linked() != 10 {
		t.Errorf("verknüpft %d, erwartet 10", e.linked())
	}
	for i, id := range locals {
		if got := e.str(`SELECT discogs_instance_id::text FROM collection_items WHERE id = $1`, id); got != strconv.Itoa((i+1)*10+1) {
			t.Errorf("lokales Exemplar %d: Instanz %s", i, got)
		}
	}
}

// „Alles verwerfen“ ist gesperrt, wenn Discogs 0 Exemplare meldet.
func TestDiscardRefusedWhenDiscogsEmpty(t *testing.T) {
	e := setupSync(t)
	e.addLocal(localOpts{release: 100, shelf: "R"})
	e.fake.set(func(f *fakeDiscogs) { f.instances = nil })
	before := snapshot(t, e.pool, e.uid)
	j := e.preview(syncModeDiscard)
	if j.Plan.DeleteBlocked == nil || j.Plan.DeleteBlocked.Code != "discard_empty" {
		t.Fatalf("Vorschau erklärt die Sperre nicht: %v", j.Plan.DeleteBlocked)
	}
	rec := e.apply(j, true, "VERWERFEN")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "gesperrt") {
		t.Fatalf("erwartet 409, erhalten %d %s", rec.Code, rec.Body.String())
	}
	compareSnapshots(t, "Verwerfen bei 0", before, snapshot(t, e.pool, e.uid))
}

// Von Hand gelöschte, nicht verknüpfte Exemplare landen im Papierkorb.
func TestManualDeleteGoesToTrash(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	id := e.addLocal(localOpts{title: "Handarbeit", shelf: "Kiste"})
	_, _ = e.pool.Exec(ctx, `INSERT INTO item_photos (item_id, user_id, filename) VALUES ($1, $2, 'f.jpg')`, id, e.uid)
	req := authed(httptest.NewRequest("DELETE", "/", nil), e.uid)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	e.app.handleDeleteItem(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id = $1`, id) != 0 {
		t.Fatal("nicht gelöscht")
	}
	trashID := e.str(`SELECT id::text FROM trash_items WHERE item_id = $1 AND reason = 'von Hand gelöscht'`, id)
	req = authed(httptest.NewRequest("POST", "/", nil), e.uid)
	req.SetPathValue("id", trashID)
	rec = httptest.NewRecorder()
	e.app.handleRestoreTrash(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var shelf string
	var localOnly *time.Time
	_ = e.pool.QueryRow(ctx, `SELECT shelf_location, discogs_local_only_since FROM collection_items WHERE id = $1`, id).Scan(&shelf, &localOnly)
	if shelf != "Kiste" || localOnly != nil || e.count(`SELECT COUNT(*) FROM item_photos WHERE item_id = $1`, id) != 1 {
		t.Errorf("Wiederherstellung: %q %v", shelf, localOnly)
	}
	// Unbekannte ID
	req = authed(httptest.NewRequest("DELETE", "/", nil), e.uid)
	req.SetPathValue("id", newUUID())
	rec = httptest.NewRecorder()
	e.app.handleDeleteItem(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unbekannte ID: %d", rec.Code)
	}
}
