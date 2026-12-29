package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
)

// Fotodateien liegen immer unter <user_id>/<photo_id>.<jpg|png|webp> im
// Upload-Ordner. Diese Datei ist die einzige Stelle, die Dateinamen prüft:
// beim Einspielen einer Sicherung, beim Zurückholen aus dem Papierkorb, beim
// Ausliefern und beim Löschen. Die Datenbank erzwingt dasselbe Muster
// (item_photos_filename_check in db.go).

var photoNameRe = regexp.MustCompile(`^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.(jpg|png|webp)$`)

var errPhotoName = errors.New("ungültiger Foto-Dateiname")

// validPhotoName: name gehört zu genau diesem Konto und diesem Foto.
func validPhotoName(uid, photoID, name string) bool {
	m := photoNameRe.FindStringSubmatch(name)
	return m != nil && m[1] == strings.ToLower(uid) && m[2] == strings.ToLower(photoID)
}

// photoNameAllowed: wie validPhotoName, ein leerer Name (Upload läuft noch)
// ist erlaubt, wird aber nie ausgeliefert.
func photoNameAllowed(uid, photoID, name string) bool {
	return name == "" || validPhotoName(uid, photoID, name)
}

// openPhotoFile öffnet eine Fotodatei innerhalb des Upload-Ordners.
func (a *App) openPhotoFile(uid, photoID, name string) (*os.File, os.FileInfo, error) {
	if !validPhotoName(uid, photoID, name) {
		return nil, nil, errPhotoName
	}
	root, err := os.OpenRoot(a.cfg.UploadsDir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, os.ErrNotExist
	}
	return f, st, nil
}

// removePhotoFile löscht eine Fotodatei innerhalb des Upload-Ordners.
func (a *App) removePhotoFile(uid, photoID, name string) error {
	if !validPhotoName(uid, photoID, name) {
		return errPhotoName
	}
	root, err := os.OpenRoot(a.cfg.UploadsDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(name)
}

// servePhotoFile liefert eine Fotodatei aus oder antwortet mit 404.
func (a *App) servePhotoFile(w http.ResponseWriter, r *http.Request, uid, photoID, name string) {
	f, st, err := a.openPhotoFile(uid, photoID, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// sanitizePhotoRows setzt user_id und (falls angegeben) item_id selbst und
// prüft id und Dateiname jeder Foto-Zeile. Genutzt für Sicherungen und den
// Papierkorb.
func sanitizePhotoRows(uid, itemID string, rows []map[string]json.RawMessage) error {
	for _, r := range rows {
		var id, name string
		if err := json.Unmarshal(r["id"], &id); err != nil || id == "" {
			return errCode("photo_row_invalid", "Foto-Zeile ohne gültige ID")
		}
		if raw, ok := r["filename"]; ok && string(raw) != "null" {
			if err := json.Unmarshal(raw, &name); err != nil {
				return errCode("photo_row_invalid", "Foto-Zeile mit ungültigem Dateinamen")
			}
		}
		if !photoNameAllowed(uid, id, name) {
			return errCode("photo_name_invalid", "Ungültiger Foto-Dateiname: "+name, "file", name)
		}
		r["user_id"], _ = json.Marshal(uid)
		if itemID != "" {
			r["item_id"], _ = json.Marshal(itemID)
		}
	}
	return nil
}

// stripForeignPlaylistItems entfernt aus den Playlists eines Kontos alle
// Exemplar-IDs, die einem anderen Konto gehören. IDs gelöschter Exemplare
// bleiben unverändert.
func stripForeignPlaylistItems(ctx context.Context, db dbConn, uid string) error {
	_, err := db.Exec(ctx, `
		UPDATE playlists p SET item_ids = (
			SELECT COALESCE(jsonb_agg(e.v ORDER BY e.n), '[]'::jsonb)
			FROM jsonb_array_elements(p.item_ids) WITH ORDINALITY AS e(v, n)
			WHERE NOT EXISTS (SELECT 1 FROM collection_items c WHERE c.id::text = e.v #>> '{}' AND c.user_id <> p.user_id))
		WHERE p.user_id = $1 AND jsonb_typeof(p.item_ids) = 'array' AND EXISTS (
			SELECT 1 FROM jsonb_array_elements(p.item_ids) e(v)
			JOIN collection_items c ON c.id::text = e.v #>> '{}' AND c.user_id <> p.user_id)`, uid)
	return err
}
