package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// fakeUpstream: nachgebaute Bildserver; zeichnet alle angefragten Adressen auf.
type fakeUpstream struct {
	mu   sync.Mutex
	seen []string
	resp map[string]func() *http.Response
}

func (f *fakeUpstream) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.seen = append(f.seen, r.URL.String())
	f.mu.Unlock()
	if mk, ok := f.resp[r.URL.String()]; ok {
		res := mk()
		res.Request = r
		return res, nil
	}
	return nil, errors.New("unbekannte Adresse")
}

func upstreamResp(status int, ctype, body string, hdr ...string) func() *http.Response {
	return func() *http.Response {
		h := http.Header{}
		if ctype != "" {
			h.Set("Content-Type", ctype)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			h.Set(hdr[i], hdr[i+1])
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
	}
}

const tinyPNG = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89"

// Fund 6: Bild-Proxy nur für echte Bilder von erlaubten Hosts, auch nach
// Weiterleitungen.
func TestImageProxyOnlyImages(t *testing.T) {
	app, h, _ := netApp(t)
	uid := userWithPassword(t, app, "a@example.invalid", true)
	tok, _ := app.createSession(context.Background(), uid)
	c := &http.Cookie{Name: authCookieName, Value: tok}
	up := &fakeUpstream{resp: map[string]func() *http.Response{
		"https://i.discogs.com/ok.png":        upstreamResp(200, "image/png", tinyPNG),
		"https://i.discogs.com/x.svg":         upstreamResp(200, "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"https://i.discogs.com/fake.png":      upstreamResp(200, "image/png", "<html><script>alert(1)</script></html>"),
		"https://i.discogs.com/redir":         upstreamResp(302, "", "", "Location", "http://169.254.169.254/latest/meta-data"),
		"https://i.discogs.com/redir2":        upstreamResp(302, "", "", "Location", "https://evil.example/x.png"),
		"https://i.discogs.com/redir-ok":      upstreamResp(302, "", "", "Location", "https://ia800.us.archive.org/ok.png"),
		"https://ia800.us.archive.org/ok.png": upstreamResp(200, "image/png", tinyPNG),
	}}
	app.httpClient = &http.Client{Transport: up, Timeout: 5 * time.Second}

	get := func(u string) *httptest.ResponseRecorder {
		return doReq(h, "GET", "/api/image-proxy?url="+u, "", reqOpts{way: wayLAN, cookie: c})
	}
	if rec := get("https://i.discogs.com/ok.png"); rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("gültiges Bild: %d %v", rec.Code, rec.Header())
	}
	if rec := get("https://i.discogs.com/redir-ok"); rec.Code != 200 {
		t.Errorf("Weiterleitung zu erlaubtem Host: %d", rec.Code)
	}
	for _, u := range []string{"https://i.discogs.com/x.svg", "https://i.discogs.com/fake.png", "https://i.discogs.com/redir", "https://i.discogs.com/redir2"} {
		rec := get(u)
		if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "<script>") {
			t.Errorf("%s: %d %q", u, rec.Code, rec.Body.String())
		}
	}
	for u, want := range map[string]int{
		"http://i.discogs.com/ok.png":              400,
		"https://user" + "@i.discogs.com/ok.png":   400,
		"https://evil.example/ok.png":              403,
		"https://i.discogs.com:8443/ok.png":        403,
		"https://i.discogs.com.evil.example/a":     403,
		"https://169.254.169.254/latest/meta-data": 403,
	} {
		if rec := get(u); rec.Code != want {
			t.Errorf("%s: %d, erwartet %d", u, rec.Code, want)
		}
	}
	for _, s := range up.seen {
		if strings.Contains(s, "169.254") || strings.Contains(s, "evil.example") {
			t.Errorf("Server hat %s abgerufen", s)
		}
	}
}

// Fund 11: Sicherheits-Header, keine Umleitung auf https, kein HSTS.
func TestSecurityHeaders(t *testing.T) {
	app, h, _ := netApp(t)
	a := seedUser(t, app.db, 1, app.cfg.UploadsDir)
	for _, path := range []string{"/api/health", "/"} {
		rec := doReq(h, "GET", path, "", reqOpts{way: wayLAN})
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "script-src 'self'") {
			t.Errorf("%s: CSP %q", path, csp)
		}
		if strings.Contains(csp, "upgrade-insecure-requests") || rec.Header().Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: Umleitung auf https oder HSTS gesetzt", path)
		}
		for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "same-origin"} {
			if rec.Header().Get(k) != v {
				t.Errorf("%s: %s = %q", path, k, rec.Header().Get(k))
			}
		}
	}
	var photoID string
	_ = app.db.QueryRow(context.Background(), `SELECT id::text FROM item_photos WHERE filename = $1`, a.photoNames[0]).Scan(&photoID)
	if rec := servePhoto(app, a.uid, photoID); !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Error("Foto ohne CSP sandbox")
	}
}

// Fund 12: Discogs-Links nur über https://www.discogs.com/.
func TestDiscogsURLSanitized(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.discogs.com/release/1-x":      "https://www.discogs.com/release/1-x",
		"https://discogs.com/release/2":            "https://discogs.com/release/2",
		"javascript:alert(1)":                      "",
		"JavaScript:alert(1)":                      "",
		"http://www.discogs.com/release/1":         "",
		"https://www.discogs.com.evil.example/x":   "",
		"https://user" + "@www.discogs.com/x":      "",
		"data:text/html,<script>alert(1)</script>": "",
		"": "",
	} {
		if got := safeDiscogsURL(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
	app, h, _ := netApp(t)
	a := seedUser(t, app.db, 1, "")
	ctx := context.Background()
	// Auch Werte aus einer Sicherung oder direkt in der Datenbank kommen nie als Link an.
	_, _ = app.db.Exec(ctx, `UPDATE collection_items SET discogs_url = 'javascript:alert(1)' WHERE user_id = $1`, a.uid)
	_, _ = app.db.Exec(ctx, `UPDATE wantlist_items SET discogs_url = 'javascript:alert(1)' WHERE user_id = $1`, a.uid)
	tok, _ := app.createSession(ctx, a.uid)
	c := &http.Cookie{Name: authCookieName, Value: tok}
	for _, path := range []string{"/api/collection", "/api/collection/" + a.itemIDs[0], "/api/wantlist"} {
		rec := doReq(h, "GET", path, "", reqOpts{way: wayLAN, cookie: c})
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "javascript:") {
			t.Errorf("%s: %d enthält javascript:", path, rec.Code)
		}
	}
	rec := doReq(h, "POST", "/api/wantlist", `{"artist":"A","title":"T","discogs_url":"javascript:alert(2)"}`, reqOpts{way: wayLAN, cookie: c})
	if strings.Contains(rec.Body.String(), "javascript:") {
		t.Errorf("Wantlist anlegen: %s", rec.Body.String())
	}
	if n := countRows(t, app.db, `SELECT COUNT(*) FROM wantlist_items WHERE discogs_url LIKE 'javascript:alert(2)%'`); n != 0 {
		t.Error("javascript:-Link gespeichert")
	}
}

// Fund 13: Interne Fehlertexte gehen nur ins Log, nicht an den Browser.
func TestInternalErrorsOnlyInLog(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	secret := `ERROR: relation "geheime_tabelle" does not exist (SQLSTATE 42P01)`

	rec := httptest.NewRecorder()
	writeErrorErr(rec, 500, "record_save_failed", errors.New(secret))
	if strings.Contains(rec.Body.String(), "geheime_tabelle") || !strings.Contains(rec.Body.String(), `"code":"record_save_failed"`) {
		t.Errorf("ohne Code: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writeErrorErr(rec, 500, "x", wrapCode("sync_apply_failed", "Einspielen fehlgeschlagen", errors.New(secret)))
	if strings.Contains(rec.Body.String(), "geheime_tabelle") || !strings.Contains(rec.Body.String(), `"code":"sync_apply_failed"`) {
		t.Errorf("mit Code und interner Ursache: %s", rec.Body.String())
	}
	// Ursachen mit eigenem Code bleiben erhalten.
	rec = httptest.NewRecorder()
	writeErrorErr(rec, 400, "x", wrapCode("restore_invalid", "Die Sicherung ist ungültig", errCode("backup_table_missing", "fehlt", "table", "playlists")))
	if !strings.Contains(rec.Body.String(), "backup_table_missing") {
		t.Errorf("Ursache mit Code fehlt: %s", rec.Body.String())
	}
	if !strings.Contains(buf.String(), "geheime_tabelle") {
		t.Error("interne Ursache steht nicht im Log")
	}
}

// Fund 16: Beim Löschen eines Kontos verschwinden Fotos und Sicherungen.
func TestDeleteAccountRemovesFiles(t *testing.T) {
	app, h, _ := netApp(t)
	uid := userWithPassword(t, app, "a@example.invalid", true)
	other := userWithPassword(t, app, "b@example.invalid", false)
	for _, dir := range []string{app.cfg.UploadsDir, app.cfg.BackupDir} {
		for _, u := range []string{uid, other} {
			_ = os.MkdirAll(filepath.Join(dir, u), 0o700)
			_ = os.WriteFile(filepath.Join(dir, u, "datei"), []byte("x"), 0o600)
		}
	}
	c := authCookie(login(t, h, wayLAN, "a@example.invalid", testPassword))
	rec := doReq(h, "DELETE", "/api/auth/account", `{"password":"`+testPassword+`"}`, reqOpts{way: wayLAN, cookie: c})
	if rec.Code != http.StatusOK {
		t.Fatalf("Konto löschen: %d %s", rec.Code, rec.Body.String())
	}
	for _, dir := range []string{app.cfg.UploadsDir, app.cfg.BackupDir} {
		if fileExists(filepath.Join(dir, uid, "datei")) {
			t.Errorf("Dateien in %s bleiben", dir)
		}
		if !fileExists(filepath.Join(dir, other, "datei")) {
			t.Errorf("Dateien des anderen Kontos in %s gelöscht", dir)
		}
	}
}

// Fund 17: Unbekannte Adressen brauchen beim Anmelden so lange wie bekannte
// und bekommen dieselbe Antwort.
func TestLoginSameForUnknownEmail(t *testing.T) {
	app, h, _ := netApp(t)
	hash, _ := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.DefaultCost)
	_, _ = app.db.Exec(context.Background(), `INSERT INTO users (email, username, password_hash) VALUES ('a@example.invalid', 'a', $1)`, string(hash))
	_ = dummyPasswordHash() // einmal vorab erzeugen
	measure := func(email string) (time.Duration, string) {
		start := time.Now()
		rec := doReq(h, "POST", "/api/auth/login", `{"email":"`+email+`","password":"falsch"}`, reqOpts{way: wayLAN})
		return time.Since(start), rec.Body.String() + rec.Result().Status
	}
	var known, unknown time.Duration
	var bodyKnown, bodyUnknown string
	for i := 0; i < 3; i++ {
		d, b := measure("a@example.invalid")
		known += d
		bodyKnown = b
		d, b = measure("unbekannt" + string(rune('a'+i)) + "@example.invalid")
		unknown += d
		bodyUnknown = b
	}
	if bodyKnown != bodyUnknown {
		t.Errorf("unterschiedliche Antworten: %q / %q", bodyKnown, bodyUnknown)
	}
	if unknown < known/3 {
		t.Errorf("unbekannte Adresse deutlich schneller: %v gegen %v", unknown, known)
	}
}

// Fund 18: Anfragen sind begrenzt, Fotos und Sicherungen haben eigene Grenzen.
func TestRequestBodyLimit(t *testing.T) {
	app, h, _ := netApp(t)
	userWithPassword(t, app, "a@example.invalid", true)
	c := authCookie(login(t, h, wayLAN, "a@example.invalid", testPassword))
	big := `{"username":"` + strings.Repeat("x", 2<<20) + `"}`
	rec := doReq(h, "PUT", "/api/auth/profile", big, reqOpts{way: wayLAN, cookie: c})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("2 MB an das Profil: %d", rec.Code)
	}
	// Ohne Längenangabe greift die Grenze beim Lesen.
	req := httptest.NewRequest("PUT", "/api/auth/profile", io.MultiReader(strings.NewReader(big)))
	req.ContentLength = -1
	req.RemoteAddr, req.Host = wayLAN.remote, wayLAN.host
	req.Header.Set("Origin", wayLAN.origin)
	req.AddCookie(c)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code == http.StatusOK {
		t.Error("2 MB ohne Längenangabe angenommen")
	}
	// Sicherungen bis 25 MB bleiben möglich: 2 MB werden gelesen und geprüft.
	rec = doReq(h, "POST", "/api/backup/restore/preview", `{"app":"aside","format_version":2,"tables":{},"x":"`+strings.Repeat("x", 2<<20)+`"}`, reqOpts{way: wayLAN, cookie: c})
	if rec.Code == http.StatusRequestEntityTooLarge {
		t.Error("Sicherung von 2 MB abgelehnt")
	}
}

// Fund 19: Keine E-Mail-Adressen im Log.
func TestNoEmailAddressesInLog(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	app, h, _ := netApp(t)
	app.cfg.SMTPHost, app.cfg.SMTPPort, app.cfg.SMTPFromEmail = "127.0.0.1", "1", "absender@example.invalid"
	app.cfg.SMTPUser, app.cfg.SMTPPass = "u", "p"
	userWithPassword(t, app, "geheim@example.invalid", true)
	c := authCookie(login(t, h, wayLAN, "geheim@example.invalid", testPassword))

	doReq(h, "POST", "/api/auth/forgot-password", `{"email":"geheim@example.invalid"}`, reqOpts{way: wayLAN})
	doReq(h, "POST", "/api/auth/request-email-change", `{"current_password":"`+testPassword+`","new_email":"neu-geheim@example.invalid"}`, reqOpts{way: wayLAN, cookie: c})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := strings.Count(buf.String(), "nicht gesendet") >= 2
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if strings.Count(out, "nicht gesendet") < 2 {
		t.Fatalf("Mailfehler nicht protokolliert: %s", out)
	}
	if strings.Contains(out, "geheim@example.invalid") {
		t.Errorf("E-Mail-Adresse im Log: %s", out)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// Fund 20: Docker-Container mit schreibgeschütztem Dateisystem, ohne
// Zusatzrechte, ohne Standardpasswort.
func TestComposeHardening(t *testing.T) {
	data, err := os.ReadFile("../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	app := s[strings.Index(s, "\n  app:"):]
	for _, want := range []string{"read_only: true", "- /tmp:", "cap_drop:\n      - ALL", "no-new-privileges:true"} {
		if !strings.Contains(app, want) {
			t.Errorf("app: %q fehlt", want)
		}
	}
	if strings.Contains(s, "POSTGRES_PASSWORD:-") || !strings.Contains(s, "${POSTGRES_PASSWORD:?") {
		t.Error("Datenbankpasswort mit Standardwert")
	}
	ign, _ := os.ReadFile("../.dockerignore")
	for _, want := range []string{"uploads", "backups", ".env", "*.dump"} {
		if !strings.Contains(string(ign), want) {
			t.Errorf(".dockerignore: %q fehlt", want)
		}
	}
}

// Discogs-Anmeldung per OAuth gibt es nicht mehr: alte Zugänge werden beim
// Start verworfen.
func TestOAuthTokensDiscarded(t *testing.T) {
	app, _, _ := netApp(t)
	uid := userWithPassword(t, app, "a@example.invalid", true)
	_, _ = app.db.Exec(context.Background(), `UPDATE users SET discogs_oauth_token_enc = 'x', discogs_oauth_secret_enc = 'y' WHERE id = $1`, uid)
	_, _ = app.db.Exec(context.Background(), `INSERT INTO discogs_oauth_states (request_token, request_secret_enc, user_id) VALUES ('t', 's', $1)`, uid)
	if err := MigrateDB(context.Background(), app.db); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, app.db, `SELECT COUNT(*) FROM users WHERE discogs_oauth_token_enc <> '' OR discogs_oauth_secret_enc <> ''`); n != 0 {
		t.Error("OAuth-Zugang nicht verworfen")
	}
	if n := countRows(t, app.db, `SELECT COUNT(*) FROM discogs_oauth_states`); n != 0 {
		t.Error("OAuth-Zwischenstände nicht verworfen")
	}
	u, _ := app.loadUser(context.Background(), uid)
	if u.DiscogsConnected {
		t.Error("Konto gilt ohne Token als verbunden")
	}
}
