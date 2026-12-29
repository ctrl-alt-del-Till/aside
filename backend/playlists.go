package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

func (a *App) handleListPlaylists(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	rows, err := a.db.Query(r.Context(), `
		SELECT id, name, COALESCE(description, ''), COALESCE(kind, 'manual'),
		       COALESCE(item_ids, '[]'::jsonb), COALESCE(filter_json, '{}'::jsonb),
		       created_at, updated_at
		FROM playlists
		WHERE user_id = $1
		ORDER BY LOWER(name) ASC, created_at ASC
	`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "playlists_load_failed", "Failed to load playlists")
		return
	}
	defer rows.Close()

	list := make([]Playlist, 0)
	for rows.Next() {
		var p Playlist
		var itemsRaw, filterRaw []byte
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.Kind, &itemsRaw, &filterRaw, &p.CreatedAt, &p.UpdatedAt); err != nil {
			continue
		}
		_ = json.Unmarshal(itemsRaw, &p.ItemIDs)
		if p.ItemIDs == nil {
			p.ItemIDs = []string{}
		}
		if len(filterRaw) > 0 && string(filterRaw) != "{}" && string(filterRaw) != "null" {
			p.Filter = json.RawMessage(filterRaw)
		}
		list = append(list, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlists": list})
}

func (a *App) handleCreatePlaylist(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Kind        string          `json:"kind"`
		ItemIDs     []string        `json:"item_ids"`
		Filter      json.RawMessage `json:"filter"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "playlist_name_required", "Playlist name is required")
		return
	}
	kind := "manual"
	if req.Kind == "smart" {
		kind = "smart"
	}
	itemIDs, err := dropForeignItemIDs(r.Context(), a.db, uid, dedupeStrings(req.ItemIDs))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "playlist_save_failed", "Failed to create playlist")
		return
	}
	itemsBytes, _ := json.Marshal(itemIDs)
	filterStr := "{}"
	if kind == "smart" && len(req.Filter) > 0 && json.Valid(req.Filter) {
		filterStr = string(req.Filter)
	}

	var p Playlist
	var itemsRaw, filterRaw []byte
	err = a.db.QueryRow(r.Context(), `
		INSERT INTO playlists (user_id, name, description, kind, item_ids, filter_json)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb)
		RETURNING id, name, description, kind, item_ids, filter_json, created_at, updated_at
	`, uid, name, strings.TrimSpace(req.Description), kind, string(itemsBytes), filterStr).Scan(
		&p.ID, &p.Name, &p.Description, &p.Kind, &itemsRaw, &filterRaw, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "playlist_save_failed", "Failed to create playlist")
		return
	}
	_ = json.Unmarshal(itemsRaw, &p.ItemIDs)
	if p.ItemIDs == nil {
		p.ItemIDs = []string{}
	}
	if len(filterRaw) > 0 && string(filterRaw) != "{}" && string(filterRaw) != "null" {
		p.Filter = json.RawMessage(filterRaw)
	}
	writeJSON(w, http.StatusCreated, p)
}

func (a *App) handleUpdatePlaylist(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	var req struct {
		Name        *string         `json:"name"`
		Description *string         `json:"description"`
		Kind        *string         `json:"kind"`
		ItemIDs     *[]string       `json:"item_ids"`
		Filter      json.RawMessage `json:"filter"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON payload")
		return
	}

	var p Playlist
	var itemsRaw, filterRaw []byte
	err := a.db.QueryRow(r.Context(), `
		SELECT id, name, COALESCE(description, ''), COALESCE(kind, 'manual'),
		       COALESCE(item_ids, '[]'::jsonb), COALESCE(filter_json, '{}'::jsonb),
		       created_at, updated_at
		FROM playlists WHERE id = $1 AND user_id = $2
	`, id, uid).Scan(&p.ID, &p.Name, &p.Description, &p.Kind, &itemsRaw, &filterRaw, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		writeError(w, http.StatusNotFound, "playlist_not_found", "Playlist not found")
		return
	}
	_ = json.Unmarshal(itemsRaw, &p.ItemIDs)
	if p.ItemIDs == nil {
		p.ItemIDs = []string{}
	}

	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			writeError(w, http.StatusBadRequest, "playlist_name_required", "Playlist name cannot be empty")
			return
		}
		p.Name = trimmed
	}
	if req.Description != nil {
		p.Description = strings.TrimSpace(*req.Description)
	}
	if req.Kind != nil {
		if *req.Kind == "manual" || *req.Kind == "smart" {
			p.Kind = *req.Kind
		}
	}
	if req.ItemIDs != nil {
		ids, err := dropForeignItemIDs(r.Context(), a.db, uid, dedupeStrings(*req.ItemIDs))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "playlist_save_failed", "Failed to update playlist")
			return
		}
		p.ItemIDs = ids
	}
	filterStr := string(filterRaw)
	if filterStr == "" {
		filterStr = "{}"
	}
	if len(req.Filter) > 0 && json.Valid(req.Filter) {
		filterStr = string(req.Filter)
	}
	if p.Kind == "manual" {
		filterStr = "{}"
	}

	itemsBytes, _ := json.Marshal(p.ItemIDs)
	err = a.db.QueryRow(r.Context(), `
		UPDATE playlists
		SET name = $1, description = $2, kind = $3, item_ids = $4::jsonb, filter_json = $5::jsonb, updated_at = NOW()
		WHERE id = $6 AND user_id = $7
		RETURNING id, name, description, kind, item_ids, filter_json, created_at, updated_at
	`, p.Name, p.Description, p.Kind, string(itemsBytes), filterStr, id, uid).Scan(
		&p.ID, &p.Name, &p.Description, &p.Kind, &itemsRaw, &filterRaw, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "playlist_save_failed", "Failed to update playlist")
		return
	}
	_ = json.Unmarshal(itemsRaw, &p.ItemIDs)
	if p.ItemIDs == nil {
		p.ItemIDs = []string{}
	}
	if len(filterRaw) > 0 && string(filterRaw) != "{}" && string(filterRaw) != "null" {
		p.Filter = json.RawMessage(filterRaw)
	}
	writeJSON(w, http.StatusOK, p)
}

func (a *App) handleDeletePlaylist(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	tag, err := a.db.Exec(r.Context(), `DELETE FROM playlists WHERE id = $1 AND user_id = $2`, id, uid)
	if err != nil || tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "playlist_not_found", "Playlist not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (a *App) handleAddPlaylistItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	itemID := r.PathValue("itemId")
	a.mutatePlaylistItem(w, r, uid, id, itemID, true)
}

func (a *App) handleRemovePlaylistItem(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	itemID := r.PathValue("itemId")
	a.mutatePlaylistItem(w, r, uid, id, itemID, false)
}

func (a *App) mutatePlaylistItem(w http.ResponseWriter, r *http.Request, uid, id, itemID string, add bool) {
	var p Playlist
	var itemsRaw, filterRaw []byte
	err := a.db.QueryRow(r.Context(), `
		SELECT id, name, COALESCE(description, ''), COALESCE(kind, 'manual'),
		       COALESCE(item_ids, '[]'::jsonb), COALESCE(filter_json, '{}'::jsonb),
		       created_at, updated_at
		FROM playlists WHERE id = $1 AND user_id = $2
	`, id, uid).Scan(&p.ID, &p.Name, &p.Description, &p.Kind, &itemsRaw, &filterRaw, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		writeError(w, http.StatusNotFound, "playlist_not_found", "Playlist not found")
		return
	}
	if p.Kind != "manual" {
		writeError(w, http.StatusBadRequest, "playlist_smart_manual", "Cannot manually add/remove items on a smart playlist")
		return
	}
	_ = json.Unmarshal(itemsRaw, &p.ItemIDs)
	if p.ItemIDs == nil {
		p.ItemIDs = []string{}
	}
	if add {
		var own bool
		_ = a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM collection_items WHERE id::text = $1 AND user_id = $2)`, itemID, uid).Scan(&own)
		if !own {
			writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
			return
		}
	}

	next := make([]string, 0, len(p.ItemIDs)+1)
	found := false
	for _, existing := range p.ItemIDs {
		if existing == itemID {
			found = true
			if add {
				next = append(next, existing)
			}
			continue
		}
		next = append(next, existing)
	}
	if add && !found {
		next = append(next, itemID)
	}

	itemsBytes, _ := json.Marshal(next)
	err = a.db.QueryRow(r.Context(), `
		UPDATE playlists SET item_ids = $1::jsonb, updated_at = NOW()
		WHERE id = $2 AND user_id = $3
		RETURNING updated_at
	`, string(itemsBytes), id, uid).Scan(&p.UpdatedAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "playlist_save_failed", "Failed to update playlist")
		return
	}
	p.ItemIDs = next
	if len(filterRaw) > 0 && string(filterRaw) != "{}" && string(filterRaw) != "null" {
		p.Filter = json.RawMessage(filterRaw)
	}
	writeJSON(w, http.StatusOK, p)
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

// dropForeignItemIDs entfernt Exemplar-IDs, die einem anderen Konto gehören.
// IDs gelöschter Exemplare bleiben erhalten.
func dropForeignItemIDs(ctx context.Context, db dbConn, uid string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return ids, nil
	}
	rows, err := db.Query(ctx, `SELECT id::text FROM collection_items WHERE id::text = ANY($1) AND user_id <> $2`, ids, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	foreign := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		foreign[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !foreign[strings.ToLower(id)] {
			out = append(out, id)
		}
	}
	return out, nil
}
