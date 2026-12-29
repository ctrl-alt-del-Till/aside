package main

import (
	"bytes"
	"context"
	"log"
)

// migrateLegacyEncryption schlüsselt Discogs-Tokens um, die noch mit dem
// früheren Ersatzschlüssel (aus JWT_SECRET) verschlüsselt sind. Werte, die
// sich schon mit ENCRYPTION_KEY entschlüsseln lassen, bleiben unverändert.
// Liefert die Zahl umgeschlüsselter Werte.
func migrateLegacyEncryption(ctx context.Context, db dbConn, cfg *Config) (int, error) {
	if len(cfg.LegacyEncryptionKey) != 32 || bytes.Equal(cfg.EncryptionKey, cfg.LegacyEncryptionKey) {
		return 0, nil
	}
	rows, err := db.Query(ctx, `SELECT id::text, COALESCE(discogs_oauth_token_enc, ''), COALESCE(discogs_oauth_secret_enc, ''),
		COALESCE(discogs_personal_token_enc, '') FROM users`)
	if err != nil {
		return 0, err
	}
	type row struct {
		id   string
		vals [3]string
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.vals[0], &r.vals[1], &r.vals[2]); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	changed := 0
	for _, r := range list {
		dirty := false
		for i, v := range r.vals {
			if v == "" {
				continue
			}
			if _, err := cfg.DecryptString(v); err == nil {
				continue
			}
			plain, err := decryptWithKey(cfg.LegacyEncryptionKey, v)
			if err != nil {
				log.Printf("WARNUNG: Discogs-Zugang von Konto %s lässt sich mit keinem Schlüssel entschlüsseln; bitte neu verbinden.", r.id)
				continue
			}
			enc, err := cfg.EncryptString(plain)
			if err != nil {
				return changed, err
			}
			r.vals[i] = enc
			dirty = true
			changed++
		}
		if dirty {
			if _, err := db.Exec(ctx, `UPDATE users SET discogs_oauth_token_enc = $2, discogs_oauth_secret_enc = $3,
				discogs_personal_token_enc = $4 WHERE id::text = $1`, r.id, r.vals[0], r.vals[1], r.vals[2]); err != nil {
				return changed, err
			}
		}
	}
	// Kurzlebige OAuth-Zwischenstände nicht umschlüsseln, sondern verwerfen.
	_, _ = db.Exec(ctx, `DELETE FROM discogs_oauth_states`)
	return changed, nil
}
