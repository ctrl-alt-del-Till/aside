package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Sicherungen einzeln löschen: nur eigene, Name streng geprüft, keine Pfade
// oder Symlinks, die letzte JSON-Sicherung bleibt, nicht während einer
// Sicherung.
func TestDeleteBackup(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	a := seedUser(t, pool, 1, "")
	b := seedUser(t, pool, 2, "")
	dirA := filepath.Join(app.cfg.BackupDir, a.uid)
	dirB := filepath.Join(app.cfg.BackupDir, b.uid)
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	touch := func(dir, name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(`{"x":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"aside-2026-12-27.csv", "aside-2026-12-27.json", "aside-2026-12-28.csv", "aside-2026-12-28.json",
		"aside-vor-abgleich-2026-12-28-101500.json"} {
		touch(dirA, n)
	}
	touch(dirB, "aside-2026-12-28.json")
	touch(app.cfg.BackupDir, "geheim.json")
	if err := os.Symlink(filepath.Join(app.cfg.BackupDir, "geheim.json"), filepath.Join(dirA, "aside-2026-12-01.json")); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	as := a.uid
	mux.HandleFunc("DELETE /api/backup/files/{name}", func(w http.ResponseWriter, r *http.Request) {
		app.handleDeleteBackup(w, authed(r, as))
	})
	del := func(uid, path string) *httptest.ResponseRecorder {
		as = uid
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("DELETE", path, nil))
		return rec
	}
	exists := func(dir, n string) bool { _, err := os.Lstat(filepath.Join(dir, n)); return err == nil }

	// Tägliche Sicherung: CSV und JSON zusammen.
	if rec := del(a.uid, "/api/backup/files/aside-2026-12-27.csv"); rec.Code != 200 {
		t.Fatalf("eigene tägliche Sicherung: %d %s", rec.Code, rec.Body.String())
	}
	if exists(dirA, "aside-2026-12-27.csv") || exists(dirA, "aside-2026-12-27.json") {
		t.Fatal("CSV und JSON des Tages müssen zusammen gelöscht werden")
	}
	// Sicherung vor einer Änderung: nur diese Datei.
	if rec := del(a.uid, "/api/backup/files/aside-vor-abgleich-2026-12-28-101500.json"); rec.Code != 200 || exists(dirA, "aside-vor-abgleich-2026-12-28-101500.json") {
		t.Fatalf("Sicherung vor Abgleich: %d", rec.Code)
	}
	// Fremdes Konto: B kennt den Namen, löscht aber nur im eigenen Ordner.
	touch(dirA, "aside-2026-12-26.json")
	if rec := del(b.uid, "/api/backup/files/aside-2026-12-26.json"); rec.Code != http.StatusNotFound || !exists(dirA, "aside-2026-12-26.json") {
		t.Fatalf("fremdes Konto: %d", rec.Code)
	}
	// Ungültige Namen, Pfade, Symlink
	for _, p := range []string{
		"/api/backup/files/geheim.json",
		"/api/backup/files/aside-2026-12-28.txt",
		"/api/backup/files/..%2Fgeheim.json",
		"/api/backup/files/..%2F" + b.uid + "%2Faside-2026-12-28.json",
		"/api/backup/files/%2e%2e%2f%2e%2e%2fetc%2fpasswd",
		"/api/backup/files/aside-2026-12-01.json",
	} {
		if rec := del(a.uid, p); rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("%s: %d, erwartet 4xx", p, rec.Code)
		}
	}
	if !exists(app.cfg.BackupDir, "geheim.json") || !exists(dirA, "aside-2026-12-01.json") || !exists(dirB, "aside-2026-12-28.json") {
		t.Fatal("Datei außerhalb, Symlink oder fremde Datei wurde gelöscht")
	}
	// Während einer Sicherung: abgelehnt.
	app.backupState.runMu.Lock()
	rec := del(a.uid, "/api/backup/files/aside-2026-12-26.json")
	app.backupState.runMu.Unlock()
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "backup_busy") || !exists(dirA, "aside-2026-12-26.json") {
		t.Fatalf("während einer Sicherung: %d %s", rec.Code, rec.Body.String())
	}
	// Letzte JSON-Sicherung: 409, auch wenn noch eine CSV da ist.
	if rec := del(a.uid, "/api/backup/files/aside-2026-12-26.json"); rec.Code != 200 {
		t.Fatalf("vorletzte JSON: %d", rec.Code)
	}
	rec = del(a.uid, "/api/backup/files/aside-2026-12-28.json")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "backup_last_json") ||
		!exists(dirA, "aside-2026-12-28.json") || !exists(dirA, "aside-2026-12-28.csv") {
		t.Fatalf("letzte JSON: %d %s", rec.Code, rec.Body.String())
	}
}

// Nach einer Sicherung vor einer Änderung wird gleich aufgeräumt: nur die 5
// neuesten bleiben, die neue immer.
func TestBeforeBackupPrunes(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	a := seedUser(t, pool, 1, "")
	dir := filepath.Join(app.cfg.BackupDir, a.uid)
	_ = os.MkdirAll(dir, 0o700)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, backupLocation)
	for i := 1; i <= 7; i++ {
		n := "aside-vor-abgleich-" + now.AddDate(0, 0, -i).Format("2006-01-02") + "-120000.json"
		_ = os.WriteFile(filepath.Join(dir, n), []byte("{}"), 0o600)
	}
	name, err := app.writeBeforeBackup(context.Background(), a.uid, now, "verwerfen")
	if err != nil {
		t.Fatal(err)
	}
	left := listNames(t, dir)
	if len(left) != 5 || !contains(left, name) || contains(left, "aside-vor-abgleich-"+now.AddDate(0, 0, -5).Format("2006-01-02")+"-120000.json") {
		t.Fatalf("nach dem Anlegen: %v", left)
	}
}
