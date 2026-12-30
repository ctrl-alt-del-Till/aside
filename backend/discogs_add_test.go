package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Tests für das Hinzufügen zu Discogs (Phase 3c). Schreibanfragen gehen nur an
// den nachgebauten Discogs-Server.

const addPath = "/users/testsammler/collection/folders/1/releases/1100"

// setupAdd: Discogs kennt schon ein Exemplar des Release 1100 (instance 11).
func setupAdd(t *testing.T, mode string) *syncEnv {
	t.Helper()
	e, _ := setupFields(t, mode)
	return e
}

func (e *syncEnv) createItem(body map[string]any) *httptest.ResponseRecorder {
	e.t.Helper()
	base := map[string]any{"artist": "Band", "title": "Neue Platte", "media_type": "vinyl", "discogs_release_id": obRID,
		"media_condition": "NM", "sleeve_condition": "", "notes": "neu gekauft"}
	for k, v := range body {
		base[k] = v
	}
	b, _ := json.Marshal(base)
	return e.call(e.app.handleCreateItem, "POST", "/api/collection", string(b))
}

func (e *syncEnv) mustCreate(body map[string]any) string {
	e.t.Helper()
	rec := e.createItem(body)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		e.t.Fatalf("Anlegen: %d %s", rec.Code, rec.Body.String())
	}
	var it CollectionItem
	_ = json.Unmarshal(rec.Body.Bytes(), &it)
	return it.ID
}

// addPosts: Anzahl der Anfragen zum Hinzufügen (ohne Feld-Schreibanfragen).
func (e *syncEnv) addPosts(path string) int {
	n := 0
	for _, l := range e.fake.writeLines() {
		if l == "POST "+path {
			n++
		}
	}
	return n
}

func (e *syncEnv) instanceOf(id string) string {
	return e.str(`SELECT COALESCE(discogs_instance_id::text, '') FROM collection_items WHERE id::text = $1`, id)
}

func (e *syncEnv) addState() string {
	return e.str(`SELECT COALESCE(string_agg(state, ',' ORDER BY id), '') FROM discogs_outbox WHERE user_id = $1 AND kind = 'add'`, e.uid)
}

func (e *syncEnv) unclearDue() {
	_, _ = e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET next_check_at = NOW() - INTERVAL '1 second' WHERE state = 'unclear' AND next_check_at IS NOT NULL`)
}

// Neue Platte mit Release-ID: eingereiht, nach „Senden starten“ hinzugefügt,
// verknüpft; Zustand und Notizen folgen als eigene Einträge.
func TestAddQueuedOnCreateAndSent(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	if e.addState() != "pending" || e.str(`SELECT (discogs_pending_since IS NOT NULL)::text FROM collection_items WHERE id::text = $1`, id) != "true" {
		t.Fatalf("eingereiht: %q", e.addState())
	}
	e.drainOutbox()
	if e.fake.writeCount() != 0 {
		t.Fatal("ohne „Senden starten“ gesendet")
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.addPosts(addPath) != 1 || e.instanceOf(id) != "9001" {
		t.Fatalf("hinzugefügt: %d POST, instance %q", e.addPosts(addPath), e.instanceOf(id))
	}
	if got := e.str(`SELECT string_agg(kind || ':' || state, ' ' ORDER BY id) FROM discogs_outbox WHERE user_id = $1`, e.uid); got != "add:done media:done notes:done" {
		t.Fatalf("Einträge: %s", got)
	}
	if e.str(`SELECT (discogs_pending_since IS NULL AND discogs_folder_id = 1)::text FROM collection_items WHERE id::text = $1`, id) != "true" {
		t.Fatal("Status nach dem Hinzufügen")
	}
	var media, notes string
	e.fake.set(func(f *fakeDiscogs) {
		in := f.instances[len(f.instances)-1]
		media, notes = instanceFieldValue(in, 1), instanceFieldValue(in, 3)
	})
	if media != "Near Mint (NM or M-)" || notes != "neu gekauft" {
		t.Fatalf("Felder bei Discogs: %q %q", media, notes)
	}
	// Erster Abgleich übernimmt nur die Discogs-Daten des Release (Titel, Label,
	// Hinzugefügt-am …), legt nichts an und lässt Zustand und Notizen.
	j := e.preview(syncModeSync)
	if len(j.Plan.Creates) != 0 || len(j.Plan.Updates) > 1 {
		t.Fatalf("Abgleich danach: %d neu, %+v", len(j.Plan.Creates), j.Plan.Updates)
	}
	for _, u := range j.Plan.Updates {
		for _, c := range u.Changes {
			if c.Field == "media_condition" || c.Field == "sleeve_condition" || c.Field == "notes" || c.Field == "discogs_fields" {
				t.Fatalf("Abgleich ändert %s: %+v", c.Field, c)
			}
		}
	}
	e.mustApply(j)
	if j := e.preview(syncModeSync); len(j.Plan.Creates) != 0 || len(j.Plan.Updates) != 0 {
		t.Fatalf("zweiter Abgleich: %d neu, %+v", len(j.Plan.Creates), j.Plan.Updates)
	}
}

// Nicht eingereiht: „nur lokal“, Schreiben aus, ohne Release-ID, vorhandene
// lokale Exemplare. Ordner nie 0, Standard 1.
func TestAddNotQueuedAndFolder(t *testing.T) {
	e := setupAdd(t, discogsWriteOff)
	e.mustCreate(nil) // off
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	e.mustCreate(map[string]any{"discogs_keep_local": true})
	e.mustCreate(map[string]any{"discogs_release_id": nil})
	e.addLocal(localOpts{release: obRID, artist: "Band", title: "Alt"})
	e.mustApply(e.preview(syncModeSync))
	if e.addState() != "" {
		t.Fatalf("eingereiht: %q", e.addState())
	}
	for _, f := range []int{0, -1, 99} {
		if rec := e.createItem(map[string]any{"discogs_folder_id": f}); rec.Code != http.StatusBadRequest {
			t.Errorf("Ordner %d: %d", f, rec.Code)
		}
	}
	id := e.mustCreate(map[string]any{"discogs_folder_id": 7})
	e.mustConfirm()
	e.drainOutbox()
	if e.addPosts("/users/testsammler/collection/folders/7/releases/1100") != 1 ||
		e.str(`SELECT discogs_folder_id::text FROM collection_items WHERE id::text = $1`, id) != "7" {
		t.Fatalf("Ordner 7: %v", e.fake.writeLines())
	}
}

// Doppeltes Antippen ergibt ein Exemplar; absichtlich zweimal dieselbe
// Pressung ergibt zwei.
func TestAddDoubleTapAndIntentionalDuplicates(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	a := e.mustCreate(map[string]any{"client_key": "vorgang-1"})
	rec := e.createItem(map[string]any{"client_key": "vorgang-1"})
	var again CollectionItem
	_ = json.Unmarshal(rec.Body.Bytes(), &again)
	if rec.Code != http.StatusOK || again.ID != a {
		t.Fatalf("zweites Antippen: %d %s", rec.Code, again.ID)
	}
	b := e.mustCreate(map[string]any{"client_key": "vorgang-2"})
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND title = 'Neue Platte'`, e.uid) != 2 || e.addState() != "pending,pending" {
		t.Fatalf("Exemplare: %d, Einträge %q", e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND title = 'Neue Platte'`, e.uid), e.addState())
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.addPosts(addPath) != 2 || e.instanceOf(a) == e.instanceOf(b) || e.instanceOf(a) == "" || e.instanceOf(b) == "" {
		t.Fatalf("zwei Exemplare: %d POST, %q %q", e.addPosts(addPath), e.instanceOf(a), e.instanceOf(b))
	}
	if j := e.preview(syncModeSync); len(j.Plan.Creates) != 0 {
		t.Fatalf("Abgleich legt an: %d", len(j.Plan.Creates))
	}
}

// Unklarer Ausgang, Discogs hat das Exemplar angelegt: über die vorher
// bekannten instance_ids gefunden, nicht erneut gesendet.
func TestAddUnclearFindsNewInstance(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	e.mustConfirm()
	// Ein Exemplar, das Discogs vor dem Senden schon kennt, lokal aber noch nicht:
	// zählt nicht als neu.
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = append(f.instances, fakeInstance(600, obRID, "Band", "Platte", day(2026, 12, 29), "", "", ""))
		f.writeFault, f.writeFaultCount = "drop-after", 1
	})
	e.drainOutbox()
	if e.addState() != "unclear" || e.str(`SELECT known_instances::text FROM discogs_outbox WHERE kind = 'add'`) != "[11, 600]" {
		t.Fatalf("unklar: %q %s", e.addState(), e.str(`SELECT COALESCE(known_instances::text,'') FROM discogs_outbox WHERE kind = 'add'`))
	}
	e.resume()
	e.drainOutbox()
	if e.addPosts(addPath) != 1 || e.instanceOf(id) != "9001" || !strings.HasPrefix(e.addState(), "done") {
		t.Fatalf("nach dem Nachsehen: %d POST, %q, %q", e.addPosts(addPath), e.instanceOf(id), e.addState())
	}
}

// Unklarer Ausgang ohne neues Exemplar: sofort, dann 1, 5 und 15 Minuten nach
// dem Senden nachsehen; erst danach erneut senden.
func TestAddUnclearRechecksBeforeResend(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-before", 1 })
	e.drainOutbox()
	e.resume()
	offset := func() string {
		return e.str(`SELECT COALESCE(ROUND(EXTRACT(EPOCH FROM next_check_at - sent_at))::text, '') FROM discogs_outbox WHERE kind = 'add'`)
	}
	for _, want := range []string{"60", "300", "900"} {
		e.drainOutbox()
		if e.addState() != "unclear" || offset() != want || e.addPosts(addPath) != 1 {
			t.Fatalf("Prüfung vor %s s: %q, Abstand %q, %d POST", want, e.addState(), offset(), e.addPosts(addPath))
		}
		e.drainOutbox() // noch nicht fällig: nichts passiert
		if offset() != want {
			t.Fatalf("vor der Zeit geprüft: %q", offset())
		}
		e.unclearDue()
	}
	e.drainOutbox()
	if e.addPosts(addPath) != 2 || e.instanceOf(id) == "" {
		t.Fatalf("erneut gesendet: %d POST, %q", e.addPosts(addPath), e.instanceOf(id))
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND discogs_instance_id IS NOT NULL`, e.uid) != 2 {
		t.Fatal("Anzahl verknüpfter Exemplare")
	}
}

// Mehrere neue Exemplare nach unklarem Ausgang: nicht raten, sperren und
// vorlegen. Der Abgleich legt sie solange nicht an. Zuordnen von Hand.
func TestAddUnclearAmbiguous(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-before", 1 })
	e.drainOutbox()
	e.resume()
	// Inzwischen zwei neue Exemplare desselben Release bei Discogs (z. B. auf der Website angelegt)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = append(f.instances,
			fakeInstance(501, obRID, "Band", "Platte", day(2026, 12, 30), "", "", ""),
			fakeInstance(502, obRID, "Band", "Platte", day(2026, 12, 30), "", "", ""))
	})
	e.drainOutbox()
	if e.addState() != "failed" || e.lastErrCode() != "outbox_add_ambiguous" || e.addPosts(addPath) != 1 {
		t.Fatalf("mehrere: %q %q %d POST", e.addState(), e.lastErrCode(), e.addPosts(addPath))
	}
	j := e.preview(syncModeSync)
	if len(j.Plan.Creates) != 0 || e.instanceOf(id) != "" {
		t.Fatalf("Abgleich: %d neu, instance %q", len(j.Plan.Creates), e.instanceOf(id))
	}
	entry := e.str(`SELECT id::text FROM discogs_outbox WHERE kind = 'add'`)
	if rec := e.call(e.app.handleOutboxAdopt, "POST", "/", `{"instance_id": 11}`, "entry", entry); rec.Code != http.StatusConflict {
		t.Fatalf("fremdes Exemplar zuordnen: %d", rec.Code)
	}
	if rec := e.call(e.app.handleOutboxAdopt, "POST", "/", `{"instance_id": 502}`, "entry", entry); rec.Code != 200 {
		t.Fatalf("zuordnen: %d %s", rec.Code, rec.Body.String())
	}
	if e.instanceOf(id) != "502" || e.addState() != "done" {
		t.Fatalf("nach dem Zuordnen: %q %q", e.instanceOf(id), e.addState())
	}
	if got := e.str(`SELECT string_agg(kind || ':' || instance_id, ' ' ORDER BY id) FROM discogs_outbox WHERE kind <> 'add'`); got != "media:502 notes:502" {
		t.Fatalf("Folge-Einträge: %q", got)
	}
}

// Ein Abgleich, der das neue Exemplar zuerst sieht, verknüpft es und legt
// kein zweites an; lokale Werte bleiben und gehen danach hinaus.
func TestSyncLinksAddedInstanceFirst(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-after", 1 })
	e.drainOutbox() // angelegt, Ausgang unklar
	j := e.preview(syncModeSync)
	if len(j.Plan.Creates) != 0 {
		t.Fatalf("Abgleich legt zweites an: %d", len(j.Plan.Creates))
	}
	e.mustApply(j)
	if e.instanceOf(id) != "9001" {
		t.Fatalf("nicht verknüpft: %q", e.instanceOf(id))
	}
	if m, _, n := e.localFields(id); m != "NM" || n != "neu gekauft" {
		t.Fatalf("lokale Werte überschrieben: %q %q", m, n)
	}
	e.resume()
	e.drainOutbox()
	if got := e.str(`SELECT string_agg(kind || ':' || state, ' ' ORDER BY id) FROM discogs_outbox WHERE user_id = $1`, e.uid); got != "add:done media:done notes:done" {
		t.Fatalf("Einträge: %s", got)
	}
	if e.addPosts(addPath) != 1 || e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1`, e.uid) != 2 {
		t.Fatal("doppelt")
	}
}

// Neustart mitten im Senden: „sendet“ wird „unklar“, dann nachsehen statt senden.
func TestAddRestartWhileSending(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	e.mustConfirm()
	// Discogs hat angelegt, der Prozess wurde vor der Antwort beendet.
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = append(f.instances, fakeInstance(777, obRID, "Band", "Platte", day(2026, 12, 30), "", "", ""))
	})
	if _, err := e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET state = 'sending', known_instances = '[11]', sent_at = NOW() WHERE kind = 'add'`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.recoverOutbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.drainOutbox()
	if e.addPosts(addPath) != 0 || e.instanceOf(id) != "777" {
		t.Fatalf("nach Neustart: %d POST, %q", e.addPosts(addPath), e.instanceOf(id))
	}
}

// Lokal löschen: noch nicht gesendet heißt nichts senden; läuft das Senden,
// erst den Ausgang klären. Ebenso „nur lokal“ und Verwerfen.
func TestAddDeleteRules(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	if rec := e.call(e.app.handleDeleteItem, "DELETE", "/", "", "id", id); rec.Code != 200 {
		t.Fatalf("Löschen wartend: %d %s", rec.Code, rec.Body.String())
	}
	if e.addState() != "cancelled" || e.lastErrCode() != "outbox_item_deleted" {
		t.Fatalf("beim Löschen verworfen: %q %q", e.addState(), e.lastErrCode())
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.addState() != "cancelled" || e.fake.writeCount() != 0 {
		t.Fatalf("gelöscht, trotzdem: %q, %d gesendet", e.addState(), e.fake.writeCount())
	}

	id2 := e.mustCreate(map[string]any{"title": "Zweite"})
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-before", 1 })
	e.drainOutbox() // unklar
	entry := e.str(`SELECT MAX(id)::text FROM discogs_outbox WHERE kind = 'add'`)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"löschen":   e.call(e.app.handleDeleteItem, "DELETE", "/", "", "id", id2),
		"nur lokal": e.call(e.app.handleSetDiscogsStatus, "PUT", "/", `{"status":"local"}`, "id", id2),
		"verwerfen": e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", entry),
	} {
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "record_add_in_progress") {
			t.Errorf("%s während unklar: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id::text = $1`, id2) != 1 {
		t.Fatal("trotzdem gelöscht")
	}

	// „Nur lokal“ vor dem Senden: Eintrag verworfen.
	id3 := e.mustCreate(map[string]any{"title": "Dritte"})
	if rec := e.call(e.app.handleSetDiscogsStatus, "PUT", "/", `{"status":"local"}`, "id", id3); rec.Code != 200 {
		t.Fatalf("nur lokal: %d", rec.Code)
	}
	if e.str(`SELECT state FROM discogs_outbox WHERE item_id::text = $1`, id3) != "cancelled" {
		t.Fatal("Eintrag nicht verworfen")
	}
}

// Discogs meldet eine instance_id, das Exemplar taucht aber nie auf:
// Verknüpfung lösen, „angenommen, aber nicht übernommen“. Erneut versuchen
// sieht zuerst nach, statt blind zu senden.
func TestAddAcceptedButMissing(t *testing.T) {
	e := setupAdd(t, discogsWriteOn)
	id := e.mustCreate(nil)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.applyMode = "ignore" })
	e.drainOutbox()
	if e.addState() != "verifying" || e.instanceOf(id) != "9001" {
		t.Fatalf("nach dem Senden: %q %q", e.addState(), e.instanceOf(id))
	}
	for i := 0; i < 2; i++ {
		e.checkDue()
		e.drainOutbox()
	}
	if e.addState() != "failed" || e.lastErrCode() != "outbox_not_applied" || e.instanceOf(id) != "" {
		t.Fatalf("nicht übernommen: %q %q %q", e.addState(), e.lastErrCode(), e.instanceOf(id))
	}
	if rec := e.call(e.app.handleOutboxRetry, "POST", "/", "", "entry", e.str(`SELECT id::text FROM discogs_outbox WHERE kind = 'add'`)); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if e.addState() != "unclear" {
		t.Fatalf("Erneut versuchen: %q", e.addState())
	}
	e.drainOutbox()
	if e.addPosts(addPath) != 1 {
		t.Fatalf("blind erneut gesendet: %d", e.addPosts(addPath))
	}
}

// Aus der Wantlist in die Sammlung: neue Platte, wird ebenfalls eingereiht.
func TestAddFromWantlist(t *testing.T) {
	e := setupAdd(t, discogsWriteDryRun)
	wid := e.str(`INSERT INTO wantlist_items (user_id, artist, title, discogs_release_id) VALUES ($1, 'Band', 'Gesucht', 1100) RETURNING id::text`, e.uid)
	rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{"media_condition":"VG+"}`, "id", wid)
	if rec.Code != http.StatusCreated {
		t.Fatalf("übernehmen: %d %s", rec.Code, rec.Body.String())
	}
	if e.addState() != "pending" || e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND title = 'Gesucht' AND discogs_pending_since IS NOT NULL`, e.uid) != 1 {
		t.Fatalf("eingereiht: %q", e.addState())
	}
	e.drainOutbox()
	var info dryRunInfo
	_ = json.Unmarshal([]byte(e.str(`SELECT dry_run::text FROM discogs_outbox WHERE kind = 'add'`)), &info)
	if info.Method != "POST" || info.Path != addPath || e.fake.writeCount() != 0 {
		t.Fatalf("Probelauf: %+v, %d gesendet", info, e.fake.writeCount())
	}
}
