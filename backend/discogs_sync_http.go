package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Abgleich-Jobs, HTTP-Endpunkte, Planer (alle 4 Stunden) und Papierkorb.

const (
	syncInterval   = 4 * time.Hour
	syncStaleAfter = 6 * time.Hour // Discogs-Inhalte höchstens 6 Stunden alt
	previewMaxAge  = 30 * time.Minute
	trashRetention = 30 * 24 * time.Hour
	schedulerTick  = 10 * time.Minute
	syncJobTimeout = 15 * time.Minute
)

type syncJob struct {
	ID         string     `json:"id"`
	Mode       string     `json:"mode"`
	Trigger    string     `json:"trigger"`
	Phase      string     `json:"phase"` // laden, vorschau, einspielen, fertig, fehler
	Error      *msg       `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Plan       *syncPlan  `json:"-"`
	snap       *discogsSnapshot
}

type syncJobsState struct {
	mu     sync.Mutex
	byUser map[string]*syncJob
	locks  sync.Map // user_id -> *sync.Mutex
}

func newSyncJobsState() *syncJobsState {
	return &syncJobsState{byUser: map[string]*syncJob{}}
}

func (a *App) jobs() *syncJobsState {
	return a.syncJobs
}

// userLock: höchstens ein Abgleich, Neueinlesen oder eine Wiederherstellung je Konto.
func (a *App) userLock(uid string) *sync.Mutex {
	m, _ := a.jobs().locks.LoadOrStore(uid, &sync.Mutex{})
	return m.(*sync.Mutex)
}

func newJobID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *App) setJob(uid string, j *syncJob) {
	st := a.jobs()
	st.mu.Lock()
	st.byUser[uid] = j
	st.mu.Unlock()
}

func (a *App) getJob(uid string) *syncJob {
	st := a.jobs()
	st.mu.Lock()
	defer st.mu.Unlock()
	j := st.byUser[uid]
	if j == nil {
		return nil
	}
	cp := *j
	return &cp
}

func (a *App) updateJob(uid, id string, fn func(j *syncJob)) {
	st := a.jobs()
	st.mu.Lock()
	defer st.mu.Unlock()
	if j := st.byUser[uid]; j != nil && j.ID == id {
		fn(j)
	}
}

// Wie lange ein Aufruf auf die Sperre wartet, die die Warteschlange zu Discogs
// jeweils nur für einen Eintrag hält.
var (
	handlerLockWait   = 5 * time.Second
	schedulerLockWait = 30 * time.Second
)

var errSyncBusy = errCode("sync_busy", "Es läuft bereits ein Abgleich, ein Neueinlesen oder eine Wiederherstellung.")

func (a *App) recordSyncFailure(ctx context.Context, uid, mode, trigger string, m msg) {
	_, _ = a.db.Exec(ctx, `
		INSERT INTO discogs_sync_state (user_id, last_run_at, last_error, last_error_msg, updated_at) VALUES ($1, NOW(), $2, $3::jsonb, NOW())
		ON CONFLICT (user_id) DO UPDATE SET last_run_at = NOW(), last_error = $2, last_error_msg = $3::jsonb, updated_at = NOW()`, uid, m.Text, m.jsonOrNull())
	_ = recordSyncRun(ctx, a.db, uid, mode, trigger, "fehler", nil, m)
}

// runSyncJob lädt alle Daten von Discogs. applyDirect=false erzeugt nur eine
// Vorschau, applyDirect=true spielt sofort ein (automatischer Lauf).
// Die Funktion blockiert; Aufrufer starten sie bei Bedarf in einer Goroutine.
func (a *App) runSyncJob(ctx context.Context, uid, mode, trigger string, applyDirect bool, lock *sync.Mutex) {
	defer lock.Unlock()
	job := &syncJob{ID: newJobID(), Mode: mode, Trigger: trigger, Phase: "laden", StartedAt: time.Now().UTC()}
	a.setJob(uid, job)
	finish := func(phase string, errMsg *msg, plan *syncPlan, snap *discogsSnapshot) {
		a.updateJob(uid, job.ID, func(j *syncJob) {
			now := time.Now().UTC()
			j.Phase, j.Error, j.Plan, j.snap = phase, errMsg, plan, snap
			if phase != "vorschau" {
				j.FinishedAt = &now
			}
		})
	}

	da := a.getDiscogsAuth(ctx, uid)
	snap, err := a.fetchDiscogsSnapshot(withDiscogsLane(ctx, laneSync), da)
	if err != nil {
		m := msgOf(wrapCode("sync_load_failed", "Laden von Discogs fehlgeschlagen, es wurde nichts geändert", err))
		log.Printf("Discogs-Abgleich (%s): %s", uid, m.Text)
		a.recordSyncFailure(context.Background(), uid, mode, trigger, m)
		finish("fehler", &m, nil, nil)
		return
	}
	if !applyDirect {
		plan, err := buildPlan(ctx, a.db, uid, mode, snap, false, false)
		if err != nil {
			m := msgOf(wrapCode("sync_preview_failed", "Vorschau fehlgeschlagen", err))
			finish("fehler", &m, nil, nil)
			return
		}
		finish("vorschau", nil, plan, snap)
		return
	}
	a.updateJob(uid, job.ID, func(j *syncJob) { j.Phase = "einspielen" })
	plan, err := a.applyDiscogsSnapshot(ctx, uid, snap, applyOptions{Mode: mode, Trigger: trigger})
	if err != nil {
		m := msgOf(wrapCode("sync_apply_failed", "Einspielen fehlgeschlagen, es wurde nichts geändert", err))
		log.Printf("Discogs-Abgleich (%s): %s", uid, m.Text)
		a.recordSyncFailure(context.Background(), uid, mode, trigger, m)
		finish("fehler", &m, nil, nil)
		return
	}
	log.Printf("Discogs-Abgleich (%s, %s): %d neu, %d geändert, %d gelöscht, %d unklar", uid, trigger,
		len(plan.Creates), len(plan.Updates), len(plan.Deletes), len(plan.Issues))
	finish("fertig", nil, plan, nil)
}

// startDiscogsScheduler: alle 10 Minuten prüfen, ob ein Konto fällig ist
// (automatischer Abgleich eingeschaltet, letzter Lauf älter als 4 Stunden).
func (a *App) startDiscogsScheduler(ctx context.Context) {
	go func() {
		t := time.NewTicker(schedulerTick)
		defer t.Stop()
		for {
			a.discogsSchedulerTick(ctx, time.Now())
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (a *App) discogsSchedulerTick(ctx context.Context, now time.Time) {
	if _, err := a.db.Exec(ctx, `DELETE FROM trash_items WHERE created_at < $1`, now.Add(-trashRetention)); err != nil {
		log.Printf("Papierkorb aufräumen: %v", err)
	}
	if err := a.purgeExpiredCustomFields(ctx, now); err != nil {
		log.Printf("Eigene Felder aufräumen: %v", err)
	}
	if err := a.cleanupOutbox(ctx, now); err != nil {
		log.Printf("Warteschlange aufräumen: %v", err)
	}
	rows, err := a.db.Query(ctx, `
		SELECT s.user_id::text FROM discogs_sync_state s
		WHERE s.auto_enabled AND (s.last_run_at IS NULL OR s.last_run_at < $1)`, now.Add(-syncInterval))
	if err != nil {
		log.Printf("Discogs-Planer: %v", err)
		return
	}
	uids, err := collectStrings(rows)
	if err != nil {
		return
	}
	for _, uid := range uids {
		// Hält gerade die Warteschlange die Sperre: kurz warten, sonst beim
		// nächsten Durchlauf nachholen (last_run_at bleibt unverändert).
		lock := a.userLock(uid)
		if !lockWithin(ctx, lock, schedulerLockWait) {
			continue
		}
		jctx, cancel := context.WithTimeout(ctx, syncJobTimeout)
		a.runSyncJob(jctx, uid, syncModeSync, "auto", true, lock)
		cancel()
	}
}

// discardConfirmed: Bestätigungswort für „Alles verwerfen“ in einer der beiden
// Sprachen der Oberfläche (VERWERFEN / DISCARD).
func discardConfirmed(word string) bool {
	w := strings.TrimSpace(word)
	return w == "VERWERFEN" || w == "DISCARD"
}

// --- HTTP ---

type syncJobView struct {
	*syncJob
	Counts        map[string]int `json:"counts,omitempty"`
	DeleteBlocked *msg           `json:"delete_blocked,omitempty"`
	Fingerprint   string         `json:"fingerprint,omitempty"`
}

func planCounts(p *syncPlan) map[string]int {
	if p == nil {
		return nil
	}
	c := map[string]int{
		"discogs_total": p.DiscogsTotal, "local_total": p.LocalTotal,
		"creates": len(p.Creates), "updates": len(p.Updates), "unchanged": p.Unchanged,
		"deletes": len(p.Deletes), "local_only": len(p.LocalOnly), "issues": len(p.Issues),
		"changes": p.changeCount(),
		"waiting": len(p.Waiting), "pending_confirm": len(p.PendingConfirm),
		"write_held": p.WriteHeld,
	}
	if p.Wants != nil {
		c["wants_total"] = p.Wants.DiscogsTotal
		c["wants_creates"] = len(p.Wants.Creates)
		c["wants_updates"] = len(p.Wants.Updates)
		c["wants_deletes"] = len(p.Wants.Deletes)
		c["wants_local_only"] = p.Wants.LocalOnly
	}
	return c
}

func (a *App) handleSyncStatus(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	ctx := r.Context()
	da := a.getDiscogsAuth(ctx, uid)
	resp := map[string]any{
		"connected":    da.DiscogsUser != "" && (da.Mode == "oauth" || da.Mode == "user_token"),
		"discogs_user": da.DiscogsUser,
		"write_mode":   a.cfg.DiscogsWriteMode,
		"interval_h":   int(syncInterval.Hours()),
	}
	var auto bool
	var confirmed, lastRun, lastSuccess *time.Time
	var lastErr string
	var lastErrMsg []byte
	err := a.db.QueryRow(ctx, `SELECT auto_enabled, confirmed_at, last_run_at, last_success_at, last_error, last_error_msg FROM discogs_sync_state WHERE user_id = $1`, uid).
		Scan(&auto, &confirmed, &lastRun, &lastSuccess, &lastErr, &lastErrMsg)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "status_read_failed", "Status konnte nicht gelesen werden")
		return
	}
	resp["auto_enabled"] = auto
	resp["confirmed_at"] = confirmed
	resp["last_run_at"] = lastRun
	resp["last_success_at"] = lastSuccess
	resp["last_error"] = storedMsg(lastErrMsg, lastErr)
	resp["stale"] = lastSuccess == nil || time.Since(*lastSuccess) > syncStaleAfter
	if auto {
		next := time.Now()
		if lastRun != nil {
			next = lastRun.Add(syncInterval)
		}
		resp["next_auto_at"] = next.UTC()
	}
	if j := a.getJob(uid); j != nil {
		resp["job"] = syncJobView{syncJob: j, Counts: planCounts(j.Plan), DeleteBlocked: deleteBlocked(j.Plan), Fingerprint: fingerprint(j.Plan)}
	}
	var lr struct {
		Mode, Trigger, Status, Error string
		ErrorMsg                     []byte
		Finished                     *time.Time
		Summary                      []byte
	}
	if err := a.db.QueryRow(ctx, `SELECT mode, trigger, status, error, error_msg, finished_at, summary FROM discogs_sync_runs WHERE user_id = $1 ORDER BY started_at DESC LIMIT 1`, uid).
		Scan(&lr.Mode, &lr.Trigger, &lr.Status, &lr.Error, &lr.ErrorMsg, &lr.Finished, &lr.Summary); err == nil {
		var p syncPlan
		_ = json.Unmarshal(lr.Summary, &p)
		lrv := map[string]any{"mode": lr.Mode, "trigger": lr.Trigger, "status": lr.Status, "error": storedMsg(lr.ErrorMsg, lr.Error), "finished_at": lr.Finished}
		if lr.Status == "ok" {
			lrv["counts"] = planCounts(&p)
			lrv["delete_blocked"] = p.DeleteBlocked
			if p.Wants != nil {
				lrv["wants_delete_blocked"] = p.Wants.DeleteBlocked
			}
		}
		resp["last_run"] = lrv
	}
	// Felddefinitionen und Zuordnung (keine festen IDs)
	defs := []map[string]any{}
	if rows, err := a.db.Query(ctx, `SELECT field_id, name, field_type FROM discogs_fields WHERE user_id = $1 ORDER BY position, field_id`, uid); err == nil {
		var fields []dcField
		for rows.Next() {
			var f dcField
			if rows.Scan(&f.ID, &f.Name, &f.Type) == nil {
				fields = append(fields, f)
				defs = append(defs, map[string]any{"id": f.ID, "name": f.Name, "type": f.Type})
			}
		}
		rows.Close()
		um, _ := loadUserFieldMap(ctx, a.db, uid)
		if len(fields) > 0 {
			resp["field_map"] = resolveFieldMap(fields, um)
		}
		resp["user_field_map"] = um
	}
	resp["fields"] = defs
	folders := []map[string]any{}
	if rows, err := a.db.Query(ctx, `SELECT folder_id, name, item_count FROM discogs_folders WHERE user_id = $1 ORDER BY folder_id`, uid); err == nil {
		for rows.Next() {
			var id, cnt int
			var name string
			if rows.Scan(&id, &name, &cnt) == nil {
				folders = append(folders, map[string]any{"id": id, "name": name, "count": cnt})
			}
		}
		rows.Close()
	}
	resp["folders"] = folders
	writeJSON(w, http.StatusOK, resp)
}

func deleteBlocked(p *syncPlan) *msg {
	if p == nil {
		return nil
	}
	return p.DeleteBlocked
}

func fingerprint(p *syncPlan) string {
	if p == nil {
		return ""
	}
	return p.Fingerprint
}

func (a *App) handleSyncPlan(w http.ResponseWriter, r *http.Request) {
	j := a.getJob(getUserID(r))
	if j == nil || j.Plan == nil {
		writeError(w, http.StatusNotFound, "sync_no_preview", "Keine Vorschau vorhanden")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job_id": j.ID, "phase": j.Phase, "plan": j.Plan})
}

func validMode(m string) bool {
	return m == syncModeSync || m == syncModeReimport || m == syncModeDiscard
}

func (a *App) handleSyncPreview(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		Mode string `json:"mode"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Mode == "" {
		req.Mode = syncModeSync
	}
	if !validMode(req.Mode) {
		writeError(w, http.StatusBadRequest, "sync_mode_unknown", "Unbekannte Art des Abgleichs")
		return
	}
	da := a.getDiscogsAuth(r.Context(), uid)
	if da.DiscogsUser == "" || (da.Mode != "oauth" && da.Mode != "user_token") {
		writeError(w, http.StatusBadRequest, "discogs_connect_first", "Bitte zuerst Discogs verbinden")
		return
	}
	// Nur „Neu einlesen“ ist gesperrt; „Alles verwerfen“ leert die Warteschlange.
	if req.Mode == syncModeReimport {
		if n, err := a.pendingDiscogsWrites(r.Context(), uid); err != nil || n > 0 {
			writeError(w, http.StatusConflict, "reimport_locked", "Neu einlesen ist gesperrt, solange ungesendete Änderungen warten.")
			return
		}
	}
	lock := a.userLock(uid)
	if !lockWithin(r.Context(), lock, handlerLockWait) {
		writeErrorErr(w, http.StatusConflict, "sync_busy", errSyncBusy)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncJobTimeout)
		defer cancel()
		a.runSyncJob(ctx, uid, req.Mode, "manual", false, lock)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// handleSyncRun: „Jetzt abgleichen“ ohne Vorschau. Erst erlaubt, wenn eine Vorschau bestätigt wurde.
func (a *App) handleSyncRun(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var auto bool
	_ = a.db.QueryRow(r.Context(), `SELECT auto_enabled FROM discogs_sync_state WHERE user_id = $1`, uid).Scan(&auto)
	if !auto {
		writeError(w, http.StatusConflict, "sync_preview_required", "Bitte zuerst eine Vorschau erstellen und bestätigen.")
		return
	}
	lock := a.userLock(uid)
	if !lockWithin(r.Context(), lock, handlerLockWait) {
		writeErrorErr(w, http.StatusConflict, "sync_busy", errSyncBusy)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncJobTimeout)
		defer cancel()
		a.runSyncJob(ctx, uid, syncModeSync, "manual", true, lock)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

func (a *App) handleSyncApply(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		JobID          string `json:"job_id"`
		Fingerprint    string `json:"fingerprint"`
		ConfirmDeletes bool   `json:"confirm_deletes"`
		ConfirmPending bool   `json:"confirm_pending"`
		ConfirmWord    string `json:"confirm_word"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Ungültige Anfrage")
		return
	}
	lock := a.userLock(uid)
	if !lockWithin(r.Context(), lock, handlerLockWait) {
		writeErrorErr(w, http.StatusConflict, "sync_busy", errSyncBusy)
		return
	}
	defer lock.Unlock()

	j := a.getJob(uid)
	if j == nil || j.ID != req.JobID || j.Phase != "vorschau" || j.snap == nil || j.Plan == nil {
		writeError(w, http.StatusConflict, "sync_preview_mismatch", "Keine passende Vorschau. Bitte neu erstellen.")
		return
	}
	if time.Since(j.snap.FetchedAt) > previewMaxAge {
		writeError(w, http.StatusConflict, "sync_preview_expired", "Die Vorschau ist älter als 30 Minuten. Bitte neu erstellen.")
		return
	}
	if j.Mode == syncModeDiscard && !discardConfirmed(req.ConfirmWord) {
		writeError(w, http.StatusBadRequest, "discard_confirm_required", "Zum Bestätigen bitte VERWERFEN eintippen.")
		return
	}
	if j.Mode == syncModeReimport {
		if n, err := a.pendingDiscogsWrites(r.Context(), uid); err != nil || n > 0 {
			writeError(w, http.StatusConflict, "reimport_locked", "Neu einlesen ist gesperrt, solange ungesendete Änderungen warten.")
			return
		}
	}
	// Sicherung vorher, sonst Abbruch
	backupKind := map[string]string{syncModeSync: "abgleich", syncModeReimport: "neueinlesen", syncModeDiscard: "verwerfen"}[j.Mode]
	name, err := a.writeBeforeBackup(r.Context(), uid, time.Now(), backupKind)
	if err != nil {
		log.Printf("BACKUP FEHLER vor Discogs-%s (%s): %v", j.Mode, uid, err)
		writeError(w, http.StatusInternalServerError, "sync_backup_failed", "Die Sicherung vorher ist fehlgeschlagen. Es wurde nichts geändert.")
		return
	}
	a.updateJob(uid, j.ID, func(x *syncJob) { x.Phase = "einspielen" })
	plan, err := a.applyDiscogsSnapshot(r.Context(), uid, j.snap, applyOptions{
		Mode: j.Mode, Trigger: "manual", ExpectedFingerprint: req.Fingerprint,
		ConfirmDeletes: req.ConfirmDeletes, ConfirmPending: req.ConfirmPending, EnableAuto: true,
	})
	if err != nil {
		a.updateJob(uid, j.ID, func(x *syncJob) { x.Phase = "vorschau" })
		status := http.StatusInternalServerError
		if errors.Is(err, errPlanChanged) || errors.Is(err, errDiscardEmpty) {
			status = http.StatusConflict
		}
		log.Printf("Discogs-%s (%s) fehlgeschlagen: %v", j.Mode, uid, err)
		writeErrorErr(w, status, "sync_apply_failed", err)
		return
	}
	now := time.Now().UTC()
	a.updateJob(uid, j.ID, func(x *syncJob) { x.Phase, x.Plan, x.snap, x.FinishedAt = "fertig", plan, nil, &now })
	writeJSON(w, http.StatusOK, map[string]any{"applied": true, "counts": planCounts(plan), "backup": name})
}

func (a *App) handleSyncDecision(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		InstanceID int64  `json:"instance_id"`
		ItemID     string `json:"item_id"` // leer = als neues Exemplar anlegen
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.InstanceID <= 0 {
		writeError(w, http.StatusBadRequest, "match_invalid", "Ungültige Zuordnung")
		return
	}
	var item any
	if req.ItemID != "" {
		var exists bool
		_ = a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM collection_items WHERE id::text = $1 AND user_id = $2)`, req.ItemID, uid).Scan(&exists)
		if !exists {
			writeError(w, http.StatusNotFound, "record_not_found", "Exemplar nicht gefunden")
			return
		}
		item = req.ItemID
	}
	if _, err := a.db.Exec(r.Context(), `
		INSERT INTO discogs_match_decisions (user_id, instance_id, item_id) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, instance_id) DO UPDATE SET item_id = EXCLUDED.item_id, created_at = NOW()`, uid, req.InstanceID, item); err != nil {
		writeError(w, http.StatusInternalServerError, "match_save_failed", "Zuordnung konnte nicht gespeichert werden")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true})
}

func (a *App) handleSetFieldMap(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req map[string]int
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "match_invalid", "Ungültige Zuordnung")
		return
	}
	clean := map[string]int{}
	for _, role := range []string{"media", "sleeve", "notes"} {
		if v := req[role]; v > 0 {
			clean[role] = v
		}
	}
	// Solange Änderungen an Zustand oder Notizen offen sind, bleibt die
	// Zuordnung, damit Senden und Abgleich dasselbe Feld meinen.
	var open int
	_ = a.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.epoch = u.discogs_write_epoch AND o.kind IN ('media','sleeve','notes') AND o.state IN `+outboxOpenStates, uid).Scan(&open)
	if open > 0 {
		writeError(w, http.StatusConflict, "field_map_outbox_open", "Die Feldzuordnung lässt sich erst ändern, wenn keine Änderungen an Zustand oder Notizen mehr warten.")
		return
	}
	if _, err := a.db.Exec(r.Context(), `UPDATE users SET discogs_field_map = $1::jsonb, updated_at = NOW() WHERE id = $2`, jsonText(clean), uid); err != nil {
		writeError(w, http.StatusInternalServerError, "match_save_failed", "Zuordnung konnte nicht gespeichert werden")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"field_map": clean})
}

// --- Papierkorb ---

func (a *App) handleListTrash(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(), `
		SELECT id::text, kind, label, reason, reason_msg, created_at FROM trash_items WHERE user_id = $1 ORDER BY created_at DESC`, getUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "trash_read_failed", "Papierkorb konnte nicht gelesen werden")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, kind, label, reason string
		var reasonMsg []byte
		var created time.Time
		if rows.Scan(&id, &kind, &label, &reason, &reasonMsg, &created) == nil {
			out = append(out, map[string]any{
				"id": id, "kind": kind, "label": label, "reason": storedMsg(reasonMsg, reason),
				"deleted_at": created.UTC(), "expires_at": created.Add(trashRetention).UTC(),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "retention_days": int(trashRetention.Hours() / 24)})
}

// Fehler beim Zurückholen aus dem Papierkorb.
var (
	errTrashNotFound       = errCode("trash_not_found", "Eintrag nicht gefunden")
	errTrashCorrupt        = errCode("trash_corrupt", "Eintrag beschädigt")
	errTrashConflict       = errCode("trash_restore_conflict", "Wiederherstellen nicht möglich (Eintrag existiert bereits?)")
	errTrashPhotos         = errors.New("Foto-Zeilen ungültig")
	errTrashInstanceExists = errCode("trash_instance_exists", "Dieses Discogs-Exemplar ist schon in der Sammlung, etwa weil der Abgleich es neu angelegt hat. Es wird kein zweites angelegt.")
)

// handleRestoreTrash legt einen Eintrag wieder an (restoreTrashItem).
func (a *App) handleRestoreTrash(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(r.Context())
	if err := restoreTrashItem(r.Context(), tx, uid, r.PathValue("id")); err != nil {
		writeTrashRestoreError(w, uid, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": true})
}

// writeTrashRestoreError: Fehler aus restoreTrashItem als Antwort.
func writeTrashRestoreError(w http.ResponseWriter, uid string, err error) {
	switch {
	case errors.Is(err, errTrashNotFound):
		writeErrorErr(w, http.StatusNotFound, "trash_not_found", errTrashNotFound)
	case errors.Is(err, errTrashCorrupt):
		writeErrorErr(w, http.StatusConflict, "trash_corrupt", errTrashCorrupt)
	case errors.Is(err, errTrashPhotos):
		writeErrorErr(w, http.StatusConflict, "trash_corrupt", err)
	case errors.Is(err, errOutboxBusy):
		writeErrorErr(w, http.StatusConflict, "record_outbox_busy", errOutboxBusy)
	case errors.Is(err, errTrashInstanceExists):
		writeErrorErr(w, http.StatusConflict, "trash_instance_exists", errTrashInstanceExists)
	case errors.Is(err, errTrashWantExists):
		writeErrorErr(w, http.StatusConflict, "trash_want_exists", errTrashWantExists)
	case errors.Is(err, errTrashConflict):
		log.Printf("Papierkorb wiederherstellen (%s): %v", uid, err)
		writeErrorErr(w, http.StatusConflict, "trash_restore_conflict", errTrashConflict)
	default:
		log.Printf("Papierkorb wiederherstellen (%s): %v", uid, err)
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
	}
}

// restoreTrashItem holt einen Eintrag in der übergebenen Transaktion aus dem
// Papierkorb, samt Fotos. Verknüpfte Exemplare: War das Löschen bei Discogs
// eingereiht und noch nicht gesendet, wird der Eintrag verworfen und das
// Exemplar bleibt verknüpft. Sonst (bei Discogs gelöscht oder dort
// verschwunden) kommt es nur lokal zurück, erneutes Hinzufügen nur auf
// Knopfdruck. Steht dieselbe instance_id schon in der Sammlung, wird
// abgelehnt statt ein zweites Exemplar anzulegen. Nicht verknüpfte behalten
// ihren bisherigen Status.
func restoreTrashItem(ctx context.Context, tx pgx.Tx, uid, trashID string) error {
	var kind string
	var data []byte
	err := tx.QueryRow(ctx, `SELECT kind, data FROM trash_items WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, trashID, uid).Scan(&kind, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return errTrashNotFound
	}
	if err != nil {
		return err
	}
	var d struct {
		Item   json.RawMessage              `json:"item"`
		Photos []map[string]json.RawMessage `json:"photos"`
	}
	var itemMeta struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &d); err != nil || json.Unmarshal(d.Item, &itemMeta) != nil || itemMeta.ID == "" {
		return errTrashCorrupt
	}
	// Foto-Zeilen gehören immer zu diesem Konto und diesem Exemplar.
	if err := sanitizePhotoRows(uid, itemMeta.ID, d.Photos); err != nil {
		return fmt.Errorf("%w: %w", errTrashPhotos, err)
	}
	switch kind {
	case "collection_item":
		var inst struct {
			InstanceID *int64 `json:"discogs_instance_id"`
		}
		_ = json.Unmarshal(d.Item, &inst)
		keepLink := false
		if inst.InstanceID != nil {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM collection_items WHERE user_id = $1 AND discogs_instance_id = $2)`,
				uid, *inst.InstanceID).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return errTrashInstanceExists
			}
			if keepLink, err = restoreRemoveState(ctx, tx, uid, *inst.InstanceID); err != nil {
				return err
			}
		}
		if keepLink {
			_, err = tx.Exec(ctx, `
				INSERT INTO collection_items SELECT * FROM jsonb_populate_record(NULL::collection_items,
					$1::jsonb || jsonb_build_object('user_id', $2::text, 'updated_at', NOW(), 'custom_values', `+trashCustomValuesSQL+`))`, string(d.Item), uid)
		} else {
			_, err = tx.Exec(ctx, `
				INSERT INTO collection_items SELECT * FROM jsonb_populate_record(NULL::collection_items,
					$1::jsonb || jsonb_build_object('user_id', $2::text, 'discogs_instance_id', NULL, 'updated_at', NOW(), 'custom_values', `+trashCustomValuesSQL+`,
						'discogs_local_only_since', CASE WHEN $1::jsonb->>'discogs_instance_id' IS NOT NULL THEN to_jsonb(NOW()) ELSE $1::jsonb->'discogs_local_only_since' END))`,
				string(d.Item), uid)
		}
		if err == nil {
			// Werte endgültig gelöschter Felder und Optionen verwerfen.
			err = pruneCustomValues(ctx, tx, uid, itemMeta.ID)
		}
		if err == nil && len(d.Photos) > 0 {
			ph, _ := json.Marshal(d.Photos)
			_, err = tx.Exec(ctx, `INSERT INTO item_photos SELECT * FROM jsonb_populate_recordset(NULL::item_photos, $1::jsonb)`, string(ph))
		}
	case "wantlist_item":
		// War das Entfernen bei Discogs eingereiht und noch nicht gesendet:
		// verwerfen, der Eintrag bleibt mit Discogs verknüpft. Sonst nur lokal.
		// Steht das Release schon auf der Wantlist, kein zweiter Eintrag.
		var want struct {
			ReleaseID *int64 `json:"discogs_release_id"`
		}
		_ = json.Unmarshal(d.Item, &want)
		keepLink := false
		if want.ReleaseID != nil && *want.ReleaseID > 0 {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM wantlist_items WHERE user_id = $1 AND discogs_release_id = $2)`,
				uid, *want.ReleaseID).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return errTrashWantExists
			}
			if keepLink, err = restoreWantRemoveState(ctx, tx, uid, *want.ReleaseID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO wantlist_items SELECT * FROM jsonb_populate_record(NULL::wantlist_items,
				$1::jsonb || jsonb_build_object('user_id', $2::text, 'updated_at', NOW())
					|| CASE WHEN $3 THEN '{}'::jsonb ELSE jsonb_build_object('discogs_synced_at', NULL) END)`,
			string(d.Item), uid, keepLink)
	default:
		err = errors.New("unbekannte Art")
	}
	if err != nil {
		return fmt.Errorf("%w: %v", errTrashConflict, err)
	}
	_, err = tx.Exec(ctx, `DELETE FROM trash_items WHERE id::text = $1 AND user_id = $2`, trashID, uid)
	return err
}

// discogsLockedMessage: Zustand, Notizen, Bewertung und Ordner von Exemplaren
// mit instance_id gehören bis Phase 3 Discogs und sind nur lesbar.
const discogsLockedMessage = "Zustand, Notizen, Land, Format und Tracklist dieses Exemplars kommen von Discogs und sind hier nur lesbar. Zustand und Notizen lassen sich ändern, wenn das Schreiben zu Discogs eingeschaltet ist."

// handleSetDiscogsStatus: nicht verknüpftes Exemplar auf „wartet auf Discogs“
// (pending) oder dauerhaft „nur lokal“ (local) stellen.
func (a *App) handleSetDiscogsStatus(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Ungültige Anfrage")
		return
	}
	var q string
	switch req.Status {
	case "pending":
		q = `UPDATE collection_items SET discogs_pending_since = NOW(), discogs_keep_local = FALSE, discogs_local_only_since = NULL, updated_at = NOW()
			WHERE id::text = $1 AND user_id = $2 AND discogs_instance_id IS NULL`
	case "local":
		q = `UPDATE collection_items SET discogs_keep_local = TRUE, discogs_pending_since = NULL, updated_at = NOW()
			WHERE id::text = $1 AND user_id = $2 AND discogs_instance_id IS NULL`
	default:
		writeError(w, http.StatusBadRequest, "status_invalid", "Status muss pending oder local sein")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(r.Context())
	// „Nur lokal“: ein noch nicht gesendetes Hinzufügen wird verworfen; läuft
	// das Senden schon, erst den Ausgang klären (geprüft mit Sperre).
	if req.Status == "local" {
		busy, err := lockAddForItem(r.Context(), tx, uid, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "Fehler")
			return
		}
		if busy {
			writeErrorErr(w, http.StatusConflict, "record_add_in_progress", errAddInProgress)
			return
		}
	}
	tag, err := tx.Exec(r.Context(), q, id, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusConflict, "record_not_found_or_linked", "Exemplar nicht gefunden oder bereits mit Discogs verknüpft")
		return
	}
	if req.Status == "local" {
		if err := cancelPendingAdd(r.Context(), tx, uid, id, newMsg("outbox_keep_local", "auf „nur lokal“ gestellt, nichts gesendet")); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "Fehler")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": req.Status})
}
