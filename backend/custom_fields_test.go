package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseCustomNumber(t *testing.T) {
	ok := map[string]float64{"12": 12, "12,5": 12.5, "12.5": 12.5, "-3,25": -3.25, "0,125": 0.125, "1.2345": 1.2345, " 7 ": 7, "-0.5": -0.5}
	for in, want := range ok {
		if got, good := parseCustomNumber(in); !good || got != want {
			t.Errorf("%q: %v %v, erwartet %v", in, got, good, want)
		}
	}
	// Im Zweifel ablehnen statt raten.
	for _, in := range []string{"1.234", "1,234", "-1.234", "1.234,5", "1,2.3", "1 234", "abc", "1e5", "", ".5", "1..2", "+3", "1,", "1e400"} {
		if _, good := parseCustomNumber(in); good {
			t.Errorf("%q angenommen", in)
		}
	}
}

func TestValidCustomDate(t *testing.T) {
	for _, s := range []string{"2026-12-31", "2024-02-29", "1999-01-01"} {
		if !validCustomDate(s) {
			t.Errorf("%s abgelehnt", s)
		}
	}
	for _, s := range []string{"2026-02-30", "2023-02-29", "31.12.2026", "2026-12-31T00:00:00Z", "2026-1-5", "0999-01-01", ""} {
		if validCustomDate(s) {
			t.Errorf("%s angenommen", s)
		}
	}
}

// cfResp: Antwort der Feldverwaltung.
type cfResp struct {
	ID         string         `json:"id"`
	Fields     []customField  `json:"fields"`
	Deleted    []customField  `json:"deleted"`
	ValueCount int            `json:"value_count"`
	Code       string         `json:"code"`
	Params     map[string]any `json:"params"`
}

func decodeCF(t *testing.T, rec *httptest.ResponseRecorder) cfResp {
	t.Helper()
	var r cfResp
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("Antwort %d: %s", rec.Code, rec.Body.String())
	}
	return r
}

func (e *syncEnv) newField(name, typ string, opts ...string) (string, []string) {
	e.t.Helper()
	list := []map[string]string{}
	for _, o := range opts {
		list = append(list, map[string]string{"label": o})
	}
	b, _ := json.Marshal(map[string]any{"name": name, "type": typ, "options": list})
	rec := e.call(e.app.handleCreateCustomField, "POST", "/api/custom-fields", string(b))
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("Feld anlegen: %d %s", rec.Code, rec.Body.String())
	}
	r := decodeCF(e.t, rec)
	var optIDs []string
	for _, f := range r.Fields {
		if f.ID == r.ID {
			for _, o := range f.Options {
				optIDs = append(optIDs, o.ID)
			}
		}
	}
	return r.ID, optIDs
}

func (e *syncEnv) patchCustom(id, patch string) *httptest.ResponseRecorder {
	return e.call(e.app.handlePatchCustomValues, "POST", "/api/collection/"+id+"/custom-values", `{"patch":`+patch+`}`, "id", id)
}

func (e *syncEnv) mustPatch(id, patch string) {
	e.t.Helper()
	if rec := e.patchCustom(id, patch); rec.Code != 200 {
		e.t.Fatalf("Patch %s: %d %s", patch, rec.Code, rec.Body.String())
	}
}

// rawValues: gespeicherte Werte (Spalte), ohne Filter.
func (e *syncEnv) rawValues(id string) map[string]any {
	e.t.Helper()
	var raw []byte
	if err := e.pool.QueryRow(context.Background(), `SELECT custom_values FROM collection_items WHERE id::text = $1`, id).Scan(&raw); err != nil {
		e.t.Fatal(err)
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// shownValues: Werte, wie die API sie liefert.
func (e *syncEnv) shownValues(id string) map[string]any {
	e.t.Helper()
	rec := e.call(e.app.handleGetItem, "GET", "/api/collection/"+id, "", "id", id)
	if rec.Code != 200 {
		e.t.Fatalf("Exemplar: %d %s", rec.Code, rec.Body.String())
	}
	var it struct {
		CustomValues map[string]any `json:"custom_values"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &it)
	return it.CustomValues
}

func (e *syncEnv) itemJSON(id string) map[string]any {
	e.t.Helper()
	rec := e.call(e.app.handleGetItem, "GET", "/api/collection/"+id, "", "id", id)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return m
}

func (e *syncEnv) putItemMap(id string, m map[string]any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(m)
	return e.call(e.app.handleUpdateItem, "PUT", "/api/collection/"+id, string(b), "id", id)
}

func TestCustomFieldCRUDRenameAndType(t *testing.T) {
	e := setupSync(t)
	item := e.addLocal(localOpts{shelf: "R"})
	wash, _ := e.newField("Zuletzt gewaschen", cfDate)
	mood, opts := e.newField("Stimmung", cfSelect, "ruhig", "laut")
	if len(opts) != 2 {
		t.Fatalf("Optionen: %v", opts)
	}
	e.mustPatch(item, `{"`+wash+`": "2026-12-30", "`+mood+`": "`+opts[0]+`"}`)

	// Gleicher Name (ohne Groß-/Kleinschreibung): 409
	rec := e.call(e.app.handleCreateCustomField, "POST", "/api/custom-fields", `{"name":"zuletzt GEWASCHEN","type":"text"}`)
	if rec.Code != http.StatusConflict || decodeCF(t, rec).Code != "custom_field_name_taken" {
		t.Fatalf("gleicher Name: %d %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{`{"name":"X","type":"farbe"}`, `{"name":"","type":"text"}`, `{"name":"` + strings.Repeat("x", 61) + `","type":"text"}`,
		`{"name":"Y","type":"select","options":[{"label":"a"},{"label":"A"}]}`} {
		if rec := e.call(e.app.handleCreateCustomField, "POST", "/api/custom-fields", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}

	// Umbenennen von Feld und Option behält die Werte.
	b, _ := json.Marshal(map[string]any{"name": "Gewaschen am"})
	if rec := e.call(e.app.handleUpdateCustomField, "PUT", "/", string(b), "id", wash); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	b, _ = json.Marshal(map[string]any{"options": []map[string]string{{"id": opts[0], "label": "sehr ruhig"}, {"id": opts[1], "label": "laut"}, {"label": "neu"}}})
	rec = e.call(e.app.handleUpdateCustomField, "PUT", "/", string(b), "id", mood)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	v := e.shownValues(item)
	if v[wash] != "2026-12-30" || v[mood] != opts[0] {
		t.Fatalf("Werte nach Umbenennen: %v", v)
	}
	// Option weglassen geht nur über die eigene Route.
	b, _ = json.Marshal(map[string]any{"options": []map[string]string{{"id": opts[1], "label": "laut"}}})
	if rec := e.call(e.app.handleUpdateCustomField, "PUT", "/", string(b), "id", mood); rec.Code != http.StatusBadRequest {
		t.Errorf("Option still entfernt: %d", rec.Code)
	}

	// Typ ändern: nur ohne Werte, auch nicht im Papierkorb.
	rec = e.call(e.app.handleUpdateCustomField, "PUT", "/", `{"type":"text"}`, "id", wash)
	if rec.Code != http.StatusConflict || decodeCF(t, rec).Code != "custom_field_type_locked" {
		t.Fatalf("Typ mit Werten: %d %s", rec.Code, rec.Body.String())
	}
	tx, _ := e.pool.Begin(context.Background())
	if err := trashCollectionItem(context.Background(), tx, e.uid, item, newMsg("reason_manual_delete", "x")); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit(context.Background())
	rec = e.call(e.app.handleUpdateCustomField, "PUT", "/", `{"type":"text"}`, "id", wash)
	if rec.Code != http.StatusConflict {
		t.Fatalf("Typ mit Wert im Papierkorb: %d %s", rec.Code, rec.Body.String())
	}
	empty, _ := e.newField("Leer", cfText)
	if rec := e.call(e.app.handleUpdateCustomField, "PUT", "/", `{"type":"number"}`, "id", empty); rec.Code != 200 {
		t.Fatalf("Typ ohne Werte: %d %s", rec.Code, rec.Body.String())
	}

	// Reihenfolge
	order, _ := json.Marshal(map[string]any{"ids": []string{empty, mood, wash}})
	r := decodeCF(t, e.call(e.app.handleOrderCustomFields, "PUT", "/", string(order)))
	if len(r.Fields) != 3 || r.Fields[0].ID != empty || r.Fields[2].ID != wash {
		t.Fatalf("Reihenfolge: %+v", r.Fields)
	}
	order, _ = json.Marshal(map[string]any{"ids": []string{empty, mood}})
	if rec := e.call(e.app.handleOrderCustomFields, "PUT", "/", string(order)); rec.Code != http.StatusConflict {
		t.Errorf("unvollständige Reihenfolge: %d", rec.Code)
	}
}

func TestCustomPatchOnlyChangedKeys(t *testing.T) {
	e := setupSync(t)
	item := e.addLocal(localOpts{shelf: "R"})
	a, _ := e.newField("A", cfText)
	b, _ := e.newField("B", cfNumber)
	c, _ := e.newField("C", cfBool)
	e.mustPatch(item, `{"`+a+`": "alt", "`+b+`": 1}`)

	// Zwei Fenster: jedes schickt nur sein geändertes Feld.
	e.mustPatch(item, `{"`+a+`": "neu"}`)
	e.mustPatch(item, `{"`+c+`": false}`)
	v := e.rawValues(item)
	if v[a] != "neu" || v[b] != float64(1) || v[c] != false {
		t.Fatalf("Werte: %v", v)
	}

	// Normales Speichern (auch von einer alten App-Fassung mit custom_values)
	// ändert die Werte nie.
	m := e.itemJSON(item)
	m["custom_values"] = map[string]any{a: "veraltet", b: 99}
	m["shelf_location"] = "Neu"
	if rec := e.putItemMap(item, m); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	v = e.rawValues(item)
	if v[a] != "neu" || v[b] != float64(1) || v[c] != false {
		t.Fatalf("PUT hat Werte geändert: %v", v)
	}
	// Speichern mit custom_values_patch: nur die genannten Felder, leeren mit null.
	m = e.itemJSON(item)
	m["custom_values_patch"] = map[string]any{b: "2,5", c: nil}
	if rec := e.putItemMap(item, m); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	v = e.rawValues(item)
	if v[a] != "neu" || v[b] != 2.5 || len(v) != 2 {
		t.Fatalf("Patch beim Speichern: %v", v)
	}
	// Leerer Text leert.
	e.mustPatch(item, `{"`+a+`": "  "}`)
	if _, ok := e.rawValues(item)[a]; ok {
		t.Error("leerer Text nicht geleert")
	}

	// Anlegen mit Werten; custom_values wird ignoriert.
	body, _ := json.Marshal(map[string]any{"artist": "K", "title": "Neu", "media_type": "vinyl",
		"custom_values": map[string]any{a: "nicht übernehmen"}, "custom_values_patch": map[string]any{b: "-3", c: true}})
	rec := e.call(e.app.handleCreateItem, "POST", "/api/collection", string(body))
	if rec.Code != http.StatusCreated {
		t.Fatal(rec.Body.String())
	}
	var created struct {
		ID           string         `json:"id"`
		CustomValues map[string]any `json:"custom_values"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if len(created.CustomValues) != 2 || created.CustomValues[b] != float64(-3) || created.CustomValues[c] != true {
		t.Fatalf("Anlegen: %v", created.CustomValues)
	}
}

func TestCustomPatchRejectsInvalidAndDeleted(t *testing.T) {
	e := setupSync(t)
	item := e.addLocal(localOpts{shelf: "Alt"})
	txt, _ := e.newField("Text", cfText)
	num, _ := e.newField("Zahl", cfNumber)
	day, _ := e.newField("Tag", cfDate)
	yes, _ := e.newField("Ja", cfBool)
	sel, opts := e.newField("Wahl", cfSelect, "eins", "zwei")

	cases := map[string]string{
		`{"` + num + `": "1.234"}`:                             "custom_number_invalid",
		`{"` + num + `": "abc"}`:                               "custom_number_invalid",
		`{"` + day + `": "2026-02-30"}`:                        "custom_date_invalid",
		`{"` + yes + `": "ja"}`:                                "custom_value_invalid",
		`{"` + txt + `": 5}`:                                   "custom_value_invalid",
		`{"` + txt + `": "` + strings.Repeat("x", 1001) + `"}`: "custom_text_too_long",
		`{"` + sel + `": "` + newUUID() + `"}`:                 "custom_option_deleted",
		`{"` + newUUID() + `": "x"}`:                           "custom_field_unknown",
	}
	for patch, code := range cases {
		rec := e.patchCustom(item, patch)
		if rec.Code < 400 || decodeCF(t, rec).Code != code {
			t.Errorf("%.60s: %d %s, erwartet %s", patch, rec.Code, rec.Body.String(), code)
		}
	}

	// Gelöschtes Feld und gelöschte Option beim Speichern: verständlich
	// abgelehnt, nichts gespeichert (auch nicht der Standort).
	if rec := e.call(e.app.handleDeleteCustomField, "DELETE", "/", "", "id", txt); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	m := e.itemJSON(item)
	m["shelf_location"] = "Neu"
	m["custom_values_patch"] = map[string]any{txt: "x", num: 3}
	rec := e.putItemMap(item, m)
	if rec.Code != http.StatusConflict || decodeCF(t, rec).Code != "custom_field_deleted" || decodeCF(t, rec).Params["field"] != "Text" {
		t.Fatalf("gelöschtes Feld: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.call(e.app.handleDeleteCustomOption, "DELETE", "/", "", "id", sel, "optionId", opts[1]); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	m["custom_values_patch"] = map[string]any{sel: opts[1], num: 3}
	rec = e.putItemMap(item, m)
	if rec.Code != http.StatusConflict || decodeCF(t, rec).Code != "custom_option_deleted" {
		t.Fatalf("gelöschte Option: %d %s", rec.Code, rec.Body.String())
	}
	if e.str(`SELECT shelf_location FROM collection_items WHERE id::text = $1`, item) != "Alt" || len(e.rawValues(item)) != 0 {
		t.Error("abgelehnte Änderung trotzdem gespeichert")
	}
}

func TestCustomFieldDeleteRestorePurge(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	item := e.addLocal(localOpts{shelf: "R"})
	trashed := e.addLocal(localOpts{shelf: "R"})
	f, _ := e.newField("Innenhülle erneuert", cfBool)
	e.mustPatch(item, `{"`+f+`": true}`)
	e.mustPatch(trashed, `{"`+f+`": false}`)
	tx, _ := e.pool.Begin(ctx)
	_ = trashCollectionItem(ctx, tx, e.uid, trashed, newMsg("reason_manual_delete", "x"))
	_ = tx.Commit(ctx)

	r := decodeCF(t, e.call(e.app.handleDeleteCustomField, "DELETE", "/", "", "id", f))
	if r.ValueCount != 1 || len(r.Deleted) != 1 || r.Deleted[0].PurgeAt == nil {
		t.Fatalf("Löschen: %+v", r)
	}
	if len(e.shownValues(item)) != 0 {
		t.Error("Wert eines gelöschten Felds angezeigt")
	}
	if e.rawValues(item)[f] != true {
		t.Error("Wert beim Löschen verloren")
	}
	// Name inzwischen vergeben: Wiederherstellen nur mit neuem Namen.
	e.newField("innenhülle ERNEUERT", cfText)
	rec := e.call(e.app.handleRestoreCustomField, "POST", "/", "", "id", f)
	if rec.Code != http.StatusConflict || decodeCF(t, rec).Code != "custom_field_name_taken" {
		t.Fatalf("Wiederherstellen trotz Namenskonflikt: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.call(e.app.handleRestoreCustomField, "POST", "/", `{"name":"Innenhülle neu"}`, "id", f); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.shownValues(item)[f] != true {
		t.Error("Wert nach Wiederherstellen fehlt")
	}

	// Endgültig löschen (nach 30 Tagen): Werte auch im Papierkorb entfernt.
	_ = e.call(e.app.handleDeleteCustomField, "DELETE", "/", "", "id", f)
	_, _ = e.pool.Exec(ctx, `UPDATE custom_fields SET deleted_at = NOW() - INTERVAL '31 days' WHERE id::text = $1`, f)
	if err := e.app.purgeExpiredCustomFields(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT COUNT(*) FROM custom_fields WHERE id::text = $1`, f) != 0 {
		t.Fatal("Feld nicht endgültig gelöscht")
	}
	if _, ok := e.rawValues(item)[f]; ok {
		t.Error("Wert eines endgültig gelöschten Felds in der Sammlung")
	}
	if e.count(`SELECT COUNT(*) FROM trash_items WHERE user_id = $1 AND data::text LIKE '%' || $2 || '%'`, e.uid, f) != 0 {
		t.Error("Wert eines endgültig gelöschten Felds im Papierkorb")
	}
	if rec := e.call(e.app.handleRestoreCustomField, "POST", "/", "", "id", f); rec.Code != http.StatusNotFound {
		t.Errorf("endgültig gelöschtes Feld wiederhergestellt: %d", rec.Code)
	}
}

func TestTrashRestoreDropsPurgedValues(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	item := e.addLocal(localOpts{shelf: "R"})
	keep, kopts := e.newField("Bleibt", cfSelect, "a", "b")
	gone, _ := e.newField("Weg", cfText)
	e.mustPatch(item, `{"`+keep+`": "`+kopts[1]+`", "`+gone+`": "x"}`)
	tx, _ := e.pool.Begin(ctx)
	_ = trashCollectionItem(ctx, tx, e.uid, item, newMsg("reason_manual_delete", "x"))
	_ = tx.Commit(ctx)
	// Papierkorb-Eintrag von außen verfälscht (Feld und Option ohne Definition,
	// z. B. aus einer Sicherung), dann Feld endgültig gelöscht.
	_, _ = e.pool.Exec(ctx, `UPDATE trash_items SET data = jsonb_set(data, ARRAY['item','custom_values', $2], '"fremd"') WHERE user_id = $1`, e.uid, newUUID())
	tx, _ = e.pool.Begin(ctx)
	_ = purgeCustomField(ctx, tx, e.uid, gone)
	_ = tx.Commit(ctx)
	// Wert mit gelöschter Option (direkt im Eintrag gelassen)
	_, _ = e.pool.Exec(ctx, `UPDATE custom_fields SET options = jsonb_build_array(options->0) WHERE id::text = $1`, keep)

	trashID := e.str(`SELECT id::text FROM trash_items WHERE user_id = $1`, e.uid)
	if rec := e.call(e.app.handleRestoreTrash, "POST", "/", "", "id", trashID); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if v := e.rawValues(item); len(v) != 0 {
		t.Fatalf("Werte ohne Definition zurückgeholt: %v", v)
	}
}

func TestCustomOptionDeleteMoveOrClear(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	i1 := e.addLocal(localOpts{})
	i2 := e.addLocal(localOpts{})
	tr := e.addLocal(localOpts{})
	f, o := e.newField("Waschmittel", cfSelect, "A", "B", "C")
	e.mustPatch(i1, `{"`+f+`": "`+o[0]+`"}`)
	e.mustPatch(i2, `{"`+f+`": "`+o[1]+`"}`)
	e.mustPatch(tr, `{"`+f+`": "`+o[0]+`"}`)
	tx, _ := e.pool.Begin(ctx)
	_ = trashCollectionItem(ctx, tx, e.uid, tr, newMsg("reason_manual_delete", "x"))
	_ = tx.Commit(ctx)

	rec := e.call(e.app.handleDeleteCustomOption, "DELETE", "/", "", "id", f, "optionId", o[0])
	if rec.Code != http.StatusConflict || decodeCF(t, rec).Params["count"] != float64(1) {
		t.Fatalf("benutzte Option ohne Rückfrage gelöscht: %d %s", rec.Code, rec.Body.String())
	}
	req := httptest.NewRequest("DELETE", "/?move_to="+o[2], nil)
	req = authed(req, e.uid)
	req.SetPathValue("id", f)
	req.SetPathValue("optionId", o[0])
	rr := httptest.NewRecorder()
	e.app.handleDeleteCustomOption(rr, req)
	if rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	if e.rawValues(i1)[f] != o[2] || e.rawValues(i2)[f] != o[1] {
		t.Fatalf("Übertragen: %v %v", e.rawValues(i1), e.rawValues(i2))
	}
	if e.str(`SELECT data->'item'->'custom_values'->>$2 FROM trash_items WHERE user_id = $1`, e.uid, f) != o[2] {
		t.Error("Papierkorb nicht übertragen")
	}
	req = authed(httptest.NewRequest("DELETE", "/?clear=1", nil), e.uid)
	req.SetPathValue("id", f)
	req.SetPathValue("optionId", o[1])
	rr = httptest.NewRecorder()
	e.app.handleDeleteCustomOption(rr, req)
	if rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	if _, ok := e.rawValues(i2)[f]; ok {
		t.Error("Leeren hat Wert behalten")
	}
	r := decodeCF(t, e.call(e.app.handleListCustomFields, "GET", "/", ""))
	if len(r.Fields[0].Options) != 1 || r.Fields[0].OptionCounts[o[2]] != 1 {
		t.Fatalf("Optionen danach: %+v", r.Fields[0])
	}
}

// Abgleich, Neu einlesen und Papierkorb erhalten die Werte, „Alles verwerfen“
// löscht sie, die Definitionen bleiben.
func TestCustomValuesSurviveSyncReimportTrashAndDiscard(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	A := e.addLocal(localOpts{release: 100, shelf: "Regal A"})
	f, _ := e.newField("Zuletzt gewaschen", cfDate)
	e.mustPatch(A, `{"`+f+`": "2026-06-01"}`)
	e.fake.set(func(f *fakeDiscogs) {
		f.instances = []dcInstance{fakeInstance(1, 100, "Band", "Titel", day(2020, 1, 1), "Mint (M)", "", "")}
	})
	e.mustApply(e.preview(syncModeSync))
	if e.shownValues(A)[f] != "2026-06-01" {
		t.Fatal("Abgleich hat Wert verändert")
	}
	e.fake.set(func(fd *fakeDiscogs) {
		fd.instances = []dcInstance{fakeInstance(1, 100, "Band", "Neuer Titel", day(2020, 1, 1), "Near Mint (NM or M-)", "", "")}
	})
	e.mustApply(e.preview(syncModeReimport))
	if e.shownValues(A)[f] != "2026-06-01" {
		t.Fatal("Neu einlesen hat Wert verändert")
	}
	tx, _ := e.pool.Begin(ctx)
	_ = trashCollectionItem(ctx, tx, e.uid, A, newMsg("reason_manual_delete", "x"))
	_ = tx.Commit(ctx)
	trashID := e.str(`SELECT id::text FROM trash_items WHERE user_id = $1`, e.uid)
	if rec := e.call(e.app.handleRestoreTrash, "POST", "/", "", "id", trashID); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.shownValues(A)[f] != "2026-06-01" {
		t.Fatal("Papierkorb hat Wert verloren")
	}
	j := e.preview(syncModeDiscard)
	if rec := e.apply(j, false, "VERWERFEN"); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND custom_values <> '{}'::jsonb`, e.uid) != 0 {
		t.Error("„Alles verwerfen“ hat Werte behalten")
	}
	if e.count(`SELECT COUNT(*) FROM custom_fields WHERE user_id = $1 AND deleted_at IS NULL`, e.uid) != 1 {
		t.Error("„Alles verwerfen“ hat Definitionen gelöscht")
	}
}

func TestCustomValuesNeverGoToDiscogs(t *testing.T) {
	e, id := setupOutbox(t, discogsWriteOn)
	e.mustConfirm()
	f, _ := e.newField("Gewaschen", cfDate)
	g, _ := e.newField("Notiz", cfText)
	e.mustPatch(id, `{"`+f+`": "2026-12-31"}`)
	m := e.itemJSON(id)
	m["custom_values_patch"] = map[string]any{g: "nur lokal"}
	m["discogs_base"] = map[string]any{"media_condition": m["media_condition"], "sleeve_condition": m["sleeve_condition"], "notes": m["notes"]}
	if rec := e.putItemMap(id, m); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	e.drainOutbox()
	if n := e.count(`SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1`, e.uid); n != 0 {
		t.Errorf("%d Einträge in der Warteschlange", n)
	}
	if e.fake.writeCount() != 0 {
		t.Errorf("%d Schreibanfragen an Discogs", e.fake.writeCount())
	}
}

func TestCustomFieldsBackup(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	item := e.addLocal(localOpts{shelf: "R"})
	other := e.addLocal(localOpts{shelf: "S"})
	f, _ := e.newField("Gewaschen", cfDate)
	e.mustPatch(item, `{"`+f+`": "2026-01-01"}`)
	e.mustPatch(other, `{"`+f+`": "2026-02-01"}`)

	// Rundlauf: Definitionen und Werte überstehen Sicherung und Wiederherstellung.
	bf, err := buildBackup(ctx, e.pool, e.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := marshalBackup(bf)
	e.mustPatch(item, `{"`+f+`": null}`)
	pb, err := parseBackup(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.restoreBackup(ctx, e.uid, pb); err != nil {
		t.Fatal(err)
	}
	if e.shownValues(item)[f] != "2026-01-01" {
		t.Fatal("Wert nach Wiederherstellung fehlt")
	}

	// Ältere Sicherung ohne eigene Felder: Vorschau nennt die Zahl der
	// Exemplare, die ihre Werte verlieren; Definitionen bleiben.
	var old map[string]any
	_ = json.Unmarshal(data, &old)
	tables := old["tables"].(map[string]any)
	delete(tables, "custom_fields")
	for _, r := range tables["collection_items"].([]any) {
		delete(r.(map[string]any), "custom_values")
	}
	oldData, _ := json.Marshal(old)
	rec := e.call(e.app.handleRestorePreview, "POST", "/api/backup/restore/preview", string(oldData))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var prev RestorePreview
	_ = json.Unmarshal(rec.Body.Bytes(), &prev)
	if prev.CustomValuesLost != 2 {
		t.Fatalf("Vorschau verlorene Werte: %d", prev.CustomValuesLost)
	}
	before, _ := e.app.listUserBackups(e.uid)
	rec = e.call(e.app.handleRestore, "POST", "/api/backup/restore", string(oldData))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	after, _ := e.app.listUserBackups(e.uid)
	if len(after) != len(before)+1 {
		t.Error("keine Sicherung vor dem Einspielen")
	}
	if e.count(`SELECT COUNT(*) FROM collection_items WHERE user_id = $1 AND custom_values <> '{}'::jsonb`, e.uid) != 0 {
		t.Error("Werte nach alter Sicherung noch vorhanden")
	}
	if e.count(`SELECT COUNT(*) FROM custom_fields WHERE id::text = $1`, f) != 1 {
		t.Error("Definition durch alte Sicherung gelöscht")
	}
}

// Gleiche Namen mit anderer ID in der Sicherung: das spätere Feld wird
// umbenannt, die Wiederherstellung läuft durch. Werte ohne Definition entfallen.
func TestCustomFieldsBackupNameClash(t *testing.T) {
	e := setupSync(t)
	ctx := context.Background()
	item := e.addLocal(localOpts{shelf: "R"})
	f1, _ := e.newField("Gewaschen", cfDate)
	e.mustPatch(item, `{"`+f1+`": "2026-01-01"}`)
	bf, _ := buildBackup(ctx, e.pool, e.uid, time.Now())
	data, _ := marshalBackup(bf)
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	tables := m["tables"].(map[string]any)
	f2 := newUUID()
	fields := tables["custom_fields"].([]any)
	dup := map[string]any{}
	for k, v := range fields[0].(map[string]any) {
		dup[k] = v
	}
	dup["id"], dup["name"], dup["type"] = f2, "GEWASCHEN", "text"
	tables["custom_fields"] = append(fields, dup)
	ci := tables["collection_items"].([]any)[0].(map[string]any)
	ci["custom_values"] = map[string]any{f1: "2026-01-01", f2: "Handwäsche", newUUID(): "ohne Definition"}
	data, _ = json.Marshal(m)

	// Name vorhanden mit anderer ID (aktuelles Konto): wird ersetzt, kein Konflikt.
	e.newField("Handwäsche", cfText)

	rec := e.call(e.app.handleRestorePreview, "POST", "/", string(data))
	var prev RestorePreview
	_ = json.Unmarshal(rec.Body.Bytes(), &prev)
	if rec.Code != 200 || len(prev.CustomFieldsRenamed) != 1 || !strings.Contains(prev.CustomFieldsRenamed[0], "GEWASCHEN (2)") || prev.CustomValuesDropped != 1 {
		t.Fatalf("Vorschau: %d %+v", rec.Code, prev)
	}
	if rec := e.call(e.app.handleRestore, "POST", "/", string(data)); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if e.str(`SELECT name FROM custom_fields WHERE id::text = $1`, f2) != "GEWASCHEN (2)" {
		t.Error("Feld nicht umbenannt")
	}
	if v := e.shownValues(item); len(v) != 2 || v[f2] != "Handwäsche" {
		t.Fatalf("Werte: %v", v)
	}
	if len(e.rawValues(item)) != 2 {
		t.Error("Wert ohne Definition gespeichert")
	}
}

func TestCustomFieldsCSV(t *testing.T) {
	it := sampleItem()
	fNum, fDate, fBool, fSel, fText, fLoc, fEmpty := newUUID(), newUUID(), newUUID(), newUUID(), newUUID(), newUUID(), newUUID()
	opt := newUUID()
	it.CustomValues = map[string]json.RawMessage{
		fNum: json.RawMessage(`-3.5`), fDate: json.RawMessage(`"2026-12-31"`), fBool: json.RawMessage(`false`),
		fSel: json.RawMessage(`"` + opt + `"`), fText: json.RawMessage(`"@SUMME(A1)"`), fLoc: json.RawMessage(`"x"`),
	}
	meta := csvMeta{Custom: []customField{
		{ID: fNum, Name: "Gewicht", Type: cfNumber}, {ID: fDate, Name: "Zuletzt gewaschen", Type: cfDate},
		{ID: fBool, Name: "Innenhülle erneuert", Type: cfBool}, {ID: fSel, Name: "+Wahl", Type: cfSelect, Options: []customOption{{ID: opt, Label: "=1+1"}}},
		{ID: fText, Name: "Text", Type: cfText}, {ID: fLoc, Name: "standort", Type: cfText}, {ID: fEmpty, Name: "Leer", Type: cfBool},
	}}
	var buf bytes.Buffer
	if err := writeCollectionCSV(&buf, []CollectionItem{it}, ';', meta); err != nil {
		t.Fatal(err)
	}
	recs := parseCSV(t, buf.Bytes(), ';')
	h, row := recs[0], recs[1]
	check := func(col, want string) {
		t.Helper()
		if got := row[colIndex(t, h, col)]; got != want {
			t.Errorf("%s = %q, erwartet %q", col, got, want)
		}
	}
	check("Gewicht", "-3,5") // Zahl: kein Formelschutz
	check("Zuletzt gewaschen", "2026-12-31")
	check("Innenhülle erneuert", "Nein")
	check("'+Wahl", "'=1+1")
	check("Text", "'@SUMME(A1)")
	check("standort (eigenes Feld)", "x")
	check("Leer", "")
	check("Standort", "Regal links / Fach 2")

	meta.Lang = "en"
	buf.Reset()
	_ = writeCollectionCSV(&buf, []CollectionItem{it}, ',', meta)
	recs = parseCSV(t, buf.Bytes(), ',')
	h, row = recs[0], recs[1]
	check("Gewicht", "-3.5")
	check("Innenhülle erneuert", "No")
	check("standort", "x") // englisch heißt die Standardspalte „Location“
	it.CustomValues[fBool] = json.RawMessage(`true`)
	meta.Custom = append(meta.Custom, customField{ID: newUUID(), Name: "Location", Type: cfText})
	buf.Reset()
	_ = writeCollectionCSV(&buf, []CollectionItem{it}, ',', meta)
	recs = parseCSV(t, buf.Bytes(), ',')
	h, row = recs[0], recs[1]
	check("Innenhülle erneuert", "Yes")
	colIndex(t, h, "Location (custom field)")
}
