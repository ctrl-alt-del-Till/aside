import { defineConfig } from '@playwright/test'

// Browsertests für iPhone-Breiten gegen den nachgebauten Discogs-Server
// (backend/cmd/fakediscogs). Nie gegen das echte Discogs-Konto.
// Datenbank: E2E_DATABASE_URL, der Name muss auf _test enden.
const db = process.env.E2E_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_test?sslmode=disable'
const tmp = process.env.E2E_TMP || '/tmp/aside-e2e'
// Zweiter Server im Probelauf (DISCOGS_WRITE_MODE=dry-run) mit eigener Datenbank.
const dbDry = process.env.E2E_DRY_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_dry_test?sslmode=disable'
// Testschlüssel (64 Hex-Zeichen), nur für die Browsertests.
const testKey = Array.from({ length: 64 }, (_, i) => (i % 16).toString(16)).join('')
const appEnv = (port: string, database: string, mode: string, dir: string) => ({
  PORT: port,
  DATABASE_URL: database,
  JWT_SECRET: 'e'.repeat(40),
  ENCRYPTION_KEY: testKey,
  STATIC_DIR: '../frontend/dist',
  UPLOADS_DIR: `${dir}/uploads`,
  BACKUP_DIR: `${dir}/backups`,
  DISCOGS_API_BASE: 'http://127.0.0.1:18093',
  DISCOGS_WRITE_MODE: mode,
  DISCOGS_PERSONAL_TOKEN: '',
  DISCOGS_CONSUMER_KEY: '',
  DISCOGS_CONSUMER_SECRET: '',
  SMTP_HOST: '',
  APP_BASE_URL: `http://127.0.0.1:${port}`,
  ALLOWED_ORIGINS: '',
  TRUSTED_PROXIES: '',
})

export default defineConfig({
  testDir: './e2e',
  outputDir: './e2e/test-results',
  timeout: 60_000,
  workers: 1,
  reporter: [['list'], ['html', { open: 'never', outputFolder: 'e2e/report' }]],
  globalSetup: './e2e/global-setup.ts',
  use: {
    baseURL: 'http://127.0.0.1:18092',
    trace: 'retain-on-failure',
    // Kamera für den Scanner: Chromium liefert ein Testbild statt einer echten Kamera.
    permissions: ['camera'],
    launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] },
  },
  // Je Breite beide Sprachen: eigenes Konto mit Sprache im Konto, passende Browsersprache.
  projects: [
    ...(['de', 'en'] as const).flatMap((lang) => [
    {
      name: `iphone-375-${lang}`,
      testIgnore: /outbox\.spec\.ts/,
      use: { viewport: { width: 375, height: 812 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true, locale: lang === 'de' ? 'de-DE' : 'en-GB', storageState: `./e2e/.auth-${lang}.json` },
    },
    {
      name: `iphone-390-${lang}`,
      testIgnore: /outbox\.spec\.ts/,
      use: { viewport: { width: 390, height: 844 }, deviceScaleFactor: 3, isMobile: true, hasTouch: true, locale: lang === 'de' ? 'de-DE' : 'en-GB', storageState: `./e2e/.auth-${lang}.json` },
    },
    ]),
    // WebKit (Engine von Safari) für Suche, Breite und Bausteine, ohne Kamera. Braucht
    // Systembibliotheken (`npx playwright install --with-deps webkit`), daher
    // nur in CI oder mit E2E_WEBKIT=1.
    ...(process.env.CI || process.env.E2E_WEBKIT
      ? (['de', 'en'] as const).map((lang) => ({
          name: `webkit-390-${lang}`,
          testMatch: /(search5a|mobile|ui-o1a)\.spec\.ts/,
          grep: /Breite|Seite |Suche|Bausteine|Blatt|Leiste|Hinweis|Schalter/,
          use: {
            browserName: 'webkit' as const,
            viewport: { width: 390, height: 844 },
            deviceScaleFactor: 3,
            isMobile: true,
            hasTouch: true,
            locale: lang === 'de' ? 'de-DE' : 'en-GB',
            storageState: `./e2e/.auth-${lang}.json`,
            permissions: [],
            launchOptions: { args: [] },
          },
        }))
      : []),
    // Probelauf: Warteschlange zu Discogs, eigenes Konto auf dem zweiten Server.
    ...(['de', 'en'] as const).map((lang) => ({
      name: `dryrun-390-${lang}`,
      testMatch: /outbox\.spec\.ts/,
      use: { baseURL: 'http://127.0.0.1:18094', viewport: { width: 390, height: 844 }, deviceScaleFactor: 3, isMobile: true, hasTouch: true, locale: lang === 'de' ? 'de-DE' : 'en-GB', storageState: `./e2e/.auth-dry-${lang}.json` },
    })),
  ],
  webServer: [
    {
      command: 'go run ./cmd/fakediscogs -addr 127.0.0.1:18093',
      cwd: '../backend',
      url: 'http://127.0.0.1:18093/health',
      reuseExistingServer: !process.env.CI,
      timeout: 180_000,
    },
    {
      command: 'go run .',
      cwd: '../backend',
      url: 'http://127.0.0.1:18092/api/health',
      reuseExistingServer: !process.env.CI,
      timeout: 180_000,
      env: appEnv('18092', db, 'off', tmp),
    },
    {
      command: 'go run .',
      cwd: '../backend',
      url: 'http://127.0.0.1:18094/api/health',
      reuseExistingServer: !process.env.CI,
      timeout: 180_000,
      env: appEnv('18094', dbDry, 'dry-run', `${tmp}-dry`),
    },
  ],
})
