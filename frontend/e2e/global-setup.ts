import { request, type FullConfig } from '@playwright/test'
import { writeFileSync } from 'node:fs'

// Je Sprache ein Konto anlegen, nachgebautes Discogs verbinden, Vorschau bestätigen.
export default async function globalSetup(config: FullConfig) {
  const db = process.env.E2E_DATABASE_URL || 'postgres://aside@localhost:55432/aside_e2e_test?sslmode=disable'
  const name = new URL(db.replace(/^postgres(ql)?:/, 'http:')).pathname.slice(1)
  if (!name.endsWith('_test')) throw new Error(`Abbruch: E2E-Datenbank ${name} endet nicht auf _test`)

  const baseURL = config.projects[0].use.baseURL as string
  const api = await request.newContext({ baseURL })
  for (const locale of ['de', 'en'] as const) {
    const email = `e2e-${locale}-${Date.now()}@example.invalid`
    const reg = await api.post('/api/auth/register', {
      data: { email, username: `e2e-${locale}`, password: 'e2e-passwort-123', currency: 'EUR', locale },
    })
    if (!reg.ok()) throw new Error(`Registrierung: ${reg.status()} ${await reg.text()}`)
    const { token } = await reg.json()
    const headers = { Authorization: `Bearer ${token}` }

    const prof = await api.put('/api/auth/profile', { headers, data: { discogs_personal_token: 'e2e-token' } })
    if (!prof.ok()) throw new Error(`Discogs verbinden: ${prof.status()} ${await prof.text()}`)

    const prev = await api.post('/api/discogs/sync/preview', { headers, data: { mode: 'sync' } })
    if (!prev.ok()) throw new Error(`Vorschau: ${prev.status()} ${await prev.text()}`)
    let job: { id: string; phase: string; fingerprint?: string } | undefined
    for (let i = 0; i < 120; i++) {
      const st = await (await api.get('/api/discogs/sync/status', { headers })).json()
      job = st.job
      if (job && (job.phase === 'vorschau' || job.phase === 'fehler')) break
      await new Promise((r) => setTimeout(r, 500))
    }
    if (!job || job.phase !== 'vorschau') throw new Error(`Vorschau nicht fertig: ${JSON.stringify(job)}`)
    const apply = await api.post('/api/discogs/sync/apply', { headers, data: { job_id: job.id, fingerprint: job.fingerprint } })
    if (!apply.ok()) throw new Error(`Übernehmen: ${apply.status()} ${await apply.text()}`)

    writeFileSync(
      new URL(`./.auth-${locale}.json`, import.meta.url),
      JSON.stringify({
        cookies: [],
        origins: [{ origin: baseURL, localStorage: [{ name: 'vv_auth_token', value: token }, { name: 'aside.locale', value: locale }] }],
      }),
    )
  }
  await api.dispose()
}
