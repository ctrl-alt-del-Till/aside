package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

type bulkResp struct {
	Updated    int                `json:"updated"`
	CustomUndo []customUndoChange `json:"custom_undo"`
	Code       string             `json:"code"`
}

func (e *syncEnv) bulk(body map[string]any) (int, bulkResp) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	rec := e.call(e.app.handleBulkUpdateItems, "POST", "/api/collection/bulk-update", string(b))
	var r bulkResp
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return rec.Code, r
}

func (e *syncEnv) undoBulk(changes []customUndoChange) (int, map[string]int) {
	e.t.Helper()
	b, _ := json.Marshal(map[string]any{"changes": changes})
	rec := e.call(e.app.handleUndoCustomBulk, "POST", "/api/collection/custom-values/undo", string(b))
	out := map[string]int{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (e *syncEnv) shelf(id string) string {
	e.t.Helper()
	var s string
	if err := e.pool.QueryRow(context.Background(), `SELECT COALESCE(shelf_location,'') FROM collection_items WHERE id::text = $1`, id).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

// Setzen, Heute (Datum), Leeren; „Rückgängig“ holt nur unveränderte Werte zurück.
func TestCustomBulkSetClearUndo(t *testing.T) {
	e := setupSync(t)
	a := e.addLocal(localOpts{shelf: "R"})
	b := e.addLocal(localOpts{shelf: "R"})
	c := e.addLocal(localOpts{shelf: "R"})
	wash, _ := e.newField("Zuletzt gewaschen", cfDate)
	inner, _ := e.newField("Innenhülle erneuert", cfBool)
	note, _ := e.newField("Notiz", cfText)
	e.mustPatch(a, `{"`+wash+`": "2025-01-01", "`+inner+`": true, "`+note+`": "bleibt"}`)
	e.mustPatch(b, `{"`+inner+`": false}`)

	code, r := e.bulk(map[string]any{"item_ids": []string{a, b, c},
		"custom_values_patch": map[string]any{wash: "2027-01-01", inner: nil}})
	if code != 200 || r.Updated != 3 {
		t.Fatalf("Mehrfachbearbeitung: %d %+v", code, r)
	}
	for _, id := range []string{a, b, c} {
		v := e.rawValues(id)
		if v[wash] != "2027-01-01" {
			t.Errorf("%s: Datum %v", id, v)
		}
		if _, ok := v[inner]; ok {
			t.Errorf("%s: Ja/Nein nicht geleert: %v", id, v)
		}
	}
	// „nicht ändern“: nicht genannte Felder bleiben.
	if e.rawValues(a)[note] != "bleibt" {
		t.Error("nicht genanntes Feld geändert")
	}
	// Nur echte Änderungen stehen in der Liste: a Datum+Ja, b Datum+Nein, c Datum.
	if len(r.CustomUndo) != 5 {
		t.Fatalf("Rückgängig-Liste: %+v", r.CustomUndo)
	}

	// b wird inzwischen einzeln geändert: dort nicht zurückholen.
	e.mustPatch(b, `{"`+wash+`": "2027-01-02"}`)
	code, res := e.undoBulk(r.CustomUndo)
	if code != 200 || res["restored"] != 4 || res["skipped"] != 1 {
		t.Fatalf("Rückgängig: %d %v", code, res)
	}
	va, vb, vc := e.rawValues(a), e.rawValues(b), e.rawValues(c)
	if va[wash] != "2025-01-01" || va[inner] != true || va[note] != "bleibt" {
		t.Errorf("a nach Rückgängig: %v", va)
	}
	if vb[wash] != "2027-01-02" || vb[inner] != false {
		t.Errorf("b nach Rückgängig: %v", vb)
	}
	if _, ok := vc[wash]; ok {
		t.Errorf("c nach Rückgängig: %v", vc)
	}
	// Zweites Rückgängig ändert nichts mehr.
	if _, res := e.undoBulk(r.CustomUndo); res["restored"] != 0 {
		t.Errorf("zweites Rückgängig: %v", res)
	}
}

// Alles in einer Transaktion: scheitert das Ändern der eigenen Felder, bleiben
// auch Standort und Gruppen unverändert.
func TestCustomBulkOneTransaction(t *testing.T) {
	e := setupSync(t)
	a := e.addLocal(localOpts{shelf: "Alt"})
	b := e.addLocal(localOpts{shelf: "Alt", notes: "bulk-sabotage"})
	f, _ := e.newField("F", cfText)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `
		CREATE OR REPLACE FUNCTION test_bulk_sabotage() RETURNS trigger AS $$
		BEGIN
			IF NEW.notes = 'bulk-sabotage' AND NEW.custom_values IS DISTINCT FROM OLD.custom_values THEN
				RAISE EXCEPTION 'sabotage';
			END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql;
		CREATE TRIGGER test_bulk_sabotage BEFORE UPDATE ON collection_items FOR EACH ROW EXECUTE FUNCTION test_bulk_sabotage();`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(ctx, `DROP TRIGGER IF EXISTS test_bulk_sabotage ON collection_items; DROP FUNCTION IF EXISTS test_bulk_sabotage();`)
	})
	code, _ := e.bulk(map[string]any{"item_ids": []string{a, b}, "shelf_location": "Neu", "add_circle": "G",
		"custom_values_patch": map[string]any{f: "x"}})
	if code != http.StatusInternalServerError {
		t.Fatalf("Fehler erwartet: %d", code)
	}
	for _, id := range []string{a, b} {
		if e.shelf(id) != "Alt" {
			t.Errorf("%s: Standort trotz Fehler geändert", id)
		}
		if len(e.rawValues(id)) != 0 {
			t.Errorf("%s: Wert trotz Fehler gespeichert", id)
		}
		var folders string
		_ = e.pool.QueryRow(ctx, `SELECT COALESCE(folders,'[]'::jsonb)::text FROM collection_items WHERE id::text = $1`, id).Scan(&folders)
		if folders != "[]" {
			t.Errorf("%s: Gruppe trotz Fehler gesetzt: %s", id, folders)
		}
	}
}

// Gelöschtes Feld in der Mehrfachbearbeitung: abgelehnt, nichts geändert.
// Rückgängig prüft vorige Werte wie jede Eingabe und nur eigene Exemplare.
func TestCustomBulkRejectsAndUndoChecks(t *testing.T) {
	e := setupSync(t)
	a := e.addLocal(localOpts{shelf: "Alt"})
	f, _ := e.newField("F", cfText)
	mood, opts := e.newField("Stimmung", cfSelect, "ruhig", "laut")
	gone, _ := e.newField("Weg", cfText)
	if rec := e.call(e.app.handleDeleteCustomField, "DELETE", "/", "", "id", gone); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	code, r := e.bulk(map[string]any{"item_ids": []string{a}, "shelf_location": "Neu", "custom_values_patch": map[string]any{gone: "x"}})
	if code != http.StatusConflict || r.Code != "custom_field_deleted" || e.shelf(a) != "Alt" {
		t.Fatalf("gelöschtes Feld: %d %+v, Standort %q", code, r, e.shelf(a))
	}

	e.mustPatch(a, `{"`+mood+`": "`+opts[0]+`", "`+f+`": "vorher"}`)
	code, r = e.bulk(map[string]any{"item_ids": []string{a}, "custom_values_patch": map[string]any{mood: opts[1], f: "nachher"}})
	if code != 200 || len(r.CustomUndo) != 2 {
		t.Fatalf("setzen: %d %+v", code, r)
	}
	// Die vorige Option gibt es nicht mehr: diese Änderung wird übersprungen.
	if rec := e.call(e.app.handleDeleteCustomOption, "DELETE", "/?clear=1", "", "id", mood, "optionId", opts[0]); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	// Fremdes Exemplar mit derselben Änderung: wird nicht angefasst.
	ctx := context.Background()
	other := newUUID()
	if _, err := e.pool.Exec(ctx, `INSERT INTO users (id, email, username, password_hash) VALUES ($1, 'fremd-bulk@example.invalid', 'fb', 'x')`, other); err != nil {
		t.Fatal(err)
	}
	var foreign string
	if err := e.pool.QueryRow(ctx, `INSERT INTO collection_items (user_id, artist, title, custom_values) VALUES ($1, 'F', 'F', jsonb_build_object($2::text, 'nachher')) RETURNING id::text`, other, f).Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	changes := append(r.CustomUndo, customUndoChange{ID: foreign, Field: f, Before: json.RawMessage(`"geklaut"`), After: json.RawMessage(`"nachher"`)})
	// Ungültiger voriger Wert (Zahl für ein Textfeld) wird ebenfalls übersprungen.
	changes = append(changes, customUndoChange{ID: a, Field: f, Before: json.RawMessage(`{"x":1}`), After: json.RawMessage(`"nachher"`)})
	code, res := e.undoBulk(changes)
	if code != 200 || res["restored"] != 1 {
		t.Fatalf("Rückgängig: %d %v", code, res)
	}
	if v := e.rawValues(a); v[f] != "vorher" || v[mood] != opts[1] {
		t.Errorf("nach Rückgängig: %v", v)
	}
	var fv string
	_ = e.pool.QueryRow(ctx, `SELECT custom_values->>$2 FROM collection_items WHERE id::text = $1`, foreign, f).Scan(&fv)
	if fv != "nachher" {
		t.Errorf("fremdes Exemplar geändert: %q", fv)
	}
	if code, _ := e.undoBulk(nil); code != http.StatusBadRequest {
		t.Errorf("leere Liste: %d", code)
	}
}

// Freie Suche findet Text und Optionsnamen aktiver Felder, nicht Zahlen,
// gelöschte Felder oder die ID einer Option.
func TestCustomSearchServer(t *testing.T) {
	e := setupSync(t)
	a := e.addLocal(localOpts{artist: "X", title: "Eins", shelf: "R"})
	b := e.addLocal(localOpts{artist: "X", title: "Zwei", shelf: "R"})
	txt, _ := e.newField("Herkunft", cfText)
	mood, opts := e.newField("Stimmung", cfSelect, "Melancholisch", "laut")
	num, _ := e.newField("Zahl", cfNumber)
	gone, _ := e.newField("Weg", cfText)
	e.mustPatch(a, `{"`+txt+`": "Flohmarkt Köln", "`+num+`": 4711}`)
	e.mustPatch(b, `{"`+mood+`": "`+opts[0]+`", "`+gone+`": "versteckt"}`)
	if rec := e.call(e.app.handleDeleteCustomField, "DELETE", "/", "", "id", gone); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	search := func(q string) []string {
		rec := e.call(e.app.handleListCollection, "GET", "/api/collection?q="+url.QueryEscape(q), "")
		var res struct{ Items []CollectionItem }
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		var ids []string
		for _, it := range res.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}
	check := func(q string, want ...string) {
		t.Helper()
		got := search(q)
		if len(got) != len(want) {
			t.Errorf("%q: %v, erwartet %v", q, got, want)
			return
		}
		for i := range want {
			found := false
			for _, g := range got {
				if g == want[i] {
					found = true
				}
			}
			if !found {
				t.Errorf("%q: %v, erwartet %v", q, got, want)
			}
		}
	}
	check("flohmarkt", a)
	check("köln eins", a)
	check("melanchol", b)
	check("4711")
	check("versteckt")
	check(opts[0][:8])
}

// Sortierung nach eigenem Feld: ohne Wert am Ende, in beide Richtungen;
// Auswahl nach Reihenfolge der Optionen; gelöschtes Feld: Standard.
func TestCustomSortServer(t *testing.T) {
	e := setupSync(t)
	a := e.addLocal(localOpts{artist: "A", shelf: "R"})
	b := e.addLocal(localOpts{artist: "B", shelf: "R"})
	c := e.addLocal(localOpts{artist: "C", shelf: "R"})
	num, _ := e.newField("Zahl", cfNumber)
	mood, opts := e.newField("Stimmung", cfSelect, "zuerst", "danach")
	date, _ := e.newField("Datum", cfDate)
	e.mustPatch(a, `{"`+num+`": 10, "`+mood+`": "`+opts[1]+`", "`+date+`": "2026-02-01"}`)
	e.mustPatch(b, `{"`+num+`": 2.5, "`+mood+`": "`+opts[0]+`", "`+date+`": "2025-12-31"}`)
	order := func(sort string) []string {
		rec := e.call(e.app.handleListCollection, "GET", "/api/collection?sort="+url.QueryEscape(sort), "")
		var res struct{ Items []CollectionItem }
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		var ids []string
		for _, it := range res.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}
	eq := func(name string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s: %v", name, got)
			return
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: %v, erwartet %v", name, got, want)
				return
			}
		}
	}
	eq("Zahl auf", order("cf:"+num+":asc"), b, a, c)
	eq("Zahl ab", order("cf:"+num+":desc"), a, b, c)
	eq("Auswahl auf", order("cf:"+mood+":asc"), b, a, c)
	eq("Datum ab", order("cf:"+date+":desc"), a, b, c)
	eq("Datum auf", order("cf:"+date+":asc"), b, a, c)
	if rec := e.call(e.app.handleDeleteCustomField, "DELETE", "/", "", "id", num); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	// Gelöschtes Feld oder Unsinn: Standardreihenfolge, kein Fehler.
	def := order("")
	if len(def) != 3 {
		t.Fatalf("Standard: %v", def)
	}
	eq("gelöscht", order("cf:"+num+":asc"), def...)
	eq("Unsinn", order("cf:kein-feld:asc"), def...)
}

// „In die Sammlung übernehmen“ (auch aus der Plattenkiste) nimmt eigene Felder
// mit; ein gelöschtes Feld wird abgelehnt, der Wantlist-Eintrag bleibt.
func TestWantMoveCustomValues(t *testing.T) {
	e := setupSync(t)
	f, _ := e.newField("Herkunft", cfText)
	d, _ := e.newField("Gewaschen", cfDate)
	gone, _ := e.newField("Weg", cfText)
	if rec := e.call(e.app.handleDeleteCustomField, "DELETE", "/", "", "id", gone); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	wid := e.str(`INSERT INTO wantlist_items (user_id, artist, title) VALUES ($1, 'Band', 'Gesucht') RETURNING id::text`, e.uid)
	rec := e.call(e.app.handleMoveWantToVault, "POST", "/", `{"custom_values_patch":{"`+gone+`":"x"}}`, "id", wid)
	if rec.Code != http.StatusConflict {
		t.Fatalf("gelöschtes Feld: %d %s", rec.Code, rec.Body.String())
	}
	if n := e.str(`SELECT COUNT(*)::text FROM wantlist_items WHERE id::text = $1`, wid); n != "1" {
		t.Fatal("Wantlist-Eintrag trotz Ablehnung entfernt")
	}
	rec = e.call(e.app.handleMoveWantToVault, "POST", "/", `{"custom_values_patch":{"`+f+`":"Plattenbörse","`+d+`":"2027-01-01"}}`, "id", wid)
	if rec.Code != http.StatusCreated {
		t.Fatalf("übernehmen: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID           string         `json:"id"`
		CustomValues map[string]any `json:"custom_values"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.CustomValues[f] != "Plattenbörse" || created.CustomValues[d] != "2027-01-01" {
		t.Errorf("Antwort: %v", created.CustomValues)
	}
	if v := e.rawValues(created.ID); v[f] != "Plattenbörse" || v[d] != "2027-01-01" {
		t.Errorf("gespeichert: %v", v)
	}
}
