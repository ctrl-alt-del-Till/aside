package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func computeProfitLoss(item *CollectionItem) {
	if item.PurchasePrice != nil && item.EstimatedValue != nil {
		pl := math.Round((*item.EstimatedValue-*item.PurchasePrice)*100) / 100
		item.ProfitLoss = &pl
		if *item.PurchasePrice > 0 {
			pct := math.Round((pl / *item.PurchasePrice * 100)*10) / 10
			item.ProfitLossPct = &pct
		}
	}
}

type parsedSearchTerm struct {
	Field string // "", "artist", "label", "title", "cat", "year", "country"
	Value string
}

// searchPrefixes: Feld-Präfixe der Suche („artist: Beatles“).
var searchPrefixes = []struct{ prefix, field string }{
	{"artist:", "artist"}, {"label:", "label"}, {"title:", "title"},
	{"catno:", "cat"}, {"cat:", "cat"}, {"year:", "year"}, {"country:", "country"},
}

func matchPrefix(p string) (field, value string, ok bool) {
	lower := strings.ToLower(p)
	for _, sp := range searchPrefixes {
		if strings.HasPrefix(lower, sp.prefix) {
			return sp.field, strings.TrimSpace(p[len(sp.prefix):]), true
		}
	}
	return "", "", false
}

// wholePartPrefix: Nach dem Doppelpunkt folgt ein Leerzeichen.
func wholePartPrefix(p string) bool {
	i := strings.Index(p, ":")
	return i >= 0 && i+1 < len(p) && (p[i+1] == ' ' || p[i+1] == '\t')
}

// parseCompoundQuery zerlegt die Suche. Teile werden mit „;“ getrennt.
// Ein Teil mit Präfix und Leerzeichen danach („artist: The Beatles“) gilt als
// Ganzes für dieses Feld.
// Freier Text wird in Wörter zerlegt: Jedes Wort muss vorkommen, Reihenfolge
// und Feld sind egal. Ein einzelnes Wort mit Präfix („year:1977“) geht auch.
// Gleiche Regeln wie matchesTextQuery in frontend/src/filters.ts
// (gemeinsame Testfälle in testdata/search_cases.json).
func parseCompoundQuery(q string) []parsedSearchTerm {
	parts := strings.Split(q, ";")
	out := make([]parsedSearchTerm, 0, len(parts))
	for _, raw := range parts {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		// Präfix mit Leerzeichen danach: ganzer Teil („artist: The Beatles“)
		if field, v, ok := matchPrefix(p); ok && wholePartPrefix(p) {
			if v != "" {
				out = append(out, parsedSearchTerm{Field: field, Value: v})
			}
			continue
		}
		for _, word := range strings.Fields(p) {
			if field, v, ok := matchPrefix(word); ok {
				if v != "" {
					out = append(out, parsedSearchTerm{Field: field, Value: v})
				}
				continue
			}
			out = append(out, parsedSearchTerm{Field: "", Value: word})
		}
	}
	return out
}

func normalizeMediaType(m string) string {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "cd":
		return "cd"
	case "cassette", "tape":
		return "cassette"
	case "other":
		return "other"
	default:
		return "vinyl"
	}
}

func normalizeOptionalCondition(c string) string {
	switch strings.ToUpper(strings.TrimSpace(c)) {
	case "M", "MINT (M)", "MINT":
		return "M"
	case "NM", "NM OR M-", "NEAR MINT (NM OR M-)", "NEAR MINT":
		return "NM"
	case "VG+", "VERY GOOD PLUS (VG+)":
		return "VG+"
	case "VG", "VERY GOOD (VG)":
		return "VG"
	case "G+", "GOOD PLUS (G+)":
		return "G+"
	case "G", "GOOD (G)":
		return "G"
	case "F", "FAIR (F)":
		return "F"
	case "P", "POOR (P)":
		return "P"
	default:
		return ""
	}
}

// safeDiscogsURL: Links auf Discogs nur über https://www.discogs.com/ oder
// https://discogs.com/, alles andere (etwa javascript:) wird leer.
func safeDiscogsURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return ""
	}
	switch strings.ToLower(u.Host) {
	case "www.discogs.com", "discogs.com":
		return u.String()
	}
	return ""
}

func normalizeCondition(c string) string {
	if norm := normalizeOptionalCondition(c); norm != "" {
		return norm
	}
	return "VG+"
}

func scanCollectionRow(rows pgx.Row) (*CollectionItem, error) {
	var item CollectionItem
	var genresJSON, stylesJSON, tracklistJSON, foldersJSON, discPlaysJSON, discogsFieldsJSON []byte
	var purchaseDate *time.Time

	err := rows.Scan(
		&item.ID, &item.UserID, &item.MediaType, &item.Artist, &item.ArtistSort, &item.Title,
		&item.ReleaseYear, &item.OriginalYear, &item.Label, &item.CatalogNumber, &item.MatrixRunout,
		&item.Barcode, &item.Country,
		&item.DiscCount, &item.VinylSize, &item.ReleaseFormat, &item.RPM,
		&item.FormatDetails,
		&genresJSON, &stylesJSON, &tracklistJSON,
		&item.CoverURL, &item.ThumbURL,
		&item.DiscogsReleaseID, &item.DiscogsMasterID, &item.DiscogsURL,
		&item.MediaCondition, &item.SleeveCondition,
		&item.PurchasePrice, &item.PurchaseCurrency, &purchaseDate, &item.PurchaseSource,
		&item.EstimatedValue, &item.ValueLow, &item.ValueMedian, &item.ValueHigh,
		&item.ValueCurrency, &item.ValueSource, &item.ValueUpdatedAt,
		&item.IsSigned, &item.SignedBy, &item.LockValue, &foldersJSON,
		&item.PlayCount, &item.LastPlayedAt, &item.LastPlayedSide, &discPlaysJSON,
		&item.DiscogsListingID, &item.DiscogsListingStatus, &item.DiscogsListingPrice,
		&item.DiscogsListingURL, &item.DiscogsListingAllowOffers,
		&item.CommunityHave, &item.CommunityWant,
		&item.ShelfLocation,
		&item.Notes, &item.CreatedAt, &item.UpdatedAt,
		&item.DiscogsInstanceID, &item.DiscogsFolderID, &item.DiscogsRating, &item.DiscogsDateAdded,
		&discogsFieldsJSON, &item.DiscogsSyncedAt, &item.DiscogsLocalOnlySince,
		&item.DiscogsPendingSince, &item.DiscogsKeepLocal,
	)
	if err != nil {
		return nil, err
	}

	if purchaseDate != nil {
		s := purchaseDate.Format("2006-01-02")
		item.PurchaseDate = &s
	}
	_ = json.Unmarshal(genresJSON, &item.Genres)
	_ = json.Unmarshal(stylesJSON, &item.Styles)
	_ = json.Unmarshal(tracklistJSON, &item.Tracklist)
	_ = json.Unmarshal(foldersJSON, &item.Folders)
	_ = json.Unmarshal(discPlaysJSON, &item.DiscPlays)
	if item.Genres == nil {
		item.Genres = []string{}
	}
	if item.Styles == nil {
		item.Styles = []string{}
	}
	if item.Tracklist == nil {
		item.Tracklist = []Track{}
	}
	if item.Folders == nil {
		item.Folders = []string{}
	}
	item.DiscogsFields = map[string]string{}
	_ = json.Unmarshal(discogsFieldsJSON, &item.DiscogsFields)
	computeProfitLoss(&item)
	item.DiscogsURL = safeDiscogsURL(item.DiscogsURL)
	return &item, nil
}

const selectItemCols = `
	id, user_id, media_type, artist, COALESCE(artist_sort,''), title,
	release_year, original_year, COALESCE(label,''), COALESCE(catalog_number,''), COALESCE(matrix_runout,''),
	COALESCE(barcode,''), COALESCE(country,''),
	COALESCE(disc_count, 1), COALESCE(vinyl_size,''), COALESCE(release_format,''), COALESCE(rpm,''),
	COALESCE(format_details,''),
	genres, styles, tracklist,
	COALESCE(cover_url,''), COALESCE(thumb_url,''),
	discogs_release_id, discogs_master_id, COALESCE(discogs_url,''),
	media_condition, sleeve_condition,
	purchase_price, purchase_currency, purchase_date, COALESCE(purchase_source,''),
	estimated_value, value_low, value_median, value_high,
	value_currency, COALESCE(value_source,''), value_updated_at,
	COALESCE(is_signed, FALSE), COALESCE(signed_by,''), COALESCE(lock_value, FALSE), COALESCE(folders, '[]'::jsonb),
	COALESCE(play_count, 0), last_played_at, COALESCE(last_played_side,''), COALESCE(disc_plays, '{}'::jsonb),
	discogs_listing_id, COALESCE(discogs_listing_status,''), discogs_listing_price,
	COALESCE(discogs_listing_url,''), COALESCE(discogs_listing_allow_offers, FALSE),
	COALESCE(community_have, 0), COALESCE(community_want, 0),
	COALESCE(shelf_location,''),
	COALESCE(notes,''), created_at, updated_at,
	discogs_instance_id, discogs_folder_id, discogs_rating, discogs_date_added,
	COALESCE(discogs_fields, '{}'::jsonb), discogs_synced_at, discogs_local_only_since,
	discogs_pending_since, COALESCE(discogs_keep_local, FALSE)
`

func (a *App) handleListCollection(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	mediaType := strings.TrimSpace(r.URL.Query().Get("media_type"))
	sortBy := strings.TrimSpace(r.URL.Query().Get("sort"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 10000 {
		limit = 2000
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}

	where := []string{"user_id = $1"}
	args := []any{uid}
	argIdx := 2

	if mediaType != "" && mediaType != "all" {
		where = append(where, fmt.Sprintf("media_type = $%d", argIdx))
		args = append(args, normalizeMediaType(mediaType))
		argIdx++
	}

	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("signed")), "true") {
		where = append(where, "is_signed = TRUE")
	}

	genreFilter := strings.TrimSpace(r.URL.Query().Get("genre"))
	if genreFilter != "" && !strings.EqualFold(genreFilter, "all") {
		where = append(where, fmt.Sprintf(`(genres ? $%d OR styles ? $%d)`, argIdx, argIdx))
		args = append(args, genreFilter)
		argIdx++
	}

	folderFilter := strings.TrimSpace(r.URL.Query().Get("folder"))
	if folderFilter != "" && !strings.EqualFold(folderFilter, "all") {
		if folderFilter == "__unassigned__" {
			where = append(where, "jsonb_array_length(COALESCE(folders, '[]'::jsonb)) = 0")
		} else {
			where = append(where, fmt.Sprintf("COALESCE(folders, '[]'::jsonb) ? $%d", argIdx))
			args = append(args, folderFilter)
			argIdx++
		}
	}

	vinylFmt := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("vinyl_format")))
	switch vinylFmt {
	case "lp":
		where = append(where, "release_format = 'LP'")
	case "12":
		where = append(where, `vinyl_size = '12"'`)
	case "10":
		where = append(where, `vinyl_size = '10"'`)
	case "7":
		where = append(where, `(vinyl_size = '7"' OR (rpm = '45' AND vinyl_size <> '12"'))`)
	case "ep":
		where = append(where, "release_format = 'EP'")
	case "single":
		where = append(where, "release_format = 'Single'")
	case "boxset":
		where = append(where, "release_format = 'Box Set'")
	}

	if q != "" {
		for _, term := range parseCompoundQuery(q) {
			switch term.Field {
			case "artist":
				where = append(where, fmt.Sprintf("artist ILIKE $%d", argIdx))
				args = append(args, "%"+term.Value+"%")
				argIdx++
			case "label":
				where = append(where, fmt.Sprintf("label ILIKE $%d", argIdx))
				args = append(args, "%"+term.Value+"%")
				argIdx++
			case "title":
				where = append(where, fmt.Sprintf("title ILIKE $%d", argIdx))
				args = append(args, "%"+term.Value+"%")
				argIdx++
			case "cat":
				where = append(where, fmt.Sprintf("catalog_number ILIKE $%d", argIdx))
				args = append(args, "%"+term.Value+"%")
				argIdx++
			case "year":
				if yr, err := strconv.Atoi(term.Value); err == nil {
					where = append(where, fmt.Sprintf("release_year = $%d", argIdx))
					args = append(args, yr)
					argIdx++
				}
			case "country":
				where = append(where, fmt.Sprintf("(country ILIKE $%d OR EXISTS (SELECT 1 FROM discogs_releases dr WHERE dr.release_id = collection_items.discogs_release_id AND dr.fetched_at > NOW() - INTERVAL '6 hours' AND dr.country ILIKE $%d))", argIdx, argIdx))
				args = append(args, "%"+term.Value+"%")
				argIdx++
			default:
				// Ein Wort muss in irgendeinem Feld vorkommen (wie filters.ts).
				like := "%" + term.Value + "%"
				where = append(where, strings.ReplaceAll(`(
					artist ILIKE $N OR title ILIKE $N OR label ILIKE $N OR catalog_number ILIKE $N OR
					matrix_runout ILIKE $N OR barcode ILIKE $N OR format_details ILIKE $N OR signed_by ILIKE $N OR
					notes ILIKE $N OR shelf_location ILIKE $N OR country ILIKE $N OR
					EXISTS (SELECT 1 FROM jsonb_array_elements_text(COALESCE(folders,'[]'::jsonb) || COALESCE(genres,'[]'::jsonb) || COALESCE(styles,'[]'::jsonb)) v WHERE v ILIKE $N) OR
					EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(tracklist,'[]'::jsonb)) t WHERE t->>'title' ILIKE $N) OR
					EXISTS (SELECT 1 FROM discogs_releases dr WHERE dr.release_id = collection_items.discogs_release_id
						AND dr.fetched_at > NOW() - INTERVAL '6 hours' AND dr.search_text ILIKE $N)
				)`, "$N", "$"+strconv.Itoa(argIdx)))
				args = append(args, like)
				argIdx++
			}
		}
	}

	sortArtist := `COALESCE(NULLIF(LOWER(artist_sort), ''), REGEXP_REPLACE(LOWER(artist), '^(the|a|an)\s+', ''))`
	sortTitle := `REGEXP_REPLACE(LOWER(title), '^(the|a|an)\s+', '')`

	orderClause := "created_at DESC"
	switch sortBy {
	case "artist_asc":
		orderClause = sortArtist + " ASC, release_year ASC NULLS LAST, " + sortTitle + " ASC"
	case "title_asc":
		orderClause = sortTitle + " ASC, " + sortArtist + " ASC"
	case "year_desc":
		orderClause = "release_year DESC NULLS LAST, " + sortArtist + " ASC"
	case "year_asc":
		orderClause = "release_year ASC NULLS LAST, " + sortArtist + " ASC"
	case "orig_year_desc":
		orderClause = "COALESCE(NULLIF(original_year, 0), release_year) DESC NULLS LAST, " + sortArtist + " ASC"
	case "orig_year_asc":
		orderClause = "COALESCE(NULLIF(original_year, 0), release_year) ASC NULLS LAST, " + sortArtist + " ASC"
	case "value_desc":
		orderClause = "estimated_value DESC NULLS LAST, created_at DESC"
	case "pl_desc":
		orderClause = "(estimated_value - purchase_price) DESC NULLS LAST, created_at DESC"
	case "played_desc":
		orderClause = "last_played_at DESC NULLS LAST, play_count DESC, " + sortArtist + " ASC"
	case "plays_desc":
		orderClause = "play_count DESC, last_played_at DESC NULLS LAST, " + sortArtist + " ASC"
	case "demand_desc":
		orderClause = `CASE WHEN COALESCE(community_have, 0) > 0 THEN community_want::float / community_have::float WHEN COALESCE(community_want, 0) > 0 THEN 99.0 ELSE -1.0 END DESC, COALESCE(community_want, 0) DESC, ` + sortArtist + ` ASC`
	}

	query := fmt.Sprintf(`
		SELECT %s FROM collection_items
		WHERE %s
		ORDER BY %s
		LIMIT $%d OFFSET $%d
	`, selectItemCols, strings.Join(where, " AND "), orderClause, argIdx, argIdx+1)
	args = append(args, limit, offset)

	rows, err := a.db.Query(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "collection_load_failed", "Failed to load collection")
		return
	}
	defer rows.Close()

	items := make([]CollectionItem, 0)
	for rows.Next() {
		item, err := scanCollectionRow(rows)
		if err != nil {
			continue
		}
		items = append(items, *item)
	}

	_ = attachReleaseDetails(r.Context(), a.db, items, time.Now())
	if r.URL.Query().Get("view") == "list" {
		slimForList(items)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"count": len(items),
	})
}

func (a *App) handleGetItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	row := a.db.QueryRow(r.Context(), `SELECT `+selectItemCols+` FROM collection_items WHERE id = $1 AND user_id = $2`, id, uid)
	item, err := scanCollectionRow(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "record_load_failed", "Failed to load record")
		return
	}
	one := []CollectionItem{*item}
	_ = attachReleaseDetails(r.Context(), a.db, one, time.Now())
	writeJSON(w, http.StatusOK, one[0])
}

func (a *App) handleCreateItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req CollectionItem
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	req.Artist = strings.TrimSpace(req.Artist)
	req.ArtistSort = strings.TrimSpace(req.ArtistSort)
	req.Title = strings.TrimSpace(req.Title)
	if req.Artist == "" || req.Title == "" {
		writeError(w, http.StatusBadRequest, "artist_title_required", "Artist and title are required")
		return
	}
	if req.ArtistSort == "" {
		_ = a.db.QueryRow(r.Context(), `
			SELECT artist_sort FROM collection_items
			WHERE user_id = $1 AND LOWER(artist) = LOWER($2) AND artist_sort <> ''
			LIMIT 1
		`, uid, req.Artist).Scan(&req.ArtistSort)
	}

	user, _ := a.loadUser(r.Context(), uid)
	defaultCur := "GBP"
	if user != nil && user.Currency != "" {
		defaultCur = user.Currency
	}
	cleanedFolders := make([]string, 0, len(req.Folders))
	for _, f := range req.Folders {
		if s := strings.TrimSpace(f); s != "" {
			cleanedFolders = append(cleanedFolders, s)
		}
	}
	if len(cleanedFolders) == 0 && user != nil && user.DefaultFolder != "" {
		cleanedFolders = []string{user.DefaultFolder}
	}
	foldersJSON, _ := json.Marshal(cleanedFolders)

	req.MediaType = normalizeMediaType(req.MediaType)
	if req.DiscCount < 1 {
		req.DiscCount = 1
	}
	req.MediaCondition = normalizeOptionalCondition(req.MediaCondition)
	req.SleeveCondition = normalizeOptionalCondition(req.SleeveCondition)
	if req.PurchaseCurrency == "" {
		req.PurchaseCurrency = defaultCur
	} else {
		req.PurchaseCurrency = normalizeCurrency(req.PurchaseCurrency)
	}
	if req.ValueCurrency == "" {
		req.ValueCurrency = defaultCur
	} else {
		req.ValueCurrency = normalizeCurrency(req.ValueCurrency)
	}

	if req.Genres == nil {
		req.Genres = []string{}
	}
	if req.Styles == nil {
		req.Styles = []string{}
	}
	if req.Tracklist == nil {
		req.Tracklist = []Track{}
	}
	genresJSON, _ := json.Marshal(req.Genres)
	stylesJSON, _ := json.Marshal(req.Styles)
	tracklistJSON, _ := json.Marshal(req.Tracklist)

	var purchaseDate any
	if req.PurchaseDate != nil && strings.TrimSpace(*req.PurchaseDate) != "" {
		purchaseDate = strings.TrimSpace(*req.PurchaseDate)
	}

	var valUpdatedAt *time.Time
	if req.EstimatedValue != nil {
		now := time.Now()
		valUpdatedAt = &now
	}

	row := a.db.QueryRow(r.Context(), `
		INSERT INTO collection_items (
			user_id, media_type, artist, artist_sort, title, release_year, label,
			catalog_number, matrix_runout, barcode, country,
			disc_count, vinyl_size, release_format, rpm, format_details,
			genres, styles, tracklist, cover_url, thumb_url,
			discogs_release_id, discogs_master_id, discogs_url,
			media_condition, sleeve_condition,
			purchase_price, purchase_currency, purchase_date, purchase_source,
			estimated_value, value_low, value_median, value_high,
			value_currency, value_source, value_updated_at,
			is_signed, signed_by, lock_value, folders, notes,
			community_have, community_want, original_year, shelf_location,
			discogs_pending_since, discogs_keep_local
		) VALUES (
			$1, $2, $3, $42, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12, $13, $14, $15,
			$16, $17, $18, $19, $20,
			$21, $22, $23,
			$24, $25,
			$26, $27, $28, $29,
			$30, $31, $32, $33,
			$34, $35, $36,
			$37, $38, $39, $40, $41,
			$43, $44, $45, $46,
			CASE WHEN $21::bigint > 0 AND NOT $47 THEN NOW() END, $47
		) RETURNING `+selectItemCols,
		uid, req.MediaType, req.Artist, req.Title, req.ReleaseYear, req.Label,
		req.CatalogNumber, req.MatrixRunout, req.Barcode, req.Country,
		req.DiscCount, strings.TrimSpace(req.VinylSize), strings.TrimSpace(req.ReleaseFormat), strings.TrimSpace(req.RPM), req.FormatDetails,
		genresJSON, stylesJSON, tracklistJSON, req.CoverURL, req.ThumbURL,
		req.DiscogsReleaseID, req.DiscogsMasterID, safeDiscogsURL(req.DiscogsURL),
		req.MediaCondition, req.SleeveCondition,
		req.PurchasePrice, req.PurchaseCurrency, purchaseDate, req.PurchaseSource,
		req.EstimatedValue, req.ValueLow, req.ValueMedian, req.ValueHigh,
		req.ValueCurrency, req.ValueSource, valUpdatedAt,
		req.IsSigned, strings.TrimSpace(req.SignedBy), req.LockValue, foldersJSON, req.Notes, req.ArtistSort,
		req.CommunityHave, req.CommunityWant, req.OriginalYear, strings.TrimSpace(req.ShelfLocation),
		req.DiscogsKeepLocal,
	)

	item, err := scanCollectionRow(row)
	if err != nil {
		writeErrorErr(w, http.StatusInternalServerError, "record_save_failed", err)
		return
	}
	a.kickReleaseQueue(r.Context())
	writeJSON(w, http.StatusCreated, item)
}

func (a *App) handleUpdateItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")

	var req CollectionItem
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	req.Artist = strings.TrimSpace(req.Artist)
	req.ArtistSort = strings.TrimSpace(req.ArtistSort)
	req.Title = strings.TrimSpace(req.Title)
	if req.Artist == "" || req.Title == "" {
		writeError(w, http.StatusBadRequest, "artist_title_required", "Artist and title are required")
		return
	}
	if req.ArtistSort == "" {
		_ = a.db.QueryRow(r.Context(), `
			SELECT artist_sort FROM collection_items
			WHERE user_id = $1 AND LOWER(artist) = LOWER($2) AND artist_sort <> ''
			LIMIT 1
		`, uid, req.Artist).Scan(&req.ArtistSort)
	}

	req.MediaType = normalizeMediaType(req.MediaType)
	if req.DiscCount < 1 {
		req.DiscCount = 1
	}
	req.MediaCondition = normalizeOptionalCondition(req.MediaCondition)
	req.SleeveCondition = normalizeOptionalCondition(req.SleeveCondition)
	req.PurchaseCurrency = normalizeCurrency(req.PurchaseCurrency)
	req.ValueCurrency = normalizeCurrency(req.ValueCurrency)

	// Bei Exemplaren mit instance_id gehören Zustand, Notizen und Release-ID
	// bis Phase 3 Discogs: Änderungen werden abgelehnt.
	var curInstance, curRelease *int64
	var curMedia, curSleeve, curNotes, curCountry, curFormat string
	var curTracks []byte
	if err := a.db.QueryRow(r.Context(), `
		SELECT discogs_instance_id, discogs_release_id, media_condition, sleeve_condition, COALESCE(notes,''),
			COALESCE(country,''), COALESCE(format_details,''), COALESCE(tracklist,'[]'::jsonb)
		FROM collection_items WHERE id = $1 AND user_id = $2`, id, uid).Scan(&curInstance, &curRelease, &curMedia, &curSleeve, &curNotes,
		&curCountry, &curFormat, &curTracks); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "record_update_failed", "Failed to update record")
		return
	}
	if curInstance != nil {
		sameRelease := (curRelease == nil && req.DiscogsReleaseID == nil) ||
			(curRelease != nil && req.DiscogsReleaseID != nil && *curRelease == *req.DiscogsReleaseID)
		var oldTracks []Track
		_ = json.Unmarshal(curTracks, &oldTracks)
		if oldTracks == nil {
			oldTracks = []Track{}
		}
		reqTracks := req.Tracklist
		if reqTracks == nil {
			reqTracks = oldTracks // nicht mitgeschickt: unverändert
		}
		a1, _ := json.Marshal(oldTracks)
		b1, _ := json.Marshal(reqTracks)
		// Land, Format und Tracklist kommen bei verknüpften Exemplaren von Discogs (Phase 2b).
		if req.MediaCondition != normalizeOptionalCondition(curMedia) || req.SleeveCondition != normalizeOptionalCondition(curSleeve) ||
			req.Notes != curNotes || !sameRelease || req.Country != curCountry || req.FormatDetails != curFormat || string(a1) != string(b1) {
			writeError(w, http.StatusConflict, "discogs_locked", discogsLockedMessage)
			return
		}
		// Unverändert übernehmen (auch nicht normalisierte Altwerte)
		req.MediaCondition, req.SleeveCondition = curMedia, curSleeve
	}

	if req.Genres == nil {
		req.Genres = []string{}
	}
	if req.Styles == nil {
		req.Styles = []string{}
	}
	// Fehlt die Tracklist in der Anfrage (Detailansicht, schlanke Liste),
	// bleibt die gespeicherte erhalten.
	if req.Tracklist == nil {
		_ = json.Unmarshal(curTracks, &req.Tracklist)
		if req.Tracklist == nil {
			req.Tracklist = []Track{}
		}
	}
	genresJSON, _ := json.Marshal(req.Genres)
	stylesJSON, _ := json.Marshal(req.Styles)
	tracklistJSON, _ := json.Marshal(req.Tracklist)

	var purchaseDate any
	if req.PurchaseDate != nil && strings.TrimSpace(*req.PurchaseDate) != "" {
		purchaseDate = strings.TrimSpace(*req.PurchaseDate)
	}

	cleanedFolders := make([]string, 0, len(req.Folders))
	for _, f := range req.Folders {
		if s := strings.TrimSpace(f); s != "" {
			cleanedFolders = append(cleanedFolders, s)
		}
	}
	foldersJSON, _ := json.Marshal(cleanedFolders)

	row := a.db.QueryRow(r.Context(), `
		UPDATE collection_items SET
			media_type = $1, artist = $2, artist_sort = $42, title = $3, release_year = $4, label = $5,
			catalog_number = $6, matrix_runout = $7, barcode = $8, country = $9,
			disc_count = $10, vinyl_size = $11, release_format = $12, rpm = $13, format_details = $14,
			genres = $15, styles = $16, tracklist = $17, cover_url = $18, thumb_url = $19,
			discogs_release_id = $20, discogs_master_id = $21, discogs_url = $22,
			media_condition = $23, sleeve_condition = $24,
			purchase_price = $25, purchase_currency = $26, purchase_date = $27, purchase_source = $28,
			estimated_value = $29, value_low = $30, value_median = $31, value_high = $32,
			value_currency = $33, value_source = $34,
			is_signed = $35, signed_by = $36, lock_value = $37, folders = $38,
			shelf_location = $43,
			notes = $39, updated_at = NOW()
		WHERE id = $40 AND user_id = $41
		RETURNING `+selectItemCols,
		req.MediaType, req.Artist, req.Title, req.ReleaseYear, req.Label,
		req.CatalogNumber, req.MatrixRunout, req.Barcode, req.Country,
		req.DiscCount, strings.TrimSpace(req.VinylSize), strings.TrimSpace(req.ReleaseFormat), strings.TrimSpace(req.RPM), req.FormatDetails,
		genresJSON, stylesJSON, tracklistJSON, req.CoverURL, req.ThumbURL,
		req.DiscogsReleaseID, req.DiscogsMasterID, safeDiscogsURL(req.DiscogsURL),
		req.MediaCondition, req.SleeveCondition,
		req.PurchasePrice, req.PurchaseCurrency, purchaseDate, req.PurchaseSource,
		req.EstimatedValue, req.ValueLow, req.ValueMedian, req.ValueHigh,
		req.ValueCurrency, req.ValueSource,
		req.IsSigned, strings.TrimSpace(req.SignedBy), req.LockValue, foldersJSON,
		req.Notes, id, uid, strings.TrimSpace(req.ArtistSort), strings.TrimSpace(req.ShelfLocation),
	)

	item, err := scanCollectionRow(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "record_update_failed", "Failed to update record")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (a *App) handleLogSpin(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")

	var req struct {
		Side string `json:"side"`
		Undo bool   `json:"undo"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	side := strings.TrimSpace(req.Side)
	if len(side) > 160 {
		side = side[:160]
	}

	var row pgx.Row
	if req.Undo {
		row = a.db.QueryRow(r.Context(), `
			UPDATE collection_items
			SET play_count = GREATEST(0, COALESCE(play_count, 0) - 1),
			    last_played_at = CASE WHEN COALESCE(play_count, 0) <= 1 THEN NULL ELSE last_played_at END,
			    last_played_side = CASE WHEN COALESCE(play_count, 0) <= 1 THEN '' ELSE last_played_side END,
			    updated_at = NOW()
			WHERE id = $1 AND user_id = $2
			RETURNING `+selectItemCols, id, uid)
	} else if side != "" {
		row = a.db.QueryRow(r.Context(), `
			UPDATE collection_items
			SET play_count = COALESCE(play_count, 0) + 1,
			    last_played_at = NOW(),
			    last_played_side = $1,
			    disc_plays = jsonb_set(
			        COALESCE(disc_plays, '{}'::jsonb),
			        ARRAY[$1],
			        to_jsonb(COALESCE((COALESCE(disc_plays, '{}'::jsonb)->>$1)::int, 0) + 1),
			        true
			    ),
			    updated_at = NOW()
			WHERE id = $2 AND user_id = $3
			RETURNING `+selectItemCols, side, id, uid)
	} else {
		row = a.db.QueryRow(r.Context(), `
			UPDATE collection_items
			SET play_count = COALESCE(play_count, 0) + 1,
			    last_played_at = NOW(),
			    last_played_side = '',
			    updated_at = NOW()
			WHERE id = $1 AND user_id = $2
			RETURNING `+selectItemCols, id, uid)
	}

	item, err := scanCollectionRow(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "spin_failed", "Failed to log spin")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (a *App) handleDeleteItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	// Exemplare mit instance_id existieren bei Discogs. Lokal löschen würde der
	// nächste Abgleich rückgängig machen; Löschen bei Discogs kommt in Phase 3.
	var linked bool
	if err := a.db.QueryRow(r.Context(), `SELECT discogs_instance_id IS NOT NULL FROM collection_items WHERE id = $1 AND user_id = $2`, id, uid).Scan(&linked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
		return
	}
	if linked {
		writeError(w, http.StatusConflict, "record_linked_no_delete", "Dieses Exemplar ist mit Discogs verknüpft. Löschen ist erst mit der Schreibfunktion möglich.")
		return
	}
	// Nicht endgültig löschen: 30 Tage in den Papierkorb (samt Foto-Zeilen).
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
		return
	}
	defer tx.Rollback(r.Context())
	if err := trashCollectionItem(r.Context(), tx, uid, id, newMsg("reason_manual_delete", "von Hand gelöscht")); err != nil {
		writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "trash": true})
}

func (a *App) handlePortfolioStats(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	user, _ := a.loadUser(r.Context(), uid)
	currency := "GBP"
	if user != nil && user.Currency != "" {
		currency = user.Currency
	}

	rows, err := a.db.Query(r.Context(), `SELECT `+selectItemCols+` FROM collection_items WHERE user_id = $1`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stats_load_failed", "Failed to load stats")
		return
	}
	defer rows.Close()

	stats := PortfolioStats{
		Currency:    currency,
		ByMediaType: map[string]int{"vinyl": 0, "cd": 0, "cassette": 0, "other": 0},
		TopValuable: []CollectionItem{},
		TopGainers:  []CollectionItem{},
	}

	var all []CollectionItem
	for rows.Next() {
		item, err := scanCollectionRow(rows)
		if err != nil {
			continue
		}
		all = append(all, *item)
		stats.TotalItems++
		stats.ByMediaType[item.MediaType]++
		if item.PurchasePrice != nil {
			stats.PricedItems++
			stats.TotalInvested += *item.PurchasePrice
		}
		if item.EstimatedValue != nil {
			stats.ValuedItems++
			stats.TotalEstimatedVal += *item.EstimatedValue
		}
	}

	stats.TotalInvested = math.Round(stats.TotalInvested*100) / 100
	stats.TotalEstimatedVal = math.Round(stats.TotalEstimatedVal*100) / 100
	stats.TotalProfitLoss = math.Round((stats.TotalEstimatedVal-stats.TotalInvested)*100) / 100
	if stats.TotalInvested > 0 {
		stats.TotalProfitLossPct = math.Round((stats.TotalProfitLoss/stats.TotalInvested*100)*10) / 10
	}

	// Top valuable
	valued := make([]CollectionItem, 0)
	gainers := make([]CollectionItem, 0)
	for _, it := range all {
		if it.EstimatedValue != nil {
			valued = append(valued, it)
		}
		if it.ProfitLoss != nil {
			gainers = append(gainers, it)
		}
	}
	sort.Slice(valued, func(i, j int) bool { return *valued[i].EstimatedValue > *valued[j].EstimatedValue })
	if len(valued) > 5 {
		valued = valued[:5]
	}
	stats.TopValuable = valued

	sort.Slice(gainers, func(i, j int) bool { return *gainers[i].ProfitLoss > *gainers[j].ProfitLoss })
	if len(gainers) > 5 {
		gainers = gainers[:5]
	}
	stats.TopGainers = gainers

	writeJSON(w, http.StatusOK, stats)
}

func normalizeLocationPath(raw string) string {
	raw = strings.ReplaceAll(raw, ">", "/")
	parts := strings.Split(raw, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			clean = append(clean, s)
		}
	}
	return strings.Join(clean, " / ")
}

type LocationSummary struct {
	Path       string `json:"path"`
	Depth      int    `json:"depth"`
	DirectCnt  int    `json:"direct_count"`
	TotalCount int    `json:"total_count"`
}

func (a *App) loadCustomLocations(ctx context.Context, uid string) []string {
	var raw []byte
	if err := a.db.QueryRow(ctx, `SELECT COALESCE(custom_locations, '[]'::jsonb) FROM users WHERE id = $1`, uid).Scan(&raw); err != nil {
		return []string{}
	}
	var locs []string
	_ = json.Unmarshal(raw, &locs)
	if locs == nil {
		return []string{}
	}
	return locs
}

func (a *App) saveCustomLocations(ctx context.Context, uid string, locs []string) error {
	seen := make(map[string]bool)
	cleaned := make([]string, 0, len(locs))
	for _, l := range locs {
		norm := normalizeLocationPath(l)
		if norm == "" {
			continue
		}
		k := strings.ToLower(norm)
		if !seen[k] {
			seen[k] = true
			cleaned = append(cleaned, norm)
		}
	}
	b, _ := json.Marshal(cleaned)
	_, err := a.db.Exec(ctx, `UPDATE users SET custom_locations = $1::jsonb, updated_at = NOW() WHERE id = $2`, string(b), uid)
	return err
}

func (a *App) handleAddLocation(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	norm := normalizeLocationPath(req.Path)
	if norm == "" {
		writeError(w, http.StatusBadRequest, "location_required", "Location name is required")
		return
	}
	locs := a.loadCustomLocations(r.Context(), uid)
	locs = append(locs, norm)
	if err := a.saveCustomLocations(r.Context(), uid, locs); err != nil {
		writeError(w, http.StatusInternalServerError, "location_save_failed", "Failed to save location")
		return
	}
	updatedLocs := a.loadCustomLocations(r.Context(), uid)
	writeJSON(w, http.StatusOK, map[string]any{"path": norm, "custom_locations": updatedLocs})
}

func (a *App) handleListLocations(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	rows, err := a.db.Query(r.Context(), `
		SELECT COALESCE(shelf_location, ''), COUNT(*)
		FROM collection_items
		WHERE user_id = $1 AND TRIM(COALESCE(shelf_location, '')) <> ''
		GROUP BY COALESCE(shelf_location, '')
	`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "locations_load_failed", "Failed to load locations")
		return
	}
	defer rows.Close()

	byKey := make(map[string]*LocationSummary)
	for rows.Next() {
		var raw string
		var cnt int
		if rows.Scan(&raw, &cnt) != nil {
			continue
		}
		norm := normalizeLocationPath(raw)
		if norm == "" {
			continue
		}
		segs := strings.Split(norm, " / ")
		for i := range segs {
			p := strings.Join(segs[:i+1], " / ")
			k := strings.ToLower(p)
			entry, ok := byKey[k]
			if !ok {
				entry = &LocationSummary{Path: p, Depth: i}
				byKey[k] = entry
			}
			entry.TotalCount += cnt
			if i == len(segs)-1 {
				entry.DirectCnt += cnt
			}
		}
	}

	// Merge pre-created custom locations (even if 0 records are assigned yet)
	for _, raw := range a.loadCustomLocations(r.Context(), uid) {
		norm := normalizeLocationPath(raw)
		if norm == "" {
			continue
		}
		segs := strings.Split(norm, " / ")
		for i := range segs {
			p := strings.Join(segs[:i+1], " / ")
			k := strings.ToLower(p)
			if _, ok := byKey[k]; !ok {
				byKey[k] = &LocationSummary{Path: p, Depth: i}
			}
		}
	}

	out := make([]LocationSummary, 0, len(byKey))
	for _, v := range byKey {
		out = append(out, *v)
	}
	// Sort alphabetically (case-insensitive) so parent precedes children naturally
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if strings.ToLower(out[j].Path) < strings.ToLower(out[i].Path) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"locations": out})
}

func (a *App) handleRenameLocation(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	fromNorm := normalizeLocationPath(req.From)
	if fromNorm == "" {
		writeError(w, http.StatusBadRequest, "source_location_required", "Source location is required")
		return
	}
	toNorm := normalizeLocationPath(req.To)
	fromLower := strings.ToLower(fromNorm)
	prefixLower := fromLower + " / "

	rows, err := a.db.Query(r.Context(), `
		SELECT id, COALESCE(shelf_location, '')
		FROM collection_items
		WHERE user_id = $1 AND TRIM(COALESCE(shelf_location, '')) <> ''
	`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "locations_load_failed", "Failed to query locations")
		return
	}
	type upd struct {
		id  string
		loc string
	}
	var updates []upd
	for rows.Next() {
		var id, raw string
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		norm := normalizeLocationPath(raw)
		normLower := strings.ToLower(norm)
		if normLower == fromLower {
			updates = append(updates, upd{id: id, loc: toNorm})
		} else if strings.HasPrefix(normLower, prefixLower) {
			suffix := norm[len(fromNorm)+3:]
			newLoc := ""
			if toNorm != "" {
				newLoc = toNorm + " / " + suffix
			}
			updates = append(updates, upd{id: id, loc: newLoc})
		}
	}
	rows.Close()

	updated := 0
	for _, u := range updates {
		if _, err := a.db.Exec(r.Context(), `
			UPDATE collection_items SET shelf_location = $1, updated_at = NOW()
			WHERE id = $2 AND user_id = $3
		`, u.loc, u.id, uid); err == nil {
			updated++
		}
	}

	// Also update or prune matching entries in users.custom_locations
	curCustom := a.loadCustomLocations(r.Context(), uid)
	nextCustom := make([]string, 0, len(curCustom))
	for _, raw := range curCustom {
		norm := normalizeLocationPath(raw)
		normLower := strings.ToLower(norm)
		if normLower == fromLower {
			if toNorm != "" {
				nextCustom = append(nextCustom, toNorm)
			}
		} else if strings.HasPrefix(normLower, prefixLower) {
			if toNorm != "" {
				suffix := norm[len(fromNorm)+3:]
				nextCustom = append(nextCustom, toNorm+" / "+suffix)
			}
		} else if norm != "" {
			nextCustom = append(nextCustom, norm)
		}
	}
	_ = a.saveCustomLocations(r.Context(), uid, nextCustom)

	writeJSON(w, http.StatusOK, map[string]any{"updated": updated, "custom_locations": a.loadCustomLocations(r.Context(), uid)})
}

func (a *App) handleBulkUpdateItems(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		ItemIDs       []string `json:"item_ids"`
		ShelfLocation *string  `json:"shelf_location"`
		AddCircle     string   `json:"add_circle"`
		RemoveCircle  string   `json:"remove_circle"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	ids := dedupeStrings(req.ItemIDs)
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "no_items_selected", "No items selected")
		return
	}
	addCircle := strings.TrimSpace(req.AddCircle)
	removeCircle := strings.TrimSpace(req.RemoveCircle)
	if req.ShelfLocation == nil && addCircle == "" && removeCircle == "" {
		writeError(w, http.StatusBadRequest, "no_change_selected", "Select at least one change to apply")
		return
	}

	updated := 0
	if req.ShelfLocation != nil {
		norm := normalizeLocationPath(*req.ShelfLocation)
		tag, err := a.db.Exec(r.Context(), `
			UPDATE collection_items
			SET shelf_location = $1, updated_at = NOW()
			WHERE user_id = $2 AND id::text = ANY($3)
		`, norm, uid, ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "locations_update_failed", "Failed to update locations")
			return
		}
		updated = int(tag.RowsAffected())
	}

	if addCircle != "" || removeCircle != "" {
		rows, err := a.db.Query(r.Context(), `
			SELECT id, COALESCE(folders, '[]'::jsonb)
			FROM collection_items
			WHERE user_id = $1 AND id::text = ANY($2)
		`, uid, ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "groups_read_failed", "Failed to read item circles")
			return
		}
		type fUpd struct {
			id      string
			folders []string
		}
		var fUpdates []fUpd
		for rows.Next() {
			var id string
			var raw []byte
			if rows.Scan(&id, &raw) != nil {
				continue
			}
			var cur []string
			_ = json.Unmarshal(raw, &cur)
			next := make([]string, 0, len(cur)+1)
			hasAdd := false
			for _, f := range cur {
				if removeCircle != "" && strings.EqualFold(f, removeCircle) {
					continue
				}
				if addCircle != "" && strings.EqualFold(f, addCircle) {
					hasAdd = true
				}
				next = append(next, f)
			}
			if addCircle != "" && !hasAdd {
				next = append(next, addCircle)
			}
			fUpdates = append(fUpdates, fUpd{id: id, folders: next})
		}
		rows.Close()

		circleUpdated := 0
		for _, u := range fUpdates {
			b, _ := json.Marshal(u.folders)
			if _, err := a.db.Exec(r.Context(), `
				UPDATE collection_items SET folders = $1::jsonb, updated_at = NOW()
				WHERE id = $2 AND user_id = $3
			`, string(b), u.id, uid); err == nil {
				circleUpdated++
			}
		}
		if circleUpdated > updated {
			updated = circleUpdated
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"updated": updated})
}
