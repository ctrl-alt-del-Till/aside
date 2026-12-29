# aside – vinyl crate (Fork von layolayo/vinyl-vault)

## Ziel
Web-App fürs iPhone, mit der ein einzelner Nutzer seine 400 bis 500 Schallplatten an einer Stelle pflegt.
Alles, was Discogs speichern kann, ist mit Discogs synchron. Zusätzliche eigene Felder gibt es nur lokal.
Die App läuft per Docker Compose in einem LXC auf Proxmox und ist nur über Tailscale erreichbar.

## Technik
- Backend: Go (`backend/`), PostgreSQL. Frontend: React, TypeScript, Vite (`frontend/`).
- Bestehenden Aufbau behalten, kein Wechsel von Framework oder Datenbank.
- Lizenz AGPL-3.0: Lizenzdatei und Hinweise auf das Original erhalten.
- Der Server ist schwach (Celeron N3450). Keine schweren Dienste ergänzen.

## Arbeitsweise
- Immer nur eine Phase bearbeiten. Zuerst einen Plan zeigen und auf Freigabe warten.
- Kleine Commits. Nach jeder Phase: Tests grün, `npm run build` und `go build` fehlerfrei.
- Datenbankänderungen nur als Erweiterung in `backend/db.go`. Bestehende Daten bleiben erhalten.
- Tests sprechen nie mit dem echten Discogs-Konto, sondern mit einem nachgebauten Testserver.
- Das Repo ist öffentlich. Tokens, `.env`, Backups und Exporte nie committen und nie ins Log schreiben.
- Oberfläche auf Deutsch und Englisch (ab Phase 2c). Deutsch ist die Ausgangssprache aller Texte,
  neue Texte immer in beiden Sprachen. Zuerst für 390 px Breite gestalten, dann für größere Bildschirme.

## Prüfung vor jedem Push
- `main` ist auf GitHub geschützt (Regelsatz „main schützen“, ohne Ausnahmen): Änderungen nur per
  Pull Request, die Prüfungen `pruefung` und `e2e` müssen grün sein, kein Force-Push, kein Löschen.
  Nie direkt auf `main` pushen, immer auf einem eigenen Branch arbeiten.
- Den Hook nie umgehen (kein `--no-verify`). Schlägt er fehl, die Ursache beheben.
- Einrichten mit `scripts/install-tools.sh`: Werkzeuge in festen Versionen, `core.hooksPath=.githooks`.
- `.githooks/pre-push` prüft genau den gepushten Stand: Abbruch bei uncommitteten Änderungen, neuen
  Dateien, nicht ausgechecktem Branch und bei jedem Git-Fehler (auch unbekannter Stand auf dem Server).
- Eigene Commits nur mit `73937489+ctrl-alt-del-Till@users.noreply.github.com`, alle neuen Commits
  nur mit GitHub-noreply-Adressen.
- Danach `scripts/check.sh` für alle gepushten Bereiche: gitleaks, private Daten
  (`scripts/check-private.sh`), gofmt, go vet, staticcheck, govulncheck, npm audit, Hook-Tests
  (`scripts/test-hook.sh`), Go-Tests, Vitest, Build. GitHub Actions führt dasselbe über die ganze
  Historie aus.
- Private Daten: keine `.env`, Sicherungen, Exporte, Dumps, Uploads, `*.ts.net`, Adressen aus
  192.168/16 und 100.64/10, keine privaten E-Mail-Adressen. Ausnahmen nur einzeln und begründet in
  `.ci/privat-ausnahmen.txt`.
- Bestehende gitleaks-Funde (Testwerte) stehen in `.gitleaks-baseline.json`. staticcheck ohne
  Ausnahmeliste, nur ST1005 ist abgeschaltet (`backend/staticcheck.conf`).
- Datenbanktests immer mit lokaler Test-Datenbank (`TEST_DATABASE_URL`, Name endet auf `_test`).
  Ohne sie warnt die Prüfung deutlich; eine Abnahme gilt dann nicht.

## Review am Ende jeder Phase
Vor dem Merge, nachdem die Tests grün sind.
- Sicherheit: Anmeldung, Zugriff nur auf eigene Daten, SQL-Injection, XSS, CSRF, Pfade und Uploads,
  SSRF, Verschlüsselung des Discogs-Tokens, Logs, Abhängigkeiten, Docker-Rechte.
- Je API-Endpunkt ein Test ohne Anmeldung und einer mit fremdem Konto. `TestRouteAccess`
  (`backend/sec_routes_test.go`) fragt alle Routen aus `backend/routes.go` automatisch ab; neue Routen
  dort in `expectedRoutes` einordnen.
- Code: doppelter, toter und überflüssiger Code.
- Ergebnis als Liste mit Schweregrad. Erst nach Freigabe beheben.
- Offene Lücken nicht im öffentlichen Repo nennen (keine Issues, Commits, Kommentare oder Doku),
  nur im Gespräch.

## Ausgangslage im Code
- `handleDiscogsImport` (`backend/discogs.go`) überspringt bereits vorhandene Releases. Doppelte Exemplare gehen dabei verloren.
- Es wird keine `instance_id` gespeichert.
- `handleDiscogsPush` und `handleDiscogsSyncConditions` nutzen fest die Feld-IDs 1 bis 3 und füllen nur leere Felder.
- Anlegen, Ändern und Löschen in `backend/collection.go` lösen keinen Aufruf bei Discogs aus.
- Die Wantlist wird nur importiert.
- `shelf_location` (Standort) gibt es schon, mit Filter und Mehrfachbearbeitung.
- Der CSV-Export (`handleExportCollection`) enthält weder Standort noch Ordner. Der JSON-Export enthält beides.
- `frontend/public/sw.js` lässt `/api/` immer am Cache vorbei. Offline gibt es daher keine Daten.
- Die Suche (`frontend/src/filters.ts`) findet nur zusammenhängende Teilstrings.

## Discogs-API
- Doku: https://www.discogs.com/developers
- Höchstens 60 Anfragen pro Minute. Die Header `X-Discogs-Ratelimit-*` auswerten, bei 429 warten.
- Exemplare lesen: `GET /users/{u}/collection/folders/0/releases`, 100 pro Seite
- Hinzufügen: `POST /users/{u}/collection/folders/{f}/releases/{r}`, liefert `instance_id`. Ordner 0 ist nicht erlaubt.
- Bewertung oder Ordner ändern: `POST .../folders/{f}/releases/{r}/instances/{i}` mit `rating` oder `folder_id`
- Exemplar löschen: `DELETE .../folders/{f}/releases/{r}/instances/{i}`
- Felder auflisten: `GET /users/{u}/collection/fields`
- Feld schreiben: `POST .../instances/{i}/fields/{field_id}` mit `value`. Bei Auswahlfeldern muss der Wert exakt einer Option entsprechen.
- Neue Felder lassen sich nicht per API anlegen, nur auf der Discogs-Website.
- Wantlist: `PUT`, `POST` und `DELETE /users/{u}/wants/{r}`, mit `notes` und `rating`
- Angezeigte Discogs-Inhalte dürfen höchstens sechs Stunden veraltet sein.
  - Abweichung (entschieden 28.12.2026): Streng gilt das für die Release-Details (Land, Format,
    Tracklist, Identifiers aus `discogs_releases`). Älter als sechs Stunden werden sie ausgeblendet,
    mit dem Hinweis „Discogs-Details nicht aktuell“. Für die Daten aus dem Abgleich (Künstler, Titel,
    Cover, Zustand) bleibt es bei der Warnung in den Einstellungen; sie werden nicht ausgeblendet.
    Eigene Daten wie der Standort sind immer sichtbar.
- Den in den API-Bedingungen verlangten Hinweis auf Discogs anzeigen.

---

## Phase 1: Export und Backup
Kommt zuerst, damit vor jedem Schreibzugriff eine Sicherung existiert.

- CSV-Export um alle Felder erweitern: Standort, Ordner, Discogs-Release-ID, Hinzugefügt-am. Felder aus späteren Phasen (`instance_id`, Bewertung, Discogs-Felder, eigene Felder) dort jeweils ergänzen.
- UTF-8 mit BOM. Trennzeichen wählbar, Standard ist Semikolon für deutsches Excel.
- Zellen, die mit `=`, `+`, `-` oder `@` beginnen, gegen Ausführung als Formel absichern.
- JSON-Export als vollständige Sicherung samt Wantlist, Playlists, Standorten und eigenen Feldern.
- Wiederherstellung aus JSON mit Vorschau. Sie ändert nur lokale Daten und sendet nichts an Discogs.
- Täglich automatisch CSV und JSON in einen eigenen Ordner schreiben. 30 Tage aufheben.
- Auf dem iPhone: Knopf „Sammlung exportieren“, der das Teilen-Menü öffnet.

Fertig, wenn Export, Leeren einer Testdatenbank und Wiederherstellung denselben Stand ergeben.

## Phase 2: Von Discogs lesen
- `instance_id` je Exemplar speichern. Duplikate sind erlaubt.
- Der Nutzer besitzt bewusst doppelte Exemplare und mehrere Versionen desselben Albums. Nie automatisch zusammenführen oder löschen.
- Jedes Exemplar hat eigenen Standort, Zustand, Notizen und (ab Phase 4) eigene Felder.
- In der Übersicht gleiche Alben auf Wunsch über die Master-ID gruppieren, mit Anzahl, z. B. „3 Exemplare, 2 Versionen“. Aufklappen zeigt alle einzeln.
- Version gut erkennbar anzeigen: Farbe, Land, Jahr, Katalognummer.
- Beim Hinzufügen einer vorhandenen Platte nur hinweisen, nicht blockieren: „Schon 1x vorhanden (Regal links). Weiteres Exemplar hinzufügen?“
- Bestehende Datensätze über die Release-ID zuordnen, ohne Standorte zu verlieren. Unklare Fälle anzeigen, nicht raten.
- Ordner, Bewertung, Hinzugefügt-am, Wantlist und alle Discogs-Felder übernehmen. Felddefinitionen laden, keine festen IDs.
- Abgleich alle vier Stunden und per Knopf.
- Lokal nur löschen, wenn alle Seiten fehlerfrei geladen wurden. Sollen mehr als 5 Exemplare auf einmal verschwinden, nachfragen.
- Gelöschte Datensätze 30 Tage in einem Papierkorb behalten.

Ausgangslage 28.12.2026: 445 Exemplare bei Discogs, 429 in der App. Die 16 fehlenden waren Duplikate.

Stand 28.12.2026: Phase 2a (Abgleich, Papierkorb, Neu einlesen; PR #2) ist gemergt und läuft auf dem
Server mit echten Daten: 445 von 445 Exemplaren, zweite Vorschau ohne Änderungen. Phase 2b
(Release-Details, gleiche Alben zusammenfassen, Versionsanzeige, Hinweis beim Hinzufügen; PR #3) ist
gemergt.

Fertig, wenn die Anzahl mit Discogs übereinstimmt und ein zweiter Lauf nichts mehr ändert.

### Komplett neu aus Discogs einlesen
- Knopf in den Einstellungen mit zwei Varianten:
  a) „Neu einlesen“ (Standard): Discogs-Daten vollständig ersetzen. Rein
     lokale Daten (Standort, Fotos, Playlists, Abspielzähler, Kaufdaten,
     später eigene Felder) bleiben erhalten, Zuordnung über instance_id.
     Interne IDs beibehalten.
  b) „Alles verwerfen“: auch lokale Daten der Sammlung löschen. Bestätigung
     durch Eintippen eines Wortes. Konto, Einstellungen, Discogs-Token und
     Sicherungen bleiben.
- Ablauf: automatische Sicherung, dann alle Seiten von Discogs laden und auf
  Vollständigkeit prüfen, dann in einer Transaktion ersetzen. Bei jedem
  Fehler bleibt der alte Stand unverändert.
- Vorher eine Vorschau: Anzahl neu, geändert, entfällt. Exemplare, die nur
  lokal existieren, einzeln auflisten.
- Schreibt nie etwas zu Discogs. Ab Phase 3 gesperrt, solange ungesendete
  Änderungen in der Warteschlange stehen.
- Tests: Abbruch mitten im Laden, Duplikate, Erhalt der lokalen Daten.

## Phase 2c: Deutsch und Englisch
Kommt vor Phase 3.

- Eigenes, schlankes i18n ohne Zusatzbibliothek: `frontend/src/i18n/de.ts` ist die Quelle,
  `en.ts` ist gegen deren Typ geprüft (fehlende oder überzählige Schlüssel scheitern bei `tsc`).
  Mehrzahl, Datum und Zahlen über `Intl` mit der gewählten Sprache.
- Englisch ist britisch („colour“). Die Währung ist eine eigene Einstellung und hängt nicht an der
  Sprache.
- Sprachwahl in den Einstellungen und auf der Anmeldeseite. Vor der Anmeldung: deutscher Browser
  Deutsch, alle anderen Englisch. Nach der Anmeldung gilt die Einstellung im Konto (`users.locale`).
  `html lang` folgt der Sprache. Wechsel ohne Neuladen.
  - Abweichung (entschieden bei der Umsetzung): `users.locale` steht nicht in der Sicherung, damit eine
    Wiederherstellung die gewählte Sprache nicht umstellt.
- Alles übersetzen: sichtbare Texte, `placeholder`, `title`, `aria-label`, `alt`, Toasts,
  Bestätigungsdialoge, Mails und das Bestätigungswort (VERWERFEN / DISCARD).
- Server liefert Codes mit Werten statt fertiger Texte: Fehler, Begründungen in der
  Abgleich-Vorschau, Sperrhinweise, `last_error`, Status von Abgleich, Details und Sicherung. In der
  Datenbank Codes speichern. Alte gespeicherte Texte unverändert anzeigen. Logs bleiben deutsch.
- Unverändert: die Discogs-Hinweise laut API-Bedingungen, Zustandsangaben (M, NM, VG+),
  Discogs-Feldnamen.
- Funktionen, die laut Phase 6 wegfallen (Quiz, Verkauf, öffentliche Seiten, Gewinn und Verlust,
  Nachfrage-Stufen), nicht übersetzen, sondern schon in 2c ausblenden, damit kein gemischter Text
  sichtbar bleibt.
- Exporte: CSV-Spaltenköpfe und Dateinamen in der gewählten Sprache, Trennzeichen frei wählbar. Die
  tägliche Sicherung bleibt deutsch. Die JSON-Struktur ist sprachunabhängig.
- Name „aside“, Untertitel „vinyl crate“ und Manifest (`name` „aside – vinyl crate“, `short_name`
  „aside“) schon jetzt, in beiden Sprachen gleich. Logo und Optik bleiben in Phase 6. Interne Namen
  nicht ändern.
- Tests: gleiche Schlüssel und Platzhalter in beiden Sprachen, Mehrzahl, jede Fehlerantwort hat
  einen Code, Wiederherstellung einer deutschen Sicherung mit englischer Oberfläche, Sprachwechsel
  ohne Neuladen, Browsertests bei 375 und 390 px in beiden Sprachen mit Screenshots. `check.sh`
  sucht fest eingebaute Texte (auch in den Attributen, Toasts und Dialogen oben); nur neue Funde
  lassen die Prüfung scheitern.

Fertig, wenn beide Sprachen vollständig sind, die Browsertests in beiden Sprachen ohne waagerechtes
Scrollen bestehen und keine fest eingebauten Texte dazukommen.

## Standort als Auswahlliste
Kommt vor Phase 3.

- Standort überall als Auswahl statt Freitext (Detailansicht, Mehrfachbearbeitung, Hinzufügen), mit
  Suchfeld und den 5 zuletzt genutzten Orten oben (je Gerät).
- „Neuen Ort anlegen …“ direkt in der Auswahl.
- Orte sind verschachtelt (Regal / Fach). Vergleiche segmentweise ohne Groß-/Kleinschreibung. Weicht ein
  gespeicherter Ort nur in Groß-/Kleinschreibung von einem vorhandenen ab, gilt die vorhandene
  Schreibweise.
- In den Einstellungen: anlegen, umbenennen, verschieben, sortieren (von Hand und „Alphabetisch
  sortieren“), zusammenführen, löschen (Exemplare wahlweise in einen anderen Ort oder ohne Standort).
- Umbenennen, Zusammenführen, Löschen und Sortieren jeweils in einer Transaktion mit Sperre auf die
  users-Zeile; bei einem Fehler wird alles zurückgerollt. Reine Änderung der Groß-/Kleinschreibung ist
  Umbenennen. Zusammenführen vereint gleichnamige Unterfächer. Nichts in den Ort selbst oder eines seiner
  Unterfächer verschieben.
- Ähnliche Schreibweisen (Leerzeichen, Bindestriche, „Regal1“ und „Regal 1“) nur als Zusammenführung
  vorschlagen, nie automatisch ändern. „Regal 1“ und „Regal 2“ gelten nie als ähnlich.
- Datenmodell: Text in `collection_items.shelf_location`, Liste und Reihenfolge in
  `users.custom_locations`. Orte, die nur in Exemplaren stehen, stehen am Ende ihrer Ebene. Alte
  Sicherungen mit Standort als Text bleiben einspielbar; Liste und Reihenfolge überstehen Sicherung und
  Wiederherstellung.
- „Alles verwerfen“ löscht nur die Zuordnung der Exemplare. Liste und Reihenfolge der Orte bleiben.

## Phase 3: Zu Discogs schreiben
- Jede Änderung sofort lokal speichern und in derselben Transaktion in eine Warteschlangen-Tabelle schreiben.
- Ein Hintergrundprozess arbeitet sie in Reihenfolge ab, mit Wiederholung bei Fehlern.
- Hinzufügen ist nicht gefahrlos wiederholbar. Nach unklarem Ausgang zuerst bei Discogs nachsehen, sonst entstehen Duplikate.
- Konflikt: Eine ungesendete lokale Änderung gewinnt. Beide Werte protokollieren.
- Status je Platte zeigen: synchron, wartet, Fehler.
- Schalter `DISCOGS_WRITE_MODE` mit `off`, `dry-run` und `on`. Standard ist `off`. `dry-run` zeigt nur, was gesendet würde.
- Löschen bei Discogs immer mit Rückfrage in der App.
- Die alten Knöpfe für Push und Zustandsabgleich danach entfernen. (Erledigt vor Phase 3: alte
  Discogs-Endpunkte und die Anmeldung per OAuth sind entfernt, Discogs nur noch per persönlichem Token.)

### Neuaufbau vor dem ersten echten Schreiben
Vor dem ersten echten Schreiben zu Discogs wird die Sammlung einmal per „Alles verwerfen“ neu
aufgebaut. Reihenfolge:
1. Phase 3 mit `DISCOGS_WRITE_MODE=off` einspielen.
2. `pg_dump` der Datenbank.
3. „Alles verwerfen“.
4. Abgleich: die Vorschau zeigt keine Unterschiede.
5. `DISCOGS_WRITE_MODE=dry-run` und prüfen, was gesendet würde.
6. Erst danach `DISCOGS_WRITE_MODE=on`.

- „Alles verwerfen“ leert auch die Warteschlange und alle wartenden Änderungen und sendet selbst nie
  etwas zu Discogs, in keinem Schreibmodus.
- Änderungen von vor dem Neuaufbau dürfen nie gesendet werden, auch nicht nach einem Neustart oder aus
  einer später eingespielten Sicherung.
- Tests: „Alles verwerfen“ leert Warteschlange und wartende Änderungen; währenddessen und danach geht
  keine Schreibanfrage an den nachgebauten Discogs-Server, auch mit `on`; Einträge von vor dem
  Neuaufbau werden nach Neustart und nach Wiederherstellung einer älteren Sicherung nicht gesendet.

Fertig, wenn Tests für Netzausfall, 429, Neustart mitten im Lauf, Konflikte und den Neuaufbau grün
sind.

## Phase 4: Eigene Felder (nur lokal)
- In den Einstellungen anlegen, umbenennen, sortieren und löschen.
- Typen: Text, Auswahl, Ja/Nein, Datum, Zahl.
- In Detailansicht, Suche, Filter, Mehrfachbearbeitung und Export verfügbar.
- Klar anzeigen, welche Felder zu Discogs gehen und welche nur lokal sind.

## Phase 5: iPhone, Scanner, Offline, Suche
- Scanner auf das Paket `barcode-detector` (ZXing als WebAssembly) umstellen. Die WASM-Datei selbst ausliefern, nicht vom CDN laden.
- Reserve: Foto aufnehmen und auswerten, Barcode oder Katalognummer eintippen.
- Bei mehreren Treffern eine Auswahl mit Cover, Land, Jahr, Label und Katalognummer zeigen.
- Nach dem Speichern direkt weiterscannen. Zuletzt genutzten Standort vorschlagen.
- Sammlung in IndexedDB ablegen, damit Ansicht und Suche offline funktionieren. Offline zunächst nur lesen.
- Suche: ein Feld für alles, Wortreihenfolge egal, tolerant bei Tippfehlern und Umlauten.

## Phase 6: Optik und Aufräumen
- Modern und ruhig, große Cover, dunkles und helles Design. Hauptfunktionen mit dem Daumen erreichbar.
- Ausblenden: Quiz, Verkauf, öffentliche Seiten, Gewinn und Verlust, Nachfrage-Stufen. (Erledigt vor
  Phase 3: Quiz, Verkauf, öffentliche Seiten und Nachfrage-Stufen sind in Server und Oberfläche entfernt;
  Gewinn und Verlust sind ausgeblendet.)
- App-Name: „aside“, Untertitel „vinyl crate“. Beides klein geschrieben.
- Web-App-Manifest: `name` „aside – vinyl crate“, `short_name` „aside“.
- Schwesterprojekt des Musikplayers „beside“ (A-Side und B-Side). Logo: Schallplatte mit „A“ auf dem Label.
- Interne Namen (Datenbank, Docker-Dienste, Volumes) nicht ändern.
- README: Hinweis auf das Original vinyl-vault von layolayo behalten.
- Vor dem Umbau zwei bis drei Entwürfe zeigen und auswählen lassen.

## Nicht gewünscht
Marktplatz, mehrere Benutzer, native App, Zugriff aus dem offenen Internet, Bezahldienste.
