package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Reine Berechnung des Abgleichs: aus Discogs-Snapshot und lokalem Stand
// entsteht ein Plan. Vorschau, automatischer Lauf und Einspielen benutzen
// denselben Plan. Kein Datenbank- oder Netzwerkzugriff in dieser Datei.

const (
	syncModeSync     = "sync"     // regelmäßiger Abgleich
	syncModeReimport = "reimport" // „Neu einlesen“: Discogs-Daten vollständig ersetzen
	syncModeDiscard  = "discard"  // „Alles verwerfen“: auch lokale Daten der Sammlung löschen

	maxAutoDeletes = 5

	discardEmptyMessage = "Discogs meldet 0 Exemplare. „Alles verwerfen“ würde die ganze Sammlung löschen und ist deshalb gesperrt."
)

// ownedFields: Werte, die Discogs gehören. Alles andere am Exemplar ist lokal.
type ownedFields struct {
	Artist          string            `json:"artist"`
	Title           string            `json:"title"`
	ReleaseYear     *int              `json:"release_year"`
	Label           string            `json:"label"`
	CatalogNumber   string            `json:"catalog_number"`
	MediaType       string            `json:"media_type"`
	DiscCount       int               `json:"disc_count"`
	VinylSize       string            `json:"vinyl_size"`
	ReleaseFormat   string            `json:"release_format"`
	RPM             string            `json:"rpm"`
	FormatDetails   string            `json:"format_details"`
	Genres          []string          `json:"genres"`
	Styles          []string          `json:"styles"`
	CoverURL        string            `json:"cover_url"`
	ThumbURL        string            `json:"thumb_url"`
	ReleaseID       *int64            `json:"discogs_release_id"`
	MasterID        *int64            `json:"discogs_master_id"`
	DiscogsURL      string            `json:"discogs_url"`
	InstanceID      *int64            `json:"discogs_instance_id"`
	FolderID        *int              `json:"discogs_folder_id"`
	Rating          *int              `json:"discogs_rating"`
	DateAdded       *time.Time        `json:"discogs_date_added"`
	Fields          map[string]string `json:"discogs_fields"`
	MediaCondition  string            `json:"media_condition"`
	SleeveCondition string            `json:"sleeve_condition"`
	Notes           string            `json:"notes"`
}

// localItem: lokaler Stand eines Exemplars, soweit für den Abgleich nötig.
type localItem struct {
	ID             string
	CreatedAt      time.Time
	LocalOnlySince *time.Time
	Owned          ownedFields
	// Eigene lokale Daten: Standort, Fotos, Kaufdaten, Playlists
	LocalData     []string
	ShelfLocation string
	PendingSince  *time.Time // lokal angelegt, wartet auf Discogs
	KeepLocal     bool       // dauerhaft nur lokal: nie zuordnen, nie vorschlagen
	// OpenWrites: Felder mit offenem Eintrag in der Warteschlange zu Discogs.
	// Der Abgleich überschreibt sie nicht (lokale Änderung gewinnt).
	OpenWrites map[string]bool
}

type localWant struct {
	ID        string
	ReleaseID *int64
	SyncedAt  *time.Time
	Owned     wantOwned
	// OpenWrites: Notizen oder Bewertung mit offenem Eintrag (want_notes,
	// want_rating). Der Abgleich überschreibt sie nicht.
	OpenWrites map[string]bool
}

type wantOwned struct {
	Artist        string     `json:"artist"`
	Title         string     `json:"title"`
	ReleaseYear   *int       `json:"release_year"`
	Label         string     `json:"label"`
	CatalogNumber string     `json:"catalog_number"`
	FormatDetails string     `json:"format_details"`
	MediaType     string     `json:"media_type"`
	CoverURL      string     `json:"cover_url"`
	ThumbURL      string     `json:"thumb_url"`
	MasterID      *int64     `json:"discogs_master_id"`
	DiscogsURL    string     `json:"discogs_url"`
	Notes         string     `json:"discogs_notes"`
	Rating        *int       `json:"discogs_rating"`
	DateAdded     *time.Time `json:"discogs_date_added"`
}

// resolvedFieldMap: Discogs-Feld-IDs für Zustand und Notizen (0 = nicht gefunden).
type resolvedFieldMap struct {
	Media   int      `json:"media"`
	Sleeve  int      `json:"sleeve"`
	Notes   int      `json:"notes"`
	Missing []string `json:"missing"`
}

// byRole: Feld-ID für media, sleeve oder notes (0 = nicht zugeordnet).
func (m resolvedFieldMap) byRole(role string) int {
	switch role {
	case "media":
		return m.Media
	case "sleeve":
		return m.Sleeve
	case "notes":
		return m.Notes
	}
	return 0
}

var defaultFieldNames = map[string]string{
	"media":  "Media Condition",
	"sleeve": "Sleeve Condition",
	"notes":  "Notes",
}

// resolveFieldMap sucht die Felder über den Namen, nie über feste IDs.
// userMap (Einstellungen) hat Vorrang, gilt aber nur, wenn das Feld existiert.
// Wird ein Feld nicht gefunden, wird nichts geraten.
func resolveFieldMap(fields []dcField, userMap map[string]int) resolvedFieldMap {
	byID := map[int]bool{}
	byName := map[string]int{}
	for _, f := range fields {
		byID[f.ID] = true
		k := strings.ToLower(strings.TrimSpace(f.Name))
		if _, dup := byName[k]; !dup {
			byName[k] = f.ID
		}
	}
	pick := func(role string) int {
		if id, ok := userMap[role]; ok && id > 0 && byID[id] {
			return id
		}
		return byName[strings.ToLower(defaultFieldNames[role])]
	}
	rm := resolvedFieldMap{Media: pick("media"), Sleeve: pick("sleeve"), Notes: pick("notes"), Missing: []string{}}
	for _, role := range []string{"media", "sleeve", "notes"} {
		id := map[string]int{"media": rm.Media, "sleeve": rm.Sleeve, "notes": rm.Notes}[role]
		if id == 0 {
			rm.Missing = append(rm.Missing, role)
		}
	}
	return rm
}

func parseDiscogsTime(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	t = t.UTC().Truncate(time.Second)
	return &t
}

func basicArtist(b dcBasic) string {
	var names []string
	for _, ar := range b.Artists {
		if n := cleanDiscogsArtist(ar.Name); n != "" {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return "Unknown Artist"
	}
	return strings.Join(names, ", ")
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ownedFromInstance berechnet die Discogs-Werte eines Exemplars.
// cur liefert Werte, die beibehalten werden, wenn Discogs sie nicht liefert
// (Cover) oder kein Feld zugeordnet ist (Zustand, Notizen).
func ownedFromInstance(in dcInstance, fm resolvedFieldMap, cur *ownedFields) ownedFields {
	b := in.Basic
	mediaType, discCount, vinylSize, releaseFmt, rpm, details := parseDiscogsFormats(b.Formats)
	o := ownedFields{
		Artist:        basicArtist(b),
		Title:         strings.TrimSpace(b.Title),
		MediaType:     mediaType,
		DiscCount:     discCount,
		VinylSize:     vinylSize,
		ReleaseFormat: releaseFmt,
		RPM:           rpm,
		FormatDetails: details,
		Genres:        nonNilStrings(b.Genres),
		Styles:        nonNilStrings(b.Styles),
		CoverURL:      b.Cover,
		ThumbURL:      b.Thumb,
		DiscogsURL:    fmt.Sprintf("https://www.discogs.com/release/%d", in.ID),
		DateAdded:     parseDiscogsTime(in.DateAdded),
		Fields:        map[string]string{},
	}
	if o.DiscCount < 1 {
		o.DiscCount = 1
	}
	if b.Year > 0 {
		y := b.Year
		o.ReleaseYear = &y
	}
	if len(b.Labels) > 0 {
		o.Label = cleanDiscogsArtist(b.Labels[0].Name)
		o.CatalogNumber = strings.TrimSpace(b.Labels[0].Catno)
	}
	rid := in.ID
	o.ReleaseID = &rid
	if b.MasterID > 0 {
		m := b.MasterID
		o.MasterID = &m
	}
	iid := in.InstanceID
	o.InstanceID = &iid
	fid := in.FolderID
	o.FolderID = &fid
	rt := in.Rating
	o.Rating = &rt
	for _, n := range in.Notes {
		if n.FieldID > 0 && n.Value != "" {
			o.Fields[strconv.Itoa(n.FieldID)] = n.Value
		}
	}
	val := func(id int) string {
		if id == 0 {
			return ""
		}
		return o.Fields[strconv.Itoa(id)]
	}
	if cur != nil {
		o.MediaCondition, o.SleeveCondition, o.Notes = cur.MediaCondition, cur.SleeveCondition, cur.Notes
		if o.CoverURL == "" {
			o.CoverURL = cur.CoverURL
		}
		if o.ThumbURL == "" {
			o.ThumbURL = cur.ThumbURL
		}
	}
	if fm.Media != 0 {
		o.MediaCondition = normalizeOptionalCondition(val(fm.Media))
	}
	if fm.Sleeve != 0 {
		o.SleeveCondition = normalizeOptionalCondition(val(fm.Sleeve))
	}
	if fm.Notes != 0 {
		o.Notes = normalizeNotes(val(fm.Notes))
	}
	return o
}

func wantOwnedFrom(wn dcWant, cur *wantOwned) wantOwned {
	b := wn.Basic
	mediaType, _, _, _, _, details := parseDiscogsFormats(b.Formats)
	o := wantOwned{
		Artist:        basicArtist(b),
		Title:         strings.TrimSpace(b.Title),
		FormatDetails: details,
		MediaType:     mediaType,
		CoverURL:      b.Cover,
		ThumbURL:      b.Thumb,
		DiscogsURL:    fmt.Sprintf("https://www.discogs.com/release/%d", b.ID),
		Notes:         strings.TrimSpace(wn.Notes),
		DateAdded:     parseDiscogsTime(wn.DateAdded),
	}
	if b.Year > 0 {
		y := b.Year
		o.ReleaseYear = &y
	}
	if len(b.Labels) > 0 {
		o.Label = cleanDiscogsArtist(b.Labels[0].Name)
		o.CatalogNumber = strings.TrimSpace(b.Labels[0].Catno)
	}
	if b.MasterID > 0 {
		m := b.MasterID
		o.MasterID = &m
	}
	r := wn.Rating
	o.Rating = &r
	if cur != nil {
		if o.CoverURL == "" {
			o.CoverURL = cur.CoverURL
		}
		if o.ThumbURL == "" {
			o.ThumbURL = cur.ThumbURL
		}
	}
	return o
}

type fieldChange struct {
	Field string `json:"field"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

func fmtIntPtr(p *int) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(*p)
}

func fmtInt64Ptr(p *int64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(*p, 10)
}

func fmtTimePtr(p *time.Time) string {
	if p == nil {
		return ""
	}
	return p.UTC().Format(time.RFC3339)
}

func fmtMap(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(m) // Schlüssel sortiert
	return string(b)
}

func fmtList(l []string) string { return strings.Join(l, ", ") }

func listEq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// diffOwned vergleicht feldweise. Leere Liste = keine Änderung.
func diffOwned(o, n ownedFields) []fieldChange {
	var ch []fieldChange
	add := func(field, a, b string) {
		if a != b {
			ch = append(ch, fieldChange{field, a, b})
		}
	}
	add("artist", o.Artist, n.Artist)
	add("title", o.Title, n.Title)
	add("year", fmtIntPtr(o.ReleaseYear), fmtIntPtr(n.ReleaseYear))
	add("label", o.Label, n.Label)
	add("catalog_number", o.CatalogNumber, n.CatalogNumber)
	add("media_type", o.MediaType, n.MediaType)
	add("disc_count", strconv.Itoa(o.DiscCount), strconv.Itoa(n.DiscCount))
	add("vinyl_size", o.VinylSize, n.VinylSize)
	add("release_format", o.ReleaseFormat, n.ReleaseFormat)
	add("rpm", o.RPM, n.RPM)
	add("format_details", o.FormatDetails, n.FormatDetails)
	if !listEq(o.Genres, n.Genres) {
		ch = append(ch, fieldChange{"genres", fmtList(o.Genres), fmtList(n.Genres)})
	}
	if !listEq(o.Styles, n.Styles) {
		ch = append(ch, fieldChange{"styles", fmtList(o.Styles), fmtList(n.Styles)})
	}
	add("cover", o.CoverURL, n.CoverURL)
	add("thumb", o.ThumbURL, n.ThumbURL)
	add("discogs_release_id", fmtInt64Ptr(o.ReleaseID), fmtInt64Ptr(n.ReleaseID))
	add("discogs_master_id", fmtInt64Ptr(o.MasterID), fmtInt64Ptr(n.MasterID))
	add("discogs_url", o.DiscogsURL, n.DiscogsURL)
	add("discogs_instance_id", fmtInt64Ptr(o.InstanceID), fmtInt64Ptr(n.InstanceID))
	add("discogs_folder", fmtIntPtr(o.FolderID), fmtIntPtr(n.FolderID))
	add("rating", fmtIntPtr(o.Rating), fmtIntPtr(n.Rating))
	add("discogs_date_added", fmtTimePtr(o.DateAdded), fmtTimePtr(n.DateAdded))
	add("discogs_fields", fmtMap(o.Fields), fmtMap(n.Fields))
	add("media_condition", o.MediaCondition, n.MediaCondition)
	add("sleeve_condition", o.SleeveCondition, n.SleeveCondition)
	add("notes", o.Notes, n.Notes)
	return ch
}

func diffWant(o, n wantOwned) []fieldChange {
	var ch []fieldChange
	add := func(field, a, b string) {
		if a != b {
			ch = append(ch, fieldChange{field, a, b})
		}
	}
	add("artist", o.Artist, n.Artist)
	add("title", o.Title, n.Title)
	add("year", fmtIntPtr(o.ReleaseYear), fmtIntPtr(n.ReleaseYear))
	add("label", o.Label, n.Label)
	add("catalog_number", o.CatalogNumber, n.CatalogNumber)
	add("format_details", o.FormatDetails, n.FormatDetails)
	add("media_type", o.MediaType, n.MediaType)
	add("cover", o.CoverURL, n.CoverURL)
	add("thumb", o.ThumbURL, n.ThumbURL)
	add("discogs_master_id", fmtInt64Ptr(o.MasterID), fmtInt64Ptr(n.MasterID))
	add("discogs_url", o.DiscogsURL, n.DiscogsURL)
	add("discogs_notes", o.Notes, n.Notes)
	add("rating", fmtIntPtr(o.Rating), fmtIntPtr(n.Rating))
	add("discogs_date_added", fmtTimePtr(o.DateAdded), fmtTimePtr(n.DateAdded))
	return ch
}

// --- Plan ---

type instanceSummary struct {
	InstanceID      int64  `json:"instance_id"`
	ReleaseID       int64  `json:"release_id"`
	Artist          string `json:"artist"`
	Title           string `json:"title"`
	DateAdded       string `json:"date_added"`
	MediaCondition  string `json:"media_condition"`
	SleeveCondition string `json:"sleeve_condition"`
	Notes           string `json:"notes"`
}

type localSummary struct {
	ItemID          string   `json:"item_id"`
	Artist          string   `json:"artist"`
	Title           string   `json:"title"`
	ReleaseID       int64    `json:"release_id"`
	MediaCondition  string   `json:"media_condition"`
	SleeveCondition string   `json:"sleeve_condition"`
	Notes           string   `json:"notes"`
	ShelfLocation   string   `json:"shelf_location"`
	LocalData       []string `json:"local_data"`
}

type planCreate struct {
	Instance instanceSummary `json:"instance"`
	Reason   msg             `json:"reason"`
	idx      int
}

type planUpdate struct {
	ItemID     string        `json:"item_id"`
	InstanceID int64         `json:"instance_id"`
	Artist     string        `json:"artist"`
	Title      string        `json:"title"`
	Match      msg           `json:"match"` // Grund der Zuordnung, leer bei bekannter instance_id
	Changes    []fieldChange `json:"changes"`
	newOwned   ownedFields
}

type planDelete struct {
	Local  localSummary `json:"local"`
	Reason msg          `json:"reason"`
}

type planLocalOnly struct {
	Local  localSummary `json:"local"`
	Reason msg          `json:"reason"`
	New    bool         `json:"new"` // wird in diesem Lauf neu als „nicht bei Discogs“ markiert
}

// planPendingMatch: wartendes lokales Exemplar, eindeutig einem neuen
// Discogs-Exemplar zuordenbar. Würden Zustand oder Notizen überschrieben,
// erst nach Bestätigung.
type planPendingMatch struct {
	Local    localSummary    `json:"local"`
	Instance instanceSummary `json:"instance"`
	Changes  []fieldChange   `json:"changes"`
}

type planIssue struct {
	ReleaseID  int64             `json:"release_id"`
	Artist     string            `json:"artist"`
	Title      string            `json:"title"`
	Reason     msg               `json:"reason"`
	Instances  []instanceSummary `json:"instances"`
	LocalItems []localSummary    `json:"local_items"`
}

type planWantCreate struct {
	ReleaseID int64  `json:"release_id"`
	Artist    string `json:"artist"`
	Title     string `json:"title"`
	owned     wantOwned
}

type planWantUpdate struct {
	ItemID  string        `json:"item_id"`
	Artist  string        `json:"artist"`
	Title   string        `json:"title"`
	Changes []fieldChange `json:"changes"`
	owned   wantOwned
	match   bool // erstmals zugeordnet (synced_at war leer)
}

type planWantDelete struct {
	ItemID    string `json:"item_id"`
	ReleaseID int64  `json:"release_id"`
	Artist    string `json:"artist"`
	Title     string `json:"title"`
}

type wantPlan struct {
	Creates       []planWantCreate `json:"creates"`
	Updates       []planWantUpdate `json:"updates"`
	Deletes       []planWantDelete `json:"deletes"`
	LocalOnly     int              `json:"local_only"`
	Unchanged     int              `json:"unchanged"`
	DeleteBlocked *msg             `json:"delete_blocked"`
	DiscogsTotal  int              `json:"discogs_total"`
}

type syncPlan struct {
	Mode         string          `json:"mode"`
	Fingerprint  string          `json:"fingerprint"`
	DiscogsTotal int             `json:"discogs_total"`
	LocalTotal   int             `json:"local_total"`
	Creates      []planCreate    `json:"creates"`
	Updates      []planUpdate    `json:"updates"`
	Unchanged    int             `json:"unchanged"`
	Deletes      []planDelete    `json:"deletes"`
	LocalOnly    []planLocalOnly `json:"local_only"`
	Issues       []planIssue     `json:"issues"`
	// Waiting: lokale Exemplare, die auf Discogs warten (keine Änderung)
	Waiting []planLocalOnly `json:"waiting"`
	// PendingConfirm: eindeutige Zuordnungen wartender Exemplare, die Zustand
	// oder Notizen überschreiben würden; zurückgehalten bis zur Bestätigung
	PendingConfirm []planPendingMatch `json:"pending_confirm"`
	DeleteBlocked  *msg               `json:"delete_blocked"` // Grund, warum Löschungen zurückgehalten werden
	// WriteHeld: Felder, die der Abgleich nicht überschreibt, weil eine lokale
	// Änderung noch auf das Senden wartet.
	WriteHeld int              `json:"write_held"`
	FieldMap  resolvedFieldMap `json:"field_map"`
	Wants     *wantPlan        `json:"wants,omitempty"`
	// Nur für „Alles verwerfen“
	DiscardPlaylists int `json:"discard_playlists,omitempty"`
	DiscardPhotos    int `json:"discard_photos,omitempty"`
}

type planInput struct {
	Mode       string
	Snap       *discogsSnapshot
	Local      []localItem
	LocalWants []localWant
	// Decisions: instance_id -> item_id; leerer String = als neues Exemplar anlegen
	Decisions map[int64]string
	FieldMap  resolvedFieldMap
	// ConfirmDeletes: Löschungen über der Schwelle wurden bestätigt.
	ConfirmDeletes bool
	// ConfirmPending: Zuordnungen wartender Exemplare, die Zustand oder Notizen überschreiben, wurden bestätigt.
	ConfirmPending bool
	Playlists      int
	Photos         int
	// RemovesInFlight: instance_ids mit offenem Entfernen; nicht wieder anlegen.
	RemovesInFlight map[int64]bool
	// WantRemovesInFlight: Release-IDs mit offenem Entfernen von der Wantlist;
	// lokal nicht wieder anlegen.
	WantRemovesInFlight map[int64]bool
	// AddsInFlight: gesendetes Hinzufügen je Exemplar mit den vorher bekannten
	// instance_ids. Ein neues Exemplar dieses Release wird damit verknüpft.
	AddsInFlight map[string][]int64
}

func summarizeInstance(in dcInstance, fm resolvedFieldMap) instanceSummary {
	o := ownedFromInstance(in, fm, nil)
	return instanceSummary{
		InstanceID: in.InstanceID, ReleaseID: in.ID, Artist: o.Artist, Title: o.Title,
		DateAdded: in.DateAdded, MediaCondition: o.MediaCondition, SleeveCondition: o.SleeveCondition, Notes: o.Notes,
	}
}

func summarizeLocal(l *localItem) localSummary {
	s := localSummary{
		ItemID: l.ID, Artist: l.Owned.Artist, Title: l.Owned.Title,
		MediaCondition: l.Owned.MediaCondition, SleeveCondition: l.Owned.SleeveCondition, Notes: l.Owned.Notes,
		ShelfLocation: l.ShelfLocation, LocalData: l.LocalData,
	}
	if s.LocalData == nil {
		s.LocalData = []string{}
	}
	if l.Owned.ReleaseID != nil {
		s.ReleaseID = *l.Owned.ReleaseID
	}
	return s
}

// contentKey: Zustand und Notizen zum Abgleich lokaler mit Discogs-Exemplaren.
func contentKey(media, sleeve, notes string) string {
	return normalizeOptionalCondition(media) + "|" + normalizeOptionalCondition(sleeve) + "|" + strings.TrimSpace(notes)
}

func computePlan(in planInput) *syncPlan {
	p := &syncPlan{
		Mode:         in.Mode,
		DiscogsTotal: len(in.Snap.Instances),
		LocalTotal:   len(in.Local),
		Creates:      []planCreate{},
		Updates:      []planUpdate{},
		Deletes:      []planDelete{},
		LocalOnly:    []planLocalOnly{},
		Issues:       []planIssue{},
		Waiting:      []planLocalOnly{},
		FieldMap:     in.FieldMap,

		PendingConfirm: []planPendingMatch{},
	}
	insts := in.Snap.Instances
	fm := in.FieldMap

	if in.Mode == syncModeDiscard {
		for i := range insts {
			p.Creates = append(p.Creates, planCreate{Instance: summarizeInstance(insts[i], fm), Reason: newMsg("reason_reimported", "neu eingelesen"), idx: i})
		}
		for i := range in.Local {
			l := &in.Local[i]
			p.Deletes = append(p.Deletes, planDelete{Local: summarizeLocal(l), Reason: newMsg("reason_discard_all", "alles verwerfen")})
			if l.Owned.InstanceID == nil {
				p.LocalOnly = append(p.LocalOnly, planLocalOnly{Local: summarizeLocal(l), Reason: newMsg("reason_local_lost", "nur lokal, geht verloren")})
			}
		}
		p.DiscardPlaylists = in.Playlists
		p.DiscardPhotos = in.Photos
		if len(insts) == 0 && len(in.Local) > 0 {
			p.DeleteBlocked = &msg{Code: "discard_empty", Text: discardEmptyMessage}
		}
		p.Fingerprint = fingerprintPlan(p)
		return p
	}

	instIdx := make(map[int64]int, len(insts))
	for i, x := range insts {
		instIdx[x.InstanceID] = i
	}
	localByID := make(map[string]*localItem, len(in.Local))
	for i := range in.Local {
		localByID[in.Local[i].ID] = &in.Local[i]
	}
	usedInst := map[int]bool{}
	pairedLocal := map[string]bool{}
	forcedCreate := map[int]bool{}

	pair := func(l *localItem, idx int, reason msg) {
		usedInst[idx] = true
		pairedLocal[l.ID] = true
		cur := l.Owned
		n := ownedFromInstance(insts[idx], fm, &cur)
		if l.OpenWrites[outboxKindRating] && fmtIntPtr(n.Rating) != fmtIntPtr(cur.Rating) {
			n.Rating = cur.Rating
			p.WriteHeld++
		}
		if l.OpenWrites[outboxKindFolder] && fmtIntPtr(n.FolderID) != fmtIntPtr(cur.FolderID) {
			n.FolderID = cur.FolderID
			p.WriteHeld++
		}
		// Neue Platte mit offenem Hinzufügen: Zustand, Notizen und Bewertung
		// gehen erst danach als eigene Einträge zu Discogs; lokal behalten.
		if l.OpenWrites[outboxKindAdd] {
			if n.MediaCondition != cur.MediaCondition || n.SleeveCondition != cur.SleeveCondition || n.Notes != cur.Notes {
				p.WriteHeld++
			}
			n.MediaCondition, n.SleeveCondition, n.Notes = cur.MediaCondition, cur.SleeveCondition, cur.Notes
			if cur.Rating != nil && *cur.Rating > 0 {
				n.Rating = cur.Rating
			}
		}
		// Zustand und Notizen mit offenem Eintrag (auch „wird geprüft“) behalten.
		for _, h := range []struct {
			kind     string
			cur, new *string
		}{{outboxKindMedia, &cur.MediaCondition, &n.MediaCondition}, {outboxKindSleeve, &cur.SleeveCondition, &n.SleeveCondition}, {outboxKindNotes, &cur.Notes, &n.Notes}} {
			if l.OpenWrites[h.kind] && *h.new != *h.cur {
				*h.new = *h.cur
				p.WriteHeld++
			}
		}
		ch := diffOwned(l.Owned, n)
		if len(ch) == 0 && reason.IsZero() {
			p.Unchanged++
			return
		}
		p.Updates = append(p.Updates, planUpdate{
			ItemID: l.ID, InstanceID: insts[idx].InstanceID, Artist: n.Artist, Title: n.Title,
			Match: reason, Changes: ch, newOwned: n,
		})
	}

	// 0. Zum Löschen bei Discogs eingereiht (lokal im Papierkorb): nicht wieder anlegen.
	for i, x := range insts {
		if in.RemovesInFlight[x.InstanceID] {
			usedInst[i] = true
			p.WriteHeld++
		}
	}

	// 1. Über die bekannte instance_id
	for i := range in.Local {
		l := &in.Local[i]
		if l.Owned.InstanceID == nil {
			continue
		}
		if idx, ok := instIdx[*l.Owned.InstanceID]; ok && !usedInst[idx] {
			pair(l, idx, msg{})
		}
	}

	// 2. Manuelle Entscheidungen aus den unklaren Fällen. Nach instance_id
	// sortiert, damit Plan und Prüfsumme nicht von der Map-Reihenfolge abhängen.
	decisionIDs := make([]int64, 0, len(in.Decisions))
	for iid := range in.Decisions {
		decisionIDs = append(decisionIDs, iid)
	}
	sort.Slice(decisionIDs, func(i, j int) bool { return decisionIDs[i] < decisionIDs[j] })
	for _, iid := range decisionIDs {
		itemID := in.Decisions[iid]
		idx, ok := instIdx[iid]
		if !ok || usedInst[idx] {
			continue
		}
		if itemID == "" {
			forcedCreate[idx] = true
			continue
		}
		l := localByID[itemID]
		if l == nil || pairedLocal[l.ID] {
			continue
		}
		pair(l, idx, newMsg("match_manual", "manuell zugeordnet"))
	}

	// 2b. Gesendetes Hinzufügen: genau ein neues Exemplar des Release, das vor
	// dem Senden nicht bekannt war, wird verknüpft (kein zweites anlegen).
	// Mehrere: nicht raten, nichts anlegen; die Warteschlange legt sie vor.
	addItems := make([]string, 0, len(in.AddsInFlight))
	for id := range in.AddsInFlight {
		addItems = append(addItems, id)
	}
	sort.Strings(addItems)
	for _, itemID := range addItems {
		l := localByID[itemID]
		if l == nil || pairedLocal[l.ID] || l.Owned.InstanceID != nil || l.Owned.ReleaseID == nil {
			continue
		}
		known := in.AddsInFlight[itemID]
		var cands []int
		for i, x := range insts {
			if !usedInst[i] && x.ID == *l.Owned.ReleaseID && !slices.Contains(known, x.InstanceID) {
				cands = append(cands, i)
			}
		}
		switch {
		case len(cands) == 1:
			pair(l, cands[0], newMsg("match_add_inflight", "neu zu Discogs hinzugefügt"))
		case len(cands) > 1:
			for _, i := range cands {
				usedInst[i] = true
			}
			pairedLocal[l.ID] = true
			p.WriteHeld += len(cands)
		default:
			pairedLocal[l.ID] = true // wartet weiter auf das Hinzufügen
		}
	}

	// 3. Übrige nach Release gruppieren
	remInst := map[int64][]int{}
	for i, x := range insts {
		if usedInst[i] {
			continue
		}
		if forcedCreate[i] {
			p.Creates = append(p.Creates, planCreate{Instance: summarizeInstance(x, fm), Reason: newMsg("reason_manual_new", "manuell als neues Exemplar bestätigt"), idx: i})
			usedInst[i] = true
			continue
		}
		remInst[x.ID] = append(remInst[x.ID], i)
	}
	remLocal := map[int64][]*localItem{}
	for i := range in.Local {
		l := &in.Local[i]
		if pairedLocal[l.ID] {
			continue
		}
		if l.KeepLocal && l.Owned.InstanceID == nil {
			p.addLocalOnly(l, newMsg("reason_keep_local", "dauerhaft nur lokal"))
			continue
		}
		if l.Owned.ReleaseID == nil || *l.Owned.ReleaseID <= 0 {
			p.addLocalOnly(l, newMsg("reason_no_release", "ohne Discogs-Release-ID"))
			continue
		}
		remLocal[*l.Owned.ReleaseID] = append(remLocal[*l.Owned.ReleaseID], l)
	}

	releases := map[int64]bool{}
	for r := range remInst {
		releases[r] = true
	}
	for r := range remLocal {
		releases[r] = true
	}
	relList := make([]int64, 0, len(releases))
	for r := range releases {
		relList = append(relList, r)
	}
	sort.Slice(relList, func(i, j int) bool { return relList[i] < relList[j] })

	for _, rel := range relList {
		D := append([]int(nil), remInst[rel]...)
		// Neueste zuerst, wie der alte Import (sort=added desc)
		sort.SliceStable(D, func(i, j int) bool {
			a, b := parseDiscogsTime(insts[D[i]].DateAdded), parseDiscogsTime(insts[D[j]].DateAdded)
			if a != nil && b != nil && !a.Equal(*b) {
				return a.After(*b)
			}
			return insts[D[i]].InstanceID > insts[D[j]].InstanceID
		})
		L := remLocal[rel]
		sort.SliceStable(L, func(i, j int) bool {
			if !L[i].CreatedAt.Equal(L[j].CreatedAt) {
				return L[i].CreatedAt.After(L[j].CreatedAt)
			}
			return L[i].ID > L[j].ID
		})

		if len(L) == 0 {
			for _, idx := range D {
				p.Creates = append(p.Creates, planCreate{Instance: summarizeInstance(insts[idx], fm), Reason: newMsg("reason_new_at_discogs", "neu bei Discogs"), idx: idx})
			}
			continue
		}
		if len(D) == 0 {
			for _, l := range L {
				p.leaveLocal(l)
			}
			continue
		}

		// Als „nicht bei Discogs“ markierte Exemplare werden im regelmäßigen
		// Abgleich nie automatisch zugeordnet, sondern vorgeschlagen.
		var eligible, flagged, pending []*localItem
		for _, l := range L {
			switch {
			case l.Owned.InstanceID == nil && l.PendingSince != nil:
				pending = append(pending, l)
			case in.Mode == syncModeSync && l.LocalOnlySince != nil && l.Owned.InstanceID == nil:
				flagged = append(flagged, l)
			default:
				eligible = append(eligible, l)
			}
		}

		remainD := append([]int(nil), D...)
		take := func(idx int) {
			for k, v := range remainD {
				if v == idx {
					remainD = append(remainD[:k], remainD[k+1:]...)
					return
				}
			}
		}

		// a) Zustand und Notizen passen eindeutig (nur wenn alle drei Felder zugeordnet sind)
		if fm.Media != 0 && fm.Sleeve != 0 && fm.Notes != 0 {
			changed := true
			for changed {
				changed = false
				for k := 0; k < len(eligible); k++ {
					l := eligible[k]
					lk := contentKey(l.Owned.MediaCondition, l.Owned.SleeveCondition, l.Owned.Notes)
					var cands []int
					for _, idx := range remainD {
						s := summarizeInstance(insts[idx], fm)
						if contentKey(s.MediaCondition, s.SleeveCondition, s.Notes) == lk {
							cands = append(cands, idx)
						}
					}
					if len(cands) != 1 {
						continue
					}
					sc := summarizeInstance(insts[cands[0]], fm)
					ck := contentKey(sc.MediaCondition, sc.SleeveCondition, sc.Notes)
					others := 0
					for _, l2 := range eligible {
						if contentKey(l2.Owned.MediaCondition, l2.Owned.SleeveCondition, l2.Owned.Notes) == ck {
							others++
						}
					}
					if others != 1 {
						continue
					}
					pair(l, cands[0], newMsg("match_condition_notes", "Zustand und Notizen stimmen überein"))
					take(cands[0])
					eligible = append(eligible[:k], eligible[k+1:]...)
					changed = true
					break
				}
			}
		}

		var withData, noData []*localItem
		for _, l := range eligible {
			if len(l.LocalData) > 0 {
				withData = append(withData, l)
			} else {
				noData = append(noData, l)
			}
		}

		var issueReason msg
		switch {
		case len(withData) == 0:
			// b) Ohne lokale Daten: neuestes Exemplar nehmen (wie der alte Import)
			for _, l := range noData {
				if len(remainD) == 0 {
					break
				}
				idx := remainD[0]
				pair(l, idx, newMsg("match_newest", "keine eigenen lokalen Daten – neuestes Exemplar bei Discogs"))
				take(idx)
				noData = noData[1:]
			}
		case len(withData) == 1 && len(noData) == 0 && len(remainD) == 1:
			pair(withData[0], remainD[0], newMsg("match_only_copy", "einziges Exemplar dieses Release"))
			remainD = nil
			withData = nil
		default:
			if len(remainD) > 0 {
				issueReason = newMsg("issue_ambiguous", fmt.Sprintf("%d Exemplar(e) bei Discogs, %d lokal, davon %d mit eigenen Daten; Zustand und Notizen passen nicht eindeutig", len(remainD), len(withData)+len(noData), len(withData)),
					"discogs", len(remainD), "local", len(withData)+len(noData), "with_data", len(withData))
			}
		}

		// Wartende lokale Exemplare: nur eindeutig automatisch zuordnen
		// (gleich viele wartende wie neue Discogs-Exemplare, alle Discogs-
		// Exemplare nach den lokalen angelegt). Sonst vorschlagen.
		if issueReason.IsZero() && len(pending) > 0 && len(remainD) > 0 {
			if ok, pairs := pendingPairs(pending, remainD, insts); ok {
				var held []planPendingMatch
				for _, pr := range pairs {
					ch := pendingOverwrites(pr.l, insts[pr.idx], fm)
					if len(ch) > 0 && !in.ConfirmPending {
						held = append(held, planPendingMatch{Local: summarizeLocal(pr.l), Instance: summarizeInstance(insts[pr.idx], fm), Changes: ch})
					}
				}
				if len(held) > 0 {
					// Alle Paare dieses Release zurückhalten, nichts neu anlegen
					p.PendingConfirm = append(p.PendingConfirm, held...)
					continue
				}
				for _, pr := range pairs {
					pair(pr.l, pr.idx, newMsg("match_pending", "wartete auf Discogs, eindeutig zugeordnet"))
				}
				remainD, pending = nil, nil
			} else {
				issueReason = newMsg("issue_pending_ambiguous", fmt.Sprintf("%d lokale(s) Exemplar(e) warten auf Discogs, %d neue bei Discogs. Anzahl oder Reihenfolge passt nicht eindeutig.", len(pending), len(remainD)),
					"pending", len(pending), "discogs", len(remainD))
			}
		}

		if issueReason.IsZero() && len(flagged) > 0 && len(remainD) > 0 {
			issueReason = newMsg("issue_flagged", "Lokales Exemplar ist als „nicht bei Discogs“ markiert, dieses Release gibt es jetzt bei Discogs. Zuordnen oder als neues Exemplar anlegen?")
		}

		if !issueReason.IsZero() {
			iss := planIssue{ReleaseID: rel, Reason: issueReason, Instances: []instanceSummary{}, LocalItems: []localSummary{}}
			for _, idx := range remainD {
				s := summarizeInstance(insts[idx], fm)
				iss.Instances = append(iss.Instances, s)
				iss.Artist, iss.Title = s.Artist, s.Title
			}
			for _, group := range [][]*localItem{withData, noData, flagged, pending} {
				for _, l := range group {
					iss.LocalItems = append(iss.LocalItems, summarizeLocal(l))
				}
			}
			p.Issues = append(p.Issues, iss)
			continue
		}

		// Übrige Discogs-Exemplare neu anlegen, übrige lokale behandeln
		for _, idx := range remainD {
			p.Creates = append(p.Creates, planCreate{Instance: summarizeInstance(insts[idx], fm), Reason: newMsg("reason_another_copy", "weiteres Exemplar bei Discogs"), idx: idx})
		}
		for _, group := range [][]*localItem{withData, noData, flagged, pending} {
			for _, l := range group {
				p.leaveLocal(l)
			}
		}
	}

	// Sicherheitsregeln für Löschungen
	if len(p.Deletes) > 0 {
		switch {
		case len(insts) == 0:
			p.DeleteBlocked = &msg{Code: "delete_blocked_empty", Text: "Discogs meldet 0 Exemplare. Es wird nichts automatisch gelöscht."}
		case in.Mode == syncModeSync && len(p.Deletes) > maxAutoDeletes && !in.ConfirmDeletes:
			m := newMsg("delete_blocked_many", fmt.Sprintf("%d Exemplare würden gelöscht. Mehr als %d auf einmal nur nach Bestätigung.", len(p.Deletes), maxAutoDeletes), "count", len(p.Deletes), "max", maxAutoDeletes)
			p.DeleteBlocked = &m
		}
	}

	p.Wants = computeWantPlan(in)
	p.Fingerprint = fingerprintPlan(p)
	return p
}

// leaveLocal: lokales Exemplar ohne Gegenstück bei Discogs.
func (p *syncPlan) leaveLocal(l *localItem) {
	switch {
	case l.Owned.InstanceID != nil:
		p.Deletes = append(p.Deletes, planDelete{Local: summarizeLocal(l), Reason: newMsg("reason_gone_at_discogs", "bei Discogs nicht mehr vorhanden")})
	case l.PendingSince != nil:
		p.Waiting = append(p.Waiting, planLocalOnly{Local: summarizeLocal(l), Reason: newMsg("reason_pending", "wartet auf Discogs")})
	default:
		p.addLocalOnly(l, newMsg("reason_not_at_discogs", "nicht bei Discogs"))
	}
}

type pendingPair struct {
	l   *localItem
	idx int
}

// pendingPairs: eindeutig, wenn gleich viele wartende lokale wie neue
// Discogs-Exemplare und jedes Discogs-Exemplar nach dem neuesten lokalen
// angelegt wurde. Zuordnung der Reihe nach (älteste zuerst).
func pendingPairs(pending []*localItem, remainD []int, insts []dcInstance) (bool, []pendingPair) {
	if len(pending) != len(remainD) {
		return false, nil
	}
	var latestLocal time.Time
	for _, l := range pending {
		for _, t := range []time.Time{l.CreatedAt, *l.PendingSince} {
			if t.After(latestLocal) {
				latestLocal = t
			}
		}
	}
	D := append([]int(nil), remainD...)
	for _, idx := range D {
		added := parseDiscogsTime(insts[idx].DateAdded)
		if added == nil || !added.After(latestLocal) {
			return false, nil
		}
	}
	sort.SliceStable(D, func(i, j int) bool {
		a, b := parseDiscogsTime(insts[D[i]].DateAdded), parseDiscogsTime(insts[D[j]].DateAdded)
		if !a.Equal(*b) {
			return a.Before(*b)
		}
		return insts[D[i]].InstanceID < insts[D[j]].InstanceID
	})
	L := append([]*localItem(nil), pending...)
	sort.SliceStable(L, func(i, j int) bool {
		if !L[i].CreatedAt.Equal(L[j].CreatedAt) {
			return L[i].CreatedAt.Before(L[j].CreatedAt)
		}
		return L[i].ID < L[j].ID
	})
	out := make([]pendingPair, len(L))
	for i := range L {
		out[i] = pendingPair{L[i], D[i]}
	}
	return true, out
}

// pendingOverwrites: lokale Werte von Zustand und Notizen, die Discogs überschreiben würde.
func pendingOverwrites(l *localItem, in dcInstance, fm resolvedFieldMap) []fieldChange {
	n := ownedFromInstance(in, fm, &l.Owned)
	var ch []fieldChange
	add := func(field, old, nw string) {
		if old != "" && old != nw {
			ch = append(ch, fieldChange{field, old, nw})
		}
	}
	add("media_condition", l.Owned.MediaCondition, n.MediaCondition)
	add("sleeve_condition", l.Owned.SleeveCondition, n.SleeveCondition)
	add("notes", l.Owned.Notes, n.Notes)
	return ch
}

func (p *syncPlan) addLocalOnly(l *localItem, reason msg) {
	p.LocalOnly = append(p.LocalOnly, planLocalOnly{Local: summarizeLocal(l), Reason: reason, New: l.LocalOnlySince == nil})
}

func computeWantPlan(in planInput) *wantPlan {
	wp := &wantPlan{Creates: []planWantCreate{}, Updates: []planWantUpdate{}, Deletes: []planWantDelete{}, DiscogsTotal: len(in.Snap.Wants)}
	byRelease := map[int64]*localWant{}
	for i := range in.LocalWants {
		w := &in.LocalWants[i]
		if w.ReleaseID == nil || *w.ReleaseID <= 0 {
			wp.LocalOnly++
			continue
		}
		if _, dup := byRelease[*w.ReleaseID]; dup {
			wp.LocalOnly++ // zweiter lokaler Eintrag desselben Release bleibt unangetastet
			continue
		}
		byRelease[*w.ReleaseID] = w
	}
	seen := map[int64]bool{}
	for _, wn := range in.Snap.Wants {
		rid := wn.Basic.ID
		seen[rid] = true
		if lw, ok := byRelease[rid]; ok {
			cur := lw.Owned
			n := wantOwnedFrom(wn, &cur)
			// Lokale Änderung gewinnt, solange sie zu Discogs unterwegs ist.
			if lw.OpenWrites[outboxKindWantNotes] {
				n.Notes = lw.Owned.Notes
			}
			if lw.OpenWrites[outboxKindWantRating] {
				n.Rating = lw.Owned.Rating
			}
			ch := diffWant(lw.Owned, n)
			if len(ch) == 0 && lw.SyncedAt != nil {
				wp.Unchanged++
				continue
			}
			wp.Updates = append(wp.Updates, planWantUpdate{ItemID: lw.ID, Artist: n.Artist, Title: n.Title, Changes: nilSafeChanges(ch), owned: n, match: lw.SyncedAt == nil})
			continue
		}
		if in.WantRemovesInFlight[rid] {
			continue // Entfernen bei Discogs steht aus: nicht wieder anlegen
		}
		n := wantOwnedFrom(wn, nil)
		wp.Creates = append(wp.Creates, planWantCreate{ReleaseID: rid, Artist: n.Artist, Title: n.Title, owned: n})
	}
	for rid, lw := range byRelease {
		if seen[rid] {
			continue
		}
		if lw.SyncedAt == nil {
			wp.LocalOnly++ // nie bei Discogs gesehen: nur lokal, bleibt
			continue
		}
		wp.Deletes = append(wp.Deletes, planWantDelete{ItemID: lw.ID, ReleaseID: rid, Artist: lw.Owned.Artist, Title: lw.Owned.Title})
	}
	sort.Slice(wp.Deletes, func(i, j int) bool { return wp.Deletes[i].ReleaseID < wp.Deletes[j].ReleaseID })
	if len(wp.Deletes) > 0 {
		switch {
		case len(in.Snap.Wants) == 0:
			wp.DeleteBlocked = &msg{Code: "want_delete_blocked_empty", Text: "Discogs meldet eine leere Wantlist. Es wird nichts automatisch gelöscht."}
		case in.Mode == syncModeSync && len(wp.Deletes) > maxAutoDeletes && !in.ConfirmDeletes:
			m := newMsg("want_delete_blocked_many", fmt.Sprintf("%d Wantlist-Einträge würden gelöscht. Mehr als %d auf einmal nur nach Bestätigung.", len(wp.Deletes), maxAutoDeletes), "count", len(wp.Deletes), "max", maxAutoDeletes)
			wp.DeleteBlocked = &m
		}
	}
	return wp
}

func nilSafeChanges(c []fieldChange) []fieldChange {
	if c == nil {
		return []fieldChange{}
	}
	return c
}

// fingerprintPlan: Prüfsumme über alle Aktionen. Ändert sich der Stand
// zwischen Vorschau und Einspielen, passt sie nicht mehr.
func fingerprintPlan(p *syncPlan) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode([]any{p.Mode, p.Creates, p.Updates, p.Deletes, p.LocalOnly, p.Issues, p.DeleteBlocked, p.Wants, p.DiscardPlaylists, p.DiscardPhotos, p.Waiting, p.PendingConfirm})
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// hasChanges: Würde das Einspielen etwas ändern?
func (p *syncPlan) changeCount() int {
	n := len(p.Creates) + len(p.Updates)
	if p.DeleteBlocked == nil {
		n += len(p.Deletes)
	}
	for _, lo := range p.LocalOnly {
		if lo.New {
			n++
		}
	}
	if p.Wants != nil {
		n += len(p.Wants.Creates) + len(p.Wants.Updates)
		if p.Wants.DeleteBlocked == nil {
			n += len(p.Wants.Deletes)
		}
	}
	return n
}
