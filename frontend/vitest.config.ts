import { defineConfig } from 'vitest/config'

// Nur Unit-Tests; Browsertests laufen mit Playwright (e2e/).
export default defineConfig({
  test: { include: ['tests/**/*.test.ts'] },
})
