import { expect, test, type Page } from '@playwright/test'
import { escapeRe, tx } from './lang'
import { expectNoHorizontalScroll } from './width'

// Suche (Phase 5a): genaue Treffer zuerst, ähnliche nur ohne genauen Treffer,
// dann mit Hinweis und gesperrter Mehrfachbearbeitung und automatischer
// Playlist. Cover-Wand am Handy neben der Ansichtswahl.

async function shot(page: Page, name: string) {
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-${name}.png`, fullPage: false })
}

test.beforeEach(async ({ page }) => {
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
})

test('Suche: genaue Treffer ohne Hinweis, Mehrfachbearbeitung möglich', async ({ page }) => {
  await page.locator('.search-box input').fill('band 7')
  await expect(page.locator('.record-title', { hasText: /^Album 7$/ }).first()).toBeVisible()
  // ganze Wörter vor Teilstring: „Album 7“ (Band 7) vor „Album 17“
  await expect
    .poll(async () => {
      const titles = await page.locator('.record-title').allTextContents()
      const a = titles.indexOf('Album 7')
      const b = titles.indexOf('Album 17')
      return a >= 0 && b > a && !titles.includes('Album 2')
    })
    .toBe(true)
  await expect(page.getByTestId('search-fuzzy-hint')).toHaveCount(0)
  await expect(page.getByTestId('bulk-edit')).toBeEnabled()
  await expect(page.getByTestId('save-smart')).toBeEnabled()
  await expectNoHorizontalScroll(page)
})

test('Suche: Tippfehler zeigt ähnliche Treffer mit Hinweis, Sperren', async ({ page }) => {
  await page.locator('.search-box input').fill('albun 7')
  await expect(page.getByTestId('search-fuzzy-hint')).toHaveText(tx('search.fuzzyHint'))
  await expect(page.locator('.record-title', { hasText: /^Album 7$/ }).first()).toBeVisible()
  await expect(page.getByTestId('bulk-edit')).toBeDisabled()
  await expect(page.getByTestId('bulk-edit')).toHaveAttribute('title', tx('search.fuzzyLocked'))
  await expect(page.getByTestId('save-smart')).toBeDisabled()
  await expectNoHorizontalScroll(page)
  await shot(page, 'suche-aehnlich')

  // Neue Playlist aus diesem Zustand: automatische Playlist gesperrt
  await page.getByRole('button', { name: tx('playlists.new') }).first().click()
  await expect(page.getByRole('button', { name: new RegExp(escapeRe(tx('pl.smart'))) })).toBeDisabled()
  await expectNoHorizontalScroll(page)
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })

  // Genaue Suche hebt die Sperre auf
  await page.locator('.search-box input').fill('album 7')
  await expect(page.getByTestId('search-fuzzy-hint')).toHaveCount(0)
  await expect(page.getByTestId('bulk-edit')).toBeEnabled()
})

test('Suche: Umlaute, Satzzeichen und „the“ ohne Absturz', async ({ page }) => {
  for (const q of ['?!', '&&&', 'the', 'bänd 7', 'band-7']) {
    await page.locator('.search-box input').fill(q)
    await expect(page.locator('.record-title').first()).toBeVisible()
  }
  await expectNoHorizontalScroll(page)
})

test('Cover-Wand am Handy neben der Ansichtswahl', async ({ page }) => {
  const btn = page.getByTestId('cover-wall-button')
  await expect(btn).toBeVisible()
  await expect(btn).toHaveAttribute('aria-label', tx('nav.coverWall'))
  const box = await btn.boundingBox()
  expect(box!.x + box!.width).toBeLessThanOrEqual(page.viewportSize()!.width)
  expect(box!.height).toBeGreaterThanOrEqual(36)
  await btn.click()
  await expect(page.getByText(tx('cw.title')).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'cover-wand')
})
