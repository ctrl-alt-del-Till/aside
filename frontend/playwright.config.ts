import { defineConfig } from '@playwright/test'

// Browsertests für iPhone-Breiten gegen den nachgebauten Discogs-Server
// (backend/cmd/fakediscogs). Nie gegen das echte Discogs-Konto.
// Datenbank: E2E_DATABASE_URL, der Name muss auf _test enden.
const db = process.env.E2E_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_test?sslmode=disable'
const tmp = process.env.E2E_TMP || '/tmp/aside-e2e'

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
  projects: (['de', 'en'] as const).flatMap((lang) => [
    {
      name: `iphone-375-${lang}`,
      use: { viewport: { width: 375, height: 812 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true, locale: lang === 'de' ? 'de-DE' : 'en-GB', storageState: `./e2e/.auth-${lang}.json` },
    },
    {
      name: `iphone-390-${lang}`,
      use: { viewport: { width: 390, height: 844 }, deviceScaleFactor: 3, isMobile: true, hasTouch: true, locale: lang === 'de' ? 'de-DE' : 'en-GB', storageState: `./e2e/.auth-${lang}.json` },
    },
  ]),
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
      env: {
        PORT: '18092',
        DATABASE_URL: db,
        JWT_SECRET: 'e'.repeat(40),
        ENCRYPTION_KEY: '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef',
        STATIC_DIR: '../frontend/dist',
        UPLOADS_DIR: `${tmp}/uploads`,
        BACKUP_DIR: `${tmp}/backups`,
        DISCOGS_API_BASE: 'http://127.0.0.1:18093',
        DISCOGS_WRITE_MODE: 'off',
        DISCOGS_PERSONAL_TOKEN: '',
        DISCOGS_CONSUMER_KEY: '',
        DISCOGS_CONSUMER_SECRET: '',
        SMTP_HOST: '',
        APP_BASE_URL: 'http://127.0.0.1:18092',
        ALLOWED_ORIGINS: '',
        TRUSTED_PROXIES: '',
      },
    },
  ],
})
