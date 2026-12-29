package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"
)

// Vollständiges Laden der Discogs-Daten eines Kontos.
//
// Ein Snapshot ist entweder vollständig oder der Lauf schlägt fehl:
//   - jede Seite muss fehlerfrei laden,
//   - die Summe der Einträge muss pagination.items entsprechen,
//   - keine instance_id darf doppelt vorkommen.
// Ändert sich die Sammlung während des Ladens, wird einmal neu geladen.

type dcArtist struct {
	Name string `json:"name"`
}

type dcLabel struct {
	Name  string `json:"name"`
	Catno string `json:"catno"`
}

type dcBasic struct {
	ID       int64           `json:"id"`
	MasterID int64           `json:"master_id"`
	Title    string          `json:"title"`
	Year     int             `json:"year"`
	Thumb    string          `json:"thumb"`
	Cover    string          `json:"cover_image"`
	Genres   []string        `json:"genres"`
	Styles   []string        `json:"styles"`
	Artists  []dcArtist      `json:"artists"`
	Labels   []dcLabel       `json:"labels"`
	Formats  []discogsFormat `json:"formats"`
}

type dcNote struct {
	FieldID int    `json:"field_id"`
	Value   string `json:"value"`
}

type dcInstance struct {
	InstanceID int64    `json:"instance_id"`
	ID         int64    `json:"id"`
	FolderID   int      `json:"folder_id"`
	Rating     int      `json:"rating"`
	DateAdded  string   `json:"date_added"`
	Notes      []dcNote `json:"notes"`
	Basic      dcBasic  `json:"basic_information"`
}

type dcWant struct {
	ID        int64   `json:"id"`
	Rating    int     `json:"rating"`
	Notes     string  `json:"notes"`
	DateAdded string  `json:"date_added"`
	Basic     dcBasic `json:"basic_information"`
}

type dcField struct {
	ID       int      `json:"id"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Options  []string `json:"options"`
	Lines    int      `json:"lines"`
	Position int      `json:"position"`
	Public   bool     `json:"public"`
}

type dcFolder struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type dcPagination struct {
	Page    int `json:"page"`
	Pages   int `json:"pages"`
	PerPage int `json:"per_page"`
	Items   int `json:"items"`
}

type discogsSnapshot struct {
	FetchedAt time.Time
	Instances []dcInstance
	Folders   []dcFolder
	Fields    []dcField
	Wants     []dcWant
}

// errDiscogsInconsistent: Seiten passen nicht zusammen (Sammlung hat sich beim Laden geändert).
var errDiscogsInconsistent = errCode("discogs_inconsistent", "Discogs-Daten unvollständig oder während des Ladens geändert")

const discogsMaxPages = 100

// fetchAllPages lädt alle Seiten einer Liste (Schlüssel listKey) und prüft die Summe.
func (a *App) fetchAllPages(ctx context.Context, da discogsAuth, endpoint, listKey string) ([]json.RawMessage, error) {
	var all []json.RawMessage
	total := -1
	for page := 1; ; page++ {
		if page > discogsMaxPages {
			return nil, fmt.Errorf("mehr als %d Seiten bei Discogs", discogsMaxPages)
		}
		sep := "?"
		if strings.Contains(endpoint, "?") {
			sep = "&"
		}
		var resp map[string]json.RawMessage
		if err := a.discogsGetJSON(ctx, fmt.Sprintf("%s%sper_page=100&page=%d", endpoint, sep, page), da, &resp); err != nil {
			return nil, err
		}
		var pg dcPagination
		if err := json.Unmarshal(resp["pagination"], &pg); err != nil {
			return nil, wrapCode("discogs_bad_response", "Seitenangaben von Discogs fehlen", err)
		}
		var items []json.RawMessage
		if raw, ok := resp[listKey]; ok && string(raw) != "null" {
			if err := json.Unmarshal(raw, &items); err != nil {
				return nil, fmt.Errorf("Liste %s von Discogs nicht lesbar: %w", listKey, err)
			}
		}
		if total < 0 {
			total = pg.Items
		} else if pg.Items != total {
			return nil, errDiscogsInconsistent
		}
		all = append(all, items...)
		if page >= pg.Pages || len(items) == 0 {
			break
		}
	}
	if total < 0 || len(all) != total {
		return nil, errDiscogsInconsistent
	}
	return all, nil
}

func (a *App) fetchInstances(ctx context.Context, da discogsAuth) ([]dcInstance, error) {
	ep := fmt.Sprintf("%s/users/%s/collection/folders/0/releases?sort=added&sort_order=desc", discogsAPIBase, url.PathEscape(da.DiscogsUser))
	raws, err := a.fetchAllPages(ctx, da, ep, "releases")
	if err != nil {
		return nil, err
	}
	out := make([]dcInstance, 0, len(raws))
	seen := make(map[int64]bool, len(raws))
	for _, r := range raws {
		var in dcInstance
		if err := json.Unmarshal(r, &in); err != nil {
			return nil, wrapCode("discogs_bad_response", "Exemplar von Discogs nicht lesbar", err)
		}
		if in.InstanceID <= 0 || in.ID <= 0 {
			return nil, errCode("discogs_bad_instance", "Exemplar von Discogs ohne instance_id oder Release-ID")
		}
		if seen[in.InstanceID] {
			return nil, errDiscogsInconsistent // doppelt zwischen den Seiten
		}
		seen[in.InstanceID] = true
		if in.Basic.ID == 0 {
			in.Basic.ID = in.ID
		}
		out = append(out, in)
	}
	return out, nil
}

func (a *App) fetchWants(ctx context.Context, da discogsAuth) ([]dcWant, error) {
	ep := fmt.Sprintf("%s/users/%s/wants", discogsAPIBase, url.PathEscape(da.DiscogsUser))
	raws, err := a.fetchAllPages(ctx, da, ep, "wants")
	if err != nil {
		return nil, err
	}
	out := make([]dcWant, 0, len(raws))
	seen := map[int64]bool{}
	for _, r := range raws {
		var wnt dcWant
		if err := json.Unmarshal(r, &wnt); err != nil {
			return nil, fmt.Errorf("Wantlist-Eintrag von Discogs nicht lesbar: %w", err)
		}
		if wnt.Basic.ID == 0 {
			wnt.Basic.ID = wnt.ID
		}
		if wnt.Basic.ID <= 0 {
			return nil, errors.New("Wantlist-Eintrag ohne Release-ID")
		}
		if seen[wnt.Basic.ID] {
			return nil, errDiscogsInconsistent
		}
		seen[wnt.Basic.ID] = true
		out = append(out, wnt)
	}
	return out, nil
}

// withRetryOnce wiederholt fn einmal, wenn die Daten inkonsistent waren.
func withRetryOnce[T any](what string, fn func() (T, error)) (T, error) {
	v, err := fn()
	if errors.Is(err, errDiscogsInconsistent) {
		log.Printf("Discogs-Abgleich: %s während des Ladens geändert, lade neu", what)
		v, err = fn()
	}
	return v, err
}

// fetchDiscogsSnapshot lädt Ordner, Felder, alle Exemplare und die Wantlist.
func (a *App) fetchDiscogsSnapshot(ctx context.Context, da discogsAuth) (*discogsSnapshot, error) {
	if da.DiscogsUser == "" || (da.Mode != "oauth" && da.Mode != "user_token") {
		return nil, errCode("discogs_not_connected", "Discogs ist nicht verbunden")
	}
	snap := &discogsSnapshot{}
	user := url.PathEscape(da.DiscogsUser)

	var folders struct {
		Folders []dcFolder `json:"folders"`
	}
	if err := a.discogsGetJSON(ctx, fmt.Sprintf("%s/users/%s/collection/folders", discogsAPIBase, user), da, &folders); err != nil {
		return nil, err
	}
	snap.Folders = folders.Folders

	var fields struct {
		Fields []dcField `json:"fields"`
	}
	if err := a.discogsGetJSON(ctx, fmt.Sprintf("%s/users/%s/collection/fields", discogsAPIBase, user), da, &fields); err != nil {
		return nil, err
	}
	snap.Fields = fields.Fields

	inst, err := withRetryOnce("Sammlung", func() ([]dcInstance, error) { return a.fetchInstances(ctx, da) })
	if err != nil {
		return nil, err
	}
	snap.Instances = inst

	wants, err := withRetryOnce("Wantlist", func() ([]dcWant, error) { return a.fetchWants(ctx, da) })
	if err != nil {
		return nil, err
	}
	snap.Wants = wants
	snap.FetchedAt = time.Now()
	return snap, nil
}
