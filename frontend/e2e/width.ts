import { expect, type Page } from '@playwright/test'

// Kein waagerechtes Scrollen: Breite der Seite gegen die feste Breite des
// Projekts (375 oder 390 px). Nicht gegen window.innerWidth: Mit isMobile
// wächst innerWidth mit überbreitem Inhalt mit, die Prüfung würde dann nie
// scheitern.
export async function expectNoHorizontalScroll(page: Page) {
  const width = page.viewportSize()!.width
  const m = await page.evaluate((w) => ({
    doc: document.documentElement.scrollWidth,
    body: document.body.scrollWidth,
    widest: Array.from(document.querySelectorAll('body *'))
      .map((el) => ({ el, r: el.getBoundingClientRect() }))
      .filter(({ r }) => r.right > w + 1 && r.width > 0)
      .slice(0, 5)
      .map(({ el, r }) => `${el.tagName.toLowerCase()}.${(el as HTMLElement).className?.toString().slice(0, 40)} rechts=${Math.round(r.right)}`),
  }), width)
  expect(m.doc, `Seite breiter als ${width}px: ${m.widest.join('; ')}`).toBeLessThanOrEqual(width)
  expect(m.body, `Body breiter als ${width}px: ${m.widest.join('; ')}`).toBeLessThanOrEqual(width)
}
