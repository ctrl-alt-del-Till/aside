// Command fakediscogs ist ein nachgebauter Discogs-Server für die
// Browsertests (Playwright). Er spricht nie mit dem echten Discogs.
//
// Daten: 60 Releases in 20 Alben (je 3 Versionen über die Master-ID),
// jedes zehnte Release doppelt (66 Exemplare), 2 Wantlist-Einträge.
// Benutzer „e2e“, Token „e2e-token“.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	user  = "e2e"
	token = "e2e-token"
)

type release struct {
	ID, Master int64
	Album      int
	Artist     string
	Title      string
	Country    string
	Year       int
	Edition    string
	Catno      string
	Barcode    string
}

var releases []release

func init() {
	countries := []string{"Germany", "UK", "US"}
	editions := []string{"Red Translucent", "180 g", ""}
	for j := 1; j <= 60; j++ {
		album := (j + 2) / 3
		releases = append(releases, release{
			ID: int64(100000 + j), Master: int64(50000 + album), Album: album,
			Artist: fmt.Sprintf("Band %d", album), Title: fmt.Sprintf("Album %d", album),
			Country: countries[j%3], Year: 1970 + j%30, Edition: editions[j%3],
			Catno: fmt.Sprintf("CAT-%d", j), Barcode: fmt.Sprintf("40063813%05d", j),
		})
	}
}

func basic(r release) map[string]any {
	return map[string]any{
		"id": r.ID, "master_id": r.Master, "title": r.Title, "year": r.Year,
		"thumb": "", "cover_image": "",
		"genres": []string{"Rock"}, "styles": []string{"Pop Rock"},
		"artists": []map[string]any{{"name": r.Artist}},
		"labels":  []map[string]any{{"name": "Label " + strconv.Itoa(r.Album), "catno": r.Catno}},
		"formats": []map[string]any{{"name": "Vinyl", "qty": "1", "descriptions": []string{"LP", "Album"}, "text": r.Edition}},
	}
}

func instances() []map[string]any {
	var out []map[string]any
	iid := int64(900000)
	added := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	for j, r := range releases {
		n := 1
		if (j+1)%10 == 0 {
			n = 2 // Duplikat
		}
		for k := 0; k < n; k++ {
			iid++
			out = append(out, map[string]any{
				"instance_id": iid, "id": r.ID, "folder_id": 1, "rating": 0,
				"date_added": added.Add(time.Duration(j*24+k) * time.Hour).Format(time.RFC3339),
				"notes": []map[string]any{
					{"field_id": 1, "value": "Very Good Plus (VG+)"},
					{"field_id": 2, "value": "Very Good (VG)"},
				},
				"basic_information": basic(r),
			})
		}
	}
	return out
}

func detail(r release) map[string]any {
	b := basic(r)
	b["country"] = r.Country
	b["uri"] = fmt.Sprintf("https://www.discogs.com/release/%d", r.ID)
	b["tracklist"] = []map[string]any{
		{"position": "A1", "type_": "track", "title": fmt.Sprintf("Erster Song %d", r.Album), "duration": "3:10"},
		{"position": "A2", "type_": "track", "title": fmt.Sprintf("Zweiter Song %d", r.Album), "duration": "4:20"},
	}
	b["identifiers"] = []map[string]any{{"type": "Barcode", "value": r.Barcode}, {"type": "Matrix / Runout", "value": fmt.Sprintf("MX-%d A", r.ID)}}
	b["images"] = []any{}
	b["community"] = map[string]any{"have": 100, "want": 50}
	return b
}

func page(w http.ResponseWriter, r *http.Request, key string, items []map[string]any) {
	pg, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if pg < 1 {
		pg = 1
	}
	per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	if per < 1 {
		per = 50
	}
	pages := (len(items) + per - 1) / per
	if pages == 0 {
		pages = 1
	}
	start := (pg - 1) * per
	end := start + per
	if start > len(items) {
		start = len(items)
	}
	if end > len(items) {
		end = len(items)
	}
	writeJSON(w, map[string]any{"pagination": map[string]any{"page": pg, "pages": pages, "per_page": per, "items": len(items)}, key: items[start:end]})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Discogs-Ratelimit", "60")
	w.Header().Set("X-Discogs-Ratelimit-Remaining", "59")
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18093", "Adresse")
	flag.Parse()
	byID := map[int64]release{}
	for _, r := range releases {
		byID[r.ID] = r
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Discogs token="+token {
			http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		// Schreibanfragen gibt es in den Browsertests nie (off und dry-run).
		if r.Method != http.MethodGet {
			http.Error(w, `{"message":"nur lesen"}`, http.StatusMethodNotAllowed)
			return
		}
		p := r.URL.Path
		base := "/users/" + user + "/"
		switch {
		case p == "/oauth/identity":
			writeJSON(w, map[string]any{"username": user, "id": 1})
		case p == base+"collection/folders":
			writeJSON(w, map[string]any{"folders": []map[string]any{{"id": 0, "name": "All", "count": 66}, {"id": 1, "name": "Uncategorized", "count": 66}, {"id": 7, "name": "Regal", "count": 0}}})
		case p == base+"collection/fields":
			writeJSON(w, map[string]any{"fields": []map[string]any{
				{"id": 1, "name": "Media Condition", "type": "dropdown", "position": 1, "options": []string{"Very Good Plus (VG+)", "Very Good (VG)"}},
				{"id": 2, "name": "Sleeve Condition", "type": "dropdown", "position": 2, "options": []string{"Very Good Plus (VG+)", "Very Good (VG)"}},
				{"id": 3, "name": "Notes", "type": "textarea", "position": 3, "lines": 3},
			}})
		case p == base+"collection/folders/0/releases":
			page(w, r, "releases", instances())
		case strings.HasPrefix(p, base+"collection/releases/"):
			// Exemplare eines Release (Warteschlange liest vor dem Schreiben)
			id, _ := strconv.ParseInt(strings.TrimPrefix(p, base+"collection/releases/"), 10, 64)
			var list []map[string]any
			for _, in := range instances() {
				if in["id"] == id {
					list = append(list, in)
				}
			}
			writeJSON(w, map[string]any{"pagination": map[string]any{"page": 1, "pages": 1, "items": len(list)}, "releases": list})
		case p == base+"wants":
			var wants []map[string]any
			for _, rid := range []int64{100058, 100059} {
				rel := byID[rid]
				wants = append(wants, map[string]any{"id": rid, "rating": 0, "notes": "", "date_added": "2024-01-01T00:00:00Z", "basic_information": basic(rel)})
			}
			page(w, r, "wants", wants)
		case strings.HasPrefix(p, "/releases/"):
			id, _ := strconv.ParseInt(strings.TrimPrefix(p, "/releases/"), 10, 64)
			rel, ok := byID[id]
			if !ok {
				http.Error(w, `{"message":"Release not found."}`, http.StatusNotFound)
				return
			}
			writeJSON(w, detail(rel))
		case p == "/database/search":
			q := strings.ToLower(r.URL.Query().Get("q") + " " + r.URL.Query().Get("barcode") + " " + r.URL.Query().Get("catno"))
			var res []map[string]any
			for _, rel := range releases {
				hay := strings.ToLower(rel.Artist + " " + rel.Title + " " + rel.Barcode + " " + rel.Catno)
				ok := true
				for _, word := range strings.Fields(q) {
					if !strings.Contains(hay, word) {
						ok = false
					}
				}
				if ok {
					res = append(res, map[string]any{
						"id": rel.ID, "master_id": rel.Master, "title": rel.Artist + " - " + rel.Title, "year": strconv.Itoa(rel.Year),
						"country": rel.Country, "label": []string{"Label " + strconv.Itoa(rel.Album)}, "catno": rel.Catno,
						"barcode": []string{rel.Barcode}, "format": []string{"Vinyl", "LP", "Album"}, "type": "release",
					})
				}
			}
			writeJSON(w, map[string]any{"pagination": map[string]any{"page": 1, "pages": 1, "items": len(res)}, "results": res})
		default:
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		}
	})
	log.Printf("fakediscogs auf %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
