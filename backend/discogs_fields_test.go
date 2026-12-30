package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Tests für Zustand (Platte, Hülle) und Notizen (Phase 3b). Schreibanfragen
// gehen nur an den nachgebauten Discogs-Server.

const (
	fieldsPath = "/users/testsammler/collection/folders/1/releases/1100/instances/11/fields/"
)

// setupFields: verknüpftes Exemplar mit Zustand VG+ / VG und Notizen „alt“.
func setupFields(t *testing.T, mode string) (*syncEnv, string) {
	t.Helper()
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(obIID, obRID, "Band", "Platte", day(2020, 1, 1), "Very Good Plus (VG+)", "Very Good (VG)", "alt")}
	})
	e.mustApply(e.preview(syncModeSync))
	id := e.str(`SELECT id::text FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2`, e.uid, obIID)
	if m, s, n := e.localFields(id); m != "VG+" || s != "VG" || n != "alt" {
		t.Fatalf("Ausgangslage: %q %q %q", m, s, n)
	}
	e.app.cfg.DiscogsWriteMode = mode
	return e, id
}

func (e *syncEnv) localFields(id string) (media, sleeve, notes string) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT media_condition, sleeve_condition, COALESCE(notes,'') FROM collection_items WHERE id::text = $1`, id).
		Scan(&media, &sleeve, &notes); err != nil {
		e.t.Fatal(err)
	}
	return
}

// updateItem: Exemplar wie die Detailansicht speichern (PUT /api/collection/{id}).
func (e *syncEnv) updateItem(id string, mod func(c *CollectionItem)) *httptest.ResponseRecorder {
	e.t.Helper()
	row := e.pool.QueryRow(context.Background(), `SELECT `+selectItemCols+` FROM collection_items WHERE id::text = $1`, id)
	it, err := scanCollectionRow(row)
	if err != nil {
		e.t.Fatal(err)
	}
	mod(it)
	b, _ := json.Marshal(it)
	req := authed(httptest.NewRequest("PUT", "/api/collection/"+id, bytes.NewReader(b)), e.uid)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	e.app.handleUpdateItem(rec, req)
	return rec
}

func (e *syncEnv) mustUpdate(id string, mod func(c *CollectionItem)) {
	e.t.Helper()
	if rec := e.updateItem(id, mod); rec.Code != 200 {
		e.t.Fatalf("Speichern: %d %s", rec.Code, rec.Body.String())
	}
}

// fieldWrites: gesendete Feldwerte in Reihenfolge, als „Feld=Wert“.
func (e *syncEnv) fieldWrites() []string {
	var out []string
	e.fake.set(func(f *fakeDiscogs) {
		for i, l := range f.writeLog {
			if strings.HasPrefix(l, "POST "+fieldsPath) {
				v, _ := f.writeBodies[i]["value"].(string)
				out = append(out, strings.TrimPrefix(l, "POST "+fieldsPath)+"="+v)
			}
		}
	})
	return out
}

func (e *syncEnv) fakeField(fid int) string {
	var v string
	e.fake.set(func(f *fakeDiscogs) { v = instanceFieldValue(f.instances[0], fid) })
	return v
}

func (e *syncEnv) lastErrCode() string {
	return e.str(`SELECT COALESCE(last_error_msg->>'code', '') FROM discogs_outbox WHERE user_id = $1 ORDER BY id DESC LIMIT 1`, e.uid)
}

// Zustand und Notizen gehen über das zugeordnete Feld zu Discogs, als exakte
// Option; erledigt erst nach dem Nachlesen.
func TestOutboxFieldsSendExactOptionAndVerify(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustUpdate(id, func(c *CollectionItem) {
		c.MediaCondition, c.SleeveCondition, c.Notes = "NM", "M", "  neu\r\nzweite Zeile  "
	})
	if m, s, n := e.localFields(id); m != "NM" || s != "M" || n != "neu\nzweite Zeile" {
		t.Fatalf("lokal: %q %q %q", m, s, n)
	}
	if got := e.states(); got != "pending,pending,pending" {
		t.Fatalf("Einträge: %s", got)
	}
	e.drainOutbox()
	if e.posts() != 0 {
		t.Fatal("ohne „Senden starten“ gesendet")
	}
	e.mustConfirm()
	e.drainOutbox()
	want := []string{"1=Near Mint (NM or M-)", "2=Mint (M)", "3=neu\nzweite Zeile"}
	if got := e.fieldWrites(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("gesendet: %q", got)
	}
	if got := e.states(); got != "done,done,done" {
		t.Fatalf("Einträge: %s", got)
	}
	if e.fakeField(1) != "Near Mint (NM or M-)" || e.fakeField(3) != "neu\nzweite Zeile" {
		t.Fatal("bei Discogs nicht gesetzt")
	}
	// Zweiter Abgleich: nichts zu tun, nichts wird gesendet.
	if j := e.preview(syncModeSync); len(j.Plan.Updates) != 0 {
		t.Fatalf("Abgleich danach: %+v", j.Plan.Updates)
	}
	e.drainOutbox()
	if len(e.fieldWrites()) != 3 {
		t.Fatal("erneut gesendet")
	}
}

// off: Zustand und Notizen bleiben gesperrt, kein Eintrag. dry-run: zeigt die
// genaue Anfrage, sendet nichts.
func TestOutboxFieldsOffLockedDryRunShows(t *testing.T) {
	e, id := setupFields(t, discogsWriteOff)
	for name, mod := range map[string]func(c *CollectionItem){
		"Platte":  func(c *CollectionItem) { c.MediaCondition = "NM" },
		"Hülle":   func(c *CollectionItem) { c.SleeveCondition = "M" },
		"Notizen": func(c *CollectionItem) { c.Notes = "neu" },
	} {
		if rec := e.updateItem(id, mod); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "discogs_locked") {
			t.Errorf("%s bei off: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	// Unverändert speichern (Notizen mit anderen Zeilenenden) geht weiter.
	e.mustUpdate(id, func(c *CollectionItem) { c.ShelfLocation = "Regal 1"; c.Notes = " alt\r\n" })
	if e.states() != "" {
		t.Fatalf("Einträge bei off: %s", e.states())
	}

	e.app.cfg.DiscogsWriteMode = discogsWriteDryRun
	e.mustUpdate(id, func(c *CollectionItem) { c.SleeveCondition = "M" })
	e.drainOutbox()
	var info dryRunInfo
	_ = json.Unmarshal([]byte(e.str(`SELECT dry_run::text FROM discogs_outbox WHERE user_id = $1`, e.uid)), &info)
	if info.Method != "POST" || info.Path != fieldsPath+"2" || info.Body["value"] != "Mint (M)" || info.DiscogsValue != "VG" {
		t.Fatalf("Probelauf: %+v", info)
	}
	if e.fake.writeCount() != 0 || e.states() != "pending" {
		t.Fatalf("Probelauf hat gesendet: %d %s", e.fake.writeCount(), e.states())
	}
}

// Auswahlwerte müssen exakt einer Option entsprechen, sonst Fehler vor dem Senden.
func TestOutboxFieldOptionCheckedBeforeSending(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	// „NM“ ist keine Option des Hüllen-Felds im nachgebauten Server.
	rec := e.updateItem(id, func(c *CollectionItem) { c.SleeveCondition = "NM"; c.ShelfLocation = "Regal 9" })
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "discogs_option_invalid") {
		t.Fatalf("ungültige Option: %d %s", rec.Code, rec.Body.String())
	}
	if _, s, _ := e.localFields(id); s != "VG" || e.states() != "" ||
		e.str(`SELECT COALESCE(shelf_location,'') FROM collection_items WHERE id::text = $1`, id) != "" {
		t.Fatal("bei Fehler trotzdem gespeichert")
	}

	// Option verschwindet nach dem Einreihen: Fehler vor dem Senden, nichts gesendet.
	e.mustUpdate(id, func(c *CollectionItem) { c.MediaCondition = "M" })
	if _, err := e.pool.Exec(context.Background(), `UPDATE discogs_fields SET options = '["Mint", "Mint (M)", "Very Good (VG)"]' WHERE user_id = $1 AND field_id = 1`, e.uid); err != nil {
		t.Fatal(err)
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.states() != "failed" || e.lastErrCode() != "outbox_option_invalid" || e.fake.writeCount() != 0 {
		t.Fatalf("zwei passende Optionen: %s %s, %d gesendet", e.states(), e.lastErrCode(), e.fake.writeCount())
	}

	// Feld bei Discogs entfernt: Fehler vor dem Senden.
	if _, err := e.pool.Exec(context.Background(), `UPDATE discogs_fields SET options = '["Mint (M)"]' WHERE user_id = $1 AND field_id = 1`, e.uid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET field_id = 99 WHERE user_id = $1`, e.uid); err != nil {
		t.Fatal(err)
	}
	if rec := e.call(e.app.handleOutboxRetry, "POST", "/", "", "entry", e.lastID()); rec.Code != 200 {
		t.Fatalf("Erneut versuchen: %d", rec.Code)
	}
	e.drainOutbox()
	if e.states() != "failed" || e.lastErrCode() != "outbox_field_missing" || e.fake.writeCount() != 0 {
		t.Fatalf("fehlendes Feld: %s %s", e.states(), e.lastErrCode())
	}
}

// Kein zugeordnetes Feld: nichts raten, Änderung ablehnen.
func TestOutboxFieldUnmapped(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	if _, err := e.pool.Exec(context.Background(), `DELETE FROM discogs_fields WHERE user_id = $1 AND field_id = 2`, e.uid); err != nil {
		t.Fatal(err)
	}
	rec := e.updateItem(id, func(c *CollectionItem) { c.SleeveCondition = "M" })
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "discogs_field_unmapped") {
		t.Fatalf("ohne Feld: %d %s", rec.Code, rec.Body.String())
	}
	// Eigene Zuordnung in den Einstellungen gilt.
	if _, err := e.pool.Exec(context.Background(), `UPDATE users SET discogs_field_map = '{"sleeve": 4}' WHERE id = $1`, e.uid); err != nil {
		t.Fatal(err)
	}
	e.mustUpdate(id, func(c *CollectionItem) { c.SleeveCondition = "M" })
	if e.str(`SELECT field_id::text FROM discogs_outbox WHERE user_id = $1`, e.uid) != "4" {
		t.Fatal("eigene Zuordnung nicht genutzt")
	}
}

// Leerer Wert: Discogs nimmt ihn womöglich an, ohne ihn umzusetzen. Das
// Nachlesen erkennt das, ohne erneut zu senden.
func TestOutboxEmptyValueAcceptedButIgnored(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustConfirm()
	e.mustUpdate(id, func(c *CollectionItem) { c.Notes = "   "; c.MediaCondition = "" })
	if m, _, n := e.localFields(id); m != "" || n != "" {
		t.Fatalf("lokal: %q %q", m, n)
	}
	e.drainOutbox()
	if got := e.fieldWrites(); strings.Join(got, "|") != "1=|3=" {
		t.Fatalf("gesendet: %q", got)
	}
	if e.states() != "verifying,verifying" {
		t.Fatalf("nach dem Senden: %s", e.states())
	}
	// Abgleich währenddessen überschreibt die Felder nicht.
	e.mustApply(e.preview(syncModeSync))
	if m, _, n := e.localFields(id); m != "" || n != "" {
		t.Fatalf("Abgleich hat überschrieben: %q %q", m, n)
	}
	for i := 0; i < 2; i++ {
		e.checkDue()
		e.drainOutbox()
	}
	if e.states() != "failed,failed" || e.lastErrCode() != "outbox_not_applied" {
		t.Fatalf("nicht übernommen: %s %s", e.states(), e.lastErrCode())
	}
	if len(e.fieldWrites()) != 2 || e.fakeField(3) != "alt" {
		t.Fatalf("erneut gesendet oder geändert: %q", e.fieldWrites())
	}
	// Verwerfen: lokal wieder der Stand von Discogs.
	for _, oid := range strings.Split(e.str(`SELECT string_agg(id::text, ',') FROM discogs_outbox WHERE user_id = $1`, e.uid), ",") {
		if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", oid); rec.Code != 200 {
			t.Fatalf("Verwerfen: %d", rec.Code)
		}
	}
	if m, _, n := e.localFields(id); m != "VG+" || n != "alt" {
		t.Fatalf("nach Verwerfen: %q %q", m, n)
	}
}

// Notizen: Zeilenenden und Leerraum am Rand zählen beim Vergleich nicht.
func TestOutboxNotesNormalizedCompare(t *testing.T) {
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(obIID, obRID, "Band", "Platte", day(2020, 1, 1), "", "", "Zeile 1\r\nZeile 2  ")}
	})
	e.mustApply(e.preview(syncModeSync))
	id := e.str(`SELECT id::text FROM collection_items WHERE user_id = $1`, e.uid)
	if _, _, n := e.localFields(id); n != "Zeile 1\nZeile 2" {
		t.Fatalf("Abgleich: %q", n)
	}
	if j := e.preview(syncModeSync); len(j.Plan.Updates) != 0 {
		t.Fatal("zweiter Abgleich ändert etwas")
	}
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	e.mustConfirm()
	// Gleicher Text mit anderen Zeilenenden: kein Eintrag.
	e.mustUpdate(id, func(c *CollectionItem) { c.Notes = "  Zeile 1\r\nZeile 2\n" })
	if e.states() != "" {
		t.Fatalf("Eintrag ohne Änderung: %s", e.states())
	}
	// Discogs liefert den gesendeten Text später mit \r\n und Leerraum zurück.
	e.fake.set(func(f *fakeDiscogs) { f.applyMode = "ignore" })
	e.mustUpdate(id, func(c *CollectionItem) { c.Notes = "Zeile 1\nZeile 3" })
	e.drainOutbox()
	if e.states() != "verifying" {
		t.Fatalf("nach dem Senden: %s", e.states())
	}
	e.fake.set(func(f *fakeDiscogs) { f.instances[0].Notes = []dcNote{{FieldID: 3, Value: "Zeile 1\r\nZeile 3 \n"}} })
	e.checkDue()
	e.drainOutbox()
	if e.states() != "done" || e.count(`SELECT COUNT(*) FROM discogs_conflicts WHERE user_id = $1`, e.uid) != 0 {
		t.Fatalf("Vergleich: %s", e.states())
	}
}

// Abgleich bei wartenden Änderungen: Felder mit offenem Eintrag bleiben,
// andere Felder übernimmt der Abgleich.
func TestSyncKeepsOpenFieldWrites(t *testing.T) {
	e, id := setupFields(t, discogsWriteDryRun)
	e.mustUpdate(id, func(c *CollectionItem) { c.Notes = "lokal neu" })
	e.fake.set(func(f *fakeDiscogs) {
		f.instances[0].Notes = []dcNote{{FieldID: 1, Value: "Mint (M)"}, {FieldID: 2, Value: "Very Good (VG)"}, {FieldID: 3, Value: "bei Discogs neu"}}
	})
	j := e.preview(syncModeSync)
	if j.Plan.WriteHeld != 1 {
		t.Fatalf("zurückgehalten: %d", j.Plan.WriteHeld)
	}
	e.mustApply(j)
	if m, _, n := e.localFields(id); m != "M" || n != "lokal neu" {
		t.Fatalf("nach Abgleich: %q %q", m, n)
	}
}

// Konflikt: dasselbe Feld in der App und bei Discogs geändert. Lokal gewinnt,
// beide Werte stehen in der Konfliktliste; „Wert von Discogs übernehmen“ ist
// eine neue Änderung.
func TestOutboxFieldConflict(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustUpdate(id, func(c *CollectionItem) { c.MediaCondition = "NM" })
	e.fake.set(func(f *fakeDiscogs) { f.instances[0].Notes[0].Value = "Mint (M)" })
	e.mustConfirm()
	e.drainOutbox()
	if got := e.fieldWrites(); len(got) != 1 || got[0] != "1=Near Mint (NM or M-)" {
		t.Fatalf("gesendet: %q", got)
	}
	st := e.outboxStatus()
	if len(st.Conflicts) != 1 {
		t.Fatalf("Konflikte: %+v", st.Conflicts)
	}
	c := st.Conflicts[0]
	if c.Kind != "media" || canonAny(c.LocalValue) != `"NM"` || canonAny(c.DiscogsValue) != `"M"` || canonAny(c.BaseValue) != `"VG+"` {
		t.Fatalf("Konflikt: %+v", c)
	}
	if rec := e.call(e.app.handleConflictTakeDiscogs, "POST", "/", "", "conflict", e.str(`SELECT id::text FROM discogs_conflicts WHERE user_id = $1`, e.uid)); rec.Code != 200 {
		t.Fatalf("übernehmen: %d %s", rec.Code, rec.Body.String())
	}
	e.drainOutbox()
	if m, _, _ := e.localFields(id); m != "M" || e.fakeField(1) != "Mint (M)" || e.states() != "done,done" {
		t.Fatalf("nach Übernehmen: %q %q %s", m, e.fakeField(1), e.states())
	}
}

// Die Feldzuordnung bleibt, solange Änderungen an Zustand oder Notizen offen sind.
func TestFieldMapLockedWhileFieldWritesOpen(t *testing.T) {
	e, id := setupFields(t, discogsWriteDryRun)
	e.mustUpdate(id, func(c *CollectionItem) { c.Notes = "neu" })
	rec := e.call(e.app.handleSetFieldMap, "PUT", "/api/discogs/field-map", `{"notes": 4}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "field_map_outbox_open") {
		t.Fatalf("Zuordnung ändern: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.lastID()); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if rec := e.call(e.app.handleSetFieldMap, "PUT", "/api/discogs/field-map", `{"notes": 4}`); rec.Code != 200 {
		t.Fatalf("nach Verwerfen: %d", rec.Code)
	}
}
