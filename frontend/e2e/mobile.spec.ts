import { expect, test, type Page } from '@playwright/test'

// iPhone-Breiten 375 und 390 px: kein waagerechtes Scrollen auf den
// Hauptseiten, Suchfeld breit genug, Scan-Knopf antippbar, Suche,
// Zusammenfassen und Hinweis beim Hinzufügen. Screenshots als Artefakt.

async function shot(page: Page, name: string) {
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-${name}.png`, fullPage: false })
}

async function expectNoHorizontalScroll(page: Page) {
  const m = await page.evaluate(() => ({
    doc: document.documentElement.scrollWidth,
    body: document.body.scrollWidth,
    width: window.innerWidth,
    widest: Array.from(document.querySelectorAll('body *'))
      .map((el) => ({ el, r: el.getBoundingClientRect() }))
      .filter(({ r }) => r.right > window.innerWidth + 1 && r.width > 0)
      .slice(0, 5)
      .map(({ el, r }) => `${el.tagName.toLowerCase()}.${(el as HTMLElement).className?.toString().slice(0, 40)} rechts=${Math.round(r.right)}`),
  }))
  expect(m.doc, `Seite breiter als ${m.width}px: ${m.widest.join('; ')}`).toBeLessThanOrEqual(m.width)
  expect(m.body, `Body breiter als ${m.width}px: ${m.widest.join('; ')}`).toBeLessThanOrEqual(m.width)
}

async function expectTappable(page: Page, selector: string) {
  const btn = page.locator(selector)
  await expect(btn).toBeVisible()
  const box = await btn.boundingBox()
  expect(box).not.toBeNull()
  const w = page.viewportSize()!.width
  expect(box!.x).toBeGreaterThanOrEqual(0)
  expect(box!.x + box!.width).toBeLessThanOrEqual(w)
  const hit = await page.evaluate(
    ([sel, x, y]) => {
      const el = document.elementFromPoint(x as number, y as number)
      const target = document.querySelector(sel as string)
      return Boolean(el && target && (target === el || target.contains(el)))
    },
    [selector, box!.x + box!.width / 2, box!.y + box!.height / 2],
  )
  expect(hit, `${selector} ist verdeckt`).toBe(true)
}

const scanButton = 'nav.bottom-nav button[aria-label="Scannen / Platte hinzufügen"]'

test.beforeEach(async ({ page }) => {
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
})

test('Sammlung: Breite, Suchfeld, Scan-Knopf, Zähler', async ({ page }) => {
  await expectNoHorizontalScroll(page)
  const box = await page.locator('.search-box input').boundingBox()
  expect(box!.width).toBeGreaterThanOrEqual(200)
  await expectTappable(page, scanButton)
  // Zähler auch ohne Filter
  await expect(page.locator('.collection-count')).toHaveText('20 Alben, 66 Exemplare')
  await shot(page, 'sammlung')
})

test('Suche: Wörter in beliebiger Reihenfolge', async ({ page }) => {
  await page.locator('.search-box input').fill('Album 7 Band 7')
  await expect(page.getByText(/\(von 66\)/).first()).toBeVisible()
  // Auf die Antwort der Suche warten (läuft im Server)
  await expect(page.locator('.record-title', { hasText: /^Album 2$/ })).toHaveCount(0)
  await expect(page.locator('.record-title', { hasText: /^Album 7$/ }).first()).toBeVisible()
  // Wörter sind Teilstrings: „7“ steckt auch in „Album 17“ oder „CAT-27“.
  // Alben ohne „7“ in Künstler, Titel oder Katalognummer fehlen.
  const titles = await page.locator('.record-title').allTextContents()
  expect(titles).toContain('Album 17')
  for (const absent of ['Album 2', 'Album 4', 'Album 5']) expect(titles).not.toContain(absent)
  await expectNoHorizontalScroll(page)
  await shot(page, 'suche')
})

test('Zusammenfassen: Zähler und Aufklappen', async ({ page }) => {
  await page.getByRole('button', { name: 'Gleiche Alben zusammenfassen' }).click()
  await expect(page.getByText('20 Alben, 66 Exemplare').first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'zusammenfassen')
  await page.locator('.record-card-stacked').first().click()
  await expect(page.getByText(/Exemplare, \d Versionen/).first()).toBeVisible()
  await expect(page.getByText(/Standort:/).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'zusammenfassen-aufgeklappt')
})

test('Detailansicht', async ({ page }) => {
  await page.locator('.record-card').first().click()
  await expect(page.getByText('Discogs-Details').first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'detail')
})

test('Hinzufügen: Breite und Hinweis auf vorhandene Exemplare', async ({ page }) => {
  await page.locator(scanButton).click()
  await expect(page.getByRole('button', { name: /Search \/ Code/ })).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'hinzufuegen')
  await page.getByRole('button', { name: /Search \/ Code/ }).click()
  await page.getByPlaceholder('e.g. Violeta Vicci Be Human').fill('#100010')
  await page.getByPlaceholder('e.g. Violeta Vicci Be Human').press('Enter')
  // Schon in der Trefferliste markiert, dann Treffer antippen
  const hit = page.getByRole('button', { name: /#100010/ })
  await expect(hit).toContainText('Schon 2x da')
  await hit.click()
  await expect(page.getByText(/Schon 2x vorhanden/).first()).toBeVisible({ timeout: 20_000 })
  await expect(page.getByText(/Andere Version dieses Albums schon vorhanden: 2x/).first()).toBeVisible()
  await expect(page.getByText(/nur in aside/).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'hinzufuegen-hinweis')
})

for (const [label, name] of [
  ['Wantlist', 'wantlist'],
  ['Statistik', 'statistik'],
  ['Einstellungen', 'einstellungen'],
] as const) {
  test(`Seite ${label}`, async ({ page }) => {
    await page.locator(`nav.bottom-nav button[aria-label="${label}"]`).click()
    await page.waitForTimeout(800)
    await expectNoHorizontalScroll(page)
    await shot(page, name)
  })
}

test('In die Sammlung übernehmen: Hinweis auf vorhandene Exemplare', async ({ page }) => {
  await page.locator('nav.bottom-nav button[aria-label="Wantlist"]').click()
  await page.getByRole('button', { name: /Got It → Vault/ }).first().click()
  // Album 20: 100058, 100059 und 100060 (doppelt) sind vorhanden
  await expect(page.getByText(/Schon 1x vorhanden \(ohne Standort\)/).first()).toBeVisible()
  await expect(page.getByText(/Andere Version dieses Albums schon vorhanden: 3x/).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'wantlist-uebernehmen')
})
