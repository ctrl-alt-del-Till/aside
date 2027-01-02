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
// Für die Suche in der Sammlung gilt parseSearch (search.go), hier nur noch
// für die Suche bei Discogs.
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

// safeImageURL: Bildadressen nur über https oder als eigener Pfad
// („/api/…“), sonst leer.
func safeImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "/") {
		if strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "/\\") || strings.ContainsAny(raw, "\\\n\r\t") {
			return ""
		}
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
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
	var genresJSON, stylesJSON, tracklistJSON, foldersJSON, discPlaysJSON, discogsFieldsJSON, customValuesJSON []byte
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
		&customValuesJSON,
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
	item.CustomValues = map[string]json.RawMessage{}
	_ = json.Unmarshal(customValuesJSON, &item.CustomValues)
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
	discogs_pending_since, COALESCE(discogs_keep_local, FALSE),
	` + customValuesSelectSQL + `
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

	// Eigenes Feld: sort=cf:<id>:asc|desc. Ohne Wert stehen Platten am Ende.
	// Unbekanntes oder gelöschtes Feld: Standardreihenfolge.
	if order, arg, ok := a.customSortClause(r.Context(), uid, sortBy, argIdx, sortArtist); ok {
		orderClause = order
		args = append(args, arg...)
		argIdx += len(arg)
	}

	// Freie Suche und Präfixe (search.go): erst über die ganze Sammlung
	// bewerten, dann mit den übrigen Filtern nach Stufe und Sortierung ordnen,
	// erst danach Limit und Offset.
	join := ""
	searchMode := ""
	if ps := parseSearch(q); !ps.empty {
		mode, hits, err := a.rankSearch(r.Context(), uid, ps)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "collection_load_failed", "Failed to load collection")
			return
		}
		searchMode = mode
		if len(hits) == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"items": []CollectionItem{}, "count": 0, "search_mode": mode})
			return
		}
		ids := make([]string, len(hits))
		stages := make([]int32, len(hits))
		for i, h := range hits {
			ids[i], stages[i] = h.ID, int32(h.Stage)
		}
		join = fmt.Sprintf(" JOIN unnest($%d::uuid[], $%d::int[]) AS srch(sid, sstage) ON srch.sid = collection_items.id", argIdx, argIdx+1)
		args = append(args, ids, stages)
		argIdx += 2
		orderClause = "srch.sstage ASC, " + orderClause
	}

	query := fmt.Sprintf(`
		SELECT %s FROM collection_items%s
		WHERE %s
		ORDER BY %s
		LIMIT $%d OFFSET $%d
	`, selectItemCols, join, strings.Join(where, " AND "), orderClause, argIdx, argIdx+1)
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
	res := map[string]any{"items": items, "count": len(items)}
	if searchMode != "" {
		res["search_mode"] = searchMode
	}
	writeJSON(w, http.StatusOK, res)
}

// rankSearch bewertet die Suche über alle Exemplare des Kontos (ohne die
// übrigen Filter), damit Server und Browser gleich entscheiden, ob es genaue
// Treffer gibt. Der Suchindex je Exemplar wird zwischengespeichert; eine
// Prüfsumme der durchsuchten Spalten (samt frischen Release-Details und
// eigenen Feldern) erkennt jede Änderung.
func (a *App) rankSearch(ctx context.Context, uid string, ps parsedSearch) (string, []searchHit, error) {
	now := time.Now()
	defs, err := loadCustomFieldDefs(ctx, a.db, uid)
	if err != nil {
		return "", nil, err
	}
	active := activeCustomDefs(defs)
	defsJSON, _ := json.Marshal(active)
	rows, err := a.db.Query(ctx, `
		SELECT ci.id::text, md5(concat_ws(chr(1), COALESCE(ci.artist,''), COALESCE(ci.title,''), COALESCE(ci.label,''),
			COALESCE(ci.catalog_number,''), COALESCE(ci.matrix_runout,''), COALESCE(ci.barcode,''), COALESCE(ci.format_details,''),
			COALESCE(ci.signed_by,''), COALESCE(ci.shelf_location,''), COALESCE(ci.notes,''), COALESCE(ci.folders::text,''),
			COALESCE(ci.genres::text,''), COALESCE(ci.styles::text,''), COALESCE(ci.tracklist::text,''), COALESCE(ci.country,''),
			COALESCE(ci.release_year::text,''), COALESCE(ci.original_year::text,''), COALESCE(ci.custom_values::text,''), COALESCE(ci.discogs_release_id::text,''),
			COALESCE(dr.fetched_at::text,'')))
		FROM collection_items ci
		LEFT JOIN discogs_releases dr ON dr.release_id = ci.discogs_release_id AND dr.fetched_at >= $2
		WHERE ci.user_id = $1
		ORDER BY ci.created_at DESC`, uid, now.Add(-releaseMaxAge))
	if err != nil {
		return "", nil, err
	}
	var ids, stamps []string
	for rows.Next() {
		var id, stamp string
		if err := rows.Scan(&id, &stamp); err != nil {
			rows.Close()
			return "", nil, err
		}
		ids = append(ids, id)
		stamps = append(stamps, stamp)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", nil, err
	}

	cache := a.searchCache.forUser(uid, string(defsJSON))
	idxs, missing := cache.lookup(ids, stamps)
	if len(missing) > 0 {
		need := make([]string, len(missing))
		for i, m := range missing {
			need[i] = ids[m]
		}
		rows, err := a.db.Query(ctx, `SELECT `+selectItemCols+` FROM collection_items WHERE user_id = $1 AND id = ANY($2::uuid[])`, uid, need)
		if err != nil {
			return "", nil, err
		}
		loaded := make([]CollectionItem, 0, len(need))
		for rows.Next() {
			item, err := scanCollectionRow(rows)
			if err != nil {
				rows.Close()
				return "", nil, err
			}
			loaded = append(loaded, *item)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return "", nil, err
		}
		if err := attachReleaseDetails(ctx, a.db, loaded, now); err != nil {
			return "", nil, err
		}
		byID := make(map[string]*searchIndex, len(loaded))
		for i := range loaded {
			byID[loaded[i].ID] = buildSearchIndex(&loaded[i], active)
		}
		for _, m := range missing {
			idx := byID[ids[m]]
			if idx == nil { // inzwischen gelöscht: nicht auffindbar
				idx = &searchIndex{tokens: map[string]bool{}}
			} else {
				cache.store(ids[m], stamps[m], idx)
			}
			idxs[m] = idx
		}
	}
	cache.prune(ids)
	mode, hits := searchIndexes(ids, idxs, ps)
	return mode, hits, nil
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
	// client_key: einmal je Speichern-Vorgang in der Oberfläche erzeugt. Doppeltes
	// Antippen von „Speichern“ legt so nur ein Exemplar an; absichtlich zweimal
	// dieselbe Pressung (neuer Vorgang, neuer Schlüssel) ergibt zwei.
	var body struct {
		CollectionItem
		ClientKey         string                     `json:"client_key"`
		CustomValuesPatch map[string]json.RawMessage `json:"custom_values_patch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	req := body.CollectionItem
	clientKey := strings.TrimSpace(body.ClientKey)
	if len(clientKey) > 100 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	// Eigene Felder nur über custom_values_patch, nie über custom_values.
	customPatch, err := buildCustomPatch(r.Context(), a.db, uid, body.CustomValuesPatch)
	if err != nil {
		writeCustomError(w, err)
		return
	}
	customJSON, _ := json.Marshal(customPatch.set)
	// Neue Platte mit Release-ID: zum Hinzufügen zu Discogs einreihen (nur bei
	// dry-run und on), außer „nur lokal“. Ordner nie 0, Standard 1.
	queueAdd := req.DiscogsReleaseID != nil && *req.DiscogsReleaseID > 0 && !req.DiscogsKeepLocal && a.writeModeAllowsQueue()
	addFolder := 1
	if queueAdd {
		f, err := a.validateAddFolder(r.Context(), uid, req.DiscogsFolderID)
		if err != nil {
			writeErrorErr(w, http.StatusBadRequest, "discogs_folder_invalid", err)
			return
		}
		addFolder = f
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

	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "record_save_failed", "Failed to save record")
		return
	}
	defer tx.Rollback(r.Context())
	var keyArg any
	if clientKey != "" {
		keyArg = clientKey
	}
	row := tx.QueryRow(r.Context(), `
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
			discogs_pending_since, discogs_keep_local, create_key, custom_values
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
			CASE WHEN $21::bigint > 0 AND NOT $47 THEN NOW() END, $47, $48, $49::jsonb
		) ON CONFLICT (user_id, create_key) WHERE create_key IS NOT NULL DO NOTHING
		RETURNING `+selectItemCols,
		uid, req.MediaType, req.Artist, req.Title, req.ReleaseYear, req.Label,
		req.CatalogNumber, req.MatrixRunout, req.Barcode, req.Country,
		req.DiscCount, strings.TrimSpace(req.VinylSize), strings.TrimSpace(req.ReleaseFormat), strings.TrimSpace(req.RPM), req.FormatDetails,
		genresJSON, stylesJSON, tracklistJSON, safeImageURL(req.CoverURL), safeImageURL(req.ThumbURL),
		req.DiscogsReleaseID, req.DiscogsMasterID, safeDiscogsURL(req.DiscogsURL),
		req.MediaCondition, req.SleeveCondition,
		req.PurchasePrice, req.PurchaseCurrency, purchaseDate, req.PurchaseSource,
		req.EstimatedValue, req.ValueLow, req.ValueMedian, req.ValueHigh,
		req.ValueCurrency, req.ValueSource, valUpdatedAt,
		req.IsSigned, strings.TrimSpace(req.SignedBy), req.LockValue, foldersJSON, req.Notes, req.ArtistSort,
		req.CommunityHave, req.CommunityWant, req.OriginalYear, a.canonicalLocation(r.Context(), tx, uid, req.ShelfLocation),
		req.DiscogsKeepLocal, keyArg, string(customJSON),
	)

	item, err := scanCollectionRow(row)
	if errors.Is(err, pgx.ErrNoRows) && clientKey != "" {
		// Schon mit diesem Schlüssel angelegt (doppeltes Antippen): vorhandenes liefern.
		_ = tx.Rollback(r.Context())
		existing, err := scanCollectionRow(a.db.QueryRow(r.Context(), `SELECT `+selectItemCols+` FROM collection_items WHERE user_id = $1 AND create_key = $2`, uid, clientKey))
		if err != nil {
			writeErrorErr(w, http.StatusInternalServerError, "record_save_failed", err)
			return
		}
		writeJSON(w, http.StatusOK, existing)
		return
	}
	if err != nil {
		writeErrorErr(w, http.StatusInternalServerError, "record_save_failed", err)
		return
	}
	if queueAdd {
		if _, err := enqueueAdd(r.Context(), tx, uid, item.ID, *req.DiscogsReleaseID, addFolder, item.Artist+" – "+item.Title); err != nil {
			writeErrorErr(w, http.StatusInternalServerError, "record_save_failed", err)
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeErrorErr(w, http.StatusInternalServerError, "record_save_failed", err)
		return
	}
	if queueAdd {
		a.kickOutbox()
	}
	a.kickReleaseQueue(r.Context())
	writeJSON(w, http.StatusCreated, item)
}

// discogsEditBase: Zustand und Notizen beim Öffnen der Bearbeitung.
type discogsEditBase struct {
	Media  *string `json:"media_condition"`
	Sleeve *string `json:"sleeve_condition"`
	Notes  *string `json:"notes"`
}

func (a *App) handleUpdateItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")

	// discogs_base: Zustand und Notizen, wie sie beim Öffnen der Bearbeitung
	// waren (nur verknüpfte Exemplare). So werden alte Werte aus einem offenen
	// Fenster nie für eine Änderung gehalten.
	var body struct {
		CollectionItem
		DiscogsBase       *discogsEditBase           `json:"discogs_base"`
		CustomValuesPatch map[string]json.RawMessage `json:"custom_values_patch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	req := body.CollectionItem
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
	rawMedia, rawSleeve := strings.TrimSpace(req.MediaCondition), strings.TrimSpace(req.SleeveCondition)
	req.MediaCondition = normalizeOptionalCondition(req.MediaCondition)
	req.SleeveCondition = normalizeOptionalCondition(req.SleeveCondition)
	req.PurchaseCurrency = normalizeCurrency(req.PurchaseCurrency)
	req.ValueCurrency = normalizeCurrency(req.ValueCurrency)

	// Bei Exemplaren mit instance_id gehören Zustand, Notizen und Release-ID
	// Discogs. Zustand und Notizen gehen über die Warteschlange zu Discogs
	// (nur mit DISCOGS_WRITE_MODE dry-run oder on), der Rest ist nur lesbar.
	var curInstance, curRelease *int64
	var curMedia, curSleeve, curNotes, curCountry, curFormat string
	type discogsChange struct {
		kind  string
		value any
	}
	var discogsChanges []discogsChange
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
	// Unbekannter Zustand („Super“) wird nicht zu leer, sondern abgelehnt.
	// Unverändert zurückgeschickte Altwerte bleiben erlaubt.
	for _, c := range []struct{ raw, cur string }{{rawMedia, curMedia}, {rawSleeve, curSleeve}} {
		if c.raw != "" && normalizeOptionalCondition(c.raw) == "" && c.raw != strings.TrimSpace(c.cur) {
			writeError(w, http.StatusBadRequest, "condition_invalid", "Unbekannter Zustand")
			return
		}
	}
	// Land und Format: beide Seiten gleich gekürzt vergleichen, unveränderte
	// Werte aus der Datenbank behalten (Discogs liefert z. B. „Red Translucent “).
	if strings.TrimSpace(req.Country) == strings.TrimSpace(curCountry) {
		req.Country = curCountry
	}
	if strings.TrimSpace(req.FormatDetails) == strings.TrimSpace(curFormat) {
		req.FormatDetails = curFormat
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
		if !sameRelease || req.Country != curCountry || req.FormatDetails != curFormat || string(a1) != string(b1) {
			writeError(w, http.StatusConflict, "discogs_locked", discogsLockedMessage)
			return
		}
		// Je Feld: unverändert gegenüber dem Ausgangswert heißt keine Änderung
		// (aktueller Stand bleibt, auch wenn er inzwischen anders ist). Geändert
		// und Ausgangswert = aktueller Stand: einreihen. Geändert, aber der Stand
		// hat sich inzwischen geändert: 409, nichts speichern.
		base := body.DiscogsBase
		if base == nil {
			base = &discogsEditBase{}
		}
		stale := false
		var changed []string
		current := map[string]string{}
		for _, f := range []struct {
			kind, key string
			sent      *string
			cur       string
			base      *string
			norm      func(string) string
		}{
			{outboxKindMedia, "media_condition", &req.MediaCondition, curMedia, base.Media, normalizeOptionalCondition},
			{outboxKindSleeve, "sleeve_condition", &req.SleeveCondition, curSleeve, base.Sleeve, normalizeOptionalCondition},
			{outboxKindNotes, "notes", &req.Notes, curNotes, base.Notes, normalizeNotes},
		} {
			sent, cur := f.norm(*f.sent), f.norm(f.cur)
			switch {
			case sent == cur || (f.base != nil && sent == f.norm(*f.base)):
				*f.sent = f.cur // unverändert übernehmen (auch nicht normalisierte Altwerte)
			case f.base == nil:
				stale = true
			case f.norm(*f.base) == cur:
				*f.sent = sent
				discogsChanges = append(discogsChanges, discogsChange{f.kind, sent})
			default:
				changed = append(changed, f.key)
				current[f.key] = cur
			}
		}
		if stale {
			writeError(w, http.StatusConflict, "discogs_edit_stale", "Diese Fassung der App ist veraltet. Bitte die Seite neu laden und die Änderung wiederholen.")
			return
		}
		if len(changed) > 0 {
			writeErrorMsg(w, http.StatusConflict, newMsg("discogs_field_changed",
				"Zustand oder Notizen wurden inzwischen geändert. Bitte wählen, welcher Wert gilt.", "fields", changed, "current", current))
			return
		}
		if len(discogsChanges) > 0 && !a.writeModeAllowsQueue() {
			writeError(w, http.StatusConflict, "discogs_locked", discogsLockedMessage)
			return
		}
	}

	// Eigene Felder: nur die mitgeschickten Änderungen (custom_values_patch).
	// custom_values aus dem Exemplar (auch von einer alten App-Fassung) wird
	// nie geschrieben.
	customPatch, err := buildCustomPatch(r.Context(), a.db, uid, body.CustomValuesPatch)
	if err != nil {
		writeCustomError(w, err)
		return
	}

	// Lokale Änderung und Einträge in der Warteschlange in einer Transaktion.
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "record_update_failed", "Failed to update record")
		return
	}
	defer tx.Rollback(r.Context())
	for _, c := range discogsChanges {
		if _, err := enqueueDiscogsChange(r.Context(), tx, uid, id, c.kind, c.value); err != nil {
			writeOutboxErr(w, err)
			return
		}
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
	if err := applyCustomPatch(r.Context(), tx, uid, id, customPatch); err != nil {
		writeCustomError(w, err)
		return
	}

	cleanedFolders := make([]string, 0, len(req.Folders))
	for _, f := range req.Folders {
		if s := strings.TrimSpace(f); s != "" {
			cleanedFolders = append(cleanedFolders, s)
		}
	}
	foldersJSON, _ := json.Marshal(cleanedFolders)

	row := tx.QueryRow(r.Context(), `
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
		genresJSON, stylesJSON, tracklistJSON, safeImageURL(req.CoverURL), safeImageURL(req.ThumbURL),
		req.DiscogsReleaseID, req.DiscogsMasterID, safeDiscogsURL(req.DiscogsURL),
		req.MediaCondition, req.SleeveCondition,
		req.PurchasePrice, req.PurchaseCurrency, purchaseDate, req.PurchaseSource,
		req.EstimatedValue, req.ValueLow, req.ValueMedian, req.ValueHigh,
		req.ValueCurrency, req.ValueSource,
		req.IsSigned, strings.TrimSpace(req.SignedBy), req.LockValue, foldersJSON,
		req.Notes, id, uid, strings.TrimSpace(req.ArtistSort), a.canonicalLocation(r.Context(), tx, uid, req.ShelfLocation),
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
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "record_update_failed", "Failed to update record")
		return
	}
	if len(discogsChanges) > 0 {
		a.kickOutbox()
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
	ctx := r.Context()
	var linked bool
	if err := a.db.QueryRow(ctx, `SELECT discogs_instance_id IS NOT NULL FROM collection_items WHERE id = $1 AND user_id = $2`, id, uid).Scan(&linked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
		return
	}
	// Verknüpfte Exemplare: nur „Hier und bei Discogs löschen“ (discogs=1), nie
	// nur lokal, sonst legt der nächste Abgleich es wieder an.
	if linked && !a.writeModeAllowsQueue() {
		writeError(w, http.StatusConflict, "record_linked_no_delete", "Dieses Exemplar ist mit Discogs verknüpft. Löschen geht nur zusammen mit Discogs, wenn das Schreiben zu Discogs eingeschaltet ist.")
		return
	}
	if linked && r.URL.Query().Get("discogs") != "1" {
		writeError(w, http.StatusConflict, "record_delete_discogs_confirm", "Verknüpfte Exemplare lassen sich nur hier und bei Discogs zugleich löschen.")
		return
	}
	// Nicht endgültig löschen: 30 Tage in den Papierkorb (samt Foto-Zeilen).
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
		return
	}
	defer tx.Rollback(ctx)
	reason := newMsg("reason_manual_delete", "von Hand gelöscht")
	if linked {
		if err := enqueueRemove(ctx, tx, uid, id); err != nil {
			switch {
			case errors.Is(err, errOutboxBusy):
				writeErrorErr(w, http.StatusConflict, "record_outbox_busy", err)
			default:
				writeOutboxErr(w, err)
			}
			return
		}
		reason = newMsg("reason_discogs_remove", "hier und bei Discogs gelöscht")
	} else {
		// Wartet die Platte auf das Hinzufügen: noch nicht gesendet (oder
		// eindeutig abgelehnt) heißt verwerfen; läuft das Senden, erst den
		// Ausgang klären. Geprüft mit Sperre auf den Einträgen.
		busy, err := lockAddForItem(ctx, tx, uid, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
			return
		}
		if busy {
			writeErrorErr(w, http.StatusConflict, "record_add_in_progress", errAddInProgress)
			return
		}
		if err := cancelPendingAdd(ctx, tx, uid, id, newMsg("outbox_item_deleted", "Exemplar lokal gelöscht, nichts gesendet")); err != nil {
			writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
			return
		}
	}
	if err := trashCollectionItem(ctx, tx, uid, id, reason); err != nil {
		writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "record_delete_failed", "Failed to delete record")
		return
	}
	if linked {
		a.kickOutbox()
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

func (a *App) handleBulkUpdateItems(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		ItemIDs       []string `json:"item_ids"`
		ShelfLocation *string  `json:"shelf_location"`
		AddCircle     string   `json:"add_circle"`
		RemoveCircle  string   `json:"remove_circle"`
		// Discogs-Werte (nur verknüpfte Exemplare, werden eingereiht)
		DiscogsRating   *int `json:"discogs_rating"`
		DiscogsFolderID *int `json:"discogs_folder_id"`
		// Eigene Felder: nur die genannten Felder; null heißt leeren.
		CustomValuesPatch map[string]json.RawMessage `json:"custom_values_patch"`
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
	if len(ids) > 10000 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	addCircle := strings.TrimSpace(req.AddCircle)
	removeCircle := strings.TrimSpace(req.RemoveCircle)
	discogsChange := req.DiscogsRating != nil || req.DiscogsFolderID != nil
	customChange := len(req.CustomValuesPatch) > 0
	if req.ShelfLocation == nil && addCircle == "" && removeCircle == "" && !discogsChange && !customChange {
		writeError(w, http.StatusBadRequest, "no_change_selected", "Select at least one change to apply")
		return
	}
	if discogsChange {
		if !a.writeModeAllowsQueue() {
			writeErrorErr(w, http.StatusConflict, "discogs_write_off", errDiscogsWriteOff)
			return
		}
		if err := a.validateDiscogsValues(r.Context(), uid, req.DiscogsRating, req.DiscogsFolderID); err != nil {
			writeErrorErr(w, http.StatusBadRequest, "invalid_request", err)
			return
		}
	}
	var customP *customPatch
	if customChange {
		p, err := buildCustomPatch(r.Context(), a.db, uid, req.CustomValuesPatch)
		if err != nil {
			writeCustomError(w, err)
			return
		}
		customP = p
	}

	// Alle Änderungen in einer Transaktion: scheitert eine, bleibt alles beim Alten.
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(r.Context())

	updated := 0
	discogsQueued, discogsSkipped := 0, 0
	if discogsChange {
		// Nicht verknüpfte Exemplare werden übersprungen.
		rows, err := tx.Query(r.Context(), `SELECT id::text, discogs_instance_id IS NOT NULL FROM collection_items WHERE user_id = $1 AND id::text = ANY($2) ORDER BY id`, uid, ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "Fehler")
			return
		}
		var linkedIDs []string
		for rows.Next() {
			var id string
			var linked bool
			if rows.Scan(&id, &linked) == nil {
				if linked {
					linkedIDs = append(linkedIDs, id)
				} else {
					discogsSkipped++
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "Fehler")
			return
		}
		for _, id := range linkedIDs {
			if err := enqueueItemDiscogs(r.Context(), tx, uid, id, req.DiscogsRating, req.DiscogsFolderID); err != nil {
				writeOutboxErr(w, err)
				return
			}
			discogsQueued++
		}
		updated = discogsQueued
	}
	if req.ShelfLocation != nil {
		norm := a.canonicalLocation(r.Context(), tx, uid, *req.ShelfLocation)
		tag, err := tx.Exec(r.Context(), `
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
		rows, err := tx.Query(r.Context(), `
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
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "groups_read_failed", "Failed to read item circles")
			return
		}

		circleUpdated := 0
		for _, u := range fUpdates {
			b, _ := json.Marshal(u.folders)
			if _, err := tx.Exec(r.Context(), `
				UPDATE collection_items SET folders = $1::jsonb, updated_at = NOW()
				WHERE id = $2 AND user_id = $3
			`, string(b), u.id, uid); err != nil {
				writeError(w, http.StatusInternalServerError, "groups_read_failed", "Failed to read item circles")
				return
			}
			circleUpdated++
		}
		if circleUpdated > updated {
			updated = circleUpdated
		}
	}

	var undo []customUndoChange
	if customP != nil && !customP.empty() {
		n, changes, err := applyCustomPatchBulk(r.Context(), tx, uid, ids, customP)
		if err != nil {
			writeCustomError(w, err)
			return
		}
		undo = changes
		if n > updated {
			updated = n
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if discogsQueued > 0 {
		a.kickOutbox()
	}
	resp := map[string]any{"updated": updated, "discogs_queued": discogsQueued, "discogs_skipped": discogsSkipped}
	if customP != nil {
		if undo == nil {
			undo = []customUndoChange{}
		}
		resp["custom_undo"] = undo
	}
	writeJSON(w, http.StatusOK, resp)
}
