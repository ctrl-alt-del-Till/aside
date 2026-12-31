package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Eigene Felder (Phase 4): nur lokal, gehen nie zu Discogs.
//
// Definitionen stehen in custom_fields (stabile ID, Name, Typ, Optionen,
// Reihenfolge), die Werte je Exemplar in collection_items.custom_values mit der
// Feld-ID als Schlüssel. Ein fehlender Schlüssel heißt „nicht angegeben“.
// Werte: Text als String, Zahl als JSON-Zahl, Datum als "JJJJ-MM-TT", Ja/Nein
// als true/false, Auswahl als ID der Option.
//
// Geschrieben werden Werte nur über custom_values_patch (Anlegen, Speichern)
// und POST /api/collection/{id}/custom-values. Das normale Speichern eines
// Exemplars ändert custom_values nie.

const (
	cfText   = "text"
	cfSelect = "select"
	cfBool   = "bool"
	cfDate   = "date"
	cfNumber = "number"

	maxCustomFields       = 50
	maxCustomFieldsStored = 100 // samt gelöschten, die noch wiederherstellbar sind
	maxCustomOptions      = 100
	maxCustomNameLen      = 60
	maxCustomTextLen      = 1000
	maxCustomPatchKeys    = 200
	maxCustomNumber       = 1e12

	customFieldRetention = 30 * 24 * time.Hour
)

var customFieldTypes = map[string]bool{cfText: true, cfSelect: true, cfBool: true, cfDate: true, cfNumber: true}

// customValueValidSQL: Wert e.value passt zu Feld f (Typ, vorhandene Option).
// Werte ohne gültige Definition werden nie angezeigt.
const customValueValidSQL = `(CASE f.type
	WHEN 'text' THEN jsonb_typeof(e.value) = 'string'
	WHEN 'number' THEN jsonb_typeof(e.value) = 'number'
	WHEN 'bool' THEN jsonb_typeof(e.value) = 'boolean'
	WHEN 'date' THEN jsonb_typeof(e.value) = 'string' AND (e.value #>> '{}') ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'
	WHEN 'select' THEN jsonb_typeof(e.value) = 'string' AND EXISTS (SELECT 1 FROM jsonb_array_elements(f.options) o WHERE o->>'id' = e.value #>> '{}')
	ELSE FALSE END)`

// customValuesSelectSQL: angezeigte Werte eines Exemplars, nur aktive Felder
// mit gültigem Wert. Teil von selectItemCols.
const customValuesSelectSQL = `COALESCE((SELECT jsonb_object_agg(e.key, e.value)
		FROM jsonb_each(CASE WHEN jsonb_typeof(collection_items.custom_values) = 'object' THEN collection_items.custom_values ELSE '{}'::jsonb END) e
		JOIN custom_fields f ON f.id::text = e.key AND f.user_id = collection_items.user_id AND f.deleted_at IS NULL
		WHERE ` + customValueValidSQL + `), '{}'::jsonb)`

type customOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type customField struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Options   []customOption `json:"options"`
	Position  int            `json:"position"`
	DeletedAt *time.Time     `json:"deleted_at,omitempty"`
	PurgeAt   *time.Time     `json:"purge_at,omitempty"`
	// Exemplare mit Wert in der Sammlung und im Papierkorb
	ValueCount      int            `json:"value_count"`
	TrashValueCount int            `json:"trash_value_count"`
	OptionCounts    map[string]int `json:"option_counts,omitempty"`
}

func genUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// cleanCustomName: Feld- oder Optionsname ohne Steuerzeichen, getrimmt.
func cleanCustomName(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxCustomNameLen {
		return "", false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return s, true
}

// cleanCustomOptions prüft Optionen; Optionen ohne ID bekommen eine neue.
func cleanCustomOptions(in []customOption) ([]customOption, error) {
	if len(in) > maxCustomOptions {
		return nil, errCode("custom_options_too_many", fmt.Sprintf("Höchstens %d Optionen.", maxCustomOptions), "max", maxCustomOptions)
	}
	out := make([]customOption, 0, len(in))
	seenLabel := map[string]bool{}
	seenID := map[string]bool{}
	for _, o := range in {
		label, ok := cleanCustomName(o.Label)
		if !ok {
			return nil, errCode("custom_option_invalid", "Eine Option braucht einen Namen mit höchstens 60 Zeichen.")
		}
		k := strings.ToLower(label)
		if seenLabel[k] {
			return nil, errCode("custom_option_duplicate", "Zwei Optionen heißen gleich.", "label", label)
		}
		seenLabel[k] = true
		id := strings.ToLower(strings.TrimSpace(o.ID))
		if id == "" {
			id = genUUID()
		} else if !uuidRe.MatchString(id) || seenID[id] {
			return nil, errCode("custom_option_invalid", "Eine Option braucht einen Namen mit höchstens 60 Zeichen.")
		}
		seenID[id] = true
		out = append(out, customOption{ID: id, Label: label})
	}
	return out, nil
}

var numberRe = regexp.MustCompile(`^-?([0-9]+)(?:([.,])([0-9]+))?$`)

// parseCustomNumber liest eine Zahl mit Komma oder Punkt. Im Zweifel wird
// abgelehnt statt geraten: „1.234“ und „1,234“ (Tausender oder Dezimal?) und
// Angaben mit beiden Zeichen sind ungültig, „0,125“ dagegen eindeutig.
func parseCustomNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	m := numberRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	if m[2] != "" && len(m[3]) == 3 && strings.TrimLeft(m[1], "0") != "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) >= maxCustomNumber {
		return 0, false
	}
	return v, true
}

// validCustomDate: reines Datum JJJJ-MM-TT, ohne Uhrzeit und Zeitzone.
func validCustomDate(s string) bool {
	if len(s) != 10 {
		return false
	}
	t, err := time.Parse("2006-01-02", s)
	return err == nil && t.Format("2006-01-02") == s && t.Year() >= 1000
}

// customValue prüft einen Wert für Feld f und liefert ihn in Speicherform.
// nil heißt „leeren“.
func customValue(f *customField, raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	invalid := func() error {
		return errCode("custom_value_invalid", "Ungültiger Wert für das Feld „"+f.Name+"“.", "field", f.Name)
	}
	switch f.Type {
	case cfText:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, invalid()
		}
		s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
		if s == "" {
			return nil, nil
		}
		if utf8.RuneCountInString(s) > maxCustomTextLen {
			return nil, errCode("custom_text_too_long", fmt.Sprintf("Das Feld „%s“ hat mehr als %d Zeichen.", f.Name, maxCustomTextLen), "field", f.Name, "max", maxCustomTextLen)
		}
		for _, r := range s {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				return nil, invalid()
			}
		}
		return s, nil
	case cfNumber:
		var v float64
		var s string
		switch {
		case json.Unmarshal(raw, &v) == nil:
			if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) >= maxCustomNumber {
				return nil, errCode("custom_number_invalid", "Keine eindeutige Zahl im Feld „"+f.Name+"“.", "field", f.Name)
			}
			return v, nil
		case json.Unmarshal(raw, &s) == nil:
			if strings.TrimSpace(s) == "" {
				return nil, nil
			}
			n, ok := parseCustomNumber(s)
			if !ok {
				return nil, errCode("custom_number_invalid", "Keine eindeutige Zahl im Feld „"+f.Name+"“.", "field", f.Name)
			}
			return n, nil
		}
		return nil, errCode("custom_number_invalid", "Keine eindeutige Zahl im Feld „"+f.Name+"“.", "field", f.Name)
	case cfDate:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, invalid()
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		if !validCustomDate(s) {
			return nil, errCode("custom_date_invalid", "Ungültiges Datum im Feld „"+f.Name+"“.", "field", f.Name)
		}
		return s, nil
	case cfBool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return nil, invalid()
		}
		return b, nil
	case cfSelect:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, invalid()
		}
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			return nil, nil
		}
		for _, o := range f.Options {
			if o.ID == s {
				return s, nil
			}
		}
		return nil, errCode("custom_option_deleted", "Eine gewählte Option im Feld „"+f.Name+"“ gibt es nicht mehr.", "field", f.Name)
	}
	return nil, invalid()
}

// loadCustomFieldDefs: alle Definitionen des Kontos (auch gelöschte), nach ID.
func loadCustomFieldDefs(ctx context.Context, db dbConn, uid string) (map[string]*customField, error) {
	rows, err := db.Query(ctx, `SELECT id::text, name, type, options, position, deleted_at FROM custom_fields WHERE user_id = $1`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*customField{}
	for rows.Next() {
		f := &customField{}
		var opts []byte
		if err := rows.Scan(&f.ID, &f.Name, &f.Type, &opts, &f.Position, &f.DeletedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(opts, &f.Options)
		out[f.ID] = f
	}
	return out, rows.Err()
}

// customPatch: geprüfte Änderung, Schlüssel zum Setzen und zum Leeren.
type customPatch struct {
	set    map[string]any
	remove []string
}

func (p *customPatch) empty() bool { return p == nil || (len(p.set) == 0 && len(p.remove) == 0) }

// buildCustomPatch prüft eine Änderung gegen die aktuellen Definitionen.
// Gelöschte Felder und Optionen werden verständlich abgelehnt.
func buildCustomPatch(ctx context.Context, db dbConn, uid string, raw map[string]json.RawMessage) (*customPatch, error) {
	p := &customPatch{set: map[string]any{}}
	if len(raw) == 0 {
		return p, nil
	}
	if len(raw) > maxCustomPatchKeys {
		return nil, errCode("invalid_request", "Invalid JSON payload")
	}
	defs, err := loadCustomFieldDefs(ctx, db, uid)
	if err != nil {
		return nil, err
	}
	for key, val := range raw {
		f := defs[strings.ToLower(key)]
		if f == nil {
			return nil, errCode("custom_field_unknown", "Ein eigenes Feld gibt es nicht mehr. Bitte die Seite neu laden.")
		}
		if f.DeletedAt != nil {
			return nil, errCode("custom_field_deleted", "Das Feld „"+f.Name+"“ wurde gelöscht.", "field", f.Name)
		}
		v, err := customValue(f, val)
		if err != nil {
			return nil, err
		}
		if v == nil {
			p.remove = append(p.remove, f.ID)
		} else {
			p.set[f.ID] = v
		}
	}
	return p, nil
}

// applyCustomPatch ändert nur die genannten Schlüssel, in einem UPDATE. So
// überschreiben sich Änderungen an verschiedenen Feldern nie gegenseitig.
func applyCustomPatch(ctx context.Context, db dbConn, uid, itemID string, p *customPatch) error {
	if p.empty() {
		return nil
	}
	set, _ := json.Marshal(p.set)
	remove := p.remove
	if remove == nil {
		remove = []string{}
	}
	tag, err := db.Exec(ctx, `UPDATE collection_items SET custom_values = (custom_values - $3::text[]) || $4::jsonb, updated_at = NOW()
		WHERE id::text = $1 AND user_id = $2`, itemID, uid, remove, string(set))
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCode("record_not_found", "Record not found")
	}
	return nil
}

// pruneCustomValues entfernt Werte ohne Definition (auch gelöschte Felder
// gelten als Definition, solange sie wiederherstellbar sind) und Werte, die
// nicht zum Typ passen. itemID leer: alle Exemplare des Kontos.
func pruneCustomValues(ctx context.Context, db dbConn, uid, itemID string) error {
	_, err := db.Exec(ctx, `
		UPDATE collection_items ci SET custom_values = COALESCE((SELECT jsonb_object_agg(e.key, e.value)
			FROM jsonb_each(CASE WHEN jsonb_typeof(ci.custom_values) = 'object' THEN ci.custom_values ELSE '{}'::jsonb END) e
			JOIN custom_fields f ON f.id::text = e.key AND f.user_id = ci.user_id
			WHERE `+customValueValidSQL+`), '{}'::jsonb)
		WHERE ci.user_id = $1 AND ($2 = '' OR ci.id::text = $2) AND ci.custom_values <> '{}'::jsonb`, uid, itemID)
	return err
}

// writeCustomError: Fehler mit Code an den Browser, alle übrigen als 500.
func writeCustomError(w http.ResponseWriter, err error) {
	var ce *codedError
	if errors.As(err, &ce) {
		status := http.StatusBadRequest
		switch ce.m.Code {
		case "custom_field_not_found", "record_not_found":
			status = http.StatusNotFound
		case "custom_field_name_taken", "custom_field_deleted", "custom_field_unknown", "custom_option_deleted",
			"custom_field_type_locked", "custom_option_in_use", "custom_field_not_deleted", "custom_field_order_changed":
			status = http.StatusConflict
		}
		writeErrorMsg(w, status, ce.m)
		return
	}
	writeErrorErr(w, http.StatusInternalServerError, "custom_save_failed", err)
}

// customFieldTx: Transaktion mit Sperre auf die users-Zeile, damit Anlegen,
// Sortieren und Löschen nicht gleichzeitig laufen.
func (a *App) customFieldTx(ctx context.Context, uid string, fn func(tx pgx.Tx) error) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, uid); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func errNameTaken(name string) error {
	return errCode("custom_field_name_taken", "Ein Feld mit dem Namen „"+name+"“ gibt es schon.", "name", name)
}

// listCustomFields: Definitionen mit Zahl der Exemplare (Sammlung, Papierkorb).
func listCustomFields(ctx context.Context, db dbConn, uid string) (active, deleted []customField, err error) {
	rows, err := db.Query(ctx, `
		SELECT f.id::text, f.name, f.type, f.options, f.position, f.deleted_at,
			(SELECT COUNT(*) FROM collection_items ci WHERE ci.user_id = f.user_id AND ci.custom_values ? f.id::text),
			(SELECT COUNT(*) FROM trash_items t WHERE t.user_id = f.user_id AND t.kind = 'collection_item'
				AND jsonb_typeof(t.data->'item'->'custom_values') = 'object' AND (t.data->'item'->'custom_values') ? f.id::text)
		FROM custom_fields f WHERE f.user_id = $1
		ORDER BY f.position, f.created_at, f.id`, uid)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	active, deleted = []customField{}, []customField{}
	for rows.Next() {
		var f customField
		var opts []byte
		if err := rows.Scan(&f.ID, &f.Name, &f.Type, &opts, &f.Position, &f.DeletedAt, &f.ValueCount, &f.TrashValueCount); err != nil {
			return nil, nil, err
		}
		_ = json.Unmarshal(opts, &f.Options)
		if f.Options == nil {
			f.Options = []customOption{}
		}
		if f.DeletedAt != nil {
			p := f.DeletedAt.Add(customFieldRetention)
			f.PurgeAt = &p
			deleted = append(deleted, f)
		} else {
			active = append(active, f)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows.Close()
	// Zahl der Exemplare je Option (Rückfrage beim Löschen einer Option)
	counts := map[string]map[string]int{}
	orows, err := db.Query(ctx, `
		SELECT e.key, e.value #>> '{}', COUNT(*) FROM collection_items ci, jsonb_each(ci.custom_values) e
		WHERE ci.user_id = $1 AND jsonb_typeof(e.value) = 'string'
		GROUP BY 1, 2`, uid)
	if err != nil {
		return nil, nil, err
	}
	defer orows.Close()
	for orows.Next() {
		var fid, val string
		var n int
		if err := orows.Scan(&fid, &val, &n); err != nil {
			return nil, nil, err
		}
		if counts[fid] == nil {
			counts[fid] = map[string]int{}
		}
		counts[fid][val] = n
	}
	if err := orows.Err(); err != nil {
		return nil, nil, err
	}
	for i := range active {
		if active[i].Type != cfSelect {
			continue
		}
		active[i].OptionCounts = map[string]int{}
		for _, o := range active[i].Options {
			active[i].OptionCounts[o.ID] = counts[active[i].ID][o.ID]
		}
	}
	return active, deleted, nil
}

func (a *App) writeCustomFields(w http.ResponseWriter, r *http.Request, uid string, status int, extra map[string]any) {
	active, deleted, err := listCustomFields(r.Context(), a.db, uid)
	if err != nil {
		writeErrorErr(w, http.StatusInternalServerError, "custom_fields_load_failed", err)
		return
	}
	out := map[string]any{"fields": active, "deleted": deleted}
	for k, v := range extra {
		out[k] = v
	}
	writeJSON(w, status, out)
}

func (a *App) handleListCustomFields(w http.ResponseWriter, r *http.Request) {
	a.writeCustomFields(w, r, getUserID(r), http.StatusOK, nil)
}

func (a *App) handleCreateCustomField(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		Name    string         `json:"name"`
		Type    string         `json:"type"`
		Options []customOption `json:"options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	name, ok := cleanCustomName(req.Name)
	if !ok {
		writeError(w, http.StatusBadRequest, "custom_field_name_invalid", "Der Name braucht 1 bis 60 Zeichen.")
		return
	}
	if !customFieldTypes[req.Type] {
		writeError(w, http.StatusBadRequest, "custom_field_type_invalid", "Unbekannter Feldtyp.")
		return
	}
	var opts []customOption
	if req.Type == cfSelect {
		var err error
		for i := range req.Options {
			req.Options[i].ID = "" // neue Optionen bekommen immer neue IDs
		}
		if opts, err = cleanCustomOptions(req.Options); err != nil {
			writeCustomError(w, err)
			return
		}
	}
	if opts == nil {
		opts = []customOption{}
	}
	optsJSON, _ := json.Marshal(opts)
	var id string
	err := a.customFieldTx(r.Context(), uid, func(tx pgx.Tx) error {
		var nActive, nAll, maxPos int
		if err := tx.QueryRow(r.Context(), `SELECT COUNT(*) FILTER (WHERE deleted_at IS NULL), COUNT(*), COALESCE(MAX(position), 0)
			FROM custom_fields WHERE user_id = $1`, uid).Scan(&nActive, &nAll, &maxPos); err != nil {
			return err
		}
		if nActive >= maxCustomFields || nAll >= maxCustomFieldsStored {
			return errCode("custom_fields_too_many", fmt.Sprintf("Höchstens %d eigene Felder.", maxCustomFields), "max", maxCustomFields)
		}
		err := tx.QueryRow(r.Context(), `INSERT INTO custom_fields (user_id, name, type, options, position)
			VALUES ($1, $2, $3, $4::jsonb, $5) RETURNING id::text`, uid, name, req.Type, string(optsJSON), maxPos+1).Scan(&id)
		if isUniqueViolation(err) {
			return errNameTaken(name)
		}
		return err
	})
	if err != nil {
		writeCustomError(w, err)
		return
	}
	a.writeCustomFields(w, r, uid, http.StatusCreated, map[string]any{"id": id})
}

// lockActiveField liest ein Feld des Kontos zum Ändern.
func lockCustomField(ctx context.Context, tx pgx.Tx, uid, id string) (*customField, error) {
	f := &customField{}
	var opts []byte
	err := tx.QueryRow(ctx, `SELECT id::text, name, type, options, position, deleted_at FROM custom_fields
		WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, id, uid).Scan(&f.ID, &f.Name, &f.Type, &opts, &f.Position, &f.DeletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errCode("custom_field_not_found", "Feld nicht gefunden.")
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(opts, &f.Options)
	return f, nil
}

// customFieldUsage: Exemplare mit Wert in Sammlung und Papierkorb.
func customFieldUsage(ctx context.Context, db dbConn, uid, id string) (int, error) {
	var n int
	err := db.QueryRow(ctx, `SELECT
		(SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND custom_values ? $2) +
		(SELECT COUNT(*) FROM trash_items WHERE user_id = $1 AND kind = 'collection_item'
			AND jsonb_typeof(data->'item'->'custom_values') = 'object' AND (data->'item'->'custom_values') ? $2)`, uid, id).Scan(&n)
	return n, err
}

func (a *App) handleUpdateCustomField(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := strings.ToLower(r.PathValue("id"))
	var req struct {
		Name    *string         `json:"name"`
		Type    *string         `json:"type"`
		Options *[]customOption `json:"options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	err := a.customFieldTx(r.Context(), uid, func(tx pgx.Tx) error {
		f, err := lockCustomField(r.Context(), tx, uid, id)
		if err != nil {
			return err
		}
		if f.DeletedAt != nil {
			return errCode("custom_field_deleted", "Das Feld „"+f.Name+"“ wurde gelöscht.", "field", f.Name)
		}
		name, typ, opts := f.Name, f.Type, f.Options
		if req.Name != nil {
			n, ok := cleanCustomName(*req.Name)
			if !ok {
				return errCode("custom_field_name_invalid", "Der Name braucht 1 bis 60 Zeichen.")
			}
			name = n
		}
		if req.Type != nil && *req.Type != f.Type {
			if !customFieldTypes[*req.Type] {
				return errCode("custom_field_type_invalid", "Unbekannter Feldtyp.")
			}
			// Typ ändern nur, solange kein Exemplar einen Wert hat, auch nicht im Papierkorb.
			n, err := customFieldUsage(r.Context(), tx, uid, f.ID)
			if err != nil {
				return err
			}
			if n > 0 {
				return errCode("custom_field_type_locked", "Das Feld hat schon Werte. Für einen anderen Typ bitte ein neues Feld anlegen.", "count", n)
			}
			typ = *req.Type
			if typ != cfSelect {
				opts = []customOption{}
			}
		}
		if req.Options != nil {
			if typ != cfSelect {
				return errCode("custom_option_invalid", "Eine Option braucht einen Namen mit höchstens 60 Zeichen.")
			}
			clean, err := cleanCustomOptions(*req.Options)
			if err != nil {
				return err
			}
			// Vorhandene Optionen müssen erhalten bleiben; gelöscht wird nur über
			// die eigene Route mit Rückfrage.
			have := map[string]bool{}
			for _, o := range clean {
				have[o.ID] = true
			}
			known := map[string]bool{}
			for _, o := range f.Options {
				known[o.ID] = true
				if !have[o.ID] && typ == f.Type {
					return errCode("custom_option_missing", "Optionen bitte einzeln löschen.")
				}
			}
			for i, o := range clean {
				if !known[o.ID] && (*req.Options)[i].ID != "" {
					return errCode("custom_option_invalid", "Eine Option braucht einen Namen mit höchstens 60 Zeichen.")
				}
			}
			opts = clean
		}
		if opts == nil {
			opts = []customOption{}
		}
		optsJSON, _ := json.Marshal(opts)
		_, err = tx.Exec(r.Context(), `UPDATE custom_fields SET name = $3, type = $4, options = $5::jsonb, updated_at = NOW()
			WHERE id::text = $1 AND user_id = $2`, f.ID, uid, name, typ, string(optsJSON))
		if isUniqueViolation(err) {
			return errNameTaken(name)
		}
		return err
	})
	if err != nil {
		writeCustomError(w, err)
		return
	}
	a.writeCustomFields(w, r, uid, http.StatusOK, nil)
}

func (a *App) handleOrderCustomFields(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	err := a.customFieldTx(r.Context(), uid, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT id::text FROM custom_fields WHERE user_id = $1 AND deleted_at IS NULL`, uid)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for _, id := range ids {
			have[id] = true
		}
		seen := map[string]bool{}
		if len(req.IDs) != len(ids) {
			return errCode("custom_field_order_changed", "Die Felder haben sich inzwischen geändert. Bitte neu laden.")
		}
		for _, id := range req.IDs {
			id = strings.ToLower(id)
			if !have[id] || seen[id] {
				return errCode("custom_field_order_changed", "Die Felder haben sich inzwischen geändert. Bitte neu laden.")
			}
			seen[id] = true
		}
		for i, id := range req.IDs {
			if _, err := tx.Exec(r.Context(), `UPDATE custom_fields SET position = $3 WHERE id::text = $1 AND user_id = $2`, strings.ToLower(id), uid, i+1); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeCustomError(w, err)
		return
	}
	a.writeCustomFields(w, r, uid, http.StatusOK, nil)
}

// handleDeleteCustomField: Feld als gelöscht markieren. Die Werte bleiben 30
// Tage erhalten, solange lässt sich das Feld wiederherstellen.
func (a *App) handleDeleteCustomField(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := strings.ToLower(r.PathValue("id"))
	var count int
	err := a.customFieldTx(r.Context(), uid, func(tx pgx.Tx) error {
		f, err := lockCustomField(r.Context(), tx, uid, id)
		if err != nil {
			return err
		}
		if f.DeletedAt != nil {
			return errCode("custom_field_deleted", "Das Feld „"+f.Name+"“ wurde gelöscht.", "field", f.Name)
		}
		if err := tx.QueryRow(r.Context(), `SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND custom_values ? $2`, uid, f.ID).Scan(&count); err != nil {
			return err
		}
		_, err = tx.Exec(r.Context(), `UPDATE custom_fields SET deleted_at = NOW(), updated_at = NOW() WHERE id::text = $1 AND user_id = $2`, f.ID, uid)
		return err
	})
	if err != nil {
		writeCustomError(w, err)
		return
	}
	a.writeCustomFields(w, r, uid, http.StatusOK, map[string]any{"value_count": count})
}

func (a *App) handleRestoreCustomField(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := strings.ToLower(r.PathValue("id"))
	var req struct {
		Name string `json:"name"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
			return
		}
	}
	err := a.customFieldTx(r.Context(), uid, func(tx pgx.Tx) error {
		f, err := lockCustomField(r.Context(), tx, uid, id)
		if err != nil {
			return err
		}
		if f.DeletedAt == nil {
			return errCode("custom_field_not_deleted", "Das Feld ist nicht gelöscht.")
		}
		name := f.Name
		if strings.TrimSpace(req.Name) != "" {
			n, ok := cleanCustomName(req.Name)
			if !ok {
				return errCode("custom_field_name_invalid", "Der Name braucht 1 bis 60 Zeichen.")
			}
			name = n
		}
		var nActive, maxPos int
		if err := tx.QueryRow(r.Context(), `SELECT COUNT(*) FILTER (WHERE deleted_at IS NULL), COALESCE(MAX(position), 0)
			FROM custom_fields WHERE user_id = $1`, uid).Scan(&nActive, &maxPos); err != nil {
			return err
		}
		if nActive >= maxCustomFields {
			return errCode("custom_fields_too_many", fmt.Sprintf("Höchstens %d eigene Felder.", maxCustomFields), "max", maxCustomFields)
		}
		_, err = tx.Exec(r.Context(), `UPDATE custom_fields SET deleted_at = NULL, name = $3, position = $4, updated_at = NOW()
			WHERE id::text = $1 AND user_id = $2`, f.ID, uid, name, maxPos+1)
		if isUniqueViolation(err) {
			return errNameTaken(name)
		}
		return err
	})
	if err != nil {
		writeCustomError(w, err)
		return
	}
	a.writeCustomFields(w, r, uid, http.StatusOK, nil)
}

// handlePurgeCustomField löscht ein gelöschtes Feld sofort endgültig.
func (a *App) handlePurgeCustomField(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := strings.ToLower(r.PathValue("id"))
	err := a.customFieldTx(r.Context(), uid, func(tx pgx.Tx) error {
		f, err := lockCustomField(r.Context(), tx, uid, id)
		if err != nil {
			return err
		}
		if f.DeletedAt == nil {
			return errCode("custom_field_not_deleted", "Das Feld ist nicht gelöscht.")
		}
		return purgeCustomField(r.Context(), tx, uid, f.ID)
	})
	if err != nil {
		writeCustomError(w, err)
		return
	}
	a.writeCustomFields(w, r, uid, http.StatusOK, nil)
}

// purgeCustomField entfernt Feld und Werte endgültig, auch im Papierkorb.
func purgeCustomField(ctx context.Context, tx pgx.Tx, uid, id string) error {
	if _, err := tx.Exec(ctx, `UPDATE collection_items SET custom_values = custom_values - $2 WHERE user_id = $1 AND custom_values ? $2`, uid, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE trash_items SET data = data #- ARRAY['item', 'custom_values', $2]
		WHERE user_id = $1 AND kind = 'collection_item' AND jsonb_typeof(data->'item'->'custom_values') = 'object'
			AND (data->'item'->'custom_values') ? $2`, uid, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM custom_fields WHERE id::text = $1 AND user_id = $2`, id, uid)
	return err
}

// purgeExpiredCustomFields: nach 30 Tagen endgültig löschen (Planer).
func (a *App) purgeExpiredCustomFields(ctx context.Context, now time.Time) error {
	rows, err := a.db.Query(ctx, `SELECT user_id::text, id::text FROM custom_fields WHERE deleted_at < $1`, now.Add(-customFieldRetention))
	if err != nil {
		return err
	}
	type key struct{ uid, id string }
	var list []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.uid, &k.id); err != nil {
			rows.Close()
			return err
		}
		list = append(list, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, k := range list {
		err := a.customFieldTx(ctx, k.uid, func(tx pgx.Tx) error { return purgeCustomField(ctx, tx, k.uid, k.id) })
		if err != nil {
			log.Printf("Eigenes Feld endgültig löschen: %v", err)
		}
	}
	return nil
}

// handleDeleteCustomOption löscht eine Option endgültig. Benutzt sie ein
// Exemplar, braucht es move_to (andere Option) oder clear=1.
func (a *App) handleDeleteCustomOption(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := strings.ToLower(r.PathValue("id"))
	optID := strings.ToLower(r.PathValue("optionId"))
	moveTo := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("move_to")))
	clear := r.URL.Query().Get("clear") == "1"
	var affected int
	err := a.customFieldTx(r.Context(), uid, func(tx pgx.Tx) error {
		f, err := lockCustomField(r.Context(), tx, uid, id)
		if err != nil {
			return err
		}
		if f.DeletedAt != nil {
			return errCode("custom_field_deleted", "Das Feld „"+f.Name+"“ wurde gelöscht.", "field", f.Name)
		}
		var rest []customOption
		found, targetOK := false, false
		for _, o := range f.Options {
			if o.ID == optID {
				found = true
				continue
			}
			if o.ID == moveTo {
				targetOK = true
			}
			rest = append(rest, o)
		}
		if !found {
			return errCode("custom_option_not_found", "Option nicht gefunden.")
		}
		if moveTo != "" && !targetOK {
			return errCode("custom_option_target_invalid", "Die Zieloption gibt es nicht.")
		}
		var inItems, inTrash int
		if err := tx.QueryRow(r.Context(), `SELECT
			(SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND custom_values->>$2 = $3),
			(SELECT COUNT(*) FROM trash_items WHERE user_id = $1 AND kind = 'collection_item'
				AND jsonb_typeof(data->'item'->'custom_values') = 'object' AND data->'item'->'custom_values'->>$2 = $3)`,
			uid, f.ID, optID).Scan(&inItems, &inTrash); err != nil {
			return err
		}
		affected = inItems
		if inItems+inTrash > 0 && moveTo == "" && !clear {
			return errCode("custom_option_in_use", fmt.Sprintf("%d Platten nutzen diese Option.", inItems), "count", inItems)
		}
		if moveTo != "" {
			if _, err := tx.Exec(r.Context(), `UPDATE collection_items SET custom_values = jsonb_set(custom_values, ARRAY[$2], to_jsonb($4::text)), updated_at = NOW()
				WHERE user_id = $1 AND custom_values->>$2 = $3`, uid, f.ID, optID, moveTo); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `UPDATE trash_items SET data = jsonb_set(data, ARRAY['item', 'custom_values', $2], to_jsonb($4::text))
				WHERE user_id = $1 AND kind = 'collection_item' AND jsonb_typeof(data->'item'->'custom_values') = 'object'
					AND data->'item'->'custom_values'->>$2 = $3`, uid, f.ID, optID, moveTo); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(r.Context(), `UPDATE collection_items SET custom_values = custom_values - $2, updated_at = NOW()
				WHERE user_id = $1 AND custom_values->>$2 = $3`, uid, f.ID, optID); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `UPDATE trash_items SET data = data #- ARRAY['item', 'custom_values', $2]
				WHERE user_id = $1 AND kind = 'collection_item' AND jsonb_typeof(data->'item'->'custom_values') = 'object'
					AND data->'item'->'custom_values'->>$2 = $3`, uid, f.ID, optID); err != nil {
				return err
			}
		}
		if rest == nil {
			rest = []customOption{}
		}
		optsJSON, _ := json.Marshal(rest)
		_, err = tx.Exec(r.Context(), `UPDATE custom_fields SET options = $3::jsonb, updated_at = NOW() WHERE id::text = $1 AND user_id = $2`, f.ID, uid, string(optsJSON))
		return err
	})
	if err != nil {
		writeCustomError(w, err)
		return
	}
	a.writeCustomFields(w, r, uid, http.StatusOK, map[string]any{"value_count": affected})
}

// handlePatchCustomValues: Werte eines Exemplars ändern, ohne den Rest des
// Exemplars zu senden (Knopf „Heute“, „Rückgängig“).
func (a *App) handlePatchCustomValues(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	var req struct {
		Patch map[string]json.RawMessage `json:"patch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	p, err := buildCustomPatch(r.Context(), a.db, uid, req.Patch)
	if err != nil {
		writeCustomError(w, err)
		return
	}
	if err := applyCustomPatch(r.Context(), a.db, uid, id, p); err != nil {
		writeCustomError(w, err)
		return
	}
	item, err := scanCollectionRow(a.db.QueryRow(r.Context(), `SELECT `+selectItemCols+` FROM collection_items WHERE id::text = $1 AND user_id = $2`, id, uid))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
		return
	}
	if err != nil {
		writeErrorErr(w, http.StatusInternalServerError, "record_update_failed", err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// trashCustomValuesSQL: Werte aus einem Papierkorb-Eintrag ($1 = Exemplar als
// JSON). Ältere Einträge ohne eigene Felder bekommen leere Werte.
const trashCustomValuesSQL = `CASE WHEN jsonb_typeof($1::jsonb->'custom_values') = 'object' THEN $1::jsonb->'custom_values' ELSE '{}'::jsonb END`
