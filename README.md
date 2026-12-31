# VinylVault

> aside basiert auf [vinyl-vault von layolayo](https://github.com/layolayo/vinyl-vault) und steht wie das Original unter der AGPL-3.0.

A self-hostable, mobile-first PWA & web app for cataloging physical music collections (**Vinyl, CDs, Cassettes & Box Sets**) with **Discogs two-way sync**, Marketplace valuation & profit/loss tracking, **Crate Dig Mode**, **Wantlist**, **Signed Sleeve & Signature Photo** management, **Circles**, **For Sale Showcase**, **Vault Quiz**, and **Insurance Valuation PDF** export.

## Screenshots

| Collection Grid & Demand Tiers | Record Detail, Valuation & Marketplace |
|---|---|
| ![Collection Grid](docs/screenshots/collection.png) | ![Record Detail](docs/screenshots/record-detail.png) |

| Portfolio & Profit / Loss | Public For Sale Showcase |
|---|---|
| ![Portfolio & P/L](docs/screenshots/portfolio.png) | ![For Sale Showcase](docs/screenshots/for-sale.png) |

## Highlights

- **Discogs Integration:** Barcode, catalog #, matrix/runout, and compound searches (`artist: no-man; love you to bits`), two-way collection import/push, live condition-based valuations, Discogs Demand tiers (`Grail` / `Sought` / `Steady` / `Common`), and direct **List on Discogs Marketplace** (`Draft` or `For Sale` with `Allow Offers`).
- **Crate Dig Mode:** Record-fair & shop companion with live camera barcode scanner, instant vault/wantlist duplicate check, Want/Have demand badges, and runout/pressing inspection.
- **Photos & Signed Copies:** In-app mobile/desktop camera capture, crop/rotate (`Full` / `1:1` / `4:3` / `3:4`), signature photo tagging, and a central Photo Manager.
- **Independent Public Sharing:** Separate toggles for a **Visitor QR Collection** (`/share/<slug>`, zero pricing/private data) and a **For Sale Showcase** (`/for-sale/<slug>`, showing your actual sleeve & signature photos alongside asking prices and Discogs links).
- **Multi-Disc & Box Sets:** Collapsible album sections, per-album **Log Spin** tracking, and smart **Grouped / Split** grid mode.
- **Portfolio & Vault Quiz:** Profit/Loss breakdown, CSV/JSON backup, printable **Insurance Valuation PDF**, and a built-in trivia quiz generated from your own collection.

## Architecture

- **Backend:** Go (`net/http`, `pgx/v5`, built-in per-IP rate limiting) serving both `/api/*` and the React PWA.
- **Frontend:** React + TypeScript + Vite PWA.
- **Database:** PostgreSQL.

## Quick Start (Docker Compose)

```bash
git clone https://github.com/ctrl-alt-del-Till/aside.git
cd aside
cp .env.example .env
```

Edit `.env` and set strong random values for `JWT_SECRET`, `ENCRYPTION_KEY`, and `POSTGRES_PASSWORD` (e.g. `openssl rand -hex 32`). The app refuses to start with the placeholders from `.env.example`. The first account you create becomes the admin; after that, registration is closed.

Create the backup folder (the app container runs as non-root UID 1000):

```bash
mkdir -p backups && sudo chown 1000:1000 backups
```

Then start VinylVault + PostgreSQL:

```bash
docker compose up -d --build
```

Open `http://localhost:8092` and create your account.

## Zugriff: Tailscale mit HTTPS und Heimnetz (aside)

Die App lauscht im Container auf Port 8092. Docker veröffentlicht den Port
standardmäßig nur auf `127.0.0.1` des Hosts (`BIND_ADDR` in `.env`).

**Tailscale mit HTTPS** (Scanner, Kamera und Teilen brauchen HTTPS):

```bash
tailscale serve --bg --https=443 http://127.0.0.1:8092
```

In `.env`: `APP_BASE_URL=https://<name>.<tailnet>.ts.net`.

**Direkt im Heimnetz** über `http://<IP>:8092`, zusätzlich zu Tailscale:

```
BIND_ADDR=0.0.0.0
ALLOWED_ORIGINS=http://<IP>:8092
```

`tailscale serve` zeigt weiter auf `127.0.0.1:8092` und funktioniert in beiden
Fällen. Ohne HTTPS weist die App in den Einstellungen darauf hin, dass Scanner
und Teilen dort nicht gehen und die Verbindung unverschlüsselt ist.

**Erlaubte Adressen:** Die App beantwortet nur Anfragen an die Hosts aus
`APP_BASE_URL`, `ALLOWED_ORIGINS` und `localhost` (Schutz gegen DNS-Rebinding).
Schreibende Anfragen müssen von einer dieser Adressen kommen (`Origin`). Andere
Adressen bekommen `421`; das Log nennt den abgelehnten Host.

**Absenderadressen im Container** (wichtig für `X-Forwarded-*` und den Schutz
gegen Durchprobieren):

| Weg | Absender im Container | X-Forwarded-* |
|---|---|---|
| `tailscale serve` → `127.0.0.1:8092` auf dem Host | Gateway des Docker-Netzes (z. B. `172.18.0.1`), weil Docker Verbindungen an `127.0.0.1` über seinen Proxy weiterreicht | wird ausgewertet |
| Heimnetz → `http://<IP>:8092` | die eigene Adresse des Geräts im Heimnetz, Docker leitet per NAT weiter | wird ignoriert |

Vertrauenswürdig sind standardmäßig `127.0.0.0/8`, `::1` und das Gateway des
Containers. Das Log nennt beim Start die erkannten Proxys und bei jeder
fehlgeschlagenen Anmeldung Absender und Weg. Mit `TRUSTED_PROXIES` (Liste von
IPs oder CIDRs, `none` für keinen) lässt sich das festlegen. Das Cookie bekommt
`Secure` nur, wenn die Anfrage über HTTPS kam.

Prüfen auf dem Server: einmal über jede Adresse falsch anmelden, dann
`docker compose logs app | grep "Fehlgeschlagene Anmeldung"`. Über Tailscale
muss `über Proxy: true` und die Tailnet-Adresse (`100.x.y.z`) erscheinen, aus
dem Heimnetz `über Proxy: false` und die Adresse des Geräts.

## Connecting Discogs

In den Einstellungen unter „Discogs“ ein persönliches Token eintragen
(<https://www.discogs.com/settings/developers> → „Generate new token“). Eine
Anmeldung per OAuth gibt es nicht.

## Local Development

```bash
# Backend (requires PostgreSQL running & .env configured)
cd backend && go run .

# Frontend dev server (proxies /api to backend)
cd frontend && npm install && npm run dev
```

### Prüfung vor jedem Push

`scripts/install-tools.sh` installiert gitleaks, staticcheck und govulncheck in
festen Versionen und aktiviert den pre-push-Hook (`core.hooksPath=.githooks`).
Der Hook wird nie umgangen. Er

- bricht ab bei uncommitteten Änderungen, neuen Dateien oder wenn ein gepushter
  Branch nicht auf den ausgecheckten Commit zeigt (geprüft wird, was gepusht
  wird),
- bricht bei jedem Git-Fehler ab, auch wenn der Stand auf dem Server lokal
  unbekannt ist (dann erst `git fetch`),
- verlangt für eigene Commits die GitHub-noreply-Adresse und für alle neuen
  Commits GitHub-noreply-Adressen,
- startet `scripts/check.sh` mit allen gepushten Bereichen.

`scripts/check.sh` prüft: gitleaks und private Daten (`scripts/check-private.sh`:
keine `.env`, Sicherungen, Exporte, Dumps, Tailscale-Namen, Adressen aus
privaten Netzen oder private E-Mail-Adressen), go vet, staticcheck,
gofmt, govulncheck, npm audit, die Hook-Tests (`scripts/test-hook.sh`), Go-Tests,
Vitest und Build. Dieselbe Prüfung läuft in GitHub Actions über die ganze
Historie. Bestehende gitleaks-Funde stehen in `.gitleaks-baseline.json`,
Ausnahmen für private Daten einzeln und begründet in
`.ci/privat-ausnahmen.txt`. staticcheck läuft ohne Ausnahmeliste, nur ST1005
ist in `backend/staticcheck.conf` abgeschaltet. Ohne `TEST_DATABASE_URL`
warnt die Prüfung deutlich, dass die Datenbanktests übersprungen werden.

### Tests

Database tests need their own throwaway database whose name ends in `_test`
(they drop and recreate its schema). Never point them at a real database.

```bash
cd backend
TEST_DATABASE_URL=postgres://user:pass@localhost:5432/aside_test?sslmode=disable \
REQUIRE_DB_TESTS=1 go test -count=1 -p 1 ./...
```

Without `TEST_DATABASE_URL` the database tests are skipped, unless
`REQUIRE_DB_TESTS=1` is set (as in CI), which makes them fail instead.

## Sicherung (aside)

- **Einstellungen → Sicherung**: CSV-Export (UTF-8 mit BOM, Trennzeichen
  wählbar, Standard Semikolon) und JSON-Vollsicherung. Auf dem iPhone die
  Datei laden und dann „Teilen“ tippen.
- **Automatisch**: täglich 03:30 Uhr (Europe/Berlin) CSV und JSON je Konto
  nach `./backups/<Konto-ID>/`. Tägliche Sicherungen bleiben 14 Tage, die
  7 neuesten immer. Von den Sicherungen vor einer Änderung (Abgleich, Neu
  einlesen, „Alles verwerfen“, Wiederherstellung) bleiben die 5 neuesten,
  unabhängig vom Alter. Ist der Ordner nicht beschreibbar, steht das im Log
  und in der App.
- **Gespeicherte Sicherungen** lassen sich in der App einzeln herunterladen
  und löschen (tägliche CSV und JSON zusammen). Die letzte JSON-Sicherung
  lässt sich nicht löschen.
- **Wiederherstellung** aus einer JSON-Sicherung mit Vorschau. Ersetzt alle
  lokalen Daten des Kontos; vorher wird der aktuelle Stand als
  `aside-vor-wiederherstellung-….json` gesichert. Es wird nichts an Discogs
  gesendet, Fotodateien werden nie gelöscht.
- Sicherungen enthalten private Daten: `backups/` und `aside-*.json/csv`
  sind in `.gitignore` und `.dockerignore`.

### Wiederherstellung auf einem neuen Server

Nach einem Totalausfall hat das neu angelegte Konto eine neue Konto-ID. Die
JSON-Sicherung lässt sich trotzdem einspielen: Die Dateinamen der Fotos
(`<Konto-ID>/<Foto-ID>.jpg`) werden dabei auf die neue Konto-ID umgeschrieben.
Die Fotodateien selbst stehen nicht in der Sicherung, sondern im Docker-Volume
`uploads`.

1. **Vom alten Server** (oder aus dem Proxmox-Backup) holen:
   - die neueste tägliche Sicherung `backups/<alte Konto-ID>/aside-JJJJ-MM-TT.json`
     (oder eine selbst exportierte `aside-sicherung-….json`),
   - den Inhalt des Upload-Volumes, z. B. als Archiv:
     ```bash
     docker volume ls | grep uploads   # Name: <Projekt>_uploads
     docker run --rm -v <Projekt>_uploads:/data -v "$PWD":/out alpine tar czf /out/uploads.tgz -C /data .
     ```
   - die `.env`.
2. **Neuer Server:** Repository klonen, die alte `.env` nach `.env` kopieren
   und prüfen (`APP_BASE_URL`, `BIND_ADDR`, `ALLOWED_ORIGINS`, gültige
   `JWT_SECRET` und `ENCRYPTION_KEY`). Dann:
   ```bash
   mkdir -p backups && sudo chown 1000:1000 backups
   docker compose up -d --build
   ```
3. **Konto anlegen:** App öffnen und registrieren. Das erste Konto wird Admin,
   danach ist die Registrierung geschlossen.
4. **Neue Konto-ID** ermitteln:
   ```bash
   docker compose exec db psql -U vinylvault -d vinylvault -tAc "SELECT id FROM users"
   ```
5. **Fotos einspielen** und den Ordner auf die neue Konto-ID umbenennen:
   ```bash
   docker run --rm -v <Projekt>_uploads:/data -v "$PWD":/in alpine sh -c \
     'tar xzf /in/uploads.tgz -C /data && mv /data/<alte Konto-ID> /data/<neue Konto-ID> && chown -R 1000:1000 /data'
   ```
6. **Sicherung einspielen:** Einstellungen → Sicherung → JSON-Datei wählen.
   Die Vorschau nennt Fotos, deren Datei fehlt; die Wiederherstellung läuft
   trotzdem. Dann „Wiederherstellen“.
7. **Discogs neu verbinden:** Das Discogs-Token steht nicht in der Sicherung.
   In den Einstellungen neu eintragen und die erste Abgleich-Vorschau
   bestätigen; der automatische Abgleich startet erst danach.

## Discogs-Abgleich (aside)

- **Einstellungen → Discogs-Abgleich**: liest Sammlung, Ordner, Felder und
  Wantlist von Discogs. Zuerst eine Vorschau (neu, geändert, entfällt, nicht
  bei Discogs, unklare Fälle); erst nach deren Bestätigung läuft der Abgleich
  automatisch alle 4 Stunden. Nach einer Wiederherstellung wieder erst
  Vorschau.
- Lokale Daten (Standort, Fotos, Playlists, Abspielzähler, Kaufdaten) bleiben
  erhalten. Doppelte Exemplare sind erlaubt und werden nie zusammengeführt.
- Gelöscht wird nur nach vollständigem Laden, nie bei 0 Exemplaren, mehr als
  5 auf einmal nur nach Bestätigung. Gelöschtes liegt 30 Tage im Papierkorb.
- **Neu einlesen** und **Alles verwerfen** (Bestätigungswort VERWERFEN),
  jeweils mit automatischer Sicherung vorher.
- `DISCOGS_WRITE_MODE=off` (Standard) sperrt jeden Schreibzugriff zu Discogs.
  Mit `dry-run` sammelt die App Änderungen an Bewertung und Discogs-Ordner und
  zeigt unter Einstellungen → „Änderungen zu Discogs“, was sie senden würde.
  Mit `on` sendet sie erst nach „Senden starten“; die Bestätigung verfällt bei
  jedem Start mit `off` oder `dry-run` und nach „Alles verwerfen“ oder einer
  Wiederherstellung. Vor dem ersten echten Senden siehe CLAUDE.md
  („Neuaufbau vor dem ersten echten Schreiben“).
- Höchstens 60 Anfragen pro Minute; `X-Discogs-Ratelimit-*` und 429 werden
  beachtet.
- **Release-Details** (Land, Format mit „Ausführung“, Tracklist, Barcodes,
  Matrix) lädt ein Hintergrundprozess je Release einmal und erneuert sie
  laufend (alle Releases über fünf Stunden verteilt, beim Aufholen höchstens
  20 Anfragen pro Minute, Suche und Scan haben Vorrang). Älter als sechs
  Stunden werden sie nicht angezeigt. Pause in den Einstellungen.
- Lokal angelegte Platten „warten auf Discogs“ und werden nur eindeutig
  automatisch zugeordnet; „dauerhaft nur lokal“ wird nie verknüpft.
- **Gleiche Alben zusammenfassen** (Master-ID, sonst Release-ID) zeigt z. B.
  „3 Exemplare, 2 Versionen“; aufgeklappt jedes Exemplar mit Standort.

## Reverse Proxy (HTTPS)

See [`scripts/Caddyfile.snippet`](scripts/Caddyfile.snippet) for a ready-to-use Caddy HTTPS config with automatic rotating access logs and scanner blocking.

## Contributing & Hosting

Contributions, issues, and PRs are welcome! VinylVault is free to self-host forever, with optional low-cost managed hosting planned for collectors who want a zero-setup experience.

## License

VinylVault is licensed under the **GNU Affero General Public License v3.0 (AGPLv3)** — see [`LICENSE`](LICENSE) for full terms. You are free to self-host, modify, and contribute; any hosted derivative must also be shared under AGPLv3.
