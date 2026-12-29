import { expect, test, type Page } from '@playwright/test'
import { lang, rx, tx, txp } from './lang'

// iPhone-Breiten 375 und 390 px, je auf Deutsch und Englisch: kein waagerechtes
// Scrollen auf den Hauptseiten, Suchfeld breit genug, Scan-Knopf antippbar,
// Suche, Zusammenfassen, Hinweis beim Hinzufügen, Sprachwechsel ohne Neuladen,
// Wiederherstellung einer deutschen Sicherung bei englischer Oberfläche.
// Screenshots als Artefakt.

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

// iPhone zoomt beim Antippen in Eingabefelder mit weniger als 16 px Schrift.
async function expectInputs16(page: Page) {
  const small = await page.evaluate(() =>
    Array.from(document.querySelectorAll('input, select, textarea'))
      .filter((el) => {
        const r = el.getBoundingClientRect()
        const type = (el as HTMLInputElement).type
        return r.width > 0 && r.height > 0 && !['checkbox', 'radio', 'range', 'file', 'hidden'].includes(type)
      })
      .map((el) => ({ el: `${el.tagName.toLowerCase()}[${(el as HTMLInputElement).type || ''}] ${(el as HTMLInputElement).placeholder || (el as HTMLInputElement).name || ''}`, px: parseFloat(getComputedStyle(el).fontSize) }))
      .filter((x) => x.px < 16),
  )
  expect(small, `Eingabefelder unter 16 px: ${JSON.stringify(small)}`).toEqual([])
}

const nav = (key: Parameters<typeof tx>[0]) => `nav.bottom-nav button[aria-label="${tx(key)}"]`
const countText = () => `${txp('collection.albums', 20)}, ${txp('collection.items', 66)}`

test.beforeEach(async ({ page }) => {
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await expect(page.locator('html')).toHaveAttribute('lang', lang())
})

test('Sammlung: Breite, Suchfeld, Scan-Knopf, Zähler', async ({ page }) => {
  await expectNoHorizontalScroll(page)
  const box = await page.locator('.search-box input').boundingBox()
  expect(box!.width).toBeGreaterThanOrEqual(200)
  await expectTappable(page, nav('nav.scanAdd'))
  await expect(page.locator('.collection-count')).toHaveText(countText())
  await shot(page, 'sammlung')
})

test('Suche: Wörter in beliebiger Reihenfolge', async ({ page }) => {
  await page.locator('.search-box input').fill('Album 7 Band 7')
  await expect(page.getByText(tx('collection.ofTotal', { n: 66 })).first()).toBeVisible()
  await expect(page.locator('.record-title', { hasText: /^Album 2$/ })).toHaveCount(0)
  await expect(page.locator('.record-title', { hasText: /^Album 7$/ }).first()).toBeVisible()
  // Wörter sind Teilstrings: „7“ steckt auch in „Album 17“ oder „CAT-27“.
  const titles = await page.locator('.record-title').allTextContents()
  expect(titles).toContain('Album 17')
  for (const absent of ['Album 2', 'Album 4', 'Album 5']) expect(titles).not.toContain(absent)
  await expectNoHorizontalScroll(page)
  await shot(page, 'suche')
})

test('Zusammenfassen: Zähler und Aufklappen', async ({ page }) => {
  await page.getByRole('button', { name: tx('collection.combine') }).click()
  await expect(page.getByText(countText()).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'zusammenfassen')
  await page.locator('.record-card-stacked').first().click()
  await expect(page.getByText(rx('collection.versions_other')).first()).toBeVisible()
  await expect(page.getByText(rx('sync.shelf')).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'zusammenfassen-aufgeklappt')
})

test('Detailansicht', async ({ page }) => {
  await page.locator('.record-card').first().click()
  await expect(page.getByText(tx('record.discogsDetails')).first()).toBeVisible()
  await expect(page.getByText(tx('record.discogsReadOnly')).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'detail')
})

test('Hinzufügen: Breite und Hinweis auf vorhandene Exemplare', async ({ page }) => {
  await page.locator(nav('nav.scanAdd')).click()
  const searchTab = page.getByRole('button', { name: tx('add.tab.search') })
  await expect(searchTab).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'hinzufuegen')
  await searchTab.click()
  await page.getByPlaceholder(tx('add.queryPlaceholder')).fill('#100010')
  await page.getByPlaceholder(tx('add.queryPlaceholder')).press('Enter')
  const hit = page.getByRole('button', { name: /#100010/ })
  await expect(hit).toContainText(tx('add.alreadyN', { n: 2 }))
  await hit.click()
  await expect(page.getByText(rx('dup.same', { n: 2 })).first()).toBeVisible({ timeout: 20_000 })
  await expect(page.getByText(rx('dup.other', { n: 2 })).first()).toBeVisible()
  await expect(page.getByText(tx('dup.onlyInAside')).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'hinzufuegen-hinweis')
})

for (const [key, name] of [
  ['nav.wantlist', 'wantlist'],
  ['nav.stats', 'statistik'],
  ['nav.settings', 'einstellungen'],
] as const) {
  test(`Seite ${name}`, async ({ page }) => {
    await page.locator(nav(key)).click()
    await page.waitForTimeout(800)
    await expectNoHorizontalScroll(page)
    await shot(page, name)
  })
}

test('In die Sammlung übernehmen: Hinweis auf vorhandene Exemplare', async ({ page }) => {
  await page.locator(nav('nav.wantlist')).click()
  await page.getByRole('button', { name: tx('want.gotIt') }).first().click()
  // Album 20: 100058, 100059 und 100060 (doppelt) sind vorhanden
  await expect(page.getByText(rx('dup.same', { n: 1, locations: tx('sync.noShelf') })).first()).toBeVisible()
  await expect(page.getByText(rx('dup.other', { n: 3 })).first()).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, 'wantlist-uebernehmen')
})

test('Sprachwechsel ohne Neuladen', async ({ page }) => {
  const other = lang() === 'de' ? 'en' : 'de'
  await page.evaluate(() => ((window as unknown as { __ohneNeuladen: boolean }).__ohneNeuladen = true))
  await page.locator(nav('nav.settings')).click()
  await page.getByRole('button', { name: tx(other === 'de' ? 'lang.de' : 'lang.en') }).click()
  await expect(page.locator('html')).toHaveAttribute('lang', other)
  await expect(page.locator(`nav.bottom-nav button[aria-label="${tx('nav.settings', {}, other)}"]`)).toBeVisible()
  await expect(page.getByRole('heading', { name: tx('backup.title', {}, other) })).toBeVisible()
  expect(await page.evaluate(() => (window as unknown as { __ohneNeuladen?: boolean }).__ohneNeuladen)).toBe(true)
  await expectNoHorizontalScroll(page)
  await shot(page, 'sprachwechsel')
  // Zurück, damit die übrigen Tests die Sprache des Kontos vorfinden
  const saved = page.waitForResponse(
    (r) => r.url().endsWith('/api/auth/profile') && r.request().method() === 'PUT' && (r.request().postData() || '').includes(`"locale":"${lang()}"`),
  )
  await page.getByRole('button', { name: tx(lang() === 'de' ? 'lang.de' : 'lang.en') }).click()
  await expect(page.locator('html')).toHaveAttribute('lang', lang())
  await saved
  // Die Wahl ist im Konto gespeichert: nach dem Neuladen bleibt sie
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('lang', lang())
})

test('Wiederherstellung einer deutschen Sicherung bei englischer Oberfläche', async ({ page }) => {
  test.skip(lang() !== 'en', 'nur mit englischer Oberfläche')
  // Sicherung des eigenen Stands holen und mit deutschen Inhalten versehen
  // Anmeldung über das Cookie des Browserkontexts
  const res = await page.request.get('/api/collection/export?format=json&lang=de')
  expect(res.ok()).toBe(true)
  expect(res.headers()['content-disposition']).toContain('aside-sicherung-')
  const original = await res.text()
  const backup = JSON.parse(original)
  // Festes Exemplar (Album 1), damit andere Tests (Album 20) unberührt bleiben
  const items = backup.tables.collection_items as Array<Record<string, unknown>>
  const target = items.find((i) => i.title === 'Album 1')
  expect(target).toBeTruthy()
  target!.shelf_location = 'Keller / Regal 2'
  const file = { name: 'aside-sicherung-deutsch.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(backup)) }

  await page.locator(nav('nav.settings')).click()
  await page.locator('input[type="file"][accept*="json"]').setInputFiles(file)
  await expect(page.getByText(tx('backup.previewFor', {}, 'en'))).toBeVisible()
  await expect(page.getByRole('cell', { name: tx('backup.table.collection_items', {}, 'en'), exact: true })).toBeVisible()
  page.once('dialog', (d) => d.accept())
  await page.getByRole('button', { name: tx('backup.restore', {}, 'en'), exact: true }).click()
  await expect(page.getByText(rx('backup.restored', {}, 'en'))).toBeVisible({ timeout: 20_000 })
  await expect(page.locator('html')).toHaveAttribute('lang', 'en')
  await shot(page, 'wiederherstellung')

  // Nach dem Neuladen: Oberfläche weiter Englisch, deutscher Standort unverändert
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('lang', 'en')
  await page.locator('.search-box input').fill('Keller')
  await expect(page.getByText('Keller / Regal 2').first()).toBeVisible()
  await expect(page.locator(nav('nav.collection'))).toBeVisible()

  // Ausgangsstand wiederherstellen, damit die übrigen Projekte unverändert starten
  const origin = new URL(page.url()).origin
  const back = await page.request.post('/api/backup/restore', { headers: { Origin: origin, 'Content-Type': 'application/json' }, data: original })
  expect(back.ok(), await back.text()).toBe(true)
})

test('Eingabefelder mit mindestens 16 px Schrift', async ({ page }) => {
  await expectInputs16(page)
  await page.locator(nav('nav.scanAdd')).click()
  await page.getByRole('button', { name: tx('add.tab.search') }).click()
  await expect(page.getByPlaceholder(tx('add.queryPlaceholder'))).toBeVisible()
  await expectInputs16(page)
  await page.keyboard.press('Escape')
  await page.goto('/')
  await page.locator('.record-card').first().click()
  await page.locator('.modal-panel').getByRole('button', { name: tx('common.edit'), exact: true }).click()
  await expectInputs16(page)
  await page.goto('/')
  await page.locator(nav('nav.settings')).click()
  await page.waitForTimeout(800)
  await expectInputs16(page)
})

test('Schreiben aus: Bewertung und Ordner nur lesbar, Hinweis in den Einstellungen', async ({ page }) => {
  await page.locator('.record-card').first().click()
  await expect(page.getByText(tx('record.discogsReadOnly')).first()).toBeVisible()
  await expect(page.locator('.modal-panel .rating-star')).toHaveCount(0)
  await expect(page.locator('.modal-panel').getByText(tx('record.writeState.synced'))).toBeVisible()
  await page.keyboard.press('Escape')
  await page.goto('/')
  await page.locator(nav('nav.settings')).click()
  await expect(page.getByTestId('outbox-section')).toContainText(tx('outbox.mode.off'))
  await expectNoHorizontalScroll(page)
})
