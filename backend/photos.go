package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type ItemPhoto struct {
	ID          string    `json:"id"`
	ItemID      string    `json:"item_id"`
	URL         string    `json:"url"`
	Caption     string    `json:"caption"`
	IsSignature bool      `json:"is_signature"`
	CreatedAt   time.Time `json:"created_at"`
}

type UserPhotoSummary struct {
	ID          string    `json:"id"`
	ItemID      string    `json:"item_id"`
	URL         string    `json:"url"`
	Caption     string    `json:"caption"`
	IsSignature bool      `json:"is_signature"`
	CreatedAt   time.Time `json:"created_at"`
	Artist      string    `json:"artist"`
	Title       string    `json:"title"`
	ReleaseYear *int      `json:"release_year,omitempty"`
	MediaType   string    `json:"media_type"`
}

func (a *App) handleListAllPhotos(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	rows, err := a.db.Query(r.Context(), `
		SELECT p.id, p.item_id, COALESCE(p.caption,''), p.is_signature, p.created_at,
		       c.artist, c.title, c.release_year, c.media_type
		FROM item_photos p
		JOIN collection_items c ON c.id = p.item_id
		WHERE p.user_id = $1
		ORDER BY p.created_at DESC
	`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "photos_load_failed", "Failed to load photos")
		return
	}
	defer rows.Close()

	photos := make([]UserPhotoSummary, 0)
	for rows.Next() {
		var p UserPhotoSummary
		if rows.Scan(&p.ID, &p.ItemID, &p.Caption, &p.IsSignature, &p.CreatedAt,
			&p.Artist, &p.Title, &p.ReleaseYear, &p.MediaType) == nil {
			p.URL = "/api/photos/" + p.ID
			photos = append(photos, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"photos": photos})
}

func (a *App) handleListPhotos(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	itemID := r.PathValue("id")

	var own bool
	if err := a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM collection_items WHERE id::text = $1 AND user_id = $2)`, itemID, uid).Scan(&own); err != nil || !own {
		writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
		return
	}

	rows, err := a.db.Query(r.Context(), `
		SELECT id, item_id, COALESCE(caption,''), is_signature, created_at
		FROM item_photos
		WHERE item_id = $1 AND user_id = $2
		ORDER BY created_at ASC
	`, itemID, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "photos_load_failed", "Failed to load photos")
		return
	}
	defer rows.Close()

	photos := make([]ItemPhoto, 0)
	for rows.Next() {
		var p ItemPhoto
		if rows.Scan(&p.ID, &p.ItemID, &p.Caption, &p.IsSignature, &p.CreatedAt) == nil {
			p.URL = "/api/photos/" + p.ID
			photos = append(photos, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"photos": photos})
}

func (a *App) handleUploadPhoto(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	itemID := r.PathValue("id")

	// Verify ownership of the record
	var exists bool
	if err := a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM collection_items WHERE id = $1 AND user_id = $2)`, itemID, uid).Scan(&exists); err != nil || !exists {
		writeError(w, http.StatusNotFound, "record_not_found", "Record not found")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 10<<20) // 10 MB cap
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "photo_too_large", "Photo too large (max 10 MB)")
		return
	}

	file, _, err := r.FormFile("photo")
	if err != nil {
		writeError(w, http.StatusBadRequest, "photo_missing", "Missing photo file")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, 10<<20))
	if err != nil || len(data) == 0 {
		writeError(w, http.StatusBadRequest, "photo_missing", "Empty photo file")
		return
	}

	mimeType := http.DetectContentType(data)
	var ext string
	switch mimeType {
	case "image/jpeg":
		ext = ".jpg"
	case "image/png":
		ext = ".png"
	case "image/webp":
		ext = ".webp"
	default:
		writeError(w, http.StatusBadRequest, "photo_format", "Unsupported image format (use JPEG, PNG, or WebP)")
		return
	}

	caption := strings.TrimSpace(r.FormValue("caption"))
	if len(caption) > 200 {
		caption = caption[:200]
	}
	isSig := r.FormValue("is_signature") == "true" || r.FormValue("is_signature") == "1"

	var photoID string
	var createdAt time.Time
	err = a.db.QueryRow(r.Context(), `
		INSERT INTO item_photos (item_id, user_id, filename, caption, is_signature)
		VALUES ($1, $2, '', $3, $4)
		RETURNING id, created_at
	`, itemID, uid, caption, isSig).Scan(&photoID, &createdAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "photo_save_failed", "Failed to create photo record")
		return
	}

	relName := filepath.Join(uid, photoID+ext)
	fullPath := filepath.Join(a.cfg.UploadsDir, relName)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0750); err != nil {
		_, _ = a.db.Exec(r.Context(), `DELETE FROM item_photos WHERE id = $1`, photoID)
		writeError(w, http.StatusInternalServerError, "photo_save_failed", "Failed to prepare upload directory")
		return
	}
	if err := os.WriteFile(fullPath, data, 0640); err != nil {
		_, _ = a.db.Exec(r.Context(), `DELETE FROM item_photos WHERE id = $1`, photoID)
		writeError(w, http.StatusInternalServerError, "photo_save_failed", "Failed to save photo")
		return
	}

	_, _ = a.db.Exec(r.Context(), `UPDATE item_photos SET filename = $1 WHERE id = $2`, relName, photoID)

	writeJSON(w, http.StatusCreated, ItemPhoto{
		ID:          photoID,
		ItemID:      itemID,
		URL:         "/api/photos/" + photoID,
		Caption:     caption,
		IsSignature: isSig,
		CreatedAt:   createdAt,
	})
}

func (a *App) handleServePhoto(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	photoID := r.PathValue("photoId")

	var dbID, relName string
	err := a.db.QueryRow(r.Context(), `SELECT id::text, filename FROM item_photos WHERE id = $1 AND user_id = $2`, photoID, uid).Scan(&dbID, &relName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		writeError(w, http.StatusInternalServerError, "photo_load_failed", "Failed to load photo")
		return
	}
	a.servePhotoFile(w, r, uid, dbID, relName)
}

func (a *App) handleUpdatePhoto(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	photoID := r.PathValue("photoId")

	var req struct {
		Caption     *string `json:"caption"`
		IsSignature *bool   `json:"is_signature"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request body")
		return
	}
	var caption *string
	if req.Caption != nil {
		c := strings.TrimSpace(*req.Caption)
		if len(c) > 200 {
			c = c[:200]
		}
		caption = &c
	}

	var p ItemPhoto
	err := a.db.QueryRow(r.Context(), `
		UPDATE item_photos
		SET caption = COALESCE($1, caption),
		    is_signature = COALESCE($2, is_signature)
		WHERE id = $3 AND user_id = $4
		RETURNING id, item_id, COALESCE(caption,''), is_signature, created_at
	`, caption, req.IsSignature, photoID, uid).Scan(&p.ID, &p.ItemID, &p.Caption, &p.IsSignature, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "photo_not_found", "Photo not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "photo_save_failed", "Failed to update photo")
		return
	}
	p.URL = "/api/photos/" + p.ID
	writeJSON(w, http.StatusOK, p)
}

func (a *App) handleDeletePhoto(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	photoID := r.PathValue("photoId")

	var dbID, relName string
	err := a.db.QueryRow(r.Context(), `DELETE FROM item_photos WHERE id = $1 AND user_id = $2 RETURNING id::text, filename`, photoID, uid).Scan(&dbID, &relName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "photo_not_found", "Photo not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "photo_delete_failed", "Failed to delete photo")
		return
	}
	if relName != "" {
		_ = a.removePhotoFile(uid, dbID, relName)
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// allowedImageHost: Bild-Proxy nur für Cover von Discogs und dem Cover Art Archive.
func allowedImageHost(host string) bool {
	host = strings.ToLower(host)
	return host == "i.discogs.com" || host == "st.discogs.com" ||
		host == "coverartarchive.org" || strings.HasSuffix(host, ".archive.org")
}

// proxyImageTypes: erlaubte Bildformate (kein SVG, kein HTML).
var proxyImageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true}

func (a *App) handleImageProxy(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil {
		writeError(w, http.StatusBadRequest, "image_url_invalid", "Invalid image URL")
		return
	}
	if !allowedImageHost(parsed.Hostname()) || (parsed.Port() != "" && parsed.Port() != "443") {
		writeError(w, http.StatusForbidden, "image_host_forbidden", "Image host not allowed")
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, parsed.String(), nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request")
		return
	}
	req.Header.Set("User-Agent", a.cfg.DiscogsUserAgent)
	// Weiterleitungen nur zu erlaubten Hosts über https, höchstens drei.
	client := *a.httpClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 3 || next.URL.Scheme != "https" || !allowedImageHost(next.URL.Hostname()) ||
			(next.URL.Port() != "" && next.URL.Port() != "443") {
			return errors.New("Weiterleitung zu nicht erlaubter Adresse")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "image_fetch_failed", "Could not fetch image")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, "image_fetch_failed", "Could not fetch image")
		return
	}
	declared, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	head := make([]byte, 512)
	n, _ := io.ReadFull(resp.Body, head)
	head = head[:n]
	sniffed := http.DetectContentType(head)
	if !proxyImageTypes[declared] || !proxyImageTypes[sniffed] {
		writeError(w, http.StatusBadGateway, "image_fetch_failed", "Upstream did not return an image")
		return
	}
	w.Header().Set("Content-Type", sniffed)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", mediaCSP)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(head)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
}
