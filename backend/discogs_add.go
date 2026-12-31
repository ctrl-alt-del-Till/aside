package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Hinzufügen zu Discogs (Phase 3c).
//
//   - Neue Platten mit Release-ID werden beim Anlegen eingereiht (Art „add“),
//     außer „nur lokal“ ist gewählt. Vorhandene lokale Exemplare nie automatisch.
//   - Hinzufügen ist nicht gefahrlos wiederholbar. Vor dem Senden merkt sich der
//     Eintrag die instance_ids, die Discogs für das Release schon kennt. Nach
//     unklarem Ausgang wird über diese Liste nachgesehen (sofort, dann 1, 5 und
//     15 Minuten nach dem Senden), bevor erneut gesendet wird. Mehrere neue
//     Exemplare: nicht raten, sperren und in der App vorlegen.
//   - Zustand, Notizen und Bewertung der neuen Platte gehen erst hinaus, wenn die
//     instance_id feststeht, als eigene Einträge.

const outboxKindAdd = "add"

// outboxAddChecks: Abstände (ab dem Senden) für das Nachsehen nach unklarem Ausgang.
var outboxAddChecks = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

var (
	errAddInProgress = errCode("record_add_in_progress", "Dieses Exemplar wird gerade zu Discogs hinzugefügt. Bitte warten, bis der Ausgang feststeht.")
)

type addValue struct {
	FolderID int `json:"folder_id"`
}

// enqueueAdd reiht das Hinzufügen einer neuen Platte ein (in der Transaktion des Anlegens).
func enqueueAdd(ctx context.Context, tx pgx.Tx, uid, itemID string, releaseID int64, folder int, label string) (int64, error) {
	var epoch int64
	if err := tx.QueryRow(ctx, `SELECT discogs_write_epoch FROM users WHERE id = $1 FOR SHARE`, uid).Scan(&epoch); err != nil {
		return 0, err
	}
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO discogs_outbox (user_id, item_id, kind, instance_id, release_id, label, value, epoch)
		VALUES ($1, $2::uuid, 'add', 0, $3, $4, $5::jsonb, $6) RETURNING id`,
		uid, itemID, releaseID, label, jsonText(addValue{FolderID: folder}), epoch).Scan(&id)
	return id, err
}

// validateAddFolder: Ordner für das Hinzufügen, nie 0, Standard 1.
func (a *App) validateAddFolder(ctx context.Context, uid string, folder *int) (int, error) {
	if folder == nil {
		return 1, nil
	}
	if *folder <= 0 {
		return 0, errFolderInvalid
	}
	if *folder == 1 {
		return 1, nil
	}
	var ok bool
	_ = a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM discogs_folders WHERE user_id = $1 AND folder_id = $2)`, uid, *folder).Scan(&ok)
	if !ok {
		return 0, errFolderInvalid
	}
	return *folder, nil
}

// lockAddForItem sperrt die offenen Hinzufügen-Einträge des Exemplars in der
// Transaktion (wie der Prozess vor dem Senden) und meldet, ob der Ausgang noch
// nicht feststeht: gesendet, unklar, wird geprüft, mehrere neue Exemplare oder
// angenommen ohne sichtbares Exemplar. Dann darf es weder gelöscht noch auf
// „nur lokal“ gestellt werden. Eine eindeutige Ablehnung (4xx) sperrt nicht.
func lockAddForItem(ctx context.Context, tx pgx.Tx, uid, itemID string) (bool, error) {
	rows, err := tx.Query(ctx, `SELECT o.state, o.known_instances IS NOT NULL, COALESCE(o.last_error_msg->>'code', '')
		FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.item_id::text = $2 AND o.kind = 'add' AND o.epoch = u.discogs_write_epoch
			AND o.state IN `+outboxOpenStates+` FOR UPDATE OF o`, uid, itemID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	busy := false
	for rows.Next() {
		var state, code string
		var sent bool
		if err := rows.Scan(&state, &sent, &code); err != nil {
			return false, err
		}
		if state == outboxSending || state == outboxUnclear || state == outboxVerifying ||
			(state == outboxFailed && sent && code != "outbox_http") {
			busy = true
		}
	}
	return busy, rows.Err()
}

// cancelPendingAdd: noch nicht gesendetes oder eindeutig abgelehntes
// Hinzufügen verwerfen (Exemplar gelöscht oder auf „nur lokal“ gestellt). Es
// wird nichts gesendet. Vorher mit lockAddForItem geprüft.
func cancelPendingAdd(ctx context.Context, tx pgx.Tx, uid, itemID string, m msg) error {
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $3::jsonb, updated_at = NOW()
		WHERE user_id = $1 AND item_id::text = $2 AND kind = 'add' AND state IN ('pending','failed')`, uid, itemID, m.jsonOrNull()); err != nil {
		return err
	}
	// Kam das Exemplar aus der Wantlist, bleibt der Eintrag dort.
	return keepWantsForCancelledAdds(ctx, tx, uid)
}

// loadAddsInFlight: gesendete Hinzufügen-Einträge je Exemplar mit den vorher
// bekannten instance_ids. Der Abgleich verknüpft ein neues Exemplar damit,
// statt ein zweites anzulegen.
func loadAddsInFlight(ctx context.Context, db dbConn, uid string) (map[string][]int64, error) {
	rows, err := db.Query(ctx, `
		SELECT o.item_id::text, o.known_instances FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.kind = 'add' AND o.item_id IS NOT NULL AND o.epoch = u.discogs_write_epoch
			AND o.known_instances IS NOT NULL AND o.state IN `+outboxOpenStates, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]int64{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var known []int64
		_ = json.Unmarshal(raw, &known)
		out[id] = append(known, 0)[:len(known)] // nie nil: auch leere Liste heißt „gesendet“
	}
	return out, rows.Err()
}

// addCandidate: neues Exemplar bei Discogs, das zum Hinzufügen passen könnte.
type addCandidate struct {
	InstanceID int64  `json:"instance_id"`
	FolderID   int    `json:"folder_id"`
	DateAdded  string `json:"date_added"` // nur als Hinweis
}

// newAddCandidates: Exemplare des Release, die vor dem Senden nicht bekannt
// waren und lokal noch keinem Exemplar zugeordnet sind.
func (a *App) newAddCandidates(ctx context.Context, uid string, known []int64, page []dcInstance) []dcInstance {
	var out []dcInstance
	for _, in := range page {
		if slices.Contains(known, in.InstanceID) {
			continue
		}
		var linked bool
		_ = a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2)`, uid, in.InstanceID).Scan(&linked)
		if !linked {
			out = append(out, in)
		}
	}
	return out
}

func instanceIDs(page []dcInstance) []int64 {
	ids := make([]int64, 0, len(page))
	for _, in := range page {
		ids = append(ids, in.InstanceID)
	}
	return ids
}

// processAddOnce bearbeitet einen Hinzufügen-Eintrag. Die Sperre des Kontos
// hält der Aufrufer, nur für diesen einen Eintrag.
func (a *App) processAddOnce(ctx, sctx context.Context, uid string, da discogsAuth, e outboxEntry, sending bool) bool {
	rt := a.outboxRT()
	var linked *int64
	err := a.db.QueryRow(ctx, `SELECT discogs_instance_id FROM collection_items WHERE id::text = $1 AND user_id = $2`, e.ItemID, uid).Scan(&linked)
	if e.ItemID == "" || errors.Is(err, pgx.ErrNoRows) {
		a.finishOutbox(ctx, e.ID, outboxCancelled, newMsg("outbox_item_gone", "Exemplar gibt es lokal nicht mehr"))
		return true
	}
	if err != nil {
		return false
	}
	page, ok := a.readOutboxRelease(sctx, uid, da, e)
	if !ok {
		return false // pausiert
	}

	if linked != nil {
		// Schon verknüpft: von diesem Eintrag nach dem Senden oder vom Abgleich.
		inst := findInstance(page, *linked)
		if inst == nil && e.State == outboxVerifying {
			return a.verifyAddMissing(ctx, uid, e)
		}
		a.completeAdd(ctx, uid, e, *linked, inst, false, newMsg("outbox_add_linked", "Exemplar ist bei Discogs vorhanden"))
		return true
	}

	var v addValue
	_ = json.Unmarshal(e.Value, &v)
	if v.FolderID <= 0 {
		v.FolderID = 1
	}

	if e.State == outboxUnclear || e.State == outboxVerifying {
		// Ausgang unklar: über die vorher bekannten instance_ids nachsehen, nie blind erneut senden.
		if !sending {
			a.storeDryRun(ctx, e, dryRunInfo{Outcome: "check"})
			return true
		}
		cands := a.newAddCandidates(ctx, uid, e.Known, page)
		switch {
		case len(cands) == 1:
			a.completeAdd(ctx, uid, e, cands[0].InstanceID, &cands[0], true, newMsg("outbox_add_found", "Neues Exemplar bei Discogs gefunden und zugeordnet"))
			return true
		case len(cands) > 1:
			list := make([]addCandidate, 0, len(cands))
			for _, c := range cands {
				list = append(list, addCandidate{InstanceID: c.InstanceID, FolderID: c.FolderID, DateAdded: c.DateAdded})
			}
			a.finishOutbox(ctx, e.ID, outboxFailed, newMsg("outbox_add_ambiguous",
				"Mehrere neue Exemplare bei Discogs. Bitte das richtige auswählen.", "candidates", list))
			return true
		}
		if e.VerifyChecks < len(outboxAddChecks) {
			if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET verify_checks = $2, next_check_at = COALESCE(sent_at, NOW()) + make_interval(secs => $3),
				updated_at = NOW() WHERE id = $1 AND state IN ('unclear','verifying')`, e.ID, e.VerifyChecks+1, outboxAddChecks[e.VerifyChecks].Seconds()); err != nil {
				log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", e.ID, err)
			}
			return true
		}
		// Nach allen Prüfungen kein neues Exemplar: erst jetzt erneut senden.
		if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = 'pending', verify_checks = 0, next_check_at = NULL, updated_at = NOW()
			WHERE id = $1 AND state IN ('unclear','verifying')`, e.ID); err != nil {
			return false
		}
		log.Printf("Warteschlange zu Discogs: Eintrag %d: kein neues Exemplar gefunden, wird erneut gesendet", e.ID)
		return true
	}

	// wartet: senden
	info := dryRunInfo{Outcome: "send", Method: http.MethodPost,
		Path: fmt.Sprintf("/users/%s/collection/folders/%d/releases/%d", url.PathEscape(da.DiscogsUser), v.FolderID, e.ReleaseID)}
	if !sending {
		a.storeDryRun(ctx, e, info)
		return true
	}
	if a.cfg.DiscogsWriteMode != discogsWriteOn {
		return false
	}
	claimed, err := a.claimAdd(ctx, uid, e, info, instanceIDs(page))
	if err != nil || !claimed {
		return claimed || err == nil
	}
	body, code, err := a.discogsDo(sctx, info.Method, discogsAPIBase+info.Path, nil, da)
	switch {
	case errors.Is(err, ErrDiscogsWriteBlocked):
		a.setOutboxState(ctx, e.ID, outboxPending, nil)
		return false
	case err != nil:
		a.markAddUnclear(ctx, e.ID)
		rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_network", "Discogs nicht erreichbar, Warteschlange pausiert"))
		return false
	case code >= 200 && code < 300:
		var resp struct {
			InstanceID int64 `json:"instance_id"`
		}
		if json.Unmarshal(body, &resp) != nil || resp.InstanceID <= 0 {
			a.markAddUnclear(ctx, e.ID) // angenommen, aber ohne instance_id: nachsehen
			return true
		}
		if err := a.linkAddedItem(ctx, uid, e, resp.InstanceID, v.FolderID); err != nil {
			log.Printf("Warteschlange zu Discogs: Eintrag %d: Verknüpfen: %v", e.ID, err)
			a.markAddUnclear(ctx, e.ID)
			return true
		}
		rt.resume(uid)
		return true // nachlesen im nächsten Durchgang („wird geprüft“)
	case code == http.StatusTooManyRequests:
		a.setOutboxState(ctx, e.ID, outboxPending, nil)
		rt.pauseFor(uid, time.Now(), a.limiter().busyFor()+time.Second, newMsg("outbox_paused_rate", "Discogs bremst (429), Warteschlange pausiert"))
		return false
	case code == http.StatusUnauthorized:
		a.setOutboxState(ctx, e.ID, outboxPending, nil)
		rt.pauseFor(uid, time.Now(), outboxTokenPause, newMsg("outbox_paused_token", "Discogs lehnt das Token ab (401). Bitte das Token in den Einstellungen prüfen."))
		return false
	case code >= 500:
		a.markAddUnclear(ctx, e.ID)
		rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_server", "Discogs meldet einen Serverfehler, Warteschlange pausiert", "status", code))
		return false
	default:
		a.finishOutbox(ctx, e.ID, outboxFailed, newMsg("outbox_http", "Discogs lehnt die Änderung ab", "status", code))
		return true
	}
}

// claimAdd: prüfen und auf „sendet“ setzen, dabei die bekannten instance_ids merken.
func (a *App) claimAdd(ctx context.Context, uid string, e outboxEntry, info dryRunInfo, known []int64) (bool, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var state string
	var epoch, curEpoch int64
	var confirmed *int64
	if err := tx.QueryRow(ctx, `
		SELECT o.state, o.epoch, u.discogs_write_epoch, s.send_confirmed_epoch
		FROM discogs_outbox o JOIN users u ON u.id = o.user_id LEFT JOIN discogs_sync_state s ON s.user_id = o.user_id
		WHERE o.id = $1 AND o.user_id = $2 FOR UPDATE OF o`, e.ID, uid).Scan(&state, &epoch, &curEpoch, &confirmed); err != nil {
		return false, err
	}
	if state != outboxPending || epoch != curEpoch || confirmed == nil || *confirmed != curEpoch {
		return false, nil
	}
	// Das Exemplar muss noch existieren und unverknüpft sein.
	var linked *int64
	if err := tx.QueryRow(ctx, `SELECT discogs_instance_id FROM collection_items WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, e.ItemID, uid).Scan(&linked); err != nil || linked != nil {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'sending', attempts = attempts + 1, verify_checks = 0, next_check_at = NULL,
		known_instances = $2::jsonb, sent_at = NOW(), dry_run = $3::jsonb, updated_at = NOW() WHERE id = $1`,
		e.ID, jsonText(known), jsonText(info)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (a *App) markAddUnclear(ctx context.Context, id int64) {
	if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = 'unclear', verify_checks = 0, next_check_at = NULL, updated_at = NOW() WHERE id = $1`, id); err != nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", id, err)
	}
}

// linkAddedItem: Discogs hat die instance_id geliefert. Exemplar verknüpfen,
// Eintrag auf „wird geprüft“ (nachlesen, ob das Exemplar wirklich da ist).
func (a *App) linkAddedItem(ctx context.Context, uid string, e outboxEntry, iid int64, folder int) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := linkItemTo(ctx, tx, uid, e.ItemID, iid, folder); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'verifying', instance_id = $2, verify_checks = 0, next_check_at = NOW(),
		sent_at = NOW(), updated_at = NOW() WHERE id = $1 AND state = 'sending'`, e.ID, iid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// linkItemTo verknüpft ein unverknüpftes Exemplar mit einer instance_id, die
// lokal noch keinem Exemplar gehört.
func linkItemTo(ctx context.Context, tx pgx.Tx, uid, itemID string, iid int64, folder int) error {
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2 AND id::text <> $3)`, uid, iid, itemID).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return fmt.Errorf("instance_id %d ist schon einem anderen Exemplar zugeordnet", iid)
	}
	tag, err := tx.Exec(ctx, `UPDATE collection_items SET discogs_instance_id = $3, discogs_folder_id = $4, discogs_pending_since = NULL,
		discogs_local_only_since = NULL, discogs_keep_local = FALSE, updated_at = NOW()
		WHERE id::text = $1 AND user_id = $2 AND (discogs_instance_id IS NULL OR discogs_instance_id = $3)`, itemID, uid, iid, folder)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("Exemplar %s fehlt oder ist anders verknüpft", itemID)
	}
	return nil
}

// verifyAddMissing: nach dem Senden fehlt das gemeldete Exemplar beim
// Nachlesen. Später erneut lesen; fehlt es dann noch, Verknüpfung lösen und
// als „angenommen, aber nicht übernommen“ melden.
func (a *App) verifyAddMissing(ctx context.Context, uid string, e outboxEntry) bool {
	if e.VerifyChecks < len(outboxVerifyAfter) {
		if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET verify_checks = $2, next_check_at = COALESCE(sent_at, NOW()) + make_interval(secs => $3),
			updated_at = NOW() WHERE id = $1 AND state = 'verifying'`, e.ID, e.VerifyChecks+1, outboxVerifyAfter[e.VerifyChecks].Seconds()); err != nil {
			log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", e.ID, err)
		}
		return true
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return false
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE collection_items SET discogs_instance_id = NULL, discogs_folder_id = NULL, discogs_pending_since = NOW(), updated_at = NOW()
		WHERE id::text = $1 AND user_id = $2 AND discogs_instance_id = $3`, e.ItemID, uid, e.InstanceID); err != nil {
		return false
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'failed', last_error_msg = $2::jsonb, next_check_at = NULL, updated_at = NOW()
		WHERE id = $1 AND state = 'verifying'`, e.ID, newMsg("outbox_not_applied", "Discogs hat die Änderung angenommen, aber nicht übernommen").jsonOrNull()); err != nil {
		return false
	}
	if tx.Commit(ctx) == nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d failed", e.ID)
	}
	return true
}

// completeAdd: Das Exemplar ist bei Discogs da. Eintrag erledigen (bei link
// vorher verknüpfen) und Zustand, Notizen und Bewertung als eigene Einträge
// einreihen, alles in einer Transaktion.
func (a *App) completeAdd(ctx context.Context, uid string, e outboxEntry, iid int64, inst *dcInstance, link bool, m msg) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if err := finishAddTx(ctx, tx, uid, e, iid, inst, link, m); err != nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", e.ID, err)
		return
	}
	if tx.Commit(ctx) == nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d done", e.ID)
		a.kickOutbox()
	}
}

func finishAddTx(ctx context.Context, tx pgx.Tx, uid string, e outboxEntry, iid int64, inst *dcInstance, link bool, m msg) error {
	if link {
		folder := 1
		if inst != nil {
			folder = inst.FolderID
		}
		if err := linkItemTo(ctx, tx, uid, e.ItemID, iid, folder); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'done', instance_id = $2, last_error_msg = $3::jsonb, next_check_at = NULL, updated_at = NOW(),
		sent_at = COALESCE(sent_at, NOW()) WHERE id = $1 AND state IN `+outboxOpenStates, e.ID, iid, m.jsonOrNull())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("Eintrag nicht mehr offen")
	}
	return enqueueAddFollowUps(ctx, tx, uid, e, iid, inst)
}

// enqueueAddFollowUps: lokale Werte der neuen Platte (Zustand, Notizen,
// Bewertung), die bei Discogs noch fehlen, als eigene Einträge. Ausgangswert
// ist der Stand des neuen Exemplars bei Discogs.
func enqueueAddFollowUps(ctx context.Context, tx pgx.Tx, uid string, e outboxEntry, iid int64, inst *dcInstance) error {
	var media, sleeve, notes, label string
	var rating *int
	if err := tx.QueryRow(ctx, `SELECT media_condition, sleeve_condition, COALESCE(notes,''), discogs_rating, artist || ' – ' || title
		FROM collection_items WHERE id::text = $1 AND user_id = $2`, e.ItemID, uid).Scan(&media, &sleeve, &notes, &rating, &label); err != nil {
		return err
	}
	fm, defs, err := loadFieldDefs(ctx, tx, uid)
	if err != nil {
		return err
	}
	insert := func(kind string, value, base any, fieldID any) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO discogs_outbox (user_id, item_id, kind, instance_id, release_id, label, value, base, epoch, field_id)
			VALUES ($1, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9, $10)`,
			uid, e.ItemID, kind, iid, e.ReleaseID, label, canonAny(value), canonAny(base), e.Epoch, fieldID)
		return err
	}
	for _, f := range []struct{ kind, local string }{{outboxKindMedia, media}, {outboxKindSleeve, sleeve}, {outboxKindNotes, notes}} {
		spec := outboxKinds[f.kind]
		val := spec.norm(f.local)
		fid := fm.byRole(spec.role)
		if _, ok := defs[fid]; val == "" || fid == 0 || !ok {
			continue // leer oder kein zugeordnetes Feld
		}
		cur := ""
		if inst != nil {
			cur = spec.norm(instanceFieldValue(*inst, fid))
		}
		if cur == val {
			continue
		}
		if err := insert(f.kind, val, cur, fid); err != nil {
			return err
		}
	}
	if rating != nil && *rating > 0 {
		cur := 0
		if inst != nil {
			cur = inst.Rating
		}
		if cur != *rating {
			if err := insert(outboxKindRating, *rating, cur, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// handleOutboxAdopt: bei mehreren neuen Exemplaren das richtige zuordnen.
func (a *App) handleOutboxAdopt(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	ctx := r.Context()
	id, ok := outboxPathID(r, "entry")
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}
	var req struct {
		InstanceID int64 `json:"instance_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.InstanceID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Ungültige Anfrage")
		return
	}
	lock := a.userLock(uid)
	if !lockWithin(ctx, lock, handlerLockWait) {
		writeErrorErr(w, http.StatusConflict, "sync_busy", errSyncBusy)
		return
	}
	defer lock.Unlock()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(ctx)
	var e outboxEntry
	var item *string
	var lastErr []byte
	err = tx.QueryRow(ctx, `SELECT o.id, o.item_id::text, o.kind, o.release_id, o.state, o.epoch, o.last_error_msg FROM discogs_outbox o
		JOIN users u ON u.id = o.user_id WHERE o.id = $1 AND o.user_id = $2 AND o.epoch = u.discogs_write_epoch FOR UPDATE OF o`, id, uid).
		Scan(&e.ID, &item, &e.Kind, &e.ReleaseID, &e.State, &e.Epoch, &lastErr)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "outbox_not_found", "Eintrag nicht gefunden")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	var le struct {
		Code   string `json:"code"`
		Params struct {
			Candidates []addCandidate `json:"candidates"`
		} `json:"params"`
	}
	_ = json.Unmarshal(lastErr, &le)
	var cand *addCandidate
	for i := range le.Params.Candidates {
		if le.Params.Candidates[i].InstanceID == req.InstanceID {
			cand = &le.Params.Candidates[i]
		}
	}
	if e.Kind != outboxKindAdd || e.State != outboxFailed || le.Code != "outbox_add_ambiguous" || item == nil || cand == nil {
		writeError(w, http.StatusConflict, "outbox_adopt_invalid", "Dieses Exemplar lässt sich hier nicht zuordnen.")
		return
	}
	e.ItemID = *item
	inst := &dcInstance{InstanceID: cand.InstanceID, ID: e.ReleaseID, FolderID: cand.FolderID}
	if err := finishAddTx(ctx, tx, uid, e, cand.InstanceID, inst, true, newMsg("outbox_add_adopted", "von Hand zugeordnet")); err != nil {
		writeError(w, http.StatusConflict, "outbox_adopt_invalid", "Dieses Exemplar lässt sich hier nicht zuordnen.")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	a.kickOutbox()
	writeJSON(w, http.StatusOK, map[string]any{"adopted": true})
}
