package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Lokalen Stand laden und einen Abgleich-Plan in einer Transaktion einspielen.

var (
	errPlanChanged  = errCode("sync_plan_changed", "Der Stand hat sich seit der Vorschau geändert. Bitte eine neue Vorschau erstellen.")
	errDiscardEmpty = errCode("discard_empty", discardEmptyMessage)
)

func loadLocalItems(ctx context.Context, db dbConn, uid string, forUpdate bool) ([]localItem, error) {
	q := `
		SELECT ci.id::text, ci.created_at, ci.discogs_local_only_since,
			ci.artist, ci.title, ci.release_year, COALESCE(ci.label,''), COALESCE(ci.catalog_number,''),
			ci.media_type, COALESCE(ci.disc_count,1), COALESCE(ci.vinyl_size,''), COALESCE(ci.release_format,''),
			COALESCE(ci.rpm,''), COALESCE(ci.format_details,''),
			COALESCE(ci.genres,'[]'::jsonb), COALESCE(ci.styles,'[]'::jsonb), COALESCE(ci.cover_url,''), COALESCE(ci.thumb_url,''),
			ci.discogs_release_id, ci.discogs_master_id, COALESCE(ci.discogs_url,''),
			ci.discogs_instance_id, ci.discogs_folder_id, ci.discogs_rating, ci.discogs_date_added, ci.discogs_fields,
			ci.media_condition, ci.sleeve_condition, COALESCE(ci.notes,''),
			COALESCE(ci.shelf_location,''),
			EXISTS (SELECT 1 FROM item_photos ph WHERE ph.item_id = ci.id),
			(ci.purchase_price IS NOT NULL OR ci.purchase_date IS NOT NULL OR COALESCE(ci.purchase_source,'') <> ''),
			EXISTS (SELECT 1 FROM playlists pl WHERE pl.user_id = ci.user_id AND pl.item_ids @> jsonb_build_array(ci.id::text)),
			ci.discogs_pending_since, COALESCE(ci.discogs_keep_local, FALSE)
		FROM collection_items ci
		WHERE ci.user_id = $1
		ORDER BY ci.created_at, ci.id`
	if forUpdate {
		q += ` FOR UPDATE OF ci`
	}
	rows, err := db.Query(ctx, q, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []localItem
	for rows.Next() {
		var l localItem
		var genres, styles, fields []byte
		var hasPhotos, hasPurchase, inPlaylist bool
		o := &l.Owned
		if err := rows.Scan(&l.ID, &l.CreatedAt, &l.LocalOnlySince,
			&o.Artist, &o.Title, &o.ReleaseYear, &o.Label, &o.CatalogNumber,
			&o.MediaType, &o.DiscCount, &o.VinylSize, &o.ReleaseFormat, &o.RPM, &o.FormatDetails,
			&genres, &styles, &o.CoverURL, &o.ThumbURL,
			&o.ReleaseID, &o.MasterID, &o.DiscogsURL,
			&o.InstanceID, &o.FolderID, &o.Rating, &o.DateAdded, &fields,
			&o.MediaCondition, &o.SleeveCondition, &o.Notes,
			&l.ShelfLocation, &hasPhotos, &hasPurchase, &inPlaylist,
			&l.PendingSince, &l.KeepLocal,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(genres, &o.Genres)
		_ = json.Unmarshal(styles, &o.Styles)
		o.Genres, o.Styles = nonNilStrings(o.Genres), nonNilStrings(o.Styles)
		o.Fields = map[string]string{}
		_ = json.Unmarshal(fields, &o.Fields)
		if o.DateAdded != nil {
			t := o.DateAdded.UTC()
			o.DateAdded = &t
		}
		if l.ShelfLocation != "" {
			l.LocalData = append(l.LocalData, "shelf_location")
		}
		if hasPhotos {
			l.LocalData = append(l.LocalData, "photos")
		}
		if hasPurchase {
			l.LocalData = append(l.LocalData, "purchase")
		}
		if inPlaylist {
			l.LocalData = append(l.LocalData, "playlists")
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func loadLocalWants(ctx context.Context, db dbConn, uid string, forUpdate bool) ([]localWant, error) {
	q := `
		SELECT id::text, discogs_release_id, discogs_synced_at, artist, title, release_year, label, catalog_number,
			format_details, media_type, cover_url, thumb_url, discogs_master_id, discogs_url, discogs_notes,
			discogs_rating, discogs_date_added
		FROM wantlist_items WHERE user_id = $1 ORDER BY created_at, id`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rows, err := db.Query(ctx, q, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []localWant
	for rows.Next() {
		var w localWant
		o := &w.Owned
		if err := rows.Scan(&w.ID, &w.ReleaseID, &w.SyncedAt, &o.Artist, &o.Title, &o.ReleaseYear, &o.Label, &o.CatalogNumber,
			&o.FormatDetails, &o.MediaType, &o.CoverURL, &o.ThumbURL, &o.MasterID, &o.DiscogsURL, &o.Notes,
			&o.Rating, &o.DateAdded); err != nil {
			return nil, err
		}
		if o.DateAdded != nil {
			t := o.DateAdded.UTC()
			o.DateAdded = &t
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func loadDecisions(ctx context.Context, db dbConn, uid string) (map[int64]string, error) {
	rows, err := db.Query(ctx, `SELECT instance_id, COALESCE(item_id::text, '') FROM discogs_match_decisions WHERE user_id = $1`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var iid int64
		var item string
		if err := rows.Scan(&iid, &item); err != nil {
			return nil, err
		}
		out[iid] = item
	}
	return out, rows.Err()
}

func loadUserFieldMap(ctx context.Context, db dbConn, uid string) (map[string]int, error) {
	var raw []byte
	if err := db.QueryRow(ctx, `SELECT COALESCE(discogs_field_map, '{}'::jsonb) FROM users WHERE id = $1`, uid).Scan(&raw); err != nil {
		return nil, err
	}
	m := map[string]int{}
	_ = json.Unmarshal(raw, &m)
	return m, nil
}

// buildPlan berechnet den Plan aus Snapshot und aktuellem lokalem Stand.
func buildPlan(ctx context.Context, db dbConn, uid, mode string, snap *discogsSnapshot, confirmDeletes, forUpdate bool, confirmPending ...bool) (*syncPlan, error) {
	um, err := loadUserFieldMap(ctx, db, uid)
	if err != nil {
		return nil, err
	}
	local, err := loadLocalItems(ctx, db, uid, forUpdate)
	if err != nil {
		return nil, err
	}
	if mode != syncModeDiscard {
		open, err := loadOpenWriteKinds(ctx, db, uid)
		if err != nil {
			return nil, err
		}
		for i := range local {
			local[i].OpenWrites = open[local[i].ID]
		}
	}
	in := planInput{Mode: mode, Snap: snap, Local: local, FieldMap: resolveFieldMap(snap.Fields, um), ConfirmDeletes: confirmDeletes}
	if len(confirmPending) > 0 {
		in.ConfirmPending = confirmPending[0]
	}
	if mode == syncModeDiscard {
		if err := db.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM playlists WHERE user_id = $1), (SELECT COUNT(*) FROM item_photos WHERE user_id = $1)`, uid).Scan(&in.Playlists, &in.Photos); err != nil {
			return nil, err
		}
	} else {
		if in.LocalWants, err = loadLocalWants(ctx, db, uid, forUpdate); err != nil {
			return nil, err
		}
		wantOpen, err := loadWantOpenWrites(ctx, db, uid)
		if err != nil {
			return nil, err
		}
		for i := range in.LocalWants {
			in.LocalWants[i].OpenWrites = wantOpen[in.LocalWants[i].ID]
		}
		if in.WantRemovesInFlight, err = loadWantRemovesInFlight(ctx, db, uid); err != nil {
			return nil, err
		}
		if in.Decisions, err = loadDecisions(ctx, db, uid); err != nil {
			return nil, err
		}
		if in.AddsInFlight, err = loadAddsInFlight(ctx, db, uid); err != nil {
			return nil, err
		}
		if in.RemovesInFlight, err = loadRemovesInFlight(ctx, db, uid); err != nil {
			return nil, err
		}
	}
	return computePlan(in), nil
}

type applyOptions struct {
	Mode                string
	Trigger             string // manual, auto, reimport, discard
	ExpectedFingerprint string
	ConfirmDeletes      bool
	ConfirmPending      bool // Überschreiben von Zustand/Notizen wartender Exemplare bestätigt
	EnableAuto          bool // nach bestätigter Vorschau: automatischen Abgleich einschalten
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// applyDiscogsSnapshot spielt den Plan in einer Transaktion ein. Bei jedem
// Fehler bleibt der alte Stand unverändert. Es wird nichts zu Discogs gesendet.
func (a *App) applyDiscogsSnapshot(ctx context.Context, uid string, snap *discogsSnapshot, opts applyOptions) (*syncPlan, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var currency string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(currency,'GBP') FROM users WHERE id = $1 FOR UPDATE`, uid).Scan(&currency); err != nil {
		return nil, err
	}
	currency = normalizeCurrency(currency)

	// Die Vorschau wird immer ohne bestätigte Löschungen berechnet. Gegen sie
	// wird geprüft, erst danach gilt die Bestätigung.
	plan, err := buildPlan(ctx, tx, uid, opts.Mode, snap, false, true)
	if err != nil {
		return nil, err
	}
	if opts.ExpectedFingerprint != "" && plan.Fingerprint != opts.ExpectedFingerprint {
		return nil, errPlanChanged
	}
	if opts.ConfirmDeletes || opts.ConfirmPending {
		if plan, err = buildPlan(ctx, tx, uid, opts.Mode, snap, opts.ConfirmDeletes, false, opts.ConfirmPending); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()

	if opts.Mode == syncModeDiscard {
		// Nie die ganze Sammlung löschen, wenn Discogs 0 Exemplare meldet.
		if plan.DeleteBlocked != nil {
			return nil, errDiscardEmpty
		}
		// Neuaufbau: alle wartenden Änderungen verwerfen, neue epoch. Es wird
		// nichts zu Discogs gesendet.
		if err := startNewWriteEpoch(ctx, tx, uid, newMsg("outbox_cancelled_rebuild", "verworfen durch „Alles verwerfen“")); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM playlists WHERE user_id = $1`, uid); err != nil {
			return nil, err
		}
		// Liste und Reihenfolge der Standorte bleiben; Orte, die bisher nur in
		// Exemplaren stehen, vorher in die Liste aufnehmen.
		locs, err := loadLocState(ctx, tx, uid, false)
		if err != nil {
			return nil, err
		}
		if err := persistLocOrder(ctx, tx, uid, locs); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM collection_items WHERE user_id = $1`, uid); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM discogs_match_decisions WHERE user_id = $1`, uid); err != nil {
			return nil, err
		}
	}

	for _, c := range plan.Creates {
		o := ownedFromInstance(snap.Instances[c.idx], plan.FieldMap, nil)
		if err := insertOwnedItem(ctx, tx, uid, currency, o, now); err != nil {
			return nil, fmt.Errorf("Exemplar %d anlegen: %w", c.Instance.InstanceID, err)
		}
	}
	for _, u := range plan.Updates {
		if err := updateOwnedItem(ctx, tx, uid, u.ItemID, u.newOwned, now); err != nil {
			return nil, fmt.Errorf("Exemplar %s aktualisieren: %w", u.ItemID, err)
		}
	}
	if opts.Mode != syncModeDiscard && plan.DeleteBlocked == nil {
		for _, d := range plan.Deletes {
			// Bei Discogs verschwunden, während Änderungen warten: als Konflikt verwerfen.
			if err := cancelOutboxForGoneItem(ctx, tx, uid, d.Local.ItemID); err != nil {
				return nil, err
			}
			if err := trashCollectionItem(ctx, tx, uid, d.Local.ItemID, d.Reason); err != nil {
				return nil, err
			}
		}
	}
	if opts.Mode != syncModeDiscard {
		var newLocal []string
		for _, lo := range plan.LocalOnly {
			if lo.New {
				newLocal = append(newLocal, lo.Local.ItemID)
			}
		}
		if len(newLocal) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE collection_items SET discogs_local_only_since = $1 WHERE user_id = $2 AND id::text = ANY($3) AND discogs_local_only_since IS NULL`, now, uid, newLocal); err != nil {
				return nil, err
			}
		}
	}

	if err := syncFolderAndFieldDefs(ctx, tx, uid, snap); err != nil {
		return nil, err
	}

	if plan.Wants != nil {
		if err := applyWantPlan(ctx, tx, uid, currency, plan.Wants, now); err != nil {
			return nil, err
		}
	}

	// Verbrauchte Entscheidungen löschen
	if _, err := tx.Exec(ctx, `
		DELETE FROM discogs_match_decisions d WHERE d.user_id = $1 AND EXISTS (
			SELECT 1 FROM collection_items ci WHERE ci.user_id = d.user_id AND ci.discogs_instance_id = d.instance_id)`, uid); err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO discogs_sync_state (user_id, auto_enabled, confirmed_at, last_run_at, last_success_at, last_error, updated_at)
		VALUES ($1, $2, CASE WHEN $2 THEN $3::timestamptz END, $3, $3, '', $3)
		ON CONFLICT (user_id) DO UPDATE SET
			auto_enabled = discogs_sync_state.auto_enabled OR $2,
			confirmed_at = CASE WHEN $2 THEN $3::timestamptz ELSE discogs_sync_state.confirmed_at END,
			last_run_at = $3, last_success_at = $3, last_error = '', last_error_msg = NULL, updated_at = $3`,
		uid, opts.EnableAuto, now); err != nil {
		return nil, err
	}
	if err := recordSyncRun(ctx, tx, uid, opts.Mode, opts.Trigger, "ok", plan, msg{}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	a.kickReleaseQueue(context.Background())
	return plan, nil
}

func ownedArgs(o ownedFields) (genres, styles, fields string) {
	return jsonText(nonNilStrings(o.Genres)), jsonText(nonNilStrings(o.Styles)), jsonText(o.Fields)
}

func insertOwnedItem(ctx context.Context, tx pgx.Tx, uid, currency string, o ownedFields, now time.Time) error {
	g, s, f := ownedArgs(o)
	_, err := tx.Exec(ctx, `
		INSERT INTO collection_items (
			user_id, artist, title, release_year, label, catalog_number, media_type, disc_count, vinyl_size,
			release_format, rpm, format_details, genres, styles, cover_url, thumb_url,
			discogs_release_id, discogs_master_id, discogs_url, discogs_instance_id, discogs_folder_id,
			discogs_rating, discogs_date_added, discogs_fields, media_condition, sleeve_condition, notes,
			purchase_currency, value_currency, discogs_synced_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14::jsonb,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24::jsonb,$25,$26,$27,$28,$28,$29)`,
		uid, o.Artist, o.Title, o.ReleaseYear, o.Label, o.CatalogNumber, o.MediaType, o.DiscCount, o.VinylSize,
		o.ReleaseFormat, o.RPM, o.FormatDetails, g, s, o.CoverURL, o.ThumbURL,
		o.ReleaseID, o.MasterID, o.DiscogsURL, o.InstanceID, o.FolderID,
		o.Rating, o.DateAdded, f, o.MediaCondition, o.SleeveCondition, o.Notes,
		currency, now)
	return err
}

func updateOwnedItem(ctx context.Context, tx pgx.Tx, uid, id string, o ownedFields, now time.Time) error {
	g, s, f := ownedArgs(o)
	tag, err := tx.Exec(ctx, `
		UPDATE collection_items SET
			artist = $3, title = $4, release_year = $5, label = $6, catalog_number = $7, media_type = $8,
			disc_count = $9, vinyl_size = $10, release_format = $11, rpm = $12, format_details = $13,
			genres = $14::jsonb, styles = $15::jsonb, cover_url = $16, thumb_url = $17,
			discogs_release_id = $18, discogs_master_id = $19, discogs_url = $20, discogs_instance_id = $21,
			discogs_folder_id = $22, discogs_rating = $23, discogs_date_added = $24, discogs_fields = $25::jsonb,
			media_condition = $26, sleeve_condition = $27, notes = $28,
			discogs_synced_at = $29, discogs_local_only_since = NULL, discogs_pending_since = NULL, updated_at = $29
		WHERE id = $1 AND user_id = $2`,
		id, uid, o.Artist, o.Title, o.ReleaseYear, o.Label, o.CatalogNumber, o.MediaType,
		o.DiscCount, o.VinylSize, o.ReleaseFormat, o.RPM, o.FormatDetails,
		g, s, o.CoverURL, o.ThumbURL,
		o.ReleaseID, o.MasterID, o.DiscogsURL, o.InstanceID,
		o.FolderID, o.Rating, o.DateAdded, f,
		o.MediaCondition, o.SleeveCondition, o.Notes, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCode("record_not_found", "Exemplar nicht gefunden")
	}
	return nil
}

// trashCollectionItem legt Exemplar samt Foto-Zeilen in den Papierkorb und löscht es.
func trashCollectionItem(ctx context.Context, tx pgx.Tx, uid, id string, reason msg) error {
	tag, err := tx.Exec(ctx, `
		INSERT INTO trash_items (user_id, kind, item_id, label, reason, reason_msg, data)
		SELECT ci.user_id, 'collection_item', ci.id, ci.artist || ' – ' || ci.title, $3, $4::jsonb,
			jsonb_build_object('item', to_jsonb(ci), 'photos',
				COALESCE((SELECT jsonb_agg(to_jsonb(ph) ORDER BY ph.created_at) FROM item_photos ph WHERE ph.item_id = ci.id), '[]'::jsonb))
		FROM collection_items ci WHERE ci.id::text = $1 AND ci.user_id = $2`, id, uid, reason.Text, reason.jsonOrNull())
	if err != nil {
		return fmt.Errorf("Papierkorb: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("Papierkorb: Exemplar nicht gefunden")
	}
	_, err = tx.Exec(ctx, `DELETE FROM collection_items WHERE id::text = $1 AND user_id = $2`, id, uid)
	return err
}

func trashWantItem(ctx context.Context, tx pgx.Tx, uid, id string, reason msg) error {
	tag, err := tx.Exec(ctx, `
		INSERT INTO trash_items (user_id, kind, item_id, label, reason, reason_msg, data)
		SELECT w.user_id, 'wantlist_item', w.id, w.artist || ' – ' || w.title, $3, $4::jsonb, jsonb_build_object('item', to_jsonb(w))
		FROM wantlist_items w WHERE w.id::text = $1 AND w.user_id = $2`, id, uid, reason.Text, reason.jsonOrNull())
	if err != nil {
		return fmt.Errorf("Papierkorb: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("Papierkorb: Wantlist-Eintrag nicht gefunden")
	}
	_, err = tx.Exec(ctx, `DELETE FROM wantlist_items WHERE id::text = $1 AND user_id = $2`, id, uid)
	return err
}

func applyWantPlan(ctx context.Context, tx pgx.Tx, uid, currency string, wp *wantPlan, now time.Time) error {
	for _, c := range wp.Creates {
		o := c.owned
		if _, err := tx.Exec(ctx, `
			INSERT INTO wantlist_items (user_id, media_type, artist, title, release_year, label, catalog_number,
				format_details, cover_url, thumb_url, discogs_release_id, discogs_master_id, discogs_url,
				value_currency, discogs_notes, discogs_rating, discogs_date_added, discogs_synced_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
			uid, o.MediaType, o.Artist, o.Title, o.ReleaseYear, o.Label, o.CatalogNumber,
			o.FormatDetails, o.CoverURL, o.ThumbURL, c.ReleaseID, o.MasterID, o.DiscogsURL,
			currency, o.Notes, o.Rating, o.DateAdded, now); err != nil {
			return fmt.Errorf("Wantlist-Eintrag anlegen: %w", err)
		}
	}
	for _, u := range wp.Updates {
		o := u.owned
		if _, err := tx.Exec(ctx, `
			UPDATE wantlist_items SET media_type = $3, artist = $4, title = $5, release_year = $6, label = $7,
				catalog_number = $8, format_details = $9, cover_url = $10, thumb_url = $11, discogs_master_id = $12,
				discogs_url = $13, discogs_notes = $14, discogs_rating = $15, discogs_date_added = $16,
				discogs_synced_at = $17, updated_at = $17
			WHERE id::text = $1 AND user_id = $2`,
			u.ItemID, uid, o.MediaType, o.Artist, o.Title, o.ReleaseYear, o.Label,
			o.CatalogNumber, o.FormatDetails, o.CoverURL, o.ThumbURL, o.MasterID,
			o.DiscogsURL, o.Notes, o.Rating, o.DateAdded, now); err != nil {
			return fmt.Errorf("Wantlist-Eintrag aktualisieren: %w", err)
		}
	}
	if wp.DeleteBlocked == nil {
		for _, d := range wp.Deletes {
			if err := trashWantItem(ctx, tx, uid, d.ItemID, newMsg("reason_gone_from_wantlist", "nicht mehr auf der Discogs-Wantlist")); err != nil {
				return err
			}
		}
	}
	return nil
}

// syncFolderAndFieldDefs gleicht Ordner- und Felddefinitionen ab (nur bei Abweichung schreiben).
func syncFolderAndFieldDefs(ctx context.Context, tx pgx.Tx, uid string, snap *discogsSnapshot) error {
	folderIDs := []int{}
	for _, f := range snap.Folders {
		folderIDs = append(folderIDs, f.ID)
		if _, err := tx.Exec(ctx, `
			INSERT INTO discogs_folders (user_id, folder_id, name, item_count) VALUES ($1,$2,$3,$4)
			ON CONFLICT (user_id, folder_id) DO UPDATE SET name = EXCLUDED.name, item_count = EXCLUDED.item_count
			WHERE (discogs_folders.name, discogs_folders.item_count) IS DISTINCT FROM (EXCLUDED.name, EXCLUDED.item_count)`,
			uid, f.ID, f.Name, f.Count); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM discogs_folders WHERE user_id = $1 AND NOT (folder_id = ANY($2))`, uid, folderIDs); err != nil {
		return err
	}
	fieldIDs := []int{}
	for _, f := range snap.Fields {
		fieldIDs = append(fieldIDs, f.ID)
		opts := f.Options
		if opts == nil {
			opts = []string{}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO discogs_fields (user_id, field_id, name, field_type, options, lines, position, is_public)
			VALUES ($1,$2,$3,$4,$5::jsonb,$6,$7,$8)
			ON CONFLICT (user_id, field_id) DO UPDATE SET name = EXCLUDED.name, field_type = EXCLUDED.field_type,
				options = EXCLUDED.options, lines = EXCLUDED.lines, position = EXCLUDED.position, is_public = EXCLUDED.is_public
			WHERE (discogs_fields.name, discogs_fields.field_type, discogs_fields.options, discogs_fields.lines, discogs_fields.position, discogs_fields.is_public)
				IS DISTINCT FROM (EXCLUDED.name, EXCLUDED.field_type, EXCLUDED.options, EXCLUDED.lines, EXCLUDED.position, EXCLUDED.is_public)`,
			uid, f.ID, f.Name, f.Type, jsonText(opts), f.Lines, f.Position, f.Public); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM discogs_fields WHERE user_id = $1 AND NOT (field_id = ANY($2))`, uid, fieldIDs)
	return err
}

func recordSyncRun(ctx context.Context, db dbConn, uid, mode, trigger, status string, plan *syncPlan, errMsg msg) error {
	summary := "{}"
	if plan != nil {
		summary = jsonText(plan)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO discogs_sync_runs (user_id, mode, trigger, status, summary, error, error_msg, finished_at)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6,$7::jsonb,NOW())`, uid, mode, trigger, status, summary, errMsg.Text, errMsg.jsonOrNull()); err != nil {
		return err
	}
	// Nur die letzten 50 Läufe behalten
	_, err := db.Exec(ctx, `
		DELETE FROM discogs_sync_runs WHERE user_id = $1 AND id NOT IN (
			SELECT id FROM discogs_sync_runs WHERE user_id = $1 ORDER BY started_at DESC LIMIT 50)`, uid)
	return err
}
