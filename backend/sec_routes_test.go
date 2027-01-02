package main

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// routeExpect: Zugriffsklasse und ob der Pfad IDs des fremden Kontos A
// enthält (dann muss Konto B einen Fehler bekommen).
type routeExpect struct {
	access routeAccess
	owned  bool
}

// expectedRoutes: jede API-Route mit ihrer Einordnung. Eine neue Route lässt
// TestRouteAccess scheitern, bis sie hier eingetragen ist.
var expectedRoutes = map[string]routeExpect{
	"GET /api/health":                                     {accessPublic, false},
	"GET /api/auth/registration":                          {accessPublic, false},
	"POST /api/auth/register":                             {accessPublic, false},
	"POST /api/auth/login":                                {accessPublic, false},
	"POST /api/auth/logout":                               {accessPublic, false},
	"POST /api/auth/forgot-password":                      {accessPublic, false},
	"POST /api/auth/reset-password":                       {accessPublic, false},
	"GET /api/auth/verify-email":                          {accessPublic, false},
	"POST /api/auth/resend-verification":                  {accessAuth, false},
	"POST /api/auth/request-email-change":                 {accessAuth, false},
	"GET /api/auth/confirm-email-change":                  {accessPublic, false},
	"GET /api/auth/me":                                    {accessAuth, false},
	"PUT /api/auth/profile":                               {accessAuth, false},
	"PUT /api/auth/password":                              {accessAuth, false},
	"DELETE /api/auth/account":                            {accessAuth, false},
	"GET /api/collection":                                 {accessAuth, false},
	"POST /api/collection":                                {accessAuth, false},
	"GET /api/collection/artists":                         {accessAuth, false},
	"PUT /api/collection/artist-sort":                     {accessAuth, false},
	"GET /api/collection/locations":                       {accessAuth, false},
	"POST /api/collection/locations":                      {accessAuth, false},
	"PUT /api/collection/locations/rename":                {accessAuth, false},
	"PUT /api/collection/locations/order":                 {accessAuth, false},
	"DELETE /api/collection/locations":                    {accessAuth, false},
	"POST /api/collection/{id}/custom-values":             {accessAuth, true},
	"POST /api/collection/custom-values/undo":             {accessAuth, false},
	"GET /api/custom-fields":                              {accessAuth, false},
	"POST /api/custom-fields":                             {accessAuth, false},
	"PUT /api/custom-fields/order":                        {accessAuth, false},
	"PUT /api/custom-fields/{id}":                         {accessAuth, true},
	"DELETE /api/custom-fields/{id}":                      {accessAuth, true},
	"POST /api/custom-fields/{id}/restore":                {accessAuth, true},
	"POST /api/custom-fields/{id}/purge":                  {accessAuth, true},
	"DELETE /api/custom-fields/{id}/options/{optionId}":   {accessAuth, true},
	"POST /api/collection/bulk-update":                    {accessAuth, false},
	"POST /api/collection/auto-detect-surnames":           {accessAuth, false},
	"GET /api/collection/auto-detect-surnames-status":     {accessAuth, false},
	"GET /api/collection/export":                          {accessAuth, false},
	"GET /api/collection/{id}":                            {accessAuth, true},
	"PUT /api/collection/{id}":                            {accessAuth, true},
	"DELETE /api/collection/{id}":                         {accessAuth, true},
	"POST /api/collection/{id}/refresh-value":             {accessAuth, true},
	"POST /api/collection/{id}/relink":                    {accessAuth, true},
	"POST /api/collection/{id}/spin":                      {accessAuth, true},
	"GET /api/collection/{id}/photos":                     {accessAuth, true},
	"POST /api/collection/{id}/photos":                    {accessAuth, true},
	"GET /api/photos":                                     {accessAuth, false},
	"GET /api/photos/{photoId}":                           {accessAuth, true},
	"PUT /api/photos/{photoId}":                           {accessAuth, true},
	"DELETE /api/photos/{photoId}":                        {accessAuth, true},
	"GET /api/image-proxy":                                {accessAuth, false},
	"GET /api/stats":                                      {accessAuth, false},
	"GET /api/backup/status":                              {accessAuth, false},
	"GET /api/backup/files":                               {accessAuth, false},
	"GET /api/backup/files/{name}":                        {accessAuth, true},
	"DELETE /api/backup/files/{name}":                     {accessAuth, true},
	"POST /api/backup/restore/preview":                    {accessAuth, false},
	"POST /api/backup/restore":                            {accessAuth, false},
	"GET /api/wantlist":                                   {accessAuth, false},
	"POST /api/wantlist":                                  {accessAuth, false},
	"PUT /api/wantlist/{id}":                              {accessAuth, true},
	"DELETE /api/wantlist/{id}":                           {accessAuth, true},
	"POST /api/wantlist/{id}/refresh-value":               {accessAuth, true},
	"POST /api/wantlist/{id}/move-to-vault":               {accessAuth, true},
	"POST /api/wantlist/{id}/discogs-add":                 {accessAuth, true},
	"GET /api/playlists":                                  {accessAuth, false},
	"POST /api/playlists":                                 {accessAuth, false},
	"PUT /api/playlists/{id}":                             {accessAuth, true},
	"DELETE /api/playlists/{id}":                          {accessAuth, true},
	"POST /api/playlists/{id}/items/{itemId}":             {accessAuth, true},
	"DELETE /api/playlists/{id}/items/{itemId}":           {accessAuth, true},
	"POST /api/discogs/disconnect":                        {accessAuth, false},
	"GET /api/discogs/sync/status":                        {accessAuth, false},
	"PUT /api/collection/{id}/discogs":                    {accessAuth, true},
	"GET /api/discogs/outbox":                             {accessAuth, false},
	"GET /api/discogs/outbox/items":                       {accessAuth, false},
	"POST /api/discogs/outbox/confirm":                    {accessAuth, false},
	"POST /api/discogs/outbox/{entry}/cancel":             {accessAuth, true},
	"POST /api/discogs/outbox/{entry}/retry":              {accessAuth, true},
	"POST /api/discogs/outbox/{entry}/adopt":              {accessAuth, true},
	"POST /api/discogs/outbox/release-removals":           {accessAuth, false},
	"POST /api/collection/{id}/discogs-add":               {accessAuth, true},
	"POST /api/discogs/conflicts/{conflict}/take-discogs": {accessAuth, true},
	"POST /api/discogs/conflicts/{conflict}/dismiss":      {accessAuth, true},
	"GET /api/discogs/sync/plan":                          {accessAuth, false},
	"POST /api/discogs/sync/preview":                      {accessAuth, false},
	"POST /api/discogs/sync/apply":                        {accessAuth, false},
	"POST /api/discogs/sync/run":                          {accessAuth, false},
	"POST /api/discogs/sync/decisions":                    {accessAuth, false},
	"PUT /api/discogs/field-map":                          {accessAuth, false},
	"GET /api/trash":                                      {accessAuth, false},
	"GET /api/discogs/releases/{id}":                      {accessAuth, true},
	"GET /api/discogs/details/status":                     {accessAuth, false},
	"PUT /api/discogs/details/pause":                      {accessAdmin, false},
	"PUT /api/collection/{id}/discogs-status":             {accessAuth, true},
	"POST /api/trash/{id}/restore":                        {accessAuth, true},
	"GET /api/lookup/search":                              {accessAuth, false},
	"GET /api/lookup/discogs/{id}":                        {accessAuth, false},
	"GET /api/lookup/musicbrainz/{mbid}":                  {accessAuth, false},
	"GET /api/admin/users":                                {accessAdmin, false},
	"POST /api/admin/users/{id}/reset-password":           {accessAdmin, false},
	"POST /api/admin/users/{id}/disconnect-discogs":       {accessAdmin, false},
	"PUT /api/admin/users/{id}/role":                      {accessAdmin, false},
	"DELETE /api/admin/users/{id}":                        {accessAdmin, false},
}

var regexpBraces = regexp.MustCompile(`\{[^}]+\}`)

// TestRouteAccess fragt jede Route ohne Anmeldung und mit fremdem Konto ab.
func TestRouteAccess(t *testing.T) {
	app, h, routes := netApp(t)
	ctx := context.Background()
	a := seedUser(t, app.db, 1, app.cfg.UploadsDir)
	b := seedUser(t, app.db, 2, app.cfg.UploadsDir)
	_, _ = app.db.Exec(ctx, `UPDATE users SET is_admin = FALSE WHERE id = $1`, b.uid)

	// Erkennungsmerkmal in allen Daten von A.
	const marker = "GEHEIM-A-7731"
	_, _ = app.db.Exec(ctx, `UPDATE collection_items SET title = $2 || id::text, discogs_release_id = 777001 WHERE user_id = $1`, a.uid, marker)
	_, _ = app.db.Exec(ctx, `UPDATE wantlist_items SET title = $2 WHERE user_id = $1`, a.uid, marker)
	_, _ = app.db.Exec(ctx, `UPDATE playlists SET name = $2 WHERE user_id = $1`, a.uid, marker)
	_, _ = app.db.Exec(ctx, `UPDATE item_photos SET caption = $2 WHERE user_id = $1`, a.uid, marker)
	_, _ = app.db.Exec(ctx, `UPDATE users SET username = $2, email = 'geheim-a@example.invalid' WHERE id = $1`, a.uid, marker)
	tx, _ := app.db.Begin(ctx)
	if err := trashCollectionItem(ctx, tx, a.uid, a.itemIDs[2], newMsg("reason_manual", "test")); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit(ctx)
	backupName, err := app.writePreRestoreBackup(ctx, a.uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	backupName = backupName[strings.LastIndex(backupName, "/")+1:]
	// Warteschlange und Konflikt von A
	var entryID, conflictID string
	if err := app.db.QueryRow(ctx, `INSERT INTO discogs_outbox (user_id, item_id, kind, instance_id, release_id, label, value, base, state, epoch)
		VALUES ($1, $2, 'rating', 1, 777001, $3, '4', '0', 'failed', 1) RETURNING id::text`, a.uid, a.itemIDs[0], marker).Scan(&entryID); err != nil {
		t.Fatal(err)
	}
	if err := app.db.QueryRow(ctx, `INSERT INTO discogs_conflicts (user_id, item_id, kind, label, reason, local_value, discogs_value)
		VALUES ($1, $2, 'rating', $3, 'both_changed', '4', '3') RETURNING id::text`, a.uid, a.itemIDs[0], marker).Scan(&conflictID); err != nil {
		t.Fatal(err)
	}

	one := func(q string) string {
		var s string
		if err := app.db.QueryRow(ctx, q, a.uid).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	ids := map[string]string{
		"collection": a.itemIDs[0],
		"wantlist":   one(`SELECT id::text FROM wantlist_items WHERE user_id = $1 LIMIT 1`),
		"playlists":  one(`SELECT id::text FROM playlists WHERE user_id = $1 LIMIT 1`),
		"photos":     one(`SELECT id::text FROM item_photos WHERE user_id = $1 LIMIT 1`),
		"trash":      one(`SELECT id::text FROM trash_items WHERE user_id = $1 LIMIT 1`),
		"backup":     backupName,
		"releases":   "777001",
		"admin":      a.uid,
		// gelöschtes eigenes Feld von A (seedUser)
		"custom-fields": a.customFieldID,
	}
	before := snapshot(t, app.db, a.uid)

	fill := func(pattern string) (string, string) {
		method, path, _ := strings.Cut(pattern, " ")
		section := strings.Split(strings.TrimPrefix(path, "/api/"), "/")[0]
		if section == "discogs" && strings.Contains(path, "/releases/") {
			section = "releases"
		}
		r := strings.NewReplacer(
			"{itemId}", ids["collection"],
			"{photoId}", ids["photos"],
			"{name}", ids["backup"],
			"{mbid}", "00000000-0000-0000-0000-000000000000",
			"{entry}", entryID,
			"{conflict}", conflictID,
			"{optionId}", a.customOptionID,
		)
		path = r.Replace(path)
		if strings.Contains(path, "{id}") {
			id := ids[section]
			if section == "lookup" {
				id = "1"
			}
			path = strings.Replace(path, "{id}", id, 1)
		}
		return method, path
	}

	seen := map[string]bool{}
	for _, rt := range routes {
		seen[rt.Pattern] = true
		exp, ok := expectedRoutes[rt.Pattern]
		if !ok {
			t.Errorf("neue Route nicht eingeordnet: %s (%s)", rt.Pattern, rt.Access)
			continue
		}
		if exp.access != rt.Access {
			t.Errorf("%s: Zugriff %s, erwartet %s", rt.Pattern, rt.Access, exp.access)
		}
		method, path := fill(rt.Pattern)
		body := ""
		if isUnsafeMethod(method) {
			body = "{}"
		}

		// Ohne Anmeldung
		rec := doReq(h, method, path, body, reqOpts{way: wayLAN})
		if rt.Access != accessPublic && rec.Code != http.StatusUnauthorized {
			t.Errorf("%s ohne Anmeldung: %d, erwartet 401", rt.Pattern, rec.Code)
		}
		if strings.Contains(rec.Body.String(), marker) {
			t.Errorf("%s ohne Anmeldung liefert Daten von A", rt.Pattern)
		}

		// Mit fremdem Konto B (jedes Mal eine frische Sitzung)
		tok, err := app.createSession(ctx, b.uid)
		if err != nil {
			t.Fatal(err)
		}
		c := &http.Cookie{Name: authCookieName, Value: tok}
		rec = doReq(h, method, path, body, reqOpts{way: wayLAN, cookie: c})
		switch {
		case rt.Access == accessAdmin && rec.Code != http.StatusForbidden:
			t.Errorf("%s mit fremdem Konto ohne Admin: %d, erwartet 403", rt.Pattern, rec.Code)
		case exp.owned && (rec.Code < 400 || rec.Code >= 500):
			t.Errorf("%s mit fremdem Konto auf Daten von A: %d, erwartet 4xx (%s)", rt.Pattern, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), marker) {
			t.Errorf("%s mit fremdem Konto liefert Daten von A", rt.Pattern)
		}

		// Ungültige IDs: 4xx, nie 500.
		if strings.Contains(rt.Pattern, "{") {
			bad := regexpBraces.ReplaceAllString(strings.SplitN(rt.Pattern, " ", 2)[1], "kein-gueltiger-wert")
			tok, _ := app.createSession(ctx, b.uid)
			rec = doReq(h, method, bad, body, reqOpts{way: wayLAN, cookie: &http.Cookie{Name: authCookieName, Value: tok}})
			if rt.Access != accessAdmin && (rec.Code < 400 || rec.Code >= 500) {
				t.Errorf("%s mit ungültiger ID: %d, erwartet 4xx (%s)", rt.Pattern, rec.Code, rec.Body.String())
			}
		}
	}
	for p := range expectedRoutes {
		if !seen[p] {
			t.Errorf("eingeordnete Route gibt es nicht mehr: %s", p)
		}
	}
	compareSnapshots(t, "Daten von A nach allen Anfragen", before, snapshot(t, app.db, a.uid))
}
