package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

type ctxKey string

const ctxUserID ctxKey = "user_id"

const authCookieName = "vv_token"

// sessionDuration: Gültigkeit einer Anmeldung.
const sessionDuration = 30 * 24 * time.Hour

const ctxSessionID ctxKey = "session_id"

// Claims: Das Token nennt Konto und Sitzung. Gültig ist es nur, solange die
// Sitzung in der Tabelle sessions steht (Abmelden, Passwortwechsel und
// Zurücksetzen entfernen sie).
type Claims struct {
	UserID    string `json:"uid"`
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

// createSession legt eine Sitzung an und liefert das signierte Token.
func (a *App) createSession(ctx context.Context, userID string) (string, error) {
	_, _ = a.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at < NOW()`)
	now := time.Now()
	var sid string
	if err := a.db.QueryRow(ctx, `INSERT INTO sessions (user_id, expires_at) VALUES ($1, $2) RETURNING id::text`,
		userID, now.Add(sessionDuration)).Scan(&sid); err != nil {
		return "", err
	}
	claims := Claims{
		UserID:    userID,
		SessionID: sid,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(sessionDuration)),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.cfg.JWTSecret)
}

func (a *App) parseJWT(tokenStr string) (uid, sid string, err error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return a.cfg.JWTSecret, nil
	})
	if err != nil || !token.Valid {
		return "", "", errors.New("invalid token")
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || claims.UserID == "" || claims.SessionID == "" {
		return "", "", errors.New("invalid claims")
	}
	return claims.UserID, claims.SessionID, nil
}

// sessionFromRequest prüft das Cookie und die Sitzung in der Datenbank.
func (a *App) sessionFromRequest(r *http.Request) (uid, sid string, ok bool) {
	c, err := r.Cookie(authCookieName)
	if err != nil || c.Value == "" {
		return "", "", false
	}
	uid, sid, err = a.parseJWT(c.Value)
	if err != nil {
		return "", "", false
	}
	var valid bool
	err = a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id::text = $1 AND s.user_id::text = $2 AND s.expires_at > NOW())`, sid, uid).Scan(&valid)
	return uid, sid, err == nil && valid
}

func (a *App) setAuthCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.policy().isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionDuration / time.Second),
	})
}

func (a *App) clearAuthCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.policy().isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// requireAuth: Anmeldung nur über das HttpOnly-Cookie.
func (a *App) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie(authCookieName); err != nil {
			writeError(w, http.StatusUnauthorized, "auth_required", "Authentication required")
			return
		}
		uid, sid, ok := a.sessionFromRequest(r)
		if !ok {
			a.clearAuthCookie(w, r)
			writeError(w, http.StatusUnauthorized, "session_invalid", "Session expired or invalid")
			return
		}
		ctx := context.WithValue(r.Context(), ctxUserID, uid)
		ctx = context.WithValue(ctx, ctxSessionID, sid)
		next(w, r.WithContext(ctx))
	}
}

func getUserID(r *http.Request) string {
	v, _ := r.Context().Value(ctxUserID).(string)
	return v
}

func (a *App) loadUser(ctx context.Context, userID string) (*User, error) {
	var u User
	var oauthTokenEnc, personalTokenEnc string
	var foldersJSON, locationsJSON []byte
	err := a.db.QueryRow(ctx, `
		SELECT id, email, COALESCE(email_verified, TRUE), username, currency, locale, COALESCE(is_admin, FALSE), COALESCE(discogs_username, ''),
		       COALESCE(discogs_oauth_token_enc, ''), COALESCE(discogs_personal_token_enc, ''),
		       discogs_connected_at, COALESCE(public_share_enabled, FALSE), COALESCE(public_for_sale_enabled, FALSE), COALESCE(public_share_slug, ''),
		       COALESCE(custom_folders, '[]'::jsonb), COALESCE(custom_locations, '[]'::jsonb), COALESCE(default_folder, ''),
		       created_at
		FROM users WHERE id = $1
	`, userID).Scan(
		&u.ID, &u.Email, &u.EmailVerified, &u.Username, &u.Currency, &u.Locale, &u.IsAdmin, &u.DiscogsUsername,
		&oauthTokenEnc, &personalTokenEnc, &u.DiscogsConnectedAt,
		&u.PublicShareEnabled, &u.PublicForSaleEnabled, &u.PublicShareSlug, &foldersJSON, &locationsJSON, &u.DefaultFolder, &u.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(foldersJSON, &u.CustomFolders)
	if u.CustomFolders == nil {
		u.CustomFolders = []string{}
	}
	_ = json.Unmarshal(locationsJSON, &u.CustomLocations)
	if u.CustomLocations == nil {
		u.CustomLocations = []string{}
	}
	u.DiscogsConnected = oauthTokenEnc != "" || personalTokenEnc != ""
	u.HasPersonalToken = personalTokenEnc != ""
	return &u, nil
}

func normalizeCurrency(c string) string {
	switch strings.ToUpper(strings.TrimSpace(c)) {
	case "USD":
		return "USD"
	case "EUR":
		return "EUR"
	default:
		return "GBP"
	}
}

var errRegistrationClosed = errors.New("registration closed")

// registrationLockKey: Schlüssel der Datenbanksperre für die Registrierung.
const registrationLockKey = 7246301

func (a *App) createFirstUser(ctx context.Context, email, username, hash, currency, locale string) (string, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, registrationLockKey); err != nil {
		return "", err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users)`).Scan(&exists); err != nil {
		return "", err
	}
	if exists {
		return "", errRegistrationClosed
	}
	var userID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO users (email, email_verified, username, password_hash, currency, locale, is_admin)
		VALUES ($1, FALSE, $2, $3, $4, $5, TRUE)
		RETURNING id
	`, email, username, hash, currency, locale).Scan(&userID); err != nil {
		return "", err
	}
	return userID, tx.Commit(ctx)
}

// registrationOpen: true, solange es noch kein Konto gibt.
func (a *App) registrationOpen(ctx context.Context) (bool, error) {
	var exists bool
	err := a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users)`).Scan(&exists)
	return !exists, err
}

func (a *App) handleRegistrationStatus(w http.ResponseWriter, r *http.Request) {
	open, err := a.registrationOpen(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"open": open})
}

func (a *App) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Username string `json:"username"`
		Password string `json:"password"`
		Currency string `json:"currency"`
		Locale   string `json:"locale"` // Sprache der Anmeldeseite, gilt danach im Konto
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request body")
		return
	}
	locale := ""
	if req.Locale == "de" || req.Locale == "en" {
		locale = req.Locale
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	username := strings.TrimSpace(req.Username)
	if email == "" || !strings.Contains(email, "@") {
		writeError(w, http.StatusBadRequest, "email_invalid", "Valid email address is required")
		return
	}
	if username == "" {
		username = strings.Split(email, "@")[0]
	}
	if len(req.Password) < 8 {
		writeError(w, http.StatusBadRequest, "password_too_short", "Password must be at least 8 characters")
		return
	}
	currency := normalizeCurrency(req.Currency)

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "password_hash_failed", "Failed to secure password")
		return
	}

	// Registrierung nur, solange es kein Konto gibt. Das erste Konto wird Admin.
	// Die Sperre in der Transaktion verhindert zwei gleichzeitige erste Konten.
	userID, err := a.createFirstUser(r.Context(), email, username, string(hash), currency, locale)
	if errors.Is(err, errRegistrationClosed) {
		writeError(w, http.StatusForbidden, "registration_closed", "Registration is closed")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "account_create_failed", "Could not create account")
		return
	}

	a.sendWelcomeEmailAsync(userID, email, username, normalizeLocale(locale))

	token, err := a.createSession(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session_issue_failed", "Failed to issue session token")
		return
	}
	a.setAuthCookie(w, r, token)
	user, _ := a.loadUser(r.Context(), userID)
	writeJSON(w, http.StatusCreated, map[string]any{"user": user})
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request body")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "login_missing", "Email and password are required")
		return
	}

	// Je E-Mail: nach mehreren Fehlversuchen wachsende Wartezeit.
	if wait := a.loginGuard().wait(email); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "login_locked", "Too many failed attempts, please wait")
		return
	}

	var userID, hash string
	err := a.db.QueryRow(r.Context(), `SELECT id, password_hash FROM users WHERE email = $1`, email).Scan(&userID, &hash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "login_failed", "Login failed")
		return
	}
	if err != nil {
		hash = dummyPasswordHash() // gleiche Rechenzeit, ob das Konto existiert oder nicht
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)) != nil || userID == "" {
		a.loginGuard().failure(email)
		log.Printf("Fehlgeschlagene Anmeldung von %s (über Proxy: %v)", a.policy().clientIP(r), a.policy().fromProxy(r))
		writeError(w, http.StatusUnauthorized, "login_invalid", "Invalid email or password")
		return
	}

	a.loginGuard().success(email)
	token, err := a.createSession(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session_issue_failed", "Failed to issue session token")
		return
	}
	a.setAuthCookie(w, r, token)
	user, _ := a.loadUser(r.Context(), userID)
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if uid, sid, ok := a.sessionFromRequest(r); ok {
		_, _ = a.db.Exec(r.Context(), `DELETE FROM sessions WHERE id::text = $1 AND user_id::text = $2`, sid, uid)
	}
	a.clearAuthCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request) {
	user, err := a.loadUser(r.Context(), getUserID(r))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "user_not_found", "User not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":                     user,
		"discogs_oauth_configured": a.cfg.DiscogsConsumerKey != "" && a.cfg.DiscogsConsumerSecret != "",
	})
}

func (a *App) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		Username                  *string   `json:"username"`
		Currency                  *string   `json:"currency"`
		Locale                    *string   `json:"locale"`
		DiscogsPersonalToken      *string   `json:"discogs_personal_token"`
		CustomFolders             *[]string `json:"custom_folders"`
		DefaultFolder             *string   `json:"default_folder"`
		AssignUnassignedToDefault *bool     `json:"assign_unassigned_to_default"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request body")
		return
	}

	if req.Username != nil {
		name := strings.TrimSpace(*req.Username)
		if name == "" {
			writeError(w, http.StatusBadRequest, "username_empty", "Username cannot be empty")
			return
		}
		_, err := a.db.Exec(r.Context(), `UPDATE users SET username = $1, updated_at = NOW() WHERE id = $2`, name, uid)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "username_save_failed", "Failed to update username")
			return
		}
	}

	if req.Currency != nil {
		cur := normalizeCurrency(*req.Currency)
		_, err := a.db.Exec(r.Context(), `UPDATE users SET currency = $1, updated_at = NOW() WHERE id = $2`, cur, uid)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "currency_save_failed", "Failed to update currency")
			return
		}
	}

	if req.Locale != nil {
		loc := *req.Locale
		if loc != "de" && loc != "en" {
			writeError(w, http.StatusBadRequest, "locale_invalid", "Sprache muss de oder en sein")
			return
		}
		if _, err := a.db.Exec(r.Context(), `UPDATE users SET locale = $1, updated_at = NOW() WHERE id = $2`, loc, uid); err != nil {
			writeError(w, http.StatusInternalServerError, "locale_save_failed", "Sprache konnte nicht gespeichert werden")
			return
		}
	}

	if req.DiscogsPersonalToken != nil {
		tok := strings.TrimSpace(*req.DiscogsPersonalToken)
		if tok == "" {
			_, _ = a.db.Exec(r.Context(), `UPDATE users SET discogs_personal_token_enc = '', updated_at = NOW() WHERE id = $1`, uid)
		} else {
			// Verify personal token against Discogs /oauth/identity
			username, err := a.verifyDiscogsPersonalToken(r.Context(), tok)
			if err != nil {
				writeErrorMsg(w, http.StatusBadRequest, newMsg("discogs_token_invalid", "Discogs-Token konnte nicht geprüft werden: "+err.Error(), "detail", msgOf(err)))
				return
			}
			enc, err := a.cfg.EncryptString(tok)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "token_encrypt_failed", "Failed to encrypt token")
				return
			}
			_, err = a.db.Exec(r.Context(), `
				UPDATE users
				SET discogs_personal_token_enc = $1,
				    discogs_username = COALESCE(NULLIF($2, ''), discogs_username),
				    discogs_connected_at = NOW(),
				    updated_at = NOW()
				WHERE id = $3
			`, enc, username, uid)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "discogs_token_save_failed", "Failed to save Discogs token")
				return
			}
		}
	}

	if req.CustomFolders != nil {
		cleaned := make([]string, 0, len(*req.CustomFolders))
		seen := map[string]bool{}
		for _, f := range *req.CustomFolders {
			name := strings.TrimSpace(f)
			if name == "" {
				continue
			}
			if len(name) > 40 {
				name = name[:40]
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			cleaned = append(cleaned, name)
		}
		fJSON, _ := json.Marshal(cleaned)
		if _, err := a.db.Exec(r.Context(), `UPDATE users SET custom_folders = $1::jsonb, updated_at = NOW() WHERE id = $2`, fJSON, uid); err != nil {
			writeError(w, http.StatusInternalServerError, "categories_save_failed", "Failed to save categories")
			return
		}
	}

	if req.DefaultFolder != nil {
		def := strings.TrimSpace(*req.DefaultFolder)
		if len(def) > 40 {
			def = def[:40]
		}
		if _, err := a.db.Exec(r.Context(), `UPDATE users SET default_folder = $1, updated_at = NOW() WHERE id = $2`, def, uid); err != nil {
			writeError(w, http.StatusInternalServerError, "categories_save_failed", "Failed to save default category")
			return
		}
	}

	if req.AssignUnassignedToDefault != nil && *req.AssignUnassignedToDefault {
		curUser, _ := a.loadUser(r.Context(), uid)
		if curUser != nil && curUser.DefaultFolder != "" {
			defJSON, _ := json.Marshal([]string{curUser.DefaultFolder})
			_, _ = a.db.Exec(r.Context(), `UPDATE collection_items SET folders = $1::jsonb, updated_at = NOW() WHERE user_id = $2 AND jsonb_array_length(COALESCE(folders, '[]'::jsonb)) = 0`, defJSON, uid)
		}
	}

	user, err := a.loadUser(r.Context(), uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "profile_load_failed", "Failed to reload profile")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (a *App) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request body")
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "password_too_short", "New password must be at least 8 characters")
		return
	}

	var hash string
	if err := a.db.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id = $1`, uid).Scan(&hash); err != nil {
		writeError(w, http.StatusNotFound, "user_not_found", "Account not found")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.CurrentPassword)); err != nil {
		writeError(w, http.StatusUnauthorized, "password_wrong", "Current password is incorrect")
		return
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "password_hash_failed", "Failed to hash new password")
		return
	}
	_, err = a.db.Exec(r.Context(), `UPDATE users SET password_hash = $1, updated_at = NOW() WHERE id = $2`, string(newHash), uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "password_save_failed", "Failed to update password")
		return
	}
	// Alle anderen Sitzungen abmelden, die aktuelle bleibt.
	sid, _ := r.Context().Value(ctxSessionID).(string)
	_, _ = a.db.Exec(r.Context(), `DELETE FROM sessions WHERE user_id = $1 AND id::text <> $2`, uid, sid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "password_confirm_required", "Password confirmation required")
		return
	}

	var hash string
	if err := a.db.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id = $1`, uid).Scan(&hash); err != nil {
		writeError(w, http.StatusNotFound, "user_not_found", "Account not found")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)); err != nil {
		writeError(w, http.StatusUnauthorized, "password_wrong", "Password is incorrect")
		return
	}

	if _, err := a.db.Exec(r.Context(), `DELETE FROM users WHERE id = $1`, uid); err != nil {
		writeError(w, http.StatusInternalServerError, "account_delete_failed", "Failed to delete account")
		return
	}
	a.clearAuthCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (a *App) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	if !a.mailConfigured() {
		writeError(w, http.StatusServiceUnavailable, "email_not_configured", "Email service is not configured on this server")
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request body")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || !strings.Contains(email, "@") {
		writeError(w, http.StatusBadRequest, "email_invalid", "Enter a valid email address")
		return
	}

	var userID, username string
	err := a.db.QueryRow(r.Context(), `SELECT id, username FROM users WHERE LOWER(email) = $1`, email).Scan(&userID, &username)
	if err == nil && userID != "" {
		tok, tokErr := a.createEmailToken(r.Context(), userID, "password_reset", email, 1*time.Hour)
		if tokErr == nil {
			resetURL := a.cfg.AppBaseURL + "/?reset_token=" + tok
			m := resetMail(a.mailLocale(r.Context(), userID), username, resetURL)
			go func() {
				if sendErr := a.sendEmail(email, m.Subject, m.Plain, m.html(resetURL)); sendErr != nil {
					log.Printf("Password reset email failed for %s: %v", email, sendErr)
				}
			}()
		}
	}

	// Always return 200 OK to prevent email enumeration
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "If an account exists for that email, a password reset link has been sent.",
	})
}

func (a *App) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request body")
		return
	}
	tok := strings.TrimSpace(req.Token)
	if tok == "" {
		writeError(w, http.StatusBadRequest, "reset_token_required", "Reset token is required")
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "password_too_short", "Password must be at least 8 characters")
		return
	}

	h := hashToken(tok)
	var userID string
	var expiresAt time.Time
	err := a.db.QueryRow(r.Context(), `
		SELECT user_id, expires_at
		FROM email_tokens
		WHERE token_hash = $1 AND purpose = 'password_reset'
	`, h).Scan(&userID, &expiresAt)
	if err != nil || time.Now().After(expiresAt) {
		writeError(w, http.StatusBadRequest, "reset_link_invalid", "This password reset link is invalid or has expired")
		return
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "password_hash_failed", "Failed to secure new password")
		return
	}
	_, err = a.db.Exec(r.Context(), `UPDATE users SET password_hash = $1, updated_at = NOW() WHERE id = $2`, string(newHash), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "password_save_failed", "Failed to update password")
		return
	}
	_, _ = a.db.Exec(r.Context(), `DELETE FROM email_tokens WHERE user_id = $1 AND purpose = 'password_reset'`, userID)
	_, _ = a.db.Exec(r.Context(), `DELETE FROM sessions WHERE user_id = $1`, userID)

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleVerifyEmail(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if tok == "" {
		http.Redirect(w, r, "/?notice=invalid_link", http.StatusFound)
		return
	}
	h := hashToken(tok)
	var userID string
	var expiresAt time.Time
	err := a.db.QueryRow(r.Context(), `
		SELECT user_id, expires_at FROM email_tokens
		WHERE token_hash = $1 AND purpose = 'email_verify'
	`, h).Scan(&userID, &expiresAt)
	if err != nil || time.Now().After(expiresAt) {
		http.Redirect(w, r, "/?notice=invalid_link", http.StatusFound)
		return
	}
	_, _ = a.db.Exec(r.Context(), `UPDATE users SET email_verified = TRUE, updated_at = NOW() WHERE id = $1`, userID)
	_, _ = a.db.Exec(r.Context(), `DELETE FROM email_tokens WHERE token_hash = $1`, h)
	http.Redirect(w, r, "/?notice=email_verified", http.StatusFound)
}

func (a *App) handleResendVerification(w http.ResponseWriter, r *http.Request) {
	if !a.mailConfigured() {
		writeError(w, http.StatusServiceUnavailable, "email_not_configured", "Email service is not configured")
		return
	}
	user, err := a.loadUser(r.Context(), getUserID(r))
	if err != nil {
		writeError(w, http.StatusNotFound, "user_not_found", "Account not found")
		return
	}
	a.sendWelcomeEmailAsync(user.ID, user.Email, user.Username, normalizeLocale(user.Locale))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleRequestEmailChange(w http.ResponseWriter, r *http.Request) {
	if !a.mailConfigured() {
		writeError(w, http.StatusServiceUnavailable, "email_not_configured", "Email service is not configured")
		return
	}
	uid := getUserID(r)
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewEmail        string `json:"new_email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid request body")
		return
	}
	newEmail := strings.ToLower(strings.TrimSpace(req.NewEmail))
	if newEmail == "" || !strings.Contains(newEmail, "@") {
		writeError(w, http.StatusBadRequest, "email_invalid", "Enter a valid new email address")
		return
	}

	var hash, username, curEmail string
	if err := a.db.QueryRow(r.Context(), `SELECT password_hash, username, email FROM users WHERE id = $1`, uid).Scan(&hash, &username, &curEmail); err != nil {
		writeError(w, http.StatusNotFound, "user_not_found", "Account not found")
		return
	}
	if strings.EqualFold(curEmail, newEmail) {
		writeError(w, http.StatusBadRequest, "email_same", "That is already your current email address")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.CurrentPassword)); err != nil {
		writeError(w, http.StatusUnauthorized, "password_wrong", "Current password is incorrect")
		return
	}

	var exists bool
	_ = a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM users WHERE LOWER(email) = $1)`, newEmail).Scan(&exists)
	if exists {
		writeError(w, http.StatusConflict, "email_taken", "That email address is already registered to another account")
		return
	}

	tok, err := a.createEmailToken(r.Context(), uid, "email_change", newEmail, 1*time.Hour)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "email_token_failed", "Could not create confirmation token")
		return
	}

	confirmURL := a.cfg.AppBaseURL + "/api/auth/confirm-email-change?token=" + tok
	m := emailChangeMail(a.mailLocale(r.Context(), uid), username, newEmail, confirmURL)
	if err := a.sendEmail(newEmail, m.Subject, m.Plain, m.html(confirmURL)); err != nil {
		log.Printf("Email change confirmation failed to %s: %v", newEmail, err)
		writeErrorMsg(w, http.StatusBadGateway, newMsg("email_send_failed", "Bestätigungsmail konnte nicht gesendet werden: "+err.Error(), "detail", msgOf(err)))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "Confirmation link sent to " + newEmail,
	})
}

func (a *App) handleConfirmEmailChange(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if tok == "" {
		http.Redirect(w, r, "/?notice=invalid_link", http.StatusFound)
		return
	}
	h := hashToken(tok)
	var userID, targetEmail string
	var expiresAt time.Time
	err := a.db.QueryRow(r.Context(), `
		SELECT user_id, target_email, expires_at FROM email_tokens
		WHERE token_hash = $1 AND purpose = 'email_change'
	`, h).Scan(&userID, &targetEmail, &expiresAt)
	if err != nil || targetEmail == "" || time.Now().After(expiresAt) {
		http.Redirect(w, r, "/?notice=invalid_link", http.StatusFound)
		return
	}

	_, err = a.db.Exec(r.Context(), `
		UPDATE users SET email = $1, email_verified = TRUE, updated_at = NOW()
		WHERE id = $2
	`, targetEmail, userID)
	if err != nil {
		http.Redirect(w, r, "/?notice=email_taken", http.StatusFound)
		return
	}
	_, _ = a.db.Exec(r.Context(), `DELETE FROM email_tokens WHERE user_id = $1 AND purpose = 'email_change'`, userID)
	http.Redirect(w, r, "/?notice=email_changed", http.StatusFound)
}
