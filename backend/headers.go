package main

import "net/http"

// contentSecurityPolicy der App. Kein upgrade-insecure-requests und kein
// HSTS: Im Heimnetz läuft die App bewusst über http.
//   - img-src https: und data:/blob: für Cover von Discogs und dem Cover Art
//     Archive, eigene Fotos, Poster und Zuschnitt.
//   - style-src 'unsafe-inline' für Inline-Stile (React style, Wertliste).
//   - worker-src blob: für den Barcode-Scanner.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https:; media-src 'self' blob:; font-src 'self' data:; connect-src 'self'; " +
	"worker-src 'self' blob:; manifest-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; " +
	"frame-ancestors 'none'"

// mediaCSP: für Bilder, die der Server ausliefert (Fotos, Bild-Proxy). Ein
// direkt geöffnetes Bild kann damit kein Skript ausführen.
const mediaCSP = "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; sandbox"

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(self), microphone=(), geolocation=(), payment=()")
		next.ServeHTTP(w, r)
	})
}
