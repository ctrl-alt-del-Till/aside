package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Mehrfachbearbeitung eigener Felder und „Rückgängig“ danach.
//
// applyCustomPatchBulk ändert die genannten Felder aller Exemplare in einem
// UPDATE (in der Transaktion des Aufrufers) und liefert je Exemplar und Feld
// den vorigen und den neuen Wert. „Rückgängig“ schickt diese Liste zurück und
// holt den vorigen Wert nur dort zurück, wo seitdem niemand das Feld geändert
// hat.

// customUndoChange: ein geändertes Feld eines Exemplars. Before/After null
// heißt „nicht angegeben“.
type customUndoChange struct {
	ID     string          `json:"id"`
	Field  string          `json:"field"`
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
}

const maxCustomUndoChanges = 50000

func applyCustomPatchBulk(ctx context.Context, tx pgx.Tx, uid string, ids []string, p *customPatch) (int, []customUndoChange, error) {
	set, _ := json.Marshal(p.set)
	remove := p.remove
	if remove == nil {
		remove = []string{}
	}
	keys := append([]string{}, remove...)
	for k := range p.set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows, err := tx.Query(ctx, `
		WITH old AS (
			SELECT id, custom_values AS before FROM collection_items
			WHERE user_id = $1 AND id::text = ANY($2)
			ORDER BY id
			FOR UPDATE
		)
		UPDATE collection_items ci
		SET custom_values = (ci.custom_values - $3::text[]) || $4::jsonb, updated_at = NOW()
		FROM old WHERE ci.id = old.id
		RETURNING ci.id::text, old.before, ci.custom_values`, uid, ids, remove, string(set))
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	n := 0
	var changes []customUndoChange
	for rows.Next() {
		var id string
		var beforeRaw, afterRaw []byte
		if err := rows.Scan(&id, &beforeRaw, &afterRaw); err != nil {
			return 0, nil, err
		}
		n++
		var before, after map[string]json.RawMessage
		_ = json.Unmarshal(beforeRaw, &before)
		_ = json.Unmarshal(afterRaw, &after)
		for _, k := range keys {
			b, a := before[k], after[k]
			if sameJSON(b, a) {
				continue
			}
			changes = append(changes, customUndoChange{ID: id, Field: k, Before: nullIfEmpty(b), After: nullIfEmpty(a)})
		}
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].ID != changes[j].ID {
			return changes[i].ID < changes[j].ID
		}
		return changes[i].Field < changes[j].Field
	})
	return n, changes, nil
}

func nullIfEmpty(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("null")
	}
	return r
}

func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}

func isJSONNull(r json.RawMessage) bool {
	return len(r) == 0 || string(r) == "null"
}

// handleUndoCustomBulk: POST /api/collection/custom-values/undo mit
// {"changes": [...]} aus der Antwort der Mehrfachbearbeitung. Zurückgeholt
// wird nur, wo der aktuelle Wert noch dem neuen Wert von damals entspricht.
// Vorige Werte werden wie jede Eingabe geprüft; passt einer nicht mehr (Feld
// gelöscht, Option gelöscht), wird er übersprungen.
func (a *App) handleUndoCustomBulk(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	var req struct {
		Changes []customUndoChange `json:"changes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Changes) == 0 || len(req.Changes) > maxCustomUndoChanges {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	restored, skipped := 0, 0
	err := a.customFieldTx(r.Context(), uid, func(tx pgx.Tx) error {
		defs, err := loadCustomFieldDefs(r.Context(), tx, uid)
		if err != nil {
			return err
		}
		type batch struct{ ids, before, after []*string }
		byField := map[string]*batch{}
		var fieldOrder []string
		for _, c := range req.Changes {
			f := defs[strings.ToLower(c.Field)]
			if f == nil || f.DeletedAt != nil || !uuidRe.MatchString(c.ID) {
				skipped++
				continue
			}
			var before, after *string
			if !isJSONNull(c.Before) {
				v, err := customValue(f, c.Before)
				if err != nil || v == nil {
					skipped++
					continue
				}
				b, _ := json.Marshal(v)
				s := string(b)
				before = &s
			}
			if !isJSONNull(c.After) {
				var v any
				if json.Unmarshal(c.After, &v) != nil {
					skipped++
					continue
				}
				b, _ := json.Marshal(v)
				s := string(b)
				after = &s
			}
			bt := byField[f.ID]
			if bt == nil {
				bt = &batch{}
				byField[f.ID] = bt
				fieldOrder = append(fieldOrder, f.ID)
			}
			id := c.ID
			bt.ids = append(bt.ids, &id)
			bt.before = append(bt.before, before)
			bt.after = append(bt.after, after)
		}
		sort.Strings(fieldOrder)
		for _, fid := range fieldOrder {
			bt := byField[fid]
			// Je Feld ein UPDATE; jede Zeile kommt darin höchstens einmal vor.
			tag, err := tx.Exec(r.Context(), `
				UPDATE collection_items ci
				SET custom_values = CASE WHEN c.before IS NULL THEN ci.custom_values - $2::text
					ELSE jsonb_set(ci.custom_values, ARRAY[$2::text], c.before::jsonb) END,
					updated_at = NOW()
				FROM (SELECT DISTINCT ON (id) id, before, after FROM unnest($3::text[], $4::text[], $5::text[]) AS u(id, before, after)) c
				WHERE ci.user_id = $1 AND ci.id::text = c.id
				AND CASE WHEN c.after IS NULL THEN NOT (ci.custom_values ? $2::text)
					ELSE ci.custom_values -> $2::text = c.after::jsonb END`,
				uid, fid, bt.ids, bt.before, bt.after)
			if err != nil {
				return err
			}
			restored += int(tag.RowsAffected())
			skipped += len(bt.ids) - int(tag.RowsAffected())
		}
		return nil
	})
	if err != nil {
		writeCustomError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": restored, "skipped": skipped})
}

// customSearchSQL: Ein Wort der freien Suche ($N) findet Text und den Namen
// der gewählten Option aktiver eigener Felder (wie filters.ts).
const customSearchSQL = `EXISTS (SELECT 1 FROM custom_fields cf
	WHERE cf.user_id = collection_items.user_id AND cf.deleted_at IS NULL AND (
		(cf.type = 'text' AND jsonb_typeof(collection_items.custom_values -> (cf.id::text)) = 'string'
			AND collection_items.custom_values ->> (cf.id::text) ILIKE $N) OR
		(cf.type = 'select' AND EXISTS (SELECT 1 FROM jsonb_array_elements(cf.options) o
			WHERE o ->> 'id' = collection_items.custom_values ->> (cf.id::text) AND o ->> 'label' ILIKE $N))))`

// customSortClause: ORDER BY für sort=cf:<id>:asc|desc. Der Ausdruck ist je
// Typ fest; Feld-ID und Optionen gehen als Parameter.
func (a *App) customSortClause(ctx context.Context, uid, sortBy string, argIdx int, sortArtist string) (string, []any, bool) {
	rest, ok := strings.CutPrefix(sortBy, "cf:")
	if !ok {
		return "", nil, false
	}
	id, dir, ok := strings.Cut(rest, ":")
	if !ok || (dir != "asc" && dir != "desc") || !uuidRe.MatchString(id) {
		return "", nil, false
	}
	defs, err := loadCustomFieldDefs(ctx, a.db, uid)
	if err != nil {
		return "", nil, false
	}
	f := defs[id]
	if f == nil || f.DeletedAt != nil {
		return "", nil, false
	}
	k := "$" + strconv.Itoa(argIdx)
	v := "custom_values -> " + k + "::text"
	vt := "custom_values ->> " + k + "::text"
	args := []any{f.ID}
	var expr string
	switch f.Type {
	case cfNumber:
		expr = "CASE WHEN jsonb_typeof(" + v + ") = 'number' THEN (" + vt + ")::numeric END"
	case cfDate:
		expr = "CASE WHEN jsonb_typeof(" + v + ") = 'string' THEN " + vt + " END"
	case cfBool:
		expr = "CASE WHEN jsonb_typeof(" + v + ") = 'boolean' THEN (" + vt + ")::boolean END"
	case cfSelect:
		opts, _ := json.Marshal(f.Options)
		o := "$" + strconv.Itoa(argIdx+1)
		expr = "(SELECT x.ord FROM jsonb_array_elements(" + o + "::jsonb) WITH ORDINALITY x(v, ord) WHERE x.v ->> 'id' = " + vt + ")"
		args = append(args, string(opts))
	default:
		expr = "CASE WHEN jsonb_typeof(" + v + ") = 'string' THEN LOWER(" + vt + ") END"
	}
	return expr + " " + strings.ToUpper(dir) + " NULLS LAST, " + sortArtist + " ASC, id ASC", args, true
}
