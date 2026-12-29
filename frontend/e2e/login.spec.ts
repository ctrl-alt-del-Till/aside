import { expect, test } from '@playwright/test'
import { tx } from './lang'

// Anmeldeseite: deutscher Browser Deutsch, alle anderen Englisch; Sprache wählbar.
test.use({ storageState: { cookies: [], origins: [] } })

for (const [browser, expected] of [
  ['de-DE', 'de'],
  ['de-AT', 'de'],
  ['en-GB', 'en'],
  ['fr-FR', 'en'],
] as const) {
  test(`Anmeldeseite mit Browsersprache ${browser}`, async ({ browser: b }) => {
    const ctx = await b.newContext({ locale: browser, storageState: { cookies: [], origins: [] }, baseURL: test.info().project.use.baseURL })
    const page = await ctx.newPage()
    await page.goto('/')
    await expect(page.locator('html')).toHaveAttribute('lang', expected)
    await expect(page.getByRole('button', { name: tx('auth.signIn', {}, expected) }).first()).toBeVisible()
    await ctx.close()
  })
}

test('Anmeldeseite: Sprache umschalten', async ({ page }) => {
  await page.goto('/')
  const start = (await page.locator('html').getAttribute('lang')) as 'de' | 'en'
  const other = start === 'de' ? 'en' : 'de'
  await page.getByRole('button', { name: tx(other === 'de' ? 'lang.de' : 'lang.en', {}, other) }).click()
  await expect(page.locator('html')).toHaveAttribute('lang', other)
  await expect(page.getByRole('button', { name: tx('auth.signIn', {}, other) }).first()).toBeVisible()
  await page.screenshot({ path: `e2e/screenshots/${test.info().project.name}-anmeldung.png` })
})

test('Link zum Zurücksetzen: Token verschwindet aus der Adresszeile', async ({ page }) => {
  await page.goto('/?reset_token=abc123&x=1')
  await expect(page.locator('input[type="password"]').first()).toBeVisible()
  await expect.poll(() => page.url()).not.toContain('reset_token')
  expect(page.url()).toContain('x=1')
})
