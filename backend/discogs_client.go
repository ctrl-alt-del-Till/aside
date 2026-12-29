package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Zentraler Discogs-Client. Alle Aufrufe an api.discogs.com laufen über
// discogsDo:
//
//   - Rate-Limit: höchstens 60 Anfragen pro Minute (gleitendes Fenster),
//     Auswertung von X-Discogs-Ratelimit-*, Warten bei 429.
//   - Schreibsperre: DISCOGS_WRITE_MODE=off (Standard) lehnt POST, PUT und
//     DELETE ab, dry-run protokolliert sie nur. Einzige Ausnahme ist die
//     OAuth-Anmeldung, die nicht über diesen Client läuft (discogs.go).
//   - Basis-URL über DISCOGS_API_BASE austauschbar (Tests).

const (
	discogsAPIBase     = "https://api.discogs.com"
	discogsWriteOff    = "off"
	discogsWriteDryRun = "dry-run"
	discogsWriteOn     = "on"
)

// ErrDiscogsWriteBlocked: Schreibzugriff zu Discogs ist abgeschaltet.
var ErrDiscogsWriteBlocked = errCode("discogs_write_blocked", "Schreiben zu Discogs ist abgeschaltet (DISCOGS_WRITE_MODE)")

type discogsLimiter struct {
	mu           sync.Mutex
	window       time.Duration
	max          int
	sent         []time.Time
	blockedUntil time.Time
	maxRetries   int
	default429   time.Duration
	now          func() time.Time
	sleep        func(ctx context.Context, d time.Duration) error

	// Hintergrund-Spur (Release-Details): höchstens bgMax pro Fenster, nur
	// wenn mindestens reserve Plätze frei bleiben, und erst interactivePause
	// nach der letzten Anfrage von Suche oder Scan.
	bgSent           []time.Time
	bgMax            int
	reserve          int
	interactivePause time.Duration
	lastInteractive  time.Time
}

// Spuren: interaktiv (Suche, Scan, Detailansicht; Standard), Abgleich, Hintergrund.
const (
	laneInteractive = ""
	laneSync        = "sync"
	laneBackground  = "background"
)

type laneKey struct{}

func withDiscogsLane(ctx context.Context, lane string) context.Context {
	return context.WithValue(ctx, laneKey{}, lane)
}

func discogsLane(ctx context.Context) string {
	l, _ := ctx.Value(laneKey{}).(string)
	return l
}

func newDiscogsLimiter() *discogsLimiter {
	return &discogsLimiter{
		window:     time.Minute,
		max:        58, // 60 laut Discogs, 2 Reserve
		maxRetries: 3,
		default429: time.Minute,
		now:        time.Now,
		sleep:      sleepCtx,

		bgMax:            20,
		reserve:          25,
		interactivePause: 30 * time.Second,
	}
}

func pruneWindow(list []time.Time, cut time.Time) []time.Time {
	i := 0
	for i < len(list) && !list[i].After(cut) {
		i++
	}
	return list[i:]
}

// waitBackground blockiert, bis eine Hintergrund-Anfrage erlaubt ist.
func (l *discogsLimiter) waitBackground(ctx context.Context) error {
	for {
		l.mu.Lock()
		now := l.now()
		cut := now.Add(-l.window)
		l.sent = pruneWindow(l.sent, cut)
		l.bgSent = pruneWindow(l.bgSent, cut)
		var d time.Duration
		switch {
		case now.Before(l.blockedUntil):
			d = l.blockedUntil.Sub(now)
		case !l.lastInteractive.IsZero() && now.Sub(l.lastInteractive) < l.interactivePause:
			d = l.lastInteractive.Add(l.interactivePause).Sub(now)
		case len(l.sent) >= l.max-l.reserve:
			if len(l.sent) > 0 {
				d = l.sent[0].Add(l.window).Sub(now)
			} else {
				d = time.Second
			}
		case len(l.bgSent) >= l.bgMax:
			d = l.bgSent[0].Add(l.window).Sub(now)
		}
		if d <= 0 {
			l.sent = append(l.sent, now)
			l.bgSent = append(l.bgSent, now)
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		if err := l.sleep(ctx, d); err != nil {
			return err
		}
	}
}

// busyFor: wie lange das Rate-Limit gerade keine Anfrage erlaubt (Sperre nach
// 429 oder volles Fenster). Die Warteschlange wartet das ab, ohne userLock zu halten.
func (l *discogsLimiter) busyFor() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Before(l.blockedUntil) {
		return l.blockedUntil.Sub(now)
	}
	l.sent = pruneWindow(l.sent, now.Add(-l.window))
	if len(l.sent) >= l.max && len(l.sent) > 0 {
		return l.sent[0].Add(l.window).Sub(now)
	}
	return 0
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// wait blockiert, bis eine weitere Anfrage erlaubt ist (interaktiv und Abgleich).
func (l *discogsLimiter) wait(ctx context.Context) error {
	return l.waitLane(ctx, laneInteractive)
}

func (l *discogsLimiter) waitLane(ctx context.Context, lane string) error {
	if lane == laneBackground {
		return l.waitBackground(ctx)
	}
	for {
		l.mu.Lock()
		now := l.now()
		l.sent = pruneWindow(l.sent, now.Add(-l.window))
		var d time.Duration
		if now.Before(l.blockedUntil) {
			d = l.blockedUntil.Sub(now)
		} else if len(l.sent) >= l.max {
			d = l.sent[0].Add(l.window).Sub(now)
		}
		if d <= 0 {
			l.sent = append(l.sent, now)
			if lane == laneInteractive {
				l.lastInteractive = now
			}
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		if err := l.sleep(ctx, d); err != nil {
			return err
		}
	}
}

// observe wertet die Antwort aus: Rate-Limit-Header und 429.
// Rückgabe: wie lange vor einem erneuten Versuch zu warten ist (nur bei 429).
func (l *discogsLimiter) observe(h http.Header, status int) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if limit, err := strconv.Atoi(h.Get("X-Discogs-Ratelimit")); err == nil && limit > 0 {
		m := limit - 2
		if m < 1 {
			m = 1
		}
		if m < l.max || l.max <= 0 {
			l.max = m
		}
	}
	if rem, err := strconv.Atoi(h.Get("X-Discogs-Ratelimit-Remaining")); err == nil && rem <= 0 {
		// Fenster ist voll: kurz warten, bis wieder Platz ist.
		pause := l.window / time.Duration(maxInt(l.max, 1)) * 2
		if t := now.Add(pause); t.After(l.blockedUntil) {
			l.blockedUntil = t
		}
	}
	if status == http.StatusTooManyRequests {
		d := l.default429
		if s, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && s >= 0 {
			d = time.Duration(s) * time.Second
		}
		if t := now.Add(d); t.After(l.blockedUntil) {
			l.blockedUntil = t
		}
		return d
	}
	return 0
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var (
	defaultLimiterOnce sync.Once
	defaultLimiter     *discogsLimiter
)

func (a *App) limiter() *discogsLimiter {
	if a.discogsLimiter != nil {
		return a.discogsLimiter
	}
	defaultLimiterOnce.Do(func() { defaultLimiter = newDiscogsLimiter() })
	return defaultLimiter
}

func (a *App) discogsURL(endpoint string) string {
	if a.cfg.DiscogsAPIBase != "" && strings.HasPrefix(endpoint, discogsAPIBase) {
		return a.cfg.DiscogsAPIBase + strings.TrimPrefix(endpoint, discogsAPIBase)
	}
	return endpoint
}

func isWriteMethod(method string) bool {
	return method != http.MethodGet && method != http.MethodHead
}

// discogsDo führt eine Anfrage aus. body darf nil sein.
func (a *App) discogsDo(ctx context.Context, method, endpoint string, body []byte, da discogsAuth) ([]byte, int, error) {
	if isWriteMethod(method) {
		switch a.cfg.DiscogsWriteMode {
		case discogsWriteOn:
		case discogsWriteDryRun:
			log.Printf("Discogs dry-run: würde senden: %s %s", method, discogsLogPath(endpoint))
			return nil, 0, ErrDiscogsWriteBlocked
		default:
			log.Printf("Discogs-Schreibzugriff abgelehnt (DISCOGS_WRITE_MODE=off): %s %s", method, discogsLogPath(endpoint))
			return nil, 0, ErrDiscogsWriteBlocked
		}
	}
	lim := a.limiter()
	lane := discogsLane(ctx)
	for attempt := 0; ; attempt++ {
		if err := lim.waitLane(ctx, lane); err != nil {
			return nil, 0, err
		}
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, a.discogsURL(endpoint), rdr)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("User-Agent", a.cfg.DiscogsUserAgent)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if authHdr := a.buildDiscogsAuthHeader(da); authHdr != "" {
			req.Header.Set("Authorization", authHdr)
		}
		resp, err := a.httpClient.Do(req)
		if err != nil {
			return nil, 0, err
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		resp.Body.Close()
		wait := lim.observe(resp.Header, resp.StatusCode)
		if resp.StatusCode == http.StatusTooManyRequests && !isWriteMethod(method) && attempt < lim.maxRetries {
			log.Printf("Discogs 429, warte %s (Versuch %d)", wait, attempt+1)
			continue // wait() berücksichtigt blockedUntil
		}
		return data, resp.StatusCode, readErr
	}
}

// discogsLogPath liefert den Pfad ohne Query (keine Tokens, keine Inhalte im Log).
func discogsLogPath(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil {
		return u.Path
	}
	return "?"
}

func (a *App) discogsRequest(ctx context.Context, method, endpoint string, da discogsAuth) ([]byte, int, error) {
	return a.discogsDo(ctx, method, endpoint, nil, da)
}

func (a *App) discogsRequestJSON(ctx context.Context, method, endpoint string, payload any, da discogsAuth) ([]byte, int, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	return a.discogsDo(ctx, method, endpoint, b, da)
}

// discogsGetJSON lädt eine Seite und dekodiert sie. Jeder Fehler (auch HTTP != 200) ist ein Fehler.
func (a *App) discogsGetJSON(ctx context.Context, endpoint string, da discogsAuth, out any) error {
	body, code, err := a.discogsRequest(ctx, http.MethodGet, endpoint, da)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return errCode("discogs_http", fmt.Sprintf("Discogs antwortet mit HTTP %d (%s)", code, discogsLogPath(endpoint)), "status", code)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return wrapCode("discogs_bad_response", fmt.Sprintf("Antwort von Discogs nicht lesbar (%s)", discogsLogPath(endpoint)), err)
	}
	return nil
}
