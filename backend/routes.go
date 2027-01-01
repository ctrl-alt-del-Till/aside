package main

import (
	"net/http"
	"strings"
	"time"
)

// Zugriffsklassen der API-Routen. TestRouteAccess fragt jede Route ohne
// Anmeldung und mit fremdem Konto ab und scheitert bei Routen, die dort
// nicht eingeordnet sind.
type routeAccess string

const (
	accessPublic routeAccess = "public" // ohne Anmeldung erreichbar
	accessAuth   routeAccess = "auth"   // Anmeldung nötig, nur eigene Daten
	accessAdmin  routeAccess = "admin"  // Anmeldung und Admin-Rechte nötig
)

type routeInfo struct {
	Pattern string
	Access  routeAccess
}

type router struct {
	a      *App
	mux    *http.ServeMux
	routes []routeInfo
}

func (rt *router) add(pattern string, access routeAccess, h http.HandlerFunc) {
	rt.mux.HandleFunc(pattern, h)
	rt.routes = append(rt.routes, routeInfo{Pattern: pattern, Access: access})
}

func (rt *router) public(pattern string, h http.HandlerFunc) { rt.add(pattern, accessPublic, h) }
func (rt *router) auth(pattern string, h http.HandlerFunc) {
	rt.add(pattern, accessAuth, rt.a.requireAuth(requireUUIDs(pattern, h)))
}
func (rt *router) admin(pattern string, h http.HandlerFunc) {
	rt.add(pattern, accessAdmin, rt.a.requireAdmin(requireUUIDs(pattern, h)))
}

// uuidParams: Pfadwerte, die eine UUID sein müssen. Release-IDs von Discogs
// und Dateinamen von Sicherungen prüfen ihre Handler selbst.
func uuidParams(pattern string) []string {
	var out []string
	for _, p := range []string{"id", "itemId", "photoId", "mbid", "optionId"} {
		if !strings.Contains(pattern, "{"+p+"}") {
			continue
		}
		if p == "id" && (strings.Contains(pattern, "/discogs/releases/") || strings.Contains(pattern, "/lookup/discogs/")) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// requireUUIDs: ungültige IDs ergeben 404 statt eines Datenbankfehlers.
func requireUUIDs(pattern string, h http.HandlerFunc) http.HandlerFunc {
	params := uuidParams(pattern)
	if len(params) == 0 {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request) {
		for _, p := range params {
			if !uuidRe.MatchString(strings.ToLower(r.PathValue(p))) {
				writeError(w, http.StatusNotFound, "not_found", "Not found")
				return
			}
		}
		h(w, r)
	}
}

// routes baut den vollständigen Handler der App und liefert die Liste aller
// API-Routen mit ihrer Zugriffsklasse.
func (a *App) routes() (http.Handler, []routeInfo) {
	rt := &router{a: a, mux: http.NewServeMux()}

	rt.public("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ok",
			"time":   time.Now().UTC().Format(time.RFC3339),
		})
	})

	// Je IP begrenzt (Schutz gegen Durchprobieren)
	authLimiter := newIPRateLimiter(10, 10, a.policy().clientIP)

	rt.public("GET /api/auth/registration", a.handleRegistrationStatus)
	rt.public("POST /api/auth/register", authLimiter.wrap(a.handleRegister))
	rt.public("POST /api/auth/login", authLimiter.wrap(a.handleLogin))
	rt.public("POST /api/auth/logout", a.handleLogout)
	rt.public("POST /api/auth/forgot-password", authLimiter.wrap(a.handleForgotPassword))
	rt.public("POST /api/auth/reset-password", authLimiter.wrap(a.handleResetPassword))
	rt.public("GET /api/auth/verify-email", a.handleVerifyEmail)
	rt.auth("POST /api/auth/resend-verification", a.handleResendVerification)
	rt.auth("POST /api/auth/request-email-change", a.handleRequestEmailChange)
	rt.public("GET /api/auth/confirm-email-change", a.handleConfirmEmailChange)
	rt.auth("GET /api/auth/me", a.handleMe)
	rt.auth("PUT /api/auth/profile", a.handleUpdateProfile)
	rt.auth("PUT /api/auth/password", a.handleChangePassword)
	rt.auth("DELETE /api/auth/account", a.handleDeleteAccount)
	rt.auth("GET /api/collection", a.handleListCollection)
	rt.auth("POST /api/collection", a.handleCreateItem)
	rt.auth("GET /api/collection/artists", a.handleListArtists)
	rt.auth("PUT /api/collection/artist-sort", a.handleSetArtistSort)
	rt.auth("GET /api/collection/locations", a.handleListLocations)
	rt.auth("POST /api/collection/locations", a.handleAddLocation)
	rt.auth("PUT /api/collection/locations/rename", a.handleRenameLocation)
	rt.auth("PUT /api/collection/locations/order", a.handleOrderLocations)
	rt.auth("DELETE /api/collection/locations", a.handleDeleteLocation)
	rt.auth("POST /api/collection/{id}/custom-values", a.handlePatchCustomValues)
	rt.auth("POST /api/collection/custom-values/undo", a.handleUndoCustomBulk)
	rt.auth("GET /api/custom-fields", a.handleListCustomFields)
	rt.auth("POST /api/custom-fields", a.handleCreateCustomField)
	rt.auth("PUT /api/custom-fields/order", a.handleOrderCustomFields)
	rt.auth("PUT /api/custom-fields/{id}", a.handleUpdateCustomField)
	rt.auth("DELETE /api/custom-fields/{id}", a.handleDeleteCustomField)
	rt.auth("POST /api/custom-fields/{id}/restore", a.handleRestoreCustomField)
	rt.auth("POST /api/custom-fields/{id}/purge", a.handlePurgeCustomField)
	rt.auth("DELETE /api/custom-fields/{id}/options/{optionId}", a.handleDeleteCustomOption)
	rt.auth("POST /api/collection/bulk-update", a.handleBulkUpdateItems)
	rt.auth("POST /api/collection/auto-detect-surnames", a.handleAutoDetectSurnames)
	rt.auth("GET /api/collection/auto-detect-surnames-status", a.handleAutoDetectSurnamesStatus)
	rt.auth("GET /api/collection/export", a.handleExportCollection)
	rt.auth("GET /api/collection/{id}", a.handleGetItem)
	rt.auth("PUT /api/collection/{id}", a.handleUpdateItem)
	rt.auth("DELETE /api/collection/{id}", a.handleDeleteItem)
	rt.auth("POST /api/collection/{id}/refresh-value", a.handleRefreshItemValue)
	rt.auth("POST /api/collection/{id}/relink", a.handleRelinkItem)
	rt.auth("POST /api/collection/{id}/spin", a.handleLogSpin)
	rt.auth("GET /api/collection/{id}/photos", a.handleListPhotos)
	rt.auth("POST /api/collection/{id}/photos", a.handleUploadPhoto)
	rt.auth("GET /api/photos", a.handleListAllPhotos)
	rt.auth("GET /api/photos/{photoId}", a.handleServePhoto)
	rt.auth("PUT /api/photos/{photoId}", a.handleUpdatePhoto)
	rt.auth("DELETE /api/photos/{photoId}", a.handleDeletePhoto)
	rt.auth("GET /api/image-proxy", a.handleImageProxy)
	rt.auth("GET /api/stats", a.handlePortfolioStats)
	rt.auth("GET /api/backup/status", a.handleBackupStatus)
	rt.auth("GET /api/backup/files", a.handleListBackups)
	rt.auth("GET /api/backup/files/{name}", a.handleDownloadBackup)
	rt.auth("DELETE /api/backup/files/{name}", a.handleDeleteBackup)
	rt.auth("POST /api/backup/restore/preview", a.handleRestorePreview)
	rt.auth("POST /api/backup/restore", a.handleRestore)
	rt.auth("GET /api/wantlist", a.handleListWantlist)
	rt.auth("POST /api/wantlist", a.handleCreateWantlistItem)
	rt.auth("PUT /api/wantlist/{id}", a.handleUpdateWantlistItem)
	rt.auth("DELETE /api/wantlist/{id}", a.handleDeleteWantlistItem)
	rt.auth("POST /api/wantlist/{id}/refresh-value", a.handleRefreshWantlistValue)
	rt.auth("POST /api/wantlist/{id}/move-to-vault", a.handleMoveWantToVault)
	rt.auth("POST /api/wantlist/{id}/discogs-add", a.handleWantAddToDiscogs)
	rt.auth("GET /api/playlists", a.handleListPlaylists)
	rt.auth("POST /api/playlists", a.handleCreatePlaylist)
	rt.auth("PUT /api/playlists/{id}", a.handleUpdatePlaylist)
	rt.auth("DELETE /api/playlists/{id}", a.handleDeletePlaylist)
	rt.auth("POST /api/playlists/{id}/items/{itemId}", a.handleAddPlaylistItem)
	rt.auth("DELETE /api/playlists/{id}/items/{itemId}", a.handleRemovePlaylistItem)
	rt.auth("POST /api/discogs/disconnect", a.handleDiscogsDisconnect)
	rt.auth("GET /api/discogs/sync/status", a.handleSyncStatus)
	rt.auth("GET /api/discogs/sync/plan", a.handleSyncPlan)
	rt.auth("POST /api/discogs/sync/preview", a.handleSyncPreview)
	rt.auth("POST /api/discogs/sync/apply", a.handleSyncApply)
	rt.auth("POST /api/discogs/sync/run", a.handleSyncRun)
	rt.auth("POST /api/discogs/sync/decisions", a.handleSyncDecision)
	rt.auth("PUT /api/discogs/field-map", a.handleSetFieldMap)
	rt.auth("GET /api/trash", a.handleListTrash)
	rt.auth("GET /api/discogs/releases/{id}", a.handleReleaseDetails)
	rt.auth("GET /api/discogs/details/status", a.handleReleaseDetailStatus)
	rt.admin("PUT /api/discogs/details/pause", a.handleReleaseDetailPause)
	rt.auth("PUT /api/collection/{id}/discogs-status", a.handleSetDiscogsStatus)
	rt.auth("PUT /api/collection/{id}/discogs", a.handleSetItemDiscogs)
	rt.auth("POST /api/collection/{id}/discogs-add", a.handleAddToDiscogs)
	rt.auth("GET /api/discogs/outbox", a.handleOutboxStatus)
	rt.auth("GET /api/discogs/outbox/items", a.handleOutboxItems)
	rt.auth("POST /api/discogs/outbox/confirm", a.handleOutboxConfirm)
	rt.auth("POST /api/discogs/outbox/{entry}/cancel", a.handleOutboxCancel)
	rt.auth("POST /api/discogs/outbox/{entry}/retry", a.handleOutboxRetry)
	rt.auth("POST /api/discogs/outbox/{entry}/adopt", a.handleOutboxAdopt)
	rt.auth("POST /api/discogs/outbox/release-removals", a.handleReleaseRemovals)
	rt.auth("POST /api/discogs/conflicts/{conflict}/take-discogs", a.handleConflictTakeDiscogs)
	rt.auth("POST /api/discogs/conflicts/{conflict}/dismiss", a.handleConflictDismiss)
	rt.auth("POST /api/trash/{id}/restore", a.handleRestoreTrash)
	rt.auth("GET /api/lookup/search", a.handleLookupSearch)
	rt.auth("GET /api/lookup/discogs/{id}", a.handleLookupDiscogsRelease)
	rt.auth("GET /api/lookup/musicbrainz/{mbid}", a.handleLookupMusicBrainzRelease)
	rt.admin("GET /api/admin/users", a.handleAdminListUsers)
	rt.admin("POST /api/admin/users/{id}/reset-password", a.handleAdminResetPassword)
	rt.admin("POST /api/admin/users/{id}/disconnect-discogs", a.handleAdminDisconnectDiscogs)
	rt.admin("PUT /api/admin/users/{id}/role", a.handleAdminSetRole)
	rt.admin("DELETE /api/admin/users/{id}", a.handleAdminDeleteUser)

	if a.cfg.StaticDir != "" {
		rt.mux.Handle("/", a.spaHandler(a.cfg.StaticDir))
	}
	return a.policy().middleware(securityHeaders(limitBody(gzipMiddleware(rt.mux)))), rt.routes
}

// maxJSONBody: Obergrenze für Anfragen. Fotos (10 MB) und Sicherungen
// (25 MB) haben eigene Grenzen in ihren Handlern.
const maxJSONBody = 1 << 20

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Eigene Grenzen: Sicherung einspielen und Foto hochladen
		own := strings.HasPrefix(r.URL.Path, "/api/backup/restore") ||
			(r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/collection/") && strings.HasSuffix(r.URL.Path, "/photos"))
		if r.Body != nil && !own {
			if r.ContentLength > maxJSONBody {
				writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "Request too large")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
		}
		next.ServeHTTP(w, r)
	})
}
