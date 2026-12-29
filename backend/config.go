package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	Port          string
	AppBaseURL    string
	DatabaseURL   string
	JWTSecret     []byte
	EncryptionKey []byte
	// LegacyEncryptionKey: früherer Ersatzschlüssel aus JWT_SECRET, nur zum
	// Umschlüsseln alter Tokens.
	LegacyEncryptionKey   []byte
	DiscogsConsumerKey    string
	DiscogsConsumerSecret string
	DiscogsPersonalToken  string
	DiscogsUserAgent      string
	DiscogsAPIBase        string
	DiscogsWriteMode      string
	StaticDir             string
	UploadsDir            string
	BackupDir             string
	SMTPHost              string
	SMTPPort              string
	SMTPUser              string
	SMTPPass              string
	SMTPFromName          string
	SMTPFromEmail         string
	// Net: erlaubte Adressen (APP_BASE_URL, ALLOWED_ORIGINS) und
	// vertrauenswürdige Proxys (TRUSTED_PROXIES), siehe netpolicy.go
	Net *netPolicy
}

func LoadConfig() (*Config, error) {
	// Load .env from current dir or parent dir if present
	_ = godotenv.Load(".env")
	_ = godotenv.Load("../.env")

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8090"
	}

	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("APP_BASE_URL")), "/")
	if baseURL == "" {
		baseURL = "http://localhost:" + port
	}

	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return nil, errors.New("DATABASE_URL is required")
	}

	jwtSecret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if isPlaceholderSecret(jwtSecret) {
		return nil, errors.New("JWT_SECRET ist ein Platzhalter. Zufälligen Wert setzen, z. B. mit: openssl rand -hex 32")
	}
	if len(jwtSecret) < 32 {
		return nil, errors.New("JWT_SECRET muss mindestens 32 Zeichen lang sein, z. B.: openssl rand -hex 32")
	}

	encKeyHex := strings.TrimSpace(os.Getenv("ENCRYPTION_KEY"))
	encKey, err := hex.DecodeString(encKeyHex)
	if err != nil || len(encKey) != 32 {
		return nil, errors.New("ENCRYPTION_KEY muss aus genau 64 Hex-Zeichen bestehen, z. B.: openssl rand -hex 32")
	}
	// Früher fiel ein ungültiger ENCRYPTION_KEY still auf JWT_SECRET zurück.
	// Damit verschlüsselte Discogs-Tokens werden beim Start einmalig mit dem
	// neuen Schlüssel neu verschlüsselt (migrateLegacyEncryption).
	legacyKey := make([]byte, 32)
	copy(legacyKey, []byte(jwtSecret))

	netPol, err := newNetPolicy(baseURL, os.Getenv("ALLOWED_ORIGINS"), os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return nil, err
	}

	ua := strings.TrimSpace(os.Getenv("DISCOGS_USER_AGENT"))
	if ua == "" {
		ua = "aside/1.0 (+https://github.com/ctrl-alt-del-Till/aside)"
	}

	// DISCOGS_WRITE_MODE: off (Standard), dry-run oder on. Alles andere gilt als off.
	writeMode := strings.ToLower(strings.TrimSpace(os.Getenv("DISCOGS_WRITE_MODE")))
	switch writeMode {
	case discogsWriteOn, discogsWriteDryRun:
	default:
		writeMode = discogsWriteOff
	}

	staticDir := strings.TrimSpace(os.Getenv("STATIC_DIR"))
	if staticDir == "" {
		if _, err := os.Stat("./static/index.html"); err == nil {
			staticDir = "./static"
		} else if _, err := os.Stat("../frontend/dist/index.html"); err == nil {
			staticDir = "../frontend/dist"
		}
	}

	uploadsDir := strings.TrimSpace(os.Getenv("UPLOADS_DIR"))
	if uploadsDir == "" {
		uploadsDir = "./uploads"
	}
	_ = os.MkdirAll(uploadsDir, 0750)

	// Ordner für automatische Sicherungen. Schreibbarkeit prüft der Backup-Dienst beim Start.
	backupDir := strings.TrimSpace(os.Getenv("BACKUP_DIR"))
	if backupDir == "" {
		backupDir = "./backups"
	}

	smtpPort := strings.TrimSpace(os.Getenv("SMTP_PORT"))
	if smtpPort == "" {
		smtpPort = "587"
	}
	smtpFromName := strings.TrimSpace(os.Getenv("SMTP_FROM_NAME"))
	if smtpFromName == "" {
		smtpFromName = "VinylVault"
	}
	smtpFromEmail := strings.TrimSpace(os.Getenv("SMTP_FROM_EMAIL"))
	if smtpFromEmail == "" {
		smtpFromEmail = strings.TrimSpace(os.Getenv("SMTP_USER"))
	}

	return &Config{
		Port:                  port,
		AppBaseURL:            baseURL,
		DatabaseURL:           dbURL,
		JWTSecret:             []byte(jwtSecret),
		EncryptionKey:         encKey,
		LegacyEncryptionKey:   legacyKey,
		Net:                   netPol,
		DiscogsConsumerKey:    strings.TrimSpace(os.Getenv("DISCOGS_CONSUMER_KEY")),
		DiscogsConsumerSecret: strings.TrimSpace(os.Getenv("DISCOGS_CONSUMER_SECRET")),
		DiscogsPersonalToken:  strings.TrimSpace(os.Getenv("DISCOGS_PERSONAL_TOKEN")),
		DiscogsUserAgent:      ua,
		DiscogsAPIBase:        strings.TrimRight(strings.TrimSpace(os.Getenv("DISCOGS_API_BASE")), "/"),
		DiscogsWriteMode:      writeMode,
		StaticDir:             staticDir,
		UploadsDir:            uploadsDir,
		BackupDir:             backupDir,
		SMTPHost:              strings.TrimSpace(os.Getenv("SMTP_HOST")),
		SMTPPort:              smtpPort,
		SMTPUser:              strings.TrimSpace(os.Getenv("SMTP_USER")),
		SMTPPass:              strings.TrimSpace(os.Getenv("SMTP_PASS")),
		SMTPFromName:          smtpFromName,
		SMTPFromEmail:         smtpFromEmail,
	}, nil
}

// isPlaceholderSecret erkennt leere Werte und Platzhalter aus .env.example.
func isPlaceholderSecret(v string) bool {
	l := strings.ToLower(v)
	return l == "" || strings.Contains(l, "change_me") || strings.Contains(l, "changeme")
}

func (c *Config) EncryptString(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	block, err := aes.NewCipher(c.EncryptionKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

func (c *Config) DecryptString(encoded string) (string, error) {
	return decryptWithKey(c.EncryptionKey, encoded)
}

func decryptWithKey(key []byte, encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return "", errors.New("ciphertext too short")
	}
	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}
