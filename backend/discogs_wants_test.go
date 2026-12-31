package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Wantlist zu Discogs (Phase 3e). Schreibanfragen gehen nur an den
// nachgebauten Server.

const wantRID = 2100
const wantPath = "/users/testsammler/wants/2100"

// setupWants: ein Eintrag auf der Discogs-Wantlist (Notiz „alt“, Bewertung 3),
// per Abgleich übernommen.
func setupWants(t *testing.T, mode string) (*syncEnv, string) {
	t.Helper()
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) { f.wants = []dcWant{fakeWant(wantRID, "Gesucht", "alt", 3)} })
	e.mustApply(e.preview(syncModeSync))
	wid := e.str(`SELECT id::text FROM wantlist_items WHERE user_id = $1 AND discogs_release_id = $2`, e.uid, wantRID)
	if wid == "" {
		t.Fatal("Ausgangslage: Wantlist-Eintrag fehlt")
	}
	e.app.cfg.DiscogsWriteMode = mode
	return e, wid
}

func (e *syncEnv) createWant(body map[string]any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	return e.call(e.app.handleCreateWantlistItem, "POST", "/", string(b))
}

func (e *syncEnv) updateWant(wid string, body map[string]any) *httptest.ResponseRecorder {
	if _, ok := body["priority"]; !ok {
		body["priority"] = "normal"
	}
	b, _ := json.Marshal(body)
	return e.call(e.app.handleUpdateWantlistItem, "PUT", "/", string(b), "id", wid)
}

func (e *syncEnv) deleteWant(wid string, discogs bool) *httptest.ResponseRecorder {
	target := "/api/wantlist/" + wid
	if discogs {
		target += "?discogs=1"
	}
	return e.call(e.app.handleDeleteWantlistItem, "DELETE", target, "", "id", wid)
}

func (e *syncEnv) wantStates(kind string) string {
	return e.str(`SELECT COALESCE(string_agg(state, ',' ORDER BY id), '') FROM discogs_outbox WHERE user_id = $1 AND kind = $2`, e.uid, kind)
}

func (e *syncEnv) fakeWantOf(rid int64) *dcWant {
	var out *dcWant
	e.fake.set(func(f *fakeDiscogs) {
		for _, w := range f.wants {
			if w.Basic.ID == rid {
				c := w
				out = &c
			}
		}
	})
	return out
}

func (e *syncEnv) wantPlanQuiet() bool {
	e.t.Helper()
	j := e.preview(syncModeSync)
	wp := j.Plan.Wants
	return wp != nil && len(wp.Creates) == 0 && len(wp.Updates) == 0 && len(wp.Deletes) == 0
}

func (e *syncEnv) lastBody() map[string]any {
	var b map[string]any
	e.fake.set(func(f *fakeDiscogs) {
		if len(f.writeBodies) > 0 {
			b = f.writeBodies[len(f.writeBodies)-1]
		}
	})
	return b
}

// 1, 3, 9: Neue Einträge mit Release-ID gehen per PUT zur Discogs-Wantlist,
// erledigt erst nach dem Nachlesen. Ohne Release-ID bleiben sie lokal.
// Vorhandene nur lokale Einträge nie automatisch, nur per Knopf. Dieselbe
// Pressung darf gleichzeitig in der Sammlung stehen.
func TestWantAddPutVerifyAndButton(t *testing.T) {
	e, _ := setupOutbox(t, discogsWriteOn) // Sammlung: Release 1100
	e.fake.set(func(f *fakeDiscogs) { f.wants = nil })
	old := e.str(`INSERT INTO wantlist_items (user_id, artist, title, discogs_release_id) VALUES ($1, 'Alt', 'Nur lokal', 2300) RETURNING id::text`, e.uid)

	if rec := e.createWant(map[string]any{"artist": "Band", "title": "Platte", "discogs_release_id": obRID}); rec.Code != http.StatusCreated {
		t.Fatalf("anlegen: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.createWant(map[string]any{"artist": "Ohne", "title": "Release"}); rec.Code != http.StatusCreated {
		t.Fatalf("anlegen ohne Release: %d", rec.Code)
	}
	if e.wantStates(outboxKindWantAdd) != "pending" {
		t.Fatalf("eingereiht: %q", e.wantStates(outboxKindWantAdd))
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.writesWith("PUT /users/testsammler/wants/1100") != 1 || e.wantStates(outboxKindWantAdd) != "done" || e.fakeWantOf(obRID) == nil {
		t.Fatalf("PUT: %v %q", e.fake.writeLines(), e.wantStates(outboxKindWantAdd))
	}
	if e.count(`SELECT COUNT(*) FROM wantlist_items WHERE user_id = $1 AND discogs_release_id = $2 AND discogs_synced_at IS NOT NULL`, e.uid, obRID) != 1 {
		t.Fatal("nach dem Hinzufügen nicht als verknüpft markiert")
	}
	// Schon auf der Discogs-Wantlist: kein Knopf mehr.
	linked := e.str(`SELECT id::text FROM wantlist_items WHERE user_id = $1 AND discogs_release_id = $2`, e.uid, obRID)
	if rec := e.call(e.app.handleWantAddToDiscogs, "POST", "/", "", "id", linked); rec.Code != http.StatusConflict {
		t.Fatalf("Knopf für verknüpften Eintrag: %d", rec.Code)
	}
	// Dieselbe Pressung bleibt in der Sammlung.
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_release_id = $2`, e.uid, obRID) != 1 {
		t.Fatal("Sammlung verändert")
	}
	// Der nur lokale Altbestand wurde nicht gesendet.
	if e.writesWith("PUT /users/testsammler/wants/2300") != 0 || e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE want_id::text = $1`, old) != 0 {
		t.Fatal("Altbestand automatisch gesendet")
	}
	// Der erste Abgleich übernimmt einmal die Discogs-Daten des Release, legt
	// aber nichts neu an und löscht nichts; der zweite ändert nichts mehr.
	if j := e.preview(syncModeSync); len(j.Plan.Wants.Creates) != 0 || len(j.Plan.Wants.Deletes) != 0 {
		t.Fatalf("erster Abgleich: %+v", j.Plan.Wants)
	}
	e.mustApply(e.preview(syncModeSync))
	if !e.wantPlanQuiet() {
		t.Fatal("zweiter Abgleich nach dem Hinzufügen ändert etwas")
	}
	// Knopf „Zu Discogs hinzufügen“
	if rec := e.call(e.app.handleWantAddToDiscogs, "POST", "/", "", "id", old); rec.Code != 200 {
		t.Fatalf("Knopf: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.call(e.app.handleWantAddToDiscogs, "POST", "/", "", "id", old); rec.Code != http.StatusConflict {
		t.Fatalf("doppelt: %d", rec.Code)
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.writesWith("PUT /users/testsammler/wants/2300") != 1 {
		t.Fatalf("Knopf gesendet: %v", e.fake.writeLines())
	}
	// Ohne Release-ID: kein Knopf
	noRel := e.str(`SELECT id::text FROM wantlist_items WHERE user_id = $1 AND title = 'Release'`, e.uid)
	if rec := e.call(e.app.handleWantAddToDiscogs, "POST", "/", "", "id", noRel); rec.Code != http.StatusConflict {
		t.Fatalf("ohne Release-ID: %d", rec.Code)
	}
}

// 1: Probelauf zeigt PUT, sendet nichts.
func TestWantDryRunShowsRequests(t *testing.T) {
	e, wid := setupWants(t, discogsWriteDryRun)
	if rec := e.createWant(map[string]any{"artist": "Band", "title": "Neu", "discogs_release_id": 2200}); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code)
	}
	if rec := e.updateWant(wid, map[string]any{"set_discogs_notes": "neu", "discogs_base": map[string]any{"discogs_notes": "alt"}}); rec.Code != 200 {
		t.Fatalf("Notiz: %d %s", rec.Code, rec.Body.String())
	}
	e.drainOutbox()
	var add, notes dryRunInfo
	_ = json.Unmarshal([]byte(e.str(`SELECT dry_run::text FROM discogs_outbox WHERE kind = 'want_add'`)), &add)
	_ = json.Unmarshal([]byte(e.str(`SELECT dry_run::text FROM discogs_outbox WHERE kind = 'want_notes'`)), &notes)
	if add.Method != "PUT" || add.Path != "/users/testsammler/wants/2200" || add.Body != nil {
		t.Fatalf("Probelauf Hinzufügen: %+v", add)
	}
	if notes.Method != "POST" || notes.Path != wantPath || notes.Body["notes"] != "neu" || e.fake.writeCount() != 0 {
		t.Fatalf("Probelauf Notiz: %+v, %d gesendet", notes, e.fake.writeCount())
	}
}

// 1, 2: Notizen und Bewertung per POST mit JSON-Body. Bewertung 0 und leere
// Notizen nimmt Discogs an, setzt sie aber nicht um: das Nachlesen meldet
// „nicht übernommen“, ohne erneut zu senden; nie über DELETE …/rating.
func TestWantNotesRatingAndIgnoredEmpty(t *testing.T) {
	e, wid := setupWants(t, discogsWriteOn)
	base := map[string]any{"discogs_notes": "alt", "discogs_rating": 3}
	if rec := e.updateWant(wid, map[string]any{"set_discogs_notes": "neu", "set_discogs_rating": 5, "discogs_base": base}); rec.Code != 200 {
		t.Fatalf("ändern: %d %s", rec.Code, rec.Body.String())
	}
	e.mustConfirm()
	e.drainOutbox()
	w := e.fakeWantOf(wantRID)
	if w == nil || w.Notes != "neu" || w.Rating != 5 || e.wantStates(outboxKindWantNotes) != "done" || e.wantStates(outboxKindWantRating) != "done" {
		t.Fatalf("POST: %+v %v", w, e.fake.writeLines())
	}
	if e.writesWith("POST "+wantPath) != 2 || e.lastBody()["rating"] != float64(5) {
		t.Fatalf("Anfragen: %v %v", e.fake.writeLines(), e.lastBody())
	}

	// Leeren: angenommen, aber nicht übernommen.
	base = map[string]any{"discogs_notes": "neu", "discogs_rating": 5}
	if rec := e.updateWant(wid, map[string]any{"set_discogs_notes": "", "set_discogs_rating": 0, "discogs_base": base}); rec.Code != 200 {
		t.Fatalf("leeren: %d %s", rec.Code, rec.Body.String())
	}
	e.mustConfirm()
	e.drainOutbox()
	for i := 0; i < 3; i++ {
		e.checkDue()
		e.drainOutbox()
	}
	if e.wantStates(outboxKindWantNotes) != "done,failed" || e.wantStates(outboxKindWantRating) != "done,failed" {
		t.Fatalf("nicht übernommen: %q %q", e.wantStates(outboxKindWantNotes), e.wantStates(outboxKindWantRating))
	}
	if n := e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE kind LIKE 'want_%' AND last_error_msg->>'code' = 'outbox_not_applied'`); n != 2 {
		t.Fatalf("Fehlercode: %d", n)
	}
	if e.writesWith("POST "+wantPath) != 4 || e.writesWith("DELETE /releases/") != 0 {
		t.Fatalf("erneut gesendet oder Bewertung über DELETE: %v", e.fake.writeLines())
	}
	// Mit echtem Leeren (falls Discogs es doch umsetzt) erledigt.
	e.fake.set(func(f *fakeDiscogs) { f.wantEmptyApplies = true })
	for _, k := range []string{outboxKindWantNotes, outboxKindWantRating} {
		if rec := e.call(e.app.handleOutboxRetry, "POST", "/", "", "entry", e.str(`SELECT MAX(id)::text FROM discogs_outbox WHERE kind = $1`, k)); rec.Code != 200 {
			t.Fatalf("erneut: %d %s", rec.Code, rec.Body.String())
		}
	}
	e.drainOutbox()
	if w := e.fakeWantOf(wantRID); w.Notes != "" || w.Rating != 0 || !strings.HasSuffix(e.wantStates(outboxKindWantNotes), "done") {
		t.Fatalf("geleert: %+v %q", w, e.wantStates(outboxKindWantNotes))
	}
}

// 4: Eigene Felder (Preisgrenze, Priorität, Gruppen, eigene Notizen) gehen nie
// zu Discogs.
func TestWantOwnFieldsStayLocal(t *testing.T) {
	e, wid := setupWants(t, discogsWriteOn)
	if rec := e.updateWant(wid, map[string]any{"target_price": 25.5, "priority": "high", "folders": []string{"Flohmarkt"}, "notes": "eigene Notiz"}); rec.Code != 200 {
		t.Fatalf("ändern: %d %s", rec.Code, rec.Body.String())
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1`, e.uid) != 0 || e.fake.writeCount() != 0 {
		t.Fatalf("eigene Felder gesendet: %v", e.fake.writeLines())
	}
	if e.str(`SELECT notes || '|' || target_price::text || '|' || priority FROM wantlist_items WHERE id::text = $1`, wid) != "eigene Notiz|25.50|high" {
		t.Fatal("eigene Felder nicht gespeichert")
	}
}

// 5: In die Sammlung übernehmen: erst Hinzufügen zur Sammlung, nach dessen
// Bestätigung Entfernen von der Wantlist. Bis dahin legt der Abgleich den
// Eintrag nicht wieder an. Scheitert das Hinzufügen, bleibt er bei Discogs
// und kommt lokal mit allen Daten zurück.
func TestWantMoveToCollectionOrder(t *testing.T) {
	e, wid := setupWants(t, discogsWriteOn)
	if _, err := e.pool.Exec(context.Background(), `UPDATE wantlist_items SET target_price = 30 WHERE id::text = $1`, wid); err != nil {
		t.Fatal(err)
	}
	if rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{}`, "id", wid); rec.Code != http.StatusCreated {
		t.Fatalf("übernehmen: %d %s", rec.Code, rec.Body.String())
	}
	if e.wantStates(outboxKindWantRemove) != "pending" || e.count(`SELECT COUNT(*) FROM trash_items WHERE kind = 'wantlist_item'`) != 1 {
		t.Fatalf("Ausgangslage: %q", e.wantStates(outboxKindWantRemove))
	}
	if j := e.preview(syncModeSync); len(j.Plan.Wants.Creates) != 0 {
		t.Fatal("Abgleich legt den Eintrag während des Übernehmens wieder an")
	}
	// Hinzufügen scheitert (422): Entfernen wartet.
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
	e.drainOutbox()
	if e.addState() != "failed" || e.wantStates(outboxKindWantRemove) != "pending" || e.writesWith("DELETE "+wantPath) != 0 {
		t.Fatalf("nach gescheitertem Hinzufügen: %q %q %v", e.addState(), e.wantStates(outboxKindWantRemove), e.fake.writeLines())
	}
	// Hinzufügen verworfen: Eintrag bleibt bei Discogs, kommt lokal zurück.
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.str(`SELECT id::text FROM discogs_outbox WHERE kind = 'add'`)); rec.Code != 200 {
		t.Fatalf("verwerfen: %d %s", rec.Code, rec.Body.String())
	}
	e.drainOutbox()
	if e.wantStates(outboxKindWantRemove) != "cancelled" || e.lastErrCodeOf(outboxKindWantRemove) != "outbox_want_kept" || e.fakeWantOf(wantRID) == nil {
		t.Fatalf("bleibt bei Discogs: %q %q", e.wantStates(outboxKindWantRemove), e.lastErrCodeOf(outboxKindWantRemove))
	}
	if e.str(`SELECT target_price::text || '|' || (discogs_synced_at IS NOT NULL)::text FROM wantlist_items WHERE id::text = $1`, wid) != "30.00|true" {
		t.Fatal("Wantlist-Eintrag nicht mit allen Daten zurück")
	}
	if !e.wantPlanQuiet() {
		t.Fatal("Abgleich danach ändert etwas")
	}

	// Gelingt das Hinzufügen, wird danach entfernt (erst POST, dann DELETE).
	if rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{}`, "id", wid); rec.Code != http.StatusCreated {
		t.Fatalf("übernehmen 2: %d %s", rec.Code, rec.Body.String())
	}
	e.mustConfirm()
	e.drainOutbox()
	lines := e.fake.writeLines()
	last := strings.Join(lines[len(lines)-2:], " | ")
	if !strings.HasPrefix(last, "POST /users/testsammler/collection/folders/1/releases/2100") || !strings.HasSuffix(last, "DELETE "+wantPath) {
		t.Fatalf("Reihenfolge: %v", lines)
	}
	if e.fakeWantOf(wantRID) != nil || !strings.HasSuffix(e.wantStates(outboxKindWantRemove), "done") {
		t.Fatalf("entfernt: %q", e.wantStates(outboxKindWantRemove))
	}
	if !e.wantPlanQuiet() {
		t.Fatal("Abgleich nach dem Übernehmen ändert etwas")
	}
}

func (e *syncEnv) lastErrCodeOf(kind string) string {
	return e.str(`SELECT COALESCE(last_error_msg->>'code','') FROM discogs_outbox WHERE user_id = $1 AND kind = $2 ORDER BY id DESC LIMIT 1`, e.uid, kind)
}

// 6: Entfernen: Rückfrage, Papierkorb, Verwerfen holt den Eintrag mit allen
// lokalen Daten zurück; bei unklarem Ausgang abgelehnt; bei off gesperrt.
func TestWantRemoveConfirmTrashAndCancel(t *testing.T) {
	e, wid := setupWants(t, discogsWriteOff)
	if rec := e.deleteWant(wid, true); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "want_linked_no_delete") {
		t.Fatalf("off: %d %s", rec.Code, rec.Body.String())
	}
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	if rec := e.deleteWant(wid, false); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "want_delete_discogs_confirm") {
		t.Fatalf("ohne Rückfrage: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE wantlist_items SET target_price = 12, priority = 'high', notes = 'meins' WHERE id::text = $1`, wid); err != nil {
		t.Fatal(err)
	}
	if rec := e.deleteWant(wid, true); rec.Code != 200 {
		t.Fatalf("löschen: %d %s", rec.Code, rec.Body.String())
	}
	if e.count(`SELECT COUNT(*) FROM wantlist_items WHERE id::text = $1`, wid) != 0 || e.wantStates(outboxKindWantRemove) != "pending" {
		t.Fatal("nicht im Papierkorb oder nicht eingereiht")
	}
	if j := e.preview(syncModeSync); len(j.Plan.Wants.Creates) != 0 {
		t.Fatal("Abgleich legt gelöschten Eintrag wieder an")
	}
	rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.lastID())
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"restored":true`) {
		t.Fatalf("verwerfen: %d %s", rec.Code, rec.Body.String())
	}
	if e.str(`SELECT target_price::text || '|' || priority || '|' || notes || '|' || (discogs_synced_at IS NOT NULL)::text FROM wantlist_items WHERE id::text = $1`, wid) != "12.00|high|meins|true" {
		t.Fatal("nicht mit allen Daten zurück")
	}
	if !e.wantPlanQuiet() || e.fake.writeCount() != 0 {
		t.Fatal("nach dem Verwerfen")
	}
	// Unklarer Ausgang: Verwerfen abgelehnt.
	if rec := e.deleteWant(wid, true); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-before", 1 })
	e.drainOutbox()
	if !strings.HasSuffix(e.wantStates(outboxKindWantRemove), "unclear") {
		t.Fatalf("Ausgangslage unklar: %q", e.wantStates(outboxKindWantRemove))
	}
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.lastID()); rec.Code != http.StatusConflict {
		t.Fatalf("unklar verworfen: %d", rec.Code)
	}
	e.resume()
	e.drainOutbox()
	if e.fakeWantOf(wantRID) != nil || !strings.HasSuffix(e.wantStates(outboxKindWantRemove), "done") {
		t.Fatalf("nach dem Nachlesen: %q", e.wantStates(outboxKindWantRemove))
	}
	// Danach aus dem Papierkorb: nur lokal, erneutes Hinzufügen per Knopf.
	tid := e.str(`SELECT id::text FROM trash_items WHERE user_id = $1 AND kind = 'wantlist_item'`, e.uid)
	if rec := e.call(e.app.handleRestoreTrash, "POST", "/", "", "id", tid); rec.Code != 200 {
		t.Fatalf("zurückholen: %d", rec.Code)
	}
	if e.str(`SELECT (discogs_synced_at IS NULL)::text FROM wantlist_items WHERE id::text = $1`, wid) != "true" {
		t.Fatal("nach dem Löschen bei Discogs nicht nur lokal")
	}
}

// 6: Schutz vor Massenlöschung mit eigener Zählung für die Wantlist.
func TestWantRemoveMassProtection(t *testing.T) {
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		for i := int64(1); i <= 7; i++ {
			f.wants = append(f.wants, fakeWant(4000+i, fmt.Sprintf("W%d", i), "", 0))
		}
	})
	e.mustApply(e.preview(syncModeSync))
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	for i := 1; i <= 6; i++ {
		wid := e.str(`SELECT id::text FROM wantlist_items WHERE user_id = $1 AND discogs_release_id = $2`, e.uid, 4000+i)
		if rec := e.deleteWant(wid, true); rec.Code != 200 {
			t.Fatal(rec.Code)
		}
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.writesWith("DELETE /users/testsammler/wants/") != 0 {
		t.Fatalf("trotz Schutz gesendet: %v", e.fake.writeLines())
	}
	var st struct {
		Removals     map[string]any `json:"removals"`
		WantRemovals map[string]any `json:"want_removals"`
	}
	_ = json.Unmarshal(e.call(e.app.handleOutboxStatus, "GET", "/", "").Body.Bytes(), &st)
	if st.WantRemovals["blocked"] != true || st.WantRemovals["open"] != float64(6) || st.Removals["blocked"] != false {
		t.Fatalf("Zählung: %+v %+v", st.WantRemovals, st.Removals)
	}
	if rec := e.call(e.app.handleReleaseRemovals, "POST", "/", `{"confirm_word":"LÖSCHEN"}`); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.drainOutbox()
	if e.writesWith("DELETE /users/testsammler/wants/") != 0 {
		t.Fatal("Freigabe der Sammlung gibt die Wantlist frei")
	}
	if rec := e.call(e.app.handleReleaseRemovals, "POST", "/", `{"confirm_word":"LÖSCHEN","kind":"want"}`); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.drainOutbox()
	if e.writesWith("DELETE /users/testsammler/wants/") != 6 {
		t.Fatalf("nach Freigabe: %v", e.fake.writeLines())
	}
}

// 7: Offenes Fenster: veraltete Werte überschreiben neuere nicht.
func TestWantStaleWindow(t *testing.T) {
	e, wid := setupWants(t, discogsWriteOn)
	base := map[string]any{"discogs_notes": "alt", "discogs_rating": 3}
	// Währenddessen bringt der Abgleich neue Werte von Discogs.
	e.fake.set(func(f *fakeDiscogs) { f.wants[0].Notes, f.wants[0].Rating = "neu und wichtig", 4 })
	e.mustApply(e.preview(syncModeSync))
	// Nur die Preisgrenze geändert, alte Werte mitgeschickt.
	if rec := e.updateWant(wid, map[string]any{"target_price": 20, "set_discogs_notes": "alt", "set_discogs_rating": 3, "discogs_base": base}); rec.Code != 200 {
		t.Fatalf("speichern: %d %s", rec.Code, rec.Body.String())
	}
	if e.str(`SELECT discogs_notes || '|' || discogs_rating FROM wantlist_items WHERE id::text = $1`, wid) != "neu und wichtig|4" ||
		e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1`, e.uid) != 0 {
		t.Fatal("veraltete Werte übernommen oder eingereiht")
	}
	// Geändert, aber inzwischen anders: 409 mit aktuellem Wert, nichts gespeichert.
	rec := e.updateWant(wid, map[string]any{"target_price": 99, "set_discogs_notes": "meins", "discogs_base": base})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "discogs_field_changed") || !strings.Contains(rec.Body.String(), "neu und wichtig") {
		t.Fatalf("Konflikt: %d %s", rec.Code, rec.Body.String())
	}
	if e.str(`SELECT target_price::text FROM wantlist_items WHERE id::text = $1`, wid) != "20.00" {
		t.Fatal("trotz Konflikt gespeichert")
	}
	// Ohne Ausgangswert nie einreihen.
	if rec := e.updateWant(wid, map[string]any{"set_discogs_rating": 1}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "discogs_edit_stale") {
		t.Fatalf("ohne Ausgangswert: %d %s", rec.Code, rec.Body.String())
	}
	// Mit passendem Ausgangswert: eingereiht; der Abgleich überschreibt ihn nicht.
	e.app.cfg.DiscogsWriteMode = discogsWriteDryRun
	if rec := e.updateWant(wid, map[string]any{"set_discogs_notes": "meins", "discogs_base": map[string]any{"discogs_notes": "neu und wichtig"}}); rec.Code != 200 {
		t.Fatalf("ändern: %d %s", rec.Code, rec.Body.String())
	}
	e.fake.set(func(f *fakeDiscogs) { f.wants[0].Notes = "noch neuer" })
	e.mustApply(e.preview(syncModeSync))
	if e.str(`SELECT discogs_notes FROM wantlist_items WHERE id::text = $1`, wid) != "meins" {
		t.Fatal("Abgleich überschreibt wartende Änderung")
	}
}

// 8: Abgleich, Neu einlesen, „Alles verwerfen“, Wiederherstellen und
// Papierkorb lösen nie ein Schreiben an der Wantlist aus.
func TestNoWantWritesFromSyncReimportDiscardRestoreTrash(t *testing.T) {
	ctx := context.Background()
	e, _ := setupWants(t, discogsWriteOn)
	e.fake.set(func(f *fakeDiscogs) { f.wants = append(f.wants, fakeWant(2200, "Zweiter", "", 0)) })
	e.mustApply(e.preview(syncModeSync))
	backup, err := buildBackup(ctx, e.pool, e.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e.mustConfirm()
	check := func(step string) {
		t.Helper()
		e.drainOutbox()
		if n := e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1`, e.uid); n != 0 || e.fake.writeCount() != 0 {
			t.Fatalf("%s: %d Einträge, %v", step, n, e.fake.writeLines())
		}
	}
	e.fake.set(func(f *fakeDiscogs) { f.wants = f.wants[1:] })
	e.mustApply(e.preview(syncModeSync))
	check("Abgleich")
	if rec := e.apply(e.preview(syncModeReimport), true, ""); rec.Code != 200 {
		t.Fatalf("Neu einlesen: %d %s", rec.Code, rec.Body.String())
	}
	check("Neu einlesen")
	if rec := e.apply(e.preview(syncModeDiscard), true, "VERWERFEN"); rec.Code != 200 {
		t.Fatalf("Alles verwerfen: %d %s", rec.Code, rec.Body.String())
	}
	check("Alles verwerfen")
	data, _ := marshalBackup(backup)
	pb, err := parseBackup(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.restoreBackup(ctx, e.uid, pb); err != nil {
		t.Fatal(err)
	}
	e.mustConfirm()
	check("Wiederherstellen")
	e.mustApply(e.preview(syncModeSync))
	check("Abgleich nach Wiederherstellen")
	tid := e.str(`SELECT id::text FROM trash_items WHERE user_id = $1 AND kind = 'wantlist_item' LIMIT 1`, e.uid)
	if tid != "" {
		_ = e.call(e.app.handleRestoreTrash, "POST", "/", "", "id", tid)
	}
	check("Papierkorb zurückholen")
	if _, err := e.pool.Exec(ctx, `UPDATE trash_items SET created_at = NOW() - INTERVAL '40 days' WHERE user_id = $1`, e.uid); err != nil {
		t.Fatal(err)
	}
	e.app.discogsSchedulerTick(ctx, time.Now())
	check("Papierkorb leeren")
}

// Übernehmen, während die Löschsperre der Wantlist greift: Verwerfen des
// abgelehnten Hinzufügens holt den Eintrag in derselben Transaktion zurück.
// Entfernen mit depends_on zählt nicht zur Sperre und wird von ihr nicht
// aufgehalten.
func TestWantMoveUnderRemovalBlock(t *testing.T) {
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		for i := int64(1); i <= 7; i++ {
			f.wants = append(f.wants, fakeWant(4000+i, fmt.Sprintf("W%d", i), "", 0))
		}
	})
	e.mustApply(e.preview(syncModeSync))
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	for i := 1; i <= 6; i++ {
		wid := e.str(`SELECT id::text FROM wantlist_items WHERE user_id = $1 AND discogs_release_id = $2`, e.uid, 4000+i)
		if rec := e.deleteWant(wid, true); rec.Code != 200 {
			t.Fatal(rec.Code)
		}
	}
	moved := e.str(`SELECT id::text FROM wantlist_items WHERE user_id = $1 AND discogs_release_id = 4007`, e.uid)
	if rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{}`, "id", moved); rec.Code != http.StatusCreated {
		t.Fatalf("übernehmen: %d %s", rec.Code, rec.Body.String())
	}
	var st struct {
		WantRemovals map[string]any `json:"want_removals"`
	}
	_ = json.Unmarshal(e.call(e.app.handleOutboxStatus, "GET", "/", "").Body.Bytes(), &st)
	if st.WantRemovals["open"] != float64(6) || st.WantRemovals["unreleased"] != float64(6) {
		t.Fatalf("Zählung mit abhängigem Entfernen: %+v", st.WantRemovals)
	}
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
	e.drainOutbox()
	if e.addState() != "failed" {
		t.Fatalf("Ausgangslage: %q", e.addState())
	}
	// Verwerfen: sofort zurück, ohne den Hintergrundprozess.
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.str(`SELECT id::text FROM discogs_outbox WHERE kind = 'add'`)); rec.Code != 200 {
		t.Fatalf("verwerfen: %d %s", rec.Code, rec.Body.String())
	}
	if e.count(`SELECT COUNT(*) FROM wantlist_items WHERE id::text = $1 AND discogs_synced_at IS NOT NULL`, moved) != 1 ||
		e.str(`SELECT state FROM discogs_outbox WHERE kind = 'want_remove' AND depends_on IS NOT NULL`) != "cancelled" {
		t.Fatal("Eintrag nicht in derselben Transaktion zurückgeholt")
	}
	// Erneut übernehmen, diesmal klappt es: das abhängige Entfernen geht trotz Sperre hinaus.
	if rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{}`, "id", moved); rec.Code != http.StatusCreated {
		t.Fatalf("übernehmen 2: %d %s", rec.Code, rec.Body.String())
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.writesWith("DELETE /users/testsammler/wants/4007") != 1 || e.writesWith("DELETE /users/testsammler/wants/") != 1 {
		t.Fatalf("abhängiges Entfernen: %v", e.fake.writeLines())
	}
}

// Hinzufügen auf anderem Weg verworfen (Exemplar gelöscht, „nur lokal“): der
// Wantlist-Eintrag kommt sofort zurück.
func TestWantKeptWhenAddCancelledOtherWays(t *testing.T) {
	for _, way := range []string{"löschen", "nur lokal"} {
		e, wid := setupWants(t, discogsWriteDryRun)
		rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{}`, "id", wid)
		if rec.Code != http.StatusCreated {
			t.Fatalf("übernehmen: %d", rec.Code)
		}
		var it CollectionItem
		_ = json.Unmarshal(rec.Body.Bytes(), &it)
		if way == "löschen" {
			rec = e.deleteItem(it.ID, false)
		} else {
			rec = e.call(e.app.handleSetDiscogsStatus, "PUT", "/", `{"status":"local"}`, "id", it.ID)
		}
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", way, rec.Code, rec.Body.String())
		}
		if e.count(`SELECT COUNT(*) FROM wantlist_items WHERE id::text = $1`, wid) != 1 || e.wantStates(outboxKindWantRemove) != "cancelled" {
			t.Fatalf("%s: Eintrag nicht zurück (%q)", way, e.wantStates(outboxKindWantRemove))
		}
	}
}

// Zurückholen scheitert mit einem Datenbankfehler: nichts ändert sich, kein
// Erfolg gemeldet, keine Schleife ohne Pause.
func TestWantKeepAfterAddDBError(t *testing.T) {
	e, wid := setupWants(t, discogsWriteOn)
	if rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{}`, "id", wid); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code)
	}
	ctx := context.Background()
	// Beschädigter Papierkorb-Eintrag: das Einfügen scheitert in der Datenbank.
	if _, err := e.pool.Exec(ctx, `UPDATE trash_items SET data = jsonb_set(data, '{item,release_year}', '"kein Jahr"') WHERE kind = 'wantlist_item'`); err != nil {
		t.Fatal(err)
	}
	addID := e.str(`SELECT id::text FROM discogs_outbox WHERE kind = 'add'`)
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", addID); rec.Code != http.StatusInternalServerError {
		t.Fatalf("Verwerfen bei Datenbankfehler: %d %s", rec.Code, rec.Body.String())
	}
	if e.addState() != "pending" || e.wantStates(outboxKindWantRemove) != "pending" {
		t.Fatalf("teilweise geändert: %q %q", e.addState(), e.wantStates(outboxKindWantRemove))
	}
	// Rückfall im Hintergrundprozess: kein Erfolg, Pause statt Schleife.
	if _, err := e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled' WHERE kind = 'add'`); err != nil {
		t.Fatal(err)
	}
	e.mustConfirm()
	if e.process() {
		t.Fatal("Fehler als Erfolg gemeldet")
	}
	if e.wantStates(outboxKindWantRemove) != "pending" || e.app.outboxRT().paused(e.uid, time.Now()) == nil {
		t.Fatalf("nach Fehler: %q, Pause %v", e.wantStates(outboxKindWantRemove), e.app.outboxRT().paused(e.uid, time.Now()))
	}
	if e.fake.writeCount() != 0 {
		t.Fatalf("gesendet: %v", e.fake.writeLines())
	}
}

// Notizen und Bewertung gehen immer zusammen, das andere Feld mit dem
// gelesenen Stand. Auch wenn Discogs fehlende Felder auf den Standardwert
// setzt, bleibt die Bewertung erhalten. Ändert Discogs das andere Feld doch,
// meldet das Nachlesen einen Fehler.
func TestWantNotesAndRatingTogether(t *testing.T) {
	e, wid := setupWants(t, discogsWriteOn)
	e.fake.set(func(f *fakeDiscogs) { f.wantMissingDefaults = true })
	if rec := e.updateWant(wid, map[string]any{"set_discogs_notes": "neu", "discogs_base": map[string]any{"discogs_notes": "alt"}}); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.mustConfirm()
	e.drainOutbox()
	if b := e.lastBody(); b["notes"] != "neu" || b["rating"] != float64(3) {
		t.Fatalf("Body Notiz: %v", b)
	}
	if w := e.fakeWantOf(wantRID); w.Notes != "neu" || w.Rating != 3 || e.wantStates(outboxKindWantNotes) != "done" {
		t.Fatalf("Bewertung verloren: %+v %q", w, e.wantStates(outboxKindWantNotes))
	}
	if rec := e.updateWant(wid, map[string]any{"set_discogs_rating": 4, "discogs_base": map[string]any{"discogs_rating": 3}}); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.mustConfirm()
	e.drainOutbox()
	if b := e.lastBody(); b["notes"] != "neu" || b["rating"] != float64(4) {
		t.Fatalf("Body Bewertung: %v", b)
	}
	// Discogs ändert beim Schreiben der Notiz die Bewertung mit.
	e.fake.set(func(f *fakeDiscogs) {
		f.beforeReply = func() { e.fake.set(func(f *fakeDiscogs) { f.wants[0].Rating = 1; f.beforeReply = nil }) }
	})
	if rec := e.updateWant(wid, map[string]any{"set_discogs_notes": "noch neuer", "discogs_base": map[string]any{"discogs_notes": "neu"}}); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.mustConfirm()
	e.drainOutbox()
	if !strings.HasSuffix(e.wantStates(outboxKindWantNotes), "failed") || e.lastErrCodeOf(outboxKindWantNotes) != "outbox_want_other_changed" {
		t.Fatalf("anderes Feld mitgeändert: %q %q", e.wantStates(outboxKindWantNotes), e.lastErrCodeOf(outboxKindWantNotes))
	}
}

// Nach dem Senden: Ist das Tempolimit belegt, wird die Sperre freigegeben und
// im nächsten Durchgang nachgelesen (Wantlist und Sammlung).
func TestNoWaitUnderLockAfterSend(t *testing.T) {
	e, wid := setupWants(t, discogsWriteOn)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(obIID, obRID, "Band", "Platte", day(2020, 1, 1), "", "", "")}
	})
	e.mustApply(e.preview(syncModeSync))
	id := e.str(`SELECT id::text FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2`, e.uid, obIID)
	e.mustSet(id, `{"rating":4}`)
	if rec := e.updateWant(wid, map[string]any{"set_discogs_notes": "neu", "discogs_base": map[string]any{"discogs_notes": "alt"}}); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.zeroRemainingOnWrite = true })
	unblock := func() {
		l := e.app.limiter()
		l.mu.Lock()
		l.blockedUntil = time.Time{}
		l.mu.Unlock()
	}
	for _, kind := range []string{outboxKindRating, outboxKindWantNotes} {
		before := len(e.fake.requests)
		start := time.Now()
		if !e.process() {
			t.Fatalf("%s: nicht bearbeitet", kind)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("%s: unter der Sperre gewartet (%v)", kind, d)
		}
		if st := e.str(`SELECT state FROM discogs_outbox WHERE kind = $1`, kind); st != "verifying" {
			t.Fatalf("%s: %q", kind, st)
		}
		if n := len(e.fake.requests) - before; n != 2 { // Lesen vor dem Senden, Senden
			t.Fatalf("%s: %d Anfragen, %v", kind, n, e.fake.requests[before:])
		}
		if !e.app.userLock(e.uid).TryLock() {
			t.Fatalf("%s: Sperre gehalten", kind)
		}
		e.app.userLock(e.uid).Unlock()
		unblock()
		if kind == outboxKindRating {
			e.process() // fällige Nachprüfung der Bewertung, jetzt ohne Tempolimit
			if st := e.str(`SELECT state FROM discogs_outbox WHERE kind = 'rating'`); st != "done" {
				t.Fatalf("Bewertung nachgelesen: %q", st)
			}
		}
	}
	e.fake.set(func(f *fakeDiscogs) { f.zeroRemainingOnWrite = false })
	e.drainOutbox()
	if e.str(`SELECT string_agg(state, ',' ORDER BY id) FROM discogs_outbox`) != "done,done" {
		t.Fatalf("nachgelesen: %q", e.states())
	}
}
