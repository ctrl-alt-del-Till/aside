package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func InitDB(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = 15
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	if err := MigrateDB(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	return pool, nil
}

func MigrateDB(ctx context.Context, pool *pgxpool.Pool) error {
	schema := `
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS users (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	email TEXT UNIQUE NOT NULL,
	username TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	currency TEXT NOT NULL DEFAULT 'GBP',
	discogs_username TEXT DEFAULT '',
	discogs_oauth_token_enc TEXT DEFAULT '',
	discogs_oauth_secret_enc TEXT DEFAULT '',
	discogs_personal_token_enc TEXT DEFAULT '',
	discogs_connected_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS discogs_oauth_states (
	request_token TEXT PRIMARY KEY,
	request_secret_enc TEXT NOT NULL,
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	return_to TEXT DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS collection_items (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	media_type TEXT NOT NULL DEFAULT 'vinyl',
	artist TEXT NOT NULL,
	title TEXT NOT NULL,
	release_year INT,
	label TEXT DEFAULT '',
	catalog_number TEXT DEFAULT '',
	matrix_runout TEXT DEFAULT '',
	barcode TEXT DEFAULT '',
	country TEXT DEFAULT '',
	format_details TEXT DEFAULT '',
	genres JSONB NOT NULL DEFAULT '[]'::jsonb,
	styles JSONB NOT NULL DEFAULT '[]'::jsonb,
	tracklist JSONB NOT NULL DEFAULT '[]'::jsonb,
	cover_url TEXT DEFAULT '',
	thumb_url TEXT DEFAULT '',
	discogs_release_id BIGINT,
	discogs_master_id BIGINT,
	discogs_url TEXT DEFAULT '',
	media_condition TEXT NOT NULL DEFAULT 'VG+',
	sleeve_condition TEXT NOT NULL DEFAULT 'VG+',
	purchase_price NUMERIC(12,2),
	purchase_currency TEXT NOT NULL DEFAULT 'GBP',
	purchase_date DATE,
	purchase_source TEXT DEFAULT '',
	estimated_value NUMERIC(12,2),
	value_low NUMERIC(12,2),
	value_median NUMERIC(12,2),
	value_high NUMERIC(12,2),
	value_currency TEXT NOT NULL DEFAULT 'GBP',
	value_source TEXT DEFAULT '',
	value_updated_at TIMESTAMPTZ,
	notes TEXT DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_collection_user_created ON collection_items(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_collection_user_media ON collection_items(user_id, media_type);
CREATE INDEX IF NOT EXISTS idx_collection_user_barcode ON collection_items(user_id, barcode);
CREATE INDEX IF NOT EXISTS idx_collection_user_catno ON collection_items(user_id, catalog_number);
CREATE INDEX IF NOT EXISTS idx_collection_user_discogs ON collection_items(user_id, discogs_release_id);

ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS is_signed BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS signed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS lock_value BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS disc_count INT NOT NULL DEFAULT 1;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS vinyl_size TEXT NOT NULL DEFAULT '';
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS release_format TEXT NOT NULL DEFAULT '';
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS rpm TEXT NOT NULL DEFAULT '';

-- One-time backfill for existing rows that only have format_details populated
UPDATE collection_items
SET
	disc_count = CASE
		WHEN format_details ~ '^[0-9]+x' THEN GREATEST(1, CAST((regexp_match(format_details, '^([0-9]+)x'))[1] AS INT))
		ELSE disc_count
	END,
	release_format = CASE
		WHEN format_details ILIKE '%Box Set%' THEN 'Box Set'
		WHEN format_details ~* '\mLP\M' THEN 'LP'
		WHEN format_details ~* '\mEP\M' THEN 'EP'
		WHEN format_details ILIKE '%Single%' THEN 'Single'
		WHEN format_details ILIKE '%Album%' THEN 'Album'
		ELSE ''
	END,
	vinyl_size = CASE
		WHEN media_type <> 'vinyl' THEN ''
		WHEN format_details LIKE '%7"%' THEN '7"'
		WHEN format_details LIKE '%10"%' THEN '10"'
		WHEN format_details LIKE '%12"%' THEN '12"'
		WHEN format_details ~* '\mLP\M' THEN '12"'
		ELSE ''
	END,
	rpm = CASE
		WHEN media_type <> 'vinyl' THEN ''
		WHEN format_details LIKE '%45 RPM%' THEN '45'
		WHEN format_details LIKE '%78 RPM%' THEN '78'
		WHEN format_details LIKE '%33%' THEN '33'
		ELSE ''
	END
WHERE release_format = '' AND vinyl_size = '' AND format_details <> '';

UPDATE collection_items
SET rpm = '33'
WHERE media_type = 'vinyl' AND release_format = 'LP' AND rpm = '';

UPDATE collection_items
SET rpm = '45'
WHERE media_type = 'vinyl' AND vinyl_size = '7"' AND rpm = '';

CREATE TABLE IF NOT EXISTS item_photos (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	item_id UUID NOT NULL REFERENCES collection_items(id) ON DELETE CASCADE,
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	filename TEXT NOT NULL,
	caption TEXT NOT NULL DEFAULT '',
	is_signature BOOLEAN NOT NULL DEFAULT FALSE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
ALTER TABLE item_photos ADD COLUMN IF NOT EXISTS is_signature BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_item_photos_item ON item_photos(item_id, created_at ASC);

ALTER TABLE users ADD COLUMN IF NOT EXISTS is_admin BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE users ADD COLUMN IF NOT EXISTS public_share_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE users ADD COLUMN IF NOT EXISTS public_for_sale_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE users ADD COLUMN IF NOT EXISTS public_share_slug TEXT UNIQUE;

UPDATE collection_items
SET artist = TRIM(REGEXP_REPLACE(artist, '\s+\([0-9]+\)', '', 'g'))
WHERE artist ~ '\s+\([0-9]+\)';

UPDATE collection_items
SET label = TRIM(REGEXP_REPLACE(label, '\s+\([0-9]+\)', '', 'g'))
WHERE label ~ '\s+\([0-9]+\)';

ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE users ADD COLUMN IF NOT EXISTS custom_folders JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE users ADD COLUMN IF NOT EXISTS custom_locations JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE users ADD COLUMN IF NOT EXISTS default_folder TEXT NOT NULL DEFAULT '';
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS folders JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS artist_sort TEXT NOT NULL DEFAULT '';
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS play_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS last_played_at TIMESTAMPTZ;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS last_played_side TEXT NOT NULL DEFAULT '';
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS disc_plays JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_listing_id BIGINT;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_listing_status TEXT NOT NULL DEFAULT '';
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_listing_price NUMERIC(12,2);
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_listing_url TEXT NOT NULL DEFAULT '';
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_listing_allow_offers BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS community_have INT NOT NULL DEFAULT 0;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS community_want INT NOT NULL DEFAULT 0;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS original_year INT;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS shelf_location TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS email_tokens (
	token_hash TEXT PRIMARY KEY,
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	purpose TEXT NOT NULL,
	target_email TEXT NOT NULL DEFAULT '',
	expires_at TIMESTAMPTZ NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_email_tokens_user_purpose ON email_tokens(user_id, purpose);

CREATE TABLE IF NOT EXISTS wantlist_items (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	media_type TEXT NOT NULL DEFAULT 'vinyl',
	artist TEXT NOT NULL,
	title TEXT NOT NULL,
	release_year INT,
	label TEXT NOT NULL DEFAULT '',
	catalog_number TEXT NOT NULL DEFAULT '',
	country TEXT NOT NULL DEFAULT '',
	format_details TEXT NOT NULL DEFAULT '',
	cover_url TEXT NOT NULL DEFAULT '',
	thumb_url TEXT NOT NULL DEFAULT '',
	discogs_release_id BIGINT,
	discogs_master_id BIGINT,
	discogs_url TEXT NOT NULL DEFAULT '',
	target_price NUMERIC(10,2),
	estimated_value NUMERIC(10,2),
	value_currency TEXT NOT NULL DEFAULT 'GBP',
	priority TEXT NOT NULL DEFAULT 'normal',
	folders JSONB NOT NULL DEFAULT '[]'::jsonb,
	notes TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_wantlist_user ON wantlist_items(user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS playlists (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'manual',
	item_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
	filter_json JSONB NOT NULL DEFAULT '{}'::jsonb,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_playlists_user ON playlists(user_id, created_at DESC);

-- Phase 2: Abgleich mit Discogs (nur Erweiterungen)
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_instance_id BIGINT;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_folder_id INT;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_rating INT;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_date_added TIMESTAMPTZ;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_fields JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_synced_at TIMESTAMPTZ;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_local_only_since TIMESTAMPTZ;
CREATE UNIQUE INDEX IF NOT EXISTS idx_collection_user_instance ON collection_items(user_id, discogs_instance_id) WHERE discogs_instance_id IS NOT NULL;

ALTER TABLE wantlist_items ADD COLUMN IF NOT EXISTS discogs_rating INT;
ALTER TABLE wantlist_items ADD COLUMN IF NOT EXISTS discogs_notes TEXT NOT NULL DEFAULT '';
ALTER TABLE wantlist_items ADD COLUMN IF NOT EXISTS discogs_date_added TIMESTAMPTZ;
ALTER TABLE wantlist_items ADD COLUMN IF NOT EXISTS discogs_synced_at TIMESTAMPTZ;

-- Zuordnung der Discogs-Felder zu Zustand und Notizen, falls die Standardnamen fehlen
ALTER TABLE users ADD COLUMN IF NOT EXISTS discogs_field_map JSONB NOT NULL DEFAULT '{}'::jsonb;

CREATE TABLE IF NOT EXISTS discogs_folders (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	folder_id INT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	item_count INT NOT NULL DEFAULT 0,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	UNIQUE (user_id, folder_id)
);

CREATE TABLE IF NOT EXISTS discogs_fields (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	field_id INT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	field_type TEXT NOT NULL DEFAULT '',
	options JSONB NOT NULL DEFAULT '[]'::jsonb,
	lines INT NOT NULL DEFAULT 0,
	position INT NOT NULL DEFAULT 0,
	is_public BOOLEAN NOT NULL DEFAULT FALSE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	UNIQUE (user_id, field_id)
);

-- Papierkorb: gelöschte Exemplare und Wantlist-Einträge, 30 Tage
CREATE TABLE IF NOT EXISTS trash_items (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	item_id UUID NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	data JSONB NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_trash_user ON trash_items(user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS discogs_sync_state (
	user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	auto_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	confirmed_at TIMESTAMPTZ,
	last_run_at TIMESTAMPTZ,
	last_success_at TIMESTAMPTZ,
	last_error TEXT NOT NULL DEFAULT '',
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS discogs_sync_runs (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	mode TEXT NOT NULL,
	trigger TEXT NOT NULL,
	status TEXT NOT NULL,
	summary JSONB NOT NULL DEFAULT '{}'::jsonb,
	error TEXT NOT NULL DEFAULT '',
	started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	finished_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_sync_runs_user ON discogs_sync_runs(user_id, started_at DESC);

-- Phase 2b: Release-Details von Discogs (je Release einmal, unabhängig von der Anzahl Exemplare).
-- Werden laufend erneuert und nach sechs Stunden nicht mehr angezeigt.
CREATE TABLE IF NOT EXISTS discogs_releases (
	release_id BIGINT PRIMARY KEY,
	title TEXT NOT NULL DEFAULT '',
	country TEXT NOT NULL DEFAULT '',
	year INT,
	formats JSONB NOT NULL DEFAULT '[]'::jsonb,
	tracklist JSONB NOT NULL DEFAULT '[]'::jsonb,
	labels JSONB NOT NULL DEFAULT '[]'::jsonb,
	identifiers JSONB NOT NULL DEFAULT '[]'::jsonb,
	search_text TEXT NOT NULL DEFAULT '',
	fetched_at TIMESTAMPTZ,
	http_status INT NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	failures INT NOT NULL DEFAULT 0,
	next_attempt_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_discogs_releases_due ON discogs_releases(fetched_at NULLS FIRST);

-- Zustand des Hintergrundprozesses für die Release-Details (eine Zeile)
CREATE TABLE IF NOT EXISTS discogs_detail_state (
	id INT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
	paused BOOLEAN NOT NULL DEFAULT FALSE,
	last_error TEXT NOT NULL DEFAULT '',
	last_error_at TIMESTAMPTZ,
	last_fetch_at TIMESTAMPTZ,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO discogs_detail_state (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

-- Lokal angelegte Exemplare: „wartet auf Discogs“ (pending) oder dauerhaft „nur lokal“ (keep_local)
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_pending_since TIMESTAMPTZ;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS discogs_keep_local BOOLEAN NOT NULL DEFAULT FALSE;

-- Phase 2c: Servertexte als Code mit Werten (JSON {code, params, text}).
-- Die alten Textspalten bleiben; alte Zeilen erscheinen mit ihrem Text.
ALTER TABLE discogs_sync_state ADD COLUMN IF NOT EXISTS last_error_msg JSONB;
ALTER TABLE discogs_sync_runs ADD COLUMN IF NOT EXISTS error_msg JSONB;
ALTER TABLE discogs_releases ADD COLUMN IF NOT EXISTS last_error_msg JSONB;
ALTER TABLE discogs_detail_state ADD COLUMN IF NOT EXISTS last_error_msg JSONB;
ALTER TABLE trash_items ADD COLUMN IF NOT EXISTS reason_msg JSONB;
-- Phase 2c: Sprache der Oberfläche ('' = noch nicht gewählt)
ALTER TABLE users ADD COLUMN IF NOT EXISTS locale TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS discogs_match_decisions (
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	instance_id BIGINT NOT NULL,
	item_id UUID,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (user_id, instance_id)
);

-- Anmeldungen: ein Token gilt nur, solange seine Sitzung hier steht.
CREATE TABLE IF NOT EXISTS sessions (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);

-- Phase 3: Warteschlange für Änderungen zu Discogs (discogs_outbox.go).
-- discogs_write_epoch steigt bei „Alles verwerfen“ und jeder Wiederherstellung;
-- gesendet wird nur, was zur aktuellen epoch gehört.
ALTER TABLE users ADD COLUMN IF NOT EXISTS discogs_write_epoch BIGINT NOT NULL DEFAULT 1;
-- „Senden starten“: gilt nur für diese epoch und verfällt bei jedem Start mit off oder dry-run.
ALTER TABLE discogs_sync_state ADD COLUMN IF NOT EXISTS send_confirmed_epoch BIGINT;
ALTER TABLE discogs_sync_state ADD COLUMN IF NOT EXISTS send_confirmed_at TIMESTAMPTZ;
CREATE TABLE IF NOT EXISTS discogs_outbox (
	id BIGSERIAL PRIMARY KEY,
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	item_id UUID REFERENCES collection_items(id) ON DELETE SET NULL,
	kind TEXT NOT NULL,
	instance_id BIGINT NOT NULL,
	release_id BIGINT NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	value JSONB NOT NULL,
	base JSONB,
	state TEXT NOT NULL DEFAULT 'pending',
	epoch BIGINT NOT NULL,
	attempts INT NOT NULL DEFAULT 0,
	last_error_msg JSONB,
	dry_run JSONB,
	dry_run_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	sent_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_discogs_outbox_user_state ON discogs_outbox(user_id, state, id);
-- Nach dem Senden nachlesen: „wird geprüft“ (verifying) bis der Wert bei Discogs stimmt.
ALTER TABLE discogs_outbox ADD COLUMN IF NOT EXISTS verify_checks INT NOT NULL DEFAULT 0;
ALTER TABLE discogs_outbox ADD COLUMN IF NOT EXISTS next_check_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_discogs_outbox_item ON discogs_outbox(item_id, kind);
-- Zustand und Notizen (Phase 3b): Discogs-Feld laut Feldzuordnung zum Zeitpunkt der Änderung.
ALTER TABLE discogs_outbox ADD COLUMN IF NOT EXISTS field_id INT;
-- Hinzufügen (Phase 3c): vor dem Senden bekannte instance_ids des Release.
ALTER TABLE discogs_outbox ADD COLUMN IF NOT EXISTS known_instances JSONB;
-- Doppeltes Antippen von „Speichern“ legt nur ein Exemplar an.
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS create_key TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_collection_items_create_key ON collection_items(user_id, create_key) WHERE create_key IS NOT NULL;
-- Entfernen (Phase 3d): über der Schwelle erst nach Freigabe in den Einstellungen senden.
ALTER TABLE discogs_outbox ADD COLUMN IF NOT EXISTS remove_released BOOLEAN NOT NULL DEFAULT FALSE;
-- Kein vorausgewählter Zustand beim Hinzufügen: ohne Angabe bleibt er leer.
ALTER TABLE collection_items ALTER COLUMN media_condition SET DEFAULT '';
ALTER TABLE collection_items ALTER COLUMN sleeve_condition SET DEFAULT '';
-- Wantlist zu Discogs (Phase 3e): Einträge der Wantlist und Abhängigkeit
-- („In die Sammlung übernehmen“: Entfernen von der Wantlist erst nach dem Hinzufügen).
ALTER TABLE discogs_outbox ADD COLUMN IF NOT EXISTS want_id UUID REFERENCES wantlist_items(id) ON DELETE SET NULL;
ALTER TABLE discogs_outbox ADD COLUMN IF NOT EXISTS depends_on BIGINT;
CREATE INDEX IF NOT EXISTS idx_discogs_outbox_want ON discogs_outbox(want_id, kind);
-- Konflikte: dasselbe Feld in der App und bei Discogs geändert, oder Exemplar bei Discogs verschwunden.
CREATE TABLE IF NOT EXISTS discogs_conflicts (
	id BIGSERIAL PRIMARY KEY,
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	item_id UUID REFERENCES collection_items(id) ON DELETE SET NULL,
	outbox_id BIGINT,
	kind TEXT NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL,
	local_value JSONB,
	discogs_value JSONB,
	base_value JSONB,
	resolved_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_discogs_conflicts_user ON discogs_conflicts(user_id, resolved_at, id);
ALTER TABLE discogs_conflicts ADD COLUMN IF NOT EXISTS want_id UUID REFERENCES wantlist_items(id) ON DELETE SET NULL;
-- Eigene Felder (Phase 4), nur lokal: Definitionen mit stabiler ID, Werte je
-- Exemplar in collection_items.custom_values (Schlüssel = Feld-ID).
-- Gelöschte Felder (deleted_at) bleiben 30 Tage wiederherstellbar.
CREATE TABLE IF NOT EXISTS custom_fields (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	type TEXT NOT NULL CHECK (type IN ('text', 'select', 'bool', 'date', 'number')),
	options JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(options) = 'array'),
	position INT NOT NULL DEFAULT 0,
	deleted_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_custom_fields_name ON custom_fields(user_id, LOWER(name)) WHERE deleted_at IS NULL;
ALTER TABLE collection_items ADD COLUMN IF NOT EXISTS custom_values JSONB NOT NULL DEFAULT '{}'::jsonb
	CHECK (jsonb_typeof(custom_values) = 'object');
`
	if _, err := pool.Exec(ctx, schema); err != nil {
		return err
	}
	// Foto-Dateinamen: nur <user_id>/<id>.<jpg|png|webp> oder leer (siehe photo_files.go).
	// Neue Zeilen prüft die Datenbank sofort. Bestehende Zeilen werden geprüft,
	// wo möglich; ungültige alte Zeilen liefert der Server ohnehin nicht aus.
	if _, err := pool.Exec(ctx, `DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'item_photos_filename_check') THEN
			ALTER TABLE item_photos ADD CONSTRAINT item_photos_filename_check CHECK (
				filename = '' OR filename ~ ('^' || user_id::text || '/' || id::text || '\.(jpg|png|webp)$')) NOT VALID;
		END IF;
	END $$`); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE item_photos VALIDATE CONSTRAINT item_photos_filename_check`); err != nil {
		log.Printf("WARNUNG: Es gibt Foto-Zeilen mit ungültigem Dateinamen; sie werden nicht ausgeliefert: %v", err)
	}
	// Discogs-Anmeldung per OAuth gibt es nicht mehr, nur noch das persönliche
	// Token: gespeicherte OAuth-Zugänge und Zwischenstände verwerfen.
	if _, err := pool.Exec(ctx, `UPDATE users SET discogs_oauth_token_enc = '', discogs_oauth_secret_enc = ''
		WHERE COALESCE(discogs_oauth_token_enc, '') <> '' OR COALESCE(discogs_oauth_secret_enc, '') <> ''`); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `DELETE FROM discogs_oauth_states`); err != nil {
		return err
	}
	// Öffentliche Seiten und Verkauf gibt es nicht mehr: Freigaben abschalten.
	if _, err := pool.Exec(ctx, `UPDATE users SET public_share_enabled = FALSE, public_for_sale_enabled = FALSE
		WHERE public_share_enabled OR public_for_sale_enabled`); err != nil {
		return err
	}
	// ADMIN_EMAIL vergibt keine Rechte mehr: Admin ist das erste Konto.
	if os.Getenv("ADMIN_EMAIL") != "" {
		log.Printf("Hinweis: ADMIN_EMAIL wird nicht mehr ausgewertet und kann aus .env entfernt werden.")
	}
	return nil
}
