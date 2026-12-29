package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Release-Details von Discogs (Land, Formate mit Ausführung, Tracklist,
// Identifiers). Je Release eine Zeile in discogs_releases, egal wie viele
// Exemplare. Ein Hintergrundprozess hält alle Details jünger als sechs
// Stunden: alle Releases gleichmäßig über fünf Stunden verteilt, beim
// Aufholen höchstens 20 Anfragen pro Minute. Suche und Scan haben Vorrang
// (Hintergrund-Spur im Limiter). Der Zustand liegt in der Datenbank, nach
// einem Neustart geht es dort weiter.

const (
	releaseMaxAge        = 6 * time.Hour // älter wird nicht angezeigt
	releaseTargetAge     = 5 * time.Hour // Ziel des Hintergrundprozesses
	releaseNotFoundRetry = 24 * time.Hour
	releaseMaxBackoff    = 6 * time.Hour
	releaseQueueRefresh  = 10 * time.Minute
	releaseIdleWait      = time.Minute
	releasePausedWait    = 30 * time.Second
)

type relFormat struct {
	Name         string   `json:"name"`
	Qty          string   `json:"qty"`
	Descriptions []string `json:"descriptions"`
	Text         string   `json:"text"` // Freitext („Red Translucent“, „180 g“, „Gatefold“), als „Ausführung“ angezeigt
}

type relTrack struct {
	Position string `json:"position"`
	Type     string `json:"type_"`
	Title    string `json:"title"`
	Duration string `json:"duration"`
}

type relLabel struct {
	Name  string `json:"name"`
	Catno string `json:"catno"`
}

type relIdentifier struct {
	Type        string `json:"type"`
	Value       string `json:"value"`
	Description string `json:"description"`
}

// releaseDetails: was an Exemplare und Wantlist-Einträge angehängt wird.
// Nur gesetzt, wenn jünger als sechs Stunden.
type releaseDetails struct {
	ReleaseID   int64           `json:"release_id"`
	Country     string          `json:"country"`
	Year        *int            `json:"year,omitempty"`
	Formats     []relFormat     `json:"formats"`
	Tracklist   []relTrack      `json:"tracklist"`
	Labels      []relLabel      `json:"labels"`
	Identifiers []relIdentifier `json:"identifiers"`
	FetchedAt   time.Time       `json:"fetched_at"`
}

// Ausführung: Freitexte der Formate, unverändert und ohne Deutung.
func (d *releaseDetails) editionText() string {
	var parts []string
	for _, f := range d.Formats {
		if t := strings.TrimSpace(f.Text); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "; ")
}

func (d *releaseDetails) formatText() string {
	var parts []string
	for _, f := range d.Formats {
		p := f.Name
		if f.Qty != "" && f.Qty != "1" {
			p = f.Qty + "× " + p
		}
		if len(f.Descriptions) > 0 {
			p += " (" + strings.Join(f.Descriptions, ", ") + ")"
		}
		if f.Text != "" {
			p += " – " + f.Text
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; ")
}

func (d *releaseDetails) identifierValues(kind string) []string {
	var out []string
	for _, id := range d.Identifiers {
		if kind == "" || strings.EqualFold(id.Type, kind) || (kind == "matrix" && strings.HasPrefix(strings.ToLower(id.Type), "matrix")) {
			out = append(out, id.Value)
		}
	}
	return out
}

var nonDigits = regexp.MustCompile(`[^0-9]`)

// buildSearchText: alles Durchsuchbare in Kleinbuchstaben. Barcodes zusätzlich ohne Leerzeichen.
func buildSearchText(d *releaseDetails) string {
	var b strings.Builder
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			b.WriteString(strings.ToLower(s))
			b.WriteString("\n")
		}
	}
	add(d.Country)
	for _, f := range d.Formats {
		add(f.Name)
		add(strings.Join(f.Descriptions, " "))
		add(f.Text)
	}
	for _, t := range d.Tracklist {
		add(t.Title)
	}
	for _, l := range d.Labels {
		add(l.Name)
		add(l.Catno)
	}
	for _, id := range d.Identifiers {
		add(id.Value)
		if digits := nonDigits.ReplaceAllString(id.Value, ""); len(digits) >= 6 && digits != id.Value {
			add(digits)
		}
	}
	return b.String()
}

// syncReleaseQueue nimmt alle Releases aus Sammlung und Wantlist auf und
// entfernt nicht mehr benutzte.
func (a *App) syncReleaseQueue(ctx context.Context) error {
	if _, err := a.db.Exec(ctx, `
		INSERT INTO discogs_releases (release_id)
		SELECT discogs_release_id FROM collection_items WHERE discogs_release_id > 0
		UNION SELECT discogs_release_id FROM wantlist_items WHERE discogs_release_id > 0
		ON CONFLICT (release_id) DO NOTHING`); err != nil {
		return err
	}
	_, err := a.db.Exec(ctx, `
		DELETE FROM discogs_releases dr WHERE NOT EXISTS (SELECT 1 FROM collection_items c WHERE c.discogs_release_id = dr.release_id)
			AND NOT EXISTS (SELECT 1 FROM wantlist_items w WHERE w.discogs_release_id = dr.release_id)`)
	return err
}

// kickReleaseQueue füllt die Warteschlange sofort auf (nach Abgleich und
// Hinzufügen) und weckt den Hintergrundprozess.
func (a *App) kickReleaseQueue(ctx context.Context) {
	if err := a.syncReleaseQueue(ctx); err != nil {
		log.Printf("Release-Details: Warteschlange: %v", err)
		return
	}
	select {
	case a.releaseWake <- struct{}{}:
	default:
	}
}

// anyDiscogsAuth: Zugang irgendeines verbundenen Kontos (Details sind nicht kontogebunden).
func (a *App) anyDiscogsAuth(ctx context.Context) (discogsAuth, bool) {
	rows, err := a.db.Query(ctx, `SELECT id::text FROM users WHERE COALESCE(discogs_personal_token_enc,'') <> '' OR COALESCE(discogs_oauth_token_enc,'') <> '' ORDER BY created_at`)
	if err != nil {
		return discogsAuth{}, false
	}
	uids, _ := collectStrings(rows)
	for _, uid := range uids {
		if da := a.getDiscogsAuth(ctx, uid); da.Mode == "oauth" || da.Mode == "user_token" {
			return da, true
		}
	}
	return discogsAuth{}, false
}

type releaseFetchError struct {
	Status int
	Err    error
}

func (e *releaseFetchError) Error() string { return e.msg().Text }

func (e *releaseFetchError) msg() msg {
	if e.Status != 0 {
		return newMsg("discogs_http", fmt.Sprintf("Discogs antwortet mit HTTP %d", e.Status), "status", e.Status)
	}
	return msgOf(e.Err)
}

// fetchAndStoreRelease lädt ein Release (1 Anfrage) und speichert es.
// Die Spur (interaktiv oder Hintergrund) kommt aus ctx.
func (a *App) fetchAndStoreRelease(ctx context.Context, rid int64, da discogsAuth) (*releaseDetails, error) {
	body, code, err := a.discogsRequest(ctx, http.MethodGet, fmt.Sprintf("%s/releases/%d", discogsAPIBase, rid), da)
	now := time.Now().UTC()
	var ferr *releaseFetchError
	switch {
	case err != nil:
		ferr = &releaseFetchError{Err: err}
	case code != http.StatusOK:
		ferr = &releaseFetchError{Status: code}
	}
	var raw struct {
		Title       string          `json:"title"`
		Country     string          `json:"country"`
		Year        int             `json:"year"`
		Formats     []relFormat     `json:"formats"`
		Tracklist   []relTrack      `json:"tracklist"`
		Labels      []relLabel      `json:"labels"`
		Identifiers []relIdentifier `json:"identifiers"`
	}
	if ferr == nil {
		if err := json.Unmarshal(body, &raw); err != nil {
			ferr = &releaseFetchError{Err: wrapCode("discogs_bad_response", "Antwort nicht lesbar", err)}
		}
	}
	if ferr != nil {
		if errors.Is(ferr.Err, context.Canceled) || errors.Is(ferr.Err, context.DeadlineExceeded) {
			return nil, ferr
		}
		a.storeReleaseFailure(context.Background(), rid, ferr, now)
		return nil, ferr
	}
	d := &releaseDetails{
		ReleaseID: rid, Country: strings.TrimSpace(raw.Country),
		Formats: nonNilSlice(raw.Formats), Tracklist: nonNilSlice(raw.Tracklist),
		Labels: nonNilSlice(raw.Labels), Identifiers: nonNilSlice(raw.Identifiers), FetchedAt: now,
	}
	for i := range d.Labels {
		d.Labels[i].Name = cleanDiscogsArtist(d.Labels[i].Name)
	}
	if raw.Year > 0 {
		y := raw.Year
		d.Year = &y
	}
	_, err = a.db.Exec(ctx, `
		INSERT INTO discogs_releases (release_id, title, country, year, formats, tracklist, labels, identifiers, search_text,
			fetched_at, http_status, last_error, failures, next_attempt_at)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7::jsonb,$8::jsonb,$9,$10,200,'',0,NULL)
		ON CONFLICT (release_id) DO UPDATE SET title = EXCLUDED.title, country = EXCLUDED.country, year = EXCLUDED.year,
			formats = EXCLUDED.formats, tracklist = EXCLUDED.tracklist, labels = EXCLUDED.labels,
			identifiers = EXCLUDED.identifiers, search_text = EXCLUDED.search_text, fetched_at = EXCLUDED.fetched_at,
			http_status = 200, last_error = '', last_error_msg = NULL, failures = 0, next_attempt_at = NULL`,
		rid, raw.Title, d.Country, d.Year, jsonText(d.Formats), jsonText(d.Tracklist), jsonText(d.Labels),
		jsonText(d.Identifiers), buildSearchText(d), now)
	if err != nil {
		return nil, err
	}
	_, _ = a.db.Exec(ctx, `UPDATE discogs_detail_state SET last_fetch_at = $1, updated_at = $1 WHERE id = 1`, now)
	return d, nil
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// storeReleaseFailure: 404 höchstens einmal am Tag erneut, sonst wachsender Abstand bis 6 Stunden.
func (a *App) storeReleaseFailure(ctx context.Context, rid int64, ferr *releaseFetchError, now time.Time) {
	var failures int
	_ = a.db.QueryRow(ctx, `SELECT failures FROM discogs_releases WHERE release_id = $1`, rid).Scan(&failures)
	failures++
	wait := releaseNotFoundRetry
	if ferr.Status != http.StatusNotFound {
		wait = time.Minute << min(failures, 9)
		if wait > releaseMaxBackoff {
			wait = releaseMaxBackoff
		}
	}
	m := newMsg("release_fetch_failed", fmt.Sprintf("Release %d: %s", rid, ferr.Error()), "release", rid, "detail", ferr.msg())
	_, _ = a.db.Exec(ctx, `
		INSERT INTO discogs_releases (release_id, http_status, last_error, last_error_msg, failures, next_attempt_at) VALUES ($1,$2,$3,$4::jsonb,$5,$6)
		ON CONFLICT (release_id) DO UPDATE SET http_status = $2, last_error = $3, last_error_msg = $4::jsonb, failures = $5, next_attempt_at = $6`,
		rid, ferr.Status, m.Text, m.jsonOrNull(), failures, now.Add(wait))
	_, _ = a.db.Exec(ctx, `UPDATE discogs_detail_state SET last_error = $1, last_error_msg = $2::jsonb, last_error_at = $3, updated_at = $3 WHERE id = 1`, m.Text, m.jsonOrNull(), now)
	log.Printf("Release-Details: %s, nächster Versuch in %s", m.Text, wait)
}

// releaseWorkerStep: ein Schritt des Hintergrundprozesses. Gibt zurück, wie
// lange bis zum nächsten Schritt zu warten ist.
func (a *App) releaseWorkerStep(ctx context.Context, now time.Time) time.Duration {
	var paused bool
	_ = a.db.QueryRow(ctx, `SELECT paused FROM discogs_detail_state WHERE id = 1`).Scan(&paused)
	if paused {
		return releasePausedWait
	}
	da, ok := a.anyDiscogsAuth(ctx)
	if !ok {
		return releaseIdleWait
	}
	var rid int64
	var fetched *time.Time
	var total int
	err := a.db.QueryRow(ctx, `
		SELECT release_id, fetched_at, (SELECT COUNT(*) FROM discogs_releases)
		FROM discogs_releases
		WHERE next_attempt_at IS NULL OR next_attempt_at <= $1
		ORDER BY fetched_at NULLS FIRST, release_id
		LIMIT 1`, now).Scan(&rid, &fetched, &total)
	if errors.Is(err, pgx.ErrNoRows) {
		return releaseIdleWait
	}
	if err != nil {
		log.Printf("Release-Details: %v", err)
		return releaseIdleWait
	}
	// Gleichmäßig verteilen: im Normalbetrieb alle Releases einmal in fünf
	// Stunden. Fehlt etwas oder ist es fällig, gleich laden (der Limiter
	// begrenzt den Hintergrund auf 20 pro Minute).
	steady := releaseTargetAge / time.Duration(maxInt(total, 1))
	if fetched != nil && now.Sub(*fetched) < releaseTargetAge-steady {
		var last *time.Time
		_ = a.db.QueryRow(ctx, `SELECT last_fetch_at FROM discogs_detail_state WHERE id = 1`).Scan(&last)
		if last != nil && now.Sub(*last) < steady {
			return steady - now.Sub(*last)
		}
	}
	if _, err := a.fetchAndStoreRelease(withDiscogsLane(ctx, laneBackground), rid, da); err != nil {
		return 3 * time.Second
	}
	return 0
}

func (a *App) startReleaseWorker(ctx context.Context) {
	go func() {
		lastQueue := time.Time{}
		for {
			if time.Since(lastQueue) > releaseQueueRefresh {
				if err := a.syncReleaseQueue(ctx); err != nil {
					log.Printf("Release-Details: Warteschlange: %v", err)
				}
				lastQueue = time.Now()
			}
			wait := a.releaseWorkerStep(ctx, time.Now())
			if wait <= 0 {
				continue
			}
			if wait > releaseIdleWait {
				wait = releaseIdleWait
			}
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-a.releaseWake:
				t.Stop()
				lastQueue = time.Time{} // Warteschlange wurde gerade gefüllt; trotzdem neu prüfen
			case <-t.C:
			}
		}
	}()
}

// loadFreshDetails: Details jünger als sechs Stunden für die angegebenen Releases.
func loadFreshDetails(ctx context.Context, db dbConn, ids []int64, now time.Time) (map[int64]*releaseDetails, map[int64]bool, error) {
	fresh := map[int64]*releaseDetails{}
	known := map[int64]bool{}
	if len(ids) == 0 {
		return fresh, known, nil
	}
	rows, err := db.Query(ctx, `
		SELECT release_id, country, year, formats, tracklist, labels, identifiers, fetched_at
		FROM discogs_releases WHERE release_id = ANY($1)`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d releaseDetails
		var fetched *time.Time
		var f, t, l, i []byte
		if err := rows.Scan(&d.ReleaseID, &d.Country, &d.Year, &f, &t, &l, &i, &fetched); err != nil {
			return nil, nil, err
		}
		known[d.ReleaseID] = true
		if fetched == nil || now.Sub(*fetched) > releaseMaxAge {
			continue
		}
		_ = json.Unmarshal(f, &d.Formats)
		_ = json.Unmarshal(t, &d.Tracklist)
		_ = json.Unmarshal(l, &d.Labels)
		_ = json.Unmarshal(i, &d.Identifiers)
		d.FetchedAt = fetched.UTC()
		fresh[d.ReleaseID] = &d
	}
	return fresh, known, rows.Err()
}

// attachReleaseDetails hängt aktuelle Details an Exemplare. Sind die Details
// älter als sechs Stunden oder fehlen sie, wird DiscogsDetailsStale gesetzt
// und nichts angezeigt.
func attachReleaseDetails(ctx context.Context, db dbConn, items []CollectionItem, now time.Time) error {
	var ids []int64
	for _, it := range items {
		if it.DiscogsReleaseID != nil && *it.DiscogsReleaseID > 0 {
			ids = append(ids, *it.DiscogsReleaseID)
		}
	}
	fresh, _, err := loadFreshDetails(ctx, db, ids, now)
	if err != nil {
		return err
	}
	for i := range items {
		it := &items[i]
		if it.DiscogsReleaseID == nil || *it.DiscogsReleaseID <= 0 {
			continue
		}
		if d, ok := fresh[*it.DiscogsReleaseID]; ok {
			it.DiscogsDetails = d
		} else {
			it.DiscogsDetailsStale = true
		}
	}
	return nil
}

func attachWantDetails(ctx context.Context, db dbConn, items []WantlistItem, now time.Time) error {
	var ids []int64
	for _, it := range items {
		if it.DiscogsReleaseID != nil && *it.DiscogsReleaseID > 0 {
			ids = append(ids, *it.DiscogsReleaseID)
		}
	}
	fresh, _, err := loadFreshDetails(ctx, db, ids, now)
	if err != nil {
		return err
	}
	for i := range items {
		if id := items[i].DiscogsReleaseID; id != nil {
			if d, ok := fresh[*id]; ok {
				items[i].DiscogsDetails = d
			} else if *id > 0 {
				items[i].DiscogsDetailsStale = true
			}
		}
	}
	return nil
}

// --- HTTP ---

// handleReleaseDetails: beim Öffnen einer Platte. Sind die Details älter als
// sechs Stunden, wird sofort (mit Vorrang) neu geladen. Gelingt das nicht,
// kommt stale=true ohne Daten zurück.
func (a *App) handleReleaseDetails(w http.ResponseWriter, r *http.Request) {
	rid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || rid <= 0 {
		writeError(w, http.StatusBadRequest, "release_id_invalid", "Ungültige Release-ID")
		return
	}
	uid := getUserID(r)
	var owned bool
	_ = a.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM collection_items WHERE user_id = $1 AND discogs_release_id = $2)
		OR EXISTS (SELECT 1 FROM wantlist_items WHERE user_id = $1 AND discogs_release_id = $2)`, uid, rid).Scan(&owned)
	if !owned {
		writeError(w, http.StatusNotFound, "release_not_in_collection", "Release nicht in Sammlung oder Wantlist")
		return
	}
	now := time.Now()
	fresh, _, err := loadFreshDetails(r.Context(), a.db, []int64{rid}, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "details_read_failed", "Details nicht lesbar")
		return
	}
	if d, ok := fresh[rid]; ok {
		writeJSON(w, http.StatusOK, map[string]any{"details": d, "stale": false})
		return
	}
	da := a.getDiscogsAuth(r.Context(), uid)
	if da.Mode != "oauth" && da.Mode != "user_token" {
		da, _ = a.anyDiscogsAuth(r.Context())
	}
	d, err := a.fetchAndStoreRelease(withDiscogsLane(r.Context(), laneInteractive), rid, da)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"stale": true, "error": msgOf(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"details": d, "stale": false})
}

func (a *App) handleReleaseDetailStatus(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	ctx := r.Context()
	resp := map[string]any{}
	var total, fresh, missing, failing int
	if err := a.db.QueryRow(ctx, `
		WITH mine AS (
			SELECT discogs_release_id AS rid FROM collection_items WHERE user_id = $1 AND discogs_release_id > 0
			UNION SELECT discogs_release_id FROM wantlist_items WHERE user_id = $1 AND discogs_release_id > 0)
		SELECT COUNT(*),
			COUNT(*) FILTER (WHERE dr.fetched_at > NOW() - INTERVAL '6 hours'),
			COUNT(*) FILTER (WHERE dr.fetched_at IS NULL),
			COUNT(*) FILTER (WHERE dr.failures > 0)
		FROM mine LEFT JOIN discogs_releases dr ON dr.release_id = mine.rid`, uid).Scan(&total, &fresh, &missing, &failing); err != nil {
		writeError(w, http.StatusInternalServerError, "status_read_failed", "Status nicht lesbar")
		return
	}
	var paused bool
	var lastErr string
	var lastErrMsg []byte
	var lastErrAt, lastFetch *time.Time
	_ = a.db.QueryRow(ctx, `SELECT paused, last_error, last_error_msg, last_error_at, last_fetch_at FROM discogs_detail_state WHERE id = 1`).Scan(&paused, &lastErr, &lastErrMsg, &lastErrAt, &lastFetch)
	resp["total"], resp["fresh"], resp["missing"], resp["failing"] = total, fresh, missing, failing
	resp["paused"], resp["last_error"], resp["last_error_at"], resp["last_fetch_at"] = paused, storedMsg(lastErrMsg, lastErr), lastErrAt, lastFetch
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handleReleaseDetailPause(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paused bool `json:"paused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Ungültige Anfrage")
		return
	}
	if _, err := a.db.Exec(r.Context(), `UPDATE discogs_detail_state SET paused = $1, updated_at = NOW() WHERE id = 1`, req.Paused); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"paused": req.Paused})
}

// slimForList macht die Liste klein: Die Suche läuft im Server, die
// Detailansicht lädt das vollständige Exemplar nach. Tracklists und
// Identifiers gehen nur als kompakter Suchtext mit (für Smart-Playlists im
// Browser).
func slimForList(items []CollectionItem) {
	for i := range items {
		it := &items[i]
		var parts []string
		for _, t := range it.Tracklist {
			parts = append(parts, t.Title)
		}
		it.Tracklist = []Track{}
		if d := it.DiscogsDetails; d != nil {
			dd := *d // Details werden zwischen Duplikaten geteilt: Kopie ändern
			for _, t := range dd.Tracklist {
				if t.Type == "" || t.Type == "track" {
					parts = append(parts, t.Title)
				}
			}
			for _, id := range dd.Identifiers {
				parts = append(parts, id.Value)
				if digits := nonDigits.ReplaceAllString(id.Value, ""); len(digits) >= 6 && digits != id.Value {
					parts = append(parts, digits)
				}
			}
			dd.Tracklist = []relTrack{}
			dd.Identifiers = []relIdentifier{}
			it.DiscogsDetails = &dd
		}
		seen := make(map[string]bool, len(parts))
		uniq := parts[:0]
		for _, p := range parts {
			if k := strings.ToLower(strings.TrimSpace(p)); k != "" && !seen[k] {
				seen[k] = true
				uniq = append(uniq, p)
			}
		}
		it.SearchExtra = strings.Join(uniq, "\n")
	}
}
