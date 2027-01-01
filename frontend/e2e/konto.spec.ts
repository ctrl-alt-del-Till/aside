import { expect, test, type Page } from '@playwright/test'
import { mkdirSync, readdirSync, rmSync, utimesSync, writeFileSync, existsSync } from 'node:fs'
import { join } from 'node:path'
import { tx } from './lang'

// Konto-Bereich: Reihenfolge der Bereiche, gespeicherte Sicherungen im
// Ausklappfeld (gruppiert, lesbare Namen, einzeln löschen) und Papierkorb, bei
// 375 und 390 px in beiden Sprachen.

const tmp = process.env.E2E_TMP || '/tmp/aside-e2e'
const nav = (key: Parameters<typeof tx>[0]) => `nav.bottom-nav button[aria-label="${tx(key)}"]`

async function backupDir(page: Page) {
  const me = await (await page.request.get('/api/auth/me')).json()
  return join(tmp, 'backups', me.user.id)
}

// Drei Einträge: zwei tägliche (je CSV und JSON) und eine vor einem Abgleich.
function seedBackups(dir: string) {
  rmSync(dir, { recursive: true, force: true })
  mkdirSync(dir, { recursive: true })
  const files: [string, string][] = [
    ['aside-2026-12-27.csv', '2026-12-27T02:30:00Z'],
    ['aside-2026-12-27.json', '2026-12-27T02:30:01Z'],
    ['aside-2026-12-28.csv', '2026-12-28T02:30:00Z'],
    ['aside-2026-12-28.json', '2026-12-28T02:30:01Z'],
    ['aside-vor-abgleich-2026-12-28-101500.json', '2026-12-28T09:15:00Z'],
  ]
  for (const [name, at] of files) {
    writeFileSync(join(dir, name), name.endsWith('.json') ? '{"format_version":1}' : 'a;b\n')
    utimesSync(join(dir, name), new Date(at), new Date(at))
  }
}

async function expectNoHorizontalScroll(page: Page) {
  const w = await page.evaluate(() => ({ doc: document.documentElement.scrollWidth, width: window.innerWidth }))
  expect(w.doc).toBeLessThanOrEqual(w.width)
}

async function openSettings(page: Page) {
  await page.goto('/')
  await page.locator(nav('nav.settings')).click()
  await expect(page.locator('[data-section="backup"] .card').first()).toBeVisible({ timeout: 20_000 })
}

const sections = (page: Page) => page.locator('[data-section]').evaluateAll((els) => els.map((e) => (e as HTMLElement).dataset.section))

test('Reihenfolge mit verbundenem Discogs-Konto', async ({ page }) => {
  await openSettings(page)
  expect(await sections(page)).toEqual(['sync', 'outbox', 'discogs-account', 'locations', 'custom-fields', 'backup', 'language'])
})

test('Reihenfolge ohne Discogs-Konto: Konto zuerst', async ({ page }) => {
  await page.route('**/api/auth/me', async (route) => {
    const res = await route.fetch()
    const body = await res.json()
    body.user.discogs_connected = false
    await route.fulfill({ response: res, json: body })
  })
  await openSettings(page)
  expect(await sections(page)).toEqual(['discogs-account', 'sync', 'outbox', 'locations', 'custom-fields', 'backup', 'language'])
})

test('Sicherungen: Ausklappfeld, lesbare Namen, einzeln löschen', async ({ page }) => {
  const dir = await backupDir(page)
  seedBackups(dir)
  await openSettings(page)

  const box = page.getByTestId('backup-files')
  await expect(box).not.toHaveAttribute('open', '')
  const summary = box.locator('summary')
  await expect(summary).toContainText(tx('backup.files'))
  await expect(summary).toContainText(/3 · \d/)
  // Letzte Sicherung und Zeitplan bleiben ohne Aufklappen sichtbar.
  await expect(page.locator('[data-section="backup"]').getByText(tx('backup.lastAuto'))).toBeVisible()
  const entries = box.getByTestId('backup-entry')
  await expect(entries.first()).toBeHidden()
  expect((await summary.boundingBox())!.height).toBeGreaterThanOrEqual(36)

  await summary.click()
  await expect(entries).toHaveCount(3)
  await expect(entries.nth(0)).toContainText(tx('backup.reason.abgleich'))
  await expect(entries.nth(1)).toContainText(tx('backup.reason.daily'))
  await expect(entries.nth(2)).toContainText(tx('backup.reason.daily'))
  await expect(entries.nth(1).getByRole('button', { name: tx('backup.downloadFormat', { format: 'CSV' }) })).toBeVisible()
  await expect(entries.nth(1).getByRole('button', { name: tx('backup.downloadFormat', { format: 'JSON' }) })).toBeVisible()
  await expect(box).not.toContainText('aside-2026-12-28.json')
  for (const b of await box.getByRole('button').all()) {
    expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(36)
  }
  await expectNoHorizontalScroll(page)
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-sicherungen.png`, fullPage: true })

  // Tägliche Sicherung löschen: Rückfrage nennt Art, CSV und JSON zusammen.
  page.once('dialog', (d) => {
    expect(d.message()).toContain(tx('backup.reason.daily'))
    expect(d.message()).toContain('CSV')
    void d.accept()
  })
  await entries.nth(2).getByRole('button', { name: tx('backup.delete') }).click()
  await expect(entries).toHaveCount(2)
  expect(readdirSync(dir).filter((n) => n.startsWith('aside-2026-12-27'))).toEqual([])

  // Sicherung vor dem Abgleich löschen; danach ist die tägliche die letzte JSON.
  page.once('dialog', (d) => {
    expect(d.message()).toContain(tx('backup.reason.abgleich'))
    void d.accept()
  })
  await entries.nth(0).getByRole('button', { name: tx('backup.delete') }).click()
  await expect(entries).toHaveCount(1)
  await expect(entries.first().getByRole('button', { name: tx('backup.delete') })).toBeDisabled()
  await expect(entries.first()).toContainText(tx('backup.lastJsonHint'))
  expect(existsSync(join(dir, 'aside-2026-12-28.json'))).toBe(true)
})

test('Papierkorb im gleichen Ausklappfeld', async ({ page }) => {
  await openSettings(page)
  const trash = page.getByTestId('trash')
  await expect(trash).toBeVisible()
  await expect(trash).not.toHaveAttribute('open', '')
  expect((await trash.locator('summary').boundingBox())!.height).toBeGreaterThanOrEqual(36)
  await expectNoHorizontalScroll(page)
})
