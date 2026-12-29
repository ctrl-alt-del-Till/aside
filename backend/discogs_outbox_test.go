package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// Tests der Warteschlange zu Discogs (Phase 3a). Schreibanfragen gehen nur an
// den nachgebauten Discogs-Server.

const obIID = 11
const obRID = 1100

func setupOutbox(t *testing.T, mode string) (*syncEnv, string) {
	t.Helper()
	e := setupSync(t)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(obIID, obRID, "Band", "Platte", day(2020, 1, 1), "", "", "")}
	})
	e.mustApply(e.preview(syncModeSync))
	id := e.str(`SELECT id::text FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2`, e.uid, obIID)
	e.app.cfg.DiscogsWriteMode = mode
	return e, id
}

func (e *syncEnv) call(h http.HandlerFunc, method, target, body string, pv ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := authed(httptest.NewRequest(method, target, strings.NewReader(body)), e.uid)
	for i := 0; i+1 < len(pv); i += 2 {
		req.SetPathValue(pv[i], pv[i+1])
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func (e *syncEnv) setDiscogs(id, body string) *httptest.ResponseRecorder {
	return e.call(e.app.handleSetItemDiscogs, "PUT", "/api/collection/"+id+"/discogs", body, "id", id)
}

func (e *syncEnv) mustSet(id, body string) {
	e.t.Helper()
	if rec := e.setDiscogs(id, body); rec.Code != 200 {
		e.t.Fatalf("Ändern %s: %d %s", body, rec.Code, rec.Body.String())
	}
}

func (e *syncEnv) process() bool { return e.app.processOutboxOnce(context.Background(), e.uid) }

func (e *syncEnv) drainOutbox() {
	for i := 0; i < 50 && e.process(); i++ {
	}
}

func (e *syncEnv) resume() { e.app.outboxRT().resume(e.uid) }

type obStatus struct {
	Mode      string            `json:"mode"`
	Confirmed bool              `json:"confirmed"`
	Entries   []outboxEntryView `json:"entries"`
	Conflicts []conflictView    `json:"conflicts"`
	Paused    *outboxPause      `json:"paused"`
	Counts    map[string]int    `json:"counts"`
	FP        string            `json:"confirm_fingerprint"`
}

func (e *syncEnv) outboxStatus() obStatus {
	e.t.Helper()
	rec := e.call(e.app.handleOutboxStatus, "GET", "/api/discogs/outbox", "")
	if rec.Code != 200 {
		e.t.Fatalf("Status: %d %s", rec.Code, rec.Body.String())
	}
	var s obStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *syncEnv) confirmSend() *httptest.ResponseRecorder {
	e.t.Helper()
	return e.confirmWith(e.outboxStatus().FP)
}

func (e *syncEnv) confirmWith(fp string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]any{"fingerprint": fp})
	return e.call(e.app.handleOutboxConfirm, "POST", "/api/discogs/outbox/confirm", string(b))
}

func (e *syncEnv) mustConfirm() {
	e.t.Helper()
	if rec := e.confirmSend(); rec.Code != 200 {
		e.t.Fatalf("Senden starten: %d %s", rec.Code, rec.Body.String())
	}
}

func (e *syncEnv) states() string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `SELECT state FROM discogs_outbox WHERE user_id = $1 ORDER BY id`, e.uid)
	if err != nil {
		e.t.Fatal(err)
	}
	s, err := collectStrings(rows)
	if err != nil {
		e.t.Fatal(err)
	}
	return strings.Join(s, ",")
}

func (e *syncEnv) localRating(id string) int {
	return e.count(`SELECT COALESCE(discogs_rating, 0) FROM collection_items WHERE id::text = $1`, id)
}

func (e *syncEnv) posts() int {
	n := 0
	for _, l := range e.fake.writeLines() {
		if strings.HasPrefix(l, "POST ") {
			n++
		}
	}
	return n
}

func (e *syncEnv) lastID() string {
	return e.str(`SELECT MAX(id)::text FROM discogs_outbox WHERE user_id = $1`, e.uid)
}

// off: wie vor Phase 3. Nichts wird eingereiht, vorhandene Einträge bleiben liegen.
func TestOutboxOffQueuesNothing(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOff)
	if rec := e.setDiscogs(id, `{"rating":4}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "discogs_write_off") {
		t.Fatalf("off: %d %s", rec.Code, rec.Body.String())
	}
	if n := e.count(`SELECT COUNT(*) FROM discogs_outbox`); n != 0 {
		t.Fatalf("off: %d Einträge", n)
	}
	if e.localRating(id) != 0 {
		t.Fatal("off: lokaler Wert geändert")
	}
	// Eintrag aus dry-run bleibt bei off liegen und wird nicht bearbeitet.
	e.app.cfg.DiscogsWriteMode = discogsWriteDryRun
	e.mustSet(id, `{"rating":4}`)
	e.app.cfg.DiscogsWriteMode = discogsWriteOff
	before := len(e.fake.requests)
	if e.process() {
		t.Fatal("off: Eintrag bearbeitet")
	}
	e.app.outboxTickOnce(context.Background())
	if len(e.fake.requests) != before || e.states() != "pending" {
		t.Fatalf("off: Anfragen %d→%d, Status %s", before, len(e.fake.requests), e.states())
	}
}

// dry-run: liest, zeigt die Anfrage, sendet nichts, kein Fehlversuch, nichts im Log.
func TestOutboxDryRunShowsAndSendsNothing(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteDryRun)
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	defer log.SetOutput(os.Stderr)

	e.mustSet(id, `{"rating":4}`)
	if e.localRating(id) != 4 {
		t.Fatal("lokaler Wert nicht gespeichert")
	}
	if !e.process() {
		t.Fatal("Probelauf nicht bearbeitet")
	}
	if e.process() {
		t.Error("Probelauf ein zweites Mal ohne Änderung")
	}
	st := e.outboxStatus()
	if len(st.Entries) != 1 || st.Entries[0].State != outboxPending || st.Entries[0].Attempts != 0 {
		t.Fatalf("Eintrag: %+v", st.Entries)
	}
	dr, _ := json.Marshal(st.Entries[0].DryRun)
	want := fmt.Sprintf(`"path":"/users/%s/collection/folders/1/releases/%d/instances/%d"`, e.fake.user, obRID, obIID)
	if !strings.Contains(string(dr), `"outcome":"send"`) || !strings.Contains(string(dr), want) ||
		!strings.Contains(string(dr), `"body":{"rating":4}`) || !strings.Contains(string(dr), `"discogs_value":0`) {
		t.Errorf("Probelauf: %s", dr)
	}
	if n := len(e.fake.writeLines()); n != 0 {
		t.Fatalf("Probelauf hat %d Schreibanfragen gesendet", n)
	}
	if n := e.fake.countPath(fmt.Sprintf("/collection/releases/%d", obRID)); n != 1 {
		t.Errorf("Lesen vor dem Schreiben: %d", n)
	}
	// Änderung erneuert den Probelauf
	e.mustSet(id, `{"rating":5}`)
	e.drainOutbox()
	st = e.outboxStatus()
	dr, _ = json.Marshal(st.Entries[0].DryRun)
	if len(st.Entries) != 1 || !strings.Contains(string(dr), `"body":{"rating":5}`) {
		t.Errorf("zusammengefasst und erneuert: %d %s", len(st.Entries), dr)
	}
	// Werte nie im Server-Log
	if strings.Contains(logBuf.String(), "rating") || strings.Contains(logBuf.String(), `{"`) {
		t.Errorf("Werte im Log: %s", logBuf.String())
	}
	// Verwerfen auch im Probelauf: lokaler Wert zurück auf Discogs
	rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.lastID())
	if rec.Code != 200 || e.localRating(id) != 0 || e.states() != "cancelled" {
		t.Fatalf("Verwerfen: %d %s, Wert %d, %s", rec.Code, rec.Body.String(), e.localRating(id), e.states())
	}
}

// on: gesendet wird erst nach „Senden starten“ mit passender Liste.
func TestOutboxOnRequiresConfirmation(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustSet(id, `{"rating":4}`)
	e.drainOutbox()
	if e.posts() != 0 {
		t.Fatal("ohne Bestätigung gesendet")
	}
	if st := e.outboxStatus(); st.Confirmed || st.Entries[0].DryRun == nil {
		t.Fatalf("vor der Bestätigung: %+v", st)
	}
	if rec := e.confirmWith("falsch"); rec.Code != http.StatusConflict {
		t.Fatalf("falsche Liste: %d", rec.Code)
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.posts() != 1 || e.fake.instance(obIID).Rating != 4 || e.states() != "done" {
		t.Fatalf("Senden: %d POST, Discogs %d, %s", e.posts(), e.fake.instance(obIID).Rating, e.states())
	}
	// Bestätigung gilt weiter für neue Einträge derselben epoch
	e.mustSet(id, `{"folder_id":7}`)
	e.drainOutbox()
	if e.fake.instance(obIID).FolderID != 7 {
		t.Fatal("Ordner nicht gesendet")
	}
	// Bestätigung verfällt bei einem Start mit dry-run oder off
	e.app.cfg.DiscogsWriteMode = discogsWriteDryRun
	if err := e.app.recoverOutbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	e.mustSet(id, `{"rating":2}`)
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 4 || e.outboxStatus().Confirmed {
		t.Fatal("nach Start mit dry-run ohne neue Bestätigung gesendet")
	}
	// Bestätigung nur mit on
	e.app.cfg.DiscogsWriteMode = discogsWriteDryRun
	if rec := e.confirmSend(); rec.Code != http.StatusConflict {
		t.Fatalf("Bestätigung im Probelauf: %d", rec.Code)
	}
}

// Zusammenfassen nur bei „wartet“; während des Sendens entsteht ein neuer Eintrag.
func TestOutboxCoalesceOnlyWhilePending(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteDryRun)
	e.mustSet(id, `{"rating":3}`)
	e.mustSet(id, `{"rating":4}`)
	if e.states() != "pending" || e.str(`SELECT value::text FROM discogs_outbox`) != "4" {
		t.Fatalf("zusammenfassen: %s", e.states())
	}
	// Zurück auf den Discogs-Wert: nichts mehr zu senden
	e.mustSet(id, `{"rating":0}`)
	if e.states() != "cancelled" || e.localRating(id) != 0 {
		t.Fatalf("zurück auf Discogs: %s", e.states())
	}
	for _, st := range []string{outboxSending, outboxUnclear} {
		e.mustSet(id, `{"rating":4}`)
		if _, err := e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET state = $1 WHERE id = (SELECT MAX(id) FROM discogs_outbox)`, st); err != nil {
			t.Fatal(err)
		}
		e.mustSet(id, `{"rating":5}`)
		var n int
		_ = e.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM discogs_outbox WHERE state IN ('pending','sending','unclear')`).Scan(&n)
		if n != 2 {
			t.Fatalf("%s: %d laufende Einträge, erwartet 2 (%s)", st, n, e.states())
		}
		// Neuer Eintrag verworfen: lokal gilt wieder der Wert des laufenden
		if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.lastID()); rec.Code != 200 || e.localRating(id) != 4 {
			t.Fatalf("%s verwerfen: %d, Wert %d", st, rec.Code, e.localRating(id))
		}
		// Laufender Eintrag lässt sich nur verwerfen, solange er nicht sendet
		rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.str(`SELECT MAX(id)::text FROM discogs_outbox WHERE state = $1`, st))
		if st == outboxSending && rec.Code != http.StatusConflict {
			t.Fatalf("sendet verwerfen: %d", rec.Code)
		}
		_, _ = e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET state = 'cancelled' WHERE state IN ('sending','unclear')`)
		_, _ = e.pool.Exec(context.Background(), `UPDATE collection_items SET discogs_rating = 0 WHERE id::text = $1`, id)
	}
}

// Eine Änderung während des Sendens geht nicht verloren und gilt nicht als erledigt.
func TestOutboxChangeDuringSendIsNotLost(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustSet(id, `{"rating":4}`)
	e.mustConfirm()
	var once sync.Once
	e.fake.set(func(f *fakeDiscogs) {
		f.beforeReply = func() {
			once.Do(func() {
				if rec := e.setDiscogs(id, `{"rating":5}`); rec.Code != 200 {
					t.Errorf("Ändern während des Sendens: %d", rec.Code)
				}
			})
		}
	})
	if !e.process() {
		t.Fatal("nicht gesendet")
	}
	if e.states() != "done,pending" || e.localRating(id) != 5 {
		t.Fatalf("nach erstem Senden: %s, lokal %d", e.states(), e.localRating(id))
	}
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 5 || e.states() != "done,done" || e.posts() != 2 {
		t.Fatalf("zweite Änderung: Discogs %d, %s, %d POST", e.fake.instance(obIID).Rating, e.states(), e.posts())
	}
	if n := len(e.outboxStatus().Conflicts); n != 0 {
		t.Errorf("eigene Änderung als Konflikt gewertet: %d", n)
	}
}

// Vor jedem Schreiben lesen: aktueller Ordner, nichts senden, wenn der Wert stimmt.
func TestOutboxReadsBeforeWrite(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustConfirm()
	// Bei Discogs inzwischen in Ordner 7 verschoben
	e.fake.set(func(f *fakeDiscogs) { f.instances[0].FolderID = 7 })
	e.mustSet(id, `{"rating":3}`)
	e.drainOutbox()
	if l := e.fake.writeLines(); len(l) != 1 || !strings.Contains(l[0], "/folders/7/releases/") {
		t.Fatalf("Pfad nicht mit aktuellem Ordner: %v", l)
	}
	// Wert stimmt bei Discogs schon: nichts senden
	e.fake.set(func(f *fakeDiscogs) { f.instances[0].Rating = 2 })
	e.mustSet(id, `{"rating":2}`)
	e.drainOutbox()
	if e.posts() != 1 || !strings.HasSuffix(e.states(), "done") {
		t.Fatalf("trotz passendem Wert gesendet: %d POST, %s", e.posts(), e.states())
	}
}

// 404 heißt nicht erledigt: nachlesen, ob das Exemplar fehlt oder umgezogen ist.
func TestOutbox404IsCheckedAgain(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustConfirm()
	// Zwischen Lesen und Schreiben umgezogen: 404, dann neuer Ordner
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "404", 1 })
	e.mustSet(id, `{"rating":4}`)
	e.drainOutbox()
	if e.posts() != 2 || e.fake.instance(obIID).Rating != 4 || e.states() != "done" {
		t.Fatalf("404 einmal: %d POST, %s", e.posts(), e.states())
	}
	// Exemplar wirklich weg: verwerfen und als Konflikt melden, lokal nichts löschen
	// a) anderes Exemplar desselben Release vorhanden, b) keines mehr (Discogs antwortet 404)
	saved := e.fake.instance(obIID)
	for _, missing404 := range []bool{false, true} {
		e.fake.set(func(f *fakeDiscogs) {
			f.readMissing404 = missing404
			if missing404 {
				f.instances = nil
			} else {
				f.instances[0].InstanceID = 99
			}
		})
		e.mustSet(id, fmt.Sprintf(`{"rating":%d}`, map[bool]int{false: 1, true: 2}[missing404]))
		e.drainOutbox()
		if !strings.HasSuffix(e.states(), "cancelled") || e.outboxStatus().Paused != nil {
			t.Fatalf("fehlendes Exemplar (404=%v): %s", missing404, e.states())
		}
		e.fake.set(func(f *fakeDiscogs) { f.instances = []dcInstance{saved} })
	}
	st := e.outboxStatus()
	if len(st.Conflicts) != 2 || st.Conflicts[0].Reason != conflictInstanceGone {
		t.Fatalf("Konflikte: %+v", st.Conflicts)
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE id::text = $1`, id) != 1 {
		t.Fatal("Exemplar lokal gelöscht")
	}
	if e.posts() != 2 {
		t.Errorf("an fehlendes Exemplar gesendet: %d POST", e.posts())
	}
}

// Netzausfall, 5xx und 429 pausieren die ganze Warteschlange, ohne Fehlversuch.
// Unklarer Ausgang: erst nachlesen, nie blind doppelt senden.
func TestOutboxNetworkErrorsPauseAndRecover(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustConfirm()
	e.mustSet(id, `{"rating":4}`)

	// Lesen scheitert dreimal mit 500: Pause, kein Fehler
	for i := 0; i < 3; i++ {
		e.fake.set(func(f *fakeDiscogs) { f.readFault, f.readFaultCount = "500", 1 })
		if e.process() {
			t.Fatal("trotz 500 weitergemacht")
		}
		if e.outboxStatus().Paused == nil {
			t.Fatal("nicht pausiert")
		}
		if e.process() {
			t.Fatal("während der Pause bearbeitet")
		}
		e.resume()
	}
	if e.states() != "pending" || e.count(`SELECT attempts FROM discogs_outbox`) != 0 {
		t.Fatalf("nach 500: %s", e.states())
	}

	// Verbindung bricht ab, bevor Discogs etwas ändert: unklar, nachlesen, erneut senden
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-before", 1 })
	e.process()
	if e.states() != "unclear" || e.outboxStatus().Paused == nil {
		t.Fatalf("Abbruch vorher: %s", e.states())
	}
	e.resume()
	e.drainOutbox()
	if e.posts() != 2 || e.fake.instance(obIID).Rating != 4 || e.states() != "done" {
		t.Fatalf("nach Abbruch vorher: %d POST, %s", e.posts(), e.states())
	}

	// Antwort geht verloren, Änderung ist angekommen: nachlesen, nicht erneut senden
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "drop-after", 1 })
	e.mustSet(id, `{"rating":5}`)
	e.process()
	if !strings.HasSuffix(e.states(), "unclear") {
		t.Fatalf("Antwort verloren: %s", e.states())
	}
	// Neustart mitten im Lauf: sendet wird zu unklar
	_, _ = e.pool.Exec(context.Background(), `UPDATE discogs_outbox SET state = 'sending' WHERE state = 'unclear'`)
	if err := e.app.recoverOutbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.resume()
	e.drainOutbox()
	if e.posts() != 3 || e.fake.instance(obIID).Rating != 5 || e.states() != "done,done" {
		t.Fatalf("Antwort verloren: %d POST (erwartet 3), %s", e.posts(), e.states())
	}

	// 429 und 5xx beim Schreiben: Pause, wartet weiter
	for _, fault := range []string{"429", "503"} {
		e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = fault, 1 })
		e.mustSet(id, `{"rating":1}`)
		e.process()
		if p := e.outboxStatus().Paused; p == nil || strings.HasSuffix(e.states(), "failed") {
			t.Fatalf("%s: %s", fault, e.states())
		}
		e.resume()
		e.drainOutbox()
		if !strings.HasSuffix(e.states(), "done") || e.fake.instance(obIID).Rating != 1 {
			t.Fatalf("%s danach: %s", fault, e.states())
		}
		e.mustSet(id, `{"rating":5}`)
		e.drainOutbox()
	}

	// 401: Pause mit Hinweis auf das Token; neues Token setzt fort
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "401", 1 })
	e.mustSet(id, `{"rating":2}`)
	e.process()
	p := e.outboxStatus().Paused
	if p == nil || p.Reason.Code != "outbox_paused_token" {
		t.Fatalf("401: %+v", p)
	}
	e.app.resumeOutbox(e.uid)
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 2 {
		t.Fatal("nach neuem Token nicht gesendet")
	}

	// Andere Ablehnung (422): Fehler, Erneut versuchen und Verwerfen möglich
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
	e.mustSet(id, `{"rating":3}`)
	e.drainOutbox()
	if !strings.HasSuffix(e.states(), "failed") {
		t.Fatalf("422: %s", e.states())
	}
	if rec := e.call(e.app.handleOutboxRetry, "POST", "/", "", "entry", e.lastID()); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
	e.drainOutbox()
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", e.lastID()); rec.Code != 200 || e.localRating(id) != 2 {
		t.Fatalf("fehlgeschlagen verwerfen: %d, lokal %d", rec.Code, e.localRating(id))
	}
}

// discogsDo wiederholt keine Schreibanfrage (auch nicht bei 429 oder Abbruch).
func TestDiscogsDoNeverRepeatsWrites(t *testing.T) {
	e, _ := setupOutbox(t, discogsWriteOn)
	da := e.app.getDiscogsAuth(context.Background(), e.uid)
	url := fmt.Sprintf("%s/users/%s/collection/folders/1/releases/%d/instances/%d", discogsAPIBase, e.fake.user, obRID, obIID)
	for _, fault := range []string{"429", "drop-after", "drop-before", "500"} {
		e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount, f.writeLog = fault, 1, nil })
		_, _, _ = e.app.discogsRequestJSON(context.Background(), http.MethodPost, url, map[string]int{"rating": 1}, da)
		if n := len(e.fake.writeLines()); n != 1 {
			t.Errorf("%s: %d Schreibanfragen", fault, n)
		}
	}
	e.fake.set(func(f *fakeDiscogs) { f.send429 = 1; f.writeLog = nil })
	before := len(e.fake.requests)
	_, code, _ := e.app.discogsRequestJSON(context.Background(), http.MethodPost, url, map[string]int{"rating": 1}, da)
	if code != 429 || len(e.fake.requests)-before != 1 {
		t.Errorf("429 vor dem Schreiben: Code %d, %d Anfragen", code, len(e.fake.requests)-before)
	}
}

// userLock nur je Eintrag; nie während Pause oder Rate-Limit-Wartezeit.
func TestOutboxLockOnlyPerEntry(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustConfirm()
	e.mustSet(id, `{"rating":4}`)
	lock := e.app.userLock(e.uid)

	// Rate-Limit blockiert: nicht bearbeiten, Sperre frei
	e.app.discogsLimiter.mu.Lock()
	e.app.discogsLimiter.blockedUntil = time.Now().Add(time.Minute)
	e.app.discogsLimiter.mu.Unlock()
	if e.process() || !lock.TryLock() {
		t.Fatal("während Rate-Limit bearbeitet oder Sperre gehalten")
	}
	lock.Unlock()
	e.app.discogsLimiter.mu.Lock()
	e.app.discogsLimiter.blockedUntil = time.Time{}
	e.app.discogsLimiter.mu.Unlock()

	// Abgleich hält die Sperre: Warteschlange wartet, ohne zu blockieren
	lock.Lock()
	if e.process() {
		t.Fatal("trotz Sperre bearbeitet")
	}
	lock.Unlock()
	e.drainOutbox()
	if e.states() != "done" || !lock.TryLock() {
		t.Fatal("Sperre nach dem Eintrag nicht frei")
	}
	lock.Unlock()

	// Planer: wartet kurz auf die Sperre, sonst später nachholen
	oldWait := schedulerLockWait
	defer func() { schedulerLockWait = oldWait }()
	lastRun := func() string {
		return e.str(`SELECT COALESCE(last_run_at::text,'') FROM discogs_sync_state WHERE user_id = $1`, e.uid)
	}
	schedulerLockWait = 100 * time.Millisecond
	lock.Lock()
	before := lastRun()
	e.app.discogsSchedulerTick(context.Background(), time.Now().Add(5*time.Hour))
	if lastRun() != before {
		t.Fatal("Planer lief trotz gehaltener Sperre")
	}
	schedulerLockWait = 3 * time.Second
	go func() { time.Sleep(300 * time.Millisecond); lock.Unlock() }()
	e.app.discogsSchedulerTick(context.Background(), time.Now().Add(5*time.Hour))
	if lastRun() == before {
		t.Fatal("Planer hat nicht nachgeholt")
	}
}

// Direkt vor dem Senden werden epoch, Status und Bestätigung geprüft.
func TestOutboxClaimRechecks(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustConfirm()
	e.mustSet(id, `{"rating":4}`)
	load := func() outboxEntry {
		var en outboxEntry
		if err := e.pool.QueryRow(context.Background(), `SELECT id, item_id::text, kind, value, base, epoch, updated_at FROM discogs_outbox ORDER BY id DESC LIMIT 1`).
			Scan(&en.ID, &en.ItemID, &en.Kind, &en.Value, &en.Base, &en.Epoch, &en.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		return en
	}
	en := load()
	ctx := context.Background()
	// Wert inzwischen geändert
	e.mustSet(id, `{"rating":5}`)
	if ok, _ := e.app.claimOutbox(ctx, e.uid, en, dryRunInfo{}, nil); ok {
		t.Error("geänderter Wert beansprucht")
	}
	en = load()
	// Neue epoch
	_, _ = e.pool.Exec(ctx, `UPDATE users SET discogs_write_epoch = discogs_write_epoch + 1 WHERE id = $1`, e.uid)
	if ok, _ := e.app.claimOutbox(ctx, e.uid, en, dryRunInfo{}, nil); ok {
		t.Error("alte epoch beansprucht")
	}
	_, _ = e.pool.Exec(ctx, `UPDATE users SET discogs_write_epoch = discogs_write_epoch - 1 WHERE id = $1`, e.uid)
	// Bestätigung weg
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_sync_state SET send_confirmed_epoch = NULL WHERE user_id = $1`, e.uid)
	if ok, _ := e.app.claimOutbox(ctx, e.uid, en, dryRunInfo{}, nil); ok {
		t.Error("ohne Bestätigung beansprucht")
	}
	// Verworfen
	e.mustConfirm()
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled'`)
	if ok, _ := e.app.claimOutbox(ctx, e.uid, en, dryRunInfo{}, nil); ok {
		t.Error("verworfenen Eintrag beansprucht")
	}
	if e.posts() != 0 {
		t.Fatalf("%d POST", e.posts())
	}
}

// Konflikt: lokal gewinnt, beide Werte protokolliert, „Wert von Discogs übernehmen“.
func TestOutboxConflictLocalWins(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustConfirm()
	e.fake.set(func(f *fakeDiscogs) { f.instances[0].Rating = 3 }) // bei Discogs geändert
	e.mustSet(id, `{"rating":4}`)
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 4 {
		t.Fatal("lokale Änderung hat nicht gewonnen")
	}
	st := e.outboxStatus()
	if len(st.Conflicts) != 1 {
		t.Fatalf("Konflikte: %+v", st.Conflicts)
	}
	c := st.Conflicts[0]
	if c.Reason != conflictBothChanged || fmt.Sprint(c.LocalValue) != "4" || fmt.Sprint(c.DiscogsValue) != "3" || fmt.Sprint(c.BaseValue) != "0" {
		t.Fatalf("Konflikt: %+v", c)
	}
	rec := e.call(e.app.handleConflictTakeDiscogs, "POST", "/", "", "conflict", fmt.Sprint(c.ID))
	if rec.Code != 200 || e.localRating(id) != 3 {
		t.Fatalf("Wert von Discogs übernehmen: %d, lokal %d", rec.Code, e.localRating(id))
	}
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 3 || len(e.outboxStatus().Conflicts) != 0 {
		t.Fatal("übernommener Wert nicht gesendet oder Konflikt noch offen")
	}
	// Fremdes Konto, unbekannte ID
	if rec := e.call(e.app.handleConflictDismiss, "POST", "/", "", "conflict", "999999"); rec.Code != 404 {
		t.Errorf("unbekannter Konflikt: %d", rec.Code)
	}
}

// Abgleich: Felder mit offenem Eintrag bleiben; verschwundenes Exemplar verwirft die Einträge.
func TestSyncKeepsOpenFieldsAndCancelsGone(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteDryRun)
	e.mustSet(id, `{"rating":4}`)
	e.fake.set(func(f *fakeDiscogs) { f.instances[0].Basic.Title = "Neuer Titel" })
	j := e.autoRun()
	if j.Plan == nil || j.Plan.WriteHeld != 1 {
		t.Fatalf("zurückgehalten: %+v", j.Plan)
	}
	if e.localRating(id) != 4 || e.str(`SELECT title FROM collection_items WHERE id::text = $1`, id) != "Neuer Titel" {
		t.Fatal("Abgleich hat lokale Änderung überschrieben oder andere Felder nicht übernommen")
	}
	if n := e.count(`SELECT COUNT(*) FROM discogs_outbox`); n != 1 {
		t.Fatalf("Abgleich hat Einträge erzeugt: %d", n)
	}
	// Neu einlesen ist gesperrt, solange etwas wartet
	if rec := e.call(e.app.handleSyncPreview, "POST", "/", `{"mode":"reimport"}`); rec.Code != http.StatusConflict {
		t.Fatalf("Neu einlesen: %d", rec.Code)
	}
	// Exemplar bei Discogs verschwunden
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = nil
		f.instances = append(f.instances, fakeInstance(12, 1200, "X", "Y", day(2021, 1, 1), "", "", ""))
	})
	e.autoRun()
	if e.states() != "cancelled" {
		t.Fatalf("Einträge des verschwundenen Exemplars: %s", e.states())
	}
	if c := e.outboxStatus().Conflicts; len(c) != 1 || c[0].Reason != conflictInstanceGone {
		t.Fatalf("Konflikt: %+v", c)
	}
	if len(e.fake.writeLines()) != 0 {
		t.Fatal("Schreibanfrage")
	}
}

// „Alles verwerfen“ leert die Warteschlange und sendet nie etwas, auch mit on.
// Einträge von vorher werden auch nach Neustart und Wiederherstellung nie gesendet.
func TestOutboxRebuildAndRestoreNeverSend(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	ctx := context.Background()
	oldBackup, err := buildBackup(ctx, e.pool, e.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e.mustSet(id, `{"rating":4}`)
	e.mustSet(id, `{"folder_id":7}`)
	e.mustConfirm()
	// Ein Eintrag hängt in „sendet“ (Neustart mitten im Lauf)
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'sending' WHERE kind = 'folder'`)
	epoch := e.count(`SELECT discogs_write_epoch FROM users WHERE id = $1`, e.uid)

	j := e.preview(syncModeDiscard)
	if rec := e.apply(j, false, "VERWERFEN"); rec.Code != 200 {
		t.Fatalf("Verwerfen: %d %s", rec.Code, rec.Body.String())
	}
	if len(e.fake.writeLines()) != 0 {
		t.Fatal("Verwerfen hat etwas gesendet")
	}
	if e.states() != "cancelled,cancelled" || e.count(`SELECT discogs_write_epoch FROM users WHERE id = $1`, e.uid) != epoch+1 {
		t.Fatalf("Warteschlange nach Verwerfen: %s", e.states())
	}
	if e.outboxStatus().Confirmed {
		t.Fatal("Bestätigung gilt nach dem Neuaufbau weiter")
	}
	// Neustart: nichts lebt wieder auf
	if err := e.app.recoverOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	e.app.outboxTickOnce(ctx)
	if len(e.fake.writeLines()) != 0 || e.states() != "cancelled,cancelled" {
		t.Fatalf("nach Neustart: %s", e.states())
	}
	// Selbst wenn alte Einträge wieder auf „wartet“ stünden: sie gehören zur
	// alten epoch und werden nie gesendet, auch nach neuer Bestätigung.
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'pending'`)
	e.mustConfirm()
	e.app.outboxTickOnce(ctx)
	if len(e.fake.writeLines()) != 0 {
		t.Fatal("Einträge der alten epoch gesendet")
	}
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled'`)

	// Neuer Eintrag in der neuen epoch, dann Wiederherstellung der älteren Sicherung
	newID := e.str(`SELECT id::text FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2`, e.uid, obIID)
	e.mustSet(newID, `{"rating":2}`)
	data, _ := marshalBackup(oldBackup)
	pb, err := parseBackup(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.restoreBackup(ctx, e.uid, pb); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(e.states(), "pending") {
		t.Fatalf("nach Wiederherstellung: %s", e.states())
	}
	e.mustConfirm()
	_ = e.app.recoverOutbox(ctx)
	e.app.outboxTickOnce(ctx)
	if n := len(e.fake.writeLines()); n != 0 {
		t.Fatalf("%d Schreibanfragen nach Wiederherstellung", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE state <> 'cancelled'`); n != 0 {
		t.Fatalf("Wiederherstellung hat Einträge erzeugt: %d", n)
	}
}

// Mehrfachbearbeitung: nur verknüpfte Exemplare, alles in einer Transaktion.
func TestBulkDiscogsValues(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteDryRun)
	local := e.addLocal(localOpts{title: "Nur hier"})
	body := fmt.Sprintf(`{"item_ids":["%s","%s"],"discogs_folder_id":7}`, id, local)
	rec := e.call(e.app.handleBulkUpdateItems, "POST", "/", body)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"discogs_queued":1`) || !strings.Contains(rec.Body.String(), `"discogs_skipped":1`) {
		t.Fatalf("Mehrfach: %d %s", rec.Code, rec.Body.String())
	}
	if e.count(`SELECT COALESCE(discogs_folder_id,0) FROM collection_items WHERE id::text = $1`, id) != 7 {
		t.Fatal("Ordner nicht gesetzt")
	}
	e.app.cfg.DiscogsWriteMode = discogsWriteOff
	if rec := e.call(e.app.handleBulkUpdateItems, "POST", "/", fmt.Sprintf(`{"item_ids":["%s"],"discogs_rating":2}`, id)); rec.Code != http.StatusConflict {
		t.Fatalf("Mehrfach bei off: %d", rec.Code)
	}
}

// Eingaben prüfen.
func TestSetItemDiscogsValidation(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteDryRun)
	local := e.addLocal(localOpts{title: "Nur hier"})
	cases := []struct {
		id, body string
		code     int
	}{
		{id, `{"rating":6}`, 400},
		{id, `{"rating":-1}`, 400},
		{id, `{"folder_id":0}`, 400},
		{id, `{"folder_id":4242}`, 400},
		{id, `{}`, 400},
		{local, `{"rating":3}`, 409},
		{newUUID(), `{"rating":3}`, 404},
	}
	for _, c := range cases {
		if rec := e.setDiscogs(c.id, c.body); rec.Code != c.code {
			t.Errorf("%s: %d, erwartet %d (%s)", c.body, rec.Code, c.code, rec.Body.String())
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM discogs_outbox`); n != 0 {
		t.Fatalf("%d Einträge aus ungültigen Eingaben", n)
	}
	// Status je Platte
	e.mustSet(id, `{"rating":3}`)
	rec := e.call(e.app.handleOutboxItems, "GET", "/", "")
	if !strings.Contains(rec.Body.String(), fmt.Sprintf(`"%s":"pending"`, id)) {
		t.Fatalf("Status je Platte: %s", rec.Body.String())
	}
}

// Alter Eintrag scheitert, neuerer ist durch: der alte wird verworfen und nie
// erneut gesendet; Verwerfen ändert den lokalen Wert nicht.
func TestOutboxFailedOldEntryNeverOverridesNewer(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustConfirm()
	ctx := context.Background()
	// Bewertung 1 wird gesendet, währenddessen Bewertung 5 gesetzt
	e.mustSet(id, `{"rating":1}`)
	first := e.lastID()
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'sending' WHERE id = $1`, first)
	e.mustSet(id, `{"rating":5}`)
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'unclear' WHERE id = $1`, first)
	// Discogs lehnt die 1 ab, die 5 geht durch
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 5 || e.localRating(id) != 5 {
		t.Fatalf("Discogs %d, App %d", e.fake.instance(obIID).Rating, e.localRating(id))
	}
	if e.states() != "cancelled,done" || e.str(`SELECT last_error_msg->>'code' FROM discogs_outbox WHERE id = $1`, first) != "outbox_superseded" {
		t.Fatalf("alter Eintrag: %s", e.states())
	}
	// Erneut versuchen ist für überholte Einträge gesperrt, auch wenn er als Fehler stünde
	_, _ = e.pool.Exec(ctx, `UPDATE discogs_outbox SET state = 'failed' WHERE id = $1`, first)
	if rec := e.call(e.app.handleOutboxRetry, "POST", "/", "", "entry", first); rec.Code != http.StatusConflict {
		t.Fatalf("Erneut versuchen: %d %s", rec.Code, rec.Body.String())
	}
	// Verwerfen: neuerer Eintrag ist erledigt, lokaler Wert bleibt 5
	if rec := e.call(e.app.handleOutboxCancel, "POST", "/", "", "entry", first); rec.Code != 200 || e.localRating(id) != 5 {
		t.Fatalf("Verwerfen: %d, lokal %d", rec.Code, e.localRating(id))
	}
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 5 || e.posts() != 2 {
		t.Fatalf("Discogs %d, %d POST", e.fake.instance(obIID).Rating, e.posts())
	}
	// Ohne neueren Eintrag bleibt ein abgelehnter Eintrag ein Fehler
	e.fake.set(func(f *fakeDiscogs) { f.writeFault, f.writeFaultCount = "422", 1 })
	e.mustSet(id, `{"rating":2}`)
	e.drainOutbox()
	if !strings.HasSuffix(e.states(), "failed") {
		t.Fatalf("einzelner Fehler: %s", e.states())
	}
}

// Fingerabdruck aus ID und Wert: geänderter Wert nach der Anzeige verlangt neue Bestätigung.
func TestOutboxConfirmFingerprint(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustSet(id, `{"rating":3}`)
	shown := e.outboxStatus().FP
	e.mustSet(id, `{"rating":4}`) // gleiche ID, anderer Wert
	if rec := e.confirmWith(shown); rec.Code != http.StatusConflict {
		t.Fatalf("geänderter Wert bestätigt: %d", rec.Code)
	}
	if e.outboxStatus().Confirmed {
		t.Fatal("bestätigt")
	}
	e.mustConfirm()
	e.drainOutbox()
	if e.fake.instance(obIID).Rating != 4 {
		t.Fatal("nicht gesendet")
	}
}

// 445 Exemplare per Mehrfachbearbeitung: Liste vollständig, Zähler stimmen,
// „Senden starten“ möglich, alles gesendet.
func TestOutboxBulk445AndConfirm(t *testing.T) {
	e := setupSync(t)
	var ins []dcInstance
	for i := 1; i <= 445; i++ {
		ins = append(ins, fakeInstance(int64(5000+i), int64(70000+i), "Band", fmt.Sprintf("Platte %d", i), day(2020, 1, 1), "", "", ""))
	}
	e.fake.set(func(f *fakeDiscogs) { f.instances = ins; f.noRateHeaders = true })
	e.app.discogsLimiter.max = 1 << 20
	e.mustApply(e.preview(syncModeSync))
	if e.linked() != 445 {
		t.Fatalf("verknüpft: %d", e.linked())
	}
	e.app.cfg.DiscogsWriteMode = discogsWriteOn
	rows, _ := e.pool.Query(context.Background(), `SELECT id::text FROM collection_items WHERE user_id = $1`, e.uid)
	ids, _ := collectStrings(rows)
	b, _ := json.Marshal(map[string]any{"item_ids": ids, "discogs_rating": 3})
	if rec := e.call(e.app.handleBulkUpdateItems, "POST", "/", string(b)); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"discogs_queued":445`) {
		t.Fatalf("Mehrfach: %d %s", rec.Code, rec.Body.String())
	}
	st := e.outboxStatus()
	if st.Counts["pending"] != 445 || len(st.Entries) != 445 {
		t.Fatalf("Zähler %v, Einträge %d", st.Counts, len(st.Entries))
	}
	e.mustConfirm()
	for i := 0; i < 5; i++ {
		e.app.outboxTickOnce(context.Background())
	}
	if e.posts() != 445 || e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE state = 'done'`) != 445 {
		t.Fatalf("%d POST, %s", e.posts(), e.str(`SELECT string_agg(DISTINCT state, ',') FROM discogs_outbox`))
	}
	if st := e.outboxStatus(); st.Counts["pending"] != 0 || st.Counts["done"] != 445 {
		t.Fatalf("Zähler danach: %v", st.Counts)
	}
}

// Erledigte und ausgeblendete Konflikte sowie alte Einträge nach 30 Tagen löschen.
func TestOutboxCleanup(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteDryRun)
	ctx := context.Background()
	old := time.Now().Add(-31 * 24 * time.Hour)
	for _, resolved := range []any{nil, old, time.Now()} {
		_, _ = e.pool.Exec(ctx, `INSERT INTO discogs_conflicts (user_id, item_id, kind, reason, resolved_at) VALUES ($1, $2, 'rating', 'both_changed', $3)`, e.uid, id, resolved)
	}
	_, _ = e.pool.Exec(ctx, `INSERT INTO discogs_outbox (user_id, item_id, kind, instance_id, release_id, value, state, epoch, updated_at)
		VALUES ($1, $2, 'rating', 1, 1, '1', 'done', 1, $3), ($1, $2, 'rating', 1, 1, '1', 'pending', 1, $3)`, e.uid, id, old)
	if err := e.app.cleanupOutbox(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT COUNT(*) FROM discogs_conflicts`); n != 2 {
		t.Errorf("Konflikte: %d, erwartet 2 (offen und frisch erledigt)", n)
	}
	if e.states() != "pending" {
		t.Errorf("Einträge: %s", e.states())
	}
}
