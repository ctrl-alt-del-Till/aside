package main

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Suche (Phase 5a). Gleiche Regeln wie frontend/src/search.ts, gemeinsame
// Fälle in testdata/search_cases.json.
//
// Normalisierung: Kleinschreibung, Akzente entfernt, Satzzeichen trennen Wörter.
// Umlaute in zwei Formen („ü“ als „ue“ und als „u“), beide gelten als genau.
// „&“, „+“, „und“ und „and“ sind dasselbe Wort. Was ohne Leerzeichen
// zusammensteht („AC/DC“, „R.E.M.“, „a-ha“), gibt es zusätzlich zusammengeschrieben,
// auch für die Präfixe artist:, title: und label: (nie über Wortgrenzen).
// Erscheinungs- und Originaljahr zählen in der freien Suche nur als ganzes Wort.
//
// Stufen je Suchwort: 1 ganzes Wort, 2 Wortanfang, 3 Teilstring, 4 tolerant.
// Ein Exemplar bekommt die schlechteste Stufe seiner Wörter. Tolerant (ein
// Vertipper ab 4 Zeichen, zwei ab 8) nur in Künstler, Titel und Label, nur für
// Wörter ohne Ziffern und nur, wenn die ganze Sammlung keinen genauen Treffer
// hat. Wörter mit Ziffern vergleichen zusätzlich ohne Leerzeichen, Punkte und
// Bindestriche innerhalb eines Felds („SHVL804“ = „SHVL 804“).

const (
	searchMaxChars = 200
	searchMaxTerms = 12
)

var searchCommon = map[rune]string{'ß': "ss", 'æ': "ae", 'œ': "oe", 'ł': "l", 'đ': "d", 'ð': "d", 'þ': "th", 'ı': "i", 'ς': "σ"}

var (
	searchFormA = withCommon(map[rune]string{'ä': "ae", 'ö': "oe", 'ü': "ue", 'ø': "oe", 'å': "aa"})
	searchFormB = withCommon(map[rune]string{'ø': "o"})
	searchForms = []map[rune]string{searchFormA, searchFormB}
)

func withCommon(m map[rune]string) map[rune]string {
	for k, v := range searchCommon {
		m[k] = v
	}
	return m
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func normForm(s string, table map[rune]string) string {
	if isASCII(s) {
		return strings.ToLower(s)
	}
	s = strings.ToLower(norm.NFC.String(s))
	var b strings.Builder
	for _, r := range s {
		if v, ok := table[r]; ok {
			b.WriteString(v)
		} else {
			b.WriteRune(r)
		}
	}
	d := norm.NFD.String(b.String())
	b.Reset()
	for _, r := range d {
		if !unicode.Is(unicode.M, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isSearchSep(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x85:
		return true
	}
	return unicode.Is(unicode.Z, r)
}

func searchChunks(s string) []string { return strings.FieldsFunc(s, isSearchSep) }

func chunkWords(chunk string, table map[rune]string) []string {
	if chunk == "&" || chunk == "+" {
		return []string{"and"}
	}
	words := strings.FieldsFunc(normForm(chunk, table), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	for i, w := range words {
		if w == "und" {
			words[i] = "and"
		}
	}
	return words
}

type fieldForms struct {
	joined  []string // je Form: Wörter mit Leerzeichen
	compact []string // je Form: Wörter ohne Leerzeichen
	glued   []string // je Form: was ohne Leerzeichen zusammensteht, zusammengeschrieben („ac/dc live“ → „acdc live“)
}

func makeFieldForms(s string) fieldForms {
	var f fieldForms
	for _, table := range searchForms {
		var words, glued []string
		for _, c := range searchChunks(s) {
			cw := chunkWords(c, table)
			if len(cw) > 0 {
				words = append(words, cw...)
				glued = append(glued, strings.Join(cw, ""))
			}
		}
		j := strings.Join(words, " ")
		if !containsStr(f.joined, j) {
			f.joined = append(f.joined, j)
			f.compact = append(f.compact, strings.Join(words, ""))
			f.glued = append(f.glued, strings.Join(glued, " "))
		}
	}
	return f
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type searchIndex struct {
	tokens      map[string]bool
	tokenList   []string
	fuzzyTokens []string
	compacts    []string
	artist      fieldForms
	title       fieldForms
	label       fieldForms
	cat         fieldForms
	countries   []fieldForms
	year        *int
	years       []string // Erscheinungs- und Originaljahr, nur als ganzes Wort
}

type strSet struct {
	m    map[string]bool
	list []string
}

func (s *strSet) add(v string) {
	if !s.m[v] {
		s.m[v] = true
		s.list = append(s.list, v)
	}
}

func addSearchField(s string, tokens, compacts *strSet) {
	for _, field := range strings.Split(s, "\n") {
		for _, table := range searchForms {
			var all []string
			for _, c := range searchChunks(field) {
				words := chunkWords(c, table)
				for _, w := range words {
					tokens.add(w)
				}
				if len(words) > 1 {
					tokens.add(strings.Join(words, ""))
				}
				all = append(all, words...)
			}
			if len(all) > 0 && compacts != nil {
				compacts.add(strings.Join(all, ""))
			}
		}
	}
}

// searchExtraParts: Tracktitel und Identifiers als Suchtext (auch für
// search_extra der schlanken Liste).
func searchExtraParts(it *CollectionItem) []string {
	var parts []string
	for _, t := range it.Tracklist {
		parts = append(parts, t.Title)
	}
	if d := it.DiscogsDetails; d != nil {
		for _, t := range d.Tracklist {
			if t.Type == "" || t.Type == "track" {
				parts = append(parts, t.Title)
			}
		}
		for _, id := range d.Identifiers {
			parts = append(parts, id.Value)
			if digits := nonDigits.ReplaceAllString(id.Value, ""); len(digits) >= 6 && digits != id.Value {
				parts = append(parts, digits)
			}
		}
	}
	return parts
}

// customSearchTexts: Text und Optionsnamen aktiver eigener Felder.
func customSearchTexts(it *CollectionItem, defs []*customField) []string {
	var out []string
	for _, f := range defs {
		raw, ok := it.CustomValues[f.ID]
		if !ok {
			continue
		}
		var v string
		if json.Unmarshal(raw, &v) != nil {
			continue
		}
		switch f.Type {
		case "text":
			out = append(out, v)
		case "select":
			for _, o := range f.Options {
				if o.ID == v {
					out = append(out, o.Label)
					break
				}
			}
		}
	}
	return out
}

func buildSearchIndex(it *CollectionItem, defs []*customField) *searchIndex {
	tokens := &strSet{m: map[string]bool{}}
	compacts := &strSet{m: map[string]bool{}}
	fuzzy := &strSet{m: map[string]bool{}}
	for _, s := range []string{it.Artist, it.Title, it.Label} {
		if s == "" {
			continue
		}
		addSearchField(s, tokens, compacts)
		addSearchField(s, fuzzy, nil)
	}
	rest := []string{it.CatalogNumber, it.MatrixRunout, it.Barcode, it.FormatDetails, it.SignedBy, it.ShelfLocation, it.Notes}
	rest = append(rest, it.Folders...)
	rest = append(rest, it.Genres...)
	rest = append(rest, it.Styles...)
	rest = append(rest, searchExtraParts(it)...)
	rest = append(rest, it.Country)
	d := it.DiscogsDetails
	if d != nil {
		rest = append(rest, d.Country)
		for _, f := range d.Formats {
			rest = append(rest, f.Name, f.Text)
			rest = append(rest, f.Descriptions...)
		}
		for _, l := range d.Labels {
			rest = append(rest, l.Name, l.Catno)
		}
	}
	rest = append(rest, customSearchTexts(it, defs)...)
	for _, s := range rest {
		if s != "" {
			addSearchField(s, tokens, compacts)
		}
	}
	idx := &searchIndex{
		tokens: tokens.m, tokenList: tokens.list, fuzzyTokens: fuzzy.list, compacts: compacts.list,
		artist: makeFieldForms(it.Artist), title: makeFieldForms(it.Title), label: makeFieldForms(it.Label),
		cat: makeFieldForms(it.CatalogNumber), year: it.ReleaseYear,
	}
	for _, y := range []*int{it.ReleaseYear, it.OriginalYear} {
		if y != nil && *y > 0 {
			idx.years = append(idx.years, strconv.Itoa(*y))
		}
	}
	if it.Country != "" {
		idx.countries = append(idx.countries, makeFieldForms(it.Country))
	}
	if d != nil && d.Country != "" {
		idx.countries = append(idx.countries, makeFieldForms(d.Country))
	}
	return idx
}

// ---- Suchanfrage ----

type searchWord struct {
	forms []string
	digit bool
}

type prefixTerm struct {
	field, value string
	joined       []string
	compact      []string
	glued        []string
	digit        bool
}

type parsedSearch struct {
	words    []searchWord
	prefixes []prefixTerm
	empty    bool
}

func hasASCIIDigit(s string) bool {
	return strings.ContainsAny(s, "0123456789")
}

func truncateRunes(s string, n int) string {
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

// parseSearch zerlegt wie parseCompoundQuery: Teile mit „;“; ein Teil mit
// Präfix und Leerzeichen danach („artist: The Beatles“) gilt als Ganzes für das
// Feld; sonst Wörter, ein Wort mit Präfix („year:1977“) gilt für das Feld.
// Höchstens 200 Zeichen und 12 Teile, der Rest wird ignoriert.
func parseSearch(rawQ string) parsedSearch {
	q := truncateRunes(rawQ, searchMaxChars)
	var raw []parsedSearchTerm
	for _, part := range strings.Split(q, ";") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if field, v, ok := matchPrefix(p); ok && wholePartPrefix(p) {
			if v != "" {
				raw = append(raw, parsedSearchTerm{Field: field, Value: v})
			}
			continue
		}
		for _, word := range searchChunks(p) {
			if field, v, ok := matchPrefix(word); ok {
				if v != "" {
					raw = append(raw, parsedSearchTerm{Field: field, Value: v})
				}
				continue
			}
			raw = append(raw, parsedSearchTerm{Value: word})
		}
	}
	if len(raw) > searchMaxTerms {
		raw = raw[:searchMaxTerms]
	}
	var out parsedSearch
	var words []searchWord
	for _, term := range raw {
		if term.Field == "" {
			var forms []string
			for _, table := range searchForms {
				if w := strings.Join(chunkWords(term.Value, table), ""); w != "" && !containsStr(forms, w) {
					forms = append(forms, w)
				}
			}
			if len(forms) > 0 {
				words = append(words, searchWord{forms: forms, digit: hasASCIIDigit(forms[0])})
			}
			continue
		}
		ff := makeFieldForms(term.Value)
		allEmpty := true
		for _, j := range ff.joined {
			if j != "" {
				allEmpty = false
			}
		}
		if term.Field != "year" && allEmpty {
			continue
		}
		c0 := ""
		if len(ff.compact) > 0 {
			c0 = ff.compact[0]
		}
		out.prefixes = append(out.prefixes, prefixTerm{field: term.Field, value: term.Value, joined: ff.joined, compact: ff.compact, glued: ff.glued, digit: hasASCIIDigit(c0)})
	}
	// „the“/„die“ nur ignorieren, wenn noch ein anderes Wort bleibt („The The“).
	isArticle := func(w searchWord) bool { return w.forms[0] == "the" || w.forms[0] == "die" }
	other := false
	for _, w := range words {
		if !isArticle(w) {
			other = true
		}
	}
	for _, w := range words {
		if !other || !isArticle(w) {
			out.words = append(out.words, w)
		}
	}
	out.empty = len(out.words) == 0 && len(out.prefixes) == 0
	return out
}

// ---- Vergleich ----

// matches; glued: zusammengeschriebene Form vergleichen (nur artist, title, label).
func (f fieldForms) matches(p prefixTerm, glued bool) bool {
	for i := range f.joined {
		for k := range p.joined {
			if strings.Contains(f.joined[i], p.joined[k]) {
				return true
			}
			if glued && strings.Contains(f.glued[i], p.glued[k]) {
				return true
			}
			if p.digit && strings.Contains(f.compact[i], p.compact[k]) {
				return true
			}
		}
	}
	return false
}

func onlyDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (idx *searchIndex) prefixOK(p prefixTerm) bool {
	switch p.field {
	case "artist":
		return idx.artist.matches(p, true)
	case "title":
		return idx.title.matches(p, true)
	case "label":
		return idx.label.matches(p, true)
	case "cat":
		return idx.cat.matches(p, false)
	case "country":
		for _, c := range idx.countries {
			if c.matches(p, false) {
				return true
			}
		}
		return false
	case "year":
		if !onlyDigits(p.value) {
			return false
		}
		n, err := strconv.Atoi(p.value)
		return err == nil && idx.year != nil && *idx.year == n
	}
	return false
}

func (idx *searchIndex) wordStage(w searchWord) int {
	for _, f := range w.forms {
		if idx.tokens[f] {
			return 1
		}
		if w.digit && containsStr(idx.compacts, f) {
			return 1
		}
		if containsStr(idx.years, f) {
			return 1
		}
	}
	best := 0
	for _, f := range w.forms {
		for _, t := range idx.tokenList {
			if strings.HasPrefix(t, f) {
				return 2
			}
			if best == 0 && strings.Contains(t, f) {
				best = 3
			}
		}
		if w.digit && best == 0 {
			for _, c := range idx.compacts {
				if strings.Contains(c, f) {
					best = 3
					break
				}
			}
		}
	}
	return best
}

// editDistance: Damerau-Levenshtein (benachbarte Vertauschung), Abbruch über max.
func editDistance(a, b string, max int) int {
	s, t := []rune(a), []rune(b)
	if d := len(s) - len(t); d > max || -d > max {
		return max + 1
	}
	prev2 := []int{}
	prev := make([]int, len(t)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(s); i++ {
		cur := make([]int, len(t)+1)
		cur[0] = i
		rowMin := i
		for j := 1; j <= len(t); j++ {
			cost := 1
			if s[i-1] == t[j-1] {
				cost = 0
			}
			v := min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && s[i-1] == t[j-2] && s[i-2] == t[j-1] {
				v = min(v, prev2[j-2]+1)
			}
			cur[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > max {
			return max + 1
		}
		prev2, prev = prev, cur
	}
	return prev[len(t)]
}

func (w searchWord) fuzzyEligible() bool {
	if w.digit {
		return false
	}
	for _, f := range w.forms {
		if len([]rune(f)) >= 4 {
			return true
		}
	}
	return false
}

func (idx *searchIndex) wordFuzzy(w searchWord) bool {
	if w.digit {
		return false
	}
	for _, f := range w.forms {
		n := len([]rune(f))
		if n < 4 {
			continue
		}
		max := 1
		if n >= 8 {
			max = 2
		}
		for _, t := range idx.fuzzyTokens {
			if editDistance(f, t, max) <= max {
				return true
			}
		}
	}
	return false
}

// stage: 0 kein Treffer, 1 bis 3 genau, 4 tolerant.
func (idx *searchIndex) stage(q parsedSearch, tolerant bool) int {
	for _, p := range q.prefixes {
		if !idx.prefixOK(p) {
			return 0
		}
	}
	worst := 1
	for _, w := range q.words {
		s := idx.wordStage(w)
		if s == 0 && tolerant && idx.wordFuzzy(w) {
			s = 4
		}
		if s == 0 {
			return 0
		}
		if s > worst {
			worst = s
		}
	}
	return worst
}

type searchHit struct {
	ID    string
	Stage int
}

// searchIndexes: genaue Treffer über die ganze Sammlung, nach Stufe sortiert
// (bei gleicher Stufe bleibt die Reihenfolge der Eingabe). Gibt es keinen
// genauen Treffer, tolerante Treffer (mode „fuzzy“).
func searchIndexes(ids []string, idxs []*searchIndex, q parsedSearch) (string, []searchHit) {
	run := func(tolerant bool) []searchHit {
		var hits []searchHit
		for i, idx := range idxs {
			if s := idx.stage(q, tolerant); s > 0 {
				hits = append(hits, searchHit{ID: ids[i], Stage: s})
			}
		}
		sort.SliceStable(hits, func(a, b int) bool { return hits[a].Stage < hits[b].Stage })
		return hits
	}
	exact := run(false)
	eligible := false
	for _, w := range q.words {
		if w.fuzzyEligible() {
			eligible = true
		}
	}
	if len(exact) > 0 || !eligible {
		return "exact", exact
	}
	fuzzy := run(true)
	if len(fuzzy) > 0 {
		return "fuzzy", fuzzy
	}
	return "exact", nil
}

// activeCustomDefs: aktive Felder in fester Reihenfolge.
func activeCustomDefs(all map[string]*customField) []*customField {
	var out []*customField
	for _, f := range all {
		if f.DeletedAt == nil {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// ---- Zwischenspeicher des Suchindex ----

type searchCacheEntry struct {
	stamp string
	idx   *searchIndex
}

type userSearchCache struct {
	mu      sync.Mutex
	defsKey string
	entries map[string]searchCacheEntry
}

type searchCacheStore struct {
	mu    sync.Mutex
	users map[string]*userSearchCache
}

// forUser: Zwischenspeicher des Kontos; geänderte eigene Felder leeren ihn.
func (s *searchCacheStore) forUser(uid, defsKey string) *userSearchCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.users == nil {
		s.users = map[string]*userSearchCache{}
	}
	c := s.users[uid]
	if c == nil {
		c = &userSearchCache{entries: map[string]searchCacheEntry{}}
		s.users[uid] = c
	}
	c.mu.Lock()
	if c.defsKey != defsKey {
		c.defsKey = defsKey
		c.entries = map[string]searchCacheEntry{}
	}
	c.mu.Unlock()
	return c
}

// lookup liefert die gespeicherten Indexe; missing sind die Stellen ohne
// passenden Eintrag.
func (c *userSearchCache) lookup(ids, stamps []string) ([]*searchIndex, []int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*searchIndex, len(ids))
	var missing []int
	for i, id := range ids {
		if e, ok := c.entries[id]; ok && e.stamp == stamps[i] {
			out[i] = e.idx
		} else {
			missing = append(missing, i)
		}
	}
	return out, missing
}

func (c *userSearchCache) store(id, stamp string, idx *searchIndex) {
	c.mu.Lock()
	c.entries[id] = searchCacheEntry{stamp: stamp, idx: idx}
	c.mu.Unlock()
}

// prune entfernt Einträge gelöschter Exemplare.
func (c *userSearchCache) prune(ids []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) <= len(ids) {
		return
	}
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	for id := range c.entries {
		if !keep[id] {
			delete(c.entries, id)
		}
	}
}
