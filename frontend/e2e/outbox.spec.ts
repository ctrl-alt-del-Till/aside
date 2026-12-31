import { expect, test, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { tx } from './lang'

// Probelauf (DISCOGS_WRITE_MODE=dry-run, zweiter Server): Bewertung und Ordner
// ändern, Warteschlange zeigt die Anfrage, nichts wird gesendet, Verwerfen
// setzt den Wert zurück. Bei 390 px in beiden Sprachen.

const dbDry = process.env.E2E_DRY_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_dry_test?sslmode=disable'
const nav = (key: Parameters<typeof tx>[0]) => `nav.bottom-nav button[aria-label="${tx(key)}"]`
const TITLE = 'Album 15'

function psql(sql: string): string {
  return execFileSync('psql', [dbDry, '-v', 'ON_ERROR_STOP=1', '-qtA', '-c', sql]).toString().trim()
}

function cleanup() {
  psql(`UPDATE discogs_outbox SET state = 'cancelled' WHERE state IN ('pending','unclear','failed');
        UPDATE collection_items SET discogs_rating = 0, discogs_folder_id = 1, media_condition = 'VG+', notes = '', is_signed = FALSE
        WHERE discogs_instance_id IS NOT NULL`)
}

async function expectNoHorizontalScroll(page: Page) {
  const w = await page.evaluate(() => ({ doc: document.documentElement.scrollWidth, width: window.innerWidth }))
  expect(w.doc).toBeLessThanOrEqual(w.width)
}

async function openRecord(page: Page) {
  await page.goto('/')
  await page.locator('.search-box input').fill(TITLE)
  await page.locator('.record-title', { hasText: TITLE }).first().click()
  await expect(page.locator('.modal-panel')).toBeVisible()
}

test.beforeEach(() => cleanup())
test.afterEach(() => cleanup())

test('Probelauf: Bewertung und Ordner einreihen, Anfrage zeigen, nichts senden, verwerfen', async ({ page }) => {
  await openRecord(page)
  const modal = page.locator('.modal-panel')
  await expect(modal.getByText(tx('record.discogsEditable'))).toBeVisible()
  await modal.getByRole('button', { name: tx('record.ratingStar', { n: 4 }) }).click()
  await expect(page.getByText(tx('record.discogsQueuedDry')).first()).toBeVisible()
  await expect(modal.locator('.write-pill')).toContainText(tx('record.writeState.pending'))
  await expect(modal.locator('.rating-star[aria-pressed="true"]')).toHaveCount(4)
  await modal.getByRole('combobox').filter({ hasText: 'Uncategorized' }).selectOption({ label: 'Regal' })
  await expect(page.getByText(tx('record.discogsQueuedDry')).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-discogs-werte.png` })

  // Einstellungen: zwei wartende Einträge mit Probelauf
  await page.keyboard.press('Escape')
  await page.goto('/')
  await page.locator(nav('nav.settings')).click()
  const section = page.getByTestId('outbox-section')
  await expect(section).toContainText(tx('outbox.mode.dry-run'))
  const entries = section.getByTestId('outbox-entry')
  await expect(entries).toHaveCount(2)
  // Der Hintergrundprozess liest bei Discogs nach; die Ansicht aktualisiert sich alle 10 Sekunden.
  await expect(entries.filter({ hasText: tx('outbox.dry.send') })).toHaveCount(2, { timeout: 30_000 })
  const rating = entries.filter({ hasText: tx('outbox.kind.rating') })
  await rating.getByText(tx('outbox.request')).click()
  await expect(rating.locator('code')).toContainText('"rating":4')
  await expect(rating.locator('code')).toContainText('/collection/folders/1/releases/')
  await expectNoHorizontalScroll(page)
  await section.scrollIntoViewIfNeeded()
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-warteschlange.png` })

  // Nichts gesendet, kein Fehlversuch
  expect(psql(`SELECT COUNT(*) FROM discogs_outbox WHERE state = 'pending' AND attempts = 0 AND sent_at IS NULL AND dry_run IS NOT NULL
               AND user_id = (SELECT id FROM users WHERE locale = '${test.info().project.name.endsWith('-en') ? 'en' : 'de'}')`)).toBe('2')

  // Verwerfen: Bewertung geht auf den Stand von Discogs zurück
  page.once('dialog', (d) => void d.accept())
  await rating.getByRole('button', { name: tx('outbox.cancel') }).click()
  await expect(page.getByText(tx('outbox.cancelled')).first()).toBeVisible()
  await expect(entries).toHaveCount(1)
  await openRecord(page)
  await expect(page.locator('.modal-panel .rating-star[aria-pressed="true"]')).toHaveCount(0)
  await expect(page.locator('.modal-panel .write-pill')).toBeVisible() // Ordner wartet noch
})

test('Probelauf: Zustand und Notizen in der Detailansicht ändern, Anfrage an das Discogs-Feld zeigen', async ({ page }) => {
  await openRecord(page)
  const modal = page.locator('.modal-panel')
  await modal.getByRole('button', { name: tx('common.edit') }).click()
  await expect(modal.getByText(tx('record.toDiscogsDry')).first()).toBeVisible()
  const media = modal.locator('.field').filter({ hasText: tx('field.media_condition') })
  await media.getByRole('button', { name: 'VG', exact: true }).click()
  await modal.getByPlaceholder(tx('record.notesPlaceholder')).fill('Neue Notiz\nzweite Zeile')
  await expectNoHorizontalScroll(page)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-zustand-notizen.png` })
  await modal.getByRole('button', { name: tx('common.save') }).click()
  await expect(modal.locator('.write-pill')).toContainText(tx('record.writeState.pending'))
  await expect(modal.getByText(tx('sync.cond.media', { v: 'VG' })).first()).toBeVisible()

  await page.keyboard.press('Escape')
  await page.goto('/')
  await page.locator(nav('nav.settings')).click()
  const section = page.getByTestId('outbox-section')
  const entries = section.getByTestId('outbox-entry')
  await expect(entries).toHaveCount(2)
  await expect(entries.filter({ hasText: tx('outbox.dry.send') })).toHaveCount(2, { timeout: 30_000 })
  const mediaEntry = entries.filter({ hasText: tx('outbox.kind.media') })
  await mediaEntry.getByText(tx('outbox.request')).click()
  await expect(mediaEntry.locator('code')).toContainText('/fields/1')
  await expect(mediaEntry.locator('code')).toContainText('"value":"Very Good (VG)"')
  const notesEntry = entries.filter({ hasText: tx('outbox.kind.notes') })
  await notesEntry.getByText(tx('outbox.request')).click()
  await expect(notesEntry.locator('code')).toContainText('/fields/3')
  await expectNoHorizontalScroll(page)
  await section.scrollIntoViewIfNeeded()
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-warteschlange-felder.png` })
  expect(psql(`SELECT COUNT(*) FROM discogs_outbox WHERE state = 'pending' AND attempts = 0 AND sent_at IS NULL AND kind IN ('media','notes')
               AND user_id = (SELECT id FROM users WHERE locale = '${test.info().project.name.endsWith('-en') ? 'en' : 'de'}')`)).toBe('2')
})

// Hintergrund: der Abgleich ändert das Exemplar, während das Bearbeitungsfenster offen ist.
const me = () => `(SELECT id FROM users WHERE locale = '${test.info().project.name.endsWith('-en') ? 'en' : 'de'}')`
function changeInBackground(sql: string) {
  psql(`UPDATE collection_items SET ${sql}, updated_at = NOW() WHERE user_id = ${me()} AND title = '${TITLE}' AND discogs_instance_id IS NOT NULL`)
}
function item(col: string, id?: string): string {
  const which = id ? `id = '${id}'` : `title = '${TITLE}' AND discogs_instance_id IS NOT NULL`
  return psql(`SELECT ${col} FROM collection_items WHERE user_id = ${me()} AND ${which} ORDER BY id LIMIT 1`)
}
// ID des gespeicherten Exemplars („Album 15“ gibt es mehrfach)
function savedID(page: Page): Promise<string> {
  return page
    .waitForRequest((r) => r.method() === 'PUT' && /\/api\/collection\/[0-9a-f-]+$/.test(r.url()))
    .then((r) => r.url().split('/').pop() || '')
}

test('Offenes Fenster: Änderung im Hintergrund wird nicht mit alten Werten überschrieben', async ({ page }) => {
  await openRecord(page)
  const modal = page.locator('.modal-panel')
  await modal.getByRole('button', { name: tx('common.edit') }).click()
  changeInBackground(`notes = 'neu und wichtig', media_condition = 'G'`)
  // Nur ein Feld ohne Bezug zu Discogs ändern
  await modal.getByText(tx('record.signedByArtist')).click()
  const saved = savedID(page)
  await modal.getByRole('button', { name: tx('common.save') }).click()
  const id = await saved
  await expect.poll(() => item(`is_signed::text || '|' || media_condition || '|' || notes`, id)).toBe('true|G|neu und wichtig')
  expect(psql(`SELECT COUNT(*) FROM discogs_outbox WHERE state = 'pending' AND user_id = ${me()}`)).toBe('0')
})

test('Offenes Fenster: Notiz geändert, inzwischen auch im Hintergrund – beide Werte zeigen, wählen lassen', async ({ page }) => {
  await openRecord(page)
  const modal = page.locator('.modal-panel')
  await modal.getByRole('button', { name: tx('common.edit') }).click()
  const notes = modal.getByPlaceholder(tx('record.notesPlaceholder'))
  await notes.fill('meine Notiz')
  changeInBackground(`notes = 'neu und wichtig'`)
  const saved = savedID(page)
  await modal.getByRole('button', { name: tx('common.save') }).click()
  const id = await saved
  const conflict = page.getByTestId('field-conflict-notes')
  await expect(conflict).toContainText(tx('record.conflict.mine', { v: 'meine Notiz' }))
  await expect(conflict).toContainText(tx('record.conflict.current', { v: 'neu und wichtig' }))
  await expect(notes).toHaveValue('meine Notiz') // eingegebener Text bleibt
  expect(item('notes', id)).toBe('neu und wichtig')
  expect(psql(`SELECT COUNT(*) FROM discogs_outbox WHERE state = 'pending' AND user_id = ${me()}`)).toBe('0')
  await expectNoHorizontalScroll(page)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-bearbeiten-konflikt.png` })

  await conflict.getByRole('button', { name: tx('record.conflict.keepMine') }).click()
  await expect(page.getByTestId('field-conflict')).toHaveCount(0)
  await modal.getByRole('button', { name: tx('common.save') }).click()
  await expect.poll(() => item('notes', id)).toBe('meine Notiz')
  expect(psql(`SELECT kind || '|' || (value #>> '{}') || '|' || (base #>> '{}') FROM discogs_outbox WHERE state = 'pending' AND user_id = ${me()}`)).toBe(
    'notes|meine Notiz|neu und wichtig',
  )
})

test('Hülle mit Wert, den die App nicht kennt („Generic“), wird angezeigt', async ({ page }) => {
  const before = item(`sleeve_condition || '|' || COALESCE(discogs_fields->>'2', '')`)
  changeInBackground(`sleeve_condition = '', discogs_fields = COALESCE(discogs_fields, '{}'::jsonb) || '{"2": "Generic"}'`)
  try {
    await openRecord(page)
    const modal = page.locator('.modal-panel')
    await expect(modal.getByText(tx('sync.cond.sleeve', { v: 'Generic' })).first()).toBeVisible()
    await modal.getByRole('button', { name: tx('common.edit') }).click()
    await expect(page.getByTestId('raw-sleeve')).toContainText(tx('record.discogsRaw', { v: 'Generic' }))
  } finally {
    const [sleeve, raw] = before.split('|')
    changeInBackground(`sleeve_condition = '${sleeve}', discogs_fields = ${raw ? `COALESCE(discogs_fields, '{}'::jsonb) || jsonb_build_object('2', '${raw}')` : `discogs_fields - '2'`}`)
  }
})

test('Hinzufügen im Probelauf: Hinweis, doppeltes Antippen ergibt ein Exemplar, Anfrage zum Hinzufügen', async ({ page }) => {
  const count = () => psql(`SELECT COUNT(*) FROM collection_items WHERE user_id = ${me()} AND discogs_release_id = 100010`)
  const before = Number(count())
  try {
    await page.goto('/')
    await page.locator(nav('nav.scanAdd')).click()
    await page.getByRole('button', { name: tx('add.tab.search') }).click()
    await page.getByPlaceholder(tx('add.queryPlaceholder')).fill('#100010')
    await page.getByPlaceholder(tx('add.queryPlaceholder')).press('Enter')
    await page.getByRole('button', { name: /#100010/ }).click()
    await expect(page.getByTestId('add-to-discogs-notice').first()).toHaveText(tx('dup.willAddDry'), { timeout: 20_000 })
    await expectNoHorizontalScroll(page)
    await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-hinzufuegen-discogs.png` })
    // Kein vorausgewählter Zustand
    await expect(page.locator('button.pill.active', { hasText: /^(M|NM|VG\+|VG|G\+|G|F|P)$/ })).toHaveCount(0)
    await page.getByRole('button', { name: tx('add.addAnother') }).first().dblclick()
    await expect.poll(() => count()).toBe(String(before + 1))
    expect(psql(`SELECT media_condition || '/' || sleeve_condition FROM collection_items WHERE user_id = ${me()} AND create_key IS NOT NULL`)).toBe('/')
    await page.waitForTimeout(1000)
    expect(count()).toBe(String(before + 1))
    expect(psql(`SELECT COUNT(*) FROM discogs_outbox WHERE kind = 'add' AND state = 'pending' AND user_id = ${me()}`)).toBe('1')
    await expect
      .poll(() => psql(`SELECT COALESCE(dry_run->>'path', '') FROM discogs_outbox WHERE kind = 'add' AND user_id = ${me()}`), { timeout: 30_000 })
      .toMatch(/\/collection\/folders\/1\/releases\/100010$/)
  } finally {
    psql(`DELETE FROM discogs_outbox WHERE kind = 'add' AND user_id = ${me()};
          DELETE FROM collection_items WHERE user_id = ${me()} AND create_key IS NOT NULL`)
  }
})

test('Hier und bei Discogs löschen im Probelauf: Rückfrage, Papierkorb, Anfrage zum Löschen', async ({ page, baseURL }) => {
  const title = 'Album 19' // von keinem anderen Test genutzt
  try {
    await page.goto('/')
    await page.locator('.search-box input').fill(title)
    await page.locator('.record-title', { hasText: new RegExp(`^${title}$`) }).first().click()
    const modal = page.locator('.modal-panel')
    await expect(modal).toBeVisible()
    await expect(modal.getByText(tx('record.linkedNoDelete'))).toHaveCount(0)
    let question = ''
    page.once('dialog', (d) => {
      question = d.message()
      void d.accept()
    })
    await modal.getByRole('button', { name: tx('record.deleteHereAndDiscogs') }).click()
    await expect(page.getByText(tx('record.trashedDiscogs')).first()).toBeVisible()
    expect(question).toContain(title)
    expect(psql(`SELECT COUNT(*) FROM trash_items WHERE user_id = ${me()} AND label LIKE '%${title}'`)).toBe('1')
    await page.locator(nav('nav.settings')).click()
    const entry = page.getByTestId('outbox-entry').filter({ hasText: tx('outbox.kind.remove') })
    await expect(entry).toHaveCount(1)
    await expect(entry.filter({ hasText: tx('outbox.dry.send') })).toHaveCount(1, { timeout: 30_000 })
    await entry.getByText(tx('outbox.request')).click()
    await expect(entry.locator('code')).toContainText('DELETE /users/')
    await expect(entry.locator('code')).toContainText('/instances/')
    await expectNoHorizontalScroll(page)
    await entry.scrollIntoViewIfNeeded()
    await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-loeschen-discogs.png` })
  } finally {
    // Aus dem Papierkorb zurückholen: Eintrag wird verworfen, Exemplar bleibt verknüpft.
    const tid = psql(`SELECT id FROM trash_items WHERE user_id = ${me()} AND label LIKE '%${title}' LIMIT 1`)
    if (tid) {
      const res = await page.request.post(`/api/trash/${tid}/restore`, { headers: { Origin: baseURL || '' } })
      expect(res.status()).toBe(200)
      expect(psql(`SELECT state FROM discogs_outbox WHERE kind = 'remove' AND user_id = ${me()}`)).toBe('cancelled')
      expect(psql(`SELECT COUNT(discogs_instance_id) FROM collection_items WHERE user_id = ${me()} AND title = '${title}'`)).toBe('3')
    }
  }
})

test('Wantlist im Probelauf: Notiz für Discogs ändern, entfernen mit Rückfrage, Anfragen zeigen', async ({ page, baseURL }) => {
  const title = psql(`SELECT title FROM wantlist_items WHERE user_id = ${me()} AND discogs_synced_at IS NOT NULL ORDER BY title LIMIT 1`)
  expect(title).not.toBe('')
  try {
    await page.goto('/')
    await page.locator(nav('nav.wantlist')).click()
    const card = page.locator('.card').filter({ hasText: title }).first()
    await expect(card).toBeVisible({ timeout: 20_000 })
    await card.getByRole('button', { name: tx('common.edit') }).click()
    const fields = page.getByTestId('want-discogs-fields')
    await expect(fields).toContainText(tx('want.discogsEditableDry'))
    await fields.locator('textarea').fill('Nur mit Innenhülle')
    await expectNoHorizontalScroll(page)
    await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-wantlist-bearbeiten.png` })
    await page.locator('.modal-panel').getByRole('button', { name: tx('common.save') }).click()
    await expect(page.getByText(tx('want.updated')).first()).toBeVisible()
    await expect(card.locator('.write-pill')).toBeVisible()
    // Der Hintergrundprozess zeigt die Anfrage: POST mit JSON-Body notes.
    await expect
      .poll(() => psql(`SELECT COALESCE(dry_run->>'method' || ' ' || (dry_run->'body'->>'notes'), '') FROM discogs_outbox WHERE kind = 'want_notes' AND user_id = ${me()} ORDER BY id DESC LIMIT 1`), { timeout: 30_000 })
      .toBe('POST Nur mit Innenhülle')

    // Hier und bei Discogs löschen: Rückfrage nennt den Titel.
    let question = ''
    page.once('dialog', (d) => {
      question = d.message()
      void d.accept()
    })
    await card.getByRole('button', { name: tx('common.delete') }).click()
    await expect(page.getByText(tx('want.removedDiscogs')).first()).toBeVisible()
    expect(question).toContain(title)

    await page.locator(nav('nav.settings')).click()
    const notesEntry = page.getByTestId('outbox-entry').filter({ hasText: tx('outbox.kind.want_notes') })
    const removeEntry = page.getByTestId('outbox-entry').filter({ hasText: tx('outbox.kind.want_remove') })
    await expect(removeEntry).toHaveCount(1)
    await expect(removeEntry.filter({ hasText: tx('outbox.dry.send') })).toHaveCount(1, { timeout: 30_000 })
    await removeEntry.getByText(tx('outbox.request')).click()
    await expect(removeEntry.locator('code')).toContainText('DELETE /users/')
    await expect(removeEntry.locator('code')).toContainText('/wants/')
    // Die Notiz wurde durch das Entfernen verworfen.
    await expect(notesEntry).toHaveCount(0)
    expect(psql(`SELECT state FROM discogs_outbox WHERE kind = 'want_notes' AND user_id = ${me()} ORDER BY id DESC LIMIT 1`)).toBe('cancelled')
    await expectNoHorizontalScroll(page)
  } finally {
    const tid = psql(`SELECT id FROM trash_items WHERE user_id = ${me()} AND kind = 'wantlist_item' AND label LIKE '%${title}' LIMIT 1`)
    if (tid) {
      const res = await page.request.post(`/api/trash/${tid}/restore`, { headers: { Origin: baseURL || '' } })
      expect(res.status()).toBe(200)
    }
    psql(`UPDATE wantlist_items SET discogs_notes = '' WHERE user_id = ${me()}`)
  }
})
