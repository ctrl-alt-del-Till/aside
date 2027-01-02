import { expect, test, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { escapeRe, rx, tx, txp } from './lang'
import { expectNoHorizontalScroll } from './width'

// Eigene Felder, Teil 2: Filter mit gleichen Trefferzahlen in Sammlung, Filter
// und Smart-Playlist, Hinweis bei fehlendem Feld, Mehrfachbearbeitung mit
// Rückfrage und Rückgängig, Sortierung, Suche, „Nur in aside“ beim Kauf in der
// Plattenkiste, eingeklappte Zeilen in den Einstellungen. Bei 375 und 390 px in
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
        DELETE FROM playlists WHERE name LIKE 'Test-%';
        DELETE FROM custom_fields`)
}

function seedFields() {
  psql(`INSERT INTO custom_fields (user_id, name, type, position, options) VALUES
        (${me()}, 'Gewaschen-Test', 'date', 1, '[]'),
        (${me()}, 'Hülle-Test', 'bool', 2, '[]'),
        (${me()}, 'Zahl-Test', 'number', 3, '[]'),
        (${me()}, 'Herkunft-Test', 'text', 4, '[]')`)
}
const fieldID = (name: string) => psql(`SELECT id FROM custom_fields WHERE user_id = ${me()} AND name = '${name}'`)
const setValue = (title: string, name: string, json: string) =>
  psql(`UPDATE collection_items SET custom_values = custom_values || jsonb_build_object('${fieldID(name)}', '${json}'::jsonb)
        WHERE user_id = ${me()} AND title = '${title}'`)
const countWhere = (cond: string) => Number(psql(`SELECT COUNT(*) FROM collection_items WHERE user_id = ${me()} AND ${cond}`))
const valuesOf = (title: string, name: string) =>
  psql(`SELECT string_agg(COALESCE(custom_values->>'${fieldID(name)}', '-'), ',' ORDER BY id) FROM collection_items WHERE user_id = ${me()} AND title = '${title}'`)

// Kauf und Übernehmen legen Platten an und verbrauchen Wantlist-Einträge.
// Danach den Ausgangsstand wiederherstellen, damit die übrigen Tests ihre
// Zahlen vorfinden.
function snapshot() {
  return {
    since: psql(`SELECT now()`),
    wants: psql(`SELECT COALESCE(json_agg(w), '[]') FROM wantlist_items w WHERE user_id = ${me()}`),
  }
}
function restore(s: { since: string; wants: string }) {
  psql(`DELETE FROM collection_items WHERE user_id = ${me()} AND created_at >= '${s.since}';
        DELETE FROM trash_items WHERE user_id = ${me()} AND created_at >= '${s.since}';
        DELETE FROM wantlist_items WHERE user_id = ${me()};
        INSERT INTO wantlist_items SELECT * FROM json_populate_recordset(NULL::wantlist_items, $json$${s.wants}$json$)`)
}


const browserToday = (page: Page) =>
  page.evaluate(() => {
    const d = new Date()
    const p = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
  })

const shot = (page: Page, name: string) => page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-${name}.png` })

// Angezeigte Zahl der Exemplare in der Sammlung („x Alben, y Exemplare“)
const itemsCount = (page: Page, n: number) =>
  expect(page.locator('strong', { hasText: new RegExp(`(^|[^0-9])${escapeRe(txp('collection.items', n))}`) }).first()).toBeVisible()

async function openCustomFilter(page: Page, field: string) {
  await page.getByRole('button', { name: tx('filters.title'), exact: true }).click()
  const sec = page.getByTestId('custom-filters')
  if (!(await sec.evaluate((el) => (el as HTMLDetailsElement).open))) await sec.locator('summary').click()
  const row = sec.locator(`[data-testid="custom-filter-row"][data-field="${field}"]`)
  await row.getByRole('button', { expanded: false }).click()
  return row
}

test.beforeEach(async ({ page }) => {
  cleanup()
  seedFields()
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
})
const afterThis: Array<() => void> = []
test.afterEach(() => {
  while (afterThis.length > 0) afterThis.pop()!()
  cleanup()
})

test('Filter „vor mehr als … Monaten“: auch nicht angegeben, gleiche Zahl in Sammlung, Filter und Smart-Playlist', async ({ page }) => {
  setValue('Album 5', 'Gewaschen-Test', '"2020-01-01"')
  setValue('Album 6', 'Gewaschen-Test', `"${await browserToday(page)}"`)
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  const total = countWhere('TRUE')
  const old = countWhere(`title = 'Album 5'`)
  const recent = countWhere(`title = 'Album 6'`)

  const row = await openCustomFilter(page, 'Gewaschen-Test')
  await row.getByRole('button', { name: tx('cff.older') }).click()
  // Standard: „auch nicht angegeben“ an, nie gewaschene erscheinen mit.
  const unsetBox = row.getByRole('checkbox', { name: tx('cff.includeUnset') })
  await expect(unsetBox).toBeChecked()
  await expect(row.getByTestId('custom-filter-count')).toHaveText(tx('cff.matches', { n: total - recent }))
  await itemsCount(page, total - recent)
  await expectNoHorizontalScroll(page)
  await shot(page, 'filter-eigene-felder')

  await unsetBox.uncheck()
  await expect(row.getByTestId('custom-filter-count')).toHaveText(tx('cff.matches', { n: old }))
  await itemsCount(page, old)
  await unsetBox.check()
  await itemsCount(page, total - recent)
  await page.getByRole('button', { name: tx('common.done') }).click()
  // Chip mit ✕
  await expect(page.getByRole('button', { name: rx('cff.olderOrUnsetValue', { n: 6 }) })).toBeVisible()

  // Als Smart-Playlist speichern: dieselbe Zahl an der Playlist und beim Öffnen.
  await page.getByRole('button', { name: tx('filters.saveSmart') }).click()
  await expect(page.locator('.modal-panel').getByText(txp('pl.willSave', total - recent))).toBeVisible()
  await page.locator('.modal-panel input').first().fill('Test-Waschen')
  await page.locator('.modal-panel').getByRole('button', { name: tx('pl.create') }).click()
  const pill = page.getByRole('button', { name: /Test-Waschen/ })
  await expect(pill).toContainText(String(total - recent))
  await page.getByRole('button', { name: tx('filters.clearAll') }).click()
  await pill.click()
  await itemsCount(page, total - recent)
})

test('Filter Ja/Nein, Zahl und Text; Suche findet Text eigener Felder', async ({ page }) => {
  setValue('Album 7', 'Hülle-Test', 'true')
  setValue('Album 8', 'Hülle-Test', 'false')
  setValue('Album 9', 'Zahl-Test', '12.5')
  setValue('Album 10', 'Herkunft-Test', '"Flohmarkt Köln"')
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  const total = countWhere('TRUE')
  const a7 = countWhere(`title = 'Album 7'`)
  const a8 = countWhere(`title = 'Album 8'`)

  const row = await openCustomFilter(page, 'Hülle-Test')
  await row.getByRole('button', { name: new RegExp(`^${tx('common.yes')}`) }).click()
  await itemsCount(page, a7)
  await row.getByRole('button', { name: new RegExp(`^${tx('common.no')}`) }).click()
  await itemsCount(page, a8)
  await row.getByRole('button', { name: new RegExp(`^${tx('cf.notSet')}`) }).click()
  await itemsCount(page, total - a7 - a8)
  await row.getByRole('button', { name: tx('cff.remove') }).click()
  await itemsCount(page, total)

  const num = page.getByTestId('custom-filters').locator('[data-testid="custom-filter-row"][data-field="Zahl-Test"]')
  await num.getByRole('button', { expanded: false }).click()
  await num.getByRole('button', { name: tx('cff.between') }).click()
  await num.getByRole('textbox', { name: tx('cff.fromFor', { name: 'Zahl-Test' }) }).fill('12')
  await itemsCount(page, countWhere(`title = 'Album 9'`))
  await expectNoHorizontalScroll(page)
  await page.getByRole('button', { name: tx('filters.resetAll') }).click()
  await page.getByRole('button', { name: tx('common.done') }).click()

  await page.locator('.search-box input').fill('flohmarkt köln')
  await expect(page.locator('.record-title', { hasText: 'Album 10' }).first()).toBeVisible()
  await itemsCount(page, countWhere(`title = 'Album 10'`))
})

test('Gelöschtes Feld: Hinweis statt ganzer Sammlung, in Filter und Smart-Playlist', async ({ page }) => {
  const gone = '77777777-7777-4777-8777-777777777777'
  psql(`INSERT INTO playlists (user_id, name, kind, filter_json) VALUES (${me()}, 'Test-Alt', 'smart',
        '{"custom":[{"field":"${gone}","name":"Altes Feld","op":"yes"}]}'::jsonb)`)
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  const pill = page.getByRole('button', { name: /Test-Alt/ })
  await expect(pill.getByTestId('playlist-missing')).toBeVisible()
  await pill.click()
  const hint = page.getByTestId('custom-filter-missing')
  await expect(hint).toContainText(tx('cff.missingPlaylist', { pl: 'Test-Alt', name: 'Altes Feld' }))
  await expect(page.locator('.record-title')).toHaveCount(0)
  await expectNoHorizontalScroll(page)
  await shot(page, 'filter-feld-fehlt')
  await pill.click()

  // Aktueller Filter, dann wird das Feld in den Einstellungen gelöscht.
  const row = await openCustomFilter(page, 'Hülle-Test')
  await row.getByRole('button', { name: new RegExp(`^${tx('cf.notSet')}`) }).click()
  await page.getByRole('button', { name: tx('common.done') }).click()
  await page.locator(nav('nav.settings')).click()
  const mgr = page.getByTestId('custom-field-manager')
  const srow = mgr.locator('[data-testid="custom-field-row-settings"][data-field="Hülle-Test"]')
  await srow.getByTestId('custom-field-toggle').click()
  await srow.getByRole('button', { name: tx('cf.delete'), exact: true }).click()
  await srow.getByRole('button', { name: tx('cf.delete'), exact: true }).click()
  await expect(srow).toHaveCount(0)
  await page.locator(nav('nav.collection')).click()
  await expect(hint).toContainText(tx('cff.missingText', { name: 'Hülle-Test' }))
  await expect(page.locator('.record-title')).toHaveCount(0)
  await hint.getByRole('button', { name: tx('cff.removeMissing') }).click()
  await expect(page.locator('.record-title').first()).toBeVisible()
})

test('Mehrfachbearbeitung: nicht ändern, Heute, leeren mit Rückfrage, Rückgängig nur für unveränderte', async ({ page }) => {
  setValue('Album 7', 'Hülle-Test', 'true')
  setValue('Album 7', 'Herkunft-Test', '"bleibt"')
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  const n = countWhere(`title = 'Album 7'`)
  // Genau die Exemplare von Album 7: Filter „Hülle-Test: Ja“
  const frow = await openCustomFilter(page, 'Hülle-Test')
  await frow.getByRole('button', { name: new RegExp(`^${tx('common.yes')}`) }).click()
  await page.getByRole('button', { name: tx('common.done') }).click()
  await itemsCount(page, n)
  await page.getByRole('button', { name: rx('filters.bulk') }).first().click()
  const bulk = page.getByTestId('bulk-custom')
  // Standard überall „nicht ändern“
  for (const sel of await bulk.locator('select').all()) await expect(sel).toHaveValue('keep')
  await bulk.getByRole('combobox', { name: tx('bulk.customActionFor', { name: 'Gewaschen-Test' }) }).selectOption('today')
  await bulk.getByRole('combobox', { name: tx('bulk.customActionFor', { name: 'Hülle-Test' }) }).selectOption('clear')
  await expectNoHorizontalScroll(page)
  await page.getByRole('button', { name: rx('bulk.apply_other') }).or(page.getByRole('button', { name: rx('bulk.apply_one') })).first().click()
  // Rückfrage mit Zahl der Platten; noch nichts geändert.
  const confirm = page.getByTestId('bulk-clear-confirm')
  await expect(confirm).toContainText(txp('bulk.clearConfirmField', n, { name: 'Hülle-Test', total: n }))
  expect(valuesOf('Album 7', 'Hülle-Test')).not.toContain('-')
  await shot(page, 'mehrfach-leeren')
  await page.getByRole('button', { name: tx('bulk.clearConfirmApply') }).click()

  const today = await browserToday(page)
  await expect.poll(() => valuesOf('Album 7', 'Gewaschen-Test')).toBe(Array(n).fill(today).join(','))
  expect(valuesOf('Album 7', 'Hülle-Test')).toBe(Array(n).fill('-').join(','))
  expect(valuesOf('Album 7', 'Herkunft-Test')).toBe(Array(n).fill('bleibt').join(','))

  // Ein Exemplar ändert sich inzwischen (anderes Gerät): dort bleibt der neue Wert.
  const one = psql(`SELECT id FROM collection_items WHERE user_id = ${me()} AND title = 'Album 7' ORDER BY id LIMIT 1`)
  psql(`UPDATE collection_items SET custom_values = custom_values || jsonb_build_object('${fieldID('Gewaschen-Test')}', '2026-05-05') WHERE id = '${one}'`)
  const undo = page.getByTestId('bulk-undo')
  await expect(undo).toContainText(txp('bulk.customChanged', n))
  await undo.getByRole('button', { name: tx('cf.undo') }).click()
  await expect(page.getByText(tx('bulk.undoPartial', { n: 2 * n - 1, skipped: 1 }))).toBeVisible()
  expect(valuesOf('Album 7', 'Gewaschen-Test')).toBe(['2026-05-05', ...Array(n - 1).fill('-')].join(','))
  expect(valuesOf('Album 7', 'Hülle-Test')).toBe(Array(n).fill('true').join(','))
})

test('Sortierung nach eigenem Feld, ohne Wert am Ende', async ({ page }) => {
  setValue('Album 11', 'Zahl-Test', '3')
  setValue('Album 12', 'Zahl-Test', '20')
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  const sortSel = page.getByRole('combobox', { name: tx('sort.aria') })
  await sortSel.selectOption(`cf:${fieldID('Zahl-Test')}:desc`)
  await expect(page.locator('.record-title').first()).toHaveText('Album 12')
  await sortSel.selectOption(`cf:${fieldID('Zahl-Test')}:asc`)
  await expect(page.locator('.record-title').first()).toHaveText('Album 11')
  await sortSel.selectOption('artist_asc')
})

test('Einstellungen: Zeilen zugeklappt, Knöpfe erst nach dem Antippen', async ({ page }) => {
  await page.locator(nav('nav.settings')).click()
  const mgr = page.getByTestId('custom-field-manager')
  const row = mgr.locator('[data-testid="custom-field-row-settings"][data-field="Gewaschen-Test"]')
  await expect(row).toContainText(tx('cf.type.date'))
  await expect(row.getByRole('button', { name: tx('cf.rename') })).toHaveCount(0)
  await expect(row.getByText(tx('cf.typeLocked'))).toHaveCount(0)
  const closed = (await row.boundingBox())!.height
  expect(closed).toBeLessThan(64)
  await expectNoHorizontalScroll(page)
  await mgr.scrollIntoViewIfNeeded()
  await shot(page, 'eigene-felder-zu')
  await row.getByTestId('custom-field-toggle').click()
  await expect(row.getByRole('button', { name: tx('cf.rename') })).toBeVisible()
  await expect(row.getByRole('button', { name: tx('cf.up', { name: 'Gewaschen-Test' }) })).toBeVisible()
  await row.getByTestId('custom-field-toggle').click()
  await expect(row.getByRole('button', { name: tx('cf.rename') })).toHaveCount(0)
})

test('Plattenkiste: Bereich „Nur in aside“ beim Kauf', async ({ page }) => {
  const snap = snapshot()
  afterThis.push(() => restore(snap))
  await page.locator(nav('nav.wantlist')).click()
  await page.getByRole('button', { name: tx('dig.short') }).click()
  await page.getByPlaceholder(tx('dig.searchPlaceholder')).fill('#100015')
  await page.getByPlaceholder(tx('dig.searchPlaceholder')).press('Enter')
  // Ein einzelner Treffer öffnet direkt die Details.
  await page.locator('.modal-panel').last().getByRole('button', { name: tx('dig.bought') }).click({ timeout: 20_000 })
  const edit = page.getByTestId('custom-fields-edit').last()
  await expect(edit).toContainText(tx('cf.onlyHere'))
  await edit.getByLabel('Herkunft-Test').fill('Plattenbörse')
  await expectNoHorizontalScroll(page)
  await shot(page, 'plattenkiste-nur-in-aside')
  await page.getByRole('button', { name: tx('add.addToCollection') }).click()
  await expect.poll(() => countWhere(`custom_values->>'${fieldID('Herkunft-Test')}' = 'Plattenbörse'`)).toBe(1)
})

test('In die Sammlung übernehmen: eigene Felder gehen mit', async ({ page }) => {
  const snap = snapshot()
  afterThis.push(() => restore(snap))
  await page.locator(nav('nav.wantlist')).click()
  await page.getByRole('button', { name: tx('want.gotIt') }).first().click()
  const edit = page.getByTestId('custom-fields-edit').last()
  await edit.locator('[data-field="Gewaschen-Test"]').getByRole('button', { name: tx('cf.today') }).click()
  await page.getByRole('button', { name: tx('add.addToCollection') }).click()
  const today = await browserToday(page)
  await expect.poll(() => countWhere(`custom_values->>'${fieldID('Gewaschen-Test')}' = '${today}'`)).toBe(1)
})

// Frei lange Feldnamen und Werte dürfen die Seite nie breiter machen als den
// Bildschirm: ohne Filter, mit Filter, in der Sortierung und in allen Fenstern,
// die Feldnamen oder Werte zeigen.
test('Lange Feldnamen: kein waagerechtes Scrollen in Sammlung, Filter und Fenstern', async ({ page }) => {
  const long = 'Innenhuellenaustauschprotokolleintragsverwaltungsfeldnummer'.padEnd(60, 'x')
  expect(long.length).toBe(60)
  const longValue = 'Plattenreinigungsmaschinenprotokoll'.repeat(6)
  psql(`INSERT INTO custom_fields (user_id, name, type, position, options) VALUES
        (${me()}, 'Zuletzt gewaschen', 'date', 10, '[]'),
        (${me()}, 'Innenhülle erneuert', 'bool', 11, '[]'),
        (${me()}, '${long}', 'text', 12, '[]')`)
  setValue('Album 3', 'Zuletzt gewaschen', '"2020-01-01"')
  setValue('Album 3', 'Innenhülle erneuert', 'true')
  setValue('Album 3', long, `"${longValue}"`)
  const gone = '77777777-7777-4777-8777-777777777778'
  psql(`INSERT INTO playlists (user_id, name, kind, filter_json) VALUES (${me()}, 'Test-Lang', 'smart',
        '{"custom":[{"field":"${gone}","name":"${long}","op":"yes"}]}'::jsonb)`)
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  const close = () => page.locator('.modal-panel').last().locator(`[aria-label="${tx('common.close')}"]`).first().click()
  const inView = async (loc: ReturnType<Page['locator']>) => {
    const box = (await loc.boundingBox())!
    const width = page.viewportSize()!.width
    expect(box.x).toBeGreaterThanOrEqual(0)
    expect(box.x + box.width).toBeLessThanOrEqual(width)
  }

  // Ohne Filter, mit der längsten Sortier-Option
  await expectNoHorizontalScroll(page)
  const sortSel = page.getByRole('combobox', { name: tx('sort.aria') })
  await sortSel.selectOption(`cf:${fieldID('Innenhülle erneuert')}:asc`)
  await expectNoHorizontalScroll(page)
  await sortSel.selectOption(`cf:${fieldID(long)}:desc`)
  await expectNoHorizontalScroll(page)

  // Hinweis „Feld fehlt“ mit langem Namen
  const pill = page.getByRole('button', { name: /Test-Lang/ })
  await pill.click()
  await expect(page.getByTestId('custom-filter-missing')).toBeVisible()
  await expectNoHorizontalScroll(page)
  await pill.click()

  // Filter „vor mehr als 6 Monaten oder nicht angegeben“ und Text mit langem Namen
  const row = await openCustomFilter(page, 'Zuletzt gewaschen')
  await row.getByRole('button', { name: tx('cff.older') }).click()
  await expect(row.getByRole('checkbox', { name: tx('cff.includeUnset') })).toBeChecked()
  await expectNoHorizontalScroll(page)
  const lrow = page.getByTestId('custom-filters').locator(`[data-testid="custom-filter-row"][data-field="${long}"]`)
  await lrow.getByRole('button', { expanded: false }).click()
  await expectNoHorizontalScroll(page)
  await lrow.getByRole('textbox').first().fill(longValue.slice(0, 80))
  await expectNoHorizontalScroll(page)
  await page.getByRole('button', { name: tx('common.done') }).click()
  const chip = page.getByRole('button', { name: rx('cff.olderOrUnsetValue', { n: 6 }) })
  await expect(chip).toBeVisible()
  await expectNoHorizontalScroll(page)
  await inView(chip)
  await inView(chip.locator('svg'))
  await shot(page, 'lange-feldnamen-filter')

  // Fenster mit aktivem Filter
  await page.getByRole('button', { name: tx('filters.saveSmart') }).click()
  await expect(page.locator('.modal-panel')).toBeVisible()
  await expectNoHorizontalScroll(page)
  await close()

  await page.getByRole('button', { name: rx('filters.bulk') }).first().click()
  await expect(page.getByTestId('bulk-custom')).toBeVisible()
  await expectNoHorizontalScroll(page)
  await page.getByTestId('bulk-custom').getByRole('combobox', { name: tx('bulk.customActionFor', { name: long }) }).selectOption('set')
  await expectNoHorizontalScroll(page)
  await shot(page, 'lange-feldnamen-mehrfach')
  await close()

  await page.locator('.record-title', { hasText: 'Album 3' }).first().click()
  const modal = page.locator('.modal-panel')
  await expect(modal.getByTestId('custom-fields-view')).toContainText(long)
  await expectNoHorizontalScroll(page)
  await shot(page, 'lange-feldnamen-detail')
  await modal.getByRole('button', { name: tx('common.edit'), exact: true }).click()
  await expect(modal.getByTestId('custom-fields-edit')).toBeVisible()
  await expectNoHorizontalScroll(page)
  await close()

  // Cover-Wand mit aktivem Filter. Sie ist nur über die Seitenleiste
  // erreichbar (ab 900 px): breit öffnen, dann auf Handybreite prüfen.
  const vp = page.viewportSize()!
  await page.setViewportSize({ width: 1000, height: vp.height })
  await page.getByRole('button', { name: tx('nav.coverWall') }).click()
  await page.setViewportSize(vp)
  await expect(page.locator('.modal-panel')).toBeVisible()
  await expectNoHorizontalScroll(page)
  await close()

  // Das ✕ am Filter-Etikett entfernt den Filter.
  await chip.click()
  await expect(chip).toHaveCount(0)
  await expectNoHorizontalScroll(page)

  // Plattenkiste: Kauf mit „Nur in aside“
  await page.locator(nav('nav.wantlist')).click()
  await page.getByRole('button', { name: tx('dig.short') }).click()
  await page.getByPlaceholder(tx('dig.searchPlaceholder')).fill('#100015')
  await page.getByPlaceholder(tx('dig.searchPlaceholder')).press('Enter')
  await page.locator('.modal-panel').last().getByRole('button', { name: tx('dig.bought') }).click({ timeout: 20_000 })
  const edit = page.getByTestId('custom-fields-edit').last()
  await expect(edit).toContainText(long)
  await edit.getByLabel(long).fill(longValue)
  await expectNoHorizontalScroll(page)
  await shot(page, 'lange-feldnamen-plattenkiste')
})
