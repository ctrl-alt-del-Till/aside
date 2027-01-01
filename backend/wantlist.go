package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type WantlistItem struct {
	ID               string    `json:"id"`
	UserID           string    `json:"user_id"`
	MediaType        string    `json:"media_type"`
	Artist           string    `json:"artist"`
	Title            string    `json:"title"`
	ReleaseYear      *int      `json:"release_year,omitempty"`
	Label            string    `json:"label"`
	CatalogNumber    string    `json:"catalog_number"`
	Country          string    `json:"country"`
	FormatDetails    string    `json:"format_details"`
	CoverURL         string    `json:"cover_url"`
	ThumbURL         string    `json:"thumb_url"`
	DiscogsReleaseID *int64    `json:"discogs_release_id,omitempty"`
	DiscogsMasterID  *int64    `json:"discogs_master_id,omitempty"`
	DiscogsURL       string    `json:"discogs_url"`
	TargetPrice      *float64  `json:"target_price,omitempty"`
	EstimatedValue   *float64  `json:"estimated_value,omitempty"`
	ValueCurrency    string    `json:"value_currency"`
	Priority         string    `json:"priority"`
	Folders          []string  `json:"folders"`
	Notes            string    `json:"notes"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
	// Von Discogs (Phase 2), nur lesbar
	DiscogsNotes     string     `json:"discogs_notes"`
	DiscogsRating    *int       `json:"discogs_rating,omitempty"`
	DiscogsDateAdded *time.Time `json:"discogs_date_added,omitempty"`
	DiscogsSyncedAt  *time.Time `json:"discogs_synced_at,omitempty"`
	// Release-Details, nur wenn jünger als sechs Stunden
	DiscogsDetails      *releaseDetails `json:"discogs_details,omitempty"`
	DiscogsDetailsStale bool            `json:"discogs_details_stale,omitempty"`
}

const selectWantCols = `
	id, user_id, media_type, artist, title, release_year,
	COALESCE(label,''), COALESCE(catalog_number,''), COALESCE(country,''), COALESCE(format_details,''),
	COALESCE(cover_url,''), COALESCE(thumb_url,''),
	discogs_release_id, discogs_master_id, COALESCE(discogs_url,''),
	target_price, estimated_value, COALESCE(value_currency,'GBP'),
	COALESCE(priority,'normal'), COALESCE(folders,'[]'::jsonb), COALESCE(notes,''),
	created_at, updated_at,
	COALESCE(discogs_notes,''), discogs_rating, discogs_date_added, discogs_synced_at
`

func normalizePriority(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "high":
		return "high"
	case "low":
		return "low"
	default:
		return "normal"
	}
}

func scanWantRow(row pgx.Row) (*WantlistItem, error) {
	var w WantlistItem
	var foldersJSON []byte
	err := row.Scan(
		&w.ID, &w.UserID, &w.MediaType, &w.Artist, &w.Title, &w.ReleaseYear,
		&w.Label, &w.CatalogNumber, &w.Country, &w.FormatDetails,
		&w.CoverURL, &w.ThumbURL,
		&w.DiscogsReleaseID, &w.DiscogsMasterID, &w.DiscogsURL,
		&w.TargetPrice, &w.EstimatedValue, &w.ValueCurrency,
		&w.Priority, &foldersJSON, &w.Notes,
		&w.CreatedAt, &w.UpdatedAt,
		&w.DiscogsNotes, &w.DiscogsRating, &w.DiscogsDateAdded, &w.DiscogsSyncedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(foldersJSON, &w.Folders)
	if w.Folders == nil {
		w.Folders = []string{}
	}
	w.DiscogsURL = safeDiscogsURL(w.DiscogsURL)
	return &w, nil
}

func (a *App) handleListWantlist(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	rows, err := a.db.Query(r.Context(), `
		SELECT `+selectWantCols+`
		FROM wantlist_items
		WHERE user_id = $1
		ORDER BY
			CASE priority WHEN 'high' THEN 0 WHEN 'normal' THEN 1 ELSE 2 END ASC,
			created_at DESC
	`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_load_failed", "Failed to load wantlist")
		return
	}
	defer rows.Close()

	items := make([]WantlistItem, 0)
	for rows.Next() {
		it, err := scanWantRow(rows)
		if err == nil {
			items = append(items, *it)
		}
	}
	_ = attachWantDetails(r.Context(), a.db, items, time.Now())
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (a *App) handleCreateWantlistItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req WantlistItem
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	req.Artist = strings.TrimSpace(req.Artist)
	req.Title = strings.TrimSpace(req.Title)
	if req.Artist == "" || req.Title == "" {
		writeError(w, http.StatusBadRequest, "artist_title_required", "Artist and title are required")
		return
	}

	user, _ := a.loadUser(r.Context(), uid)
	defaultCur := "GBP"
	if user != nil && user.Currency != "" {
		defaultCur = user.Currency
	}

	req.MediaType = normalizeMediaType(req.MediaType)
	req.Priority = normalizePriority(req.Priority)
	if req.ValueCurrency == "" {
		req.ValueCurrency = defaultCur
	} else {
		req.ValueCurrency = normalizeCurrency(req.ValueCurrency)
	}
	if req.DiscogsReleaseID != nil && *req.DiscogsReleaseID > 0 && req.DiscogsURL == "" {
		req.DiscogsURL = fmt.Sprintf("https://www.discogs.com/release/%d", *req.DiscogsReleaseID)
	}

	cleanedFolders := make([]string, 0, len(req.Folders))
	for _, f := range req.Folders {
		if s := strings.TrimSpace(f); s != "" {
			cleanedFolders = append(cleanedFolders, s)
		}
	}
	foldersJSON, _ := json.Marshal(cleanedFolders)

	// Neue Einträge mit Release-ID gehen bei dry-run und on automatisch zur
	// Discogs-Wantlist (in derselben Transaktion eingereiht).
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to add to wantlist")
		return
	}
	defer tx.Rollback(r.Context())
	row := tx.QueryRow(r.Context(), `
		INSERT INTO wantlist_items (
			user_id, media_type, artist, title, release_year,
			label, catalog_number, country, format_details,
			cover_url, thumb_url, discogs_release_id, discogs_master_id, discogs_url,
			target_price, estimated_value, value_currency, priority, folders, notes
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12, $13, $14,
			$15, $16, $17, $18, $19, $20
		)
		RETURNING `+selectWantCols,
		uid, req.MediaType, req.Artist, req.Title, req.ReleaseYear,
		strings.TrimSpace(req.Label), strings.TrimSpace(req.CatalogNumber), strings.TrimSpace(req.Country), strings.TrimSpace(req.FormatDetails),
		safeImageURL(req.CoverURL), safeImageURL(req.ThumbURL), req.DiscogsReleaseID, req.DiscogsMasterID, safeDiscogsURL(req.DiscogsURL),
		req.TargetPrice, req.EstimatedValue, req.ValueCurrency, req.Priority, foldersJSON, strings.TrimSpace(req.Notes),
	)
	created, err := scanWantRow(row)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to add to wantlist")
		return
	}
	queued := created.DiscogsReleaseID != nil && *created.DiscogsReleaseID > 0 && a.writeModeAllowsQueue()
	if queued {
		if err := enqueueWantAdd(r.Context(), tx, uid, created.ID, *created.DiscogsReleaseID, created.Artist+" – "+created.Title); err != nil {
			writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to add to wantlist")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to add to wantlist")
		return
	}
	if queued {
		a.kickOutbox()
	}
	a.kickReleaseQueue(r.Context())
	writeJSON(w, http.StatusCreated, created)
}

// wantEditBase: Notizen und Bewertung von Discogs, wie sie beim Öffnen der
// Bearbeitung waren. Werte aus einem offenen Fenster überschreiben so nie
// neuere (dieselbe Regel wie discogs_base bei der Sammlung).
type wantEditBase struct {
	Notes  *string `json:"discogs_notes"`
	Rating *int    `json:"discogs_rating"`
}

func (a *App) handleUpdateWantlistItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	var req struct {
		WantlistItem
		// Notizen und Bewertung von Discogs (nur wenn mitgeschickt)
		SetDiscogsNotes  *string       `json:"set_discogs_notes"`
		SetDiscogsRating *int          `json:"set_discogs_rating"`
		DiscogsBase      *wantEditBase `json:"discogs_base"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	req.Priority = normalizePriority(req.Priority)
	cleanedFolders := make([]string, 0, len(req.Folders))
	for _, f := range req.Folders {
		if s := strings.TrimSpace(f); s != "" {
			cleanedFolders = append(cleanedFolders, s)
		}
	}
	foldersJSON, _ := json.Marshal(cleanedFolders)
	if req.SetDiscogsRating != nil && (*req.SetDiscogsRating < 0 || *req.SetDiscogsRating > 5) {
		writeErrorErr(w, http.StatusBadRequest, "discogs_rating_invalid", errRatingInvalid)
		return
	}

	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to update wantlist item")
		return
	}
	defer tx.Rollback(r.Context())

	// Notizen und Bewertung von Discogs: je Feld wie bei der Sammlung.
	type wantChange struct {
		kind  string
		value any
	}
	var changes []wantChange
	if req.SetDiscogsNotes != nil || req.SetDiscogsRating != nil {
		var curNotes string
		var curRating int
		if err := tx.QueryRow(r.Context(), `SELECT COALESCE(discogs_notes,''), COALESCE(discogs_rating,0) FROM wantlist_items
			WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, id, uid).Scan(&curNotes, &curRating); err != nil {
			writeError(w, http.StatusNotFound, "wantlist_not_found", "Wantlist item not found")
			return
		}
		base := req.DiscogsBase
		if base == nil {
			base = &wantEditBase{}
		}
		stale := false
		var changed []string
		current := map[string]any{}
		if req.SetDiscogsNotes != nil {
			sent, cur := normalizeNotes(*req.SetDiscogsNotes), normalizeNotes(curNotes)
			switch {
			case sent == cur || (base.Notes != nil && sent == normalizeNotes(*base.Notes)):
			case base.Notes == nil:
				stale = true
			case normalizeNotes(*base.Notes) == cur:
				changes = append(changes, wantChange{outboxKindWantNotes, sent})
			default:
				changed = append(changed, "discogs_notes")
				current["discogs_notes"] = cur
			}
		}
		if req.SetDiscogsRating != nil {
			sent := *req.SetDiscogsRating
			switch {
			case sent == curRating || (base.Rating != nil && sent == *base.Rating):
			case base.Rating == nil:
				stale = true
			case *base.Rating == curRating:
				changes = append(changes, wantChange{outboxKindWantRating, sent})
			default:
				changed = append(changed, "discogs_rating")
				current["discogs_rating"] = curRating
			}
		}
		if stale {
			writeError(w, http.StatusConflict, "discogs_edit_stale", "Diese Fassung der App ist veraltet. Bitte die Seite neu laden und die Änderung wiederholen.")
			return
		}
		if len(changed) > 0 {
			writeErrorMsg(w, http.StatusConflict, newMsg("discogs_field_changed",
				"Notizen oder Bewertung wurden inzwischen geändert. Bitte wählen, welcher Wert gilt.", "fields", changed, "current", current))
			return
		}
		if len(changes) > 0 && !a.writeModeAllowsQueue() {
			writeErrorErr(w, http.StatusConflict, "discogs_write_off", errDiscogsWriteOff)
			return
		}
	}
	for _, c := range changes {
		if _, err := enqueueWantChange(r.Context(), tx, uid, id, c.kind, c.value); err != nil {
			writeOutboxErr(w, err)
			return
		}
	}

	// Eigene Felder (Preisgrenze, Priorität, Gruppen, Notizen) bleiben lokal.
	row := tx.QueryRow(r.Context(), `
		UPDATE wantlist_items
		SET target_price = $1, priority = $2, folders = $3, notes = $4, updated_at = NOW()
		WHERE id = $5 AND user_id = $6
		RETURNING `+selectWantCols,
		req.TargetPrice, req.Priority, foldersJSON, strings.TrimSpace(req.Notes), id, uid,
	)
	updated, err := scanWantRow(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "wantlist_not_found", "Wantlist item not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to update wantlist item")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to update wantlist item")
		return
	}
	if len(changes) > 0 {
		a.kickOutbox()
	}
	writeJSON(w, http.StatusOK, updated)
}

// handleDeleteWantlistItem: Eintrag in den Papierkorb legen. Steht er auf der
// Discogs-Wantlist, nur mit ?discogs=1 („Hier und bei Discogs löschen“), dann
// wird das Entfernen bei Discogs eingereiht. Bei off bleibt er gesperrt.
func (a *App) handleDeleteWantlistItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to remove wantlist item")
		return
	}
	defer tx.Rollback(ctx)
	var rel *int64
	var synced bool
	var label string
	err = tx.QueryRow(ctx, `SELECT discogs_release_id, discogs_synced_at IS NOT NULL, artist || ' – ' || title FROM wantlist_items
		WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, id, uid).Scan(&rel, &synced, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "wantlist_not_found", "Wantlist item not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to remove wantlist item")
		return
	}
	reason := newMsg("reason_manual_delete", "von Hand gelöscht")
	linked := synced && rel != nil && *rel > 0
	if linked {
		if !a.writeModeAllowsQueue() {
			writeError(w, http.StatusConflict, "want_linked_no_delete", "Dieser Eintrag steht auf der Discogs-Wantlist. Löschen geht, wenn das Schreiben zu Discogs eingeschaltet ist.")
			return
		}
		if r.URL.Query().Get("discogs") != "1" {
			writeError(w, http.StatusConflict, "want_delete_discogs_confirm", "Dieser Eintrag steht auf der Discogs-Wantlist. Bitte „Hier und bei Discogs löschen“ bestätigen.")
			return
		}
		if err := enqueueWantRemove(ctx, tx, uid, id, *rel, label, nil); err != nil {
			writeOutboxErr(w, err)
			return
		}
		reason = newMsg("reason_discogs_remove", "hier und bei Discogs gelöscht")
	} else {
		// Nur lokal: ein noch nicht gesendetes Hinzufügen wird verworfen; läuft
		// es gerade, erst den Ausgang klären.
		running, err := lockWantEntries(ctx, tx, uid, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to remove wantlist item")
			return
		}
		if running {
			writeErrorErr(w, http.StatusConflict, "want_add_in_progress", errWantAddBusy)
			return
		}
		if err := cancelWantEntries(ctx, tx, uid, id, newMsg("outbox_removed_local", "lokal gelöscht, nichts gesendet")); err != nil {
			writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to remove wantlist item")
			return
		}
	}
	if err := trashWantItem(ctx, tx, uid, id, reason); err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to remove wantlist item")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_save_failed", "Failed to remove wantlist item")
		return
	}
	if linked {
		a.kickOutbox()
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (a *App) handleRefreshWantlistValue(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")

	var releaseID *int64
	if err := a.db.QueryRow(r.Context(), `SELECT discogs_release_id FROM wantlist_items WHERE id = $1 AND user_id = $2`, id, uid).Scan(&releaseID); err != nil {
		writeError(w, http.StatusNotFound, "wantlist_not_found", "Wantlist item not found")
		return
	}
	if releaseID == nil || *releaseID <= 0 {
		writeError(w, http.StatusBadRequest, "record_not_linked", "Item is not linked to a Discogs release")
		return
	}

	da := a.getDiscogsAuth(r.Context(), uid)
	val, _, _, _, cur, _, err := a.fetchConditionPrices(r.Context(), *releaseID, "VG+", da)
	if err != nil || val == nil {
		writeError(w, http.StatusBadGateway, "price_unavailable", "No Discogs price available for this pressing")
		return
	}
	row := a.db.QueryRow(r.Context(), `
		UPDATE wantlist_items
		SET estimated_value = $1, value_currency = $2, updated_at = NOW()
		WHERE id = $3 AND user_id = $4
		RETURNING `+selectWantCols,
		val, normalizeCurrency(cur), id, uid,
	)
	updated, err := scanWantRow(row)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "value_save_failed", "Failed to save updated value")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (a *App) handleMoveWantToVault(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")

	var body struct {
		PurchasePrice   *float64  `json:"purchase_price"`
		MediaCondition  string    `json:"media_condition"`
		SleeveCondition string    `json:"sleeve_condition"`
		PurchaseSource  string    `json:"purchase_source"`
		Folders         *[]string `json:"folders"`
		// Eigene Felder des neuen Exemplars (nur in aside)
		CustomValuesPatch map[string]json.RawMessage `json:"custom_values_patch"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	customP, err := buildCustomPatch(r.Context(), a.db, uid, body.CustomValuesPatch)
	if err != nil {
		writeCustomError(w, err)
		return
	}

	row := a.db.QueryRow(r.Context(), `SELECT `+selectWantCols+` FROM wantlist_items WHERE id = $1 AND user_id = $2`, id, uid)
	want, err := scanWantRow(row)
	if err != nil {
		writeError(w, http.StatusNotFound, "wantlist_not_found", "Wantlist item not found")
		return
	}

	user, _ := a.loadUser(r.Context(), uid)
	cur := "GBP"
	if user != nil && user.Currency != "" {
		cur = user.Currency
	}

	mediaType := want.MediaType
	discCount := 1
	vinylSize := ""
	releaseFormat := ""
	rpm := ""
	formatDetails := want.FormatDetails
	genres := []string{}
	styles := []string{}
	tracklist := []Track{}
	barcode := ""
	matrix := ""
	coverURL := want.CoverURL
	thumbURL := want.ThumbURL
	discogsURL := want.DiscogsURL
	communityHave := 0
	communityWant := 0
	var originalYear *int
	var estVal, valLow, valMed, valHigh *float64
	estVal = want.EstimatedValue
	valCur := want.ValueCurrency
	if valCur == "" {
		valCur = cur
	}
	valSource := ""

	if want.DiscogsReleaseID != nil && *want.DiscogsReleaseID > 0 {
		da := a.getDiscogsAuth(r.Context(), uid)
		if detail, err := a.fetchDiscogsReleaseDetail(r.Context(), *want.DiscogsReleaseID, da); err == nil && detail != nil {
			if detail.MediaType != "" {
				mediaType = detail.MediaType
			}
			if detail.DiscCount > 0 {
				discCount = detail.DiscCount
			}
			vinylSize = detail.VinylSize
			releaseFormat = detail.ReleaseFormat
			rpm = detail.RPM
			if detail.FormatDetails != "" {
				formatDetails = detail.FormatDetails
			}
			if len(detail.Genres) > 0 {
				genres = detail.Genres
			}
			if len(detail.Styles) > 0 {
				styles = detail.Styles
			}
			if len(detail.Tracklist) > 0 {
				tracklist = detail.Tracklist
			}
			barcode = detail.Barcode
			matrix = detail.MatrixRunout
			if detail.CoverURL != "" {
				coverURL = detail.CoverURL
			}
			if detail.ThumbURL != "" {
				thumbURL = detail.ThumbURL
			}
			if detail.DiscogsURL != "" {
				discogsURL = detail.DiscogsURL
			}
			communityHave = detail.CommunityHave
			communityWant = detail.CommunityWant
			originalYear = detail.OriginalYear
		}
		cond := normalizeOptionalCondition(body.MediaCondition)
		if cond == "" {
			cond = "VG+"
		}
		if v, lo, med, hi, c, src, err := a.fetchConditionPrices(r.Context(), *want.DiscogsReleaseID, cond, da); err == nil && v != nil {
			estVal, valLow, valMed, valHigh, valCur, valSource = v, lo, med, hi, normalizeCurrency(c), src
		}
	}

	var artistSort string
	_ = a.db.QueryRow(r.Context(), `
		SELECT artist_sort FROM collection_items
		WHERE user_id = $1 AND LOWER(artist) = LOWER($2) AND artist_sort <> ''
		LIMIT 1
	`, uid, want.Artist).Scan(&artistSort)

	var folders []string
	if body.Folders != nil {
		folders = make([]string, 0, len(*body.Folders))
		for _, f := range *body.Folders {
			if s := strings.TrimSpace(f); s != "" {
				folders = append(folders, s)
			}
		}
	} else {
		folders = want.Folders
		if len(folders) == 0 && user != nil && strings.TrimSpace(user.DefaultFolder) != "" {
			folders = []string{strings.TrimSpace(user.DefaultFolder)}
		}
	}
	if folders == nil {
		folders = []string{}
	}
	genresJSON, _ := json.Marshal(genres)
	stylesJSON, _ := json.Marshal(styles)
	tracklistJSON, _ := json.Marshal(tracklist)
	foldersJSON, _ := json.Marshal(folders)

	var valUpdated any
	if estVal != nil {
		valUpdated = time.Now()
	}

	// In einer Transaktion: Exemplar anlegen, Wantlist-Eintrag entfernen und
	// (bei dry-run und on) das Hinzufügen zu Discogs einreihen, Ordner 1.
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_move_failed", "Failed to move item to collection")
		return
	}
	defer tx.Rollback(r.Context())
	createdRow := tx.QueryRow(r.Context(), `
		INSERT INTO collection_items (
			user_id, media_type, artist, artist_sort, title, release_year, label,
			catalog_number, matrix_runout, barcode, country,
			disc_count, vinyl_size, release_format, rpm,
			format_details, genres, styles, tracklist, cover_url, thumb_url,
			discogs_release_id, discogs_master_id, discogs_url,
			media_condition, sleeve_condition,
			purchase_price, purchase_currency, purchase_source,
			estimated_value, value_low, value_median, value_high,
			value_currency, value_source, value_updated_at,
			folders, notes, community_have, community_want, original_year, discogs_pending_since
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11,
			$12, $13, $14, $15,
			$16, $17, $18, $19, $20, $21,
			$22, $23, $24,
			$25, $26,
			$27, $28, $29,
			$30, $31, $32, $33,
			$34, $35, $36,
			$37, $38, $39, $40, $41, CASE WHEN $22::bigint > 0 THEN NOW() END
		)
		RETURNING `+selectItemCols,
		uid, normalizeMediaType(mediaType), want.Artist, artistSort, want.Title, want.ReleaseYear, want.Label,
		want.CatalogNumber, matrix, barcode, want.Country,
		discCount, vinylSize, releaseFormat, rpm,
		formatDetails, genresJSON, stylesJSON, tracklistJSON, coverURL, thumbURL,
		want.DiscogsReleaseID, want.DiscogsMasterID, discogsURL,
		normalizeOptionalCondition(body.MediaCondition), normalizeOptionalCondition(body.SleeveCondition),
		body.PurchasePrice, normalizeCurrency(cur), strings.TrimSpace(body.PurchaseSource),
		estVal, valLow, valMed, valHigh,
		normalizeCurrency(valCur), valSource, valUpdated,
		foldersJSON, want.Notes, communityHave, communityWant, originalYear,
	)
	createdItem, err := scanCollectionRow(createdRow)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_move_failed", "Failed to move item to collection")
		return
	}
	if !customP.empty() {
		if err := applyCustomPatch(r.Context(), tx, uid, createdItem.ID, customP); err != nil {
			writeCustomError(w, err)
			return
		}
		createdItem.CustomValues = map[string]json.RawMessage{}
		for k, v := range customP.set {
			b, _ := json.Marshal(v)
			createdItem.CustomValues[k] = b
		}
	}
	queueAdd := want.DiscogsReleaseID != nil && *want.DiscogsReleaseID > 0 && a.writeModeAllowsQueue()
	var addID int64
	if queueAdd {
		if addID, err = enqueueAdd(r.Context(), tx, uid, createdItem.ID, *want.DiscogsReleaseID, 1, createdItem.Artist+" – "+createdItem.Title); err != nil {
			writeError(w, http.StatusInternalServerError, "wantlist_move_failed", "Failed to move item to collection")
			return
		}
	}
	// Steht der Eintrag auf der Discogs-Wantlist, wird er dort erst entfernt,
	// wenn das Hinzufügen zur Sammlung bei Discogs bestätigt ist. Bis dahin
	// liegt er im Papierkorb; scheitert das Hinzufügen, kommt er zurück.
	if queueAdd && want.DiscogsSyncedAt != nil {
		if err := enqueueWantRemove(r.Context(), tx, uid, id, *want.DiscogsReleaseID, want.Artist+" – "+want.Title, &addID); err != nil {
			writeOutboxErr(w, err)
			return
		}
		if err := trashWantItem(r.Context(), tx, uid, id, newMsg("reason_moved_to_collection", "in die Sammlung übernommen")); err != nil {
			writeError(w, http.StatusInternalServerError, "wantlist_move_failed", "Failed to move item to collection")
			return
		}
	} else {
		running, err := lockWantEntries(r.Context(), tx, uid, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "wantlist_move_failed", "Failed to move item to collection")
			return
		}
		if running {
			writeErrorErr(w, http.StatusConflict, "want_add_in_progress", errWantAddBusy)
			return
		}
		if err := cancelWantEntries(r.Context(), tx, uid, id, newMsg("outbox_moved_local", "in die Sammlung übernommen, nichts gesendet")); err != nil {
			writeError(w, http.StatusInternalServerError, "wantlist_move_failed", "Failed to move item to collection")
			return
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM wantlist_items WHERE id = $1 AND user_id = $2`, id, uid); err != nil {
			writeError(w, http.StatusInternalServerError, "wantlist_move_failed", "Failed to move item to collection")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "wantlist_move_failed", "Failed to move item to collection")
		return
	}
	if queueAdd {
		a.kickOutbox()
	}
	a.kickReleaseQueue(r.Context())
	writeJSON(w, http.StatusCreated, createdItem)
}
