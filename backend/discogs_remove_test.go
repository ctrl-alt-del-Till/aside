package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Tests für das Entfernen bei Discogs (Phase 3d) und die Kleinigkeiten aus
// dem Review von 3c. Schreibanfragen gehen nur an den nachgebauten Server.

const removePath = "/users/testsammler/collection/folders/1/releases/1100/instances/11"

func (e *syncEnv) deleteItem(id string, discogs bool) *httptest.ResponseRecorder {
	e.t.Helper()
	target := "/api/collection/" + id
	if discogs {
		target += "?discogs=1"
	}
	return e.call(e.app.handleDeleteItem, "DELETE", target, "", "id", id)
}

func (e *syncEnv) mustDeleteDiscogs(id string) {
	e.t.Helper()
	if rec := e.deleteItem(id, true); rec.Code != 200 {
		e.t.Fatalf("Hier und bei Discogs löschen: %d %s", rec.Code, rec.Body.String())
	}
}

func (e *syncEnv) restoreTrash(itemID string) *httptest.ResponseRecorder {
	e.t.Helper()
	tid := e.str(`SELECT id::text FROM trash_items WHERE user_id = $1 AND item_id::text = $2`, e.uid, itemID)
	return e.call(e.app.handleRestoreTrash, "POST", "/", "", "id", tid)
}

func (e *syncEnv) removeState() string {
	return e.str(`SELECT COALESCE(string_agg(state, ',' ORDER BY id), '') FROM discogs_outbox WHERE user_id = $1 AND kind = 'remove'`, e.uid)
}

func (e *syncEnv) deletes() int { return e.writesWith("DELETE ") }

func (e *syncEnv) fakeHas(iid int64) bool {
	has := false
	e.fake.set(func(f *fakeDiscogs) {
		for _, in := range f.instances {
			if in.InstanceID == iid {
				has = true
			}
		}
	})
	return has
}

// Verknüpftes Exemplar: nur „Hier und bei Discogs löschen“. Es kommt sofort in
// den Papierkorb, nach „Senden starten“ geht DELETE hinaus, erledigt nach dem
// Nachlesen. Der Abgleich legt es weder vorher noch danach wieder an.
func TestRemoveLinkedHereAndAtDiscogs(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	if rec := e.deleteItem(id, false); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "record_delete_discogs_confirm") {
		t.Fatalf("nur hier löschen: %d %s", rec.Code, rec.Body.String())
	}
	e.mustSet(id, `{"rating":3}`) // offene Änderung wird mit verworfen
	e.mustDeleteDiscogs(id)
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id::text = $1`, id) != 0 ||
		e.count(`SELECT COUNT(*) FROM trash_items WHERE item_id::text = $1`, id) != 1 {
		t.Fatal("nicht im Papierkorb")
	}
	if got := e.str(`SELECT string_agg(kind || ':' || state, ' ' ORDER BY id) FROM discogs_outbox WHERE user_id = $1`, e.uid); got != "rating:cancelled remove:pending" {
		t.Fatalf("Einträge: %s", got)
	}
	if j := e.preview(syncModeSync); len(j.Plan.Creates) != 0 {
		t.Fatalf("Abgleich legt vor dem Senden wieder an: %d", len(j.Plan.Creates))
	}
	e.drainOutbox()
	if e.deletes() != 0 {
		t.Fatal("ohne „Senden starten“ gesendet")
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.writesWith("DELETE "+removePath) != 1 || e.fakeHas(obIID) || e.removeState() != "done" {
		t.Fatalf("gelöscht: %v %q", e.fake.writeLines(), e.removeState())
	}
	if j := e.preview(syncModeSync); len(j.Plan.Creates) != 0 || len(j.Plan.Deletes) != 0 {
		t.Fatalf("Abgleich danach: %d neu, %d entfällt", len(j.Plan.Creates), len(j.Plan.Deletes))
	}
}

// Schreiben aus: verknüpfte Exemplare bleiben gesperrt, kein Eintrag.
func TestRemoveOffLocked(t *testing.T) {
	e, id := setupFields(t, discogsWriteOff)
	if rec := e.deleteItem(id, true); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "record_linked_no_delete") {
		t.Fatalf("off: %d %s", rec.Code, rec.Body.String())
	}
	if e.removeState() != "" || e.count(`SELECT COUNT(*) FROM collection_items WHERE id::text = $1`, id) != 1 {
		t.Fatal("trotzdem gelöscht")
	}
}

// Probelauf zeigt die genaue Anfrage und sendet nichts.
func TestRemoveDryRunShowsRequest(t *testing.T) {
	e, id := setupFields(t, discogsWriteDryRun)
	e.mustDeleteDiscogs(id)
	e.drainOutbox()
	var info dryRunInfo
	_ = json.Unmarshal([]byte(e.str(`SELECT dry_run::text FROM discogs_outbox WHERE kind = 'remove'`)), &info)
	if info.Method != "DELETE" || info.Path != removePath || e.fake.writeCount() != 0 {
		t.Fatalf("Probelauf: %+v, %d gesendet", info, e.fake.writeCount())
	}
}

// Aus dem Papierkorb: vor dem Senden Eintrag verwerfen und wieder verknüpft;
// während des Sendens abgelehnt; nach dem Löschen bei Discogs nur lokal, mit
// „Zu Discogs hinzufügen“ auf Knopfdruck.
func TestRemoveRestoreFromTrash(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustDeleteDiscogs(id)
	if rec := e.restoreTrash(id); rec.Code != 200 {
		t.Fatalf("zurückholen: %d %s", rec.Code, rec.Body.String())
	}
	if e.removeState() != "cancelled" || e.instanceOf(id) != "11" {
		t.Fatalf("vor dem Senden: %q, instance %q", e.removeState(), e.instanceOf(id))
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.deletes() != 0 {
		t.Fatal("trotzdem gelöscht")
	}

	// Ausgang unklar: Zurückholen abgelehnt.
	e.mustDeleteDiscogs(id)
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-before", 1 })
	e.drainOutbox()
	if rec := e.restoreTrash(id); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "record_outbox_busy") {
		t.Fatalf("während unklar: %d %s", rec.Code, rec.Body.String())
	}
	e.resume()
	e.drainOutbox()
	if !strings.HasSuffix(e.removeState(), "done") || e.fakeHas(obIID) {
		t.Fatalf("nach dem Nachlesen: %q", e.removeState())
	}

	// Bei Discogs gelöscht: nur lokal zurück, kein neuer Eintrag.
	if rec := e.restoreTrash(id); rec.Code != 200 {
		t.Fatalf("nach dem Löschen zurückholen: %d", rec.Code)
	}
	if e.instanceOf(id) != "" || e.str(`SELECT (discogs_local_only_since IS NOT NULL)::text FROM collection_items WHERE id::text = $1`, id) != "true" {
		t.Fatal("nicht nur lokal")
	}
	before := e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1`, e.uid)
	e.drainOutbox()
	if e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1`, e.uid) != before || e.addPosts(addPath) != 0 {
		t.Fatal("automatisch wieder hinzugefügt")
	}
	// Erst auf Knopfdruck
	if rec := e.call(e.app.handleAddToDiscogs, "POST", "/", `{}`, "id", id); rec.Code != 200 {
		t.Fatalf("Zu Discogs hinzufügen: %d %s", rec.Code, rec.Body.String())
	}
	e.drainOutbox()
	if e.addPosts(addPath) != 1 || e.instanceOf(id) == "" {
		t.Fatalf("hinzugefügt: %d, %q", e.addPosts(addPath), e.instanceOf(id))
	}
}

// 404 heißt nicht erledigt: nachlesen. Liegt das Exemplar noch da, erneut
// senden; fehlt es, erledigt ohne weitere Anfrage.
func TestRemove404Rereads(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustDeleteDiscogs(id)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "404", 1 })
	e.drainOutbox()
	if e.deletes() != 2 || e.fakeHas(obIID) || e.removeState() != "done" {
		t.Fatalf("404, Exemplar noch da: %d DELETE, %q", e.deletes(), e.removeState())
	}

	e2, id2 := setupFields(t, discogsWriteOn)
	e2.mustDeleteDiscogs(id2)
	e2.mustConfirm()
	e2.fake.set(func(f *fakeDiscogs) {
		f.writeFault, f.writeFaultCount = "404", 1
		f.afterFault = func(f *fakeDiscogs) { f.instances = nil } // inzwischen bei Discogs gelöscht
	})
	e2.drainOutbox()
	if e2.deletes() != 1 || e2.removeState() != "done" || e2.lastErrCode() != "outbox_remove_gone" {
		t.Fatalf("404, Exemplar weg: %d DELETE, %q %q", e2.deletes(), e2.removeState(), e2.lastErrCode())
	}
}

// Schutz vor Massenlöschung: mehr als 5 offene oder 5 in 24 Stunden gesendete
// sperren weitere, bis sie mit eingetipptem Wort freigegeben sind. Andere
// Änderungen laufen weiter.
func TestRemoveMassProtection(t *testing.T) {
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		for i := int64(1); i <= 8; i++ {
			f.instances = append(f.instances, fakeInstance(100+i, 2000+i, "Band", fmt.Sprintf("Platte %d", i), day(2020, 1, 1), "", "", ""))
		}
	})
	e.mustApply(e.preview(syncModeSync))
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	item := func(iid int64) string {
		return e.str(`SELECT id::text FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2`, e.uid, iid)
	}
	for i := int64(1); i <= 6; i++ {
		e.mustDeleteDiscogs(item(100 + i))
	}
	e.mustSet(item(108), `{"rating":4}`)
	e.mustConfirm()
	e.drainOutbox()
	if e.deletes() != 0 || e.posts() != 1 {
		t.Fatalf("6 offen: %d DELETE, %d POST", e.deletes(), e.posts())
	}
	var st struct {
		Removals struct {
			Open       int  `json:"open"`
			Blocked    bool `json:"blocked"`
			Unreleased int  `json:"unreleased"`
		} `json:"removals"`
	}
	_ = json.Unmarshal(e.call(e.app.handleOutboxStatus, "GET", "/", "").Body.Bytes(), &st)
	if !st.Removals.Blocked || st.Removals.Open != 6 || st.Removals.Unreleased != 6 {
		t.Fatalf("Status: %+v", st.Removals)
	}
	if rec := e.call(e.app.handleReleaseRemovals, "POST", "/", `{"confirm_word":"ja"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("falsches Wort: %d", rec.Code)
	}
	if rec := e.call(e.app.handleReleaseRemovals, "POST", "/", `{"confirm_word":"LÖSCHEN"}`); rec.Code != 200 {
		t.Fatalf("freigeben: %d", rec.Code)
	}
	e.drainOutbox()
	if e.deletes() != 6 {
		t.Fatalf("nach Freigabe: %d DELETE", e.deletes())
	}
	// 6 in 24 Stunden gesendet: auch eine einzelne weitere wartet auf Freigabe.
	e.mustDeleteDiscogs(item(107))
	e.drainOutbox()
	if e.deletes() != 6 {
		t.Fatalf("über 24-Stunden-Grenze gesendet: %d", e.deletes())
	}
	if rec := e.call(e.app.handleReleaseRemovals, "POST", "/", `{"confirm_word":"DELETE"}`); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.drainOutbox()
	if e.deletes() != 7 {
		t.Fatalf("nach zweiter Freigabe: %d", e.deletes())
	}
}

// Abgleich, Neu einlesen, „Alles verwerfen“, Wiederherstellen und Papierkorb
// leeren lösen nie ein Löschen bei Discogs aus, auch mit on und „Senden starten“.
func TestNoRemoveFromSyncReimportDiscardRestoreTrash(t *testing.T) {
	ctx := context.Background()
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		for i := int64(1); i <= 3; i++ {
			f.instances = append(f.instances, fakeInstance(300+i, 3000+i, "Band", fmt.Sprintf("Platte %d", i), day(2020, 1, 1), "", "", ""))
		}
	})
	e.mustApply(e.preview(syncModeSync))
	backup, err := buildBackup(ctx, e.pool, e.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	e.mustConfirm()
	check := func(step string) {
		t.Helper()
		e.drainOutbox()
		if e.deletes() != 0 || e.removeState() != "" {
			t.Fatalf("%s: %d DELETE, Einträge %q", step, e.deletes(), e.removeState())
		}
	}
	// Abgleich: bei Discogs verschwunden, lokal in den Papierkorb
	e.fake.set(func(f *fakeDiscogs) { f.instances = f.instances[1:] })
	e.mustApply(e.preview(syncModeSync))
	check("Abgleich")
	// Neu einlesen
	if rec := e.apply(e.preview(syncModeReimport), true, ""); rec.Code != 200 {
		t.Fatalf("Neu einlesen: %d %s", rec.Code, rec.Body.String())
	}
	check("Neu einlesen")
	// Alles verwerfen
	if rec := e.apply(e.preview(syncModeDiscard), true, "VERWERFEN"); rec.Code != 200 {
		t.Fatalf("Alles verwerfen: %d %s", rec.Code, rec.Body.String())
	}
	check("Alles verwerfen")
	// Wiederherstellen einer älteren Sicherung (mit dem verschwundenen Exemplar)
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
	// Papierkorb leeren (nach 30 Tagen)
	if _, err := e.pool.Exec(ctx, `UPDATE trash_items SET created_at = NOW() - INTERVAL '40 days' WHERE user_id = $1`, e.uid); err != nil {
		t.Fatal(err)
	}
	e.app.discogsSchedulerTick(ctx, time.Now())
	if e.count(`SELECT COUNT(*) FROM trash_items WHERE user_id = $1`, e.uid) != 0 {
		t.Fatal("Papierkorb nicht geleert")
	}
	check("Papierkorb leeren")
}

// Review 3c: Hat Discogs das Hinzufügen eindeutig abgelehnt (4xx), lässt sich
// das Exemplar löschen, der Eintrag wird verworfen. Bei mehreren neuen
// Exemplaren bleibt es gesperrt.
func TestDeleteAfterRejectedAdd(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
	e.drainOutbox()
	if e.addState() != "failed" || e.lastErrCode() != "outbox_http" {
		t.Fatalf("abgelehnt: %q %q", e.addState(), e.lastErrCode())
	}
	if rec := e.deleteItem(id, false); rec.Code != 200 {
		t.Fatalf("löschen nach Ablehnung: %d %s", rec.Code, rec.Body.String())
	}
	if e.addState() != "cancelled" {
		t.Fatalf("Eintrag: %q", e.addState())
	}

	id2 := e.mustCreate(map[string]any{"title": "Zweite"})
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-before", 1 })
	e.drainOutbox()
	e.resume()
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = append(f.instances, fakeInstance(501, obRID, "Band", "Platte", day(2026, 12, 30), "", "", ""),
			fakeInstance(502, obRID, "Band", "Platte", day(2026, 12, 30), "", "", ""))
	})
	e.drainOutbox()
	if e.lastErrCode() != "outbox_add_ambiguous" {
		t.Fatalf("mehrere: %q", e.lastErrCode())
	}
	if rec := e.deleteItem(id2, false); rec.Code != http.StatusConflict {
		t.Fatalf("löschen bei mehreren: %d", rec.Code)
	}
}

// Review 3c: Die Prüfung läuft in der Transaktion mit Sperre. Startet das
// Senden genau während des Löschens, wird nicht gelöscht.
func TestDeleteWaitsForSendingClaim(t *testing.T) {
	ctx := context.Background()
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	// Der Prozess hat den Eintrag gesperrt und setzt ihn gerade auf „sendet“.
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'sending', known_instances = '[11]' WHERE kind = 'add'`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var rec *httptest.ResponseRecorder
	wg.Add(1)
	go func() {
		defer wg.Done()
		rec = e.deleteItem(id, false)
	}()
	time.Sleep(300 * time.Millisecond)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if rec.Code != http.StatusConflict || e.count(`SELECT COUNT(*) FROM collection_items WHERE id::text = $1`, id) != 1 {
		t.Fatalf("während des Sendens gelöscht: %d", rec.Code)
	}
}

// „Zu Discogs hinzufügen“: nur nicht verknüpfte Exemplare mit Release-ID, nur
// mit dry-run oder on, nicht doppelt.
func TestAddToDiscogsButton(t *testing.T) {
	e := setupAdd(t, discogsWriteOff)
	local := e.mustCreate(map[string]any{"discogs_keep_local": true})
	add := func(id string) *httptest.ResponseRecorder {
		return e.call(e.app.handleAddToDiscogs, "POST", "/", `{}`, "id", id)
	}
	if rec := add(local); rec.Code != http.StatusConflict {
		t.Fatalf("off: %d", rec.Code)
	}
	e.app.cfg.DiscogsWriteMode = discogsWriteDryRun
	if rec := add(local); rec.Code != 200 {
		t.Fatalf("hinzufügen: %d %s", rec.Code, rec.Body.String())
	}
	if e.addState() != "pending" || e.str(`SELECT (NOT discogs_keep_local AND discogs_pending_since IS NOT NULL)::text FROM collection_items WHERE id::text = $1`, local) != "true" {
		t.Fatalf("eingereiht: %q", e.addState())
	}
	if rec := add(local); rec.Code != http.StatusConflict {
		t.Fatalf("doppelt: %d", rec.Code)
	}
	linked := e.str(`SELECT id::text FROM collection_items WHERE user_id = $1 AND discogs_instance_id = 11`, e.uid)
	noRel := e.mustCreate(map[string]any{"discogs_release_id": nil, "title": "Ohne"})
	for name, id := range map[string]string{"verknüpft": linked, "ohne Release": noRel} {
		if rec := add(id); rec.Code != http.StatusConflict {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}

// Ohne Auswahl bleibt der Zustand leer, auf allen Wegen; es geht kein Zustand
// zu Discogs.
func TestNoDefaultCondition(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	b, _ := json.Marshal(map[string]any{"artist": "Band", "title": "Ohne Zustand", "media_type": "vinyl", "discogs_release_id": obRID})
	rec := e.call(e.app.handleCreateItem, "POST", "/", string(b))
	var it CollectionItem
	_ = json.Unmarshal(rec.Body.Bytes(), &it)
	if rec.Code != http.StatusCreated || it.MediaCondition != "" || it.SleeveCondition != "" {
		t.Fatalf("Anlegen: %d %q %q", rec.Code, it.MediaCondition, it.SleeveCondition)
	}
	wid := e.str(`INSERT INTO wantlist_items (user_id, artist, title, discogs_release_id) VALUES ($1, 'Band', 'Gesucht', 1100) RETURNING id::text`, e.uid)
	if rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{}`, "id", wid); rec.Code != http.StatusCreated {
		t.Fatalf("übernehmen: %d", rec.Code)
	}
	if got := e.str(`SELECT string_agg(media_condition || '/' || sleeve_condition, ',') FROM collection_items WHERE user_id = $1 AND title IN ('Ohne Zustand','Gesucht')`, e.uid); got != "/,/" {
		t.Fatalf("Zustände: %q", got)
	}
	// Spaltenvorgabe ohne Zustand
	if e.str(`INSERT INTO collection_items (user_id, artist, title) VALUES ($1, 'A', 'B') RETURNING media_condition || '/' || sleeve_condition`, e.uid) != "/" {
		t.Fatal("Vorgabe in der Datenbank")
	}
	e.mustConfirm()
	e.drainOutbox()
	if n := e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1 AND kind IN ('media','sleeve')`, e.uid); n != 0 {
		t.Fatalf("Zustand gesendet: %d Einträge", n)
	}
}

func (e *syncEnv) cancelRemove() *httptest.ResponseRecorder {
	e.t.Helper()
	oid := e.str(`SELECT MAX(id)::text FROM discogs_outbox WHERE user_id = $1 AND kind = 'remove'`, e.uid)
	return e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", oid)
}

// Verwerfen eines Löschens holt das Exemplar aus dem Papierkorb zurück:
// verknüpft, mit Standort, Kaufdaten und Fotos. Danach ändert ein Abgleich
// nichts, und es geht kein DELETE hinaus. Gilt für wartende und
// fehlgeschlagene Löschungen.
func TestCancelRemoveRestoresItem(t *testing.T) {
	for _, failed := range []bool{false, true} {
		e, id := setupFields(t, discogsWriteOn)
		ctx := context.Background()
		photo := "a1b2c3d4-0000-4000-8000-000000000001"
		if _, err := e.pool.Exec(ctx, `UPDATE collection_items SET shelf_location = 'Keller / Regal 2', purchase_price = 12.50,
			purchase_date = '2025-03-01', purchase_source = 'Flohmarkt' WHERE id::text = $1`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(ctx, `INSERT INTO item_photos (id, item_id, user_id, filename) VALUES ($1, $2, $3, $4)`,
			photo, id, e.uid, e.uid+"/"+photo+".webp"); err != nil {
			t.Fatal(err)
		}
		e.mustDeleteDiscogs(id)
		if failed {
			e.mustConfirm()
			e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
			e.drainOutbox()
			if e.removeState() != "failed" {
				t.Fatalf("Ausgangslage fehlgeschlagen: %q", e.removeState())
			}
		}
		rec := e.cancelRemove()
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"restored":true`) {
			t.Fatalf("Verwerfen (failed=%v): %d %s", failed, rec.Code, rec.Body.String())
		}
		got := e.str(`SELECT shelf_location || '|' || purchase_price::text || '|' || purchase_date::text || '|' || purchase_source || '|' ||
			COALESCE(discogs_instance_id::text, '') FROM collection_items WHERE id::text = $1`, id)
		if got != "Keller / Regal 2|12.50|2025-03-01|Flohmarkt|11" {
			t.Fatalf("lokale Daten nach dem Verwerfen: %q", got)
		}
		if e.count(`SELECT COUNT(*) FROM item_photos WHERE item_id::text = $1`, id) != 1 ||
			e.count(`SELECT COUNT(*) FROM trash_items WHERE user_id = $1`, e.uid) != 0 ||
			e.removeState() != "cancelled" || e.lastErrCode() != "outbox_cancelled_user" {
			t.Fatalf("Foto, Papierkorb, Eintrag: %q %q", e.removeState(), e.lastErrCode())
		}
		if j := e.preview(syncModeSync); len(j.Plan.Creates) != 0 || len(j.Plan.Updates) != 0 || len(j.Plan.Deletes) != 0 {
			t.Fatalf("Abgleich nach dem Verwerfen: %+v", j.Plan)
		}
		e.mustConfirm()
		e.drainOutbox()
		if want := map[bool]int{false: 0, true: 1}[failed]; e.deletes() != want || !e.fakeHas(obIID) {
			t.Fatalf("DELETE nach dem Verwerfen: %v", e.fake.writeLines())
		}
		if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2`, e.uid, obIID) != 1 {
			t.Fatal("Exemplar doppelt")
		}
	}
}

// Unklarer Ausgang: Verwerfen wird abgelehnt, erst bei Discogs nachsehen.
func TestCancelRemoveUnclearRefused(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustDeleteDiscogs(id)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-before", 1 })
	e.drainOutbox()
	if e.removeState() != "unclear" {
		t.Fatalf("Ausgangslage: %q", e.removeState())
	}
	if rec := e.cancelRemove(); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "record_outbox_busy") {
		t.Fatalf("Verwerfen bei unklarem Ausgang: %d %s", rec.Code, rec.Body.String())
	}
	if e.removeState() != "unclear" || e.count(`SELECT COUNT(*) FROM trash_items WHERE item_id::text = $1`, id) != 1 ||
		e.count(`SELECT COUNT(*) FROM collection_items WHERE id::text = $1`, id) != 0 {
		t.Fatalf("Zustand geändert: %q", e.removeState())
	}
	// Auch ohne Papierkorb-Eintrag nicht verwerfen.
	if _, err := e.pool.Exec(context.Background(), `DELETE FROM trash_items WHERE user_id = $1`, e.uid); err != nil {
		t.Fatal(err)
	}
	if rec := e.cancelRemove(); rec.Code != http.StatusConflict || e.removeState() != "unclear" {
		t.Fatalf("Verwerfen bei unklarem Ausgang ohne Papierkorb: %d %s %q", rec.Code, rec.Body.String(), e.removeState())
	}
}

// Papierkorb-Eintrag abgelaufen: trotzdem verwerfen, mit Hinweis; der Abgleich
// legt das Exemplar neu an.
func TestCancelRemoveTrashMissing(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustDeleteDiscogs(id)
	if _, err := e.pool.Exec(context.Background(), `DELETE FROM trash_items WHERE user_id = $1`, e.uid); err != nil {
		t.Fatal(err)
	}
	rec := e.cancelRemove()
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"trash_missing":true`) || e.removeState() != "cancelled" {
		t.Fatalf("Verwerfen ohne Papierkorb: %d %s %q", rec.Code, rec.Body.String(), e.removeState())
	}
	if j := e.preview(syncModeSync); len(j.Plan.Creates) != 1 {
		t.Fatalf("Abgleich legt neu an: %+v", j.Plan)
	}
}

// Zurückholen, wenn dieselbe instance_id schon in der Sammlung steht: abgelehnt
// mit eigener Meldung, kein zweites Exemplar.
func TestRestoreTrashInstanceExists(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustDeleteDiscogs(id)
	// Wie vor dem Fix: Eintrag verworfen, Exemplar im Papierkorb, der Abgleich legt es neu an.
	if _, err := e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET state = 'cancelled' WHERE user_id = $1 AND kind = 'remove'`, e.uid); err != nil {
		t.Fatal(err)
	}
	e.mustApply(e.preview(syncModeSync))
	if rec := e.restoreTrash(id); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "trash_instance_exists") {
		t.Fatalf("Zurückholen trotz vorhandenem Exemplar: %d %s", rec.Code, rec.Body.String())
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1`, e.uid) != 1 ||
		e.count(`SELECT COUNT(*) FROM trash_items WHERE item_id::text = $1`, id) != 1 {
		t.Fatal("zweites Exemplar angelegt oder Papierkorb geleert")
	}
}

// Datenbankfehler beim Zählen der Entfernungen: keine Löschung senden, der
// Status meldet einen Fehler statt „nicht gesperrt“.
func TestRemoveCountErrorBlocks(t *testing.T) {
	e, id := setupFields(t, discogsWriteOn)
	e.mustDeleteDiscogs(id)
	e.mustConfirm()
	orig := countRemoves
	countRemoves = func(context.Context, dbConn, string, string) (int, int, error) {
		return 0, 0, fmt.Errorf("verbindung weg")
	}
	t.Cleanup(func() { countRemoves = orig })
	e.drainOutbox()
	if e.deletes() != 0 || e.removeState() != "pending" {
		t.Fatalf("trotz Fehler gesendet: %v %q", e.fake.writeLines(), e.removeState())
	}
	if rec := e.call(e.app.handleOutboxStatus, "GET", "/", ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("Status bei Fehler: %d", rec.Code)
	}
	countRemoves = orig
	e.drainOutbox()
	if e.deletes() != 1 {
		t.Fatalf("nach dem Fehler: %v", e.fake.writeLines())
	}
}
