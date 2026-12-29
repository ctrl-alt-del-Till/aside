package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// backupWithPhoto exportiert das Konto und ändert die erste Foto-Zeile.
func backupWithPhoto(t *testing.T, app *App, uid string, change map[string]any) string {
	t.Helper()
	bf, err := buildBackup(context.Background(), app.db, uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := marshalBackup(bf)
	var doc map[string]any
	_ = json.Unmarshal(data, &doc)
	photos := doc["tables"].(map[string]any)["item_photos"].([]any)
	for k, v := range change {
		photos[0].(map[string]any)[k] = v
	}
	out, _ := json.Marshal(doc)
	return string(out)
}

func restoreBody(app *App, uid, body string, preview bool) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	if preview {
		app.handleRestorePreview(rec, authed(httptest.NewRequest("POST", "/api/backup/restore/preview", strings.NewReader(body)), uid))
	} else {
		app.handleRestore(rec, authed(httptest.NewRequest("POST", "/api/backup/restore", strings.NewReader(body)), uid))
	}
	return rec
}

func servePhoto(app *App, uid, photoID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/api/photos/"+photoID, nil)
	req.SetPathValue("photoId", photoID)
	rec := httptest.NewRecorder()
	app.handleServePhoto(rec, authed(req, uid))
	return rec
}

// Fund 1: Dateinamen aus einer Sicherung werden geprüft.
func TestRestoreRejectsPhotoPaths(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	a := seedUser(t, pool, 1, app.cfg.UploadsDir)
	b := seedUser(t, pool, 2, app.cfg.UploadsDir)
	before := snapshot(t, pool, a.uid)

	bad := []string{
		"../geheim.txt",
		"/etc/passwd",
		a.uid + "/../../geheim.jpg",
		b.photoNames[0],                  // fremdes Konto
		a.uid + "/" + newUUID() + ".jpg", // fremde Foto-ID
		a.uid + "/x.jpg",
	}
	for _, name := range bad {
		body := backupWithPhoto(t, app, a.uid, map[string]any{"filename": name})
		for _, preview := range []bool{true, false} {
			rec := restoreBody(app, a.uid, body, preview)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"photo_name_invalid"`) {
				t.Errorf("%q (Vorschau %v): %d %s", name, preview, rec.Code, rec.Body.String())
			}
		}
	}
	compareSnapshots(t, "abgelehnte Sicherungen", before, snapshot(t, pool, a.uid))
}

// Fund 1: Die Datenbank lässt keine ungültigen Dateinamen zu.
func TestPhotoFilenameConstraint(t *testing.T) {
	pool := testDB(t)
	a := seedUser(t, pool, 1, "")
	ctx := context.Background()
	id := newUUID()
	for _, name := range []string{"../x.jpg", a.uid + "/" + newUUID() + ".jpg", a.uid + "/" + id + ".svg"} {
		if _, err := pool.Exec(ctx, `INSERT INTO item_photos (id, item_id, user_id, filename) VALUES ($1, $2, $3, $4)`, id, a.itemIDs[0], a.uid, name); err == nil {
			t.Errorf("%q wurde angenommen", name)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO item_photos (id, item_id, user_id, filename) VALUES ($1, $2, $3, $4)`, id, a.itemIDs[0], a.uid, a.uid+"/"+id+".webp"); err != nil {
		t.Errorf("gültiger Name abgelehnt: %v", err)
	}
}

// Fund 1: Ausliefern und Löschen prüfen den Namen selbst, auch bei alten
// Zeilen, die vor der Datenbankprüfung entstanden sind.
func TestServeAndDeleteCheckPhotoName(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	a := seedUser(t, pool, 1, app.cfg.UploadsDir)
	ctx := context.Background()

	// Gültige Datei wird ausgeliefert.
	var okID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM item_photos WHERE filename = $1`, a.photoNames[0]).Scan(&okID)
	if rec := servePhoto(app, a.uid, okID); rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("gültiges Foto: %d", rec.Code)
	}

	// Leerer Name wird nicht ausgeliefert.
	emptyID := newUUID()
	_, _ = pool.Exec(ctx, `INSERT INTO item_photos (id, item_id, user_id, filename) VALUES ($1, $2, $3, '')`, emptyID, a.itemIDs[0], a.uid)
	if rec := servePhoto(app, a.uid, emptyID); rec.Code != http.StatusNotFound {
		t.Errorf("leerer Name: %d", rec.Code)
	}

	// Alte Zeile mit Pfad außerhalb des Upload-Ordners.
	secret := filepath.Join(filepath.Dir(app.cfg.UploadsDir), "geheim.txt")
	if err := os.WriteFile(secret, []byte("GEHEIM"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = pool.Exec(ctx, `ALTER TABLE item_photos DROP CONSTRAINT item_photos_filename_check`)
	badID := newUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO item_photos (id, item_id, user_id, filename) VALUES ($1, $2, $3, '../geheim.txt')`, badID, a.itemIDs[0], a.uid); err != nil {
		t.Fatal(err)
	}
	if rec := servePhoto(app, a.uid, badID); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "GEHEIM") {
		t.Errorf("Pfad außerhalb ausgeliefert: %d %q", rec.Code, rec.Body.String())
	}
	req := httptest.NewRequest("DELETE", "/api/photos/"+badID, nil)
	req.SetPathValue("photoId", badID)
	app.handleDeletePhoto(httptest.NewRecorder(), authed(req, a.uid))
	if !fileExists(secret) {
		t.Error("Datei außerhalb des Upload-Ordners wurde gelöscht")
	}
}

// Fund N1: Fotos aus dem Papierkorb gehören immer zum eigenen Konto und
// Exemplar, Dateinamen werden geprüft.
func TestTrashRestoreSanitizesPhotos(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	a := seedUser(t, pool, 1, app.cfg.UploadsDir)
	b := seedUser(t, pool, 2, app.cfg.UploadsDir)
	ctx := context.Background()

	trash := func(itemID string) string {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := trashCollectionItem(ctx, tx, a.uid, itemID, newMsg("reason_manual", "test")); err != nil {
			t.Fatal(err)
		}
		_ = tx.Commit(ctx)
		var id string
		_ = pool.QueryRow(ctx, `SELECT id::text FROM trash_items WHERE item_id::text = $1`, itemID).Scan(&id)
		return id
	}
	restore := func(trashID string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/trash/"+trashID+"/restore", nil)
		req.SetPathValue("id", trashID)
		rec := httptest.NewRecorder()
		app.handleRestoreTrash(rec, authed(req, a.uid))
		return rec
	}

	// Foto-Zeile zeigt auf fremdes Konto und fremdes Exemplar.
	t1 := trash(a.itemIDs[0])
	_, _ = pool.Exec(ctx, `UPDATE trash_items SET data = jsonb_set(jsonb_set(data, '{photos,0,user_id}', to_jsonb($2::text)), '{photos,0,item_id}', to_jsonb($3::text)) WHERE id::text = $1`,
		t1, b.uid, b.itemIDs[0])
	if rec := restore(t1); rec.Code != http.StatusOK {
		t.Fatalf("Zurückholen: %d %s", rec.Code, rec.Body.String())
	}
	var owner, item string
	_ = pool.QueryRow(ctx, `SELECT user_id::text, item_id::text FROM item_photos WHERE filename = $1`, a.photoNames[0]).Scan(&owner, &item)
	if owner != a.uid || item != a.itemIDs[0] {
		t.Errorf("Foto gehört %s / %s, erwartet %s / %s", owner, item, a.uid, a.itemIDs[0])
	}
	if n := countRows(t, pool, `SELECT COUNT(*) FROM item_photos WHERE user_id = $1`, b.uid); n != 3 {
		t.Errorf("fremdes Konto hat %d Fotos, erwartet 3", n)
	}

	// Ungültiger Dateiname: Zurückholen wird abgelehnt, nichts ändert sich.
	t2 := trash(a.itemIDs[1])
	_, _ = pool.Exec(ctx, `UPDATE trash_items SET data = jsonb_set(data, '{photos,0,filename}', '"../../geheim.txt"') WHERE id::text = $1`, t2)
	if rec := restore(t2); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "photo_name_invalid") {
		t.Errorf("ungültiger Name: %d %s", rec.Code, rec.Body.String())
	}
	if n := countRows(t, pool, `SELECT COUNT(*) FROM trash_items WHERE id::text = $1`, t2); n != 1 {
		t.Error("Eintrag wurde trotz Ablehnung entfernt")
	}
}

// Fund 14: Sicherungen dürfen nicht auf fremde Exemplare verweisen.
func TestRestoreRejectsForeignItems(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	a := seedUser(t, pool, 1, app.cfg.UploadsDir)
	b := seedUser(t, pool, 2, app.cfg.UploadsDir)
	before := snapshot(t, pool, a.uid)
	beforeB := snapshot(t, pool, b.uid)

	body := backupWithPhoto(t, app, a.uid, map[string]any{"item_id": b.itemIDs[0]})
	if rec := restoreBody(app, a.uid, body, false); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "backup_foreign_item") {
		t.Errorf("fremdes Exemplar: %d %s", rec.Code, rec.Body.String())
	}
	compareSnapshots(t, "Konto A", before, snapshot(t, pool, a.uid))
	compareSnapshots(t, "Konto B", beforeB, snapshot(t, pool, b.uid))

	// Playlist mit fremder ID: die fremde ID entfällt, eigene und gelöschte bleiben.
	bf, _ := buildBackup(context.Background(), pool, a.uid, time.Now())
	data, _ := marshalBackup(bf)
	var doc map[string]any
	_ = json.Unmarshal(data, &doc)
	gone := newUUID()
	doc["tables"].(map[string]any)["playlists"].([]any)[0].(map[string]any)["item_ids"] = []string{a.itemIDs[0], b.itemIDs[0], gone}
	out, _ := json.Marshal(doc)
	if rec := restoreBody(app, a.uid, string(out), false); rec.Code != http.StatusOK {
		t.Fatalf("Wiederherstellung: %d %s", rec.Code, rec.Body.String())
	}
	var ids []string
	var raw []byte
	_ = pool.QueryRow(context.Background(), `SELECT item_ids FROM playlists WHERE user_id = $1`, a.uid).Scan(&raw)
	_ = json.Unmarshal(raw, &ids)
	if strings.Join(ids, ",") != a.itemIDs[0]+","+gone {
		t.Errorf("Playlist nach Wiederherstellung: %v", ids)
	}
}

// Fund 14: Playlists nehmen keine fremden Exemplare auf.
func TestPlaylistRejectsForeignItems(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	a := seedUser(t, pool, 1, "")
	b := seedUser(t, pool, 2, "")
	ctx := context.Background()

	rec := httptest.NewRecorder()
	body := `{"name":"Test","item_ids":["` + a.itemIDs[0] + `","` + b.itemIDs[0] + `"]}`
	app.handleCreatePlaylist(rec, authed(httptest.NewRequest("POST", "/api/playlists", strings.NewReader(body)), a.uid))
	var p Playlist
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != http.StatusCreated || len(p.ItemIDs) != 1 || p.ItemIDs[0] != a.itemIDs[0] {
		t.Fatalf("Anlegen: %d %v", rec.Code, p.ItemIDs)
	}

	upd := httptest.NewRequest("PUT", "/api/playlists/"+p.ID, strings.NewReader(`{"item_ids":["`+b.itemIDs[1]+`"]}`))
	upd.SetPathValue("id", p.ID)
	rec = httptest.NewRecorder()
	app.handleUpdatePlaylist(rec, authed(upd, a.uid))
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != http.StatusOK || len(p.ItemIDs) != 0 {
		t.Errorf("Ändern: %d %v", rec.Code, p.ItemIDs)
	}

	add := httptest.NewRequest("POST", "/api/playlists/"+p.ID+"/items/"+b.itemIDs[0], nil)
	add.SetPathValue("id", p.ID)
	add.SetPathValue("itemId", b.itemIDs[0])
	rec = httptest.NewRecorder()
	app.handleAddPlaylistItem(rec, authed(add, a.uid))
	if rec.Code != http.StatusNotFound {
		t.Errorf("fremdes Exemplar hinzufügen: %d", rec.Code)
	}
	if n := countRows(t, pool, `SELECT COUNT(*) FROM playlists WHERE user_id = $1 AND item_ids ? $2`, a.uid, b.itemIDs[0]); n != 0 {
		t.Error("fremdes Exemplar steht in der Playlist")
	}
	_ = ctx
}

func countRows(t *testing.T, db dbConn, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Wiederherstellung nach Totalausfall: frische Installation, neues Konto mit
// neuer ID. Fotos aus Sicherung und Papierkorb bekommen die neue Konto-ID im
// Namen und sind danach abrufbar. Fehlende Dateien stehen nur in der Vorschau.
func TestRestoreIntoFreshAccount(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	ctx := context.Background()
	old := seedUser(t, pool, 1, app.cfg.UploadsDir)
	// Foto 1 hat eine Datei, Foto 2 nicht.
	if err := os.WriteFile(filepath.Join(app.cfg.UploadsDir, old.photoNames[1]), []byte("jpg-papierkorb"), 0o600); err != nil {
		t.Fatal(err)
	}
	tx, _ := pool.Begin(ctx)
	if err := trashCollectionItem(ctx, tx, old.uid, old.itemIDs[1], newMsg("reason_manual", "test")); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit(ctx)
	bf, err := buildBackup(ctx, pool, old.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := marshalBackup(bf)
	photoID := strings.TrimSuffix(filepath.Base(old.photoNames[0]), ".jpg")
	trashPhotoID := strings.TrimSuffix(filepath.Base(old.photoNames[1]), ".jpg")

	// Neuer Server: leere Datenbank, neues Konto, Upload-Ordner umbenannt.
	resetSchema(t, pool)
	uid, err := app.createFirstUser(ctx, "neu@example.invalid", "neu", "x", "EUR", "de")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(app.cfg.UploadsDir, old.uid), filepath.Join(app.cfg.UploadsDir, uid)); err != nil {
		t.Fatal(err)
	}

	rec := restoreBody(app, uid, string(data), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("Vorschau: %d %s", rec.Code, rec.Body.String())
	}
	var prev RestorePreview
	_ = json.Unmarshal(rec.Body.Bytes(), &prev)
	if len(prev.MissingPhotos) != 1 || !strings.HasPrefix(prev.MissingPhotos[0], uid+"/") {
		t.Errorf("fehlende Fotos in der Vorschau: %v", prev.MissingPhotos)
	}
	if rec := restoreBody(app, uid, string(data), false); rec.Code != http.StatusOK {
		t.Fatalf("Wiederherstellung: %d %s", rec.Code, rec.Body.String())
	}
	if n := countRows(t, pool, `SELECT COUNT(*) FROM item_photos WHERE user_id = $1 AND filename LIKE $2`, uid, uid+"/%"); n != 2 {
		t.Errorf("%d Foto-Zeilen mit neuer Konto-ID, erwartet 2", n)
	}
	if rec := servePhoto(app, uid, photoID); rec.Code != http.StatusOK || rec.Body.String() != "jpg" {
		t.Errorf("Foto nach Wiederherstellung: %d %q", rec.Code, rec.Body.String())
	}

	// Papierkorb-Eintrag aus der Sicherung zurückholen.
	var trashID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM trash_items WHERE user_id = $1 AND item_id::text = $2`, uid, old.itemIDs[1]).Scan(&trashID)
	req := httptest.NewRequest("POST", "/api/trash/"+trashID+"/restore", nil)
	req.SetPathValue("id", trashID)
	trec := httptest.NewRecorder()
	app.handleRestoreTrash(trec, authed(req, uid))
	if trec.Code != http.StatusOK {
		t.Fatalf("Papierkorb: %d %s", trec.Code, trec.Body.String())
	}
	if rec := servePhoto(app, uid, trashPhotoID); rec.Code != http.StatusOK || rec.Body.String() != "jpg-papierkorb" {
		t.Errorf("Foto aus dem Papierkorb: %d %q", rec.Code, rec.Body.String())
	}
}

// Fremde Konto-ID mit eigener Foto-ID wird übernommen, andere Muster nicht.
func TestAdoptPhotoName(t *testing.T) {
	uid, pid, other := newUUID(), newUUID(), newUUID()
	if got, ok := adoptPhotoName(uid, pid, other+"/"+pid+".webp"); !ok || got != uid+"/"+pid+".webp" {
		t.Errorf("Umschreiben: %q %v", got, ok)
	}
	for _, bad := range []string{other + "/" + newUUID() + ".jpg", "../" + pid + ".jpg", other + "/../" + pid + ".jpg", pid + ".jpg", other + "/" + pid + ".svg", "/" + other + "/" + pid + ".jpg"} {
		if _, ok := adoptPhotoName(uid, pid, bad); ok {
			t.Errorf("%q angenommen", bad)
		}
	}
}
