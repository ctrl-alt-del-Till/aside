package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Phase 2c: Deutsch und Englisch.

// Jede Spalte des CSV-Exports hat einen englischen Kopf.
func TestCSVHeadersEnglish(t *testing.T) {
	for _, c := range csvColumns(true, csvMeta{}) {
		if _, ok := csvHeaderEN[c.header]; !ok {
			t.Errorf("Spalte %q ohne englischen Kopf", c.header)
		}
	}
}

func TestCSVExportLanguage(t *testing.T) {
	render := func(lang string) string {
		var buf bytes.Buffer
		meta := csvMeta{Lang: lang, Fields: []dcField{{ID: 1, Name: "Media Condition"}}}
		if err := writeCollectionCSV(&buf, []CollectionItem{sampleItem()}, ';', meta); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	de, en := render("de"), render("en")
	header := func(s string) string { return strings.SplitN(s, "\r\n", 2)[0] }
	for _, want := range []string{"Künstler", "Land", "Standort", "Discogs: Media Condition"} {
		if !strings.Contains(header(de), want) {
			t.Errorf("deutscher Kopf ohne %q", want)
		}
	}
	for _, want := range []string{"Artist", "Country", "Location", "Discogs: Media Condition"} {
		if !strings.Contains(header(en), want) {
			t.Errorf("englischer Kopf ohne %q", want)
		}
	}
	if strings.Contains(header(en), "Künstler") || !strings.Contains(en, "Yes") && !strings.Contains(en, "No") {
		t.Errorf("englischer Export nicht übersetzt: %s", header(en))
	}
	// Dezimalkomma hängt am Trennzeichen, nicht an der Sprache
	if strings.Count(de, ",") == 0 || strings.Count(en, ",") == 0 {
		t.Error("Dezimalkomma bei Semikolon fehlt")
	}
}

func TestDiscardConfirmWords(t *testing.T) {
	for _, w := range []string{"VERWERFEN", "DISCARD", " DISCARD "} {
		if !discardConfirmed(w) {
			t.Errorf("%q nicht akzeptiert", w)
		}
	}
	for _, w := range []string{"", "JA", "VERWERFE", "discard", "verwerfen"} {
		if discardConfirmed(w) {
			t.Errorf("%q akzeptiert", w)
		}
	}
}

func TestMailsInBothLanguages(t *testing.T) {
	for _, lang := range []string{"de", "en"} {
		for _, m := range []mailText{welcomeMail(lang, "Till", "https://x"), resetMail(lang, "Till", "https://x"), emailChangeMail(lang, "Till", "neu@example.com", "https://x")} {
			if !strings.Contains(m.Subject, "aside") || strings.Contains(m.Subject+m.Plain+m.html("https://x"), "VinylVault") {
				t.Errorf("%s: Name falsch: %q", lang, m.Subject)
			}
			if !strings.Contains(m.Plain, "https://x") {
				t.Errorf("%s: Link fehlt", lang)
			}
		}
	}
	if !strings.Contains(resetMail("de", "T", "u").Subject, "Passwort") || !strings.Contains(resetMail("en", "T", "u").Subject, "password") {
		t.Error("Sprache der Mail stimmt nicht")
	}
}

func TestLocaleInProfile(t *testing.T) {
	pool := testDB(t)
	app := newTestApp(t, pool)
	s := seedUser(t, pool, 1, app.cfg.UploadsDir)

	put := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		app.handleUpdateProfile(rec, authed(httptest.NewRequest("PUT", "/api/auth/profile", strings.NewReader(body)), s.uid))
		return rec
	}
	if rec := put(`{"locale":"fr"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"locale_invalid"`) {
		t.Fatalf("ungültige Sprache: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"locale":"en"}`); rec.Code != http.StatusOK {
		t.Fatalf("Sprache speichern: %d %s", rec.Code, rec.Body.String())
	}
	u, err := app.loadUser(context.Background(), s.uid)
	if err != nil || u.Locale != "en" {
		t.Fatalf("Sprache nicht gespeichert: %v %+v", err, u)
	}
}

// Eine deutsche Sicherung lässt sich bei englischer Oberfläche wiederherstellen:
// die Sprache bleibt Englisch, deutsche Inhalte und alte Texte bleiben unverändert.
func TestRestoreGermanBackupWithEnglishUI(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	app := newTestApp(t, pool)
	s := seedUser(t, pool, 1, app.cfg.UploadsDir)

	// Deutscher Stand: Standort, alter Papierkorb-Grund ohne Code
	_, _ = pool.Exec(ctx, `UPDATE users SET locale = 'de' WHERE id = $1`, s.uid)
	_, _ = pool.Exec(ctx, `UPDATE collection_items SET shelf_location = 'Keller / Regal 2' WHERE id = $1`, s.itemIDs[0])
	_, _ = pool.Exec(ctx, `UPDATE trash_items SET reason = 'von Hand gelöscht', reason_msg = NULL WHERE user_id = $1`, s.uid)
	bf, err := buildBackup(ctx, pool, s.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := marshalBackup(bf)

	// Oberfläche jetzt Englisch, danach wiederherstellen
	_, _ = pool.Exec(ctx, `UPDATE users SET locale = 'en' WHERE id = $1`, s.uid)
	pb, err := parseBackup(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.restoreBackup(ctx, s.uid, pb); err != nil {
		t.Fatal(err)
	}
	u, _ := app.loadUser(ctx, s.uid)
	if u.Locale != "en" {
		t.Errorf("Wiederherstellung hat die Sprache umgestellt: %q", u.Locale)
	}
	var shelf string
	_ = pool.QueryRow(ctx, `SELECT shelf_location FROM collection_items WHERE id = $1`, s.itemIDs[0]).Scan(&shelf)
	if shelf != "Keller / Regal 2" {
		t.Errorf("Standort: %q", shelf)
	}

	rec := httptest.NewRecorder()
	app.handleListTrash(rec, authed(httptest.NewRequest("GET", "/api/discogs/trash", nil), s.uid))
	var body struct {
		Items []struct {
			Reason *msg `json:"reason"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Items) == 0 {
		t.Fatalf("Papierkorb: %v %s", err, rec.Body.String())
	}
	for _, it := range body.Items {
		if it.Reason == nil || it.Reason.Code != "" || it.Reason.Text != "von Hand gelöscht" {
			t.Errorf("alter Text nicht unverändert: %+v", it.Reason)
		}
	}

	// Englischer CSV-Export desselben Stands
	rec = httptest.NewRecorder()
	app.handleExportCollection(rec, authed(httptest.NewRequest("GET", "/api/collection/export?format=csv&sep=semicolon&lang=en", nil), s.uid))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Location") || !strings.Contains(rec.Body.String(), "Keller / Regal 2") {
		t.Errorf("englischer Export: %d %.200s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "aside-collection-") {
		t.Errorf("Dateiname: %s", rec.Header().Get("Content-Disposition"))
	}
}

// Neue gespeicherte Texte kommen als Code; der Text bleibt für Logs erhalten.
func TestTrashReasonStoredAsCode(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	app := newTestApp(t, pool)
	s := seedUser(t, pool, 1, app.cfg.UploadsDir)
	_, _ = pool.Exec(ctx, `UPDATE collection_items SET discogs_instance_id = NULL WHERE user_id = $1`, s.uid)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := trashCollectionItem(ctx, tx, s.uid, s.itemIDs[0], newMsg("reason_manual_delete", "von Hand gelöscht")); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit(ctx)
	var reason string
	var raw []byte
	_ = pool.QueryRow(ctx, `SELECT reason, reason_msg FROM trash_items WHERE item_id = $1`, s.itemIDs[0]).Scan(&reason, &raw)
	m := msgFromJSON(raw)
	if reason != "von Hand gelöscht" || m == nil || m.Code != "reason_manual_delete" {
		t.Fatalf("gespeichert: %q %s", reason, raw)
	}
}
