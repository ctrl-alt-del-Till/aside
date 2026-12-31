package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Nachgebauter Discogs-Server für Tests. Tests sprechen nie mit dem echten Konto.

const fakeDiscogsToken = "test-token-nicht-echt"

type fakeDiscogs struct {
	mu        sync.Mutex
	user      string
	instances []dcInstance
	folders   []dcFolder
	fields    []dcField
	wants     []dcWant
	perPage   int // erzwungene Seitengröße, damit mehrere Seiten entstehen

	failPath  string // Pfad, dessen Seite failPage mit 500 antwortet
	failPage  int
	failCount int // wie oft fehlschlagen (0 = immer)
	send429   int // so viele 429 vor der nächsten Antwort
	afterPage func(f *fakeDiscogs, path string, page int)
	requests  []string

	releases      map[int64]map[string]any // /releases/{id}; fehlt = 404
	releaseStatus int                      // != 0: jede Release-Anfrage antwortet so
	releaseHits   map[int64]int
	writes        int
	srv           *httptest.Server

	// Schreiben: Fehler einspielen. writeFault gilt für die nächsten
	// writeFaultCount Schreibanfragen (0 = alle).
	//   drop-after:  Änderung ausführen, dann Verbindung ohne Antwort schließen
	//   drop-before: Verbindung schließen, ohne etwas zu ändern
	//   500, 429, 401, 404, 422: so antworten, ohne etwas zu ändern
	writeFault      string
	writeFaultCount int
	readFault       string // dasselbe für GET collection/releases/{r}
	readFaultCount  int
	readMissing404  bool // GET collection/releases/{r} ohne Exemplar antwortet 404 statt leerer Liste
	writeLog        []string
	writeBodies     []map[string]any
	beforeReply     func() // nach dem Ändern, vor der Antwort (ohne Sperre)
	noRateHeaders   bool   // keine X-Discogs-Ratelimit-Header (Massentests ohne Bremse)

	// Wie das echte Discogs: POST mit rating 0 antwortet 204 ohne Wirkung;
	// DELETE /releases/{r}/rating/{u} entfernt die Bewertung aller Exemplare
	// des Release. applyMode für angenommene Schreibanfragen:
	//   "":        sofort umsetzen
	//   "ignore":  angenommen (2xx), aber nicht übernommen
	//   "delayed": erst nach applyDelayReads weiteren Lesezugriffen auf
	//              collection/releases/{r} sichtbar
	applyMode       string
	applyDelayReads int
	// ignoreEmpty: Fehlermodus „leerer Feldwert angenommen, aber ignoriert“.
	// Standard wie das echte Discogs: ein leerer Wert leert das Feld.
	ignoreEmpty bool
	// afterFault: läuft nach einer eingespielten Fehlerantwort einer Schreibanfrage
	afterFault func(f *fakeDiscogs)
	// nextIID: instance_id für neu hinzugefügte Exemplare
	nextIID int64
	// addedIIDs: von POST …/releases/{r} angelegte instance_ids (in Reihenfolge)
	addedIIDs []int64
	delayed   []delayedWrite
	// wantEmptyApplies: Wantlist wie laut Forum: rating 0 und leere Notizen
	// nimmt Discogs an (2xx), setzt sie aber nicht um. true: sie wirken.
	wantEmptyApplies bool
	// wantMissingDefaults: POST /wants/{r} ohne notes oder rating setzt das
	// fehlende Feld auf den Standardwert ("" bzw. 0), wie es die Doku nahelegt.
	wantMissingDefaults bool
	// wantReadFault: Fehler für die nächsten Lesezugriffe auf die Wantlist
	// zeroRemainingOnWrite: Antwort auf Schreibanfragen meldet ein volles Fenster
	zeroRemainingOnWrite bool
	wantReadFault        string
	wantReadFaultCount   int
}

type delayedWrite struct {
	reads int
	apply func()
}

func newFakeDiscogs(t *testing.T) *fakeDiscogs {
	f := &fakeDiscogs{
		user:    "testsammler",
		perPage: 100,
		folders: []dcFolder{{ID: 0, Name: "All"}, {ID: 1, Name: "Uncategorized"}, {ID: 7, Name: "Regal"}},
		fields: []dcField{
			{ID: 1, Name: "Media Condition", Type: "dropdown", Position: 1, Options: []string{"Mint (M)", "Near Mint (NM or M-)", "Very Good Plus (VG+)", "Very Good (VG)"}},
			{ID: 2, Name: "Sleeve Condition", Type: "dropdown", Position: 2, Options: []string{"Mint (M)", "Very Good Plus (VG+)", "Very Good (VG)"}},
			{ID: 3, Name: "Notes", Type: "textarea", Position: 3, Lines: 3},
			{ID: 4, Name: "Farbe", Type: "textarea", Position: 4, Lines: 1},
		},
	}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDiscogs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Discogs token="+fakeDiscogsToken {
		f.mu.Unlock()
		http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	if !f.noRateHeaders {
		w.Header().Set("X-Discogs-Ratelimit", "60")
		w.Header().Set("X-Discogs-Ratelimit-Used", "1")
		w.Header().Set("X-Discogs-Ratelimit-Remaining", "59")
	}
	if f.send429 > 0 {
		f.send429--
		f.mu.Unlock()
		w.Header().Set("Retry-After", "0")
		http.Error(w, `{"message":"too many"}`, http.StatusTooManyRequests)
		return
	}
	if r.Method != http.MethodGet {
		f.writes++
		f.serveWrite(w, r) // gibt f.mu frei
		return
	}
	if rid, ok := f.matchReleaseInstances(r.URL.Path); ok {
		f.serveReleaseInstances(w, rid) // gibt f.mu frei
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	if f.failPath != "" && r.URL.Path == f.failPath && page == f.failPage {
		// failCount > 0: so oft fehlschlagen, 0: immer
		if f.failCount > 0 {
			f.failCount--
			if f.failCount == 0 {
				f.failPath = ""
			}
		}
		f.mu.Unlock()
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/releases/") {
		rid, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/releases/"), 10, 64)
		if f.releaseHits == nil {
			f.releaseHits = map[int64]int{}
		}
		f.releaseHits[rid]++
		rel, ok := f.releases[rid]
		status := f.releaseStatus
		f.mu.Unlock()
		if status != 0 {
			http.Error(w, `{"message":"fehler"}`, status)
			return
		}
		if !ok {
			http.Error(w, `{"message":"Release not found."}`, http.StatusNotFound)
			return
		}
		data, _ := json.Marshal(rel)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
		return
	}
	base := "/users/" + f.user + "/"
	var body any
	var after func()
	switch r.URL.Path {
	case base + "collection/folders":
		body = map[string]any{"folders": f.folders}
	case base + "collection/fields":
		body = map[string]any{"fields": f.fields}
	case base + "collection/folders/0/releases":
		items := make([]any, len(f.instances))
		for i := range f.instances {
			items[i] = f.instances[i]
		}
		body = f.paginate("releases", items, page)
		if f.afterPage != nil {
			path := r.URL.Path
			after = func() { f.afterPage(f, path, page) }
		}
	case base + "wants":
		if fault := takeFault(&f.wantReadFault, &f.wantReadFaultCount); fault != "" {
			f.mu.Unlock()
			if fault == "drop-before" {
				hijackClose(w)
				return
			}
			w.Header().Set("Retry-After", "0")
			http.Error(w, `{"message":"fehler"}`, faultStatus(fault))
			return
		}
		f.runDelayed()
		items := make([]any, len(f.wants))
		for i := range f.wants {
			items[i] = f.wants[i]
		}
		body = f.paginate("wants", items, page)
	default:
		f.mu.Unlock()
		http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		return
	}
	data, _ := json.Marshal(body)
	if after != nil {
		after()
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (f *fakeDiscogs) paginate(key string, items []any, page int) map[string]any {
	per := f.perPage
	pages := (len(items) + per - 1) / per
	if pages == 0 {
		pages = 1
	}
	start := (page - 1) * per
	end := start + per
	if start > len(items) {
		start = len(items)
	}
	if end > len(items) {
		end = len(items)
	}
	return map[string]any{
		"pagination": map[string]any{"page": page, "pages": pages, "per_page": per, "items": len(items)},
		key:          items[start:end],
	}
}

func (f *fakeDiscogs) set(fn func(f *fakeDiscogs)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeDiscogs) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writes
}

// fakeInstance baut ein Discogs-Exemplar.
func fakeInstance(iid, rid int64, artist, title string, added time.Time, media, sleeve, notes string) dcInstance {
	in := dcInstance{
		InstanceID: iid, ID: rid, FolderID: 1, Rating: 0,
		DateAdded: added.UTC().Format(time.RFC3339),
		Basic: dcBasic{
			ID: rid, MasterID: rid * 10, Title: title, Year: 1980,
			Thumb: fmt.Sprintf("https://img.example/%d-t.jpg", rid), Cover: fmt.Sprintf("https://img.example/%d.jpg", rid),
			Genres: []string{"Rock"}, Styles: []string{"Pop Rock"},
			Artists: []dcArtist{{Name: artist}},
			Labels:  []dcLabel{{Name: "Label " + strconv.FormatInt(rid, 10), Catno: "CAT-" + strconv.FormatInt(rid, 10)}},
			Formats: []discogsFormat{{Name: "Vinyl", Qty: "1", Descriptions: []string{"LP", "Album"}}},
		},
	}
	if media != "" {
		in.Notes = append(in.Notes, dcNote{FieldID: 1, Value: media})
	}
	if sleeve != "" {
		in.Notes = append(in.Notes, dcNote{FieldID: 2, Value: sleeve})
	}
	if notes != "" {
		in.Notes = append(in.Notes, dcNote{FieldID: 3, Value: notes})
	}
	return in
}

func fakeWant(rid int64, title, notes string, rating int) dcWant {
	return dcWant{
		ID: rid, Rating: rating, Notes: notes, DateAdded: "2024-01-02T03:04:05Z",
		Basic: dcBasic{ID: rid, Title: title, Year: 1999, Artists: []dcArtist{{Name: "Wunsch-Band"}},
			Formats: []discogsFormat{{Name: "Vinyl", Qty: "1", Descriptions: []string{"LP"}}}},
	}
}

func (f *fakeDiscogs) countPath(suffix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if strings.HasSuffix(r, suffix) {
			n++
		}
	}
	return n
}

func fakeRelease(rid int64, country string, tracks []string, edition string, barcode string) map[string]any {
	tl := []map[string]any{{"position": "", "type_": "heading", "title": "Seite A", "duration": ""}}
	for i, t := range tracks {
		tl = append(tl, map[string]any{"position": fmt.Sprintf("A%d", i+1), "type_": "track", "title": t, "duration": "3:00"})
	}
	return map[string]any{
		"id": rid, "title": fmt.Sprintf("Release %d", rid), "country": country, "year": 1977,
		"formats":     []map[string]any{{"name": "Vinyl", "qty": "1", "descriptions": []string{"LP", "Album"}, "text": edition}},
		"tracklist":   tl,
		"labels":      []map[string]any{{"name": "Label (2)", "catno": fmt.Sprintf("CAT %d", rid)}},
		"identifiers": []map[string]any{{"type": "Barcode", "value": barcode}, {"type": "Matrix / Runout", "value": fmt.Sprintf("MX-%d A1", rid)}},
	}
}

func (f *fakeDiscogs) releaseHitCount(rid int64) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.releaseHits[rid]
}

// --- Schreiben (Phase 3) ---

// takeFault liefert den einzuspielenden Fehler und zählt ihn herunter.
func takeFault(fault *string, count *int) string {
	if *fault == "" {
		return ""
	}
	f := *fault
	if *count > 0 {
		*count--
		if *count == 0 {
			*fault = ""
		}
	}
	return f
}

func hijackClose(w http.ResponseWriter) {
	if hj, ok := w.(http.Hijacker); ok {
		if c, _, err := hj.Hijack(); err == nil {
			_ = c.Close()
			return
		}
	}
	panic(http.ErrAbortHandler)
}

func faultStatus(f string) int {
	n, _ := strconv.Atoi(f)
	return n
}

func (f *fakeDiscogs) matchReleaseInstances(path string) (int64, bool) {
	pre := "/users/" + f.user + "/collection/releases/"
	if !strings.HasPrefix(path, pre) {
		return 0, false
	}
	rid, err := strconv.ParseInt(strings.TrimPrefix(path, pre), 10, 64)
	return rid, err == nil
}

// runDelayed: verzögerte Schreibanfragen nach weiteren Lesezugriffen umsetzen.
func (f *fakeDiscogs) runDelayed() {
	var still []delayedWrite
	for _, d := range f.delayed {
		if d.reads <= 0 {
			d.apply()
			continue
		}
		d.reads--
		still = append(still, d)
	}
	f.delayed = still
}

// serveReleaseInstances: GET /users/{u}/collection/releases/{r}
func (f *fakeDiscogs) serveReleaseInstances(w http.ResponseWriter, rid int64) {
	fault := takeFault(&f.readFault, &f.readFaultCount)
	f.runDelayed()
	var list []dcInstance
	for _, in := range f.instances {
		if in.ID == rid {
			list = append(list, in)
		}
	}
	missing404 := f.readMissing404
	f.mu.Unlock()
	switch {
	case fault == "drop-before" || fault == "drop-after":
		hijackClose(w)
		return
	case fault != "":
		w.Header().Set("Retry-After", "0")
		http.Error(w, `{"message":"fehler"}`, faultStatus(fault))
		return
	}
	if len(list) == 0 && missing404 {
		http.Error(w, `{"message":"The requested resource was not found."}`, http.StatusNotFound)
		return
	}
	if list == nil {
		list = []dcInstance{}
	}
	data, _ := json.Marshal(map[string]any{"pagination": map[string]any{"page": 1, "pages": 1, "items": len(list)}, "releases": list})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// serveWrite: POST /users/{u}/collection/folders/{f}/releases/{r}/instances/{i}
// ändert Bewertung oder Ordner. Andere Schreibanfragen werden nur gezählt.
func (f *fakeDiscogs) serveWrite(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.writeLog = append(f.writeLog, r.Method+" "+r.URL.Path)
	f.writeBodies = append(f.writeBodies, body)
	fault := takeFault(&f.writeFault, &f.writeFaultCount)
	switch fault {
	case "drop-before":
		f.mu.Unlock()
		hijackClose(w)
		return
	case "", "drop-after":
	default:
		if f.afterFault != nil {
			f.afterFault(f) // unter der Sperre: Zustand ändern, als wäre inzwischen etwas passiert
		}
		f.mu.Unlock()
		w.Header().Set("Retry-After", "0")
		http.Error(w, `{"message":"fehler"}`, faultStatus(fault))
		return
	}
	var user string
	var folder, rid, iid int64
	n, _ := fmt.Sscanf(r.URL.Path, "/users/%s", &user)
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/users/"+f.user+"/collection/folders/"), "/")
	status := http.StatusCreated
	var apply func()
	if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/releases/") {
		// DELETE /releases/{r}/rating/{u}: Bewertung je Release und Nutzer
		rp := strings.Split(strings.TrimPrefix(r.URL.Path, "/releases/"), "/")
		status = http.StatusNotFound
		if len(rp) == 3 && rp[1] == "rating" && rp[2] == f.user {
			rid, _ = strconv.ParseInt(rp[0], 10, 64)
			status = http.StatusNoContent
			apply = func() {
				for i := range f.instances {
					if f.instances[i].ID == rid {
						f.instances[i].Rating = 0
					}
				}
			}
		}
	}
	if n == 1 && r.Method == http.MethodPost && len(parts) == 5 && parts[1] == "releases" && parts[3] == "instances" {
		folder, _ = strconv.ParseInt(parts[0], 10, 64)
		rid, _ = strconv.ParseInt(parts[2], 10, 64)
		iid, _ = strconv.ParseInt(parts[4], 10, 64)
		status = http.StatusNotFound
		for i := range f.instances {
			in := &f.instances[i]
			if in.InstanceID != iid || in.ID != rid || int64(in.FolderID) != folder {
				continue
			}
			idx := i
			apply = func() {
				in := &f.instances[idx]
				// rating 0 nimmt Discogs an, setzt es aber nicht um.
				if v, ok := body["rating"].(float64); ok && v != 0 {
					in.Rating = int(v)
				}
				if v, ok := body["folder_id"].(float64); ok {
					in.FolderID = int(v)
				}
			}
			status = http.StatusNoContent
		}
	}
	if n == 1 && r.Method == http.MethodDelete && len(parts) == 5 && parts[1] == "releases" && parts[3] == "instances" {
		// DELETE …/folders/{f}/releases/{r}/instances/{i}: Exemplar entfernen
		folder, _ = strconv.ParseInt(parts[0], 10, 64)
		rid, _ = strconv.ParseInt(parts[2], 10, 64)
		iid, _ = strconv.ParseInt(parts[4], 10, 64)
		status = http.StatusNotFound
		for i := range f.instances {
			in := f.instances[i]
			if in.InstanceID == iid && in.ID == rid && int64(in.FolderID) == folder {
				status = http.StatusNoContent
				apply = func() {
					f.instances = slices.DeleteFunc(f.instances, func(x dcInstance) bool { return x.InstanceID == iid })
				}
			}
		}
	}
	var wantReply *dcWant
	if f.zeroRemainingOnWrite {
		w.Header().Set("X-Discogs-Ratelimit-Remaining", "0")
	}
	if wp := "/users/" + f.user + "/wants/"; strings.HasPrefix(r.URL.Path, wp) {
		// Wantlist: PUT hinzufügen, POST Notizen/Bewertung, DELETE entfernen
		rid, _ = strconv.ParseInt(strings.TrimPrefix(r.URL.Path, wp), 10, 64)
		idx := slices.IndexFunc(f.wants, func(w dcWant) bool { return w.Basic.ID == rid })
		setFields := func(wn *dcWant) {
			if f.wantMissingDefaults && r.Method == http.MethodPost {
				if _, ok := body["notes"]; !ok {
					wn.Notes = ""
				}
				if _, ok := body["rating"]; !ok {
					wn.Rating = 0
				}
			}
			if v, ok := body["notes"].(string); ok && (v != "" || f.wantEmptyApplies) {
				wn.Notes = v
			}
			if v, ok := body["rating"].(float64); ok && (v != 0 || f.wantEmptyApplies) {
				wn.Rating = int(v)
			}
		}
		switch r.Method {
		case http.MethodPut:
			status = http.StatusCreated
			nw := fakeWant(rid, fmt.Sprintf("Wunsch %d", rid), "", 0)
			if idx >= 0 {
				nw = f.wants[idx]
			}
			setFields(&nw)
			wantReply = &nw
			apply = func() {
				if i := slices.IndexFunc(f.wants, func(w dcWant) bool { return w.Basic.ID == rid }); i >= 0 {
					f.wants[i] = nw
				} else {
					f.wants = append(f.wants, nw)
				}
			}
		case http.MethodPost:
			status = http.StatusNotFound
			if idx >= 0 {
				status = http.StatusOK
				nw := f.wants[idx]
				setFields(&nw)
				wantReply = &nw
				apply = func() {
					if i := slices.IndexFunc(f.wants, func(w dcWant) bool { return w.Basic.ID == rid }); i >= 0 {
						f.wants[i] = nw
					}
				}
			}
		case http.MethodDelete:
			status = http.StatusNotFound
			if idx >= 0 {
				status = http.StatusNoContent
				apply = func() { f.wants = slices.DeleteFunc(f.wants, func(w dcWant) bool { return w.Basic.ID == rid }) }
			}
		}
	}
	var addedIID int64
	if n == 1 && r.Method == http.MethodPost && len(parts) == 3 && parts[1] == "releases" {
		// POST /users/{u}/collection/folders/{f}/releases/{r}: Exemplar hinzufügen
		folder, _ = strconv.ParseInt(parts[0], 10, 64)
		rid, _ = strconv.ParseInt(parts[2], 10, 64)
		if folder <= 0 {
			status = http.StatusUnprocessableEntity // Ordner 0 ist nicht erlaubt
		} else {
			if f.nextIID == 0 {
				f.nextIID = 9000
			}
			f.nextIID++
			addedIID = f.nextIID
			f.addedIIDs = append(f.addedIIDs, addedIID)
			status = http.StatusCreated
			newInst := fakeInstance(addedIID, rid, "Band", fmt.Sprintf("Release %d", rid), time.Now(), "", "", "")
			newInst.FolderID = int(folder)
			apply = func() { f.instances = append(f.instances, newInst) }
		}
	}
	if n == 1 && r.Method == http.MethodPost && len(parts) == 7 && parts[1] == "releases" && parts[3] == "instances" && parts[5] == "fields" {
		// POST …/instances/{i}/fields/{f} mit value
		folder, _ = strconv.ParseInt(parts[0], 10, 64)
		rid, _ = strconv.ParseInt(parts[2], 10, 64)
		iid, _ = strconv.ParseInt(parts[4], 10, 64)
		fid, _ := strconv.Atoi(parts[6])
		status = http.StatusNotFound
		var field *dcField
		for i := range f.fields {
			if f.fields[i].ID == fid {
				field = &f.fields[i]
			}
		}
		v, _ := body["value"].(string)
		for i := range f.instances {
			in := &f.instances[i]
			if field == nil || in.InstanceID != iid || in.ID != rid || int64(in.FolderID) != folder {
				continue
			}
			if field.Type == "dropdown" && v != "" && !slices.Contains(field.Options, v) {
				status = http.StatusUnprocessableEntity
				break
			}
			idx := i
			apply = func() {
				in := &f.instances[idx]
				if v == "" {
					if f.ignoreEmpty {
						return
					}
					// Leerer Wert leert das Feld (am echten Konto für Notizen festgestellt).
					in.Notes = slices.DeleteFunc(in.Notes, func(n dcNote) bool { return n.FieldID == fid })
					return
				}
				for j := range in.Notes {
					if in.Notes[j].FieldID == fid {
						in.Notes[j].Value = v
						return
					}
				}
				in.Notes = append(in.Notes, dcNote{FieldID: fid, Value: v})
			}
			status = http.StatusNoContent
		}
	}
	if apply != nil {
		switch f.applyMode {
		case "ignore":
		case "delayed":
			f.delayed = append(f.delayed, delayedWrite{reads: f.applyDelayReads, apply: apply})
		default:
			apply()
		}
	}
	hook := f.beforeReply
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if fault == "drop-after" {
		hijackClose(w)
		return
	}
	if status == http.StatusNotFound {
		http.Error(w, `{"message":"The requested resource was not found."}`, status)
		return
	}
	if status == http.StatusUnprocessableEntity {
		http.Error(w, `{"message":"Invalid value."}`, status)
		return
	}
	w.WriteHeader(status)
	if wantReply != nil {
		data, _ := json.Marshal(wantReply)
		_, _ = w.Write(data)
		return
	}
	if addedIID > 0 {
		_, _ = fmt.Fprintf(w, `{"instance_id": %d, "resource_url": "https://api.discogs.example/users/%s/collection/folders/%d/releases/%d/instances/%d"}`, addedIID, f.user, folder, rid, addedIID)
		return
	}
	if status != http.StatusNoContent {
		_, _ = w.Write([]byte(`{}`))
	}
}

func (f *fakeDiscogs) instance(iid int64) dcInstance {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, in := range f.instances {
		if in.InstanceID == iid {
			return in
		}
	}
	return dcInstance{}
}

func (f *fakeDiscogs) writeLines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writeLog...)
}
