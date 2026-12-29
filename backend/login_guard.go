package main

import (
	"crypto/rand"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Schutz gegen Durchprobieren je E-Mail-Adresse: Ab dem fünften Fehlversuch
// verdoppelt sich die Wartezeit (1 s, 2 s, 4 s, …), höchstens 15 Minuten.
// Gilt auch für Adressen ohne Konto, damit sich Konten nicht erkennen lassen.

const (
	loginFreeAttempts = 4
	loginMaxWait      = 15 * time.Minute
)

// dummyHash: bcrypt-Hash eines zufälligen Werts, für gleiche Rechenzeit bei
// unbekannten Adressen.
var (
	dummyHashOnce sync.Once
	dummyHashVal  string
)

func dummyPasswordHash() string {
	dummyHashOnce.Do(func() {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		h, _ := bcrypt.GenerateFromPassword(b, bcrypt.DefaultCost)
		dummyHashVal = string(h)
	})
	return dummyHashVal
}

type loginEntry struct {
	fails int
	until time.Time
	seen  time.Time
}

type loginThrottle struct {
	mu      sync.Mutex
	entries map[string]*loginEntry
	now     func() time.Time
}

func newLoginThrottle() *loginThrottle {
	return &loginThrottle{entries: map[string]*loginEntry{}, now: time.Now}
}

func (l *loginThrottle) key(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// wait: verbleibende Wartezeit vor dem nächsten Versuch.
func (l *loginThrottle) wait(email string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.entries[l.key(email)]; e != nil {
		if d := e.until.Sub(l.now()); d > 0 {
			return d
		}
	}
	return 0
}

func (l *loginThrottle) failure(email string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	// Alte Einträge aufräumen, damit die Liste nicht wächst.
	if len(l.entries) > 1000 {
		for k, e := range l.entries {
			if now.Sub(e.seen) > time.Hour {
				delete(l.entries, k)
			}
		}
	}
	k := l.key(email)
	e := l.entries[k]
	if e == nil || now.Sub(e.seen) > time.Hour {
		e = &loginEntry{}
		l.entries[k] = e
	}
	e.fails++
	e.seen = now
	if e.fails > loginFreeAttempts {
		d := time.Second << min(e.fails-loginFreeAttempts-1, 20)
		e.until = now.Add(min(d, loginMaxWait))
	}
}

func (l *loginThrottle) success(email string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, l.key(email))
}

func (a *App) loginGuard() *loginThrottle {
	a.lazyOnce.Do(a.initLazy)
	return a.login
}

// policy: Regeln für Hosts, Herkünfte und Proxys. Ohne Konfiguration (Tests)
// gilt APP_BASE_URL bzw. localhost.
func (a *App) policy() *netPolicy {
	a.lazyOnce.Do(a.initLazy)
	return a.net
}

func (a *App) initLazy() {
	if a.login == nil {
		a.login = newLoginThrottle()
	}
	if a.net == nil {
		if a.cfg != nil && a.cfg.Net != nil {
			a.net = a.cfg.Net
		} else {
			base := "http://localhost"
			if a.cfg != nil && a.cfg.AppBaseURL != "" {
				base = a.cfg.AppBaseURL
			}
			p, err := newNetPolicy(base, "", "none")
			if err != nil {
				p, _ = newNetPolicy("http://localhost", "", "none")
			}
			a.net = p
		}
	}
}
