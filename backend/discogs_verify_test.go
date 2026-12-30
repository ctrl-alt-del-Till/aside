package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// Tests: Bewertung entfernen per DELETE, Nachlesen nach dem Senden, Bewertung
// je Release, Ausgangswert überholter Einträge. Schreibanfragen gehen nur an
// den nachgebauten Discogs-Server.

// setupRated: Exemplar mit Bewertung rating bei Discogs, lokal übernommen.
func setupRated(t *testing.T, mode string, rating int) (*syncEnv, string) {
	t.Helper()
	e, id := setupOutbox(t, discogsWriteOff)
	e.fake.set(func(f *fakeDiscogs) { f.instances[0].Rating = rating })
	e.mustApply(e.preview(syncModeSync))
	if e.localRating(id) != rating {
		t.Fatalf("Ausgangslage: lokal %d", e.localRating(id))
	}
	e.app.cfg.DiscogsWriteMode = mode
	return e, id
}

// Nachprüfung vorziehen, als wäre die Wartezeit um.
func (e *syncEnv) checkDue() {
	_, _ = e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET next_check_at = NOW() - INTERVAL '1 second' WHERE state = 'verifying'`)
}

func (e *syncEnv) writesWith(prefix string) int {
	n := 0
	for _, l := range e.fake.writeLines() {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

// Punkt 4: Der nachgebaute Server verhält sich wie Discogs.
func TestFakeDiscogsRatingLikeDiscogs(t *testing.T) {
	e, id := setupRated(t, discogsWriteOn, 5)
	_ = id
	da := e.app.getDiscogsAuth(context.Background(), e.uid)
	path := "/users/testsammler/collection/folders/1/releases/1100/instances/11"
	if _, code, _ := e.app.discogsDo(context.Background(), "POST", discogsAPIBase+path, []byte(`{"rating":0}`), da); code != 204 {
		t.Fatalf("POST rating 0: %d", code)
	}
	if e.fake.instance(obIID).Rating != 5 {
		t.Fatal("POST rating 0 hat die Bewertung geändert")
	}
	if _, code, _ := e.app.discogsDo(context.Background(), "DELETE", discogsAPIBase+"/releases/1100/rating/testsammler", nil, da); code != 204 {
		t.Fatalf("DELETE: %d", code)
	}
	if e.fake.instance(obIID).Rating != 0 {
		t.Fatal("DELETE hat die Bewertung nicht entfernt")
	}
}

// Punkt 1: Bewertung entfernen über DELETE /releases/{r}/rating/{u}; 1 bis 5 wie bisher per POST.
func TestOutboxRatingRemovedViaDelete(t *testing.T) {
	e, id := setupRated(t, discogsWriteDryRun, 5)
	e.mustSet(id, `{"rating":0}`)
	e.drainOutbox()
	st := e.outboxStatus()
	if len(st.Entries) != 1 || st.Entries[0].DryRun == nil {
		t.Fatalf("Probelauf: %+v", st.Entries)
	}
	dr := st.Entries[0].DryRun.(map[string]any)
	if dr["method"] != "DELETE" || dr["path"] != "/releases/1100/rating/testsammler" || dr["body"] != nil {
		t.Fatalf("Probelauf zeigt falsche Anfrage: %v", dr)
	}
	if len(e.fake.writeLines()) != 0 {
		t.Fatal("Probelauf hat gesendet")
	}
	// on, aber noch nicht bestätigt: nichts senden
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	_, _ = e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET dry_run_at = NULL`)
	e.drainOutbox()
	if len(e.fake.writeLines()) != 0 {
		t.Fatal("ohne „Senden starten“ gesendet")
	}
	e.mustConfirm()
	e.drainOutbox()
	if got := e.fake.writeLines(); len(got) != 1 || got[0] != "DELETE /releases/1100/rating/testsammler" {
		t.Fatalf("Anfragen: %v", got)
	}
	if e.fake.instance(obIID).Rating != 0 || e.states() != "done" || e.localRating(id) != 0 {
		t.Fatalf("Discogs %d, %s, lokal %d", e.fake.instance(obIID).Rating, e.states(), e.localRating(id))
	}
	// Setzen von 1 bis 5 bleibt POST am Exemplar
	e.mustSet(id, `{"rating":3}`)
	e.drainOutbox()
	if e.writesWith("POST /users/testsammler/collection/folders/1/releases/1100/instances/11") != 1 || e.fake.instance(obIID).Rating != 3 {
		t.Fatalf("Setzen: %v", e.fake.writeLines())
	}
	// off: nichts wird gesendet, auch kein DELETE
	e.app.cfg.DiscogsWriteMode = discogsWriteOff
	if rec := e.setDiscogs(id, `{"rating":0}`); rec.Code != http.StatusConflict {
		t.Fatalf("off: %d", rec.Code)
	}
	if e.writesWith("DELETE") != 1 {
		t.Fatal("off hat gesendet")
	}
}

// Punkt 2: angenommen, aber nicht übernommen. Nachlesen nach etwa 1 und 5
// Minuten, ohne erneut zu senden, dann Fehler mit Erneut versuchen und Verwerfen.
func TestOutboxVerifyNotApplied(t *testing.T) {
	e, id := setupRated(t, discogsWriteOn, 2)
	ctx := context.Background()
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.applyMode = "ignore" })
	e.mustSet(id, `{"rating":4}`)
	if !e.process() {
		t.Fatal("nicht gesendet")
	}
	if e.states() != "verifying" || e.posts() != 1 {
		t.Fatalf("nach dem Senden: %s, %d POST", e.states(), e.posts())
	}
	// Nächste Prüfung etwa 1 Minute nach dem Senden
	if s := e.count(`SELECT EXTRACT(EPOCH FROM next_check_at - sent_at)::int FROM discogs_outbox`); s != 60 {
		t.Fatalf("erste Nachprüfung nach %d s", s)
	}
	st := e.outboxStatus()
	if st.Counts["verifying"] != 1 || st.Entries[0].NextCheck == nil {
		t.Fatalf("Status: %+v", st.Counts)
	}
	// Die Sperre wird nicht über die Wartezeit gehalten, nichts ist fällig
	if e.process() {
		t.Fatal("vor der Zeit erneut bearbeitet")
	}
	lock := e.app.userLock(e.uid)
	if !lock.TryLock() {
		t.Fatal("userLock über die Wartezeit gehalten")
	}
	lock.Unlock()
	// Neustart: Prüfung bleibt erhalten
	if err := e.app.recoverOutbox(ctx); err != nil || e.states() != "verifying" {
		t.Fatalf("nach Neustart: %s %v", e.states(), err)
	}
	// Abgleich überschreibt das Feld während der Prüfung nicht
	e.mustApply(e.preview(syncModeSync))
	if e.localRating(id) != 4 {
		t.Fatalf("Abgleich hat überschrieben: %d", e.localRating(id))
	}
	e.checkDue()
	e.process()
	if e.states() != "verifying" || e.posts() != 1 {
		t.Fatalf("nach 1 Minute: %s, %d POST", e.states(), e.posts())
	}
	if s := e.count(`SELECT EXTRACT(EPOCH FROM next_check_at - sent_at)::int FROM discogs_outbox`); s != 300 {
		t.Fatalf("zweite Nachprüfung nach %d s", s)
	}
	e.checkDue()
	e.process()
	if e.states() != "failed" || e.posts() != 1 ||
		e.str(`SELECT last_error_msg->>'code' FROM discogs_outbox`) != "outbox_not_applied" {
		t.Fatalf("nach 5 Minuten: %s, %d POST", e.states(), e.posts())
	}
	// Erneut versuchen sendet einmal neu
	e.fake.set(func(f *fakeDiscogs) { f.applyMode = "" })
	first := e.lastID()
	if rec := e.call(e.app.handleOutboxRetry, "POST", "/", "", "entry", first); rec.Code != 200 {
		t.Fatalf("Erneut versuchen: %d", rec.Code)
	}
	e.drainOutbox()
	if e.states() != "done" || e.posts() != 2 || e.fake.instance(obIID).Rating != 4 {
		t.Fatalf("nach Erneut versuchen: %s, %d POST", e.states(), e.posts())
	}
	// Verwerfen nach „nicht übernommen“: lokal zurück auf den Discogs-Stand
	e.fake.set(func(f *fakeDiscogs) { f.applyMode = "ignore" })
	e.mustSet(id, `{"rating":1}`)
	e.drainOutbox()
	e.checkDue()
	e.drainOutbox()
	e.checkDue()
	e.drainOutbox()
	if !strings.HasSuffix(e.states(), "failed") {
		t.Fatalf("zweiter Fehler: %s", e.states())
	}
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.lastID()); rec.Code != 200 || e.localRating(id) != 4 {
		t.Fatalf("Verwerfen: %d, lokal %d", rec.Code, e.localRating(id))
	}
}

// Punkt 2: andere Einträge laufen während der Prüfung weiter; „Alles verwerfen“ bricht sie ab.
func TestOutboxVerifyOthersContinueAndDiscardCancels(t *testing.T) {
	e, id := setupRated(t, discogsWriteOn, 2)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.applyMode = "ignore" })
	e.mustSet(id, `{"rating":4}`)
	e.process()
	e.fake.set(func(f *fakeDiscogs) { f.applyMode = "" })
	e.mustSet(id, `{"folder_id":7}`)
	e.drainOutbox()
	if e.states() != "verifying,done" || e.fake.instance(obIID).FolderID != 7 {
		t.Fatalf("anderer Eintrag: %s, Ordner %d", e.states(), e.fake.instance(obIID).FolderID)
	}
	// Ein neuer Wert für dasselbe Feld wartet, bis die Prüfung fertig ist
	e.mustSet(id, `{"rating":5}`)
	e.drainOutbox()
	if e.states() != "verifying,done,pending" {
		t.Fatalf("gleiches Feld: %s", e.states())
	}
	j := e.preview(syncModeDiscard)
	if rec := e.apply(j, false, "VERWERFEN"); rec.Code != 200 {
		t.Fatalf("Verwerfen: %d %s", rec.Code, rec.Body.String())
	}
	if e.states() != "cancelled,done,cancelled" {
		t.Fatalf("nach Verwerfen: %s", e.states())
	}
	n := len(e.fake.writeLines())
	e.checkDue()
	e.drainOutbox()
	if len(e.fake.writeLines()) != n {
		t.Fatal("nach Verwerfen gesendet")
	}
}

// Punkt 2: erst später sichtbar. Kein zweites Senden, erledigt bei der nächsten Prüfung.
func TestOutboxVerifyDelayed(t *testing.T) {
	e, id := setupRated(t, discogsWriteOn, 2)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.applyMode, f.applyDelayReads = "delayed", 1 })
	e.mustSet(id, `{"rating":0}`)
	e.drainOutbox()
	if e.states() != "verifying" || e.fake.instance(obIID).Rating != 2 {
		t.Fatalf("direkt nach dem Senden: %s", e.states())
	}
	e.checkDue()
	e.drainOutbox()
	if e.states() != "done" || e.fake.instance(obIID).Rating != 0 || len(e.fake.writeLines()) != 1 {
		t.Fatalf("später: %s, Discogs %d, %v", e.states(), e.fake.instance(obIID).Rating, e.fake.writeLines())
	}
}

// Punkt 3: Bewertung je Release. Doppelte Exemplare werden nach dem Senden
// angeglichen, außer mit eigenem Eintrag; keine falschen Konflikte.
func TestOutboxRatingAlignsSameRelease(t *testing.T) {
	e, _ := setupOutbox(t, discogsWriteOff)
	e.fake.set(func(f *fakeDiscogs) {
		a := fakeInstance(obIID, obRID, "Band", "Platte", day(2020, 1, 1), "", "", "")
		b := fakeInstance(12, obRID, "Band", "Platte", day(2020, 2, 1), "", "", "")
		c := fakeInstance(13, obRID, "Band", "Platte", day(2020, 3, 1), "", "", "")
		a.Rating, b.Rating, c.Rating = 5, 5, 5
		f.instances = []dcInstance{a, b, c}
	})
	e.mustApply(e.preview(syncModeSync))
	idOf := func(iid int) string {
		return e.str(`SELECT id::text FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2`, e.uid, iid)
	}
	a, b, c := idOf(obIID), idOf(12), idOf(13)
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	e.mustConfirm()
	e.mustSet(a, `{"rating":0}`)
	e.mustSet(c, `{"rating":3}`) // eigener Eintrag für das dritte Exemplar
	e.process()
	if e.localRating(b) != 0 {
		t.Fatalf("zweites Exemplar nicht angeglichen: %d", e.localRating(b))
	}
	if e.localRating(c) != 3 {
		t.Fatalf("Exemplar mit eigenem Eintrag überschrieben: %d", e.localRating(c))
	}
	e.drainOutbox()
	if e.states() != "done,done" || e.fake.instance(13).Rating != 3 {
		t.Fatalf("drittes Exemplar: %s, Discogs %d", e.states(), e.fake.instance(13).Rating)
	}
	if n := len(e.outboxStatus().Conflicts); n != 0 {
		t.Fatalf("falscher Konflikt: %d", n)
	}
}

// Punkt 5: Scheitert ein überholter Eintrag, übernimmt der neuere dessen Ausgangswert.
func TestOutboxSupersededPassesBase(t *testing.T) {
	e, id := setupRated(t, discogsWriteOn, 3)
	ctx := context.Background()
	e.mustConfirm()
	e.mustSet(id, `{"rating":1}`)
	first := e.lastID()
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'sending' WHERE id = $1`, first)
	e.mustSet(id, `{"rating":5}`)
	second := e.lastID()
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'unclear' WHERE id = $1`, first)
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
	e.process() // die 1 wird abgelehnt
	if e.states() != "cancelled,pending" || e.str(`SELECT base::text FROM discogs_outbox WHERE id = $1`, second) != "3" {
		t.Fatalf("nach Ablehnung: %s, base %s", e.states(), e.str(`SELECT base::text FROM discogs_outbox WHERE id = $1`, second))
	}
	// Verwerfen der 5: lokal zurück auf den echten Discogs-Stand 3, nicht auf die nie gesendete 1
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", second); rec.Code != 200 || e.localRating(id) != 3 {
		t.Fatalf("Verwerfen: %d, lokal %d", rec.Code, e.localRating(id))
	}
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 3 || len(e.outboxStatus().Conflicts) != 0 {
		t.Fatalf("Discogs %d", e.fake.instance(obIID).Rating)
	}
}
