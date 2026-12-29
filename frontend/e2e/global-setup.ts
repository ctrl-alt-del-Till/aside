import { request, type FullConfig } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { writeFileSync } from 'node:fs'

// Je Server zwei Konten (Deutsch und Englisch), nachgebautes Discogs verbinden,
// Vorschau bestätigen. Registrieren lässt sich nur das erste Konto; das zweite
// legt das Setup direkt in der Testdatenbank an (gleiches Passwort).
// Server 1 läuft mit DISCOGS_WRITE_MODE=off, Server 2 im Probelauf (dry-run).
export default async function globalSetup(config: FullConfig) {
  const db = process.env.E2E_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_test?sslmode=disable'
  const dbDry = process.env.E2E_DRY_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_dry_test?sslmode=disable'
  for (const d of [db, dbDry]) {
    const name = new URL(d.replace(/^postgres(ql)?:/, 'http:')).pathname.slice(1)
    if (!name.endsWith('_test')) throw new Error(`Abbruch: E2E-Datenbank ${name} endet nicht auf _test`)
  }
  await setupServer(config.projects[0].use.baseURL as string, db, '')
  const dry = config.projects.find((p) => p.name.startsWith('dryrun-'))
  if (dry) await setupServer(dry.use.baseURL as string, dbDry, 'dry-')
}

async function setupServer(baseURL: string, db: string, prefix: string) {
  const origin = new URL(baseURL).origin
  const password = 'e2e-passwort-123'
  const stamp = Date.now()
  const emails = { de: `e2e-${prefix}de-${stamp}@example.invalid`, en: `e2e-${prefix}en-${stamp}@example.invalid` }

  const first = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: origin } })
  const reg = await first.post('/api/auth/register', {
    data: { email: emails.de, username: 'e2e-de', password, currency: 'EUR', locale: 'de' },
  })
  if (!reg.ok()) throw new Error(`Registrierung (${baseURL}): ${reg.status()} ${await reg.text()}`)
  await first.dispose()
  execFileSync('psql', [db, '-v', 'ON_ERROR_STOP=1', '-q', '-c',
    `INSERT INTO users (email, email_verified, username, password_hash, currency, locale)
     SELECT '${emails.en}', TRUE, 'e2e-en', password_hash, currency, 'en' FROM users WHERE email = '${emails.de}'`])

  for (const locale of ['de', 'en'] as const) {
    const api = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: origin } })
    const login = await api.post('/api/auth/login', { data: { email: emails[locale], password } })
    if (!login.ok()) throw new Error(`Anmeldung: ${login.status()} ${await login.text()}`)

    const prof = await api.put('/api/auth/profile', { data: { discogs_personal_token: 'e2e-token' } })
    if (!prof.ok()) throw new Error(`Discogs verbinden: ${prof.status()} ${await prof.text()}`)

    const prev = await api.post('/api/discogs/sync/preview', { data: { mode: 'sync' } })
    if (!prev.ok()) throw new Error(`Vorschau: ${prev.status()} ${await prev.text()}`)
    let job: { id: string; phase: string; fingerprint?: string } | undefined
    for (let i = 0; i < 120; i++) {
      const st = await (await api.get('/api/discogs/sync/status')).json()
      job = st.job
      if (job && (job.phase === 'vorschau' || job.phase === 'fehler')) break
      await new Promise((r) => setTimeout(r, 500))
    }
    if (!job || job.phase !== 'vorschau') throw new Error(`Vorschau nicht fertig: ${JSON.stringify(job)}`)
    const apply = await api.post('/api/discogs/sync/apply', { data: { job_id: job.id, fingerprint: job.fingerprint } })
    if (!apply.ok()) throw new Error(`Übernehmen: ${apply.status()} ${await apply.text()}`)

    const state = await api.storageState()
    writeFileSync(
      new URL(`./.auth-${prefix}${locale}.json`, import.meta.url),
      JSON.stringify({ cookies: state.cookies, origins: [{ origin: baseURL, localStorage: [{ name: 'aside.locale', value: locale }] }] }),
    )
    await api.dispose()
  }
}
