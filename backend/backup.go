package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // Zeitzone Europe/Berlin auch ohne tzdata im Image

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Vollständige JSON-Sicherung und Wiederherstellung.
//
// Die Tabellen in backupTables werden zeilenweise mit allen Spalten
// (to_jsonb) gesichert. Neue Spalten landen damit automatisch im Backup.
// Aus der Tabelle users werden nur die Einstellungen in backupUserColumns
// gesichert. Alles andere steht mit Begründung in den Ausnahmelisten.
// TestBackupColumnCoverage schlägt fehl, wenn eine Spalte oder Tabelle in
// keiner der Listen steht.

const (
	backupFormatVersion = 2
	backupAppName       = "aside"
	maxRestoreBytes     = 25 << 20
)

// dbConn wird von *pgxpool.Pool und pgx.Tx erfüllt.
type dbConn interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// backupTables: Tabellen mit Spalte user_id, vollständig gesichert.
// Reihenfolge = Einfügereihenfolge (Eltern zuerst).
var backupTables = []string{"collection_items", "item_photos", "wantlist_items", "playlists", "discogs_folders", "discogs_fields", "trash_items", "custom_fields"}

// backupCoreTables müssen in jeder Sicherung stehen (seit Format 1).
// Später hinzugekommene Tabellen dürfen fehlen und bleiben dann unverändert.
var backupCoreTables = map[string]bool{"collection_items": true, "item_photos": true, "wantlist_items": true, "playlists": true}

var backupTableLabels = map[string]string{
	"collection_items": "Exemplare",
	"item_photos":      "Fotos (nur Verweise)",
	"wantlist_items":   "Wantlist",
	"playlists":        "Playlists",
	"discogs_folders":  "Discogs-Ordner",
	"discogs_fields":   "Discogs-Felder",
	"trash_items":      "Papierkorb",
	"custom_fields":    "Eigene Felder",
}

// backupUserColumns: Einstellungen aus users, die gesichert und wiederhergestellt werden.
var backupUserColumns = []string{"username", "currency", "custom_folders", "custom_locations", "default_folder", "discogs_field_map"}

// backupUserColumnExceptions: Spalten aus users, die bewusst nicht im Backup stehen.
var backupUserColumnExceptions = map[string]string{
	"id":                         "Identität des Kontos, bleibt bei der Wiederherstellung unverändert",
	"email":                      "Anmeldedaten werden nicht aus einer Datei überschrieben",
	"password_hash":              "Geheimnis, gehört nicht in eine Exportdatei",
	"discogs_username":           "gehört zur Discogs-Verbindung, die bestehen bleibt",
	"discogs_write_epoch":        "Schutz der Warteschlange zu Discogs; eine Wiederherstellung erhöht sie, statt sie zu übernehmen",
	"discogs_oauth_token_enc":    "Geheimnis (Discogs-Zugang)",
	"discogs_oauth_secret_enc":   "Geheimnis (Discogs-Zugang)",
	"discogs_personal_token_enc": "Geheimnis (Discogs-Zugang)",
	"discogs_connected_at":       "gehört zur Discogs-Verbindung, die bestehen bleibt",
	"is_admin":                   "Rechte werden nicht aus einer Datei übernommen",
	"email_verified":             "Kontostatus, kein Sammlungsinhalt",
	"public_share_enabled":       "öffentliche Seiten sind nicht gewünscht und werden ausgeblendet",
	"public_for_sale_enabled":    "Verkauf ist nicht gewünscht und wird ausgeblendet",
	"public_share_slug":          "global eindeutig, könnte beim Einspielen mit anderen Konten kollidieren",
	"locale":                     "Sprache der Oberfläche; eine Wiederherstellung soll die gewählte Sprache nicht umstellen",
	"created_at":                 "Kontometadaten, kein Sammlungsinhalt",
	"updated_at":                 "Kontometadaten, kein Sammlungsinhalt",
}

// backupTableExceptions: Tabellen, die nicht vollständig gesichert werden.
var backupTableExceptions = map[string]string{
	"users":                   "nur Einstellungen, siehe backupUserColumns",
	"discogs_oauth_states":    "kurzlebige OAuth-Zwischenstände mit Geheimnissen",
	"email_tokens":            "kurzlebige Bestätigungs-Tokens",
	"sessions":                "Anmeldungen, kein Sammlungsinhalt",
	"discogs_sync_state":      "Laufzeitzustand; nach einer Wiederherstellung startet der Abgleich ohnehin erst nach neuer Vorschau",
	"discogs_sync_runs":       "Protokoll der Abgleichläufe, wird neu erzeugt",
	"discogs_match_decisions": "kurzlebige Zuordnungsentscheidungen, werden beim nächsten Lauf verbraucht",
	"discogs_releases":        "Release-Details von Discogs: neu ladbar und nach sechs Stunden ohnehin veraltet",
	"discogs_detail_state":    "Laufzeitzustand des Hintergrundprozesses",
	"discogs_outbox":          "Warteschlange zu Discogs: eine Wiederherstellung darf nie alte Änderungen senden",
	"discogs_conflicts":       "Protokoll der Konflikte, gehört zur Warteschlange",
}

type BackupFile struct {
	FormatVersion int                        `json:"format_version"`
	App           string                     `json:"app"`
	ExportedAt    string                     `json:"exported_at"`
	Counts        map[string]int             `json:"counts"`
	UserSettings  json.RawMessage            `json:"user_settings"`
	Tables        map[string]json.RawMessage `json:"tables"`
}

func mustLoadLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// buildBackup liest alle gesicherten Daten eines Nutzers.
func buildBackup(ctx context.Context, db dbConn, uid string, now time.Time) (*BackupFile, error) {
	bf := &BackupFile{
		FormatVersion: backupFormatVersion,
		App:           backupAppName,
		ExportedAt:    now.UTC().Format(time.RFC3339),
		Counts:        map[string]int{},
		Tables:        map[string]json.RawMessage{},
	}
	for _, t := range backupTables {
		var raw []byte
		var n int
		q := fmt.Sprintf(`SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY t.created_at, t.id), '[]'::jsonb), COUNT(*) FROM %s t WHERE t.user_id = $1`, pgx.Identifier{t}.Sanitize())
		if err := db.QueryRow(ctx, q, uid).Scan(&raw, &n); err != nil {
			return nil, fmt.Errorf("Tabelle %s lesen: %w", t, err)
		}
		bf.Tables[t] = raw
		bf.Counts[t] = n
	}
	var settings []byte
	err := db.QueryRow(ctx, `
		SELECT COALESCE((SELECT jsonb_object_agg(key, value) FROM jsonb_each(to_jsonb(u)) WHERE key = ANY($2)), '{}'::jsonb)
		FROM users u WHERE u.id = $1`, uid, backupUserColumns).Scan(&settings)
	if err != nil {
		return nil, fmt.Errorf("Einstellungen lesen: %w", err)
	}
	bf.UserSettings = settings
	return bf, nil
}

func marshalBackup(bf *BackupFile) ([]byte, error) {
	return json.MarshalIndent(bf, "", "  ")
}

// parsedBackup ist eine geprüfte Sicherung, bereit zum Einspielen.
type parsedBackup struct {
	file     *BackupFile
	rows     map[string][]map[string]json.RawMessage
	settings map[string]json.RawMessage
	// customRenamed: eigene Felder, die wegen gleichen Namens umbenannt wurden
	customRenamed []string
}

func parseBackup(data []byte) (*parsedBackup, error) {
	var bf BackupFile
	if err := json.Unmarshal(data, &bf); err != nil {
		return nil, errCode("backup_not_json", "Die Datei ist keine gültige JSON-Sicherung.")
	}
	if bf.App != backupAppName {
		return nil, errors.New("Die Datei ist keine Sicherung von aside.")
	}
	if bf.FormatVersion < 1 || bf.FormatVersion > backupFormatVersion {
		return nil, errCode("backup_format_unsupported", fmt.Sprintf("Sicherungsformat %d wird nicht unterstützt.", bf.FormatVersion), "version", bf.FormatVersion)
	}
	pb := &parsedBackup{file: &bf, rows: map[string][]map[string]json.RawMessage{}}
	for _, t := range backupTables {
		raw, ok := bf.Tables[t]
		if !ok {
			if backupCoreTables[t] {
				return nil, errCode("backup_table_missing", fmt.Sprintf("In der Sicherung fehlt die Tabelle %s.", t), "table", t)
			}
			continue // bleibt bei der Wiederherstellung unverändert
		}
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, errCode("backup_table_corrupt", fmt.Sprintf("Tabelle %s ist beschädigt.", t), "table", t)
		}
		seen := make(map[string]bool, len(rows))
		for i, r := range rows {
			var id string
			if err := json.Unmarshal(r["id"], &id); err != nil || id == "" {
				return nil, fmt.Errorf("Tabelle %s, Zeile %d: ID fehlt.", t, i+1)
			}
			if seen[id] {
				return nil, fmt.Errorf("Tabelle %s: ID %s kommt doppelt vor.", t, id)
			}
			seen[id] = true
		}
		pb.rows[t] = rows
	}
	// Eigene Felder: gleiche Namen eindeutig machen, ungültige Werte-Objekte leeren.
	renamed, err := prepareCustomFieldRows(pb)
	if err != nil {
		return nil, err
	}
	pb.customRenamed = renamed
	if len(bf.UserSettings) > 0 && string(bf.UserSettings) != "null" {
		if err := json.Unmarshal(bf.UserSettings, &pb.settings); err != nil {
			return nil, errCode("backup_settings_corrupt", "Die Einstellungen in der Sicherung sind beschädigt.")
		}
	}
	return pb, nil
}

func tableColumns(ctx context.Context, db dbConn, table string) ([]string, error) {
	rows, err := db.Query(ctx, `
		SELECT column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1
		ORDER BY ordinal_position`, table)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// usedColumns: Spalten der Tabelle, die in mindestens einer Zeile der Sicherung vorkommen.
// unknown: Schlüssel aus der Sicherung, die es in der Tabelle nicht gibt.
func usedColumns(tableCols []string, rows []map[string]json.RawMessage) (used, unknown []string) {
	keys := map[string]bool{}
	for _, r := range rows {
		for k := range r {
			keys[k] = true
		}
	}
	known := map[string]bool{}
	for _, c := range tableCols {
		known[c] = true
		if keys[c] {
			used = append(used, c)
		}
	}
	for k := range keys {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	return used, unknown
}

type RestoreTablePreview struct {
	Table     string `json:"table"`
	Label     string `json:"label"`
	InBackup  int    `json:"in_backup"`
	Current   int    `json:"current"`
	New       int    `json:"new"`
	Changed   int    `json:"changed"`
	Unchanged int    `json:"unchanged"`
	Removed   int    `json:"removed"`
	// NotInBackup: Tabelle fehlt in der Datei (ältere Sicherung) und bleibt unverändert.
	NotInBackup bool `json:"not_in_backup"`
}

type RestorePreview struct {
	FormatVersion  int                   `json:"format_version"`
	ExportedAt     string                `json:"exported_at"`
	Tables         []RestoreTablePreview `json:"tables"`
	MissingPhotos  []string              `json:"missing_photos"`
	UnknownColumns []string              `json:"unknown_columns"`
	// Eigene Felder: Exemplare, die ihre Werte verlieren (ältere Sicherung
	// ohne eigene Felder), umbenannte Felder (gleicher Name, andere ID) und
	// Werte ohne Definition, die verworfen werden.
	CustomValuesLost    int      `json:"custom_values_lost"`
	CustomFieldsRenamed []string `json:"custom_fields_renamed"`
	CustomValuesDropped int      `json:"custom_values_dropped"`
}

func (a *App) previewRestore(ctx context.Context, uid string, pb *parsedBackup) (*RestorePreview, error) {
	p := &RestorePreview{
		FormatVersion:  pb.file.FormatVersion,
		ExportedAt:     pb.file.ExportedAt,
		Tables:         []RestoreTablePreview{},
		MissingPhotos:  []string{},
		UnknownColumns: []string{},
	}
	if err := a.previewCustomFields(ctx, uid, pb, p); err != nil {
		return nil, err
	}
	for _, t := range backupTables {
		cols, err := tableColumns(ctx, a.db, t)
		if err != nil {
			return nil, err
		}
		if _, ok := pb.rows[t]; !ok {
			tp := RestoreTablePreview{Table: t, Label: backupTableLabels[t], NotInBackup: true}
			q := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE user_id = $1`, pgx.Identifier{t}.Sanitize())
			if err := a.db.QueryRow(ctx, q, uid).Scan(&tp.Current); err != nil {
				return nil, err
			}
			tp.Unchanged = tp.Current
			p.Tables = append(p.Tables, tp)
			continue
		}
		_, unknown := usedColumns(cols, pb.rows[t])
		for _, u := range unknown {
			p.UnknownColumns = append(p.UnknownColumns, t+"."+u)
		}
		raw, _ := json.Marshal(pb.rows[t])
		tp := RestoreTablePreview{Table: t, Label: backupTableLabels[t], InBackup: len(pb.rows[t])}
		// Vergleich ohne user_id, da diese beim Einspielen ohnehin gesetzt wird.
		q := fmt.Sprintf(`
			WITH b AS (SELECT e->>'id' AS id, e - 'user_id' AS j FROM jsonb_array_elements($1::jsonb) e),
			     c AS (SELECT t.id::text AS id, to_jsonb(t) - 'user_id' AS j FROM %s t WHERE t.user_id = $2)
			SELECT
				(SELECT COUNT(*) FROM c),
				COUNT(*) FILTER (WHERE c.id IS NULL),
				COUNT(*) FILTER (WHERE b.id IS NOT NULL AND c.id IS NOT NULL AND b.j <> c.j),
				COUNT(*) FILTER (WHERE b.id IS NOT NULL AND c.id IS NOT NULL AND b.j = c.j),
				COUNT(*) FILTER (WHERE b.id IS NULL)
			FROM b FULL OUTER JOIN c ON b.id = c.id`, pgx.Identifier{t}.Sanitize())
		if err := a.db.QueryRow(ctx, q, string(raw), uid).Scan(&tp.Current, &tp.New, &tp.Changed, &tp.Unchanged, &tp.Removed); err != nil {
			return nil, fmt.Errorf("Vorschau %s: %w", t, err)
		}
		p.Tables = append(p.Tables, tp)
	}

	// Fotodateien werden nie gelöscht. Fehlende Dateien nur melden.
	if root, err := os.OpenRoot(a.cfg.UploadsDir); err == nil {
		defer root.Close()
		for _, r := range pb.rows["item_photos"] {
			var name string
			_ = json.Unmarshal(r["filename"], &name)
			if name == "" {
				continue
			}
			if st, err := root.Stat(name); err != nil || !st.Mode().IsRegular() {
				p.MissingPhotos = append(p.MissingPhotos, name)
			}
		}
	} else if len(pb.rows["item_photos"]) > 0 {
		for _, r := range pb.rows["item_photos"] {
			var name string
			_ = json.Unmarshal(r["filename"], &name)
			p.MissingPhotos = append(p.MissingPhotos, name)
		}
	}
	sort.Strings(p.MissingPhotos)
	return p, nil
}

// restoreBackup ersetzt die lokalen Daten des Nutzers vollständig durch die
// Sicherung. Alles läuft in einer Transaktion. Es wird nichts an Discogs
// gesendet und keine Fotodatei gelöscht.
func (a *App) restoreBackup(ctx context.Context, uid string, pb *parsedBackup) (map[string]int, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	if err := sanitizePhotoRows(uid, "", pb.rows["item_photos"]); err != nil {
		return nil, err
	}

	for i := len(backupTables) - 1; i >= 0; i-- {
		t := backupTables[i]
		if _, ok := pb.rows[t]; !ok {
			continue // nicht in der Datei: unverändert lassen
		}
		if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE user_id = $1`, pgx.Identifier{t}.Sanitize()), uid); err != nil {
			return nil, fmt.Errorf("Tabelle %s leeren: %w", t, err)
		}
	}

	counts := map[string]int{}
	for _, t := range backupTables {
		rows, ok := pb.rows[t]
		if !ok {
			continue
		}
		counts[t] = len(rows)
		if len(rows) == 0 {
			continue
		}
		cols, err := tableColumns(ctx, tx, t)
		if err != nil {
			return nil, err
		}
		used, _ := usedColumns(cols, rows)
		colList := make([]string, len(used))
		for i, c := range used {
			colList[i] = pgx.Identifier{c}.Sanitize()
		}
		cl := strings.Join(colList, ", ")
		ident := pgx.Identifier{t}.Sanitize()
		raw, _ := json.Marshal(rows)
		q := fmt.Sprintf(`
			INSERT INTO %s (%s)
			SELECT %s FROM jsonb_populate_recordset(NULL::%s,
				(SELECT jsonb_agg(e || jsonb_build_object('user_id', $2::text)) FROM jsonb_array_elements($1::jsonb) e))`,
			ident, cl, cl, ident)
		tag, err := tx.Exec(ctx, q, string(raw), uid)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return nil, errCode("backup_id_conflict", fmt.Sprintf("Tabelle %s: Eine ID aus der Sicherung gehört bereits zu einem anderen Konto.", t), "table", t)
			}
			return nil, fmt.Errorf("Tabelle %s einspielen: %w", t, err)
		}
		if int(tag.RowsAffected()) != len(rows) {
			return nil, fmt.Errorf("Tabelle %s: %d von %d Zeilen eingespielt.", t, tag.RowsAffected(), len(rows))
		}
	}

	// Foto-Zeilen dürfen nur auf eigene Exemplare zeigen, Playlists keine
	// fremden Exemplare enthalten.
	var foreign int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM item_photos p JOIN collection_items c ON c.id = p.item_id
		WHERE p.user_id = $1 AND c.user_id <> $1`, uid).Scan(&foreign); err != nil {
		return nil, err
	}
	if foreign > 0 {
		return nil, errCode("backup_foreign_item", "Die Sicherung verweist auf Exemplare eines anderen Kontos.")
	}
	if err := stripForeignPlaylistItems(ctx, tx, uid); err != nil {
		return nil, err
	}
	// Werte ohne Definition verwerfen (auch, wenn die Datei keine eigenen Felder enthält).
	if err := pruneCustomValues(ctx, tx, uid, ""); err != nil {
		return nil, fmt.Errorf("Eigene Felder prüfen: %w", err)
	}

	if len(pb.settings) > 0 {
		var used []string
		for _, c := range backupUserColumns {
			if _, ok := pb.settings[c]; ok {
				used = append(used, pgx.Identifier{c}.Sanitize())
			}
		}
		if len(used) > 0 {
			raw, _ := json.Marshal(pb.settings)
			cl := strings.Join(used, ", ")
			q := fmt.Sprintf(`UPDATE users SET (%s) = (SELECT %s FROM jsonb_populate_record(NULL::users, $1::jsonb)) WHERE id = $2`, cl, cl)
			if _, err := tx.Exec(ctx, q, string(raw), uid); err != nil {
				return nil, fmt.Errorf("Einstellungen einspielen: %w", err)
			}
		}
	}

	// Nach einer Wiederherstellung läuft der Discogs-Abgleich erst wieder
	// automatisch, wenn eine neue Vorschau bestätigt wurde.
	if _, err := tx.Exec(ctx, `UPDATE discogs_sync_state SET auto_enabled = FALSE, confirmed_at = NULL, updated_at = NOW() WHERE user_id = $1`, uid); err != nil {
		return nil, fmt.Errorf("Abgleich-Status zurücksetzen: %w", err)
	}
	// Änderungen von vor der Wiederherstellung werden nie mehr gesendet.
	if err := startNewWriteEpoch(ctx, tx, uid, newMsg("outbox_cancelled_restore", "verworfen durch Wiederherstellung")); err != nil {
		return nil, fmt.Errorf("Warteschlange verwerfen: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return counts, nil
}
