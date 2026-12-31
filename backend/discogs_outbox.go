package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Warteschlange für Änderungen zu Discogs (Phase 3).
//
//   - Jede Änderung wird lokal gespeichert und in derselben Transaktion als
//     Eintrag in discogs_outbox abgelegt (enqueueDiscogsChange).
//   - Ein Hintergrundprozess arbeitet die Einträge je Konto streng in
//     Reihenfolge ab. Vor jedem Schreiben liest er den aktuellen Stand des
//     Exemplars bei Discogs: aktueller Ordner für den Pfad, Konflikte, und
//     nichts senden, wenn der Wert schon stimmt.
//   - DISCOGS_WRITE_MODE: off reiht nichts ein und sendet nichts; dry-run
//     zeigt nur, was gesendet würde; on sendet erst nach „Senden starten“.
//   - Gesendet wird nur, was zur aktuellen users.discogs_write_epoch gehört.
//     „Alles verwerfen“ und jede Wiederherstellung beginnen eine neue epoch.
//   - Werte und Notizen erscheinen nur in der App, nie im Server-Log.

const (
	outboxPending   = "pending"   // wartet
	outboxSending   = "sending"   // wird gerade gesendet
	outboxUnclear   = "unclear"   // Ausgang unklar (Netzausfall, Neustart): vor erneutem Senden nachlesen
	outboxVerifying = "verifying" // von Discogs angenommen, wird nachgelesen, bis der Wert dort stimmt
	outboxDone      = "done"      // erledigt
	outboxFailed    = "failed"    // von Discogs abgelehnt, wartet auf „Erneut versuchen“ oder „Verwerfen“
	outboxCancelled = "cancelled" // verworfen (von Hand, ersetzt, Neuaufbau, Wiederherstellung)

	outboxKindRating = "rating"
	outboxKindFolder = "folder"
	outboxKindMedia  = "media"  // Zustand Platte (Discogs-Feld laut Feldzuordnung)
	outboxKindSleeve = "sleeve" // Zustand Hülle
	outboxKindNotes  = "notes"  // Notizen

	conflictBothChanged  = "both_changed"
	conflictInstanceGone = "instance_gone"

	outboxTick        = 15 * time.Second
	outboxBackoffMin  = 30 * time.Second
	outboxBackoffMax  = time.Hour
	outboxTokenPause  = time.Hour
	outboxKeepHistory = 30 * 24 * time.Hour
	outboxMaxRedirect = 3 // so oft einem verschobenen Ordner folgen, dann Fehler
)

// Offene Einträge: noch nicht gesendet, noch nicht bestätigt oder fehlgeschlagen.
const outboxOpenStates = `('pending','sending','unclear','verifying','failed')`

// Laufende Einträge: Ein neuer Wert für dasselbe Feld wird nicht mit ihnen
// zusammengefasst, sondern neu eingereiht.
const outboxRunningStates = `('sending','unclear','verifying')`

// outboxVerifyAfter: Stimmt der Wert direkt nach dem Senden noch nicht, wird er
// so lange nach dem Senden erneut gelesen (ohne erneut zu senden). Stimmt er
// dann noch nicht, ist der Eintrag fehlgeschlagen.
var outboxVerifyAfter = []time.Duration{time.Minute, 5 * time.Minute}

var (
	errDiscogsWriteOff = errCode("discogs_write_off", "Schreiben zu Discogs ist abgeschaltet (DISCOGS_WRITE_MODE=off). Werte von Discogs sind nur lesbar.")
	errNotLinked       = errCode("record_no_instance", "Dieses Exemplar ist nicht mit Discogs verknüpft.")
	errFolderInvalid   = errCode("discogs_folder_invalid", "Unbekannter Discogs-Ordner")
	errRatingInvalid   = errCode("discogs_rating_invalid", "Die Bewertung muss zwischen 0 und 5 liegen")
	errFieldUnmapped   = errCode("discogs_field_unmapped", "Für dieses Feld ist kein Discogs-Feld zugeordnet. Bitte in den Einstellungen auswählen.")
	errOptionInvalid   = errCode("discogs_option_invalid", "Dieser Zustand ist keine Auswahl des Discogs-Felds.")
)

// outboxKind beschreibt, wie eine Art von Änderung lokal gespeichert, bei
// Discogs gelesen und gesendet wird.
type outboxKind struct {
	column  string                            // Spalte in collection_items
	cast    string                            // SQL-Typ der Spalte
	current func(dcInstance, outboxEntry) any // aktueller Wert bei Discogs (vergleichbar mit value)
	// request: Methode, Pfad und Inhalt der Schreibanfrage (Inhalt nil = ohne Body)
	request func(user string, in dcInstance, e outboxEntry) (string, string, map[string]any)
	// Nur Discogs-Felder (Zustand, Notizen): Rolle in der Feldzuordnung und
	// Vereinheitlichung des Werts für Vergleiche.
	role string
	norm func(string) string
}

func jsonInt(v json.RawMessage) int {
	var n int
	_ = json.Unmarshal(v, &n)
	return n
}

// instanceRequest: POST /users/{u}/collection/folders/{f}/releases/{r}/instances/{i}
// mit dem aktuellen Ordner des Exemplars im Pfad.
func instanceRequest(key string) func(string, dcInstance, outboxEntry) (string, string, map[string]any) {
	return func(user string, in dcInstance, e outboxEntry) (string, string, map[string]any) {
		return http.MethodPost,
			fmt.Sprintf("/users/%s/collection/folders/%d/releases/%d/instances/%d", url.PathEscape(user), in.FolderID, e.ReleaseID, e.InstanceID),
			map[string]any{key: jsonInt(e.Value)}
	}
}

// ratingRequest: Bewertung 1 bis 5 am Exemplar setzen. Entfernen geht nur über
// DELETE /releases/{r}/rating/{u}: POST mit rating 0 nimmt Discogs an, setzt es
// aber nicht um. Die Bewertung gilt dort je Release und Nutzer.
func ratingRequest(user string, in dcInstance, e outboxEntry) (string, string, map[string]any) {
	if jsonInt(e.Value) == 0 {
		return http.MethodDelete, fmt.Sprintf("/releases/%d/rating/%s", e.ReleaseID, url.PathEscape(user)), nil
	}
	return instanceRequest("rating")(user, in, e)
}

// fieldRequest: POST …/instances/{i}/fields/{field_id} mit dem exakten Wert
// für Discogs (bei Auswahlfeldern die Option, siehe prepareFieldValue).
func fieldRequest(user string, in dcInstance, e outboxEntry) (string, string, map[string]any) {
	return http.MethodPost,
		fmt.Sprintf("/users/%s/collection/folders/%d/releases/%d/instances/%d/fields/%d", url.PathEscape(user), in.FolderID, e.ReleaseID, e.InstanceID, e.FieldID),
		map[string]any{"value": e.Send}
}

// instanceFieldValue: Wert eines Discogs-Felds am Exemplar ("" = leer).
func instanceFieldValue(in dcInstance, fieldID int) string {
	for _, n := range in.Notes {
		if n.FieldID == fieldID {
			return n.Value
		}
	}
	return ""
}

// normalizeNotes: Zeilenenden angleichen, Leerraum am Rand entfernen. So
// werden Notizen lokal gespeichert und mit Discogs verglichen.
func normalizeNotes(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

func fieldKind(column, role string, norm func(string) string) outboxKind {
	return outboxKind{column: column, cast: "text", role: role, norm: norm, request: fieldRequest,
		current: func(in dcInstance, e outboxEntry) any { return norm(instanceFieldValue(in, e.FieldID)) }}
}

var outboxKinds = map[string]outboxKind{
	outboxKindRating: {column: "discogs_rating", cast: "int", current: func(in dcInstance, _ outboxEntry) any { return in.Rating }, request: ratingRequest},
	outboxKindFolder: {column: "discogs_folder_id", cast: "int", current: func(in dcInstance, _ outboxEntry) any { return in.FolderID }, request: instanceRequest("folder_id")},
	outboxKindMedia:  fieldKind("media_condition", "media", normalizeOptionalCondition),
	outboxKindSleeve: fieldKind("sleeve_condition", "sleeve", normalizeOptionalCondition),
	outboxKindNotes:  fieldKind("notes", "notes", normalizeNotes),
	outboxKindAdd:    {}, // eigener Ablauf: processAddOnce (discogs_add.go)
	outboxKindRemove: {}, // eigener Ablauf: processRemoveOnce (discogs_remove.go)
	// Wantlist: eigener Ablauf processWantOnce (discogs_wants.go)
	outboxKindWantAdd:    {},
	outboxKindWantRemove: {},
	outboxKindWantNotes:  {},
	outboxKindWantRating: {},
}

// canonJSON vereinheitlicht JSON-Werte für Vergleiche (4 und 4.0 sind gleich).
func canonJSON(b []byte) string {
	if len(b) == 0 {
		return "null"
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return string(b)
	}
	out, _ := json.Marshal(v)
	return string(out)
}

func canonAny(v any) string {
	b, _ := json.Marshal(v)
	return canonJSON(b)
}

// --- Einreihen ---

// enqueueDiscogsChange speichert den neuen Wert lokal und legt in derselben
// Transaktion einen Eintrag an. Zusammengefasst wird nur mit einem Eintrag im
// Status „wartet“; läuft schon ein Versand („sendet“, „unklar“), entsteht ein
// neuer Eintrag, damit keine Änderung verloren geht.
// Rückgabe: ob ein Eintrag angelegt oder geändert wurde.
func enqueueDiscogsChange(ctx context.Context, tx pgx.Tx, uid, itemID, kind string, value any) (bool, error) {
	spec, ok := outboxKinds[kind]
	if !ok {
		return false, fmt.Errorf("unbekannte Art %q", kind)
	}
	var epoch int64
	if err := tx.QueryRow(ctx, `SELECT discogs_write_epoch FROM users WHERE id = $1 FOR SHARE`, uid).Scan(&epoch); err != nil {
		return false, err
	}
	var inst, rel *int64
	var cur []byte
	var label string
	col := spec.column
	if spec.cast == "text" {
		col = "COALESCE(" + col + ", '')"
	}
	err := tx.QueryRow(ctx, `SELECT discogs_instance_id, discogs_release_id, to_jsonb(`+col+`), artist || ' – ' || title
		FROM collection_items WHERE id::text = $1 AND user_id = $2 FOR UPDATE`, itemID, uid).Scan(&inst, &rel, &cur, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, errRecordNotFound
	}
	if err != nil {
		return false, err
	}
	if inst == nil || rel == nil {
		return false, errNotLinked
	}
	// Discogs-Felder: Wert vereinheitlichen und Feld laut Feldzuordnung bestimmen.
	var fieldID any
	if spec.norm != nil {
		s, _ := value.(string)
		value = spec.norm(s)
		var c string
		_ = json.Unmarshal(cur, &c)
		cur, _ = json.Marshal(spec.norm(c))
		fid, err := resolveOutboxField(ctx, tx, uid, spec, value.(string))
		if err != nil {
			return false, err
		}
		fieldID = fid
	}
	newV := canonAny(value)

	setLocal := func() error {
		return setLocalValue(ctx, tx, uid, itemID, spec, []byte(newV))
	}
	insert := func(base []byte) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO discogs_outbox (user_id, item_id, kind, instance_id, release_id, label, value, base, epoch, field_id)
			VALUES ($1, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9, $10)`,
			uid, itemID, kind, *inst, *rel, label, newV, nullableJSON(base), epoch, fieldID)
		return err
	}
	return mergeOutboxChange(ctx, tx, uid, "item_id", itemID, kind, epoch, cur, newV, setLocal, insert)
}

// mergeOutboxChange: gemeinsame Regeln für einen neuen Wert eines Felds
// (Exemplar: key item_id, Wantlist: key want_id). Zusammenfassen nur mit einem
// wartenden Eintrag; läuft schon ein Versand, entsteht ein neuer Eintrag;
// ein fehlgeschlagener wird ersetzt; zurück auf den Stand von Discogs heißt
// nichts mehr senden.
func mergeOutboxChange(ctx context.Context, tx pgx.Tx, uid, key, itemID, kind string, epoch int64, cur []byte, newV string,
	setLocal func() error, insert func(base []byte) error) (bool, error) {
	cancel := func(oid int64, m msg) error {
		_, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $2::jsonb, updated_at = NOW() WHERE id = $1`, oid, m.jsonOrNull())
		return err
	}
	// Jüngster laufender Eintrag für dieses Feld
	var aid int64
	var astate string
	var avalue, abase []byte
	err := tx.QueryRow(ctx, `
		SELECT id, state, value, base FROM discogs_outbox
		WHERE user_id = $1 AND `+key+`::text = $2 AND kind = $3 AND epoch = $4 AND (state = 'pending' OR state IN `+outboxRunningStates+`)
		ORDER BY id DESC LIMIT 1 FOR UPDATE`, uid, itemID, kind, epoch).Scan(&aid, &astate, &avalue, &abase)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if err == nil {
		if canonJSON(avalue) == newV {
			return false, nil // derselbe Wert ist schon eingereiht
		}
		if astate == outboxPending {
			if abase != nil && canonJSON(abase) == newV && !hasEarlierActive(ctx, tx, uid, key, itemID, kind, epoch, aid) {
				// Zurück auf den Stand von Discogs: nichts mehr zu senden.
				if err := cancel(aid, newMsg("outbox_superseded", "durch neuere Änderung ersetzt")); err != nil {
					return false, err
				}
				return true, setLocal()
			}
			if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET value = $2::jsonb, dry_run = NULL, dry_run_at = NULL, updated_at = NOW() WHERE id = $1`, aid, newV); err != nil {
				return false, err
			}
			return true, setLocal()
		}
		// Läuft schon ein Versand (oder wird nachgelesen): neuer Eintrag. Erwarteter Stand bei Discogs
		// ist danach der Wert des laufenden Eintrags.
		if err := insert(avalue); err != nil {
			return false, err
		}
		return true, setLocal()
	}

	// Kein laufender Eintrag. Ein fehlgeschlagener wird durch den neuen ersetzt;
	// sein Ausgangswert ist weiter der bekannte Stand bei Discogs.
	base := cur
	var fid int64
	var fbase []byte
	err = tx.QueryRow(ctx, `
		SELECT id, base FROM discogs_outbox
		WHERE user_id = $1 AND `+key+`::text = $2 AND kind = $3 AND epoch = $4 AND state = 'failed'
		ORDER BY id DESC LIMIT 1 FOR UPDATE`, uid, itemID, kind, epoch).Scan(&fid, &fbase)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if err == nil {
		base = fbase
		if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $5::jsonb, updated_at = NOW()
			WHERE user_id = $1 AND `+key+`::text = $2 AND kind = $3 AND epoch = $4 AND state = 'failed'`,
			uid, itemID, kind, epoch, newMsg("outbox_superseded", "durch neuere Änderung ersetzt").jsonOrNull()); err != nil {
			return false, err
		}
		if canonJSON(base) == newV {
			return true, setLocal()
		}
	} else if canonJSON(cur) == newV {
		return false, nil
	}
	if err := insert(base); err != nil {
		return false, err
	}
	return true, setLocal()
}

// loadFieldDefs: Felddefinitionen von Discogs (zuletzt gelesen) und die
// Zuordnung von Zustand und Notizen, nie über feste IDs.
func loadFieldDefs(ctx context.Context, db dbConn, uid string) (resolvedFieldMap, map[int]dcField, error) {
	rows, err := db.Query(ctx, `SELECT field_id, name, field_type, options FROM discogs_fields WHERE user_id = $1 ORDER BY position, field_id`, uid)
	if err != nil {
		return resolvedFieldMap{}, nil, err
	}
	var list []dcField
	defs := map[int]dcField{}
	for rows.Next() {
		var f dcField
		var opts []byte
		if err := rows.Scan(&f.ID, &f.Name, &f.Type, &opts); err != nil {
			rows.Close()
			return resolvedFieldMap{}, nil, err
		}
		_ = json.Unmarshal(opts, &f.Options)
		list = append(list, f)
		defs[f.ID] = f
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return resolvedFieldMap{}, nil, err
	}
	um, err := loadUserFieldMap(ctx, db, uid)
	if err != nil {
		return resolvedFieldMap{}, nil, err
	}
	return resolveFieldMap(list, um), defs, nil
}

// conditionOption: exakter Wert für Discogs zu einem Zustand ("VG+"). Bei
// Auswahlfeldern muss genau eine Option passen, sonst wird nichts geraten.
func conditionOption(f dcField, code string) (string, bool) {
	if code == "" {
		return "", true
	}
	if normalizeOptionalCondition(code) != code {
		return "", false
	}
	if f.Type != "dropdown" {
		return code, true
	}
	found := ""
	n := 0
	for _, o := range f.Options {
		if normalizeOptionalCondition(o) == code {
			found = o
			n++
		}
	}
	return found, n == 1
}

// resolveOutboxField: Discogs-Feld für Zustand oder Notizen laut
// Feldzuordnung; ein Zustand muss genau einer Option entsprechen.
func resolveOutboxField(ctx context.Context, db dbConn, uid string, spec outboxKind, value string) (int, error) {
	fm, defs, err := loadFieldDefs(ctx, db, uid)
	if err != nil {
		return 0, err
	}
	id := fm.byRole(spec.role)
	f, ok := defs[id]
	if id == 0 || !ok {
		return 0, errFieldUnmapped
	}
	if spec.role != "notes" {
		if _, ok := conditionOption(f, value); !ok {
			return 0, errOptionInvalid
		}
	}
	return id, nil
}

// prepareFieldValue: direkt vor dem Senden den exakten Wert für Discogs
// bestimmen. Fehlt das Feld oder passt keine Option, wird nicht gesendet.
func prepareFieldValue(ctx context.Context, db dbConn, uid string, spec outboxKind, e *outboxEntry) *msg {
	var v string
	_ = json.Unmarshal(e.Value, &v)
	_, defs, err := loadFieldDefs(ctx, db, uid)
	if err != nil {
		m := newMsg("outbox_field_missing", "Das Discogs-Feld gibt es nicht mehr. Bitte die Feldzuordnung prüfen.")
		return &m
	}
	f, ok := defs[e.FieldID]
	if e.FieldID == 0 || !ok {
		m := newMsg("outbox_field_missing", "Das Discogs-Feld gibt es nicht mehr. Bitte die Feldzuordnung prüfen.")
		return &m
	}
	if spec.role == "notes" {
		e.Send = v
		return nil
	}
	opt, ok := conditionOption(f, v)
	if !ok {
		m := newMsg("outbox_option_invalid", "Der Zustand ist keine Auswahl des Discogs-Felds", "value", v)
		return &m
	}
	e.Send = opt
	return nil
}

// setLocalValue schreibt einen JSON-Wert in die Spalte des Exemplars (nil = NULL).
func setLocalValue(ctx context.Context, tx pgx.Tx, uid, itemID string, spec outboxKind, v []byte) error {
	_, err := tx.Exec(ctx, `UPDATE collection_items SET `+spec.column+` = ($1::jsonb #>> '{}')::`+spec.cast+`, updated_at = NOW()
		WHERE id::text = $2 AND user_id = $3`, nullableJSON(v), itemID, uid)
	return err
}

func hasEarlierActive(ctx context.Context, db dbConn, uid, key, itemID, kind string, epoch, id int64) bool {
	var n int
	_ = db.QueryRow(ctx, `SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1 AND `+key+`::text = $2 AND kind = $3 AND epoch = $4
		AND id < $5 AND state IN `+outboxRunningStates, uid, itemID, kind, epoch, id).Scan(&n)
	return n > 0
}

func nullableJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

var errRecordNotFound = errCode("record_not_found", "Exemplar nicht gefunden")

// startNewWriteEpoch: neue epoch beginnen und alle offenen Einträge verwerfen.
// Läuft in der Transaktion von „Alles verwerfen“ und der Wiederherstellung.
func startNewWriteEpoch(ctx context.Context, tx pgx.Tx, uid string, reason msg) error {
	if _, err := tx.Exec(ctx, `UPDATE users SET discogs_write_epoch = discogs_write_epoch + 1 WHERE id = $1`, uid); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $2::jsonb, updated_at = NOW()
		WHERE user_id = $1 AND state IN `+outboxOpenStates, uid, reason.jsonOrNull()); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE discogs_conflicts SET resolved_at = NOW() WHERE user_id = $1 AND resolved_at IS NULL`, uid)
	return err
}

// cancelOutboxForGoneItem: Das Exemplar ist bei Discogs verschwunden, während
// Änderungen warten. Die Einträge werden als Konflikt verworfen.
func cancelOutboxForGoneItem(ctx context.Context, tx pgx.Tx, uid, itemID string) error {
	rows, err := tx.Query(ctx, `
		UPDATE discogs_outbox o SET state = 'cancelled', last_error_msg = $3::jsonb, updated_at = NOW()
		FROM users u WHERE u.id = o.user_id AND o.user_id = $1 AND o.item_id::text = $2 AND o.epoch = u.discogs_write_epoch
			AND o.state IN `+outboxOpenStates+`
		RETURNING o.id, o.kind, o.label, o.value, o.base`, uid, itemID,
		newMsg("outbox_instance_gone", "Exemplar ist bei Discogs nicht mehr vorhanden").jsonOrNull())
	if err != nil {
		return err
	}
	type gone struct {
		id          int64
		kind, label string
		value, base []byte
	}
	var list []gone
	for rows.Next() {
		var g gone
		if err := rows.Scan(&g.id, &g.kind, &g.label, &g.value, &g.base); err != nil {
			rows.Close()
			return err
		}
		list = append(list, g)
	}
	rows.Close()
	for _, g := range list {
		if err := recordConflict(ctx, tx, uid, itemID, "", g.id, g.kind, g.label, conflictInstanceGone, g.value, nil, g.base); err != nil {
			return err
		}
	}
	return nil
}

func recordConflict(ctx context.Context, db dbConn, uid, itemID, wantID string, outboxID int64, kind, label, reason string, local, discogs, base []byte) error {
	_, err := db.Exec(ctx, `
		INSERT INTO discogs_conflicts (user_id, item_id, want_id, outbox_id, kind, label, reason, local_value, discogs_value, base_value)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10::jsonb)`,
		uid, nullableText(itemID), nullableText(wantID), outboxID, kind, label, reason, nullableJSON(local), nullableJSON(discogs), nullableJSON(base))
	return err
}

func nullableText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// pendingDiscogsWrites: Anzahl ungesendeter oder fehlgeschlagener Einträge der
// aktuellen epoch. Ein Wert > 0 sperrt „Neu einlesen“.
func (a *App) pendingDiscogsWrites(ctx context.Context, uid string) (int, error) {
	var n int
	err := a.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates, uid).Scan(&n)
	return n, err
}

// loadOpenWriteKinds: je Exemplar die Felder mit offenem Eintrag. Der Abgleich
// überschreibt diese Felder nicht.
func loadOpenWriteKinds(ctx context.Context, db dbConn, uid string) (map[string]map[string]bool, error) {
	rows, err := db.Query(ctx, `
		SELECT o.item_id::text, o.kind FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND o.item_id IS NOT NULL AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]bool{}
		}
		out[id][kind] = true
	}
	return out, rows.Err()
}

// --- Laufzeit: Pause und Wecken ---

type outboxPause struct {
	Until  time.Time `json:"until"`
	Reason msg       `json:"reason"`
}

type outboxRuntime struct {
	mu      sync.Mutex
	pause   map[string]outboxPause
	backoff map[string]time.Duration
	wake    chan struct{}
}

func (a *App) outboxRT() *outboxRuntime {
	a.outboxOnce.Do(func() {
		a.outbox = &outboxRuntime{pause: map[string]outboxPause{}, backoff: map[string]time.Duration{}, wake: make(chan struct{}, 1)}
	})
	return a.outbox
}

func (a *App) kickOutbox() {
	select {
	case a.outboxRT().wake <- struct{}{}:
	default:
	}
}

func (rt *outboxRuntime) paused(uid string, now time.Time) *outboxPause {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	p, ok := rt.pause[uid]
	if !ok || !now.Before(p.Until) {
		return nil
	}
	return &p
}

// pauseFor: ganze Warteschlange des Kontos pausieren. d = 0: wachsende Wartezeit.
func (rt *outboxRuntime) pauseFor(uid string, now time.Time, d time.Duration, reason msg) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if d <= 0 {
		b := rt.backoff[uid]
		if b < outboxBackoffMin {
			b = outboxBackoffMin
		} else {
			b *= 2
		}
		if b > outboxBackoffMax {
			b = outboxBackoffMax
		}
		rt.backoff[uid] = b
		d = b
	}
	rt.pause[uid] = outboxPause{Until: now.Add(d), Reason: reason}
}

func (rt *outboxRuntime) resume(uid string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	delete(rt.pause, uid)
	delete(rt.backoff, uid)
}

// resumeOutbox: nach neuem Token sofort wieder versuchen.
func (a *App) resumeOutbox(uid string) {
	a.outboxRT().resume(uid)
	a.kickOutbox()
}

// lockWithin versucht, die Sperre innerhalb von d zu bekommen, ohne sie
// während des Wartens zu halten.
func lockWithin(ctx context.Context, m *sync.Mutex, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if m.TryLock() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		if sleepCtx(ctx, 100*time.Millisecond) != nil {
			return false
		}
	}
}

// --- Hintergrundprozess ---

// recoverOutbox beim Start: Was beim Beenden gerade gesendet wurde, ist
// unklar und wird vor erneutem Senden nachgelesen. Startet die App nicht mit
// on, verfällt „Senden starten“.
func (a *App) recoverOutbox(ctx context.Context) error {
	if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = 'unclear', updated_at = NOW() WHERE state = 'sending'`); err != nil {
		return err
	}
	if a.cfg.DiscogsWriteMode != discogsWriteOn {
		if _, err := a.db.Exec(ctx, `UPDATE discogs_sync_state SET send_confirmed_epoch = NULL, send_confirmed_at = NULL WHERE send_confirmed_epoch IS NOT NULL`); err != nil {
			return err
		}
	}
	return a.cleanupOutbox(ctx, time.Now())
}

// cleanupOutbox: erledigte und verworfene Einträge sowie erledigte oder
// ausgeblendete Konflikte nach 30 Tagen löschen.
func (a *App) cleanupOutbox(ctx context.Context, now time.Time) error {
	cut := now.Add(-outboxKeepHistory)
	if _, err := a.db.Exec(ctx, `DELETE FROM discogs_outbox WHERE state IN ('done','cancelled') AND updated_at < $1`, cut); err != nil {
		return err
	}
	_, err := a.db.Exec(ctx, `DELETE FROM discogs_conflicts WHERE resolved_at IS NOT NULL AND resolved_at < $1`, cut)
	return err
}

func (a *App) startOutboxWorker(ctx context.Context) {
	if err := a.recoverOutbox(ctx); err != nil {
		log.Printf("Warteschlange zu Discogs: Start fehlgeschlagen: %v", err)
	}
	rt := a.outboxRT()
	go func() {
		t := time.NewTicker(outboxTick)
		defer t.Stop()
		for {
			a.outboxTickOnce(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-rt.wake:
			}
		}
	}()
}

// outboxTickOnce arbeitet für jedes Konto so viele Einträge ab, wie gerade
// möglich sind.
func (a *App) outboxTickOnce(ctx context.Context) {
	if a.cfg.DiscogsWriteMode != discogsWriteOn && a.cfg.DiscogsWriteMode != discogsWriteDryRun {
		return
	}
	rows, err := a.db.Query(ctx, `
		SELECT DISTINCT o.user_id::text FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.epoch = u.discogs_write_epoch AND (o.state IN ('pending','unclear') OR (o.state = 'verifying' AND o.next_check_at <= NOW()))`)
	if err != nil {
		log.Printf("Warteschlange zu Discogs: %v", err)
		return
	}
	uids, err := collectStrings(rows)
	if err != nil {
		return
	}
	for _, uid := range uids {
		for i := 0; i < 500; i++ {
			if !a.processOutboxOnce(ctx, uid) {
				break
			}
		}
	}
}

type outboxEntry struct {
	ID           int64
	ItemID       string
	WantID       string // Wantlist-Eintrag (Phase 3e)
	DependsOn    *int64 // erst nach diesem Eintrag senden („In die Sammlung übernehmen“)
	Kind         string
	InstanceID   int64
	ReleaseID    int64
	Label        string
	Value        []byte
	Base         []byte
	State        string
	Epoch        int64
	Attempts     int
	VerifyChecks int
	FieldID      int     // Discogs-Feld (Zustand, Notizen)
	Known        []int64 // Hinzufügen: vor dem Senden bekannte instance_ids des Release
	Send         string  // exakter Wert für Discogs, von prepareFieldValue gesetzt
	UpdatedAt    time.Time
}

// key: Spalte und ID, an der die Einträge eines Felds hängen.
func (e outboxEntry) key() (string, string) {
	if e.WantID != "" || strings.HasPrefix(e.Kind, "want_") {
		return "want_id", e.WantID
	}
	return "item_id", e.ItemID
}

// dryRunInfo: was gesendet würde (nur in der App sichtbar).
type dryRunInfo struct {
	Outcome      string         `json:"outcome"` // send, nothing, gone
	Method       string         `json:"method,omitempty"`
	Path         string         `json:"path,omitempty"`
	Body         map[string]any `json:"body,omitempty"`
	DiscogsValue any            `json:"discogs_value,omitempty"`
	Conflict     bool           `json:"conflict,omitempty"`
	// AfterAdd: wird erst gesendet, wenn das Hinzufügen zur Sammlung bestätigt ist
	AfterAdd bool `json:"after_add,omitempty"`
}

// processOutboxOnce bearbeitet höchstens einen Eintrag. Rückgabe: ob etwas
// bearbeitet wurde (dann lohnt sich der nächste Eintrag sofort).
func (a *App) processOutboxOnce(ctx context.Context, uid string) bool {
	mode := a.cfg.DiscogsWriteMode
	if mode != discogsWriteOn && mode != discogsWriteDryRun {
		return false
	}
	rt := a.outboxRT()
	now := time.Now()
	if rt.paused(uid, now) != nil {
		return false
	}
	// Nie während einer Wartezeit des Rate-Limits die Sperre halten.
	if a.limiter().busyFor() > 0 {
		return false
	}
	lock := a.userLock(uid)
	if !lock.TryLock() {
		return false
	}
	defer lock.Unlock()

	var epoch int64
	var confirmed *int64
	if err := a.db.QueryRow(ctx, `SELECT u.discogs_write_epoch, s.send_confirmed_epoch FROM users u
		LEFT JOIN discogs_sync_state s ON s.user_id = u.id WHERE u.id = $1`, uid).Scan(&epoch, &confirmed); err != nil {
		return false
	}
	sending := mode == discogsWriteOn && confirmed != nil && *confirmed == epoch
	// Schutz vor Massenlöschung: nicht freigegebene Entfernungen bleiben liegen.
	removeBlocked, wantRemoveBlocked := false, false
	if sending {
		// Ohne verlässliche Zahlen wird keine Löschung gesendet.
		ro, rs, err := countRemoves(ctx, a.db, uid, outboxKindRemove)
		removeBlocked = err != nil || removalsBlocked(ro, rs)
		wo, ws, werr := countRemoves(ctx, a.db, uid, outboxKindWantRemove)
		wantRemoveBlocked = werr != nil || removalsBlocked(wo, ws)
		if err != nil || werr != nil {
			log.Printf("Warteschlange zu Discogs: Entfernungen zählen: %v %v", err, werr)
		}
	}

	// Nächster Eintrag: fällige Nachprüfung, sonst der nächste wartende. Ohne
	// Senden (Probelauf, nicht bestätigt) nur wartende ohne aktuelle Vorschau.
	// Ein Feld, dessen früherer Eintrag noch nachgelesen wird, wartet.
	// Abhängige Einträge (Entfernen von der Wantlist nach „In die Sammlung
	// übernehmen“) werden erst gesendet, wenn das Hinzufügen erledigt oder
	// verworfen ist; im Probelauf zeigt die Vorschau sie trotzdem.
	var e outboxEntry
	var item, want *string
	var known []byte
	err := a.db.QueryRow(ctx, `
		SELECT id, item_id::text, want_id::text, depends_on, kind, instance_id, release_id, label, value, base, state, epoch, attempts, verify_checks, COALESCE(field_id, 0),
			known_instances, updated_at
		FROM discogs_outbox o
		WHERE user_id = $1 AND epoch = $2 AND (
			(state = 'verifying' AND next_check_at <= NOW())
			OR (state IN ('pending','unclear') AND ($3 OR dry_run_at IS NULL)
				AND (state = 'pending' OR next_check_at IS NULL OR next_check_at <= NOW())
				AND (kind <> 'remove' OR remove_released OR NOT $4)
				AND (kind <> 'want_remove' OR depends_on IS NOT NULL OR remove_released OR NOT $5)
				AND (NOT $3 OR depends_on IS NULL OR NOT EXISTS (
					SELECT 1 FROM discogs_outbox d WHERE d.id = o.depends_on AND d.state NOT IN ('done','cancelled')))
				AND NOT EXISTS (
				SELECT 1 FROM discogs_outbox p WHERE p.user_id = o.user_id AND (p.item_id = o.item_id OR p.want_id = o.want_id) AND p.kind = o.kind
					AND p.epoch = o.epoch AND p.id < o.id AND p.state = 'verifying')))
		ORDER BY id LIMIT 1`, uid, epoch, sending, removeBlocked, wantRemoveBlocked).Scan(&e.ID, &item, &want, &e.DependsOn, &e.Kind, &e.InstanceID, &e.ReleaseID, &e.Label, &e.Value, &e.Base, &e.State, &e.Epoch, &e.Attempts, &e.VerifyChecks, &e.FieldID, &known, &e.UpdatedAt)
	if err != nil {
		return false
	}
	if item != nil {
		e.ItemID = *item
	}
	if want != nil {
		e.WantID = *want
	}
	if known != nil {
		_ = json.Unmarshal(known, &e.Known)
	}
	spec, ok := outboxKinds[e.Kind]
	if !ok {
		a.finishOutbox(ctx, e.ID, outboxFailed, newMsg("outbox_kind_unknown", "unbekannte Art"))
		return true
	}
	da := a.getDiscogsAuth(ctx, uid)
	if da.DiscogsUser == "" || da.Mode != "user_token" {
		rt.pauseFor(uid, time.Now(), outboxTokenPause, newMsg("outbox_paused_token", "Discogs ist nicht verbunden oder das Token fehlt."))
		return false
	}
	sctx := withDiscogsLane(ctx, laneSync)

	if e.Kind == outboxKindAdd {
		return a.processAddOnce(ctx, sctx, uid, da, e, sending)
	}
	if e.Kind == outboxKindRemove {
		return a.processRemoveOnce(ctx, sctx, uid, da, e, sending)
	}
	if strings.HasPrefix(e.Kind, "want_") {
		return a.processWantOnce(ctx, sctx, uid, da, e, sending)
	}
	if e.State == outboxVerifying {
		// Nur lesen, nie erneut senden.
		return a.verifyOutbox(ctx, sctx, uid, da, e, spec)
	}

	for redirects := 0; ; redirects++ {
		if redirects > 0 && a.limiter().busyFor() > 0 {
			return true // nie unter der Sperre auf das Tempolimit warten; im nächsten Durchgang weiter
		}
		page, ok := a.readOutboxRelease(sctx, uid, da, e)
		if !ok {
			return false // pausiert
		}
		inst := findInstance(page, e.InstanceID)
		if inst == nil {
			if !sending {
				a.storeDryRun(ctx, e, dryRunInfo{Outcome: "gone"})
				return true
			}
			a.outboxGone(ctx, uid, e)
			return true
		}
		cur := spec.current(*inst, e)
		curJSON, _ := json.Marshal(cur)
		info := dryRunInfo{DiscogsValue: cur}
		if canonJSON(curJSON) == canonJSON(e.Value) {
			info.Outcome = "nothing"
			if !sending {
				a.storeDryRun(ctx, e, info)
				return true
			}
			a.finishOutbox(ctx, e.ID, outboxDone, newMsg("outbox_already_set", "Wert stimmte bei Discogs schon"))
			a.alignRelease(ctx, uid, e, page)
			rt.resume(uid)
			return true
		}
		if spec.role != "" {
			// Fehler vor dem Senden: Feld fehlt oder keine passende Option.
			if m := prepareFieldValue(ctx, a.db, uid, spec, &e); m != nil {
				a.failOutbox(ctx, uid, e, *m)
				return true
			}
		}
		info.Outcome = "send"
		info.Method, info.Path, info.Body = spec.request(da.DiscogsUser, *inst, e)
		info.Conflict = a.isOutboxConflict(ctx, uid, e, curJSON)
		if !sending {
			a.storeDryRun(ctx, e, info)
			return true
		}

		// Direkt vor dem Senden: epoch, Modus und Status nochmals prüfen.
		if a.cfg.DiscogsWriteMode != discogsWriteOn {
			return false
		}
		claimed, err := a.claimOutbox(ctx, uid, e, info, curJSON)
		if err != nil || !claimed {
			return claimed || err == nil
		}
		var body []byte
		if info.Body != nil {
			body, _ = json.Marshal(info.Body)
		}
		_, code, err := a.discogsDo(sctx, info.Method, discogsAPIBase+info.Path, body, da)
		switch {
		case errors.Is(err, ErrDiscogsWriteBlocked):
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			return false
		case err != nil:
			// Netzausfall oder Zeitüberschreitung: Ausgang unklar, nachlesen.
			a.setOutboxState(ctx, e.ID, outboxUnclear, nil)
			rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_network", "Discogs nicht erreichbar, Warteschlange pausiert"))
			return false
		case code >= 200 && code < 300:
			// Angenommen heißt nicht übernommen: erst nachlesen, dann erledigt.
			if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = 'verifying', verify_checks = 0, next_check_at = NOW(),
				sent_at = NOW(), updated_at = NOW() WHERE id = $1 AND state = 'sending'`, e.ID); err != nil {
				log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", e.ID, err)
				return false
			}
			rt.resume(uid)
			e.State, e.VerifyChecks = outboxVerifying, 0
			if a.limiter().busyFor() > 0 {
				return true // Tempolimit belegt: Sperre freigeben, im nächsten Durchgang nachlesen
			}
			a.verifyOutbox(ctx, sctx, uid, da, e, spec)
			return true
		case code == http.StatusTooManyRequests:
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			rt.pauseFor(uid, time.Now(), a.limiter().busyFor()+time.Second, newMsg("outbox_paused_rate", "Discogs bremst (429), Warteschlange pausiert"))
			return false
		case code == http.StatusUnauthorized:
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			rt.pauseFor(uid, time.Now(), outboxTokenPause, newMsg("outbox_paused_token", "Discogs lehnt das Token ab (401). Bitte das Token in den Einstellungen prüfen."))
			return false
		case code >= 500:
			a.setOutboxState(ctx, e.ID, outboxUnclear, nil)
			rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_server", "Discogs meldet einen Serverfehler, Warteschlange pausiert", "status", code))
			return false
		case code == http.StatusNotFound:
			// Nicht automatisch erledigt oder gelöscht: nachlesen, ob das
			// Exemplar fehlt oder nur in einem anderen Ordner liegt.
			if redirects >= outboxMaxRedirect {
				a.failOutbox(ctx, uid, e, newMsg("outbox_http", "Discogs lehnt die Änderung ab", "status", code))
				return true
			}
			a.setOutboxState(ctx, e.ID, outboxPending, nil)
			e.State = outboxPending
			continue
		default:
			a.failOutbox(ctx, uid, e, newMsg("outbox_http", "Discogs lehnt die Änderung ab", "status", code))
			return true
		}
	}
}

// verifyOutbox liest nach dem Senden nach, ob der Wert bei Discogs stimmt.
// Erledigt ist der Eintrag erst dann. Sonst wird nach outboxVerifyAfter erneut
// gelesen (ohne erneut zu senden); stimmt er dann noch nicht, ist er
// fehlgeschlagen. Die Sperre wird nur für dieses eine Lesen gehalten.
func (a *App) verifyOutbox(ctx, sctx context.Context, uid string, da discogsAuth, e outboxEntry, spec outboxKind) bool {
	page, ok := a.readOutboxRelease(sctx, uid, da, e)
	if !ok {
		return false // pausiert; bleibt „wird geprüft“ und wird später gelesen
	}
	inst := findInstance(page, e.InstanceID)
	if inst == nil {
		a.outboxGone(ctx, uid, e)
		return true
	}
	curJSON, _ := json.Marshal(spec.current(*inst, e))
	a.verifyStep(ctx, uid, e, canonJSON(curJSON) == canonJSON(e.Value), func() { a.alignRelease(ctx, uid, e, page) })
	return true
}

// verifyStep: Ergebnis eines Nachlesens. ok: Wert stimmt bei Discogs, dann
// erledigt (after läuft danach). Sonst überholt, fehlgeschlagen oder nächste
// Prüfung nach outboxVerifyAfter.
func (a *App) verifyStep(ctx context.Context, uid string, e outboxEntry, ok bool, after func()) {
	if ok {
		if tag, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = 'done', last_error_msg = NULL, next_check_at = NULL, updated_at = NOW()
			WHERE id = $1 AND state = 'verifying'`, e.ID); err != nil || tag.RowsAffected() == 0 {
			return
		}
		log.Printf("Warteschlange zu Discogs: Eintrag %d done", e.ID)
		if after != nil {
			after()
		}
		return
	}
	if k, id := e.key(); id != "" && newerOutboxEntry(ctx, a.db, uid, k, id, e.Kind, e.Epoch, e.ID) {
		a.failOutbox(ctx, uid, e, msg{})
		return
	}
	if e.VerifyChecks >= len(outboxVerifyAfter) {
		a.failOutbox(ctx, uid, e, newMsg("outbox_not_applied", "Discogs hat die Änderung angenommen, aber nicht übernommen"))
		return
	}
	if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET verify_checks = $2, next_check_at = COALESCE(sent_at, NOW()) + make_interval(secs => $3),
		updated_at = NOW() WHERE id = $1 AND state = 'verifying'`, e.ID, e.VerifyChecks+1, outboxVerifyAfter[e.VerifyChecks].Seconds()); err != nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", e.ID, err)
	}
}

// alignRelease: Nach dem Schreiben den gelesenen Stand übernehmen. Die Bewertung gilt bei Discogs je Release und Nutzer. Nach dem
// Schreiben werden alle anderen Exemplare desselben Release an den gelesenen
// Stand angeglichen, sofern für sie kein eigener Eintrag offen ist.
func (a *App) alignRelease(ctx context.Context, uid string, e outboxEntry, page []dcInstance) {
	if e.FieldID != 0 {
		// Zustand, Notizen: die gespeicherte Kopie der Discogs-Felder an den
		// gelesenen Wert angleichen, damit der nächste Abgleich nichts ändert.
		if in := findInstance(page, e.InstanceID); in != nil {
			if _, err := a.db.Exec(ctx, `
				UPDATE collection_items SET discogs_fields = CASE WHEN $4 = '' THEN COALESCE(discogs_fields, '{}'::jsonb) - $3
					ELSE jsonb_set(COALESCE(discogs_fields, '{}'::jsonb), ARRAY[$3], to_jsonb($4::text)) END
				WHERE user_id = $1 AND discogs_instance_id = $2`,
				uid, e.InstanceID, strconv.Itoa(e.FieldID), instanceFieldValue(*in, e.FieldID)); err != nil {
				log.Printf("Warteschlange zu Discogs: Angleichen nach Eintrag %d: %v", e.ID, err)
			}
		}
		return
	}
	if e.Kind != outboxKindRating {
		return
	}
	for _, in := range page {
		if in.InstanceID == e.InstanceID {
			continue
		}
		if _, err := a.db.Exec(ctx, `
			UPDATE collection_items c SET discogs_rating = $3, updated_at = NOW()
			FROM users u WHERE u.id = c.user_id AND c.user_id = $1 AND c.discogs_instance_id = $2
				AND COALESCE(c.discogs_rating, 0) <> $3
				AND NOT EXISTS (SELECT 1 FROM discogs_outbox o WHERE o.user_id = c.user_id AND o.item_id = c.id
					AND o.kind = 'rating' AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates+`)`,
			uid, in.InstanceID, in.Rating); err != nil {
			log.Printf("Warteschlange zu Discogs: Angleichen nach Eintrag %d: %v", e.ID, err)
		}
	}
}

func findInstance(page []dcInstance, iid int64) *dcInstance {
	for i := range page {
		if page[i].InstanceID == iid {
			return &page[i]
		}
	}
	return nil
}

// outboxGet: Leseanfrage für die Warteschlange. ok=false: Die Warteschlange
// wurde pausiert (Netz, 429, 401, 5xx, unerwartete Antwort). 404 ist ok.
func (a *App) outboxGet(ctx context.Context, uid string, da discogsAuth, endpoint string) ([]byte, int, bool) {
	rt := a.outboxRT()
	body, code, err := a.discogsDo(ctx, http.MethodGet, endpoint, nil, da)
	switch {
	case err != nil:
		rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_network", "Discogs nicht erreichbar, Warteschlange pausiert"))
		return nil, code, false
	case code == http.StatusTooManyRequests:
		rt.pauseFor(uid, time.Now(), a.limiter().busyFor()+time.Second, newMsg("outbox_paused_rate", "Discogs bremst (429), Warteschlange pausiert"))
		return nil, code, false
	case code == http.StatusUnauthorized:
		rt.pauseFor(uid, time.Now(), outboxTokenPause, newMsg("outbox_paused_token", "Discogs lehnt das Token ab (401). Bitte das Token in den Einstellungen prüfen."))
		return nil, code, false
	case code == http.StatusNotFound:
		return nil, code, true
	case code != http.StatusOK:
		rt.pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_server", "Discogs meldet einen Serverfehler, Warteschlange pausiert", "status", code))
		return nil, code, false
	}
	return body, code, true
}

// readOutboxRelease liest alle Exemplare des Release bei Discogs. Rückgabe
// ok=false: Die Warteschlange wurde pausiert. Leere Liste: kein Exemplar.
func (a *App) readOutboxRelease(ctx context.Context, uid string, da discogsAuth, e outboxEntry) ([]dcInstance, bool) {
	endpoint := fmt.Sprintf("%s/users/%s/collection/releases/%d", discogsAPIBase, url.PathEscape(da.DiscogsUser), e.ReleaseID)
	body, code, ok := a.outboxGet(ctx, uid, da, endpoint)
	if !ok || code == http.StatusNotFound {
		return nil, ok
	}
	var page struct {
		Releases []dcInstance `json:"releases"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		a.outboxRT().pauseFor(uid, time.Now(), 0, newMsg("outbox_paused_server", "Antwort von Discogs nicht lesbar, Warteschlange pausiert", "status", code))
		return nil, false
	}
	return page.Releases, true
}

// isOutboxConflict: Der Wert bei Discogs ist weder der Ausgangswert noch ein
// Wert, den die App selbst vorher für dieses Feld gesendet hat. Die Bewertung
// gilt bei Discogs je Release: Dort zählen auch eigene Einträge für andere
// Exemplare desselben Release.
func (a *App) isOutboxConflict(ctx context.Context, uid string, e outboxEntry, cur []byte) bool {
	c := canonJSON(cur)
	if e.Base == nil || canonJSON(e.Base) == c {
		return false
	}
	var n int
	key, id := e.key()
	_ = a.db.QueryRow(ctx, `SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1 AND kind = $3
		AND (`+key+`::text = $2 OR ($3 = 'rating' AND release_id = $7))
		AND epoch = $4 AND id < $5 AND state <> 'cancelled' AND (value = $6::jsonb OR base = $6::jsonb)`,
		uid, id, e.Kind, e.Epoch, e.ID, c, e.ReleaseID).Scan(&n)
	return n == 0
}

// claimOutbox: im selben Zug prüfen und auf „sendet“ setzen. false, wenn sich
// Eintrag, epoch oder Bestätigung inzwischen geändert haben.
func (a *App) claimOutbox(ctx context.Context, uid string, e outboxEntry, info dryRunInfo, cur []byte) (bool, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var state string
	var value []byte
	var epoch, curEpoch int64
	var confirmed *int64
	if err := tx.QueryRow(ctx, `
		SELECT o.state, o.value, o.epoch, u.discogs_write_epoch, s.send_confirmed_epoch
		FROM discogs_outbox o JOIN users u ON u.id = o.user_id LEFT JOIN discogs_sync_state s ON s.user_id = o.user_id
		WHERE o.id = $1 AND o.user_id = $2 FOR UPDATE OF o`, e.ID, uid).Scan(&state, &value, &epoch, &curEpoch, &confirmed); err != nil {
		return false, err
	}
	if (state != outboxPending && state != outboxUnclear) || epoch != curEpoch || confirmed == nil || *confirmed != curEpoch ||
		canonJSON(value) != canonJSON(e.Value) {
		return false, nil
	}
	if info.Conflict {
		if err := recordConflict(ctx, tx, uid, e.ItemID, e.WantID, e.ID, e.Kind, e.Label, conflictBothChanged, e.Value, cur, e.Base); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'sending', attempts = attempts + 1, verify_checks = 0, next_check_at = NULL,
		dry_run = $2::jsonb, updated_at = NOW() WHERE id = $1`,
		e.ID, jsonText(info)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (a *App) setOutboxState(ctx context.Context, id int64, state string, m *msg) {
	var mj []byte
	if m != nil {
		mj = m.jsonOrNull()
	}
	if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = $2, last_error_msg = COALESCE($3::jsonb, last_error_msg), updated_at = NOW() WHERE id = $1`, id, state, mj); err != nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", id, err)
	}
}

func (a *App) finishOutbox(ctx context.Context, id int64, state string, m msg) {
	if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET state = $2, last_error_msg = $3::jsonb, updated_at = NOW(),
		sent_at = CASE WHEN $2 = 'done' THEN NOW() ELSE sent_at END WHERE id = $1`, id, state, m.jsonOrNull()); err != nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", id, err)
		return
	}
	log.Printf("Warteschlange zu Discogs: Eintrag %d %s", id, state)
}

// newerOutboxEntry: Gibt es für dasselbe Feld einen neueren, nicht
// verworfenen Eintrag derselben epoch (auch erledigt)? Dann ist dieser überholt.
func newerOutboxEntry(ctx context.Context, db dbConn, uid, key, itemID, kind string, epoch, id int64) bool {
	var n int
	_ = db.QueryRow(ctx, `SELECT COUNT(*) FROM discogs_outbox WHERE user_id = $1 AND `+key+`::text = $2 AND kind = $3 AND epoch = $4
		AND id > $5 AND state <> 'cancelled'`, uid, itemID, kind, epoch, id).Scan(&n)
	return n > 0
}

// failOutbox: Discogs lehnt ab oder übernimmt nicht. Ist der Eintrag durch
// einen neueren überholt, wird er verworfen statt als Fehler stehen zu
// bleiben; sonst könnte „Erneut versuchen“ später den neueren Wert
// überschreiben. Der nächste Eintrag erwartete bei Discogs den Wert dieses
// Eintrags; da er nicht angekommen ist, übernimmt er dessen Ausgangswert.
func (a *App) failOutbox(ctx context.Context, uid string, e outboxEntry, m msg) {
	if key, id := e.key(); id != "" && newerOutboxEntry(ctx, a.db, uid, key, id, e.Kind, e.Epoch, e.ID) {
		if _, err := a.db.Exec(ctx, `
			UPDATE discogs_outbox SET base = $6::jsonb, updated_at = NOW() WHERE id = (
				SELECT id FROM discogs_outbox WHERE user_id = $1 AND `+key+`::text = $2 AND kind = $3 AND epoch = $4
					AND id > $5 AND state <> 'cancelled' ORDER BY id LIMIT 1)
			AND state IN ('pending','unclear','failed') AND base IS NOT DISTINCT FROM $7::jsonb`,
			uid, id, e.Kind, e.Epoch, e.ID, nullableJSON(e.Base), nullableJSON(e.Value)); err != nil {
			log.Printf("Warteschlange zu Discogs: Eintrag %d: %v", e.ID, err)
		}
		a.finishOutbox(ctx, e.ID, outboxCancelled, newMsg("outbox_superseded", "durch neuere Änderung ersetzt"))
		return
	}
	a.finishOutbox(ctx, e.ID, outboxFailed, m)
}

func (a *App) storeDryRun(ctx context.Context, e outboxEntry, info dryRunInfo) {
	// Nur, wenn der Eintrag sich seit dem Lesen nicht geändert hat.
	if _, err := a.db.Exec(ctx, `UPDATE discogs_outbox SET dry_run = $2::jsonb, dry_run_at = NOW() WHERE id = $1 AND updated_at = $3`,
		e.ID, jsonText(info), e.UpdatedAt); err != nil {
		log.Printf("Warteschlange zu Discogs: Probelauf %d: %v", e.ID, err)
	}
}

func (a *App) outboxGone(ctx context.Context, uid string, e outboxEntry) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $2::jsonb, updated_at = NOW() WHERE id = $1 AND state IN ('pending','unclear','verifying')`,
		e.ID, newMsg("outbox_instance_gone", "Exemplar ist bei Discogs nicht mehr vorhanden").jsonOrNull()); err != nil {
		return
	}
	if err := recordConflict(ctx, tx, uid, e.ItemID, e.WantID, e.ID, e.Kind, e.Label, conflictInstanceGone, e.Value, nil, e.Base); err != nil {
		return
	}
	if tx.Commit(ctx) == nil {
		log.Printf("Warteschlange zu Discogs: Eintrag %d verworfen, Exemplar fehlt bei Discogs", e.ID)
	}
}

// --- HTTP ---

func (a *App) writeModeAllowsQueue() bool {
	return a.cfg.DiscogsWriteMode == discogsWriteOn || a.cfg.DiscogsWriteMode == discogsWriteDryRun
}

// handleSetItemDiscogs: Bewertung und Discogs-Ordner eines verknüpften
// Exemplars ändern. Die Änderung wird eingereiht.
func (a *App) handleSetItemDiscogs(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id := r.PathValue("id")
	var req struct {
		Rating   *int `json:"rating"`
		FolderID *int `json:"folder_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Rating == nil && req.FolderID == nil) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Ungültige Anfrage")
		return
	}
	if !a.writeModeAllowsQueue() {
		writeErrorErr(w, http.StatusConflict, "discogs_write_off", errDiscogsWriteOff)
		return
	}
	if err := a.validateDiscogsValues(r.Context(), uid, req.Rating, req.FolderID); err != nil {
		writeErrorErr(w, http.StatusBadRequest, "invalid_request", err)
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(r.Context())
	if err := enqueueItemDiscogs(r.Context(), tx, uid, id, req.Rating, req.FolderID); err != nil {
		writeOutboxErr(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	a.kickOutbox()
	row := a.db.QueryRow(r.Context(), `SELECT `+selectItemCols+` FROM collection_items WHERE id::text = $1 AND user_id = $2`, id, uid)
	item, err := scanCollectionRow(row)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func enqueueItemDiscogs(ctx context.Context, tx pgx.Tx, uid, id string, rating, folder *int) error {
	if rating != nil {
		if _, err := enqueueDiscogsChange(ctx, tx, uid, id, outboxKindRating, *rating); err != nil {
			return err
		}
	}
	if folder != nil {
		if _, err := enqueueDiscogsChange(ctx, tx, uid, id, outboxKindFolder, *folder); err != nil {
			return err
		}
	}
	return nil
}

func writeOutboxErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errRecordNotFound):
		writeErrorErr(w, http.StatusNotFound, "record_not_found", err)
	case errors.Is(err, errNotLinked):
		writeErrorErr(w, http.StatusConflict, "record_no_instance", err)
	case errors.Is(err, errFieldUnmapped):
		writeErrorErr(w, http.StatusConflict, "discogs_field_unmapped", err)
	case errors.Is(err, errOptionInvalid):
		writeErrorErr(w, http.StatusBadRequest, "discogs_option_invalid", err)
	case errors.Is(err, errOutboxBusy):
		writeErrorErr(w, http.StatusConflict, "record_outbox_busy", err)
	case errors.Is(err, errWantNotFound):
		writeErrorErr(w, http.StatusNotFound, "wantlist_not_found", err)
	case errors.Is(err, errWantNotOnDiscogs):
		writeErrorErr(w, http.StatusConflict, "want_not_on_discogs", err)
	default:
		log.Printf("Warteschlange zu Discogs: Einreihen fehlgeschlagen: %v", err)
		writeError(w, http.StatusInternalServerError, "outbox_enqueue_failed", "Änderung konnte nicht gespeichert werden")
	}
}

func (a *App) validateDiscogsValues(ctx context.Context, uid string, rating, folder *int) error {
	if rating != nil && (*rating < 0 || *rating > 5) {
		return errRatingInvalid
	}
	if folder != nil {
		if *folder <= 0 {
			return errFolderInvalid
		}
		var ok bool
		_ = a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM discogs_folders WHERE user_id = $1 AND folder_id = $2)`, uid, *folder).Scan(&ok)
		if !ok {
			return errFolderInvalid
		}
	}
	return nil
}

type outboxEntryView struct {
	ID        int64      `json:"id"`
	ItemID    *string    `json:"item_id"`
	WantID    *string    `json:"want_id"`
	Kind      string     `json:"kind"`
	Label     string     `json:"label"`
	Value     any        `json:"value"`
	Base      any        `json:"base"`
	State     string     `json:"state"`
	Attempts  int        `json:"attempts"`
	Error     *msg       `json:"error"`
	DryRun    any        `json:"dry_run"`
	DryRunAt  *time.Time `json:"dry_run_at"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	SentAt    *time.Time `json:"sent_at"`
	NextCheck *time.Time `json:"next_check_at"`
}

type conflictView struct {
	ID           int64     `json:"id"`
	ItemID       *string   `json:"item_id"`
	Kind         string    `json:"kind"`
	Label        string    `json:"label"`
	Reason       string    `json:"reason"`
	LocalValue   any       `json:"local_value"`
	DiscogsValue any       `json:"discogs_value"`
	BaseValue    any       `json:"base_value"`
	CreatedAt    time.Time `json:"created_at"`
}

func rawAny(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	return v
}

// handleOutboxStatus: Übersicht der Warteschlange für die Einstellungen.
func (a *App) handleOutboxStatus(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	ctx := r.Context()
	var epoch int64
	var confirmed *int64
	var confirmedAt *time.Time
	if err := a.db.QueryRow(ctx, `SELECT u.discogs_write_epoch, s.send_confirmed_epoch, s.send_confirmed_at FROM users u
		LEFT JOIN discogs_sync_state s ON s.user_id = u.id WHERE u.id = $1`, uid).Scan(&epoch, &confirmed, &confirmedAt); err != nil {
		writeError(w, http.StatusInternalServerError, "status_read_failed", "Status konnte nicht gelesen werden")
		return
	}
	// Offene Einträge vollständig, erledigte und verworfene der letzten 24 Stunden begrenzt.
	entries := []outboxEntryView{}
	for _, q := range []string{
		`WHERE user_id = $1 AND epoch = $2 AND state IN ` + outboxOpenStates + ` ORDER BY id`,
		`WHERE user_id = $1 AND $2::bigint > 0 AND state IN ('done','cancelled') AND updated_at > NOW() - INTERVAL '1 day' ORDER BY id DESC LIMIT 100`,
	} {
		list, err := loadOutboxViews(ctx, a.db, q, uid, epoch)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "status_read_failed", "Status konnte nicht gelesen werden")
			return
		}
		entries = append(entries, list...)
	}
	var nPending, nVerifying, nFailed, nDone int
	if err := a.db.QueryRow(ctx, `SELECT
			COUNT(*) FILTER (WHERE epoch = $2 AND state IN ('pending','sending','unclear')),
			COUNT(*) FILTER (WHERE epoch = $2 AND state = 'verifying'),
			COUNT(*) FILTER (WHERE epoch = $2 AND state = 'failed'),
			COUNT(*) FILTER (WHERE state = 'done' AND updated_at > NOW() - INTERVAL '1 day')
		FROM discogs_outbox WHERE user_id = $1`, uid, epoch).Scan(&nPending, &nVerifying, &nFailed, &nDone); err != nil {
		writeError(w, http.StatusInternalServerError, "status_read_failed", "Status konnte nicht gelesen werden")
		return
	}
	counts := map[string]int{"pending": nPending, "verifying": nVerifying, "failed": nFailed, "done": nDone}
	fp, _, err := outboxFingerprint(ctx, a.db, uid, epoch, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "status_read_failed", "Status konnte nicht gelesen werden")
		return
	}
	conflicts := []conflictView{}
	if crows, err := a.db.Query(ctx, `SELECT id, item_id::text, kind, label, reason, local_value, discogs_value, base_value, created_at
		FROM discogs_conflicts WHERE user_id = $1 AND resolved_at IS NULL ORDER BY id DESC LIMIT 200`, uid); err == nil {
		for crows.Next() {
			var c conflictView
			var l, d, b []byte
			if crows.Scan(&c.ID, &c.ItemID, &c.Kind, &c.Label, &c.Reason, &l, &d, &b, &c.CreatedAt) == nil {
				c.LocalValue, c.DiscogsValue, c.BaseValue = rawAny(l), rawAny(d), rawAny(b)
				conflicts = append(conflicts, c)
			}
		}
		crows.Close()
	}
	resp := map[string]any{
		"mode":         a.cfg.DiscogsWriteMode,
		"confirmed":    a.cfg.DiscogsWriteMode == discogsWriteOn && confirmed != nil && *confirmed == epoch,
		"confirmed_at": confirmedAt,
		"entries":      entries,
		"conflicts":    conflicts,
		"counts":       counts,
		"paused":       a.outboxRT().paused(uid, time.Now()),
		// Fingerabdruck der wartenden Einträge (ID und Wert) für „Senden starten“
		"confirm_fingerprint": fp,
	}
	// Schutz vor Massenlöschung: Stand für die Freigabe in den Einstellungen.
	// Sammlung und Wantlist werden getrennt gezählt.
	for key, kind := range map[string]string{"removals": outboxKindRemove, "want_removals": outboxKindWantRemove} {
		ro, rs, err := countRemoves(ctx, a.db, uid, kind)
		var unreleased int
		if err == nil {
			err = a.db.QueryRow(ctx, `SELECT COUNT(*) FROM discogs_outbox o JOIN users u ON u.id = o.user_id
			WHERE o.user_id = $1 AND o.kind = $2 AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates+` AND NOT o.remove_released
				AND o.depends_on IS NULL`, uid, kind).Scan(&unreleased)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "Fehler")
			return
		}
		resp[key] = map[string]any{"open": ro, "sent_24h": rs, "limit": removeLimit, "unreleased": unreleased,
			"blocked": unreleased > 0 && removalsBlocked(ro, rs)}
	}
	writeJSON(w, http.StatusOK, resp)
}

func loadOutboxViews(ctx context.Context, db dbConn, where, uid string, epoch int64) ([]outboxEntryView, error) {
	rows, err := db.Query(ctx, `
		SELECT id, item_id::text, want_id::text, kind, label, value, base, state, attempts, last_error_msg, dry_run, dry_run_at, created_at, updated_at, sent_at, next_check_at
		FROM discogs_outbox `+where, uid, epoch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outboxEntryView
	for rows.Next() {
		var v outboxEntryView
		var value, base, errMsg, dry []byte
		if err := rows.Scan(&v.ID, &v.ItemID, &v.WantID, &v.Kind, &v.Label, &value, &base, &v.State, &v.Attempts, &errMsg, &dry, &v.DryRunAt, &v.CreatedAt, &v.UpdatedAt, &v.SentAt, &v.NextCheck); err != nil {
			return nil, err
		}
		v.Value, v.Base, v.DryRun, v.Error = rawAny(value), rawAny(base), rawAny(dry), msgFromJSON(errMsg)
		out = append(out, v)
	}
	return out, rows.Err()
}

// outboxFingerprint: Prüfsumme über ID und Wert aller wartenden Einträge der
// epoch. „Senden starten“ gilt nur, wenn sie seit der Anzeige gleich ist.
func outboxFingerprint(ctx context.Context, db dbConn, uid string, epoch int64, forUpdate bool) (string, int, error) {
	q := `SELECT id, value FROM discogs_outbox WHERE user_id = $1 AND epoch = $2 AND state IN ('pending','unclear','sending') ORDER BY id`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rows, err := db.Query(ctx, q, uid, epoch)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	h := sha256.New()
	n := 0
	for rows.Next() {
		var id int64
		var v []byte
		if err := rows.Scan(&id, &v); err != nil {
			return "", 0, err
		}
		fmt.Fprintf(h, "%d=%s;", id, canonJSON(v))
		n++
	}
	return hex.EncodeToString(h.Sum(nil)), n, rows.Err()
}

// handleOutboxItems: Status je Platte (nur Exemplare mit offenem Eintrag).
func (a *App) handleOutboxItems(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	// Exemplare und Wantlist-Einträge getrennt.
	rows, err := a.db.Query(r.Context(), `
		SELECT o.item_id IS NULL, COALESCE(o.item_id, o.want_id)::text, BOOL_OR(o.state = 'failed') FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = $1 AND (o.item_id IS NOT NULL OR o.want_id IS NOT NULL) AND o.epoch = u.discogs_write_epoch AND o.state IN `+outboxOpenStates+`
		GROUP BY 1, 2`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "status_read_failed", "Status konnte nicht gelesen werden")
		return
	}
	defer rows.Close()
	out, wants := map[string]string{}, map[string]string{}
	for rows.Next() {
		var isWant bool
		var id string
		var failed bool
		if rows.Scan(&isWant, &id, &failed) == nil {
			st := outboxPending
			if failed {
				st = outboxFailed
			}
			if isWant {
				wants[id] = st
			} else {
				out[id] = st
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "wants": wants, "mode": a.cfg.DiscogsWriteMode})
}

// handleOutboxConfirm: „Senden starten“. Die App schickt die Einträge mit, die
// sie gezeigt hat; stimmt die Liste nicht mehr, muss neu bestätigt werden.
func (a *App) handleOutboxConfirm(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	ctx := r.Context()
	var req struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Ungültige Anfrage")
		return
	}
	if a.cfg.DiscogsWriteMode != discogsWriteOn {
		writeError(w, http.StatusConflict, "outbox_not_on", "Senden ist nur mit DISCOGS_WRITE_MODE=on möglich.")
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(ctx)
	var epoch int64
	if err := tx.QueryRow(ctx, `SELECT discogs_write_epoch FROM users WHERE id = $1 FOR UPDATE`, uid).Scan(&epoch); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	fp, count, err := outboxFingerprint(ctx, tx, uid, epoch, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if req.Fingerprint == "" || req.Fingerprint != fp {
		writeError(w, http.StatusConflict, "outbox_list_changed", "Die Liste hat sich geändert. Bitte erneut prüfen und bestätigen.")
		return
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO discogs_sync_state (user_id, send_confirmed_epoch, send_confirmed_at, updated_at) VALUES ($1, $2, NOW(), NOW())
		ON CONFLICT (user_id) DO UPDATE SET send_confirmed_epoch = $2, send_confirmed_at = NOW(), updated_at = NOW()`, uid, epoch); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	a.resumeOutbox(uid)
	writeJSON(w, http.StatusOK, map[string]any{"confirmed": true, "count": count})
}

func outboxPathID(r *http.Request, name string) (int64, bool) {
	var id int64
	if _, err := fmt.Sscan(r.PathValue(name), &id); err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// handleOutboxCancel: wartenden oder fehlgeschlagenen Eintrag verwerfen. Der
// lokale Wert geht auf den Discogs-Stand zurück (bzw. auf den Wert eines noch
// laufenden früheren Eintrags).
func (a *App) handleOutboxCancel(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	ctx := r.Context()
	id, ok := outboxPathID(r, "entry")
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}
	lock := a.userLock(uid)
	if !lockWithin(ctx, lock, handlerLockWait) {
		writeErrorErr(w, http.StatusConflict, "sync_busy", errSyncBusy)
		return
	}
	defer lock.Unlock()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(ctx)
	var item, want *string
	var kind, state string
	var epoch, releaseID int64
	var base []byte
	var instanceID *int64
	err = tx.QueryRow(ctx, `SELECT item_id::text, want_id::text, kind, state, epoch, base, instance_id, release_id FROM discogs_outbox WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, uid).
		Scan(&item, &want, &kind, &state, &epoch, &base, &instanceID, &releaseID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "outbox_not_found", "Eintrag nicht gefunden")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if state != outboxPending && state != outboxFailed && state != outboxUnclear {
		writeError(w, http.StatusConflict, "outbox_not_cancellable", "Dieser Eintrag lässt sich nicht mehr verwerfen.")
		return
	}
	if kind == outboxKindAdd && state == outboxUnclear {
		// Hinzufügen mit unklarem Ausgang: erst bei Discogs klären, sonst entsteht ein Duplikat.
		writeErrorErr(w, http.StatusConflict, "record_add_in_progress", errAddInProgress)
		return
	}
	trashMissing := false
	if kind == outboxKindRemove || kind == outboxKindWantRemove {
		// Löschen mit unklarem Ausgang: erst bei Discogs nachsehen.
		if state == outboxUnclear || (kind == outboxKindRemove && instanceID == nil) {
			writeErrorErr(w, http.StatusConflict, "record_outbox_busy", errOutboxBusy)
			return
		}
		// Verwerfen holt das Exemplar bzw. den Wantlist-Eintrag aus dem
		// Papierkorb zurück, mit allen lokalen Daten (und Fotos). Sonst legte
		// der Abgleich ihn ohne diese neu an.
		trashKind, trashField, trashKey := "collection_item", "discogs_instance_id", int64(0)
		if instanceID != nil {
			trashKey = *instanceID
		}
		if kind == outboxKindWantRemove {
			trashKind, trashField, trashKey = "wantlist_item", "discogs_release_id", releaseID
		}
		var trashID string
		err := tx.QueryRow(ctx, `SELECT id::text FROM trash_items WHERE user_id = $1 AND kind = $3
			AND data->'item'->>'`+trashField+`' = $2::bigint::text ORDER BY created_at DESC LIMIT 1`, uid, trashKey, trashKind).Scan(&trashID)
		switch {
		case err == nil:
			if err := restoreTrashItem(ctx, tx, uid, trashID); err != nil {
				writeTrashRestoreError(w, uid, err)
				return
			}
			if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET last_error_msg = $2::jsonb WHERE id = $1`,
				id, newMsg("outbox_cancelled_user", "von Hand verworfen").jsonOrNull()); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "Fehler")
				return
			}
			if err := tx.Commit(ctx); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "Fehler")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"cancelled": true, "restored": true})
			return
		case errors.Is(err, pgx.ErrNoRows):
			// Nicht mehr im Papierkorb (abgelaufen): trotzdem verwerfen, der
			// Abgleich legt das Exemplar neu an.
			trashMissing = true
		default:
			writeError(w, http.StatusInternalServerError, "internal", "Fehler")
			return
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_outbox SET state = 'cancelled', last_error_msg = $2::jsonb, updated_at = NOW() WHERE id = $1`,
		id, newMsg("outbox_cancelled_user", "von Hand verworfen").jsonOrNull()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if kind == outboxKindAdd {
		// Kam das Exemplar aus der Wantlist, bleibt der Eintrag dort und kommt
		// aus dem Papierkorb zurück (in derselben Transaktion).
		if err := keepWantsForCancelledAdds(ctx, tx, uid); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "Fehler")
			return
		}
	}
	if want != nil && (kind == outboxKindWantNotes || kind == outboxKindWantRating) {
		if err := revertWantValue(ctx, tx, uid, *want, kind, epoch, id, base); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "Fehler")
			return
		}
	}
	if item != nil {
		spec := outboxKinds[kind]
		// Den lokalen Wert nur ändern, wenn es keinen neueren Eintrag gibt (auch keinen erledigten).
		if !newerOutboxEntry(ctx, tx, uid, "item_id", *item, kind, epoch, id) && spec.column != "" {
			revert := base
			var earlier []byte
			if err := tx.QueryRow(ctx, `SELECT value FROM discogs_outbox WHERE user_id = $1 AND item_id::text = $2 AND kind = $3 AND epoch = $4
				AND id < $5 AND (state = 'pending' OR state IN `+outboxRunningStates+`) ORDER BY id DESC LIMIT 1`, uid, *item, kind, epoch, id).Scan(&earlier); err == nil {
				revert = earlier
			}
			if err := setLocalValue(ctx, tx, uid, *item, spec, revert); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "Fehler")
				return
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	resp := map[string]any{"cancelled": true}
	if trashMissing {
		resp["trash_missing"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleOutboxRetry: fehlgeschlagenen Eintrag erneut versuchen.
func (a *App) handleOutboxRetry(w http.ResponseWriter, r *http.Request) {
	uid := getUserID(r)
	id, ok := outboxPathID(r, "entry")
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}
	var item, want *string
	var kind string
	var epoch int64
	if err := a.db.QueryRow(r.Context(), `SELECT o.item_id::text, o.want_id::text, o.kind, o.epoch FROM discogs_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.id = $1 AND o.user_id = $2 AND o.state = 'failed' AND o.epoch = u.discogs_write_epoch`, id, uid).Scan(&item, &want, &kind, &epoch); err != nil {
		writeError(w, http.StatusNotFound, "outbox_not_found", "Eintrag nicht gefunden")
		return
	}
	if (item != nil && newerOutboxEntry(r.Context(), a.db, uid, "item_id", *item, kind, epoch, id)) ||
		(want != nil && newerOutboxEntry(r.Context(), a.db, uid, "want_id", *want, kind, epoch, id)) {
		writeError(w, http.StatusConflict, "outbox_retry_superseded", "Für dieses Feld gibt es eine neuere Änderung. Der alte Eintrag wird nicht erneut gesendet.")
		return
	}
	// Hinzufügen, das schon gesendet wurde: zuerst wieder bei Discogs nachsehen, nie blind erneut senden.
	tag, err := a.db.Exec(r.Context(), `UPDATE discogs_outbox SET state = CASE WHEN kind = 'add' AND known_instances IS NOT NULL THEN 'unclear' ELSE 'pending' END,
		dry_run = NULL, dry_run_at = NULL, verify_checks = 0, next_check_at = NULL, updated_at = NOW()
		WHERE id = $1 AND user_id = $2 AND state = 'failed'`, id, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "outbox_not_found", "Eintrag nicht gefunden")
		return
	}
	a.resumeOutbox(uid)
	writeJSON(w, http.StatusOK, map[string]any{"retry": true})
}

// handleConflictTakeDiscogs: „Wert von Discogs übernehmen“ ist eine neue Änderung.
func (a *App) handleConflictTakeDiscogs(w http.ResponseWriter, r *http.Request) {
	a.resolveConflict(w, r, true)
}

// handleConflictDismiss: Konflikt nur ausblenden.
func (a *App) handleConflictDismiss(w http.ResponseWriter, r *http.Request) {
	a.resolveConflict(w, r, false)
}

func (a *App) resolveConflict(w http.ResponseWriter, r *http.Request, take bool) {
	uid := getUserID(r)
	ctx := r.Context()
	id, ok := outboxPathID(r, "conflict")
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}
	if take && !a.writeModeAllowsQueue() {
		writeErrorErr(w, http.StatusConflict, "discogs_write_off", errDiscogsWriteOff)
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	defer tx.Rollback(ctx)
	var item *string
	var kind, reason string
	var dv []byte
	err = tx.QueryRow(ctx, `SELECT item_id::text, kind, reason, discogs_value FROM discogs_conflicts WHERE id = $1 AND user_id = $2 AND resolved_at IS NULL FOR UPDATE`, id, uid).
		Scan(&item, &kind, &reason, &dv)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "conflict_not_found", "Konflikt nicht gefunden")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if take {
		if reason != conflictBothChanged || item == nil || dv == nil {
			writeError(w, http.StatusConflict, "conflict_no_value", "Für diesen Konflikt gibt es keinen Wert von Discogs.")
			return
		}
		var v any
		_ = json.Unmarshal(dv, &v)
		if _, err := enqueueDiscogsChange(ctx, tx, uid, *item, kind, v); err != nil {
			writeOutboxErr(w, err)
			return
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE discogs_conflicts SET resolved_at = NOW() WHERE id = $1`, id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Fehler")
		return
	}
	a.kickOutbox()
	writeJSON(w, http.StatusOK, map[string]any{"resolved": true})
}
