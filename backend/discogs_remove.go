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

// Entfernen bei Discogs (Phase 3d).
//
//   - Nur durch „Hier und bei Discogs löschen“ in der App, nie durch Abgleich,
//     Neu einlesen, „Alles verwerfen“, Wiederherstellung oder Papierkorb.
//   - Das Exemplar kommt sofort in den Papierkorb. Zurückgeholt vor dem Senden:
//     Eintrag verworfen, Exemplar wieder verknüpft.
//   - Schutz vor Massenlöschung: Stehen mehr als 5 Entfernungen offen oder
//     wurden in 24 Stunden 5 gesendet, sendet der Prozess keine weitere, bis sie
//     in den Einstellungen mit einem eingetippten Wort freigegeben sind.
//   - 404 heißt nicht erledigt: erst nachlesen, ob das Exemplar fehlt oder nur
//     in einem anderen Ordner liegt.

const (
	outboxKindRemove = "remove"
	removeLimit      = 5
)

var (
	errOutboxBusy = errCode("record_outbox_busy", "Für dieses Exemplar wird gerade etwas zu Discogs gesendet. Bitte warten, bis der Ausgang feststeht.")
)

// removeConfirmed: Bestätigungswort für die Freigabe (LÖSCHEN / DELETE).
func removeConfirmed(word string) bool {
	w := strings.TrimSpace(word)
	return w == "LÖSCHEN" || w == "DELETE"
}

// enqueueRemove: Entfernen eines verknüpften Exemplars einreihen (in der
// Transaktion, die es in den Papierkorb legt). Offene Änderungen am Exemplar
// werden verworfen; läuft gerade ein Versand, wird abgelehnt.
func enqueueRemove(ctx context.Context, tx pgx.Tx, uid, itemID string) error {
	var epoch int64
	if err := tx.QueryRow(ctx, `SELECT discogs_write_epoch FROM users WHERE id = $1 FOR SHARE`, uid).Scan(&epoch); err != nil {
		return err
	}
	// Erst Einträge sperren (wie der Prozess), dann das Exemplar.
	rows, err := tx.Query(ctx, `SELECT state FROM discogs_outbox WHERE user_id = $1 AND item_id::text = $2 AND epoch = $3
		AND state IN `+outboxOpenStates+` FOR UPDATE`, uid, itemID, epoch)
	if err != nil {
		return err
	}
	states, err := collectStrings(rows)
	if err != nil {
		return err
	}
	for _, s := range states {
		if s == outboxSending || s == outboxUnclear || s == outboxVerifying {
			return errOutboxBusy
		}
	}
	var inst, rel *int64
	var label string
	err = tx.QueryRow(ctx, `SELECT discogs_instance_id, discogs_release_id, artist || ' – ' || title FROM collection_items
		WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, itemID, uid).Scan(&inst, &rel, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		return errRecordNotFound
	}
	if err != nil {
		return err
	}
	if inst == nil || rel == nil {
		return errNotLinked
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $4::jsonb, updated_at = NOW()
		WHERE user_id = $1 AND item_id::text = $2 AND epoch = $3 AND state IN ('pending','failed')`,
		uid, itemID, epoch, newMsg("outbox_removed", "Exemplar wird bei Discogs gelöscht").jsonOrNull()); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO discogs_outbox (user_id, item_id, kind, instance_id, release_id, label, value, epoch)
		VALUES ($1, $2::uuid, 'remove', $3, $4, $5, 'true'::jsonb, $6)`, uid, itemID, *inst, *rel, label, epoch)
	return err
}

// removeCounts: offene Entfernungen der aktuellen epoch und in 24 Stunden
// gesendete, je Art (Sammlung: remove, Wantlist: want_remove).
// Entfernen von der Wantlist nach „In die Sammlung übernehmen“ (depends_on)
// zählt nicht: Es folgt immer auf ein einzeln bestätigtes Hinzufügen.
// Ein Datenbankfehler wird gemeldet, nie als 0/0 („nicht gesperrt“).
func removeCounts(ctx context.Context, db dbConn, uid, kind string) (open, sent int, err error) {
	err = db.QueryRow(ctx, `
		SELECT (SELECT COUNT(*) FROM discogs_outbox o JOIN users u ON u.id = o.user_id
				WHERE o.user_id = $1 AND o.kind = $2 AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates+` AND o.depends_on IS NULL),
			(SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1 AND kind = $2 AND depends_on IS NULL AND state = 'done' AND sent_at > NOW() - INTERVAL '24 hours')`,
		uid, kind).Scan(&open, &sent)
	return
}

// countRemoves ist in Tests austauschbar (Datenbankfehler nachstellen).
var countRemoves = removeCounts

func removalsBlocked(open, sent int) bool { return open > removeLimit || sent >= removeLimit }

// loadRemovesInFlight: instance_ids mit offenem Entfernen. Der Abgleich legt
// sie nicht wieder an, solange das Löschen bei Discogs aussteht.
func loadRemovesInFlight(ctx context.Context, db dbConn, uid string) (map[int64]bool, error) {
	rows, err := db.Query(ctx, `SELECT o.instance_id FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.kind = 'remove' AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var iid int64
		if err := rows.Scan(&iid); err != nil {
			return nil, err
		}
		out[iid] = true
	}
	return out, rows.Err()
}

// processRemoveOnce bearbeitet einen Entfernen-Eintrag.
func (a *App) processRemoveOnce(ctx, sctx context.Context, uid string, da discogsAuth, e outboxEntry, sending bool) bool {
	rt := a.outboxRT()
	for redirects := 0; ; redirects++ {
		if redirects > 0 && a.limiter().busyFor() > 0 {
			return true // nie unter der Sperre auf das Tempolimit warten
		}
		page, ok := a.readOutboxRelease(sctx, uid, da, e)
		if !ok {
			return false
		}
		inst := findInstance(page, e.InstanceID)
		if e.State == outboxVerifying {
			if inst == nil {
				a.finishOutbox(ctx, e.ID, outboxDone, newMsg("outbox_remove_done", "bei Discogs gelöscht"))
				return true
			}
			if e.VerifyChecks >= len(outboxVerifyAfter) {
				a.finishOutbox(ctx, e.ID, outboxFailed, newMsg("outbox_not_applied", "Discogs hat die Änderung angenommen, aber nicht übernommen"))
				return true
			}
			if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET verify_checks = $2, next_check_at = COALESCE(sent_at, NOW()) + make_interval(secs => $3),
				updated_at = NOW() WHERE id = $1 AND state = 'verifying'`, e.ID, e.VerifyChecks+1, outboxVerifyAfter[e.VerifyChecks].Seconds()); err != nil {
				log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", e.ID, err)
			}
			return true
		}
		if inst == nil {
			// Schon nicht mehr bei Discogs: nichts zu senden.
			if !sending {
				a.storeDryRun(ctx, e, dryRunInfo{Outcome: "nothing"})
				return true
			}
			a.finishOutbox(ctx, e.ID, outboxDone, newMsg("outbox_remove_gone", "Exemplar war bei Discogs schon gelöscht"))
			return true
		}
		info := dryRunInfo{Outcome: "send", Method: http.MethodDelete,
			Path: fmt.Sprintf("/users/%s/collection/folders/%d/releases/%d/instances/%d", url.PathEscape(da.DiscogsUser), inst.FolderID, e.ReleaseID, e.InstanceID)}
		if !sending {
			a.storeDryRun(ctx, e, info)
			return true
		}
		if a.cfg.DiscogsWriteMode != discogsWriteOn {
			return false
		}
		claimed, err := a.claimOutbox(ctx, uid, e, info, nil)
		if err != nil || !claimed {
			return claimed || err == nil
		}
		_, code, err := a.discogsDo(sctx, info.Method, discogsAPIBase+info.Path, nil, da)
		switch {
		case errors.Is(err, ErrDiscogsWriteBlocked):
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			return false
		case err != nil:
			a.setOutboxState(ctx, e.ID, outboxUnclear, nil)
			rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_network", "Discogs nicht erreichbar, Warteschlange pausiert"))
			return false
		case code >= 200 && code < 300:
			if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = 'verifying', verify_checks = 0, next_check_at = NOW(),
				sent_at = NOW(), updated_at = NOW() WHERE id = $1 AND state = 'sending'`, e.ID); err != nil {
				return false
			}
			rt.resume(uid)
			return true // nachlesen im nächsten Durchgang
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
			// Nicht automatisch erledigt: nachlesen (anderer Ordner oder schon weg).
			if redirects >= outboxMaxRedirect {
				a.finishOutbox(ctx, e.ID, outboxFailed, newMsg("outbox_http", "Discogs lehnt die Änderung ab", "status", code))
				return true
			}
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			e.State = outboxPending
			continue
		default:
			a.finishOutbox(ctx, e.ID, outboxFailed, newMsg("outbox_http", "Discogs lehnt die Änderung ab", "status", code))
			return true
		}
	}
}

// restoreRemoveState: Exemplar aus dem Papierkorb holen, das zum Löschen bei
// Discogs eingereiht war. Rückgabe keepLink: noch nicht gesendet, Eintrag
// verworfen, das Exemplar bleibt verknüpft.
func restoreRemoveState(ctx context.Context, tx pgx.Tx, uid string, iid int64) (keepLink bool, err error) {
	rows, err := tx.Query(ctx, `SELECT o.id, o.state FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.kind = 'remove' AND o.instance_id = $2 AND o.epoch = u.discogs_write_epoch
			AND o.state IN `+outboxOpenStates+` FOR UPDATE OF o`, uid, iid)
	if err != nil {
		return false, err
	}
	type ent struct {
		id    int64
		state string
	}
	var list []ent
	for rows.Next() {
		var x ent
		if err := rows.Scan(&x.id, &x.state); err != nil {
			rows.Close()
			return false, err
		}
		list = append(list, x)
	}
	rows.Close()
	if len(list) == 0 {
		return false, nil
	}
	for _, x := range list {
		if x.state != outboxPending && x.state != outboxFailed {
			return false, errOutboxBusy
		}
	}
	_, err = tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $3::jsonb, updated_at = NOW()
		WHERE user_id = $1 AND kind = 'remove' AND instance_id = $2 AND state IN ('pending','failed')`,
		uid, iid, newMsg("outbox_restored", "aus dem Papierkorb geholt, nicht gelöscht").jsonOrNull())
	return err == nil, err
}

// handleReleaseRemovals: gesperrte Entfernungen mit eingetipptem Wort freigeben.
func (a *App) handleReleaseRemovals(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		ConfirmWord string `json:"confirm_word"`
		// Kind: "want" gibt Entfernungen von der Wantlist frei, sonst aus der Sammlung.
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !removeConfirmed(req.ConfirmWord) {
		writeError(w, http.StatusBadRequest, "remove_confirm_required", "Zum Freigeben bitte LÖSCHEN eintippen.")
		return
	}
	kind := outboxKindRemove
	if req.Kind == "want" {
		kind = outboxKindWantRemove
	}
	tag, err := a.db.Exec(r.Context(), `UPDATE discogs_outbox o SET remove_released = TRUE, updated_at = NOW() FROM users u
		WHERE u.id = o.user_id AND o.user_id = $1 AND o.kind = $2 AND o.epoch = u.discogs_write_epoch
			AND o.state IN `+outboxOpenStates+` AND NOT o.remove_released`, uid, kind)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	a.resumeOutbox(uid)
	writeJSON(w, http.StatusOK, map[string]any{"released": tag.RowsAffected()})
}

// handleAddToDiscogs: „Zu Discogs hinzufügen“ für ein nicht verknüpftes
// Exemplar mit Release-ID (verworfener Eintrag, Papierkorb, Altbestand).
func (a *App) handleAddToDiscogs(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	ctx := r.Context()
	var req struct {
		FolderID *int `json:"folder_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if !a.writeModeAllowsQueue() {
		writeErrorErr(w, http.StatusConflict, "discogs_write_off", errDiscogsWriteOff)
		return
	}
	folder, err := a.validateAddFolder(ctx, uid, req.FolderID)
	if err != nil {
		writeErrorErr(w, http.StatusBadRequest, "discogs_folder_invalid", err)
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(ctx)
	var open int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.item_id::text = $2 AND o.kind = 'add' AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates+`
		FOR UPDATE OF o) x`, uid, id).Scan(&open); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if open > 0 {
		writeError(w, http.StatusConflict, "outbox_add_exists", "Das Hinzufügen zu Discogs ist schon eingereiht.")
		return
	}
	var inst, rel *int64
	var label string
	err = tx.QueryRow(ctx, `SELECT discogs_instance_id, discogs_release_id, artist || ' – ' || title FROM collection_items
		WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, id, uid).Scan(&inst, &rel, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "record_not_found", "Exemplar nicht gefunden")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if inst != nil || rel == nil || *rel <= 0 {
		writeError(w, http.StatusConflict, "record_add_invalid", "Nur nicht verknüpfte Exemplare mit Discogs-Release-ID lassen sich zu Discogs hinzufügen.")
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE collection_items SET discogs_keep_local = FALSE, discogs_local_only_since = NULL,
		discogs_pending_since = NOW(), updated_at = NOW() WHERE id::text = $1 AND user_id = $2`, id, uid); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if _, err := enqueueAdd(ctx, tx, uid, id, *rel, folder, label); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	a.kickOutbox()
	item, err := scanCollectionRow(a.db.QueryRow(ctx, `SELECT `+selectItemCols+` FROM collection_items WHERE id::text = $1 AND user_id = $2`, id, uid))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	writeJSON(w, http.StatusOK, item)
}
