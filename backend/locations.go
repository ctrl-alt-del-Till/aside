package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// Standorte sind Pfade aus Segmenten, getrennt durch " / " (Regal / Fach).
// Ein Exemplar speichert seinen Standort als Text in shelf_location, damit
// alte Sicherungen ohne Umwandlung einspielbar bleiben. users.custom_locations
// ist die Liste der Orte in der gewählten Reihenfolge (auch leere Orte).
// Orte, die nur in Exemplaren stehen, kommen ans Ende ihrer Ebene.
//
// Vergleiche laufen segmentweise ohne Groß-/Kleinschreibung. Ähnliche
// Schreibweisen (Leerzeichen, Bindestriche) werden nur als Zusammenführung
// vorgeschlagen, nie automatisch geändert.

// locSegs zerlegt einen Pfad in bereinigte Segmente.
func locSegs(raw string) []string {
	raw = strings.ReplaceAll(raw, ">", "/")
	parts := strings.Split(raw, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.Join(strings.Fields(p), " "); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func segKey(s string) string { return strings.ToLower(s) }

// segsEqual: gleiche Segmente ohne Groß-/Kleinschreibung.
func segsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// segsUnder: path ist parent selbst oder liegt darunter.
func segsUnder(path, parent []string) bool {
	return len(path) >= len(parent) && segsEqual(path[:len(parent)], parent)
}

func joinSegs(s []string) string { return strings.Join(s, " / ") }

// similarKey: Schreibweise ohne Leerzeichen, Bindestriche und Unterstriche.
// „Regal1“ und „Regal 1“ sind ähnlich, „Regal 1“ und „Regal 2“ nicht.
func similarKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || r == '-' || r == '_' || r == '–' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// naturalLess: alphabetisch, Zahlen nach Wert („Regal 2“ vor „Regal 10“).
func naturalLess(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	for a != "" && b != "" {
		ca, cb := rune(a[0]), rune(b[0])
		if unicode.IsDigit(ca) && unicode.IsDigit(cb) {
			na, ra := leadingNumber(a)
			nb, rb := leadingNumber(b)
			if na != nb {
				return na < nb
			}
			a, b = ra, rb
			continue
		}
		if ca != cb {
			return a < b
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func leadingNumber(s string) (int, string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	n, _ := strconv.Atoi(s[:min(i, 9)])
	return n, s[i:]
}

// locNode: ein Ort im Baum.
type locNode struct {
	seg      string
	segs     []string
	idx      int // Position in custom_locations (erste Nennung), sonst groß
	inList   bool
	direct   int
	total    int
	children []*locNode
}

const notInList = 1 << 30

type locTree struct{ root locNode }

func (t *locTree) child(n *locNode, seg string) *locNode {
	k := segKey(seg)
	for _, c := range n.children {
		if segKey(c.seg) == k {
			return c
		}
	}
	return nil
}

// insert legt einen Pfad an. Vorhandene Schreibweisen bleiben.
func (t *locTree) insert(segs []string, idx int, inList bool) *locNode {
	n := &t.root
	for i, s := range segs {
		c := t.child(n, s)
		if c == nil {
			c = &locNode{seg: s, segs: append([]string(nil), segs[:i+1]...), idx: idx}
			for j := range c.segs[:i] {
				c.segs[j] = n.segs[j]
			}
			n.children = append(n.children, c)
		} else if idx < c.idx {
			c.idx = idx
		}
		n = c
	}
	if inList {
		n.inList = true
	}
	return n
}

func (t *locTree) find(segs []string) *locNode {
	n := &t.root
	for _, s := range segs {
		if n = t.child(n, s); n == nil {
			return nil
		}
	}
	return n
}

// canonical: vorhandene Schreibweise für jeden bekannten Teil des Pfads.
func (t *locTree) canonical(segs []string) []string {
	out := append([]string(nil), segs...)
	n := &t.root
	for i, s := range segs {
		c := t.child(n, s)
		if c == nil {
			break
		}
		out[i] = c.seg
		n = c
	}
	return out
}

func sortChildren(n *locNode, alphabetical bool) {
	sort.SliceStable(n.children, func(i, j int) bool {
		a, b := n.children[i], n.children[j]
		if !alphabetical && a.idx != b.idx {
			return a.idx < b.idx
		}
		return naturalLess(a.seg, b.seg)
	})
	for _, c := range n.children {
		sortChildren(c, alphabetical)
	}
}

func sumTotals(n *locNode) int {
	n.total = n.direct
	for _, c := range n.children {
		n.total += sumTotals(c)
	}
	return n.total
}

// preorder: Eltern vor Kindern, in der Reihenfolge des Baums.
func (t *locTree) preorder() []*locNode {
	var out []*locNode
	var walk func(n *locNode)
	walk = func(n *locNode) {
		for _, c := range n.children {
			out = append(out, c)
			walk(c)
		}
	}
	walk(&t.root)
	return out
}

// buildLocTree: Baum aus der gespeicherten Liste und den Orten der Exemplare.
func buildLocTree(custom []string, items map[string]int) *locTree {
	t := &locTree{}
	for i, p := range custom {
		if segs := locSegs(p); len(segs) > 0 {
			t.insert(segs, i, true)
		}
	}
	paths := make([]string, 0, len(items))
	for p := range items {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if segs := locSegs(p); len(segs) > 0 {
			t.insert(segs, notInList, false).direct += items[p]
		}
	}
	sortChildren(&t.root, false)
	sumTotals(&t.root)
	return t
}

// locState: Orte eines Kontos, gelesen in einer Transaktion.
type locState struct {
	custom []string
	items  map[string]int
	tree   *locTree
}

// loadLocState liest Liste und Orte der Exemplare. lock sperrt die users-Zeile.
func loadLocState(ctx context.Context, db dbConn, uid string, lock bool) (*locState, error) {
	q := `SELECT COALESCE(custom_locations, '[]'::jsonb) FROM users WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var raw []byte
	if err := db.QueryRow(ctx, q, uid).Scan(&raw); err != nil {
		return nil, err
	}
	st := &locState{items: map[string]int{}}
	_ = json.Unmarshal(raw, &st.custom)
	rows, err := db.Query(ctx, `SELECT COALESCE(shelf_location, ''), COUNT(*) FROM collection_items
		WHERE user_id = $1 AND TRIM(COALESCE(shelf_location, '')) <> '' GROUP BY 1`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var n int
		if err := rows.Scan(&p, &n); err != nil {
			return nil, err
		}
		st.items[p] += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	st.tree = buildLocTree(st.custom, st.items)
	return st, nil
}

// saveLocList speichert die Liste ohne doppelte Einträge.
func saveLocList(ctx context.Context, db dbConn, uid string, list []string) error {
	seen := map[string]bool{}
	clean := make([]string, 0, len(list))
	for _, p := range list {
		segs := locSegs(p)
		if len(segs) == 0 {
			continue
		}
		k := strings.ToLower(joinSegs(segs))
		if !seen[k] {
			seen[k] = true
			clean = append(clean, joinSegs(segs))
		}
	}
	b, _ := json.Marshal(clean)
	_, err := db.Exec(ctx, `UPDATE users SET custom_locations = $1::jsonb, updated_at = NOW() WHERE id = $2`, string(b), uid)
	return err
}

// persistLocOrder nimmt alle Orte in der aktuellen Reihenfolge in die Liste
// auf, auch solche, die bisher nur in Exemplaren stehen.
func persistLocOrder(ctx context.Context, db dbConn, uid string, st *locState) error {
	var list []string
	for _, n := range st.tree.preorder() {
		list = append(list, joinSegs(n.segs))
	}
	return saveLocList(ctx, db, uid, list)
}

// canonicalLocation: gespeicherte Schreibweise übernehmen, wenn sich ein Ort
// nur in Groß-/Kleinschreibung von einem vorhandenen unterscheidet.
func (a *App) canonicalLocation(ctx context.Context, db dbConn, uid, raw string) string {
	segs := locSegs(raw)
	if len(segs) == 0 {
		return ""
	}
	st, err := loadLocState(ctx, db, uid, false)
	if err != nil {
		return joinSegs(segs)
	}
	return joinSegs(st.tree.canonical(segs))
}

// remapItems setzt den Standort aller Exemplare unter from neu. fn liefert
// den neuen Pfad (leer: ohne Standort). Fehler brechen ab.
func remapItems(ctx context.Context, tx pgx.Tx, uid string, from []string, fn func(segs []string) []string) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, COALESCE(shelf_location, '') FROM collection_items
		WHERE user_id = $1 AND TRIM(COALESCE(shelf_location, '')) <> '' FOR UPDATE`, uid)
	if err != nil {
		return 0, err
	}
	type upd struct{ id, loc string }
	var list []upd
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return 0, err
		}
		segs := locSegs(raw)
		if segsUnder(segs, from) {
			list = append(list, upd{id, joinSegs(fn(segs))})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, u := range list {
		if _, err := tx.Exec(ctx, `UPDATE collection_items SET shelf_location = $1, updated_at = NOW() WHERE id::text = $2 AND user_id = $3`, u.loc, u.id, uid); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// LocationSummary: ein Ort in der Liste, Eltern vor Kindern.
type LocationSummary struct {
	Path       string `json:"path"`
	Depth      int    `json:"depth"`
	DirectCnt  int    `json:"direct_count"`
	TotalCount int    `json:"total_count"`
	InList     bool   `json:"in_list"`
}

// SimilarLocations: Orte mit ähnlicher Schreibweise auf derselben Ebene.
type SimilarLocations struct {
	Paths []string `json:"paths"`
}

func locationSummaries(t *locTree) ([]LocationSummary, []SimilarLocations) {
	out := []LocationSummary{}
	for _, n := range t.preorder() {
		out = append(out, LocationSummary{Path: joinSegs(n.segs), Depth: len(n.segs) - 1, DirectCnt: n.direct, TotalCount: n.total, InList: n.inList})
	}
	// Ähnliche Geschwister: gleicher Elternpfad, gleiche ähnliche Schreibweise.
	similar := []SimilarLocations{}
	var walk func(n *locNode)
	walk = func(n *locNode) {
		groups := map[string][]string{}
		var order []string
		for _, c := range n.children {
			k := similarKey(c.seg)
			if _, ok := groups[k]; !ok {
				order = append(order, k)
			}
			groups[k] = append(groups[k], joinSegs(c.segs))
		}
		for _, k := range order {
			if len(groups[k]) > 1 {
				similar = append(similar, SimilarLocations{Paths: groups[k]})
			}
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(&t.root)
	return out, similar
}

func (a *App) writeLocations(w http.ResponseWriter, r *http.Request, uid string, extra map[string]any) {
	st, err := loadLocState(r.Context(), a.db, uid, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "locations_load_failed", "Failed to query locations")
		return
	}
	locs, similar := locationSummaries(st.tree)
	res := map[string]any{"locations": locs, "similar": similar}
	for k, v := range extra {
		res[k] = v
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleListLocations(w http.ResponseWriter, r *http.Request) {
	a.writeLocations(w, r, getUserID(r), nil)
}

// locTx führt fn in einer Transaktion mit gesperrter users-Zeile aus.
func (a *App) locTx(ctx context.Context, uid string, fn func(tx pgx.Tx, st *locState) error) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	st, err := loadLocState(ctx, tx, uid, true)
	if err != nil {
		return err
	}
	if err := fn(tx, st); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// writeLocError: Fehler mit Code an den Browser, alle übrigen als 500.
func writeLocError(w http.ResponseWriter, err error) {
	var ce *codedError
	if errors.As(err, &ce) {
		status := http.StatusBadRequest
		switch ce.m.Code {
		case "location_not_found", "location_target_unknown":
			status = http.StatusNotFound
		case "location_exists":
			status = http.StatusConflict
		}
		writeErrorMsg(w, status, ce.m)
		return
	}
	writeErrorErr(w, http.StatusInternalServerError, "location_save_failed", err)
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
	segs := locSegs(req.Path)
	if len(segs) == 0 {
		writeError(w, http.StatusBadRequest, "location_required", "Location name is required")
		return
	}
	var path string
	err := a.locTx(r.Context(), uid, func(tx pgx.Tx, st *locState) error {
		path = joinSegs(st.tree.canonical(segs))
		return saveLocList(r.Context(), tx, uid, append(st.custom, path))
	})
	if err != nil {
		writeLocError(w, err)
		return
	}
	a.writeLocations(w, r, uid, map[string]any{"path": path})
}

// handleRenameLocation: umbenennen, verschieben oder zusammenführen. Ein
// vorhandenes Ziel verlangt merge; reine Groß-/Kleinschreibung nicht.
func (a *App) handleRenameLocation(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		From  string `json:"from"`
		To    string `json:"to"`
		Merge bool   `json:"merge"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	from, to := locSegs(req.From), locSegs(req.To)
	if len(from) == 0 {
		writeError(w, http.StatusBadRequest, "source_location_required", "Source location is required")
		return
	}
	if len(to) == 0 {
		writeError(w, http.StatusBadRequest, "location_required", "Location name is required")
		return
	}
	var updated int
	err := a.locTx(r.Context(), uid, func(tx pgx.Tx, st *locState) error {
		src := st.tree.find(from)
		if src == nil {
			return errCode("location_not_found", "Standort nicht gefunden")
		}
		from = src.segs
		caseOnly := segsEqual(from, to)
		if !caseOnly && segsUnder(to, from) {
			return errCode("location_into_itself", "Ein Ort kann nicht in sich selbst oder eines seiner Unterfächer verschoben werden.")
		}
		if !caseOnly {
			if dst := st.tree.find(to); dst != nil && !req.Merge {
				return errCode("location_exists", "Den Ort gibt es schon. Zusammenführen?", "items", src.total, "target", joinSegs(dst.segs))
			}
		}
		// Vorhandene Schreibweise am Ziel übernehmen (ohne den Quellort);
		// bei reiner Groß-/Kleinschreibung gilt die neue Schreibweise.
		others := buildLocTree(withoutUnder(st.custom, from), withoutUnderMap(st.items, from))
		remap := func(segs []string) []string {
			out := append(append([]string(nil), to...), segs[len(from):]...)
			if caseOnly {
				return out
			}
			return others.canonical(out)
		}
		var err error
		if updated, err = remapItems(r.Context(), tx, uid, from, remap); err != nil {
			return err
		}
		// Liste: Reihenfolge der Orte behalten, Quelle durch Ziel ersetzen.
		list := make([]string, 0, len(st.custom))
		for _, n := range st.tree.preorder() {
			segs := n.segs
			if segsUnder(segs, from) {
				segs = remap(segs)
			}
			list = append(list, joinSegs(segs))
		}
		return saveLocList(r.Context(), tx, uid, list)
	})
	if err != nil {
		writeLocError(w, err)
		return
	}
	a.writeLocations(w, r, uid, map[string]any{"updated": updated})
}

func withoutUnder(list []string, from []string) []string {
	out := make([]string, 0, len(list))
	for _, p := range list {
		if !segsUnder(locSegs(p), from) {
			out = append(out, p)
		}
	}
	return out
}

func withoutUnderMap(items map[string]int, from []string) map[string]int {
	out := map[string]int{}
	for p, n := range items {
		if !segsUnder(locSegs(p), from) {
			out[p] = n
		}
	}
	return out
}

// handleDeleteLocation: Ort samt Unterfächern löschen. Die Exemplare kommen
// direkt in move_to oder bleiben ohne Standort.
func (a *App) handleDeleteLocation(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		Path   string `json:"path"`
		MoveTo string `json:"move_to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	path, target := locSegs(req.Path), locSegs(req.MoveTo)
	if len(path) == 0 {
		writeError(w, http.StatusBadRequest, "location_required", "Location name is required")
		return
	}
	var updated int
	err := a.locTx(r.Context(), uid, func(tx pgx.Tx, st *locState) error {
		node := st.tree.find(path)
		if node == nil {
			return errCode("location_not_found", "Standort nicht gefunden")
		}
		path = node.segs
		if len(target) > 0 {
			if segsUnder(target, path) {
				return errCode("location_into_itself", "Ein Ort kann nicht in sich selbst oder eines seiner Unterfächer verschoben werden.")
			}
			dst := st.tree.find(target)
			if dst == nil {
				return errCode("location_target_unknown", "Zielort nicht gefunden")
			}
			target = dst.segs
		}
		var err error
		if updated, err = remapItems(r.Context(), tx, uid, path, func([]string) []string { return target }); err != nil {
			return err
		}
		var list []string
		for _, n := range st.tree.preorder() {
			if !segsUnder(n.segs, path) {
				list = append(list, joinSegs(n.segs))
			}
		}
		return saveLocList(r.Context(), tx, uid, list)
	})
	if err != nil {
		writeLocError(w, err)
		return
	}
	a.writeLocations(w, r, uid, map[string]any{"updated": updated})
}

// handleOrderLocations: Reihenfolge von Hand (paths: alle Orte, Eltern vor
// Kindern) oder alphabetisch.
func (a *App) handleOrderLocations(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		Paths        []string `json:"paths"`
		Alphabetical bool     `json:"alphabetical"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	err := a.locTx(r.Context(), uid, func(tx pgx.Tx, st *locState) error {
		if req.Alphabetical {
			sortChildren(&st.tree.root, true)
			return persistLocOrder(r.Context(), tx, uid, st)
		}
		all := st.tree.preorder()
		if len(req.Paths) != len(all) {
			return errCode("location_order_invalid", "Die Reihenfolge muss jeden Ort genau einmal enthalten.")
		}
		seen := map[string]bool{}
		list := make([]string, 0, len(req.Paths))
		for _, p := range req.Paths {
			segs := locSegs(p)
			n := st.tree.find(segs)
			k := strings.ToLower(joinSegs(segs))
			if n == nil || seen[k] {
				return errCode("location_order_invalid", "Die Reihenfolge muss jeden Ort genau einmal enthalten.")
			}
			if len(segs) > 1 && !seen[strings.ToLower(joinSegs(segs[:len(segs)-1]))] {
				return errCode("location_order_invalid", "Ein Ort muss nach seinem übergeordneten Ort stehen.")
			}
			seen[k] = true
			list = append(list, joinSegs(n.segs))
		}
		return saveLocList(r.Context(), tx, uid, list)
	})
	if err != nil {
		writeLocError(w, err)
		return
	}
	a.writeLocations(w, r, uid, nil)
}
