package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type App struct {
	cfg        *Config
	db         *pgxpool.Pool
	httpClient *http.Client
	// backupState: Zustand des Sicherungsdienstes (siehe backup_files.go)
	backupState *backupState
	// searchCache: Suchindex je Exemplar (search.go)
	searchCache searchCacheStore
	// discogsLimiter: gemeinsames Rate-Limit für alle Discogs-Aufrufe
	discogsLimiter *discogsLimiter
	// syncJobs: laufende Abgleiche und Vorschauen je Konto
	syncJobs *syncJobsState
	// releaseWake weckt den Hintergrundprozess für Release-Details
	releaseWake chan struct{}

	// lazyOnce: Schutz gegen Durchprobieren und Netz-Regeln (login_guard.go)
	lazyOnce sync.Once
	login    *loginThrottle
	net      *netPolicy

	// outbox: Pause und Wecken der Warteschlange zu Discogs (discogs_outbox.go)
	outboxOnce sync.Once
	outbox     *outboxRuntime
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (a *App) spaHandler(staticDir string) http.Handler {
	fs := http.FileServer(http.Dir(staticDir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "endpoint_not_found", "API endpoint not found")
			return
		}
		clean := filepath.Clean(r.URL.Path)
		fullPath := filepath.Join(staticDir, clean)
		if info, err := os.Stat(fullPath); err == nil && !info.IsDir() {
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else if r.URL.Path == "/sw.js" || r.URL.Path == "/index.html" || r.URL.Path == "/" {
				w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			}
			fs.ServeHTTP(w, r)
			return
		}
		// Never serve index.html for missing static assets (JS/CSS/images)
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		http.ServeFile(w, r, filepath.Join(staticDir, "index.html"))
	})
}

func main() {
	cfg, err := LoadConfig()
	if err != nil {
		log.Fatalf("Config error: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	db, err := InitDB(ctx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		log.Fatalf("Database init error: %v", err)
	}
	defer db.Close()
	if n, err := migrateLegacyEncryption(context.Background(), db, cfg); err != nil {
		log.Fatalf("Umschlüsseln der Discogs-Zugänge fehlgeschlagen: %v", err)
	} else if n > 0 {
		log.Printf("%d Discogs-Zugangswerte mit ENCRYPTION_KEY neu verschlüsselt.", n)
	}

	app := &App{
		cfg: cfg,
		db:  db,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
		backupState:    &backupState{},
		discogsLimiter: newDiscogsLimiter(),
		syncJobs:       newSyncJobsState(),
		releaseWake:    make(chan struct{}, 1),
	}
	app.startBackupScheduler(context.Background())
	app.startDiscogsScheduler(context.Background())
	app.startReleaseWorker(context.Background())
	app.startOutboxWorker(context.Background())

	handler, _ := app.routes()
	log.Printf("Erlaubte Adressen: %s; vertrauenswürdige Proxys: %s", strings.Join(app.policy().originList(), ", "), app.policy().describeProxies())

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("aside lauscht auf :%s", cfg.Port)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("Server stopped: %v", err)
	}
}
