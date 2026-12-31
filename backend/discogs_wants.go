package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Wantlist zu Discogs schreiben (Phase 3e). Dieselbe Warteschlange wie für
// die Sammlung (epoch, Schreibmodi, „Senden starten“, Nachlesen, Pausen):
//
//   - want_add:    PUT    /users/{u}/wants/{r}
//   - want_remove: DELETE /users/{u}/wants/{r}
//   - want_notes:  POST   /users/{u}/wants/{r} mit {"notes": …}
//   - want_rating: POST   /users/{u}/wants/{r} mit {"rating": …}
//
// notes und rating gehen als JSON-Body, wie bei den Feldern der Sammlung und
// wie im verbreiteten Client python3-discogs-client. Die offizielle
// Dokumentation sagt nicht ausdrücklich, ob sie in den Body oder in die
// Adresse gehören; der Probelauf zeigt die genaue Anfrage.
//
// Nur Notizen und Bewertung von Discogs gehen hinaus. Eigene Felder der
// Wantlist (Preisgrenze, Priorität, Gruppen, eigene Notizen) bleiben lokal.

const (
	outboxKindWantAdd    = "want_add"
	outboxKindWantRemove = "want_remove"
	outboxKindWantNotes  = "want_notes"
	outboxKindWantRating = "want_rating"
)

var (
	errWantNotFound     = errCode("wantlist_not_found", "Wantlist-Eintrag nicht gefunden")
	errWantNotOnDiscogs = errCode("want_not_on_discogs", "Dieser Eintrag steht (noch) nicht auf der Discogs-Wantlist. Notizen und Bewertung von Discogs lassen sich erst danach ändern.")
	errWantAddBusy      = errCode("want_add_in_progress", "Dieser Eintrag wird gerade zu Discogs hinzugefügt. Bitte warten, bis der Ausgang feststeht.")
	errTrashWantExists  = errCode("trash_want_exists", "Dieses Release steht schon auf der Wantlist. Es wird kein zweiter Eintrag angelegt.")
)

// wantColumn: lokale Spalte für Notizen und Bewertung von Discogs.
func wantColumn(kind string) (col, cast string) {
	if kind == outboxKindWantRating {
		return "discogs_rating", "int"
	}
	return "discogs_notes", "text"
}

// enqueueWantChange: Notizen oder Bewertung von Discogs eines Wantlist-Eintrags
// ändern. Lokal speichern und in derselben Transaktion einreihen; Regeln zum
// Zusammenfassen wie bei der Sammlung (mergeOutboxChange).
func enqueueWantChange(ctx context.Context, tx pgx.Tx, uid, wantID, kind string, value any) (bool, error) {
	var epoch int64
	if err := tx.QueryRow(ctx, `SELECT discogs_write_epoch FROM users WHERE id = $1 FOR SHARE`, uid).Scan(&epoch); err != nil {
		return false, err
	}
	col, cast := wantColumn(kind)
	var rel *int64
	var synced bool
	var cur []byte
	var label string
	err := tx.QueryRow(ctx, `SELECT discogs_release_id, discogs_synced_at IS NOT NULL, to_jsonb(COALESCE(`+col+`, `+map[string]string{"int": "0", "text": "''"}[cast]+`)),
		artist || ' – ' || title FROM wantlist_items WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, wantID, uid).Scan(&rel, &synced, &cur, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, errWantNotFound
	}
	if err != nil {
		return false, err
	}
	if rel == nil || *rel <= 0 || !synced {
		return false, errWantNotOnDiscogs
	}
	if kind == outboxKindWantNotes {
		s, _ := value.(string)
		value = normalizeNotes(s)
		var c string
		_ = json.Unmarshal(cur, &c)
		cur, _ = json.Marshal(normalizeNotes(c))
	}
	newV := canonAny(value)
	setLocal := func() error {
		_, err := tx.Exec(ctx, `UPDATE wantlist_items SET `+col+` = ($1::jsonb #>> '{}')::`+cast+`, updated_at = NOW()
			WHERE id::text = $2 AND user_id = $3`, newV, wantID, uid)
		return err
	}
	insert := func(base []byte) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO discogs_outbox (user_id, want_id, kind, instance_id, release_id, label, value, base, epoch)
			VALUES ($1, $2::uuid, $3, 0, $4, $5, $6::jsonb, $7::jsonb, $8)`,
			uid, wantID, kind, *rel, label, newV, nullableJSON(base), epoch)
		return err
	}
	return mergeOutboxChange(ctx, tx, uid, "want_id", wantID, kind, epoch, cur, newV, setLocal, insert)
}

// revertWantValue: Verwerfen eines Eintrags für Notizen oder Bewertung setzt
// den lokalen Wert zurück, aber nur, wenn es keinen neueren Eintrag gibt.
func revertWantValue(ctx context.Context, tx pgx.Tx, uid, wantID, kind string, epoch, id int64, base []byte) error {
	if newerOutboxEntry(ctx, tx, uid, "want_id", wantID, kind, epoch, id) {
		return nil
	}
	revert := base
	var earlier []byte
	if err := tx.QueryRow(ctx, `SELECT value FROM discogs_outbox WHERE user_id = $1 AND want_id::text = $2 AND kind = $3 AND epoch = $4
		AND id < $5 AND (state = 'pending' OR state IN `+outboxRunningStates+`) ORDER BY id DESC LIMIT 1`, uid, wantID, kind, epoch, id).Scan(&earlier); err == nil {
		revert = earlier
	}
	col, cast := wantColumn(kind)
	_, err := tx.Exec(ctx, `UPDATE wantlist_items SET `+col+` = ($1::jsonb #>> '{}')::`+cast+`, updated_at = NOW()
		WHERE id::text = $2 AND user_id = $3`, nullableJSON(revert), wantID, uid)
	return err
}

// enqueueWantAdd: Eintrag zur Discogs-Wantlist hinzufügen.
func enqueueWantAdd(ctx context.Context, tx pgx.Tx, uid, wantID string, releaseID int64, label string) error {
	var epoch int64
	if err := tx.QueryRow(ctx, `SELECT discogs_write_epoch FROM users WHERE id = $1 FOR SHARE`, uid).Scan(&epoch); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO discogs_outbox (user_id, want_id, kind, instance_id, release_id, label, value, epoch)
		VALUES ($1, $2::uuid, 'want_add', 0, $3, $4, 'true'::jsonb, $5)`, uid, wantID, releaseID, label, epoch)
	return err
}

// lockWantEntries sperrt die offenen Einträge eines Wantlist-Eintrags.
// running: einer wird gerade gesendet oder nachgelesen (dann erst den Ausgang
// klären). Ein Hinzufügen mit unklarem Ausgang zählt ebenfalls als laufend.
func lockWantEntries(ctx context.Context, tx pgx.Tx, uid, wantID string) (running bool, err error) {
	rows, err := tx.Query(ctx, `SELECT o.state FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.want_id::text = $2 AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates+`
		FOR UPDATE OF o`, uid, wantID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			return false, err
		}
		if st == outboxSending || st == outboxUnclear || st == outboxVerifying {
			running = true
		}
	}
	return running, rows.Err()
}

// cancelWantEntries verwirft wartende und fehlgeschlagene Einträge eines
// Wantlist-Eintrags (vorher mit lockWantEntries prüfen).
func cancelWantEntries(ctx context.Context, tx pgx.Tx, uid, wantID string, m msg) error {
	_, err := tx.Exec(ctx, `UPDATE discogs_outbox o SET state = 'cancelled', last_error_msg = $3::jsonb, updated_at = NOW()
		FROM users u WHERE u.id = o.user_id AND o.user_id = $1 AND o.want_id::text = $2 AND o.epoch = u.discogs_write_epoch
			AND o.state IN ('pending','failed')`, uid, wantID, m.jsonOrNull())
	return err
}

// enqueueWantRemove: Eintrag von der Discogs-Wantlist entfernen. dependsOn:
// erst senden, wenn dieser Eintrag (Hinzufügen zur Sammlung) erledigt ist.
// Offene Änderungen am Eintrag werden verworfen; läuft gerade ein Versand,
// wird abgelehnt.
func enqueueWantRemove(ctx context.Context, tx pgx.Tx, uid, wantID string, releaseID int64, label string, dependsOn *int64) error {
	var epoch int64
	if err := tx.QueryRow(ctx, `SELECT discogs_write_epoch FROM users WHERE id = $1 FOR SHARE`, uid).Scan(&epoch); err != nil {
		return err
	}
	running, err := lockWantEntries(ctx, tx, uid, wantID)
	if err != nil {
		return err
	}
	if running {
		return errOutboxBusy
	}
	if err := cancelWantEntries(ctx, tx, uid, wantID, newMsg("outbox_want_removed", "Eintrag wird von der Discogs-Wantlist entfernt")); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO discogs_outbox (user_id, want_id, kind, instance_id, release_id, label, value, epoch, depends_on)
		VALUES ($1, $2::uuid, 'want_remove', 0, $3, $4, 'true'::jsonb, $5, $6)`, uid, wantID, releaseID, label, epoch, dependsOn)
	return err
}

// loadWantRemovesInFlight: Release-IDs mit offenem Entfernen von der
// Wantlist. Der Abgleich legt sie lokal nicht wieder an, solange es aussteht
// (auch nicht während „In die Sammlung übernehmen“ auf das Hinzufügen wartet).
func loadWantRemovesInFlight(ctx context.Context, db dbConn, uid string) (map[int64]bool, error) {
	rows, err := db.Query(ctx, `SELECT o.release_id FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.kind = 'want_remove' AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var rid int64
		if err := rows.Scan(&rid); err != nil {
			return nil, err
		}
		out[rid] = true
	}
	return out, rows.Err()
}

// loadWantOpenWrites: je Wantlist-Eintrag die Felder (Notizen, Bewertung) mit
// offenem Eintrag. Der Abgleich überschreibt sie nicht.
func loadWantOpenWrites(ctx context.Context, db dbConn, uid string) (map[string]map[string]bool, error) {
	rows, err := db.Query(ctx, `SELECT o.want_id::text, o.kind FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.want_id IS NOT NULL AND o.kind IN ('want_notes','want_rating')
			AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]bool{}
		}
		out[id][kind] = true
	}
	return out, rows.Err()
}

// restoreWantRemoveState: Wantlist-Eintrag aus dem Papierkorb holen. War das
// Entfernen bei Discogs eingereiht und noch nicht gesendet, wird es verworfen
// und der Eintrag bleibt mit Discogs verknüpft (keepLink). Läuft es gerade,
// wird abgelehnt.
func restoreWantRemoveState(ctx context.Context, tx pgx.Tx, uid string, releaseID int64) (keepLink bool, err error) {
	rows, err := tx.Query(ctx, `SELECT o.state FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.kind = 'want_remove' AND o.release_id = $2 AND o.epoch = u.discogs_write_epoch
			AND o.state IN `+outboxOpenStates+` FOR UPDATE OF o`, uid, releaseID)
	if err != nil {
		return false, err
	}
	var states []string
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			rows.Close()
			return false, err
		}
		states = append(states, st)
	}
	rows.Close()
	if len(states) == 0 {
		return false, nil
	}
	for _, st := range states {
		if st != outboxPending && st != outboxFailed {
			return false, errOutboxBusy
		}
	}
	_, err = tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $3::jsonb, updated_at = NOW()
		WHERE user_id = $1 AND kind = 'want_remove' AND release_id = $2 AND state IN ('pending','failed')`,
		uid, releaseID, newMsg("outbox_restored", "aus dem Papierkorb geholt, nicht gelöscht").jsonOrNull())
	return err == nil, err
}

// --- Hintergrundprozess ---

// readOutboxWants liest die ganze Wantlist bei Discogs (alle Seiten).
func (a *App) readOutboxWants(ctx context.Context, uid string, da discogsAuth) ([]dcWant, bool) {
	var out []dcWant
	for page := 1; page <= 100; page++ {
		endpoint := fmt.Sprintf("%s/users/%s/wants?per_page=100&page=%d", discogsAPIBase, url.PathEscape(da.DiscogsUser), page)
		body, code, ok := a.outboxGet(ctx, uid, da, endpoint)
		if !ok {
			return nil, false
		}
		if code == http.StatusNotFound {
			return out, true
		}
		var p struct {
			Pagination dcPagination `json:"pagination"`
			Wants      []dcWant     `json:"wants"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			a.outboxRT().pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_server", "Antwort von Discogs nicht lesbar, Warteschlange pausiert", "status", code))
			return nil, false
		}
		for _, w := range p.Wants {
			if w.Basic.ID == 0 {
				w.Basic.ID = w.ID
			}
			out = append(out, w)
		}
		if page >= p.Pagination.Pages {
			break
		}
	}
	return out, true
}

func findWant(list []dcWant, releaseID int64) *dcWant {
	for i := range list {
		if list[i].Basic.ID == releaseID {
			return &list[i]
		}
	}
	return nil
}

// wantSatisfied: Stimmt der Stand bei Discogs schon mit dem Eintrag überein?
// cur: gelesener Wert für die Anzeige.
func wantSatisfied(e outboxEntry, w *dcWant) (ok bool, cur any) {
	switch e.Kind {
	case outboxKindWantAdd:
		return w != nil, w != nil
	case outboxKindWantRemove:
		return w == nil, w != nil
	case outboxKindWantNotes:
		if w == nil {
			return false, nil
		}
		var v string
		_ = json.Unmarshal(e.Value, &v)
		n := normalizeNotes(w.Notes)
		return n == v, n
	case outboxKindWantRating:
		if w == nil {
			return false, nil
		}
		return w.Rating == jsonInt(e.Value), w.Rating
	}
	return false, nil
}

// wantRequest: Methode, Pfad und Inhalt der Schreibanfrage. Notizen und
// Bewertung gehen immer zusammen: Laut Doku ist rating sonst 0, ein POST nur
// mit notes könnte die Bewertung löschen. Das jeweils andere Feld trägt den
// gerade gelesenen Stand von Discogs (w).
func wantRequest(user string, e outboxEntry, w *dcWant) (string, string, map[string]any) {
	path := fmt.Sprintf("/users/%s/wants/%d", url.PathEscape(user), e.ReleaseID)
	switch e.Kind {
	case outboxKindWantAdd:
		return http.MethodPut, path, nil
	case outboxKindWantRemove:
		return http.MethodDelete, path, nil
	}
	var notes string
	var rating int
	if w != nil {
		notes, rating = w.Notes, w.Rating
	}
	if e.Kind == outboxKindWantNotes {
		_ = json.Unmarshal(e.Value, &notes)
	} else {
		rating = jsonInt(e.Value)
	}
	return http.MethodPost, path, map[string]any{"notes": notes, "rating": rating}
}

// wantOtherFieldOK: Nach dem Senden muss das jeweils andere Feld unverändert
// sein (wie mitgesendet) oder dem Wert eines späteren eigenen Eintrags
// entsprechen. Sonst hat Discogs es mitgeändert.
func (a *App) wantOtherFieldOK(ctx context.Context, uid string, e outboxEntry, w *dcWant) bool {
	if w == nil || (e.Kind != outboxKindWantNotes && e.Kind != outboxKindWantRating) {
		return true
	}
	var sent []byte
	if err := a.db.QueryRow(ctx, `SELECT dry_run->'body' FROM discogs_outbox WHERE id = $1`, e.ID).Scan(&sent); err != nil || sent == nil {
		return true
	}
	var body struct {
		Notes  string `json:"notes"`
		Rating int    `json:"rating"`
	}
	_ = json.Unmarshal(sent, &body)
	other, cur, want := outboxKindWantRating, any(w.Rating), any(body.Rating)
	if e.Kind == outboxKindWantRating {
		other, cur, want = outboxKindWantNotes, any(normalizeNotes(w.Notes)), any(normalizeNotes(body.Notes))
	}
	if cur == want {
		return true
	}
	var n int
	_ = a.db.QueryRow(ctx, `SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1 AND want_id::text = $2 AND kind = $3 AND epoch = $4
		AND id > $5 AND state <> 'cancelled' AND value = $6::jsonb`, uid, e.WantID, other, e.Epoch, e.ID, canonAny(cur)).Scan(&n)
	return n > 0
}

// processWantOnce bearbeitet einen Eintrag der Wantlist: vorher lesen, nichts
// senden, wenn der Stand schon stimmt, nach dem Senden nachlesen.
func (a *App) processWantOnce(ctx, sctx context.Context, uid string, da discogsAuth, e outboxEntry, sending bool) bool {
	rt := a.outboxRT()
	afterAdd := false
	if e.DependsOn != nil {
		var dep string
		err := a.db.QueryRow(ctx, `SELECT state FROM discogs_outbox WHERE id = $1 AND user_id = $2`, *e.DependsOn, uid).Scan(&dep)
		switch {
		case errors.Is(err, pgx.ErrNoRows) || dep == outboxCancelled:
			// Hinzufügen zur Sammlung nicht erfolgt: Eintrag bleibt bei Discogs.
			return a.keepWantAfterFailedAdd(ctx, uid, e)
		case err != nil:
			return false
		case dep != outboxDone:
			if sending {
				return false
			}
			afterAdd = true // Probelauf: zeigen, was danach gesendet würde
		}
	}
	if e.WantID == "" && e.Kind != outboxKindWantRemove {
		a.finishOutbox(ctx, e.ID, outboxCancelled, newMsg("outbox_want_gone", "Wantlist-Eintrag ist lokal nicht mehr vorhanden"))
		return true
	}
	field := e.Kind == outboxKindWantNotes || e.Kind == outboxKindWantRating
	for redirects := 0; ; redirects++ {
		if redirects > 0 && a.limiter().busyFor() > 0 {
			return true // Tempolimit belegt: Sperre freigeben, im nächsten Durchgang nachlesen
		}
		wants, ok := a.readOutboxWants(sctx, uid, da)
		if !ok {
			return false
		}
		w := findWant(wants, e.ReleaseID)
		satisfied, cur := wantSatisfied(e, w)
		if e.State == outboxVerifying {
			if field && w == nil {
				a.outboxGone(ctx, uid, e)
				return true
			}
			if satisfied && !a.wantOtherFieldOK(ctx, uid, e, w) {
				a.failOutbox(ctx, uid, e, newMsg("outbox_want_other_changed", "Discogs hat das andere Feld (Notizen oder Bewertung) mitgeändert"))
				return true
			}
			a.verifyStep(ctx, uid, e, satisfied, func() { a.alignWant(ctx, uid, e, w) })
			return true
		}
		info := dryRunInfo{DiscogsValue: cur, AfterAdd: afterAdd}
		if field && w == nil {
			if !sending {
				a.storeDryRun(ctx, e, dryRunInfo{Outcome: "gone"})
				return true
			}
			a.outboxGone(ctx, uid, e)
			return true
		}
		if satisfied {
			info.Outcome = "nothing"
			if !sending {
				a.storeDryRun(ctx, e, info)
				return true
			}
			a.finishOutbox(ctx, e.ID, outboxDone, newMsg("outbox_already_set", "Wert stimmte bei Discogs schon"))
			a.alignWant(ctx, uid, e, w)
			rt.resume(uid)
			return true
		}
		var curJSON []byte
		if field {
			curJSON, _ = json.Marshal(cur)
			info.Conflict = a.isOutboxConflict(ctx, uid, e, curJSON)
		}
		info.Outcome = "send"
		info.Method, info.Path, info.Body = wantRequest(da.DiscogsUser, e, w)
		if !sending {
			a.storeDryRun(ctx, e, info)
			return true
		}
		// Direkt vor dem Senden: epoch, Modus und Status nochmals prüfen.
		if a.cfg.DiscogsWriteMode != discogsWriteOn {
			return false
		}
		claimed, err := a.claimOutbox(ctx, uid, e, info, curJSON)
		if err != nil || !claimed {
			return claimed || err == nil
		}
		var body []byte
		if info.Body != nil {
			body, _ = json.Marshal(info.Body)
		}
		_, code, err := a.discogsDo(sctx, info.Method, discogsAPIBase+info.Path, body, da)
		switch {
		case errors.Is(err, ErrDiscogsWriteBlocked):
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			return false
		case err != nil:
			// Ausgang unklar: vor erneutem Senden nachlesen.
			a.setOutboxState(ctx, e.ID, outboxUnclear, nil)
			rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_network", "Discogs nicht erreichbar, Warteschlange pausiert"))
			return false
		case code >= 200 && code < 300:
			// Angenommen heißt nicht übernommen: nachlesen, dann erledigt.
			if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = 'verifying', verify_checks = 0, next_check_at = NOW(),
				sent_at = NOW(), updated_at = NOW() WHERE id = $1 AND state = 'sending'`, e.ID); err != nil {
				log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", e.ID, err)
				return false
			}
			rt.resume(uid)
			e.State, e.VerifyChecks = outboxVerifying, 0
			continue
		case code == http.StatusTooManyRequests:
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			rt.pauseFor(uid, time.Now(), a.limiter().busyFor()+time.Second, newMsg("outbox_paused_rate", "Discogs bremst (429), Warteschlange pausiert"))
			return false
		case code == http.StatusUnauthorized:
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			rt.pauseFor(uid, time.Now(), outboxTokenPause, newMsg("outbox_paused_token", "Discogs lehnt das Token ab (401). Bitte das Token in den Einstellungen prüfen."))
			return false
		case code >= 500:
			a.setOutboxState(ctx, e.ID, outboxUnclear, nil)
			rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_server", "Discogs meldet einen Serverfehler, Warteschlange pausiert", "status", code))
			return false
		case code == http.StatusNotFound:
			// Nicht automatisch erledigt: nachlesen.
			if redirects >= outboxMaxRedirect {
				a.failOutbox(ctx, uid, e, newMsg("outbox_http", "Discogs lehnt die Änderung ab", "status", code))
				return true
			}
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			e.State = outboxPending
			continue
		default:
			a.failOutbox(ctx, uid, e, newMsg("outbox_http", "Discogs lehnt die Änderung ab", "status", code))
			return true
		}
	}
}

// alignWant: nach dem Schreiben den gelesenen Stand übernehmen. Hinzufügen:
// Eintrag gilt als auf der Discogs-Wantlist (der nächste Abgleich ändert nichts).
func (a *App) alignWant(ctx context.Context, uid string, e outboxEntry, w *dcWant) {
	if e.WantID == "" || w == nil {
		return
	}
	var err error
	switch e.Kind {
	case outboxKindWantAdd:
		_, err = a.db.Exec(ctx, `UPDATE wantlist_items SET discogs_synced_at = NOW(), discogs_notes = $3, discogs_rating = $4,
			discogs_date_added = COALESCE($5, discogs_date_added), updated_at = NOW() WHERE id::text = $1 AND user_id = $2`,
			e.WantID, uid, strings.TrimSpace(w.Notes), w.Rating, parseDiscogsTime(w.DateAdded))
	case outboxKindWantNotes:
		_, err = a.db.Exec(ctx, `UPDATE wantlist_items SET discogs_notes = $3 WHERE id::text = $1 AND user_id = $2`, e.WantID, uid, strings.TrimSpace(w.Notes))
	case outboxKindWantRating:
		_, err = a.db.Exec(ctx, `UPDATE wantlist_items SET discogs_rating = $3 WHERE id::text = $1 AND user_id = $2`, e.WantID, uid, w.Rating)
	}
	if err != nil {
		log.Printf("Warteschlange zu Discogs: Angleichen nach Eintrag %d: %v", e.ID, err)
	}
}

// keepWantsForCancelledAdds: Für jedes verworfene Hinzufügen zur Sammlung
// bleibt der Eintrag auf der Discogs-Wantlist. Das abhängige Entfernen wird
// verworfen und der Wantlist-Eintrag mit allen lokalen Daten aus dem
// Papierkorb geholt, in der Transaktion des Aufrufers (Verwerfen von „add“,
// Exemplar gelöscht, „nur lokal“). Ein Datenbankfehler bricht ab.
func keepWantsForCancelledAdds(ctx context.Context, tx pgx.Tx, uid string) error {
	rows, err := tx.Query(ctx, `SELECT o.id, o.release_id FROM discogs_outbox o
		LEFT JOIN discogs_outbox d ON d.id = o.depends_on
		WHERE o.user_id = $1 AND o.kind = 'want_remove' AND o.depends_on IS NOT NULL AND o.state IN ('pending','failed')
			AND (d.id IS NULL OR d.state = 'cancelled')
		FOR UPDATE OF o`, uid)
	if err != nil {
		return err
	}
	type dep struct{ id, rid int64 }
	var list []dep
	for rows.Next() {
		var d dep
		if err := rows.Scan(&d.id, &d.rid); err != nil {
			rows.Close()
			return err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	m := newMsg("outbox_want_kept", "Hinzufügen zur Sammlung nicht erfolgt, der Eintrag bleibt auf der Discogs-Wantlist")
	for _, d := range list {
		var trashID string
		err := tx.QueryRow(ctx, `SELECT id::text FROM trash_items WHERE user_id = $1 AND kind = 'wantlist_item'
			AND data->'item'->>'discogs_release_id' = $2::bigint::text ORDER BY created_at DESC LIMIT 1`, uid, d.rid).Scan(&trashID)
		switch {
		case err == nil:
			// Lehnt das Zurückholen vor jedem Schreiben ab (Eintrag schon
			// vorhanden, beschädigt), bleibt er im Papierkorb; das Entfernen
			// wird trotzdem verworfen. Andere Fehler brechen ab.
			if err := restoreTrashItem(ctx, tx, uid, trashID); err != nil &&
				!errors.Is(err, errTrashWantExists) && !errors.Is(err, errTrashCorrupt) && !errors.Is(err, errTrashPhotos) {
				return err
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $2::jsonb, updated_at = NOW() WHERE id = $1`,
			d.id, m.jsonOrNull()); err != nil {
			return err
		}
	}
	return nil
}

// keepWantAfterFailedAdd: Rückfall im Hintergrundprozess, falls das
// Hinzufügen auf einem Weg verworfen wurde, der das Entfernen nicht selbst
// verworfen hat. Bei einem Fehler bleibt alles unverändert und die
// Warteschlange pausiert kurz (keine Schleife ohne Pause).
func (a *App) keepWantAfterFailedAdd(ctx context.Context, uid string, e outboxEntry) bool {
	err := func() error {
		tx, err := a.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		if err := keepWantsForCancelledAdds(ctx, tx, uid); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}()
	if err != nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d: Wantlist-Eintrag zurückholen: %v", e.ID, err)
		a.outboxRT().pauseFor(uid, time.Now(), outboxBackoffMin, newMsg("outbox_paused_internal", "Interner Fehler, Warteschlange pausiert"))
		return false
	}
	log.Printf("Warteschlange zu Discogs: Eintrag %d verworfen, Hinzufügen zur Sammlung nicht erfolgt", e.ID)
	return true
}

// --- HTTP ---

// handleWantAddToDiscogs: „Zu Discogs hinzufügen“ für einen nur lokalen
// Wantlist-Eintrag mit Release-ID. Vorhandene lokale Einträge werden nie
// automatisch gesendet.
func (a *App) handleWantAddToDiscogs(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	ctx := r.Context()
	if !a.writeModeAllowsQueue() {
		writeErrorErr(w, http.StatusConflict, "discogs_write_off", errDiscogsWriteOff)
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(ctx)
	var rel *int64
	var synced bool
	var label string
	err = tx.QueryRow(ctx, `SELECT discogs_release_id, discogs_synced_at IS NOT NULL, artist || ' – ' || title FROM wantlist_items
		WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, id, uid).Scan(&rel, &synced, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErrorErr(w, http.StatusNotFound, "wantlist_not_found", errWantNotFound)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if rel == nil || *rel <= 0 || synced {
		writeError(w, http.StatusConflict, "want_add_invalid", "Nur nicht verknüpfte Wantlist-Einträge mit Discogs-Release-ID lassen sich zu Discogs hinzufügen.")
		return
	}
	var open int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.want_id::text = $2 AND o.kind = 'want_add' AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates,
		uid, id).Scan(&open); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if open > 0 {
		writeError(w, http.StatusConflict, "outbox_add_exists", "Das Hinzufügen zu Discogs ist schon eingereiht.")
		return
	}
	if err := enqueueWantAdd(ctx, tx, uid, id, *rel, label); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	a.kickOutbox()
	writeJSON(w, http.StatusOK, map[string]any{"queued": true})
}
