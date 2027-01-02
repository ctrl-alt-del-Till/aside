import { expect, test, type Page } from '@playwright/test'
import { tx } from './lang'
import { expectNoHorizontalScroll } from './width'

// Neue Optik, O1a: Bausteine (Testseite /?bausteine) in dunkel und hell,
// Blatt von unten (Fokus, Esc, Hintergrund, Zurück, Scrollsperre, Tastatur),
// untere Leiste und Seitenleiste. Hell ist in der App noch gesperrt; die
// Testseite schaltet es nur für diese Prüfungen ein.

async function shot(page: Page, name: string) {
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-${name}.png`, fullPage: false })
}

type Scheme = 'dark' | 'light'

// Farbübergänge abschalten, damit der Kontrast nach dem Umschalten sofort stimmt.
async function noTransitions(page: Page) {
  await page.addStyleTag({ content: '*, *::before, *::after { transition: none !important; }' })
}

async function setScheme(page: Page, scheme: Scheme) {
  await page.getByTestId('gallery-scheme').getByRole('radio', { name: tx(scheme === 'dark' ? 'theme.dark' : 'theme.light') }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', scheme)
}

// Kontrast jedes sichtbaren Texts (WCAG, mindestens 4,5:1) gegen seinen
// tatsächlichen Hintergrund (halbtransparente Ebenen verrechnet). Deaktivierte
// Elemente sind ausgenommen (WCAG 1.4.3).
async function lowContrast(page: Page, root = 'body'): Promise<string[]> {
  return page.evaluate((sel) => {
    type RGBA = [number, number, number, number]
    const parse = (c: string): RGBA => {
      const m = c.match(/rgba?\(([^)]+)\)/)
      if (!m) return [0, 0, 0, 0]
      const p = m[1].split(/[ ,/]+/).filter(Boolean).map(Number)
      return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1]
    }
    const over = (top: RGBA, bottom: RGBA): RGBA => {
      const a = top[3] + bottom[3] * (1 - top[3])
      if (a === 0) return [0, 0, 0, 0]
      const mix = (i: number) => (top[i] * top[3] + bottom[i] * bottom[3] * (1 - top[3])) / a
      return [mix(0), mix(1), mix(2), a]
    }
    const lum = (c: RGBA) => {
      const f = (v: number) => {
        v /= 255
        return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
      }
      return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2])
    }
    const background = (el: Element): RGBA => {
      const layers: RGBA[] = []
      for (let e: Element | null = el; e; e = e.parentElement) layers.push(parse(getComputedStyle(e).backgroundColor))
      let bg: RGBA = [255, 255, 255, 1]
      for (let i = layers.length - 1; i >= 0; i--) bg = over(layers[i], bg)
      return bg
    }
    const out: string[] = []
    const rootEl = document.querySelector(sel)
    if (!rootEl) return ['Wurzel fehlt']
    for (const el of Array.from(rootEl.querySelectorAll('*'))) {
      const own = Array.from(el.childNodes).some((n) => n.nodeType === 3 && n.textContent!.trim())
      if (!own) continue
      const r = el.getBoundingClientRect()
      const cs = getComputedStyle(el)
      if (r.width === 0 || r.height === 0 || cs.visibility === 'hidden') continue
      if ((el as HTMLButtonElement).disabled || el.closest('[disabled],[aria-disabled="true"]')) continue
      const bg = background(el)
      const fg = over(parse(cs.color), bg)
      const l1 = lum(fg)
      const l2 = lum(bg)
      const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05)
      if (ratio < 4.5) out.push(`${el.tagName.toLowerCase()}.${(el as HTMLElement).className} „${el.textContent!.trim().slice(0, 30)}“ ${ratio.toFixed(2)}`)
    }
    return out
  }, root)
}

// Tippflächen (Schaltflächen, Schalter, Links) mindestens 44 × 44 px;
// Schaltflächen ohne sichtbaren Text brauchen ein aria-label.
async function tapProblems(page: Page, root = 'body'): Promise<string[]> {
  return page.evaluate((sel) => {
    const out: string[] = []
    const rootEl = document.querySelector(sel)
    if (!rootEl) return ['Wurzel fehlt']
    for (const el of Array.from(rootEl.querySelectorAll('button, a[href], [role="switch"], [role="radio"]'))) {
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0) continue
      const name = el.getAttribute('aria-label') || el.getAttribute('aria-labelledby') || el.textContent!.trim()
      if (!name) out.push(`${el.tagName.toLowerCase()}.${el.className}: ohne Namen`)
      // Chip-Körper: sichtbar 34 px, Tippfläche per ::after auf 44 px erweitert
      const extra = el.classList.contains('ui-chip-body') ? 10 : 0
      if (r.height + extra < 43.5 || r.width < 43.5) out.push(`${el.tagName.toLowerCase()}.${el.className} „${name.slice(0, 20)}“ ${Math.round(r.width)}×${Math.round(r.height)}`)
    }
    return out
  }, root)
}

test.describe('Bausteine', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/?bausteine')
    await expect(page.getByTestId('gallery')).toBeVisible({ timeout: 20_000 })
    await noTransitions(page)
  })

  for (const scheme of ['dark', 'light'] as const) {
    test(`Bausteine ${scheme}: Kontrast, Tippflächen, Namen, Breite`, async ({ page }) => {
      await setScheme(page, scheme)
      await page.getByTestId('gallery-switch').click()
      await page.getByTestId('gallery-show-notice').click()
      await expect(page.getByTestId('gallery-notice')).toBeVisible()
      expect(await lowContrast(page)).toEqual([])
      expect(await tapProblems(page)).toEqual([])
      await expectNoHorizontalScroll(page)
      await shot(page, `o1a-bausteine-${scheme}`)

      await page.getByTestId('gallery-open-sheet').click()
      const sheet = page.getByTestId('gallery-sheet')
      await expect(sheet).toBeVisible()
      expect(await lowContrast(page, '[data-testid="gallery-sheet"]')).toEqual([])
      expect(await tapProblems(page, '[data-testid="gallery-sheet"]')).toEqual([])
      await expectNoHorizontalScroll(page)
      await shot(page, `o1a-blatt-${scheme}`)
    })
  }

  test('Schalter, Segmentwahl und Chip: Zustand und Bedienung', async ({ page }) => {
    const sw = page.getByTestId('gallery-switch')
    await expect(sw).toHaveAttribute('role', 'switch')
    await expect(sw).toHaveAttribute('aria-checked', 'false')
    await sw.click()
    await expect(sw).toHaveAttribute('aria-checked', 'true')

    const seg = page.getByTestId('gallery-scheme')
    const dark = seg.getByRole('radio', { name: tx('theme.dark') })
    await expect(dark).toHaveAttribute('aria-checked', 'true')
    await dark.focus()
    await page.keyboard.press('ArrowRight')
    await expect(seg.getByRole('radio', { name: tx('theme.light') })).toHaveAttribute('aria-checked', 'true')
    await expect(seg.getByRole('radio', { name: tx('theme.light') })).toBeFocused()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')

    // Chip-Zeile einzeilig und seitlich scrollbar, Entfernen per x
    const row = page.getByTestId('gallery-chips')
    const rowBox = await row.boundingBox()
    expect(rowBox!.height).toBeLessThan(50)
    const remove = page.getByRole('button', { name: tx('ui.chipRemove', { label: tx('filters.signed') }) })
    await remove.click()
    await expect(remove).toHaveCount(0)
    await expect(page.getByRole('button', { name: tx('ui.chipRemove', { label: tx('media.vinyl') }) })).toBeVisible()
  })

  test('Blatt: Fokus bleibt im Blatt, Esc schließt, Fokus zurück', async ({ page }) => {
    const opener = page.getByTestId('gallery-open-sheet')
    await opener.click()
    const sheet = page.getByTestId('gallery-sheet')
    await expect(sheet).toBeVisible()
    await expect(sheet).toHaveAttribute('role', 'dialog')
    await expect(sheet).toHaveAttribute('aria-modal', 'true')
    await expect(page.getByTestId('gallery-field-top')).toBeFocused()
    // Tab und Umschalt+Tab laufen im Blatt im Kreis
    for (let i = 0; i < 20; i++) {
      await page.keyboard.press('Tab')
      expect(await sheet.evaluate((el) => el.contains(document.activeElement))).toBe(true)
    }
    for (let i = 0; i < 5; i++) {
      await page.keyboard.press('Shift+Tab')
      expect(await sheet.evaluate((el) => el.contains(document.activeElement))).toBe(true)
    }
    await page.keyboard.press('Escape')
    await expect(sheet).toHaveCount(0)
    await expect(opener).toBeFocused()
  })

  test('Blatt: Hintergrund, Schließen-Knopf und Zurück schließen es, die Seite bleibt', async ({ page }) => {
    const url = page.url()
    const sheet = page.getByTestId('gallery-sheet')

    await page.getByTestId('gallery-open-sheet').click()
    await expect(sheet).toBeVisible()
    await page.getByTestId('gallery-sheet-backdrop').click({ position: { x: 20, y: 4 } })
    await expect(sheet).toHaveCount(0)

    await page.getByTestId('gallery-open-sheet').click()
    await sheet.getByRole('button', { name: tx('common.close') }).click()
    await expect(sheet).toHaveCount(0)

    await page.getByTestId('gallery-open-sheet').click()
    await expect(sheet).toBeVisible()
    await page.goBack()
    await expect(sheet).toHaveCount(0)
    await expect(page.getByTestId('gallery')).toBeVisible()
    expect(page.url()).toBe(url)

    // Kein übrig gebliebener History-Eintrag: erneut öffnen, per Knopf
    // schließen, dann führt Zurück nicht mehr zu einem Blatt-Eintrag
    const depth = await page.evaluate(() => window.history.length)
    await page.getByTestId('gallery-open-sheet').click()
    await sheet.getByRole('button', { name: tx('common.done') }).click()
    await expect(sheet).toHaveCount(0)
    await expect.poll(() => page.evaluate(() => (window.history.state as { asideSheet?: string } | null)?.asideSheet ?? null)).toBeNull()
    expect(await page.evaluate(() => window.history.length)).toBeGreaterThanOrEqual(depth)
  })

  test('Blatt: Inhalt dahinter scrollt nicht mit, Scrollposition bleibt', async ({ page }) => {
    await page.evaluate(() => window.scrollTo(0, 400))
    await expect.poll(() => page.evaluate(() => Math.round(window.scrollY))).toBe(400)
    await page.getByTestId('gallery-open-sheet').evaluate((el) => (el as HTMLElement).click())
    const sheet = page.getByTestId('gallery-sheet')
    await expect(sheet).toBeVisible()
    // Scrollen der Seite bewegt den Inhalt dahinter nicht (mobiles WebKit kennt
    // kein Mausrad, daher per scrollBy in allen Engines gleich)
    const filler = page.getByTestId('gallery-filler')
    const before = (await filler.boundingBox())!.y
    await page.evaluate(() => window.scrollBy(0, 600))
    await page.waitForTimeout(200)
    expect((await filler.boundingBox())!.y).toBe(before)
    const locked = await page.evaluate(() => ({
      overflow: document.body.style.overflow,
      position: document.body.style.position,
      top: document.body.style.top,
    }))
    expect(locked).toEqual({ overflow: 'hidden', position: 'fixed', top: '-400px' })
    await page.keyboard.press('Escape')
    await expect(sheet).toHaveCount(0)
    await expect.poll(() => page.evaluate(() => Math.round(window.scrollY))).toBe(400)
    expect(await page.evaluate(() => document.body.style.position)).toBe('')
  })

  test('Blatt: Tastatur verdeckt kein Feld (kleiner sichtbarer Bereich)', async ({ page }) => {
    const full = page.viewportSize()!
    await page.getByTestId('gallery-open-sheet').click()
    // Sichtbarer Bereich wie mit eingeblendeter Bildschirmtastatur
    await page.setViewportSize({ width: full.width, height: 380 })
    const field = page.getByTestId('gallery-field-bottom')
    await field.focus()
    await page.waitForTimeout(500)
    const pos = await field.evaluate((el) => {
      const r = el.getBoundingClientRect()
      const vv = window.visualViewport!
      return { top: r.top, bottom: r.bottom, vTop: vv.offsetTop, vBottom: vv.offsetTop + vv.height }
    })
    expect(pos.top).toBeGreaterThanOrEqual(pos.vTop)
    expect(pos.bottom).toBeLessThanOrEqual(pos.vBottom)
    // Kopf mit Schließen-Knopf bleibt erreichbar
    const close = page.getByTestId('gallery-sheet').getByRole('button', { name: tx('common.close') })
    const box = await close.boundingBox()
    expect(box!.y).toBeGreaterThanOrEqual(0)
    await page.setViewportSize(full)
  })

  test('Hinweis mit Rückgängig: über der Leiste, Aktion und Schließen', async ({ page }) => {
    await page.getByTestId('gallery-show-notice').click()
    const notice = page.getByTestId('gallery-notice')
    await expect(notice).toBeVisible()
    await expect(notice).toHaveAttribute('role', 'status')
    const box = await notice.boundingBox()
    expect(box!.y + box!.height).toBeLessThanOrEqual(page.viewportSize()!.height - 64)
    await notice.getByRole('button', { name: tx('cf.undo') }).click()
    await expect(notice).toHaveCount(0)
    await page.getByTestId('gallery-show-notice').click()
    await notice.getByRole('button', { name: tx('common.close') }).click()
    await expect(notice).toHaveCount(0)
  })
})

test.describe('Leiste', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/')
    await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
    await noTransitions(page)
  })

  test('Leiste: dunkel, hell noch gesperrt, auch bei hellem Gerät', async ({ page }) => {
    await page.emulateMedia({ colorScheme: 'light' })
    await page.reload()
    await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await expect(page.getByRole('radio', { name: tx('theme.light') })).toHaveCount(0)
  })

  for (const scheme of ['dark', 'light'] as const) {
    test(`Leiste ${scheme}: Symbole mit Namen, 44 px, aktiv markiert, Kontrast`, async ({ page }) => {
      await page.evaluate((s) => (document.documentElement.dataset.theme = s), scheme)
      const nav = page.locator('nav.bottom-nav')
      await expect(nav).toBeVisible()
      await expect(nav).toHaveAttribute('aria-label', tx('nav.main'))
      for (const key of ['nav.collection', 'nav.wantlist', 'nav.scanAdd', 'nav.stats', 'nav.settings'] as const) {
        await expect(nav.locator(`button[aria-label="${tx(key)}"]`)).toBeVisible()
      }
      await expect(nav.locator(`button[aria-label="${tx('nav.collection')}"]`)).toHaveAttribute('aria-current', 'page')
      // Beschriftung standardmäßig aus (Anzeige-Einstellung kommt mit O1b)
      await expect(nav.locator('.nav-label').first()).toBeHidden()
      expect(await tapProblems(page, 'nav.bottom-nav')).toEqual([])
      expect(await lowContrast(page, 'nav.bottom-nav')).toEqual([])
      // Leiste liegt innerhalb des Bildschirms und über dem unteren Rand
      const box = await nav.boundingBox()
      expect(box!.y + box!.height).toBeLessThanOrEqual(page.viewportSize()!.height + 1)
      await nav.locator(`button[aria-label="${tx('nav.wantlist')}"]`).click()
      await expect(nav.locator(`button[aria-label="${tx('nav.wantlist')}"]`)).toHaveAttribute('aria-current', 'page')
      await expectNoHorizontalScroll(page)
      await shot(page, `o1a-leiste-${scheme}`)
    })
  }
})

test.describe('Seitenleiste ab 900 px', () => {
  test.use({ viewport: { width: 1024, height: 768 }, isMobile: false, hasTouch: false })

  test('Seitenleiste: sichtbar statt unterer Leiste, 44 px, Kontrast', async ({ page }) => {
    await page.goto('/')
    await expect(page.locator('.record-title').first()).toBeVisible({ timeout: 20_000 })
    await noTransitions(page)
    const side = page.locator('aside.sidebar')
    await expect(side).toBeVisible()
    await expect(page.locator('nav.bottom-nav')).toBeHidden()
    await expect(side.getByRole('button', { name: tx('nav.collection') })).toHaveAttribute('aria-current', 'page')
    expect(await tapProblems(page, 'aside.sidebar')).toEqual([])
    for (const scheme of ['dark', 'light'] as const) {
      await page.evaluate((s) => (document.documentElement.dataset.theme = s), scheme)
      expect(await lowContrast(page, 'aside.sidebar')).toEqual([])
    }
    await page.evaluate(() => (document.documentElement.dataset.theme = 'dark'))
    await side.getByRole('button', { name: tx('nav.settings') }).click()
    await expect(side.getByRole('button', { name: tx('nav.settings') })).toHaveAttribute('aria-current', 'page')
    await shot(page, 'o1a-seitenleiste')
  })
})
