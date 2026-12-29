package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Zwei Wege zur App, wie auf dem Server:
//   - Tailscale: tailscale serve auf dem Host, kommt über das Docker-Gateway
//     (vertrauenswürdiger Proxy) mit X-Forwarded-Proto https an.
//   - Heimnetz: direkt http://<IP>:8092, Absender ist das Gerät selbst.
const (
	testTailscaleOrigin = "https://aside.example.test"
	testLANOrigin       = "http://10.1.2.3:8092"
	testGateway         = "172.18.0.1"
	testLANClient       = "10.1.2.40"
	testTailnetClient   = "203.0.113.7"
)

// Testwerte, erkennbar keine Geheimnisse.
var (
	testPassword  = strings.Repeat("a", 12)
	testPassword2 = strings.Repeat("b", 12)
	testPassword3 = strings.Repeat("c", 12)
)

type netWay struct {
	name   string
	origin string
	host   string
	remote string
	xfp    string
	xff    string
}

var (
	wayTailscale = netWay{name: "Tailscale", origin: testTailscaleOrigin, host: "aside.example.test", remote: testGateway + ":51000", xfp: "https", xff: testTailnetClient}
	wayLAN       = netWay{name: "Heimnetz", origin: testLANOrigin, host: "10.1.2.3:8092", remote: testLANClient + ":52000"}
)

// netApp: App mit den Regeln des Servers (APP_BASE_URL, ALLOWED_ORIGINS,
// TRUSTED_PROXIES) und dem vollständigen Handler.
func netApp(t *testing.T) (*App, http.Handler, []routeInfo) {
	t.Helper()
	pool := testDB(t)
	app := newTestApp(t, pool)
	app.cfg.JWTSecret = []byte("test-secret-0123456789abcdef-0123456789")
	app.cfg.AppBaseURL = testTailscaleOrigin
	p, err := newNetPolicy(testTailscaleOrigin, testLANOrigin, testGateway)
	if err != nil {
		t.Fatal(err)
	}
	app.cfg.Net = p
	// Nie ins Netz: alle ausgehenden Anfragen schlagen fehl.
	app.httpClient = &http.Client{Transport: failTransport{}}
	app.cfg.DiscogsAPIBase = "http://127.0.0.1:1"
	h, routes := app.routes()
	return app, h, routes
}

type failTransport struct{}

func (failTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("Netzwerk im Test gesperrt")
}

type reqOpts struct {
	way    netWay
	cookie *http.Cookie
	origin *string // nil: Origin des Wegs bei schreibenden Anfragen
	host   string  // leer: Host des Wegs
	header map[string]string
}

func doReq(h http.Handler, method, path, body string, o reqOpts) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rd)
	req.RemoteAddr = o.way.remote
	req.Host = o.way.host
	if o.host != "" {
		req.Host = o.host
	}
	if o.way.xfp != "" {
		req.Header.Set("X-Forwarded-Proto", o.way.xfp)
	}
	if o.way.xff != "" {
		req.Header.Set("X-Forwarded-For", o.way.xff)
	}
	if o.origin != nil {
		if *o.origin != "" {
			req.Header.Set("Origin", *o.origin)
		}
	} else if isUnsafeMethod(method) {
		req.Header.Set("Origin", o.way.origin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range o.header {
		req.Header.Set(k, v)
	}
	if o.cookie != nil {
		req.AddCookie(o.cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func authCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == authCookieName && c.Value != "" {
			return c
		}
	}
	return nil
}

func strp(s string) *string { return &s }

// userWithPassword legt ein Konto mit echtem Passwort an.
func userWithPassword(t *testing.T, app *App, email string, admin bool) string {
	t.Helper()
	hash, _ := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	var id string
	if err := app.db.QueryRow(context.Background(), `INSERT INTO users (email, username, password_hash, is_admin) VALUES ($1, $1, $2, $3) RETURNING id::text`,
		email, string(hash), admin).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func login(t *testing.T, h http.Handler, way netWay, email, password string) *httptest.ResponseRecorder {
	t.Helper()
	return doReq(h, "POST", "/api/auth/login", `{"email":"`+email+`","password":"`+password+`"}`, reqOpts{way: way})
}

// Fund 2: Registrierung nur, solange es kein Konto gibt. Das erste wird Admin.
func TestRegistrationOnlyFirstAccount(t *testing.T) {
	app, h, _ := netApp(t)
	status := func() bool {
		rec := doReq(h, "GET", "/api/auth/registration", "", reqOpts{way: wayLAN})
		var r struct{ Open bool }
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		return r.Open
	}
	if !status() {
		t.Fatal("Registrierung bei leerer Datenbank geschlossen")
	}
	rec := doReq(h, "POST", "/api/auth/register", `{"email":"erst@example.invalid","password":"`+testPassword+`"}`, reqOpts{way: wayLAN})
	if rec.Code != http.StatusCreated {
		t.Fatalf("erstes Konto: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"is_admin":true`) {
		t.Error("erstes Konto ist kein Admin")
	}
	if status() {
		t.Error("Registrierung nach dem ersten Konto noch offen")
	}
	rec = doReq(h, "POST", "/api/auth/register", `{"email":"zweit@example.invalid","password":"`+testPassword+`"}`, reqOpts{way: wayLAN})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "registration_closed") {
		t.Errorf("zweites Konto: %d %s", rec.Code, rec.Body.String())
	}
	if n := countRows(t, app.db, `SELECT COUNT(*) FROM users`); n != 1 {
		t.Errorf("%d Konten, erwartet 1", n)
	}
}

// Fund 2: Auch gleichzeitige Anfragen ergeben genau ein Konto.
func TestRegistrationConcurrent(t *testing.T) {
	app, _, _ := netApp(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := app.createFirstUser(context.Background(), "k"+string(rune('a'+i))+"@example.invalid", "k", "x", "EUR", "de")
			if err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			} else if !errors.Is(err, errRegistrationClosed) {
				t.Errorf("unerwarteter Fehler: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if ok != 1 || countRows(t, app.db, `SELECT COUNT(*) FROM users`) != 1 {
		t.Errorf("%d erfolgreiche Registrierungen, erwartet 1", ok)
	}
}

// Fund N2: ADMIN_EMAIL vergibt keine Rechte, bestehende Admins bleiben.
func TestAdminEmailGrantsNothing(t *testing.T) {
	app, _, _ := netApp(t)
	plain := userWithPassword(t, app, "chef@example.invalid", false)
	admin := userWithPassword(t, app, "admin@example.invalid", true)
	t.Setenv("ADMIN_EMAIL", "chef@example.invalid")
	if err := MigrateDB(context.Background(), app.db); err != nil {
		t.Fatal(err)
	}
	var isAdmin bool
	_ = app.db.QueryRow(context.Background(), `SELECT is_admin FROM users WHERE id = $1`, plain).Scan(&isAdmin)
	if isAdmin {
		t.Error("ADMIN_EMAIL hat Admin-Rechte vergeben")
	}
	_ = app.db.QueryRow(context.Background(), `SELECT is_admin FROM users WHERE id = $1`, admin).Scan(&isAdmin)
	if !isAdmin {
		t.Error("bestehender Admin hat Rechte verloren")
	}
}

// Fund 3: Anmeldung nur per HttpOnly-Cookie; kein Token im JSON, kein
// Bearer-Header, kein ?token=.
func TestLoginCookieOnly(t *testing.T) {
	app, h, _ := netApp(t)
	userWithPassword(t, app, "a@example.invalid", true)
	rec := login(t, h, wayLAN, "a@example.invalid", testPassword)
	c := authCookie(rec)
	if rec.Code != http.StatusOK || c == nil || !c.HttpOnly {
		t.Fatalf("Anmeldung: %d, Cookie %+v", rec.Code, c)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if _, ok := body["token"]; ok {
		t.Error("Antwort enthält das Token")
	}
	if r := doReq(h, "GET", "/api/auth/me", "", reqOpts{way: wayLAN, cookie: c}); r.Code != http.StatusOK {
		t.Errorf("mit Cookie: %d", r.Code)
	}
	if r := doReq(h, "GET", "/api/auth/me", "", reqOpts{way: wayLAN, header: map[string]string{"Authorization": "Bearer " + c.Value}}); r.Code != http.StatusUnauthorized {
		t.Errorf("Bearer-Header angenommen: %d", r.Code)
	}
	if r := doReq(h, "GET", "/api/auth/me?token="+c.Value, "", reqOpts{way: wayLAN}); r.Code != http.StatusUnauthorized {
		t.Errorf("?token= angenommen: %d", r.Code)
	}
}

// Fund 3: Abmelden, Passwortwechsel und Zurücksetzen widerrufen Sitzungen.
func TestSessionsAreRevoked(t *testing.T) {
	app, h, _ := netApp(t)
	uid := userWithPassword(t, app, "a@example.invalid", true)
	me := func(c *http.Cookie) int {
		return doReq(h, "GET", "/api/auth/me", "", reqOpts{way: wayLAN, cookie: c}).Code
	}

	c1 := authCookie(login(t, h, wayLAN, "a@example.invalid", testPassword))
	doReq(h, "POST", "/api/auth/logout", "", reqOpts{way: wayLAN, cookie: c1})
	if me(c1) != http.StatusUnauthorized {
		t.Error("Token nach dem Abmelden noch gültig")
	}

	c2 := authCookie(login(t, h, wayLAN, "a@example.invalid", testPassword))
	c3 := authCookie(login(t, h, wayTailscale, "a@example.invalid", testPassword))
	rec := doReq(h, "PUT", "/api/auth/password", `{"current_password":"`+testPassword+`","new_password":"`+testPassword2+`"}`, reqOpts{way: wayLAN, cookie: c2})
	if rec.Code != http.StatusOK {
		t.Fatalf("Passwortwechsel: %d %s", rec.Code, rec.Body.String())
	}
	if me(c2) != http.StatusOK {
		t.Error("aktuelle Sitzung nach Passwortwechsel abgemeldet")
	}
	if me(c3) != http.StatusUnauthorized {
		t.Error("andere Sitzung nach Passwortwechsel noch gültig")
	}

	tok, err := app.createEmailToken(context.Background(), uid, "password_reset", "a@example.invalid", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rec = doReq(h, "POST", "/api/auth/reset-password", `{"token":"`+tok+`","new_password":"`+testPassword3+`"}`, reqOpts{way: wayLAN})
	if rec.Code != http.StatusOK {
		t.Fatalf("Zurücksetzen: %d %s", rec.Code, rec.Body.String())
	}
	if me(c2) != http.StatusUnauthorized {
		t.Error("Sitzung nach Zurücksetzen noch gültig")
	}

	// Gelöschtes Konto: Token ungültig.
	c4 := authCookie(login(t, h, wayLAN, "a@example.invalid", testPassword3))
	_, _ = app.db.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, uid)
	if me(c4) != http.StatusUnauthorized {
		t.Error("Token eines gelöschten Kontos gültig")
	}
}

// Fund 3: Secure nur bei HTTPS, X-Forwarded-Proto nur vom Proxy.
func TestSecureCookieOnlyOverHTTPS(t *testing.T) {
	app, h, _ := netApp(t)
	userWithPassword(t, app, "a@example.invalid", true)
	if c := authCookie(login(t, h, wayLAN, "a@example.invalid", testPassword)); c == nil || c.Secure {
		t.Errorf("Heimnetz (http) trotz APP_BASE_URL https: Secure=%v", c != nil && c.Secure)
	}
	if c := authCookie(login(t, h, wayTailscale, "a@example.invalid", testPassword)); c == nil || !c.Secure {
		t.Error("Tailscale (https über Proxy): Cookie ohne Secure")
	}
	spoof := wayLAN
	spoof.xfp = "https"
	if c := authCookie(login(t, h, spoof, "a@example.invalid", testPassword)); c == nil || c.Secure {
		t.Error("X-Forwarded-Proto aus dem Heimnetz wurde ausgewertet")
	}
}

// Anmelden, Speichern, Abmelden auf beiden Wegen.
func TestLoginSaveLogoutBothWays(t *testing.T) {
	app, h, _ := netApp(t)
	userWithPassword(t, app, "a@example.invalid", true)
	for _, way := range []netWay{wayTailscale, wayLAN} {
		t.Run(way.name, func(t *testing.T) {
			rec := login(t, h, way, "a@example.invalid", testPassword)
			c := authCookie(rec)
			if rec.Code != http.StatusOK || c == nil {
				t.Fatalf("Anmelden: %d %s", rec.Code, rec.Body.String())
			}
			rec = doReq(h, "PUT", "/api/auth/profile", `{"username":"neu-`+way.name+`"}`, reqOpts{way: way, cookie: c})
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "neu-"+way.name) {
				t.Fatalf("Speichern: %d %s", rec.Code, rec.Body.String())
			}
			if rec = doReq(h, "POST", "/api/auth/logout", "", reqOpts{way: way, cookie: c}); rec.Code != http.StatusOK {
				t.Fatalf("Abmelden: %d", rec.Code)
			}
			if rec = doReq(h, "GET", "/api/auth/me", "", reqOpts{way: way, cookie: c}); rec.Code != http.StatusUnauthorized {
				t.Errorf("nach dem Abmelden: %d", rec.Code)
			}
		})
	}
}

// Fund 7: Host bei allen Anfragen, Origin bei schreibenden Anfragen; kein CORS.
func TestHostAndOriginChecks(t *testing.T) {
	app, h, _ := netApp(t)
	userWithPassword(t, app, "a@example.invalid", true)
	c := authCookie(login(t, h, wayLAN, "a@example.invalid", testPassword))
	body := `{"username":"x"}`

	cases := []struct {
		name   string
		method string
		path   string
		o      reqOpts
		want   int
	}{
		{"fremder Host (DNS-Rebinding)", "GET", "/api/health", reqOpts{way: wayLAN, host: "boese.example:8092"}, http.StatusMisdirectedRequest},
		{"fremder Host Startseite", "GET", "/", reqOpts{way: wayLAN, host: "boese.example"}, http.StatusMisdirectedRequest},
		{"fremder Origin", "PUT", "/api/auth/profile", reqOpts{way: wayLAN, cookie: c, origin: strp("https://boese.example")}, http.StatusForbidden},
		{"fremder Origin mit erlaubtem Host als Teil", "PUT", "/api/auth/profile", reqOpts{way: wayLAN, cookie: c, origin: strp("http://10.1.2.3:8092.boese.example")}, http.StatusForbidden},
		{"Origin null", "PUT", "/api/auth/profile", reqOpts{way: wayLAN, cookie: c, origin: strp("null")}, http.StatusForbidden},
		{"ohne Origin", "PUT", "/api/auth/profile", reqOpts{way: wayLAN, cookie: c, origin: strp("")}, http.StatusForbidden},
		{"localhost-Seite gegen anderen Host", "PUT", "/api/auth/profile", reqOpts{way: wayLAN, cookie: c, origin: strp("http://localhost:3000")}, http.StatusForbidden},
		{"Heimnetz", "PUT", "/api/auth/profile", reqOpts{way: wayLAN, cookie: c}, http.StatusOK},
		{"Tailscale", "PUT", "/api/auth/profile", reqOpts{way: wayTailscale, cookie: c}, http.StatusOK},
		{"Healthcheck über 127.0.0.1", "GET", "/api/health", reqOpts{way: netWay{remote: "127.0.0.1:40000", host: "127.0.0.1:8092"}}, http.StatusOK},
		{"lesend mit fremdem Origin", "GET", "/api/auth/me", reqOpts{way: wayLAN, cookie: c, origin: strp("https://boese.example")}, http.StatusOK},
	}
	for _, tc := range cases {
		b := ""
		if tc.method == "PUT" {
			b = body
		}
		rec := doReq(h, tc.method, tc.path, b, tc.o)
		if rec.Code != tc.want {
			t.Errorf("%s: %d, erwartet %d (%s)", tc.name, rec.Code, tc.want, rec.Body.String())
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: CORS-Header gesetzt", tc.name)
		}
	}
	pre := doReq(h, "OPTIONS", "/api/auth/profile", "", reqOpts{way: wayLAN, origin: strp("https://boese.example"), header: map[string]string{"Access-Control-Request-Method": "PUT"}})
	if pre.Header().Get("Access-Control-Allow-Origin") != "" || pre.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Error("Preflight beantwortet CORS")
	}
}

// Fund 8: X-Forwarded-For nur vom Proxy; Heimnetz-Angaben werden ignoriert.
func TestClientIPOnlyFromProxy(t *testing.T) {
	p, err := newNetPolicy(testTailscaleOrigin, testLANOrigin, testGateway)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(remote, xff string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return r
	}
	cases := []struct{ remote, xff, want string }{
		{testLANClient + ":1", "198.51.100.9", testLANClient},
		{testLANClient + ":1", "", testLANClient},
		{testGateway + ":1", testTailnetClient, testTailnetClient},
		{testGateway + ":1", "198.51.100.9, " + testTailnetClient, testTailnetClient}, // erster Eintrag ist vom Client gefälscht
		{testGateway + ":1", "", testGateway},
	}
	for _, c := range cases {
		if got := p.clientIP(mk(c.remote, c.xff)); got != c.want {
			t.Errorf("%s / %q: %s, erwartet %s", c.remote, c.xff, got, c.want)
		}
	}
}

// Fund 8: Gefälschte X-Forwarded-For umgehen die Begrenzung je IP nicht,
// und je E-Mail gilt eine Wartezeit unabhängig von der Adresse.
func TestLoginThrottle(t *testing.T) {
	app, h, _ := netApp(t)
	userWithPassword(t, app, "a@example.invalid", true)
	limited := false
	for i := 0; i < 12; i++ {
		way := wayLAN
		way.xff = "198.51.100." + string(rune('1'+i%9))
		rec := doReq(h, "POST", "/api/auth/login", `{"email":"x`+string(rune('a'+i))+`@example.invalid","password":"falsch"}`, reqOpts{way: way})
		if rec.Code == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Error("Begrenzung je IP mit wechselnder X-Forwarded-For umgangen")
	}

	// Je E-Mail: nach 5 Fehlversuchen von verschiedenen Adressen gesperrt,
	// auch das richtige Passwort wird dann abgewiesen.
	app2, h2, _ := netApp(t)
	userWithPassword(t, app2, "b@example.invalid", true)
	for i := 0; i < 5; i++ {
		way := wayTailscale
		way.xff = "203.0.113." + string(rune('1'+i))
		doReq(h2, "POST", "/api/auth/login", `{"email":"b@example.invalid","password":"falsch"}`, reqOpts{way: way})
	}
	rec := login(t, h2, wayLAN, "b@example.invalid", testPassword)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "login_locked") {
		t.Errorf("nach 5 Fehlversuchen: %d %s", rec.Code, rec.Body.String())
	}
}

// Fund 5: Platzhalter und ungültige Schlüssel verhindern den Start.
func TestConfigRejectsPlaceholders(t *testing.T) {
	good := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	set := func(jwt, key string) error {
		t.Setenv("DATABASE_URL", "postgres://x@localhost/x_test")
		t.Setenv("JWT_SECRET", jwt)
		t.Setenv("ENCRYPTION_KEY", key)
		t.Setenv("APP_BASE_URL", "http://localhost:8092")
		t.Setenv("ALLOWED_ORIGINS", "")
		t.Setenv("TRUSTED_PROXIES", "")
		t.Setenv("UPLOADS_DIR", t.TempDir())
		_, err := LoadConfig()
		return err
	}
	bad := []struct{ jwt, key string }{
		{"CHANGE_ME_AT_LEAST_32_CHARS", good},
		{"change_me-change_me-change_me-change_me", good},
		{"kurz-1234567890", good},
		{"ein-langer-zufaelliger-wert-0123456789", "CHANGE_ME_64_HEX_CHARS"},
		{"ein-langer-zufaelliger-wert-0123456789", ""},
		{"ein-langer-zufaelliger-wert-0123456789", "0123"},
	}
	for _, b := range bad {
		if err := set(b.jwt, b.key); err == nil {
			t.Errorf("JWT_SECRET=%q ENCRYPTION_KEY=%q wurde angenommen", b.jwt, b.key)
		}
	}
	if err := set("ein-langer-zufaelliger-wert-0123456789", good); err != nil {
		t.Errorf("gültige Werte abgelehnt: %v", err)
	}
	t.Setenv("ALLOWED_ORIGINS", "kein-url")
	if _, err := LoadConfig(); err == nil {
		t.Error("ungültige ALLOWED_ORIGINS angenommen")
	}
}

// Fund 5: Tokens mit dem früheren Ersatzschlüssel werden umgeschlüsselt.
func TestLegacyEncryptionMigration(t *testing.T) {
	app, _, _ := netApp(t)
	newKey, _ := hex.DecodeString("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	legacy := make([]byte, 32)
	copy(legacy, []byte("alter-jwt-wert"))
	oldCfg := &Config{EncryptionKey: legacy}
	cfg := &Config{EncryptionKey: newKey, LegacyEncryptionKey: legacy}

	oldEnc, _ := oldCfg.EncryptString("persoenliches-token")
	curEnc, _ := cfg.EncryptString("anderes-token")
	uid := userWithPassword(t, app, "a@example.invalid", true)
	uid2 := userWithPassword(t, app, "b@example.invalid", false)
	_, _ = app.db.Exec(context.Background(), `UPDATE users SET discogs_personal_token_enc = $2 WHERE id = $1`, uid, oldEnc)
	_, _ = app.db.Exec(context.Background(), `UPDATE users SET discogs_personal_token_enc = $2 WHERE id = $1`, uid2, curEnc)

	n, err := migrateLegacyEncryption(context.Background(), app.db, cfg)
	if err != nil || n != 1 {
		t.Fatalf("umgeschlüsselt: %d, %v", n, err)
	}
	var p, s string
	_ = app.db.QueryRow(context.Background(), `SELECT discogs_personal_token_enc FROM users WHERE id = $1`, uid).Scan(&p)
	_ = app.db.QueryRow(context.Background(), `SELECT discogs_personal_token_enc FROM users WHERE id = $1`, uid2).Scan(&s)
	if v, err := cfg.DecryptString(p); err != nil || v != "persoenliches-token" {
		t.Errorf("Token nach Migration: %q, %v", v, err)
	}
	if s != curEnc {
		t.Error("bereits richtig verschlüsselter Wert wurde verändert")
	}
	if n, _ := migrateLegacyEncryption(context.Background(), app.db, cfg); n != 0 {
		t.Errorf("zweiter Lauf: %d", n)
	}
}

// Funde 9 und 10: Freigaben werden beim Start abgeschaltet.
func TestPublicSharingDisabledByMigration(t *testing.T) {
	app, _, _ := netApp(t)
	uid := userWithPassword(t, app, "a@example.invalid", true)
	_, _ = app.db.Exec(context.Background(), `UPDATE users SET public_share_enabled = TRUE, public_for_sale_enabled = TRUE, public_share_slug = 'x' WHERE id = $1`, uid)
	if err := MigrateDB(context.Background(), app.db); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, app.db, `SELECT COUNT(*) FROM users WHERE public_share_enabled OR public_for_sale_enabled`); n != 0 {
		t.Error("Freigabe nach dem Start noch aktiv")
	}
}

// Fund 4: Docker veröffentlicht den Port standardmäßig nur auf 127.0.0.1.
func TestComposeBindsLoopbackByDefault(t *testing.T) {
	data, err := os.ReadFile("../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.Contains(s, `"${BIND_ADDR:-127.0.0.1}:${PORT:-8092}:8092"`) {
		t.Error("Port-Freigabe ohne BIND_ADDR mit Standard 127.0.0.1")
	}
	if strings.Contains(s, `- "${PORT:-8092}:8092"`) || strings.Contains(s, "5432:5432") {
		t.Error("Port auf allen Schnittstellen veröffentlicht")
	}
}
