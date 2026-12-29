package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Sicherungsdateien: tägliche Sicherung, Ordner je Benutzer, Aufräumen,
// Statusanzeige und HTTP-Endpunkte für Export, Liste, Download und
// Wiederherstellung.

const (
	backupRetentionDays = 30
	backupKeepMinDaily  = 7
	backupHour          = 3
	backupMinute        = 30
)

var backupLocation = mustLoadLocation("Europe/Berlin")

var (
	uuidRe        = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	dailyBackupRe = regexp.MustCompile(`^aside-(\d{4}-\d{2}-\d{2})\.(csv|json)$`)
	// Sicherungen vor einer Änderung: Wiederherstellung, Abgleich, Neueinlesen, Verwerfen
	prerestoreBackRe = regexp.MustCompile(`^aside-vor-(wiederherstellung|abgleich|neueinlesen|verwerfen)-(\d{4}-\d{2}-\d{2})-(\d{6})\.json$`)
)

type backupKind string

const (
	backupKindDaily      backupKind = "daily"
	backupKindPreRestore backupKind = "pre-restore"
)

// classifyBackupName prüft einen Dateinamen streng. Nur so benannte Dateien
// werden gelistet, ausgeliefert oder aufgeräumt.
func classifyBackupName(name string) (kind backupKind, date time.Time, ok bool) {
	if m := dailyBackupRe.FindStringSubmatch(name); m != nil {
		d, err := time.ParseInLocation("2006-01-02", m[1], backupLocation)
		if err != nil {
			return "", time.Time{}, false
		}
		return backupKindDaily, d, true
	}
	if m := prerestoreBackRe.FindStringSubmatch(name); m != nil {
		d, err := time.ParseInLocation("2006-01-02 150405", m[2]+" "+m[3], backupLocation)
		if err != nil {
			return "", time.Time{}, false
		}
		return backupKindPreRestore, d, true
	}
	return "", time.Time{}, false
}

// backupState hält das Ergebnis der letzten Prüfung und des letzten Laufs.
type backupState struct {
	mu          sync.Mutex
	dirOK       bool
	dirErr      *msg
	lastRunAt   time.Time
	lastRunErrs map[string]msg // user_id -> Fehler
	nextRunAt   time.Time
	runMu       sync.Mutex
}

func (a *App) backups() *backupState {
	return a.backupState
}

func (a *App) userBackupDir(uid string) (string, error) {
	if !uuidRe.MatchString(uid) {
		return "", errors.New("ungültige Benutzer-ID")
	}
	return filepath.Join(a.cfg.BackupDir, uid), nil
}

// checkBackupDir prüft, ob der Sicherungsordner beschreibbar ist.
func (a *App) checkBackupDir() error {
	st := a.backups()
	err := func() error {
		if err := os.MkdirAll(a.cfg.BackupDir, 0o700); err != nil {
			return err
		}
		f, err := os.CreateTemp(a.cfg.BackupDir, ".schreibtest-*")
		if err != nil {
			return err
		}
		name := f.Name()
		_ = f.Close()
		return os.Remove(name)
	}()
	st.mu.Lock()
	st.dirOK = err == nil
	st.dirErr = nil
	if err != nil {
		m := msgOf(wrapCode("backup_dir_not_writable", "Sicherungsordner ist nicht beschreibbar", err))
		st.dirErr = &m
	}
	st.mu.Unlock()
	if err != nil {
		log.Printf("BACKUP FEHLER: Sicherungsordner %s ist nicht beschreibbar: %v", a.cfg.BackupDir, err)
	}
	return err
}

// writeFileAtomic schreibt erst in eine temporäre Datei und benennt sie dann um.
func writeFileAtomic(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	ok = true
	return nil
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// writeDailyBackup schreibt CSV und JSON des Tages, falls sie noch fehlen.
func (a *App) writeDailyBackup(ctx context.Context, uid string, now time.Time) (written bool, err error) {
	dir, err := a.userBackupDir(uid)
	if err != nil {
		return false, err
	}
	day := now.In(backupLocation).Format("2006-01-02")
	jsonName := "aside-" + day + ".json"
	csvName := "aside-" + day + ".csv"
	if fileExists(filepath.Join(dir, jsonName)) && fileExists(filepath.Join(dir, csvName)) {
		return false, nil
	}
	bf, err := buildBackup(ctx, a.db, uid, now)
	if err != nil {
		return false, err
	}
	data, err := marshalBackup(bf)
	if err != nil {
		return false, err
	}
	items, err := loadExportItems(ctx, a.db, uid)
	if err != nil {
		return false, err
	}
	meta, err := loadCSVMeta(ctx, a.db, uid)
	if err != nil {
		return false, err
	}
	var csvBuf bytes.Buffer
	if err := writeCollectionCSV(&csvBuf, items, ';', meta); err != nil {
		return false, err
	}
	if err := writeFileAtomic(dir, csvName, csvBuf.Bytes()); err != nil {
		return false, err
	}
	// JSON zuletzt: Die JSON-Datei gilt als Nachweis einer erfolgreichen Sicherung.
	if err := writeFileAtomic(dir, jsonName, data); err != nil {
		return false, err
	}
	log.Printf("Sicherung geschrieben: %s/%s und %s (%d Exemplare)", uid, jsonName, csvName, len(items))
	return true, nil
}

// writePreRestoreBackup sichert den aktuellen Stand vor einer Wiederherstellung.
func (a *App) writePreRestoreBackup(ctx context.Context, uid string, now time.Time) (string, error) {
	return a.writeBeforeBackup(ctx, uid, now, "wiederherstellung")
}

// writeBeforeBackup sichert den aktuellen Stand vor einer größeren Änderung.
// kind: wiederherstellung, abgleich, neueinlesen oder verwerfen.
func (a *App) writeBeforeBackup(ctx context.Context, uid string, now time.Time, kind string) (string, error) {
	dir, err := a.userBackupDir(uid)
	if err != nil {
		return "", err
	}
	bf, err := buildBackup(ctx, a.db, uid, now)
	if err != nil {
		return "", err
	}
	data, err := marshalBackup(bf)
	if err != nil {
		return "", err
	}
	name := "aside-vor-" + kind + "-" + now.In(backupLocation).Format("2006-01-02-150405") + ".json"
	if _, _, ok := classifyBackupName(name); !ok {
		return "", fmt.Errorf("ungültige Art der Sicherung: %s", kind)
	}
	if err := writeFileAtomic(dir, name, data); err != nil {
		return "", err
	}
	log.Printf("Sicherung vor Änderung geschrieben: %s/%s", uid, name)
	return name, nil
}

// pruneBackups löscht Sicherungen, die älter als 30 Tage sind.
// Die 7 neuesten täglichen Sicherungen bleiben immer erhalten, auch wenn sie
// älter sind. Von den Sicherungen vor einer Wiederherstellung bleibt die
// neueste immer erhalten. Andere Dateien werden nie angefasst.
func pruneBackups(dir string, now time.Time) (removed []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	nowLocal := now.In(backupLocation)
	today := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, backupLocation)
	cutoff := today.AddDate(0, 0, -backupRetentionDays)

	dailyDates := map[string]time.Time{}
	type fileInfo struct {
		name string
		kind backupKind
		date time.Time
	}
	var files []fileInfo
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		kind, date, ok := classifyBackupName(e.Name())
		if !ok {
			continue
		}
		files = append(files, fileInfo{e.Name(), kind, date})
		if kind == backupKindDaily {
			dailyDates[date.Format("2006-01-02")] = date
		}
	}

	dates := make([]time.Time, 0, len(dailyDates))
	for _, d := range dailyDates {
		dates = append(dates, d)
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i].After(dates[j]) })
	keepDaily := map[string]bool{}
	for i, d := range dates {
		if i < backupKeepMinDaily {
			keepDaily[d.Format("2006-01-02")] = true
		}
	}

	var newestPre time.Time
	for _, f := range files {
		if f.kind == backupKindPreRestore && f.date.After(newestPre) {
			newestPre = f.date
		}
	}

	for _, f := range files {
		if !f.date.Before(cutoff) {
			continue
		}
		switch f.kind {
		case backupKindDaily:
			if keepDaily[f.date.Format("2006-01-02")] {
				continue
			}
		case backupKindPreRestore:
			if f.date.Equal(newestPre) {
				continue
			}
		}
		if err := os.Remove(filepath.Join(dir, f.name)); err != nil {
			return removed, err
		}
		removed = append(removed, f.name)
	}
	return removed, nil
}

// runDailyBackups sichert alle Konten, deren Tagesdatei fehlt, und räumt auf.
func (a *App) runDailyBackups(ctx context.Context, now time.Time) {
	st := a.backups()
	st.runMu.Lock()
	defer st.runMu.Unlock()

	errs := map[string]msg{}
	if err := a.checkBackupDir(); err != nil {
		errs["*"] = newMsg("backup_dir_not_writable_short", "Sicherungsordner ist nicht beschreibbar")
	} else {
		rows, err := a.db.Query(ctx, `SELECT id::text FROM users ORDER BY created_at`)
		var uids []string
		if err == nil {
			uids, err = collectStrings(rows)
		}
		if err != nil {
			log.Printf("BACKUP FEHLER: Konten lesen: %v", err)
			errs["*"] = newMsg("users_load_failed", "Konten konnten nicht gelesen werden")
		}
		for _, uid := range uids {
			if _, err := a.writeDailyBackup(ctx, uid, now); err != nil {
				log.Printf("BACKUP FEHLER: Konto %s: %v", uid, err)
				errs[uid] = msgOf(wrapCode("backup_daily_failed", "Tägliche Sicherung fehlgeschlagen", err))
				continue
			}
			dir, _ := a.userBackupDir(uid)
			removed, err := pruneBackups(dir, now)
			if err != nil {
				log.Printf("BACKUP FEHLER: Aufräumen %s: %v", uid, err)
				errs[uid] = msgOf(wrapCode("backup_prune_failed", "Aufräumen alter Sicherungen fehlgeschlagen", err))
			}
			if len(removed) > 0 {
				log.Printf("Alte Sicherungen gelöscht (%s): %d Dateien", uid, len(removed))
			}
		}
	}
	st.mu.Lock()
	st.lastRunAt = now
	st.lastRunErrs = errs
	st.mu.Unlock()
}

func collectStrings(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close()
}) ([]string, error) {
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// nextBackupRun liefert den nächsten Zeitpunkt 03:30 Uhr Europe/Berlin nach now.
func nextBackupRun(now time.Time) time.Time {
	n := now.In(backupLocation)
	t := time.Date(n.Year(), n.Month(), n.Day(), backupHour, backupMinute, 0, 0, backupLocation)
	if !t.After(n) {
		t = time.Date(n.Year(), n.Month(), n.Day()+1, backupHour, backupMinute, 0, 0, backupLocation)
	}
	return t
}

// startBackupScheduler prüft den Ordner, holt eine verpasste Tagessicherung
// nach und läuft danach täglich um 03:30 Uhr.
func (a *App) startBackupScheduler(ctx context.Context) {
	_ = a.checkBackupDir()
	go func() {
		now := time.Now()
		n := now.In(backupLocation)
		todayRun := time.Date(n.Year(), n.Month(), n.Day(), backupHour, backupMinute, 0, 0, backupLocation)
		if !n.Before(todayRun) {
			a.runDailyBackups(ctx, now)
		}
		for {
			next := nextBackupRun(time.Now())
			st := a.backups()
			st.mu.Lock()
			st.nextRunAt = next
			st.mu.Unlock()
			timer := time.NewTimer(time.Until(next))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				a.runDailyBackups(ctx, time.Now())
			}
		}
	}()
}

type BackupFileInfo struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Format    string    `json:"format"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

func (a *App) listUserBackups(uid string) ([]BackupFileInfo, error) {
	dir, err := a.userBackupDir(uid)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []BackupFileInfo{}, nil
		}
		return nil, err
	}
	out := []BackupFileInfo{}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		kind, _, ok := classifyBackupName(e.Name())
		if !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, BackupFileInfo{
			Name:      e.Name(),
			Kind:      string(kind),
			Format:    strings.TrimPrefix(filepath.Ext(e.Name()), "."),
			Size:      info.Size(),
			CreatedAt: info.ModTime().UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].Name > out[j].Name
	})
	return out, nil
}

// --- HTTP ---

func (a *App) handleExportCollection(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	now := time.Now()
	dateStr := now.In(backupLocation).Format("2006-01-02")
	// Sprache des Exports (Spaltenköpfe, Dateiname); ohne Angabe deutsch.
	lang := r.URL.Query().Get("lang")

	switch format {
	case "json":
		bf, err := buildBackup(r.Context(), a.db, uid, now)
		if err != nil {
			log.Printf("Export JSON fehlgeschlagen: %v", err)
			writeError(w, http.StatusInternalServerError, "export_failed", "Export fehlgeschlagen")
			return
		}
		data, err := marshalBackup(bf)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "export_failed", "Export fehlgeschlagen")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.json"`, map[bool]string{true: "aside-backup", false: "aside-sicherung"}[lang == "en"], dateStr))
		_, _ = w.Write(data)
	case "csv":
		sep, err := csvSeparator(r.URL.Query().Get("sep"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "csv_separator_unknown", "Unbekanntes Trennzeichen")
			return
		}
		items, err := loadExportItems(r.Context(), a.db, uid)
		if err != nil {
			log.Printf("Export CSV fehlgeschlagen: %v", err)
			writeError(w, http.StatusInternalServerError, "export_failed", "Export fehlgeschlagen")
			return
		}
		meta, err := loadCSVMeta(r.Context(), a.db, uid)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "export_failed", "Export fehlgeschlagen")
			return
		}
		meta.Lang = lang
		var buf bytes.Buffer
		if err := writeCollectionCSV(&buf, items, sep, meta); err != nil {
			writeError(w, http.StatusInternalServerError, "export_failed", "Export fehlgeschlagen")
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.csv"`, map[bool]string{true: "aside-collection", false: "aside-sammlung"}[lang == "en"], dateStr))
		_, _ = w.Write(buf.Bytes())
	default:
		writeError(w, http.StatusBadRequest, "export_format_unknown", "Unbekanntes Format")
	}
}

func (a *App) handleBackupStatus(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	st := a.backups()
	st.mu.Lock()
	resp := map[string]any{
		"dir_writable":   st.dirOK,
		"dir_error":      st.dirErr,
		"retention_days": backupRetentionDays,
		"keep_min_daily": backupKeepMinDaily,
		"schedule": newMsg("backup_schedule", fmt.Sprintf("täglich %02d:%02d Uhr (Europe/Berlin)", backupHour, backupMinute),
			"time", fmt.Sprintf("%02d:%02d", backupHour, backupMinute), "zone", "Europe/Berlin"),
	}
	if !st.lastRunAt.IsZero() {
		resp["last_run_at"] = st.lastRunAt.UTC()
	}
	if !st.nextRunAt.IsZero() {
		resp["next_run_at"] = st.nextRunAt.UTC()
	}
	lastErr, ok := st.lastRunErrs[uid]
	if !ok {
		lastErr, ok = st.lastRunErrs["*"]
	}
	if ok {
		resp["last_run_error"] = lastErr
	} else {
		resp["last_run_error"] = nil
	}
	st.mu.Unlock()

	// Letzte erfolgreiche tägliche Sicherung = neueste tägliche JSON-Datei.
	if files, err := a.listUserBackups(uid); err == nil {
		for _, f := range files {
			if f.Kind == string(backupKindDaily) && f.Format == "json" {
				resp["last_success_at"] = f.CreatedAt
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handleListBackups(w http.ResponseWriter, r *http.Request) {
	files, err := a.listUserBackups(getUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "backups_read_failed", "Sicherungen konnten nicht gelesen werden")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (a *App) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, _, ok := classifyBackupName(name); !ok {
		writeError(w, http.StatusBadRequest, "filename_invalid", "Ungültiger Dateiname")
		return
	}
	dir, err := a.userBackupDir(getUserID(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, "filename_invalid", "Ungültiger Dateiname")
		return
	}
	// os.Root verhindert, dass ein Pfad oder Symlink den Ordner verlässt.
	root, err := os.OpenRoot(dir)
	if err != nil {
		writeError(w, http.StatusNotFound, "file_not_found", "Datei nicht gefunden")
		return
	}
	defer root.Close()
	if st, err := root.Lstat(name); err != nil || !st.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "file_not_found", "Datei nicht gefunden")
		return
	}
	f, err := root.Open(name)
	if err != nil {
		writeError(w, http.StatusNotFound, "file_not_found", "Datei nicht gefunden")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusNotFound, "file_not_found", "Datei nicht gefunden")
		return
	}
	ct := "application/json; charset=utf-8"
	if strings.HasSuffix(name, ".csv") {
		ct = "text/csv; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

func readRestoreBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRestoreBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "upload_too_large", "Die Datei ist zu groß oder konnte nicht gelesen werden.")
		return nil, false
	}
	return body, true
}

func (a *App) handleRestorePreview(w http.ResponseWriter, r *http.Request) {
	body, ok := readRestoreBody(w, r)
	if !ok {
		return
	}
	pb, err := parseBackup(body)
	if err == nil {
		err = sanitizePhotoRows(getUserID(r), "", pb.rows["item_photos"])
	}
	if err != nil {
		writeErrorErr(w, http.StatusBadRequest, "restore_invalid", err)
		return
	}
	p, err := a.previewRestore(r.Context(), getUserID(r), pb)
	if err != nil {
		log.Printf("Vorschau Wiederherstellung fehlgeschlagen: %v", err)
		writeError(w, http.StatusInternalServerError, "restore_preview_failed", "Vorschau fehlgeschlagen")
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (a *App) handleRestore(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	lock := a.userLock(uid)
	if !lockWithin(r.Context(), lock, handlerLockWait) {
		writeErrorErr(w, http.StatusConflict, "sync_busy", errSyncBusy)
		return
	}
	defer lock.Unlock()
	body, ok := readRestoreBody(w, r)
	if !ok {
		return
	}
	pb, err := parseBackup(body)
	if err == nil {
		err = sanitizePhotoRows(uid, "", pb.rows["item_photos"])
	}
	if err != nil {
		writeErrorErr(w, http.StatusBadRequest, "restore_invalid", err)
		return
	}
	// Ohne Sicherung des aktuellen Stands keine Wiederherstellung.
	preName, err := a.writePreRestoreBackup(r.Context(), uid, time.Now())
	if err != nil {
		log.Printf("BACKUP FEHLER: Sicherung vor Wiederherstellung (%s): %v", uid, err)
		writeError(w, http.StatusInternalServerError, "restore_backup_failed", "Die Sicherung des aktuellen Stands ist fehlgeschlagen. Die Wiederherstellung wurde abgebrochen, es wurde nichts geändert.")
		return
	}
	counts, err := a.restoreBackup(r.Context(), uid, pb)
	if err != nil {
		log.Printf("Wiederherstellung fehlgeschlagen (%s): %v", uid, err)
		var ce *codedError
		if errors.As(err, &ce) {
			writeErrorMsg(w, http.StatusBadRequest, ce.m)
			return
		}
		writeErrorMsg(w, http.StatusInternalServerError, newMsg("restore_failed", "Wiederherstellung fehlgeschlagen, es wurde nichts geändert: "+err.Error(), "detail", msgOf(err)))
		return
	}
	log.Printf("Wiederherstellung abgeschlossen (%s): %v", uid, counts)
	writeJSON(w, http.StatusOK, map[string]any{"restored": counts, "pre_restore_backup": preName})
}
