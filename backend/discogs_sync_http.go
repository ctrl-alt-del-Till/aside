package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Abgleich-Jobs, HTTP-Endpunkte, Planer (alle 4 Stunden) und Papierkorb.

const (
	syncInterval       = 4 * time.Hour
	syncStaleAfter     = 6 * time.Hour // Discogs-Inhalte höchstens 6 Stunden alt
	previewMaxAge      = 30 * time.Minute
	trashRetention     = 30 * 24 * time.Hour
	schedulerTick      = 10 * time.Minute
	syncJobTimeout     = 15 * time.Minute
	discardConfirmWord = "VERWERFEN"
)

type syncJob struct {
	ID         string     `json:"id"`
	Mode       string     `json:"mode"`
	Trigger    string     `json:"trigger"`
	Phase      string     `json:"phase"` // laden, vorschau, einspielen, fertig, fehler
	Error      string     `json:"error"`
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

var errSyncBusy = errors.New("Es läuft bereits ein Abgleich, ein Neueinlesen oder eine Wiederherstellung.")

func (a *App) recordSyncFailure(ctx context.Context, uid, mode, trigger, msg string) {
	_, _ = a.db.Exec(ctx, `
		INSERT INTO discogs_sync_state (user_id, last_run_at, last_error, updated_at) VALUES ($1, NOW(), $2, NOW())
		ON CONFLICT (user_id) DO UPDATE SET last_run_at = NOW(), last_error = $2, updated_at = NOW()`, uid, msg)
	_ = recordSyncRun(ctx, a.db, uid, mode, trigger, "fehler", nil, msg)
}

// runSyncJob lädt alle Daten von Discogs. applyDirect=false erzeugt nur eine
// Vorschau, applyDirect=true spielt sofort ein (automatischer Lauf).
// Die Funktion blockiert; Aufrufer starten sie bei Bedarf in einer Goroutine.
func (a *App) runSyncJob(ctx context.Context, uid, mode, trigger string, applyDirect bool, lock *sync.Mutex) {
	defer lock.Unlock()
	job := &syncJob{ID: newJobID(), Mode: mode, Trigger: trigger, Phase: "laden", StartedAt: time.Now().UTC()}
	a.setJob(uid, job)
	finish := func(phase, errText string, plan *syncPlan, snap *discogsSnapshot) {
		a.updateJob(uid, job.ID, func(j *syncJob) {
			now := time.Now().UTC()
			j.Phase, j.Error, j.Plan, j.snap = phase, errText, plan, snap
			if phase != "vorschau" {
				j.FinishedAt = &now
			}
		})
	}

	da := a.getDiscogsAuth(ctx, uid)
	snap, err := a.fetchDiscogsSnapshot(withDiscogsLane(ctx, laneSync), da)
	if err != nil {
		msg := "Laden von Discogs fehlgeschlagen, es wurde nichts geändert: " + err.Error()
		log.Printf("Discogs-Abgleich (%s): %s", uid, msg)
		a.recordSyncFailure(context.Background(), uid, mode, trigger, msg)
		finish("fehler", msg, nil, nil)
		return
	}
	if !applyDirect {
		plan, err := buildPlan(ctx, a.db, uid, mode, snap, false, false)
		if err != nil {
			finish("fehler", "Vorschau fehlgeschlagen: "+err.Error(), nil, nil)
			return
		}
		finish("vorschau", "", plan, snap)
		return
	}
	a.updateJob(uid, job.ID, func(j *syncJob) { j.Phase = "einspielen" })
	plan, err := a.applyDiscogsSnapshot(ctx, uid, snap, applyOptions{Mode: mode, Trigger: trigger})
	if err != nil {
		msg := "Einspielen fehlgeschlagen, es wurde nichts geändert: " + err.Error()
		log.Printf("Discogs-Abgleich (%s): %s", uid, msg)
		a.recordSyncFailure(context.Background(), uid, mode, trigger, msg)
		finish("fehler", msg, nil, nil)
		return
	}
	log.Printf("Discogs-Abgleich (%s, %s): %d neu, %d geändert, %d gelöscht, %d unklar", uid, trigger,
		len(plan.Creates), len(plan.Updates), len(plan.Deletes), len(plan.Issues))
	finish("fertig", "", plan, nil)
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
		lock := a.userLock(uid)
		if !lock.TryLock() {
			continue
		}
		jctx, cancel := context.WithTimeout(ctx, syncJobTimeout)
		a.runSyncJob(jctx, uid, syncModeSync, "auto", true, lock)
		cancel()
	}
}

// --- HTTP ---

type syncJobView struct {
	*syncJob
	Counts        map[string]int `json:"counts,omitempty"`
	DeleteBlocked string         `json:"delete_blocked,omitempty"`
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
	err := a.db.QueryRow(ctx, `SELECT auto_enabled, confirmed_at, last_run_at, last_success_at, last_error FROM discogs_sync_state WHERE user_id = $1`, uid).
		Scan(&auto, &confirmed, &lastRun, &lastSuccess, &lastErr)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "Status konnte nicht gelesen werden")
		return
	}
	resp["auto_enabled"] = auto
	resp["confirmed_at"] = confirmed
	resp["last_run_at"] = lastRun
	resp["last_success_at"] = lastSuccess
	resp["last_error"] = lastErr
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
		Finished                     *time.Time
		Summary                      []byte
	}
	if err := a.db.QueryRow(ctx, `SELECT mode, trigger, status, error, finished_at, summary FROM discogs_sync_runs WHERE user_id = $1 ORDER BY started_at DESC LIMIT 1`, uid).
		Scan(&lr.Mode, &lr.Trigger, &lr.Status, &lr.Error, &lr.Finished, &lr.Summary); err == nil {
		var p syncPlan
		_ = json.Unmarshal(lr.Summary, &p)
		lrv := map[string]any{"mode": lr.Mode, "trigger": lr.Trigger, "status": lr.Status, "error": lr.Error, "finished_at": lr.Finished}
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

func deleteBlocked(p *syncPlan) string {
	if p == nil {
		return ""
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
		writeError(w, http.StatusNotFound, "Keine Vorschau vorhanden")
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
		writeError(w, http.StatusBadRequest, "Unbekannte Art des Abgleichs")
		return
	}
	da := a.getDiscogsAuth(r.Context(), uid)
	if da.DiscogsUser == "" || (da.Mode != "oauth" && da.Mode != "user_token") {
		writeError(w, http.StatusBadRequest, "Bitte zuerst Discogs verbinden")
		return
	}
	if req.Mode != syncModeSync {
		if n, err := a.pendingDiscogsWrites(r.Context(), uid); err != nil || n > 0 {
			writeError(w, http.StatusConflict, "Neu einlesen ist gesperrt, solange ungesendete Änderungen warten.")
			return
		}
	}
	lock := a.userLock(uid)
	if !lock.TryLock() {
		writeError(w, http.StatusConflict, errSyncBusy.Error())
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
		writeError(w, http.StatusConflict, "Bitte zuerst eine Vorschau erstellen und bestätigen.")
		return
	}
	lock := a.userLock(uid)
	if !lock.TryLock() {
		writeError(w, http.StatusConflict, errSyncBusy.Error())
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
		writeError(w, http.StatusBadRequest, "Ungültige Anfrage")
		return
	}
	lock := a.userLock(uid)
	if !lock.TryLock() {
		writeError(w, http.StatusConflict, errSyncBusy.Error())
		return
	}
	defer lock.Unlock()

	j := a.getJob(uid)
	if j == nil || j.ID != req.JobID || j.Phase != "vorschau" || j.snap == nil || j.Plan == nil {
		writeError(w, http.StatusConflict, "Keine passende Vorschau. Bitte neu erstellen.")
		return
	}
	if time.Since(j.snap.FetchedAt) > previewMaxAge {
		writeError(w, http.StatusConflict, "Die Vorschau ist älter als 30 Minuten. Bitte neu erstellen.")
		return
	}
	if j.Mode == syncModeDiscard && req.ConfirmWord != discardConfirmWord {
		writeError(w, http.StatusBadRequest, "Zum Bestätigen bitte VERWERFEN eintippen.")
		return
	}
	if j.Mode != syncModeSync {
		if n, err := a.pendingDiscogsWrites(r.Context(), uid); err != nil || n > 0 {
			writeError(w, http.StatusConflict, "Neu einlesen ist gesperrt, solange ungesendete Änderungen warten.")
			return
		}
	}
	// Sicherung vorher, sonst Abbruch
	backupKind := map[string]string{syncModeSync: "abgleich", syncModeReimport: "neueinlesen", syncModeDiscard: "verwerfen"}[j.Mode]
	name, err := a.writeBeforeBackup(r.Context(), uid, time.Now(), backupKind)
	if err != nil {
		log.Printf("BACKUP FEHLER vor Discogs-%s (%s): %v", j.Mode, uid, err)
		writeError(w, http.StatusInternalServerError, "Die Sicherung vorher ist fehlgeschlagen. Es wurde nichts geändert.")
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
		writeError(w, status, err.Error())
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
		writeError(w, http.StatusBadRequest, "Ungültige Zuordnung")
		return
	}
	var item any
	if req.ItemID != "" {
		var exists bool
		_ = a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM collection_items WHERE id::text = $1 AND user_id = $2)`, req.ItemID, uid).Scan(&exists)
		if !exists {
			writeError(w, http.StatusNotFound, "Exemplar nicht gefunden")
			return
		}
		item = req.ItemID
	}
	if _, err := a.db.Exec(r.Context(), `
		INSERT INTO discogs_match_decisions (user_id, instance_id, item_id) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, instance_id) DO UPDATE SET item_id = EXCLUDED.item_id, created_at = NOW()`, uid, req.InstanceID, item); err != nil {
		writeError(w, http.StatusInternalServerError, "Zuordnung konnte nicht gespeichert werden")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true})
}

func (a *App) handleSetFieldMap(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req map[string]int
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Ungültige Zuordnung")
		return
	}
	clean := map[string]int{}
	for _, role := range []string{"media", "sleeve", "notes"} {
		if v := req[role]; v > 0 {
			clean[role] = v
		}
	}
	if _, err := a.db.Exec(r.Context(), `UPDATE users SET discogs_field_map = $1::jsonb, updated_at = NOW() WHERE id = $2`, jsonText(clean), uid); err != nil {
		writeError(w, http.StatusInternalServerError, "Zuordnung konnte nicht gespeichert werden")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"field_map": clean})
}

// handleDiscogsImportRemoved: alte Import-, Push- und Zustandsabgleich-Endpunkte.
func (a *App) handleDiscogsImportRemoved(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusGone, "Abgeschaltet: ersetzt durch den Discogs-Abgleich in den Einstellungen.")
}

// --- Papierkorb ---

func (a *App) handleListTrash(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(), `
		SELECT id::text, kind, label, reason, created_at FROM trash_items WHERE user_id = $1 ORDER BY created_at DESC`, getUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Papierkorb konnte nicht gelesen werden")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, kind, label, reason string
		var created time.Time
		if rows.Scan(&id, &kind, &label, &reason, &created) == nil {
			out = append(out, map[string]any{
				"id": id, "kind": kind, "label": label, "reason": reason,
				"deleted_at": created.UTC(), "expires_at": created.Add(trashRetention).UTC(),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "retention_days": int(trashRetention.Hours() / 24)})
}

// handleRestoreTrash legt einen Eintrag wieder an. Verknüpfte Exemplare
// verlieren dabei die instance_id und gelten als „nicht bei Discogs“, sonst
// würde der nächste Abgleich sie wieder löschen. Nicht verknüpfte behalten
// ihren bisherigen Status.
func (a *App) handleRestoreTrash(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Fehler")
		return
	}
	defer tx.Rollback(r.Context())
	var kind string
	var data []byte
	if err := tx.QueryRow(r.Context(), `SELECT kind, data FROM trash_items WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, id, uid).Scan(&kind, &data); err != nil {
		writeError(w, http.StatusNotFound, "Eintrag nicht gefunden")
		return
	}
	var d struct {
		Item   json.RawMessage   `json:"item"`
		Photos []json.RawMessage `json:"photos"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		writeError(w, http.StatusInternalServerError, "Eintrag beschädigt")
		return
	}
	switch kind {
	case "collection_item":
		_, err = tx.Exec(r.Context(), `
			INSERT INTO collection_items SELECT * FROM jsonb_populate_record(NULL::collection_items,
				$1::jsonb || jsonb_build_object('user_id', $2::text, 'discogs_instance_id', NULL, 'updated_at', NOW(),
					'discogs_local_only_since', CASE WHEN $1::jsonb->>'discogs_instance_id' IS NOT NULL THEN to_jsonb(NOW()) ELSE $1::jsonb->'discogs_local_only_since' END))`,
			string(d.Item), uid)
		if err == nil && len(d.Photos) > 0 {
			ph, _ := json.Marshal(d.Photos)
			_, err = tx.Exec(r.Context(), `INSERT INTO item_photos SELECT * FROM jsonb_populate_recordset(NULL::item_photos, $1::jsonb)`, string(ph))
		}
	case "wantlist_item":
		_, err = tx.Exec(r.Context(), `
			INSERT INTO wantlist_items SELECT * FROM jsonb_populate_record(NULL::wantlist_items,
				$1::jsonb || jsonb_build_object('user_id', $2::text, 'discogs_synced_at', NULL, 'updated_at', NOW()))`,
			string(d.Item), uid)
	default:
		err = errors.New("unbekannte Art")
	}
	if err != nil {
		log.Printf("Papierkorb wiederherstellen (%s): %v", uid, err)
		writeError(w, http.StatusConflict, "Wiederherstellen nicht möglich (Eintrag existiert bereits?)")
		return
	}
	if _, err := tx.Exec(r.Context(), `DELETE FROM trash_items WHERE id::text = $1 AND user_id = $2`, id, uid); err != nil {
		writeError(w, http.StatusInternalServerError, "Fehler")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "Fehler")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": true})
}

// discogsLockedMessage: Zustand, Notizen, Bewertung und Ordner von Exemplaren
// mit instance_id gehören bis Phase 3 Discogs und sind nur lesbar.
const discogsLockedMessage = "Zustand, Notizen, Land, Format und Tracklist dieses Exemplars kommen von Discogs und sind hier nur lesbar."

// handleSetDiscogsStatus: nicht verknüpftes Exemplar auf „wartet auf Discogs“
// (pending) oder dauerhaft „nur lokal“ (local) stellen.
func (a *App) handleSetDiscogsStatus(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Ungültige Anfrage")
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
		writeError(w, http.StatusBadRequest, "Status muss pending oder local sein")
		return
	}
	tag, err := a.db.Exec(r.Context(), q, id, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Fehler")
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusConflict, "Exemplar nicht gefunden oder bereits mit Discogs verknüpft")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": req.Status})
}
