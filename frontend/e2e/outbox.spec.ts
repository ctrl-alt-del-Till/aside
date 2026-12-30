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
        UPDATE collection_items SET discogs_rating = 0, discogs_folder_id = 1, media_condition = 'VG+', notes = ''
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
