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
- Die Suche (`frontend/src/filters.ts`) findet nur zusammenhängende Teilstrings. (Erledigt in 5a: `search.ts`/`search.go`.)

## Discogs-API
- Doku: https://www.discogs.com/developers
- Höchstens 60 Anfragen pro Minute. Die Header `X-Discogs-Ratelimit-*` auswerten, bei 429 warten.
- Exemplare lesen: `GET /users/{u}/collection/folders/0/releases`, 100 pro Seite
- Hinzufügen: `POST /users/{u}/collection/folders/{f}/releases/{r}`, liefert `instance_id`. Ordner 0 ist nicht erlaubt.
- Bewertung oder Ordner ändern: `POST .../folders/{f}/releases/{r}/instances/{i}` mit `rating` oder `folder_id`
- Bewertung entfernen: `DELETE /releases/{r}/rating/{u}`. Gilt je Release und Nutzer, also für alle
  Exemplare des Release. `POST … {"rating":0}` nimmt Discogs mit 2xx an, setzt es aber nicht um
  (am echten Konto festgestellt 30.12.2026).
- Exemplar löschen: `DELETE .../folders/{f}/releases/{r}/instances/{i}`
  Hinzufügen und Löschen am echten Konto getestet (31.12.2026): beides klappt.
- Felder auflisten: `GET /users/{u}/collection/fields`
- Feld schreiben: `POST .../instances/{i}/fields/{field_id}` mit `value`. Bei Auswahlfeldern muss der Wert exakt einer Option entsprechen.
  Am echten Konto bestätigt (30.12.2026): JSON-Body `{"value": …}` wird für Zustand Platte, Zustand Hülle
  und Notizen übernommen; eine leere Notiz (`{"value": ""}`) leert das Feld. Nicht geprüft: Zustand leeren.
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
  Geändert (31.12.2026): tägliche Sicherungen 14 Tage, mindestens die 7 neuesten; Sicherungen vor einer
  Änderung nur die 5 neuesten, unabhängig vom Alter, aufgeräumt auch direkt nach dem Anlegen (die neue
  bleibt immer). Sicherungen lassen sich einzeln löschen (`DELETE /api/backup/files/{name}`, tägliche CSV
  und JSON zusammen); die letzte JSON-Sicherung nie.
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

### Umsetzung (entschieden 29.12.2026)
In kleinen Pull Requests, in dieser Reihenfolge:
- 3a: Warteschlange, Schreibmodi, „Senden starten“, Bewertung und Discogs-Ordner, Status je Platte,
  Probelauf-Ansicht, Konfliktliste, Schreib-Endpunkte und Fehler im nachgebauten Discogs-Server.
  Eingabefelder auf dem Handy mit mindestens 16 px Schrift.
- 3b: Zustand (Platte, Hülle) und Notizen über die Feldzuordnung. Auswahlwerte müssen exakt einer
  Option von Discogs entsprechen, sonst Fehler vor dem Senden. Leere Notizen übernimmt Discogs (am echten
  Konto bestätigt); der nachgebaute Server bildet „angenommen, aber ignoriert“ nur noch als eigenen
  Fehlermodus ab, das Nachlesen erkennt ihn weiterhin.
  Umgesetzt (30.12.2026): Bearbeitung in der Detailansicht nur mit `dry-run` oder `on` und zugeordnetem
  Feld, sonst gesperrt. Das Feld laut Feldzuordnung wird beim Einreihen gemerkt; solange Änderungen an
  Zustand oder Notizen offen sind, lässt sich die Zuordnung nicht ändern. Gesendet wird bei Auswahlfeldern
  die eine Option, deren Kurzform passt („VG+“ → „Very Good Plus (VG+)“); keine oder mehrere passende
  Optionen sind ein Fehler beim Speichern und nochmals vor dem Senden. Notizen werden mit angeglichenen
  Zeilenenden und ohne Leerraum am Rand gespeichert und verglichen. Nach dem Schreiben wird die
  gespeicherte Kopie der Discogs-Felder angeglichen, damit der nächste Abgleich nichts ändert.
  Die Oberfläche schickt die Ausgangswerte beim Öffnen der Bearbeitung mit (`discogs_base`). Je Feld:
  unverändert gegenüber dem Ausgangswert ist keine Änderung (aktueller Stand bleibt); geändert und
  Ausgangswert = aktueller Stand wird eingereiht; hat sich der Stand inzwischen geändert, kommt 409
  `discogs_field_changed` mit dem aktuellen Wert, nichts wird gespeichert, die App lässt wählen. Ohne
  Ausgangswert (alte Fassung der App) wird ein abweichender Wert nie eingereiht. Unbekannte Zustände
  ergeben 400. Werte von Discogs, die die App nicht als Zustand kennt („Generic“, „Not Graded“,
  „No Cover“), werden in Detailansicht und Bearbeitung angezeigt; auswählbar macht sie ein späterer PR.
- 3c: Hinzufügen.
- 3d: Entfernen.
- 3e: Wantlist, als letzter PR.

Schreibmodi:
- `off`: wie vor Phase 3. Discogs-Felder bleiben gesperrt, es entsteht kein Eintrag in der
  Warteschlange. Schon vorhandene Einträge bleiben liegen und werden nicht gesendet.
- `dry-run`: Änderungen werden eingereiht. Der Hintergrundprozess liest den aktuellen Stand von Discogs
  und zeigt in der App, was er senden würde. Er sendet nichts; ein Probelauf ist kein Fehlversuch.
- `on`: Gesendet wird erst nach „Senden starten“ in der App, mit Liste dessen, was gesendet wird. Die
  Bestätigung gilt je `epoch` und verfällt bei jedem Start mit `off` oder `dry-run`.
- Werte und Notizen nur in der App zeigen, nie ins Server-Log schreiben.

Warteschlange:
- Eintrag in derselben Transaktion wie die lokale Änderung. Zusammenfassen nur im Status „wartet“. Ist
  ein Eintrag schon in „sendet“ oder „unklar“, entsteht ein neuer. Eine Änderung während des Sendens
  geht nie verloren und gilt nie als erledigt, bevor sie selbst gesendet ist.
- Jeder wartende oder fehlerhafte Eintrag lässt sich einzeln verwerfen (auch aus dem Probelauf). Der
  lokale Wert geht dann auf den Discogs-Stand zurück.
- Vor jedem Schreiben den aktuellen Stand per `GET /users/{u}/collection/releases/{r}` lesen: aktueller
  Ordner für den Pfad, Konflikterkennung, und nichts senden, wenn der Wert schon stimmt.
- 404 heißt nicht automatisch erledigt oder gelöscht. Erst nachlesen, ob die `instance_id` wirklich
  fehlt oder nur in einem anderen Ordner liegt.
- Netzausfall, 5xx und 429 pausieren die ganze Warteschlange und zählen nicht als Fehlversuch des
  Eintrags. 401 pausiert ebenfalls, mit Hinweis auf das Token.
- `userLock` nur für jeweils einen Eintrag halten, nie während Wartezeiten. Der nächtliche Abgleich nutzt
  `TryLock`, wartet kurz und holt sonst später nach.
- Direkt vor dem Senden `epoch`, Modus und Status nochmals prüfen.
- `discogsDo` wiederholt keine Schreibanfrage. Ein unklarer Ausgang führt nie zu einem zweiten
  Hinzufügen.
- Nach jedem angenommenen Schreiben nachlesen (alle Arten). Erledigt erst, wenn der Wert bei Discogs
  stimmt; sonst „wird geprüft“ und etwa 1 und 5 Minuten nach dem Senden erneut lesen, ohne erneut zu
  senden. Stimmt er dann nicht: Fehler „Discogs hat die Änderung angenommen, aber nicht übernommen“,
  mit Erneut versuchen und Verwerfen. Während der Prüfung überschreibt der Abgleich das Feld nicht, ein
  neuer Wert für dasselbe Feld wartet, andere Einträge laufen weiter; die Prüfung übersteht einen
  Neustart, „Alles verwerfen“ bricht sie ab.
- Bewertung je Release: Nach dem Schreiben alle Exemplare desselben Release an den gelesenen Stand
  angleichen, außer solche mit eigenem offenen Eintrag. Eigene Einträge anderer Exemplare desselben
  Release gelten nicht als Konflikt.
- Scheitert ein überholter Eintrag, übernimmt der nächste Eintrag desselben Felds dessen Ausgangswert.
- Einträge entstehen nur durch Aktionen in der App. Abgleich, Neu einlesen, Verwerfen, Wiederherstellung,
  Papierkorb und Migrationen erzeugen nie welche. Warteschlange und Konflikte stehen nicht in der
  Sicherung.
- „Alles verwerfen“ und jede Wiederherstellung erhöhen `users.discogs_write_epoch` und verwerfen alle
  offenen Einträge. Gesendet wird nur, was zur aktuellen `epoch` gehört. „Neu einlesen“ ist gesperrt,
  solange ungesendete Einträge bestehen.

Konflikte:
- Jeder Eintrag merkt sich den Discogs-Wert zum Zeitpunkt der Änderung. Weicht der aktuelle Wert bei
  Discogs davon ab, gewinnt der lokale Wert; beide Werte werden protokolliert.
- Konfliktliste in den Einstellungen mit dem Knopf „Wert von Discogs übernehmen“ (das ist eine neue
  Änderung).
- Der Abgleich überschreibt keine Felder mit offenem Eintrag. Ist ein Exemplar bei Discogs verschwunden,
  während Einträge warten, werden diese als Konflikt verworfen.

Hinzufügen (3c):
- Neue Platten mit Release-ID werden automatisch eingereiht; „nur lokal“ ist beim Anlegen wählbar.
- Vor dem Senden die bekannten `instance_id`s des Release merken. Nach unklarem Ausgang mehrmals mit
  Abstand nachsehen (etwa nach 1, 5 und 15 Minuten), bevor erneut gesendet wird. Neue Exemplare über die
  gemerkten `instance_id`s erkennen, die Uhrzeit nur als Hinweis nutzen. Mehrere neue Exemplare: nicht
  raten, in der App vorlegen.
- Änderungen an einem neuen Exemplar warten, bis das Hinzufügen erledigt ist.
- Umgesetzt (30.12.2026): Eingereiht wird beim Anlegen (Detailformular, CrateDig) und bei „In die
  Sammlung übernehmen“, nur mit `dry-run` oder `on`. Ordner aus `discogs_folder_id`, nie 0, Standard 1.
  Die vorher bekannten `instance_id`s stehen in `discogs_outbox.known_instances`. Unklarer Ausgang
  (Netz, 5xx, Neustart, Antwort ohne `instance_id`): sofort, dann 1, 5 und 15 Minuten nach dem Senden
  nachsehen; genau ein neues, lokal unverknüpftes Exemplar wird zugeordnet, mehrere werden gesperrt und
  in den Einstellungen zur Auswahl vorgelegt („Zuordnen“), keines heißt erst danach erneut senden.
  „Erneut versuchen“ und ein Abgleich sehen ebenfalls zuerst nach. Ein Abgleich, der das neue Exemplar
  zuerst sieht, verknüpft es (bei mehreren legt er keines an) und lässt Zustand, Notizen und Bewertung
  lokal. Erst wenn die `instance_id` feststeht, gehen diese als eigene Einträge hinaus. Doppeltes Antippen
  von „Speichern“: ein Schlüssel je Speichern-Vorgang (`collection_items.create_key`) legt nur ein
  Exemplar an. Löschen oder „nur lokal“ vor dem Senden verwirft den Eintrag; während Senden oder
  unklarem Ausgang wird beides abgelehnt, bis der Ausgang feststeht.

Entfernen (3d):
- Verknüpfte Exemplare: „Abbrechen“ oder „Hier und bei Discogs löschen“ mit Rückfrage. Kein „nur hier
  löschen“.
- Das Exemplar kommt sofort in den Papierkorb. Zurückgeholt vor dem Senden: Eintrag verwerfen.
  Zurückgeholt, nachdem bei Discogs gelöscht wurde: nur lokal, erneutes Hinzufügen nur auf Knopfdruck.
- Stehen mehr als 5 Entfernungen offen oder wurden in 24 Stunden mehr als 5 gesendet, sperrt der Prozess
  alle weiteren, bis sie in den Einstellungen mit Eintippen eines Wortes freigegeben sind. Kein Entfernen
  über die Mehrfachbearbeitung, nie durch Abgleich, Neu einlesen, Verwerfen oder Wiederherstellung.
- Umgesetzt (30.12.2026): `DELETE /api/collection/{id}?discogs=1` legt das Exemplar in den Papierkorb und
  reiht `DELETE …/folders/{f}/releases/{r}/instances/{i}` ein (Ordner aus dem Nachlesen davor); offene
  Änderungen am Exemplar werden verworfen, läuft gerade ein Versand, wird abgelehnt. Erledigt erst, wenn
  das Exemplar beim Nachlesen fehlt. Solange das Löschen offen ist, legt der Abgleich das Exemplar nicht
  wieder an. Schutz: mehr als 5 offen oder 5 in 24 Stunden gesendet sperrt weitere; Freigabe mit
  „LÖSCHEN“ / „DELETE“ gilt für die gerade offenen Löschungen. Zurückgeholt vor dem Senden: Eintrag
  verworfen, Exemplar wieder verknüpft; während des Sendens abgelehnt; danach nur lokal. „Zu Discogs
  hinzufügen“ gibt es für jedes nicht verknüpfte Exemplar mit Release-ID.
  Verwerfen eines Löschens holt das Exemplar in derselben Transaktion aus dem Papierkorb zurück
  (verknüpft, mit allen lokalen Daten und Fotos; dieselbe Funktion wie das Zurückholen). Bei unklarem
  Ausgang wird Verwerfen abgelehnt. Fehlt der Papierkorb-Eintrag, wird trotzdem verworfen, mit dem
  Hinweis, dass der Abgleich das Exemplar neu anlegt. Steht dieselbe `instance_id` schon in der
  Sammlung, wird das Zurückholen abgelehnt statt ein zweites Exemplar anzulegen. Lassen sich die
  Entfernungen wegen eines Datenbankfehlers nicht zählen, wird keine gesendet.
- Beim Hinzufügen ist kein Zustand vorausgewählt (alle Wege, auch der Server und die Spaltenvorgabe).
  Ohne Auswahl bleibt er leer und geht nicht zu Discogs.

Wantlist (3e):
- Vorher klären, ob `notes` und `rating` in den Body oder in die Adresse gehören. Die Dokumentation
  sagt es nicht.
- Leere Notizen und Bewertung 0 nimmt Discogs laut Forum womöglich an, ohne sie umzusetzen. Das
  Nachlesen nach dem Schreiben muss das erkennen.
- Umgesetzt (31.12.2026): dieselbe Warteschlange (`discogs_outbox.want_id`), Arten `want_add` (PUT),
  `want_remove` (DELETE), `want_notes` und `want_rating` (POST) unter `/users/{u}/wants/{r}`. `notes`
  und `rating` gehen als JSON-Body (wie im Client python3-discogs-client; die offizielle Doku war nicht
  abrufbar und sagt es nicht ausdrücklich, der Probelauf zeigt die Anfrage). Vor jedem Schreiben wird die
  Wantlist gelesen, danach nachgelesen; Bewertung 0 und leere Notizen, die Discogs annimmt, aber nicht
  umsetzt, enden als „angenommen, aber nicht übernommen“. Nie über `DELETE /releases/{r}/rating/{u}`.
  `notes` und `rating` gehen immer zusammen (laut Doku ist `rating` sonst 0), das andere Feld mit dem
  gerade gelesenen Stand; ändert Discogs es trotzdem, meldet das Nachlesen einen Fehler.
  Neue Einträge mit Release-ID werden bei `dry-run`/`on` eingereiht; ohne Release-ID nur lokal mit
  Hinweis; vorhandene nur lokale nur per Knopf „Zu Discogs hinzufügen“. Preisgrenze, Priorität, Gruppen
  und eigene Notizen bleiben lokal. Notizen und Bewertung von Discogs nur für Einträge auf der
  Discogs-Wantlist, mit Ausgangswerten wie `discogs_base` in 3b. Entfernen: „Hier und bei Discogs
  löschen“ mit Rückfrage, Papierkorb, Verwerfen holt den Eintrag zurück, bei `off` gesperrt, eigene
  Schwelle gegen Massenlöschung (Freigabe mit `kind: "want"`). „In die Sammlung übernehmen“: Entfernen
  von der Wantlist hängt am Hinzufügen zur Sammlung (`depends_on`) und wird erst danach gesendet; es
  zählt nicht zur Löschsperre und wird von ihr nicht aufgehalten. Wird das Hinzufügen verworfen (auch
  durch Löschen des Exemplars oder „nur lokal“), bleibt der Eintrag bei Discogs und kommt in derselben
  Transaktion aus dem Papierkorb zurück. Solange
  ein Entfernen offen ist, legt der Abgleich den Eintrag nicht wieder an; offene Notizen oder Bewertungen
  überschreibt er nicht.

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

Stand 31.12.2026: Phase 3 ist abgeschlossen. 3a bis 3e (PR #9 bis #13 und #15, dazu der Fix zum
Entfernen der Bewertung, PR #10) sind gemergt. Die Wantlist (3e) ist am echten Discogs-Konto getestet.

## Phase 4: Eigene Felder (nur lokal)
- In den Einstellungen anlegen, umbenennen, sortieren und löschen.
- Typen: Text, Auswahl, Ja/Nein, Datum, Zahl.
- In Detailansicht, Suche, Filter, Mehrfachbearbeitung und Export verfügbar.
- Klar anzeigen, welche Felder zu Discogs gehen und welche nur lokal sind.

### Umsetzung (entschieden 31.12.2026)
In zwei Pull Requests:
- 4a: Datenmodell, Verwaltung in den Einstellungen (Vorschläge, Optionen, Löschen, Wiederherstellen),
  Hinzufügen und Detailansicht, Papierkorb, „Alles verwerfen“, Sicherung, CSV. Dazu die Übersetzung der
  Wantlist-Priorität.
- 4b: Mehrfachbearbeitung („nicht ändern“, „setzen auf …“, „leeren“ klar getrennt; Datum mit „Heute“),
  freie Suche (Text und Optionsnamen, kein Präfix), Filter je Typ (Datum: „nicht angegeben“, „vor mehr als
  … Monaten“, „von – bis“; Ja/Nein: Ja, Nein, nicht angegeben), Sortierung, Smart-Playlists. Nutzt eine
  Smart-Playlist oder ein gespeicherter Filter ein gelöschtes Feld, nie stillschweigend die ganze Sammlung
  zeigen, sondern darauf hinweisen, dass das Feld fehlt.

Regeln:
- Definitionen in `custom_fields` (stabile ID, Name, Typ, Optionen mit ID, Reihenfolge), Werte je
  Exemplar in `collection_items.custom_values` mit der Feld-ID als Schlüssel; fehlender Schlüssel heißt
  „nicht angegeben“ (auch für Ja/Nein). Datum als reines `JJJJ-MM-TT`, „Heute“ ist das lokale Datum des
  Geräts. Nur für die Sammlung, nicht für die Wantlist.
- Geschrieben wird nur über `custom_values_patch` (Anlegen, Speichern) und
  `POST /api/collection/{id}/custom-values`, immer nur die geänderten Felder. Das normale Speichern eines
  Exemplars ändert `custom_values` nie, auch nicht mit einer alten App-Fassung. Beim selben Feld gewinnt
  die letzte Änderung, ohne Rückfrage.
- Patch mit gelöschtem Feld oder gelöschter Option: verständlich abgelehnt (409 mit Feldname), nichts
  gespeichert, die Eingaben bleiben im Fenster. Zahlen mit Komma oder Punkt; im Zweifel („1.234“)
  abgelehnt statt geraten.
- Typ ändern nur, solange kein Exemplar einen Wert hat, auch nicht im Papierkorb (sonst 409 mit Hinweis,
  ein neues Feld anzulegen). Optionen umbenennen behält die Werte; eine benutzte Option löschen nur mit
  Übertragen auf eine andere Option oder Leeren (auch im Papierkorb).
- Feld löschen: Rückfrage mit Zahl der Platten, danach 30 Tage unter „Gelöschte Felder“
  wiederherstellbar (Werte bleiben so lange gespeichert). Endgültig gelöschte Felder und Optionen werden
  auch im Papierkorb bereinigt; beim Zurückholen werden Werte ohne Definition verworfen. Angezeigt werden
  nur Werte aktiver Felder mit gültigem Wert.
- Abgleich und Neu einlesen ändern die Werte nie, der Papierkorb erhält sie. „Alles verwerfen“ löscht die
  Werte, die Definitionen bleiben.
- Sicherung: Definitionen (auch gelöschte) und Werte. Eine ältere Sicherung ohne eigene Felder lässt die
  Definitionen unverändert, die Exemplare haben danach keine Werte; die Vorschau nennt die Zahl. Zwei
  aktive Felder gleichen Namens in der Datei: das spätere wird umbenannt („Name (2)“), ohne Abbruch; die
  vorhandenen Definitionen werden wie alle Tabellen ersetzt. Werte ohne Definition werden verworfen.
- CSV: eine Spalte je Feld, Datum als `JJJJ-MM-TT`, Ja/Nein in der Sprache des Exports, „nicht
  angegeben“ als leere Zelle. Heißt ein Feld wie eine vorhandene Spalte, bekommt es den Zusatz
  „(eigenes Feld)“ / „(custom field)“. Spaltenköpfe, Text und Optionsnamen sind gegen Formeln geschützt,
  Zahlen nicht.
- Eigene Felder gehen nie zu Discogs und stehen sichtbar getrennt unter „Nur in aside“.

Umgesetzt 4b (01.01.2027):
- Mehrfachbearbeitung: je Feld „nicht ändern“ (Standard), „setzen auf …“, „Heute“ (Datum), „leeren“.
  Leeren erst nach Rückfrage mit Zahl der Platten. Alle Änderungen der Mehrfachbearbeitung (Standort,
  Gruppen, Discogs-Werte, eigene Felder) in einer Transaktion. Die Antwort enthält je Platte und Feld
  den vorigen und neuen Wert; „Rückgängig“ (`POST /api/collection/custom-values/undo`) holt den vorigen
  Wert nur zurück, wo das Feld seitdem unverändert ist, und prüft ihn wie jede Eingabe.
- Freie Suche: Text und Namen der gewählten Option aktiver Felder, in Server und `filters.ts` gleich
  (gemeinsame Fälle in `testdata/search_cases.json`). Zahlen, Datum und gelöschte Felder nicht.
- Filter in `filters.ts` (`VaultFilter.custom`), auch für Smart-Playlists; Zähler in Sammlung, Filter
  und Smart-Playlist nutzen dieselbe Funktion. Datum „vor mehr als … Monaten“ mit „auch nicht
  angegeben“ (Standard an), genau n Monate zählt nicht als älter. Filter auf eigene Felder werden nicht
  auf dem Gerät gemerkt; gespeichert werden sie nur in Smart-Playlists.
- Fehlt ein Feld, eine Option oder passt der Typ nicht mehr: keine Treffer und ein Hinweis mit dem
  Feldnamen, nie die ganze Sammlung.
- Sortierung über den Server (`sort=cf:<id>:asc|desc`), ohne Wert am Ende, Auswahl nach Reihenfolge der
  Optionen. Gelöschtes Feld: Standardreihenfolge.
- „Nur in aside“ auch beim Kauf in der Plattenkiste und bei „In die Sammlung übernehmen“.

## Phase 5: iPhone, Scanner, Offline, Suche
- Scanner auf das Paket `barcode-detector` (ZXing als WebAssembly) umstellen. Die WASM-Datei selbst ausliefern, nicht vom CDN laden.
- Reserve: Foto aufnehmen und auswerten, Barcode oder Katalognummer eintippen.
- Bei mehreren Treffern eine Auswahl mit Cover, Land, Jahr, Label und Katalognummer zeigen.
- Nach dem Speichern direkt weiterscannen. Zuletzt genutzten Standort vorschlagen.
- Sammlung in IndexedDB ablegen, damit Ansicht und Suche offline funktionieren. Offline zunächst nur lesen.
- Suche: ein Feld für alles, Wortreihenfolge egal, tolerant bei Tippfehlern und Umlauten.

### Umsetzung (entschieden 02.01.2027)
In kleinen Pull Requests, in dieser Reihenfolge: 5a Suche und Cover-Wand am Handy, 5b Scanner-Technik,
5c Scan-Ablauf, 5d Offline. WebKit-Browsertests (Engine von Safari) für Suche, Offline und Breite.

Suche (5a):
- Gleiche Regeln in `frontend/src/search.ts` und `backend/search.go`, gemeinsame Fälle in
  `testdata/search_cases.json` (Treffer, Art, Reihenfolge der Stufen).
- Normalisierung: Kleinschreibung, Akzente entfernt, Satzzeichen trennen Wörter. Umlaute in zwei Formen
  („Mueller“ und „Muller“ finden „Müller“), beide gelten als genau; ebenso ø, æ, å, ł, đ. „&“, „+“,
  „und“ und „and“ sind dasselbe Wort. Was ohne Leerzeichen zusammensteht, gibt es zusätzlich
  zusammengeschrieben („acdc“ = AC/DC, „rem“ = R.E.M.), nie über Wort- oder Feldgrenzen. „the“/„die“
  nur ignorieren, wenn noch ein anderes Wort bleibt. Nur Satzzeichen wirkt wie eine leere Suche.
- Stufen je Wort: 1 ganzes Wort, 2 Wortanfang, 3 Teilstring, 4 tolerant; je Exemplar zählt die
  schlechteste. Sortiert nach Stufe, dann nach der gewählten Sortierung.
- Tolerant (ein Vertipper ab 4 Zeichen, zwei ab 8) nur, wenn die ganze Sammlung (ohne die übrigen
  Filter) keinen genauen Treffer hat, nur in Künstler, Titel und Label, mit Hinweis „Keine genauen
  Treffer, ähnliche Ergebnisse“. Dann sind „Mehrfach bearbeiten“ und „Als automatische Playlist
  speichern“ gesperrt. Smart-Playlists, Filter und Mehrfachbearbeitung suchen nie tolerant.
- Wörter mit Ziffern nur genau, aber innerhalb eines Felds ohne Leerzeichen, Punkte und Bindestriche
  („SHVL804“ = „SHVL 804“). Präfixe (`artist:` usw.) normalisiert, ohne Toleranz.
- Server: erst über die ganze Sammlung bewerten, dann Filter, Sortierung, Limit und Offset. Höchstens
  200 Zeichen und 12 Teile. Suchindex je Exemplar im Speicher, erkannt über eine Prüfsumme der
  durchsuchten Spalten. Antwort mit `search_mode`.

Für später:
- 5b: UPC-E zu UPC-A erweitern, Prüfziffer kontrollieren. Große iPhone-Fotos vor der Auswertung
  verkleinern, Ausrichtung beachten. Endet `getUserMedia` erst nach dem Schließen, den Stream sofort
  stoppen. Die CSP-Lockerung (`'wasm-unsafe-eval'`) nur, wenn ein Test zeigt, dass sie nötig ist.
- 5c: Keine Texterkennung, Katalognummer nur eintippen. Den zuletzt gespeicherten Code nach dem
  Wiederöffnen nicht erneut auslösen, erst bei anderem Code oder „nochmal scannen“. Fehler und
  Tempolimit nicht zwischenspeichern, Größe des Zwischenspeichers begrenzen, „vorhanden“ immer frisch
  berechnen. Doppeltes Tippen auf Speichern legt nur ein Exemplar an. MusicBrainz bleibt Reserve, nur
  bei „kein Treffer“ (nicht bei Tempolimit oder Störung), Treffer als „nicht mit Discogs verknüpft“
  gekennzeichnet. Nach dem Speichern öffnet sich die Kamera wieder, sonst großer Knopf „Nächste
  Platte“.
- 5d: Vollständige Exemplare samt Notizen und eigenen Feldern speichern; die Sechs-Stunden-Regel für
  Release-Details gilt weiter. Startseite: erst Netz, nach 3 Sekunden ohne Antwort der gespeicherte
  Stand; Startseite und `/assets/`-Dateien immer als passender Satz, auch nach einem Update. Stand nur
  ersetzen, wenn alles vollständig geladen ist, in einer Transaktion; ältere Antworten überschreiben
  keine neueren. `navigator.onLine` nur als Hinweis, maßgeblich ist, ob der Server antwortet;
  Wiederholung alle 30 s nur, solange die App sichtbar ist. 401: Anmeldeseite, keine Offline-Daten.
  Abmelden ohne Verbindung: lokale Daten sofort löschen und sagen, dass die Sitzung am Server erst
  beim nächsten Kontakt endet, dann beenden. Prüfen, ob der Service Worker private Fotos speichert;
  falls ja, nicht mehr speichern und vorhandene löschen. Cover von Discogs nicht selbst speichern,
  offline Platzhalter zeigen.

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

### Umsetzung (entschieden 02.01.2027)
Vorgezogen vor 5b bis 5d. Vorlage: 11 Bildschirme außerhalb des Repos (nicht übernehmen). In dieser
Reihenfolge, je eigener PR: O1a Grundstil, O1b Sammlung, O2 Platte ansehen und bearbeiten,
O3 Einstellungen, O4 Hinzufügen, Wantlist, Statistik.
- Farben und Abstände als CSS-Variablen (`styles.css`), Bausteine in `frontend/src/components/ui/`
  (`ui.css`). Eine Akzentfarbe (Orange), keine Rahmen um Kacheln, Tippflächen mindestens 44 px,
  Textkontrast mindestens 4,5:1 in beiden Schemata (Orange als Text auf Hell dunkler).
- Hell bleibt gesperrt, bis O4 fertig ist: nur dunkel (`data-theme="dark"`), keine Auswahl. Die
  Testseite `/?bausteine` (nur für Browsertests, nur bei Aufruf geladen) schaltet hell für die
  Prüfung der Bausteine ein.
- Farbschema und Anzeige-Einstellungen je Gerät (`displayPrefs.ts`), nicht im Konto.
- Blatt von unten: Fokus bleibt im Blatt und geht zurück, Esc, Hintergrund und Zurück schließen es
  (History-Eintrag), der Inhalt dahinter scrollt nicht mit, Anpassung an `visualViewport`.
- Ab 900 px bleibt die Seitenleiste. Umbau und Aussehen in getrennten Commits.

## Nicht gewünscht
Marktplatz, mehrere Benutzer, native App, Zugriff aus dem offenen Internet, Bezahldienste.
