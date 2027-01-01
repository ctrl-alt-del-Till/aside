import { expect, test, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { rx, tx, txp } from './lang'

// Eigene Felder (nur in aside): Verwaltung mit Vorschlägen, Bereich „Nur in
// aside“ in Detailansicht und Hinzufügen, „Heute“ mit einem Tipp und
// Rückgängig, offenes Fenster und gelöschtes Feld. Bei 375 und 390 px in
// beiden Sprachen.

const db = process.env.E2E_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_test?sslmode=disable'
const nav = (key: Parameters<typeof tx>[0]) => `nav.bottom-nav button[aria-label="${tx(key)}"]`
const me = () => `(SELECT id FROM users WHERE locale = '${test.info().project.name.endsWith('-en') ? 'en' : 'de'}')`

function psql(sql: string): string {
  return execFileSync('psql', [db, '-v', 'ON_ERROR_STOP=1', '-qtA', '-c', sql]).toString().trim()
}

function cleanup() {
  psql(`DELETE FROM collection_items WHERE create_key IS NOT NULL AND custom_values <> '{}'::jsonb;
        UPDATE collection_items SET custom_values = '{}'::jsonb WHERE custom_values <> '{}'::jsonb;
        DELETE FROM custom_fields`)
}

// Felder direkt anlegen (für Detailansicht und Hinzufügen).
function seedFields() {
  psql(`INSERT INTO custom_fields (user_id, name, type, position) VALUES
        (${me()}, 'Notiz-Test', 'text', 1), (${me()}, 'Hülle-Test', 'bool', 2), (${me()}, 'Gewaschen-Test', 'date', 3)`)
}
const fieldID = (name: string) => psql(`SELECT id FROM custom_fields WHERE user_id = ${me()} AND name = '${name}'`)
// Wert über alle Exemplare des Titels (es gibt mehrere; geöffnet wird eines davon).
const valueOf = (title: string, name: string) =>
  psql(`SELECT COALESCE(MAX(custom_values->>'${fieldID(name)}'), '') FROM collection_items WHERE user_id = ${me()} AND title = '${title}'`)

async function expectNoHorizontalScroll(page: Page) {
  const w = await page.evaluate(() => ({ doc: document.documentElement.scrollWidth, width: window.innerWidth }))
  expect(w.doc).toBeLessThanOrEqual(w.width)
}

async function openRecord(page: Page, title: string) {
  await page.locator('.search-box input').fill(title)
  await page.locator('.record-title', { hasText: title }).first().click()
  await expect(page.locator('.modal-panel')).toBeVisible()
}

const browserToday = (page: Page) =>
  page.evaluate(() => {
    const d = new Date()
    const p = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
  })

test.beforeEach(async ({ page }) => {
  cleanup()
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
})
test.afterEach(() => cleanup())

test('Einstellungen: Vorschläge mit einem Tipp, Auswahl mit Option, löschen und wiederherstellen', async ({ page }) => {
  await page.locator(nav('nav.settings')).click()
  const mgr = page.getByTestId('custom-field-manager')
  await expect(mgr).toBeVisible({ timeout: 20_000 })
  const sugg = mgr.getByTestId('custom-suggestions')
  await sugg.getByRole('button', { name: new RegExp(tx('cf.suggest.washed')) }).click()
  await sugg.getByRole('button', { name: new RegExp(tx('cf.suggest.sleeve')) }).click()
  await expect(sugg).toHaveCount(0)
  const rows = mgr.getByTestId('custom-field-row-settings')
  await expect(rows).toHaveCount(2)
  await expect(rows.first()).toContainText(tx('cf.type.date'))
  await expect(rows.last()).toContainText(tx('cf.type.bool'))

  // Auswahlfeld mit Option
  await mgr.getByRole('textbox', { name: tx('cf.newName') }).fill('Waschmittel')
  await mgr.getByRole('combobox', { name: tx('cf.typeLabel'), exact: true }).selectOption('select')
  await mgr.getByRole('button', { name: tx('cf.add') }).click()
  const sel = mgr.locator('[data-testid="custom-field-row-settings"][data-field="Waschmittel"]')
  await sel.getByTestId('custom-field-toggle').click()
  await sel.getByRole('textbox', { name: tx('cf.optionAdd', { name: 'Waschmittel' }) }).fill('Mild')
  await sel.getByRole('button', { name: tx('cf.optionAddShort') }).click()
  await expect(sel.getByTestId('custom-option')).toContainText('Mild')
  await expectNoHorizontalScroll(page)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-eigene-felder.png`, fullPage: false })

  // Löschen mit Rückfrage, dann wiederherstellen
  const wash = mgr.locator(`[data-testid="custom-field-row-settings"][data-field="${tx('cf.suggest.washed')}"]`)
  await wash.getByTestId('custom-field-toggle').click()
  await wash.getByRole('button', { name: tx('cf.delete'), exact: true }).click()
  await expect(wash.getByTestId('custom-delete-confirm')).toHaveText(tx('cf.deleteUnused', { name: tx('cf.suggest.washed') }))
  await wash.getByRole('button', { name: tx('cf.delete'), exact: true }).click()
  await expect(rows).toHaveCount(2)
  const deleted = mgr.getByTestId('custom-deleted')
  await deleted.locator('summary').click()
  await deleted.getByRole('button', { name: tx('cf.restore') }).click()
  await expect(rows).toHaveCount(3)
  // Vorschlag erscheint nicht wieder, solange das Feld existiert
  await expect(mgr.getByTestId('custom-suggestions')).toHaveCount(0)
})

test('Detailansicht: „Nur in aside“, Heute mit einem Tipp und Rückgängig', async ({ page }) => {
  seedFields()
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await openRecord(page, 'Album 13')
  const view = page.locator('.modal-panel').getByTestId('custom-fields-view')
  await expect(view).toContainText(tx('cf.onlyHere'))
  const row = view.locator('[data-testid="custom-field-row"][data-field="Gewaschen-Test"]')
  await expect(row).toContainText(tx('cf.notSet'))
  await row.getByRole('button', { name: tx('cf.todayFor', { name: 'Gewaschen-Test' }) }).click()
  await expect(view.getByTestId('custom-undo')).toContainText(tx('cf.setToday', { name: 'Gewaschen-Test' }))
  await expect(row).not.toContainText(tx('cf.notSet'))
  await expect.poll(() => valueOf('Album 13', 'Gewaschen-Test')).toBe(await browserToday(page))
  await expectNoHorizontalScroll(page)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-nur-in-aside.png` })
  await view.getByRole('button', { name: tx('cf.undo') }).click()
  await expect(row).toContainText(tx('cf.notSet'))
  await expect.poll(() => valueOf('Album 13', 'Gewaschen-Test')).toBe('')
})

test('Bearbeiten: nur geänderte Felder, Änderung im Hintergrund bleibt, gelöschtes Feld verständlich abgelehnt', async ({ page }) => {
  seedFields()
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await openRecord(page, 'Album 14')
  const modal = page.locator('.modal-panel')
  await modal.getByRole('button', { name: tx('common.edit'), exact: true }).click()
  const edit = modal.getByTestId('custom-fields-edit')
  await expect(edit).toContainText(tx('cf.onlyHere'))
  await edit.getByLabel('Notiz-Test').fill('Handwäsche')
  await edit.locator('[data-field="Gewaschen-Test"]').getByRole('button', { name: tx('cf.today') }).click()
  await expectNoHorizontalScroll(page)
  // Im Hintergrund (anderes Gerät) ändert sich ein anderes Feld.
  psql(`UPDATE collection_items SET custom_values = custom_values || jsonb_build_object('${fieldID('Hülle-Test')}', true)
        WHERE user_id = ${me()} AND title = 'Album 14'`)
  await modal.getByRole('button', { name: tx('common.save') }).click()
  await expect(page.getByText(tx('record.saved')).first()).toBeVisible()
  expect(valueOf('Album 14', 'Notiz-Test')).toBe('Handwäsche')
  expect(valueOf('Album 14', 'Hülle-Test')).toBe('true')
  expect(valueOf('Album 14', 'Gewaschen-Test')).toBe(await browserToday(page))

  // Feld wird gelöscht, während das Fenster offen ist: Ablehnung mit Namen,
  // die Eingaben bleiben erhalten.
  await modal.getByRole('button', { name: tx('common.edit'), exact: true }).click()
  psql(`UPDATE custom_fields SET deleted_at = NOW() WHERE user_id = ${me()} AND name = 'Notiz-Test'`)
  await edit.getByLabel('Notiz-Test').fill('Ultraschall')
  await modal.getByRole('button', { name: tx('common.save') }).click()
  await expect(page.getByText(rx('srv.custom_field_deleted', { field: 'Notiz-Test' })).first()).toBeVisible()
  await expect(edit.getByLabel('Notiz-Test')).toHaveValue('Ultraschall')
  expect(valueOf('Album 14', 'Notiz-Test')).toBe('Handwäsche')
})

test('Hinzufügen: eigene Felder mitspeichern, Wantlist-Priorität übersetzt', async ({ page }) => {
  seedFields()
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await page.locator(nav('nav.scanAdd')).click()
  await page.getByRole('button', { name: tx('add.tab.search') }).click()
  await page.getByPlaceholder(tx('add.queryPlaceholder')).fill('#100036')
  await page.getByPlaceholder(tx('add.queryPlaceholder')).press('Enter')
  await page.getByRole('button', { name: /#100036/ }).click()
  const edit = page.getByTestId('custom-fields-edit').first()
  await expect(edit).toBeVisible({ timeout: 20_000 })
  await edit.locator('[data-field="Hülle-Test"]').getByRole('button', { name: tx('common.yes'), exact: true }).click()
  await expectNoHorizontalScroll(page)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-hinzufuegen-eigene-felder.png` })
  await page.getByRole('button', { name: tx('add.addAnother') }).first().click()
  const field = fieldID('Hülle-Test')
  await expect
    .poll(() => psql(`SELECT COUNT(*) FROM collection_items WHERE user_id = ${me()} AND create_key IS NOT NULL AND custom_values->'${field}' = 'true'::jsonb`))
    .toBe('1')

  // Wantlist: Priorität in der gewählten Sprache
  await page.goto('/')
  await page.locator(nav('nav.wantlist')).click()
  await page.getByRole('button', { name: tx('want.add') }).first().click()
  await page.getByRole('button', { name: tx('want.manual') }).click()
  for (const p of ['high', 'normal', 'low'] as const) {
    await expect(page.getByRole('button', { name: tx(`want.prio.${p}`), exact: true }).first()).toBeVisible()
  }
  if (test.info().project.name.endsWith('-de')) await expect(page.getByRole('button', { name: 'High', exact: true })).toHaveCount(0)
  await expectNoHorizontalScroll(page)
})

test('Sicherung: Vorschau nennt verlorene Werte bei älterer Sicherung', async ({ page }) => {
  seedFields()
  psql(`UPDATE collection_items SET custom_values = jsonb_build_object('${fieldID('Hülle-Test')}', true) WHERE user_id = ${me()} AND title = 'Album 13'`)
  const n = Number(psql(`SELECT COUNT(*) FROM collection_items WHERE user_id = ${me()} AND custom_values <> '{}'::jsonb`))
  const backup = await (await page.request.get('/api/collection/export?format=json')).json()
  delete backup.tables.custom_fields
  for (const r of backup.tables.collection_items) delete r.custom_values
  await page.locator(nav('nav.settings')).click()
  const section = page.locator('[data-section="backup"]')
  await section.locator('input[type="file"]').setInputFiles({ name: 'alt.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(backup)) })
  await expect(section.getByTestId('restore-custom-lost')).toHaveText(txp('backup.customLost', n), { timeout: 20_000 })
  await expectNoHorizontalScroll(page)
})
