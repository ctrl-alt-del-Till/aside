package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	writes    int
	srv       *httptest.Server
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
	w.Header().Set("X-Discogs-Ratelimit", "60")
	w.Header().Set("X-Discogs-Ratelimit-Used", "1")
	w.Header().Set("X-Discogs-Ratelimit-Remaining", "59")
	if f.send429 > 0 {
		f.send429--
		f.mu.Unlock()
		w.Header().Set("Retry-After", "0")
		http.Error(w, `{"message":"too many"}`, http.StatusTooManyRequests)
		return
	}
	if r.Method != http.MethodGet {
		f.writes++
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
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
