package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Datenbanktests laufen nur gegen eine eigene Testdatenbank.
//
//	TEST_DATABASE_URL=postgres://.../aside_test go test ./...
//
// Der Name der Datenbank muss auf _test enden, sonst bricht der Test ab.
// Mit REQUIRE_DB_TESTS=1 (CI, Abnahme) schlägt der Test fehl, statt
// übersprungen zu werden, wenn TEST_DATABASE_URL fehlt.

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		if os.Getenv("REQUIRE_DB_TESTS") == "1" {
			t.Fatal("REQUIRE_DB_TESTS=1, aber TEST_DATABASE_URL ist nicht gesetzt")
		}
		t.Skip("TEST_DATABASE_URL nicht gesetzt")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatalf("TEST_DATABASE_URL ungültig: %v", err)
	}
	if !strings.HasSuffix(cfg.Database, "_test") {
		t.Fatalf("Abbruch: Testdatenbank %q endet nicht auf _test", cfg.Database)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var current string
	if err := pool.QueryRow(ctx, `SELECT current_database()`).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(current, "_test") {
		t.Fatalf("Abbruch: verbundene Datenbank %q endet nicht auf _test", current)
	}
	resetSchema(t, pool)
	return pool
}

func resetSchema(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		t.Fatal(err)
	}
	if err := MigrateDB(ctx, pool); err != nil {
		t.Fatal(err)
	}
}

func newTestApp(t *testing.T, pool *pgxpool.Pool) *App {
	t.Helper()
	return &App{
		cfg:            &Config{UploadsDir: t.TempDir(), BackupDir: t.TempDir(), DiscogsWriteMode: discogsWriteOff, DiscogsUserAgent: "aside-test", EncryptionKey: []byte("0123456789abcdef0123456789abcdef")},
		db:             pool,
		backupState:    &backupState{},
		discogsLimiter: newDiscogsLimiter(),
		syncJobs:       newSyncJobsState(),
		httpClient:     &http.Client{Timeout: 10 * time.Second},
	}
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

type colInfo struct{ name, udt string }

func columnsOf(t *testing.T, db dbConn, table string) []colInfo {
	t.Helper()
	rows, err := db.Query(context.Background(), `
		SELECT column_name, udt_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1 ORDER BY ordinal_position`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []colInfo
	for rows.Next() {
		var c colInfo
		if err := rows.Scan(&c.name, &c.udt); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		t.Fatalf("Tabelle %s hat keine Spalten", table)
	}
	return out
}

// seedRow fügt eine Zeile ein, in der jede Spalte einen Wert hat, der weder
// NULL noch leer noch der Standardwert ist. Neue Spalten werden automatisch
// befüllt. overrides setzt Werte gezielt (als Text, gecastet auf den Spaltentyp).
func seedRow(t *testing.T, db dbConn, table string, n int, overrides map[string]string) {
	t.Helper()
	cols := columnsOf(t, db, table)
	names := make([]string, 0, len(cols))
	ph := make([]string, 0, len(cols))
	args := make([]any, 0, len(cols))
	for i, c := range cols {
		v, ok := overrides[c.name]
		if !ok {
			switch c.udt {
			case "text", "varchar":
				v = fmt.Sprintf("Wert %s Nr. %d – äöü ß", c.name, n)
			case "int2", "int4":
				v = fmt.Sprintf("%d", 3+n)
			case "int8":
				v = fmt.Sprintf("%d", 900000+n)
			case "numeric":
				v = fmt.Sprintf("%d.37", 10+n)
			case "bool":
				v = "true"
			case "date":
				v = fmt.Sprintf("2023-0%d-15", 1+n%9)
			case "timestamptz", "timestamp":
				v = fmt.Sprintf("2023-0%d-15 08:09:10.123456+00", 1+n%9)
			case "jsonb", "json":
				v = `{"test": true}`
			case "uuid":
				v = newUUID()
			default:
				t.Fatalf("seedRow: Typ %s (%s.%s) unbekannt, bitte ergänzen", c.udt, table, c.name)
			}
		}
		names = append(names, pgx.Identifier{c.name}.Sanitize())
		ph = append(ph, fmt.Sprintf("$%d::%s", i+1, c.udt))
		args = append(args, v)
	}
	q := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, pgx.Identifier{table}.Sanitize(), strings.Join(names, ", "), strings.Join(ph, ", "))
	if _, err := db.Exec(context.Background(), q, args...); err != nil {
		t.Fatalf("seedRow %s: %v", table, err)
	}
}

type seeded struct {
	uid            string
	itemIDs        []string
	photoNames     []string
	customFieldID  string
	customOptionID string
}

// seedUser legt ein Konto mit vollständig befüllten Daten in allen gesicherten Tabellen an.
func seedUser(t *testing.T, db dbConn, n int, uploadsDir string) seeded {
	t.Helper()
	uid := newUUID()
	seedRow(t, db, "users", n, map[string]string{
		"id":               uid,
		"email":            fmt.Sprintf("test%d@example.invalid", n),
		"currency":         "EUR",
		"custom_folders":   `["Lounge", "Favoriten"]`,
		"custom_locations": `["Regal links", "Regal links / Fach 2"]`,
		"default_folder":   "Lounge",
	})
	s := seeded{uid: uid}
	// Eigenes Feld (gelöscht, damit jede Spalte einen Wert hat) mit einer
	// Option; die Exemplare tragen deren Wert.
	s.customFieldID, s.customOptionID = newUUID(), newUUID()
	seedRow(t, db, "custom_fields", n, map[string]string{
		"id": s.customFieldID, "user_id": uid, "type": "select",
		"options": fmt.Sprintf(`[{"id": %q, "label": "=Option"}]`, s.customOptionID),
	})
	for i := 0; i < 3; i++ {
		id := newUUID()
		s.itemIDs = append(s.itemIDs, id)
		seedRow(t, db, "collection_items", n*10+i, map[string]string{
			"id":             id,
			"user_id":        uid,
			"artist":         fmt.Sprintf("=Künstler %d; mit \"Anführung\"", i),
			"notes":          "-Notiz\nzweite Zeile",
			"genres":         `["Rock", "Jazz"]`,
			"styles":         `["Krautrock"]`,
			"tracklist":      `[{"position": "A1", "title": "Intro", "duration": "3:12"}]`,
			"folders":        `["Lounge"]`,
			"disc_plays":     `{"1": 3}`,
			"shelf_location": "Regal links / Fach 2",
			"purchase_price": "-1.50",
			"custom_values":  fmt.Sprintf(`{%q: %q}`, s.customFieldID, s.customOptionID),
		})
		photoID := newUUID()
		photoName := filepath.Join(uid, photoID+".jpg")
		s.photoNames = append(s.photoNames, photoName)
		seedRow(t, db, "item_photos", n*10+i, map[string]string{
			"id": photoID, "item_id": id, "user_id": uid, "filename": photoName,
		})
		if i == 0 && uploadsDir != "" {
			_ = os.MkdirAll(filepath.Join(uploadsDir, uid), 0o700)
			if err := os.WriteFile(filepath.Join(uploadsDir, photoName), []byte("jpg"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		seedRow(t, db, "wantlist_items", n*10+i, map[string]string{
			"id": newUUID(), "user_id": uid, "folders": `["Suche"]`,
		})
	}
	ids, _ := json.Marshal(s.itemIDs)
	seedRow(t, db, "playlists", n, map[string]string{
		"id": newUUID(), "user_id": uid, "item_ids": string(ids), "filter_json": `{"q": "rock"}`,
	})
	// Alle übrigen gesicherten Tabellen generisch befüllen (neue Tabellen automatisch).
	special := map[string]bool{"collection_items": true, "item_photos": true, "wantlist_items": true, "playlists": true, "custom_fields": true}
	for _, tbl := range backupTables {
		if special[tbl] {
			continue
		}
		seedRow(t, db, tbl, n, map[string]string{"id": newUUID(), "user_id": uid})
	}
	return s
}

// assertNoEmptyColumns prüft, dass in den Testdaten keine Spalte leer ist.
func assertNoEmptyColumns(t *testing.T, db dbConn, uid string) {
	t.Helper()
	check := func(table, where string) {
		rows, err := db.Query(context.Background(), fmt.Sprintf(`
			SELECT DISTINCT kv.key FROM %s t, jsonb_each(to_jsonb(t)) kv
			WHERE %s AND (kv.value = 'null'::jsonb OR kv.value IN ('""'::jsonb, '[]'::jsonb, '{}'::jsonb, 'false'::jsonb, '0'::jsonb))`,
			pgx.Identifier{table}.Sanitize(), where), uid)
		if err != nil {
			t.Fatal(err)
		}
		empty, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if len(empty) > 0 {
			t.Errorf("Testdaten %s: Spalten ohne Wert: %v", table, empty)
		}
	}
	for _, tbl := range backupTables {
		check(tbl, "t.user_id = $1")
	}
	check("users", "t.id = $1")
}

// snapshot liefert alle Zeilen eines Kontos aus allen gesicherten Tabellen,
// in kanonischer jsonb-Textform, plus die vollständige users-Zeile.
func snapshot(t *testing.T, db dbConn, uid string) map[string]string {
	t.Helper()
	ctx := context.Background()
	out := map[string]string{}
	for _, tbl := range backupTables {
		var s string
		q := fmt.Sprintf(`SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY t.id), '[]'::jsonb)::text FROM %s t WHERE t.user_id = $1`, pgx.Identifier{tbl}.Sanitize())
		if err := db.QueryRow(ctx, q, uid).Scan(&s); err != nil {
			t.Fatal(err)
		}
		out[tbl] = s
	}
	var u string
	// discogs_write_epoch steigt mit jeder Wiederherstellung (Schutz der Warteschlange).
	if err := db.QueryRow(ctx, `SELECT (to_jsonb(u) - 'discogs_write_epoch')::text FROM users u WHERE id = $1`, uid).Scan(&u); err != nil {
		t.Fatal(err)
	}
	out["users"] = u
	return out
}

func compareSnapshots(t *testing.T, label string, before, after map[string]string) {
	t.Helper()
	for k, v := range before {
		if after[k] != v {
			t.Errorf("%s: Tabelle %s weicht ab\nvorher:  %s\nnachher: %s", label, k, v, after[k])
		}
	}
}

// insertPhoto legt eine Foto-Zeile mit gültigem Dateinamen an.
func insertPhoto(t *testing.T, db dbConn, uid, itemID string) string {
	t.Helper()
	id := newUUID()
	if _, err := db.Exec(context.Background(), `INSERT INTO item_photos (id, item_id, user_id, filename) VALUES ($1, $2, $3, $4)`,
		id, itemID, uid, uid+"/"+id+".jpg"); err != nil {
		t.Fatal(err)
	}
	return id
}

func authed(r *http.Request, uid string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ctxUserID, uid))
}

func TestBackupColumnCoverage(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()

	rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, tbl := range tables {
		if contains(backupTables, tbl) {
			continue
		}
		if reason, ok := backupTableExceptions[tbl]; !ok || reason == "" {
			t.Errorf("Tabelle %s steht weder in backupTables noch begründet in backupTableExceptions", tbl)
		}
	}
	for _, tbl := range backupTables {
		cols := columnsOf(t, pool, tbl)
		hasUser := false
		for _, c := range cols {
			if c.name == "user_id" {
				hasUser = true
			}
		}
		if !hasUser {
			t.Errorf("Tabelle %s hat keine Spalte user_id", tbl)
		}
	}
	for _, c := range columnsOf(t, pool, "users") {
		if contains(backupUserColumns, c.name) {
			continue
		}
		if reason, ok := backupUserColumnExceptions[c.name]; !ok || reason == "" {
			t.Errorf("Spalte users.%s steht weder in backupUserColumns noch begründet in backupUserColumnExceptions", c.name)
		}
	}
	for c := range backupUserColumnExceptions {
		if contains(backupUserColumns, c) {
			t.Errorf("users.%s steht in beiden Listen", c)
		}
	}

	// Jede Spalte der gesicherten Tabellen muss tatsächlich im Export stehen.
	s := seedUser(t, pool, 1, "")
	bf, err := buildBackup(ctx, pool, s.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, tbl := range backupTables {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(bf.Tables[tbl], &rows); err != nil || len(rows) == 0 {
			t.Fatalf("Export %s leer oder ungültig: %v", tbl, err)
		}
		for _, c := range columnsOf(t, pool, tbl) {
			if _, ok := rows[0][c.name]; !ok {
				t.Errorf("Spalte %s.%s fehlt im Export", tbl, c.name)
			}
		}
	}
	var settings map[string]json.RawMessage
	_ = json.Unmarshal(bf.UserSettings, &settings)
	for _, c := range backupUserColumns {
		if _, ok := settings[c]; !ok {
			t.Errorf("Einstellung users.%s fehlt im Export", c)
		}
	}
	for k := range settings {
		if !contains(backupUserColumns, k) {
			t.Errorf("Export enthält nicht freigegebene Spalte users.%s", k)
		}
	}
}

// TestBackupRoundtrip ist der Abnahmetest für Phase 1:
// Export, Leeren der Testdatenbank, Wiederherstellung ergibt denselben Stand.
func TestBackupRoundtrip(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	app := newTestApp(t, pool)

	s := seedUser(t, pool, 1, app.cfg.UploadsDir)
	assertNoEmptyColumns(t, pool, s.uid)
	before := snapshot(t, pool, s.uid)

	// 1. Export über den HTTP-Endpunkt
	rec := httptest.NewRecorder()
	app.handleExportCollection(rec, authed(httptest.NewRequest("GET", "/api/collection/export?format=json", nil), s.uid))
	if rec.Code != 200 {
		t.Fatalf("Export: %d %s", rec.Code, rec.Body.String())
	}
	export1 := rec.Body.Bytes()

	// 2. Testdatenbank vollständig leeren. Das Konto wird neu angelegt
	//    (wie nach einer Neuinstallation), die Einstellungen auf Standard.
	resetSchema(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO users SELECT * FROM jsonb_populate_record(NULL::users, $1::jsonb || '{"discogs_write_epoch": 1}')`, before["users"]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET username = 'neu', currency = 'GBP', custom_folders = '[]', custom_locations = '[]', default_folder = '' WHERE id = $1`, s.uid); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range backupTables {
		var n int
		_ = pool.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s`, tbl)).Scan(&n)
		if n != 0 {
			t.Fatalf("%s nach dem Leeren nicht leer", tbl)
		}
	}

	// 3. Vorschau
	rec = httptest.NewRecorder()
	app.handleRestorePreview(rec, authed(httptest.NewRequest("POST", "/api/backup/restore/preview", bytes.NewReader(export1)), s.uid))
	if rec.Code != 200 {
		t.Fatalf("Vorschau: %d %s", rec.Code, rec.Body.String())
	}
	var prev RestorePreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	for _, tp := range prev.Tables {
		if tp.New != tp.InBackup || tp.Current != 0 || tp.Removed != 0 {
			t.Errorf("Vorschau %s unerwartet: %+v", tp.Table, tp)
		}
	}
	if len(prev.MissingPhotos) != 2 {
		t.Errorf("erwartet 2 fehlende Fotodateien, erhalten %v", prev.MissingPhotos)
	}
	if len(prev.UnknownColumns) != 0 {
		t.Errorf("unbekannte Spalten: %v", prev.UnknownColumns)
	}

	// 4. Wiederherstellung
	rec = httptest.NewRecorder()
	app.handleRestore(rec, authed(httptest.NewRequest("POST", "/api/backup/restore", bytes.NewReader(export1)), s.uid))
	if rec.Code != 200 {
		t.Fatalf("Wiederherstellung: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Vergleich der Datenbankzeilen aller gesicherten Tabellen
	after := snapshot(t, pool, s.uid)
	compareSnapshots(t, "Roundtrip", before, after)

	// 6. Zweiter Export entspricht dem ersten (bis auf exported_at)
	rec = httptest.NewRecorder()
	app.handleExportCollection(rec, authed(httptest.NewRequest("GET", "/api/collection/export?format=json", nil), s.uid))
	var b1, b2 BackupFile
	_ = json.Unmarshal(export1, &b1)
	_ = json.Unmarshal(rec.Body.Bytes(), &b2)
	for _, tbl := range backupTables {
		if !jsonEqual(t, b1.Tables[tbl], b2.Tables[tbl]) {
			t.Errorf("zweiter Export weicht ab: %s", tbl)
		}
	}
	if !jsonEqual(t, b1.UserSettings, b2.UserSettings) {
		t.Errorf("Einstellungen weichen ab: %s / %s", b1.UserSettings, b2.UserSettings)
	}

	// 7. Vorschau nach der Wiederherstellung: alles unverändert
	rec = httptest.NewRecorder()
	app.handleRestorePreview(rec, authed(httptest.NewRequest("POST", "/api/backup/restore/preview", bytes.NewReader(export1)), s.uid))
	_ = json.Unmarshal(rec.Body.Bytes(), &prev)
	for _, tp := range prev.Tables {
		if tp.Unchanged != tp.InBackup || tp.New+tp.Changed+tp.Removed != 0 {
			t.Errorf("Vorschau nach Wiederherstellung %s: %+v", tp.Table, tp)
		}
	}

	// 8. Die Sicherung vor der Wiederherstellung liegt im Ordner des Kontos
	files, err := app.listUserBackups(s.uid)
	if err != nil || len(files) != 1 || files[0].Kind != string(backupKindPreRestore) {
		t.Errorf("Sicherung vor Wiederherstellung fehlt: %v %v", files, err)
	}
}

func jsonEqual(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

// Vollständiges Ersetzen: Datensätze, die nicht in der Sicherung stehen,
// verschwinden. Andere Konten bleiben unberührt. Fotodateien bleiben.
func TestRestoreReplacesAndIsolatesUsers(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	app := newTestApp(t, pool)

	a := seedUser(t, pool, 1, app.cfg.UploadsDir)
	b := seedUser(t, pool, 2, app.cfg.UploadsDir)
	beforeA := snapshot(t, pool, a.uid)
	beforeB := snapshot(t, pool, b.uid)

	bf, err := buildBackup(ctx, pool, a.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := marshalBackup(bf)

	// Nach dem Export: ein Exemplar ändern, eines löschen, eines hinzufügen.
	_, _ = pool.Exec(ctx, `UPDATE collection_items SET shelf_location = 'Keller' WHERE id = $1`, a.itemIDs[0])
	_, _ = pool.Exec(ctx, `DELETE FROM collection_items WHERE id = $1`, a.itemIDs[1])
	seedRow(t, pool, "collection_items", 99, map[string]string{"id": newUUID(), "user_id": a.uid})

	pb, err := parseBackup(data)
	if err != nil {
		t.Fatal(err)
	}
	p, err := app.previewRestore(ctx, a.uid, pb)
	if err != nil {
		t.Fatal(err)
	}
	ci := p.Tables[0]
	if ci.Table != "collection_items" || ci.New != 1 || ci.Changed != 1 || ci.Removed != 1 || ci.Unchanged != 1 {
		t.Errorf("Vorschau Exemplare: %+v", ci)
	}

	photoFile := filepath.Join(app.cfg.UploadsDir, a.photoNames[0])
	if _, err := app.restoreBackup(ctx, a.uid, pb); err != nil {
		t.Fatal(err)
	}
	compareSnapshots(t, "Konto A", beforeA, snapshot(t, pool, a.uid))
	compareSnapshots(t, "Konto B", beforeB, snapshot(t, pool, b.uid))
	if !fileExists(photoFile) {
		t.Error("Fotodatei wurde gelöscht")
	}
}

// Schlägt die Sicherung vor der Wiederherstellung fehl, bleibt alles unverändert.
func TestRestoreAbortsWhenPreBackupFails(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	app := newTestApp(t, pool)
	s := seedUser(t, pool, 1, "")

	bf, _ := buildBackup(ctx, pool, s.uid, time.Now())
	data, _ := marshalBackup(bf)
	_, _ = pool.Exec(ctx, `UPDATE collection_items SET notes = 'geändert' WHERE user_id = $1`, s.uid)
	changed := snapshot(t, pool, s.uid)

	// BACKUP_DIR ist eine Datei statt eines Ordners: Schreiben schlägt fehl.
	blocker := filepath.Join(t.TempDir(), "keinordner")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.cfg.BackupDir = blocker

	rec := httptest.NewRecorder()
	app.handleRestore(rec, authed(httptest.NewRequest("POST", "/api/backup/restore", bytes.NewReader(data)), s.uid))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "abgebrochen") {
		t.Fatalf("erwartet Abbruch, erhalten %d %s", rec.Code, rec.Body.String())
	}
	compareSnapshots(t, "nach Abbruch", changed, snapshot(t, pool, s.uid))
}

func TestRestoreRejectsInvalidFiles(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	s := seedUser(t, pool, 1, "")
	before := snapshot(t, pool, s.uid)
	bodies := []string{
		`kein json`,
		`{"app":"anders","format_version":1,"tables":{}}`,
		`{"app":"aside","format_version":99,"tables":{}}`,
		`{"app":"aside","format_version":1,"tables":{"collection_items":[]}}`,
		`{"app":"aside","format_version":1,"tables":{"collection_items":[{"artist":"x"}],"item_photos":[],"wantlist_items":[],"playlists":[]}}`,
	}
	for _, body := range bodies {
		rec := httptest.NewRecorder()
		app.handleRestore(rec, authed(httptest.NewRequest("POST", "/api/backup/restore", strings.NewReader(body)), s.uid))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: erwartet 400, erhalten %d", body, rec.Code)
		}
	}
	compareSnapshots(t, "ungültige Dateien", before, snapshot(t, pool, s.uid))
}

func TestDailyBackupAndDownload(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	app := newTestApp(t, pool)
	a := seedUser(t, pool, 1, "")
	b := seedUser(t, pool, 2, "")

	now := time.Date(2026, 12, 28, 3, 30, 0, 0, backupLocation)
	app.runDailyBackups(ctx, now)
	if len(app.backupState.lastRunErrs) != 0 {
		t.Fatalf("Fehler im Lauf: %v", app.backupState.lastRunErrs)
	}
	for _, uid := range []string{a.uid, b.uid} {
		names := listNames(t, filepath.Join(app.cfg.BackupDir, uid))
		if fmt.Sprint(names) != "[aside-2026-12-28.csv aside-2026-12-28.json]" {
			t.Errorf("Dateien %s: %v", uid, names)
		}
	}
	// Zweiter Lauf am selben Tag überschreibt nichts.
	jsonPath := filepath.Join(app.cfg.BackupDir, a.uid, "aside-2026-12-28.json")
	st1, _ := os.Stat(jsonPath)
	time.Sleep(10 * time.Millisecond)
	app.runDailyBackups(ctx, now.Add(time.Hour))
	st2, _ := os.Stat(jsonPath)
	if !st1.ModTime().Equal(st2.ModTime()) {
		t.Error("Tagessicherung wurde überschrieben")
	}

	// Status
	rec := httptest.NewRecorder()
	app.handleBackupStatus(rec, authed(httptest.NewRequest("GET", "/api/backup/status", nil), a.uid))
	var status map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &status)
	if status["dir_writable"] != true || status["last_success_at"] == nil {
		t.Errorf("Status: %v", status)
	}

	// Liste enthält nur eigene Dateien
	rec = httptest.NewRecorder()
	app.handleListBackups(rec, authed(httptest.NewRequest("GET", "/api/backup/files", nil), a.uid))
	var list struct{ Files []BackupFileInfo }
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Files) != 2 {
		t.Errorf("Liste: %+v", list.Files)
	}

	// Download über den echten Router, inklusive Path-Traversal-Versuchen.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/backup/files/{name}", func(w http.ResponseWriter, r *http.Request) {
		app.handleDownloadBackup(w, authed(r, a.uid))
	})
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	if rec := get("/api/backup/files/aside-2026-12-28.json"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"format_version"`) {
		t.Errorf("Download: %d", rec.Code)
	}
	if rec := get("/api/backup/files/aside-2026-12-28.csv"); rec.Code != 200 || !bytes.HasPrefix(rec.Body.Bytes(), []byte{0xEF, 0xBB, 0xBF}) {
		t.Errorf("Download CSV: %d", rec.Code)
	}
	// Symlink auf eine Datei außerhalb und fremde Konten
	_ = os.WriteFile(filepath.Join(app.cfg.BackupDir, "geheim.json"), []byte("geheim"), 0o600)
	_ = os.Symlink(filepath.Join(app.cfg.BackupDir, "geheim.json"), filepath.Join(app.cfg.BackupDir, a.uid, "aside-2026-12-01.json"))
	for _, p := range []string{
		"/api/backup/files/..%2Fgeheim.json",
		"/api/backup/files/..%2F" + b.uid + "%2Faside-2026-12-28.json",
		"/api/backup/files/%2e%2e%2f%2e%2e%2fetc%2fpasswd",
		"/api/backup/files/geheim.json",
		"/api/backup/files/aside-2026-12-01.json",
		"/api/backup/files/aside-2026-12-27.json",
	} {
		rec := get(p)
		if rec.Code == 200 {
			t.Errorf("%s: Zugriff erlaubt (%q)", p, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "geheim") || strings.Contains(rec.Body.String(), "format_version") {
			t.Errorf("%s: Inhalt ausgeliefert", p)
		}
	}
	// Ohne gültige Benutzer-ID kein Zugriff
	rec = httptest.NewRecorder()
	app.handleDownloadBackup(rec, authed(httptest.NewRequest("GET", "/x", nil), "../"+b.uid))
	if rec.Code == 200 {
		t.Error("ungültige Benutzer-ID erlaubt")
	}

}

func TestBackupDirNotWritable(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	s := seedUser(t, pool, 1, "")
	blocker := filepath.Join(t.TempDir(), "datei")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	app.cfg.BackupDir = blocker

	app.runDailyBackups(context.Background(), time.Now())
	rec := httptest.NewRecorder()
	app.handleBackupStatus(rec, authed(httptest.NewRequest("GET", "/api/backup/status", nil), s.uid))
	var status map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &status)
	if status["dir_writable"] != false || status["dir_error"] == nil || status["last_run_error"] == nil {
		t.Errorf("Status bei nicht beschreibbarem Ordner: %v", status)
	}
}

// Gemeinsame Suchfälle mit frontend/tests/search.test.ts (testdata/search_cases.json).
func TestSearchSharedCases(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	ctx := context.Background()
	raw, err := os.ReadFile("../testdata/search_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Items []struct {
			ID, Artist, Title, Label, Country, Notes string
			CatalogNumber                            string          `json:"catalog_number"`
			ShelfLocation                            string          `json:"shelf_location"`
			Genres                                   []string        `json:"genres"`
			Tracklist                                []string        `json:"tracklist"`
			ReleaseYear                              *int            `json:"release_year"`
			OriginalYear                             *int            `json:"original_year"`
			CustomValues                             json.RawMessage `json:"custom_values"`
		}
		CustomFields []struct {
			ID, Name, Type string
			Options        json.RawMessage
			Deleted        bool
		} `json:"custom_fields"`
		Cases []struct {
			Q      string
			Expect []string
			Why    string
			Mode   string
			Groups [][]string
		}
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	uid := newUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, username, password_hash) VALUES ($1, 'suche@example.invalid', 's', 'x')`, uid); err != nil {
		t.Fatal(err)
	}
	for i, f := range data.CustomFields {
		if _, err := pool.Exec(ctx, `INSERT INTO custom_fields (id, user_id, name, type, options, position, deleted_at)
			VALUES ($1, $2, $3, $4, $5::jsonb, $6, CASE WHEN $7 THEN NOW() END)`, f.ID, uid, f.Name, f.Type, string(f.Options), i, f.Deleted); err != nil {
			t.Fatal(err)
		}
	}
	idMap := map[string]string{}
	for _, it := range data.Items {
		var tracks []Track
		for i, tt := range it.Tracklist {
			tracks = append(tracks, Track{Position: fmt.Sprintf("A%d", i+1), Title: tt, Duration: "3:00"})
		}
		tj, _ := json.Marshal(tracks)
		gj, _ := json.Marshal(it.Genres)
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO collection_items (user_id, artist, title, label, catalog_number, country, notes, shelf_location, genres, tracklist, release_year, original_year, custom_values)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10::jsonb,$11,$12,$13::jsonb) RETURNING id::text`,
			uid, it.Artist, it.Title, it.Label, it.CatalogNumber, it.Country, it.Notes, it.ShelfLocation, string(gj), string(tj), it.ReleaseYear, it.OriginalYear, string(it.CustomValues)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		idMap[id] = it.ID
	}
	for _, c := range data.Cases {
		req := httptest.NewRequest("GET", "/api/collection?q="+url.QueryEscape(c.Q), nil)
		rec := httptest.NewRecorder()
		app.handleListCollection(rec, authed(req, uid))
		var res struct {
			Items      []CollectionItem
			SearchMode string `json:"search_mode"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		var got []string
		for _, it := range res.Items {
			got = append(got, idMap[it.ID])
		}
		ordered := append([]string(nil), got...)
		sort.Strings(got)
		want := append([]string(nil), c.Expect...)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("Suche %q (%s): erhalten %v, erwartet %v", c.Q, c.Why, got, want)
		}
		wantMode := c.Mode
		if wantMode == "" {
			wantMode = "exact"
		}
		gotMode := res.SearchMode
		if gotMode == "" { // leere Suche
			gotMode = "exact"
		}
		if gotMode != wantMode {
			t.Errorf("Suche %q: search_mode %q, erwartet %q", c.Q, gotMode, wantMode)
		}
		pos := 0
		for _, g := range c.Groups {
			if pos+len(g) > len(ordered) {
				t.Errorf("Suche %q: Reihenfolge %v passt nicht zu %v", c.Q, ordered, c.Groups)
				break
			}
			part := append([]string(nil), ordered[pos:pos+len(g)]...)
			sort.Strings(part)
			exp := append([]string(nil), g...)
			sort.Strings(exp)
			if strings.Join(part, ",") != strings.Join(exp, ",") {
				t.Errorf("Suche %q: Reihenfolge %v passt nicht zu %v", c.Q, ordered, c.Groups)
			}
			pos += len(g)
		}
	}
}
