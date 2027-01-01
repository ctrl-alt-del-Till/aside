package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Eigene Felder in Sicherung und Wiederherstellung.
//
// Die Definitionen (custom_fields) ersetzen bei der Wiederherstellung die
// vorhandenen vollständig, wie alle anderen Tabellen. Fehlt die Tabelle in der
// Datei (ältere Sicherung), bleiben die Definitionen unverändert; die
// Exemplare der Sicherung haben dann keine Werte.
//
// Gleicher Name, andere ID: Innerhalb der Datei dürfen zwei aktive Felder
// nicht gleich heißen (manipulierte oder zusammenkopierte Datei). Das spätere
// bekommt einen eindeutigen Namen („Name (2)“), die Wiederherstellung läuft
// weiter. Mit vorhandenen Feldern anderer ID gibt es keinen Konflikt, weil die
// vorhandenen Definitionen samt ihren Werten ersetzt werden.

// prepareCustomFieldRows prüft die Definitionen der Sicherung, macht gleiche
// Namen eindeutig und leert ungültige Werte-Objekte der Exemplare. Liefert die
// Umbenennungen („alt → neu“).
func prepareCustomFieldRows(pb *parsedBackup) ([]string, error) {
	renamed := []string{}
	for _, r := range pb.rows["collection_items"] {
		if v, ok := r["custom_values"]; ok {
			var obj map[string]json.RawMessage
			if json.Unmarshal(v, &obj) != nil || obj == nil {
				r["custom_values"] = json.RawMessage(`{}`)
			}
		}
	}
	rows, ok := pb.rows["custom_fields"]
	if !ok {
		return renamed, nil
	}
	used := map[string]bool{}
	type active struct {
		row  map[string]json.RawMessage
		name string
	}
	var list []active
	for i, r := range rows {
		var name, typ string
		if json.Unmarshal(r["name"], &name) != nil || json.Unmarshal(r["type"], &typ) != nil || !customFieldTypes[typ] {
			return nil, errCode("backup_table_corrupt", fmt.Sprintf("Tabelle custom_fields ist beschädigt (Zeile %d).", i+1), "table", "custom_fields")
		}
		if o, ok := r["options"]; ok && string(o) != "null" {
			var opts []customOption
			if json.Unmarshal(o, &opts) != nil {
				return nil, errCode("backup_table_corrupt", fmt.Sprintf("Tabelle custom_fields ist beschädigt (Zeile %d).", i+1), "table", "custom_fields")
			}
		}
		if d, ok := r["deleted_at"]; ok && string(d) != "null" {
			continue // gelöschte Felder dürfen gleich heißen
		}
		list = append(list, active{r, strings.TrimSpace(name)})
	}
	for _, a := range list {
		name := a.name
		if name == "" {
			name = "?"
		}
		if !used[strings.ToLower(name)] {
			used[strings.ToLower(name)] = true
			continue
		}
		for n := 2; ; n++ {
			suffix := fmt.Sprintf(" (%d)", n)
			base := name
			for utf8.RuneCountInString(base)+utf8.RuneCountInString(suffix) > maxCustomNameLen {
				r := []rune(base)
				base = string(r[:len(r)-1])
			}
			cand := base + suffix
			if !used[strings.ToLower(cand)] {
				used[strings.ToLower(cand)] = true
				b, _ := json.Marshal(cand)
				a.row["name"] = b
				renamed = append(renamed, a.name+" → "+cand)
				break
			}
		}
	}
	return renamed, nil
}

// previewCustomFields ergänzt die Vorschau um die Folgen für eigene Felder.
func (a *App) previewCustomFields(ctx context.Context, uid string, pb *parsedBackup, p *RestorePreview) error {
	p.CustomFieldsRenamed = pb.customRenamed
	items := pb.rows["collection_items"]
	hasValues := false
	for _, r := range items {
		if _, ok := r["custom_values"]; ok {
			hasValues = true
			break
		}
	}
	if !hasValues {
		// Ältere Sicherung ohne eigene Felder: alle Exemplare haben danach keine Werte.
		return a.db.QueryRow(ctx, `SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND custom_values <> '{}'::jsonb`, uid).Scan(&p.CustomValuesLost)
	}
	defs := map[string]bool{}
	if rows, ok := pb.rows["custom_fields"]; ok {
		for _, r := range rows {
			var id string
			_ = json.Unmarshal(r["id"], &id)
			defs[strings.ToLower(id)] = true
		}
	} else {
		current, err := loadCustomFieldDefs(ctx, a.db, uid)
		if err != nil {
			return err
		}
		for id := range current {
			defs[id] = true
		}
	}
	for _, r := range items {
		var obj map[string]json.RawMessage
		if json.Unmarshal(r["custom_values"], &obj) != nil {
			continue
		}
		for k := range obj {
			if !defs[strings.ToLower(k)] {
				p.CustomValuesDropped++
			}
		}
	}
	return nil
}
