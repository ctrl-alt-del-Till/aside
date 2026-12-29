import { expect, test, type BrowserContext } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { tx } from './lang'

// Content-Security-Policy: Hauptseiten, Cover-Bilder, Scanner mit Kamera,
// Teilen und Wertliste funktionieren ohne Verstöße. Kein HSTS, keine
// Umleitung auf https.

const db = process.env.E2E_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_test?sslmode=disable'
const nav = (key: Parameters<typeof tx>[0]) => `nav.bottom-nav button[aria-label="${tx(key)}"]`
// 1×1-PNG als Ersatz für das Cover von Discogs (kein Netzzugriff im Test)
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64')

function watchCSP(ctx: BrowserContext): string[] {
  const seen: string[] = []
  ctx.on('console', (m) => {
    if (/Content Security Policy|Content-Security-Policy/i.test(m.text())) seen.push(m.text())
  })
  return seen
}

test('Antwort-Header: CSP ohne Umleitung auf https, kein HSTS', async ({ page }) => {
  const res = await page.goto('/')
  const h = res!.headers()
  expect(h['content-security-policy']).toContain("default-src 'self'")
  expect(h['content-security-policy']).toContain("frame-ancestors 'none'")
  expect(h['content-security-policy']).not.toContain('upgrade-insecure-requests')
  expect(h['strict-transport-security']).toBeUndefined()
  expect(h['x-content-type-options']).toBe('nosniff')
  expect(page.url().startsWith('http://')).toBe(true)
})

test('Hauptseiten und Cover-Bilder ohne CSP-Verstoß', async ({ page, context }) => {
  const csp = watchCSP(context)
  let coverRequests = 0
  await context.route('https://i.discogs.com/**', (route) => {
    coverRequests++
    return route.fulfill({ status: 200, contentType: 'image/png', body: png })
  })
  // Cover nur während dieses Tests setzen, damit andere Tests nichts aus dem Netz laden.
  const setCover = (url: string) =>
    execFileSync('psql', [db, '-q', '-c', `UPDATE collection_items SET cover_url = '${url}', thumb_url = '${url}' WHERE title = 'Album 3'`])
  setCover('https://i.discogs.com/test/cover.png')
  try {
    await page.goto('/')
    await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
    await page.locator('.search-box input').fill('Album 3')
    const img = page.locator('img[src^="https://i.discogs.com/"]').first()
    await expect(img).toBeVisible()
    await expect.poll(() => img.evaluate((el) => (el as HTMLImageElement).naturalWidth)).toBeGreaterThan(0)
    expect(coverRequests).toBeGreaterThan(0)
    for (const key of ['nav.wantlist', 'nav.stats', 'nav.settings', 'nav.collection'] as const) {
      await page.locator(nav(key)).click()
      await page.waitForTimeout(300)
    }
  } finally {
    setCover('')
  }
  expect(csp, csp.join('\n')).toEqual([])
})

test('Scanner mit Kamera ohne CSP-Verstoß', async ({ page, context }) => {
  const csp = watchCSP(context)
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await page.locator(nav('nav.scanAdd')).click()
  const video = page.locator('video').first()
  await expect(video).toBeVisible({ timeout: 15_000 })
  await expect.poll(() => video.evaluate((v) => (v as HTMLVideoElement).readyState), { timeout: 15_000 }).toBeGreaterThanOrEqual(2)
  expect(csp, csp.join('\n')).toEqual([])
})

test('Teilen der Sicherung ohne CSP-Verstoß', async ({ page, context }) => {
  const csp = watchCSP(context)
  // Chromium unter Linux hat kein Teilen-Menü: navigator.share nachbilden.
  await context.addInitScript(() => {
    const w = window as unknown as { __shared: number }
    w.__shared = 0
    Object.defineProperty(navigator, 'canShare', { value: () => true, configurable: true })
    Object.defineProperty(navigator, 'share', {
      value: async (d: { files?: File[] }) => {
        w.__shared = d.files?.length || 0
      },
      configurable: true,
    })
  })
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await page.locator(nav('nav.settings')).click()
  await page.getByRole('button', { name: tx('backup.exportCsv') }).click()
  await page.getByRole('button', { name: tx('backup.share') }).click()
  await expect.poll(() => page.evaluate(() => (window as unknown as { __shared: number }).__shared)).toBe(1)
  expect(csp, csp.join('\n')).toEqual([])
})

test('Wertliste ohne CSP-Verstoß', async ({ page, context }) => {
  const csp = watchCSP(context)
  await page.goto('/')
  await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
  await page.locator(nav('nav.stats')).click()
  const [popup] = await Promise.all([
    context.waitForEvent('page'),
    page.getByRole('button', { name: tx('stats.insurance') }).click(),
  ])
  await expect(popup.locator('.print-btn')).toBeVisible()
  await expect(popup.locator('h1, h2').first()).toContainText('aside')
  expect(csp, csp.join('\n')).toEqual([])
})

// Mit aktivem Service Worker (main.tsx registriert ihn nur unter https, hier
// ausdrücklich auf localhost): Cover von Discogs, Detailansicht, Hinzufügen
// mit Scanner und Wertliste.
test('Service Worker aktiv: Cover, Detail, Scanner, Wertliste', async ({ page, context }) => {
  const csp = watchCSP(context)
  await context.route('https://i.discogs.com/**', (route) => route.fulfill({ status: 200, contentType: 'image/png', body: png }))
  const setCover = (url: string) =>
    execFileSync('psql', [db, '-q', '-c', `UPDATE collection_items SET cover_url = '${url}', thumb_url = '${url}' WHERE title = 'Album 3'`])
  setCover('https://i.discogs.com/test/sw-cover.png')
  try {
    await page.goto('/')
    await page.evaluate(async () => {
      await navigator.serviceWorker.register('/sw.js')
      await navigator.serviceWorker.ready
    })
    await page.reload()
    await expect.poll(() => page.evaluate(() => Boolean(navigator.serviceWorker.controller))).toBe(true)
    await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })

    const loaded = (sel: ReturnType<typeof page.locator>) =>
      expect.poll(() => sel.evaluate((el) => (el as HTMLImageElement).naturalWidth), { timeout: 10_000 }).toBeGreaterThan(0)

    // Sammlung
    await page.locator('.search-box input').fill('Album 3')
    const listImg = page.locator('img[src^="https://i.discogs.com/"]').first()
    await expect(listImg).toBeVisible()
    await loaded(listImg)

    // Detailansicht
    await page.locator('.record-title', { hasText: 'Album 3' }).first().click()
    const detailImg = page.locator('.modal-panel img[src^="https://i.discogs.com/"]').first()
    await expect(detailImg).toBeVisible()
    await loaded(detailImg)
    await page.keyboard.press('Escape')
    await page.goto('/')
    await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })

    // Hinzufügen mit Scanner
    await page.locator(nav('nav.scanAdd')).click()
    const video = page.locator('video').first()
    await expect(video).toBeVisible({ timeout: 15_000 })
    await expect.poll(() => video.evaluate((v) => (v as HTMLVideoElement).readyState), { timeout: 15_000 }).toBeGreaterThanOrEqual(2)
    await page.goto('/')
    await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })

    // Wertliste
    await page.locator(nav('nav.stats')).click()
    const [popup] = await Promise.all([context.waitForEvent('page'), page.getByRole('button', { name: tx('stats.insurance') }).click()])
    await expect(popup.locator('.print-btn')).toBeVisible()
  } finally {
    setCover('')
  }
  expect(csp, csp.join('\n')).toEqual([])
})
