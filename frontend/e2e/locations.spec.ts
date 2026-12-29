import { expect, test, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { rx, tx } from './lang'

// Standort als Auswahl: Detailansicht, Mehrfachbearbeitung, Hinzufügen und
// Verwaltung in den Einstellungen, bei 375 und 390 px in beiden Sprachen.

const db = process.env.E2E_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_test?sslmode=disable'
const nav = (key: Parameters<typeof tx>[0]) => `nav.bottom-nav button[aria-label="${tx(key)}"]`
const PLACE = 'Testregal / Fach 1'

function cleanup() {
  execFileSync('psql', [db, '-q', '-c', "UPDATE collection_items SET shelf_location = '' WHERE shelf_location ILIKE 'Testregal%' OR shelf_location ILIKE 'Aaa-Regal%'; UPDATE users SET custom_locations = '[]'::jsonb"])
}

async function expectNoHorizontalScroll(page: Page) {
  const w = await page.evaluate(() => ({ doc: document.documentElement.scrollWidth, width: window.innerWidth }))
  expect(w.doc).toBeLessThanOrEqual(w.width)
}

async function openRecord(page: Page, title: string) {
  await page.locator('.search-box input').fill(title)
  await page.locator('.record-title', { hasText: title }).first().click()
  await expect(page.locator('.modal-panel')).toBeVisible()
}

test.beforeEach(async ({ page }) => {
  cleanup()
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
})
test.afterEach(() => cleanup())

test('Detailansicht: neuen Ort anlegen, suchen, zuletzt genutzt', async ({ page }) => {
  await openRecord(page, 'Album 15')
  await page.locator('.modal-panel').getByRole('button', { name: tx('common.edit'), exact: true }).click()
  const picker = page.locator('.modal-panel [data-testid="location-picker"]')
  await picker.locator('button[aria-expanded]').click()
  await expect(picker.getByRole('listbox')).toBeVisible()
  await expectNoHorizontalScroll(page)
  await picker.getByTestId('location-new').click()
  await picker.getByTestId('location-new-input').fill(PLACE)
  await picker.getByRole('button', { name: tx('loc.pick.create') }).click()
  await expect(picker.locator('button[aria-expanded]')).toContainText(PLACE)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-standort-auswahl.png` })
  await page.locator('.modal-panel').getByRole('button', { name: tx('common.save') }).click()
  await expect(page.getByText(tx('record.saved')).first()).toBeVisible()
  await expect(page.locator('.modal-panel').getByText(PLACE).first()).toBeVisible()

  // Anderes Exemplar: zuletzt genutzt steht oben, Suche findet den Ort.
  await page.keyboard.press('Escape')
  await page.goto('/')
  await openRecord(page, 'Album 16')
  await page.locator('.modal-panel').getByRole('button', { name: tx('common.edit'), exact: true }).click()
  const picker2 = page.locator('.modal-panel [data-testid="location-picker"]')
  await picker2.locator('button[aria-expanded]').click()
  await expect(picker2.getByTestId('location-recent').first()).toHaveText(PLACE)
  await picker2.getByTestId('location-search').fill('fach')
  await expect(picker2.getByTestId('location-option').filter({ hasText: PLACE })).toBeVisible()
  await expect(picker2.getByTestId('location-recent')).toHaveCount(0)
})

test('Mehrfachbearbeitung: Standort aus der Auswahl setzen', async ({ page }) => {
  execFileSync('psql', [db, '-q', '-c', `UPDATE users SET custom_locations = '["Testregal", "${PLACE}"]'::jsonb`])
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await page.locator('.search-box input').fill('Album 17')
  await page.getByRole('button', { name: rx('filters.bulk') }).first().click()
  await page.locator('select').filter({ has: page.locator(`option[value="set"]`) }).first().selectOption('set')
  const picker = page.locator('[data-testid="location-picker"]').last()
  await picker.locator('button[aria-expanded]').click()
  await picker.getByTestId('location-option').filter({ hasText: 'Fach 1' }).click()
  await expect(picker.locator('button[aria-expanded]')).toContainText(PLACE)
  await expectNoHorizontalScroll(page)
  await page.getByRole('button', { name: rx('bulk.apply_other') }).or(page.getByRole('button', { name: rx('bulk.apply_one') })).first().click()
  await expect(page.locator('.record-row, .record-card').filter({ hasText: PLACE }).first()).toBeVisible({ timeout: 10_000 })
})

test('Hinzufügen: Standort auswählen', async ({ page }) => {
  execFileSync('psql', [db, '-q', '-c', `UPDATE users SET custom_locations = '["Testregal", "${PLACE}"]'::jsonb`])
  await page.reload()
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await page.locator(nav('nav.scanAdd')).click()
  await page.getByRole('button', { name: tx('add.tab.search') }).click()
  await page.getByPlaceholder(tx('add.queryPlaceholder')).fill('#100015')
  await page.getByPlaceholder(tx('add.queryPlaceholder')).press('Enter')
  await page.getByRole('button', { name: /#100015/ }).click()
  const picker = page.locator('[data-testid="location-picker"]').first()
  await expect(picker).toBeVisible({ timeout: 20_000 })
  await picker.locator('button[aria-expanded]').click()
  await picker.getByTestId('location-option').filter({ hasText: 'Fach 1' }).click()
  await expect(picker.locator('button[aria-expanded]')).toContainText(PLACE)
  await expectNoHorizontalScroll(page)
})

test('Einstellungen: anlegen, sortieren, löschen', async ({ page }) => {
  execFileSync('psql', [db, '-q', '-c', `UPDATE users SET custom_locations = '["Testregal", "${PLACE}"]'::jsonb`])
  await page.locator(nav('nav.settings')).click()
  const mgr = page.getByTestId('location-manager')
  await mgr.getByRole('textbox', { name: tx('loc.add') }).fill('Aaa-Regal')
  await mgr.getByRole('button', { name: tx('loc.add') }).click()
  const rows = mgr.getByTestId('location-row')
  await expect(rows.last()).toHaveAttribute('data-path', 'Aaa-Regal')
  await mgr.getByRole('button', { name: tx('loc.sortAlpha') }).click()
  await expect(rows.first()).toHaveAttribute('data-path', 'Aaa-Regal')
  await mgr.getByRole('button', { name: tx('loc.down', { path: 'Aaa-Regal' }) }).click()
  await expect(rows.first()).toHaveAttribute('data-path', 'Testregal')
  await expect(rows.last()).toHaveAttribute('data-path', 'Aaa-Regal')
  await expectNoHorizontalScroll(page)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-standorte.png` })
  const row = mgr.locator('[data-testid="location-row"][data-path="Testregal"]')
  await row.getByRole('button', { name: tx('loc.delete'), exact: true }).click()
  await row.getByRole('button', { name: tx('loc.delete'), exact: true }).click()
  await expect(mgr.locator('[data-testid="location-row"][data-path^="Testregal"]')).toHaveCount(0)
  await expect(rows).toHaveCount(1)
})
