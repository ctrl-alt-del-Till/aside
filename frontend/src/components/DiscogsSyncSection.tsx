import { CSSProperties, ReactNode, useCallback, useEffect, useState } from 'react'
import { AlertTriangle, ExternalLink, RefreshCw, RotateCcw, Trash2 } from 'lucide-react'
import { api } from '../api'
import type { DetailStatus, SyncMode, SyncPlan, SyncStatus, TrashItem } from '../types'
import { DiscogsAttribution } from './DiscogsAttribution'

// Abgleich mit Discogs: liest nur, schreibt nie zu Discogs.

function formatDate(iso?: string | null) {
  if (!iso) return ''
  return new Date(iso).toLocaleString('de-DE', { dateStyle: 'medium', timeStyle: 'short' })
}

const box = (tone: 'warn' | 'error' | 'info'): CSSProperties => ({
  display: 'flex',
  gap: 8,
  alignItems: 'flex-start',
  padding: '10px 12px',
  borderRadius: 10,
  fontSize: '0.84rem',
  background: tone === 'error' ? 'rgba(239, 68, 68, 0.12)' : tone === 'warn' ? 'rgba(245, 158, 11, 0.12)' : 'var(--bg-input)',
  border: `1px solid ${tone === 'error' ? 'rgba(239, 68, 68, 0.4)' : tone === 'warn' ? 'rgba(245, 158, 11, 0.45)' : 'var(--border)'}`,
  color: tone === 'error' ? '#fca5a5' : tone === 'warn' ? '#fcd34d' : undefined,
})

const muted: CSSProperties = { fontSize: '0.84rem', color: 'var(--text-muted)' }
const bigBtn: CSSProperties = { minHeight: 44, flex: '1 1 160px' }

const modeLabels: Record<SyncMode, { title: string; apply: string }> = {
  sync: { title: 'Abgleich', apply: 'Übernehmen' },
  reimport: { title: 'Neu einlesen', apply: 'Neu einlesen' },
  discard: { title: 'Alles verwerfen', apply: 'Alles verwerfen' },
}

const roleLabels: Record<'media' | 'sleeve' | 'notes', string> = {
  media: 'Zustand Tonträger',
  sleeve: 'Zustand Hülle',
  notes: 'Notizen',
}

function Notice({ tone, children }: { tone: 'warn' | 'error' | 'info'; children: ReactNode }) {
  return (
    <div style={box(tone)} role={tone === 'error' ? 'alert' : undefined}>
      {tone !== 'info' && <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: 1 }} />}
      <div>{children}</div>
    </div>
  )
}

function Section({ title, count, children, open }: { title: string; count: number; children: ReactNode; open?: boolean }) {
  if (count === 0) return null
  return (
    <details open={open} style={{ borderTop: '1px solid var(--border)', paddingTop: 8 }}>
      <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: '0.88rem', minHeight: 32 }}>
        {title} ({count})
      </summary>
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 6 }}>{children}</div>
    </details>
  )
}

function Line({ main, sub }: { main: ReactNode; sub?: ReactNode }) {
  return (
    <div style={{ fontSize: '0.82rem', paddingBottom: 4, borderBottom: '1px solid var(--border)' }}>
      <div>{main}</div>
      {sub && <div style={{ ...muted, fontSize: '0.76rem' }}>{sub}</div>}
    </div>
  )
}

function cond(m: string, s: string, n: string) {
  const parts = [m && `Tonträger ${m}`, s && `Hülle ${s}`, n && `„${n}“`].filter(Boolean)
  return parts.length ? parts.join(' · ') : 'ohne Zustand/Notizen'
}

export function DiscogsSyncSection({ onChanged }: { onChanged?: () => void }) {
  const [status, setStatus] = useState<SyncStatus | null>(null)
  const [plan, setPlan] = useState<SyncPlan | null>(null)
  const [planJob, setPlanJob] = useState('')
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const [confirmDeletes, setConfirmDeletes] = useState(false)
  const [confirmPending, setConfirmPending] = useState(false)
  const [details, setDetails] = useState<DetailStatus | null>(null)
  const [confirmWord, setConfirmWord] = useState('')
  const [decisions, setDecisions] = useState<Record<number, string>>({})
  const [trash, setTrash] = useState<TrashItem[]>([])
  const [fieldMapDraft, setFieldMapDraft] = useState<Record<string, number>>({})

  const loadStatus = useCallback(async () => {
    try {
      const st = await api.syncStatus()
      setStatus(st)
      return st
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Status nicht lesbar')
      return null
    }
  }, [])

  const loadTrash = useCallback(() => {
    api.trash().then((r) => setTrash(r.items)).catch(() => setTrash([]))
  }, [])

  const loadDetails = useCallback(() => {
    api.detailStatus().then(setDetails).catch(() => setDetails(null))
  }, [])

  useEffect(() => {
    loadStatus()
    loadTrash()
    loadDetails()
    const t = window.setInterval(loadDetails, 30000)
    return () => window.clearInterval(t)
  }, [loadStatus, loadTrash, loadDetails])

  async function toggleDetailPause() {
    if (!details) return
    try {
      await api.setDetailPause(!details.paused)
      loadDetails()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Pause nicht geändert')
    }
  }

  const job = status?.job
  const running = job?.phase === 'laden' || job?.phase === 'einspielen'

  // Während ein Lauf arbeitet, Status abfragen
  useEffect(() => {
    if (!running) return
    const t = window.setInterval(async () => {
      const st = await loadStatus()
      if (st?.job && (st.job.phase === 'fertig' || st.job.phase === 'fehler')) {
        loadTrash()
        onChanged?.()
      }
    }, 2000)
    return () => window.clearInterval(t)
  }, [running, loadStatus, loadTrash, onChanged])

  // Vorschau laden, sobald sie bereitsteht
  useEffect(() => {
    if (job?.phase !== 'vorschau' || job.id === planJob) return
    api
      .syncPlan()
      .then((r) => {
        setPlan(r.plan)
        setPlanJob(r.job_id)
        setConfirmDeletes(false)
        setConfirmPending(false)
        setConfirmWord('')
      })
      .catch((e) => setError(e instanceof Error ? e.message : 'Vorschau nicht lesbar'))
  }, [job?.phase, job?.id, planJob])

  useEffect(() => {
    if (status?.user_field_map) setFieldMapDraft(status.user_field_map)
  }, [status?.user_field_map])

  async function startPreview(mode: SyncMode) {
    setError('')
    setMessage('')
    setPlan(null)
    setPlanJob('')
    try {
      await api.syncPreview(mode)
      await loadStatus()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Vorschau konnte nicht gestartet werden')
    }
  }

  async function runNow() {
    setError('')
    setMessage('')
    try {
      await api.syncRun()
      await loadStatus()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Abgleich konnte nicht gestartet werden')
    }
  }

  async function applyPlan() {
    if (!plan || !planJob) return
    const label = modeLabels[plan.mode]
    if (plan.mode !== 'sync' && !window.confirm(`${label.title}: Vorher wird automatisch eine Sicherung angelegt. Fortfahren?`)) return
    setBusy(true)
    setError('')
    try {
      const r = await api.syncApply({
        job_id: planJob,
        fingerprint: plan.fingerprint,
        confirm_deletes: confirmDeletes,
        confirm_pending: confirmPending,
        confirm_word: plan.mode === 'discard' ? confirmWord : undefined,
      })
      setMessage(`${label.title} abgeschlossen. Sicherung vorher: ${r.backup}`)
      setPlan(null)
      await loadStatus()
      loadTrash()
      onChanged?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Einspielen fehlgeschlagen')
    } finally {
      setBusy(false)
    }
  }

  async function saveDecision(instanceId: number) {
    const target = decisions[instanceId]
    if (target === undefined) return
    try {
      await api.syncDecision(instanceId, target === '__new__' ? '' : target)
      setMessage('Zuordnung gespeichert. Sie wird beim nächsten Abgleich übernommen. Für eine aktuelle Übersicht neue Vorschau erstellen.')
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Zuordnung nicht gespeichert')
    }
  }

  async function saveFieldMap() {
    try {
      await api.setFieldMap(fieldMapDraft)
      setMessage('Feldzuordnung gespeichert. Wirkt ab der nächsten Vorschau.')
      await loadStatus()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Feldzuordnung nicht gespeichert')
    }
  }

  async function restoreFromTrash(id: string) {
    try {
      await api.restoreTrash(id)
      setMessage('Wiederhergestellt. Das Exemplar gilt jetzt als „nicht bei Discogs“.')
      loadTrash()
      onChanged?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Wiederherstellen fehlgeschlagen')
    }
  }

  if (!status) {
    return (
      <div className="card">
        <h3 style={{ fontSize: '1rem', fontWeight: 700 }}>Discogs-Abgleich</h3>
        {error && <Notice tone="error">{error}</Notice>}
      </div>
    )
  }

  const lr = status.last_run
  const missing = status.field_map?.missing || []

  return (
    <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div>
        <h3 style={{ fontSize: '1rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
          <RefreshCw size={18} color="var(--accent)" /> Discogs-Abgleich
        </h3>
        <p style={{ ...muted, marginTop: 2 }}>
          Liest deine Sammlung und Wantlist von Discogs. Es wird nichts zu Discogs gesendet
          {status.write_mode === 'off' ? ' (Schreiben ist abgeschaltet)' : status.write_mode === 'dry-run' ? ' (Probelauf: Schreibzugriffe werden nur protokolliert)' : ''}.
        </p>
      </div>

      {!status.connected && <Notice tone="warn">Bitte zuerst oben Discogs verbinden.</Notice>}

      {status.connected && (
        <>
          {/* Status */}
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ fontSize: '0.9rem' }}>
              Letzter erfolgreicher Abgleich: <strong>{status.last_success_at ? formatDate(status.last_success_at) : 'noch nie'}</strong>
            </div>
            <div style={muted}>
              {status.auto_enabled
                ? `Automatisch alle ${status.interval_h} Stunden${status.next_auto_at ? `, nächster ab ${formatDate(status.next_auto_at)}` : ''}.`
                : 'Der automatische Abgleich startet erst, nachdem du eine Vorschau bestätigt hast.'}
            </div>
            {status.stale && status.last_success_at && (
              <Notice tone="warn">Die Discogs-Daten sind älter als 6 Stunden. Bitte abgleichen.</Notice>
            )}
            {status.last_error && <Notice tone="error">{status.last_error}</Notice>}
            {lr?.status === 'ok' && lr.counts && (
              <div style={muted}>
                Letzter Lauf ({lr.trigger === 'auto' ? 'automatisch' : 'manuell'}, {formatDate(lr.finished_at)}): {lr.counts.discogs_total} bei Discogs,{' '}
                {lr.counts.creates} neu, {lr.counts.updates} geändert, {lr.counts.deletes} entfallen, {lr.counts.issues} unklar,{' '}
                {lr.counts.local_only} nicht bei Discogs.
              </div>
            )}
            {lr?.delete_blocked && <Notice tone="warn">{lr.delete_blocked} Bitte Vorschau öffnen und bestätigen.</Notice>}
            {lr?.wants_delete_blocked && <Notice tone="warn">{lr.wants_delete_blocked}</Notice>}
            {lr?.counts && (lr.counts.pending_confirm || 0) > 0 && (
              <Notice tone="warn">{lr.counts.pending_confirm} wartende(s) Exemplar(e) lassen sich zuordnen. In der Vorschau bestätigen.</Notice>
            )}
            {lr?.counts && lr.counts.issues > 0 && (
              <Notice tone="warn">{lr.counts.issues} unklare Zuordnung(en). In der Vorschau entscheiden.</Notice>
            )}
          </div>

          {/* Aktionen */}
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
            <button type="button" className="btn btn-primary" style={bigBtn} disabled={running || busy} onClick={() => startPreview('sync')}>
              Vorschau erstellen
            </button>
            {status.auto_enabled && (
              <button type="button" className="btn btn-secondary" style={bigBtn} disabled={running || busy} onClick={runNow}>
                Jetzt abgleichen
              </button>
            )}
          </div>
          {running && (
            <Notice tone="info">
              {job?.phase === 'laden' ? 'Lade alle Seiten von Discogs … (höchstens 60 Anfragen pro Minute)' : 'Spiele Änderungen ein …'}
            </Notice>
          )}
          {job?.phase === 'fehler' && <Notice tone="error">{job.error}</Notice>}
          {message && <Notice tone="info">{message}</Notice>}
          {error && <Notice tone="error">{error}</Notice>}

          {/* Vorschau */}
          {plan && job?.phase === 'vorschau' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10, padding: 12, borderRadius: 12, border: '1px solid var(--border-strong)' }}>
              <div style={{ fontWeight: 700 }}>Vorschau: {modeLabels[plan.mode].title}</div>
              <div style={{ fontSize: '0.84rem', display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: 4 }}>
                <span>Bei Discogs: {plan.discogs_total}</span>
                <span>Lokal: {plan.local_total}</span>
                <span>Neu: {plan.creates.length}</span>
                <span>Geändert: {plan.updates.length}</span>
                <span>Unverändert: {plan.unchanged}</span>
                <span>Entfällt: {plan.deletes.length}</span>
                <span>Nicht bei Discogs: {plan.local_only.length}</span>
                <span>Unklar: {plan.issues.length}</span>
                <span>Wartet auf Discogs: {(plan.waiting || []).length}</span>
                <span>Zu bestätigen: {(plan.pending_confirm || []).length}</span>
              </div>
              {plan.wants && (
                <div style={muted}>
                  Wantlist: {plan.wants.discogs_total} bei Discogs, {plan.wants.creates.length} neu, {plan.wants.updates.length} geändert,{' '}
                  {plan.wants.deletes.length} entfallen, {plan.wants.local_only} nur lokal.
                </div>
              )}
              {plan.mode === 'discard' && plan.delete_blocked ? (
                <Notice tone="error">{plan.delete_blocked}</Notice>
              ) : plan.mode === 'discard' && (
                <Notice tone="error">
                  Alle {plan.local_total} lokalen Exemplare, {plan.discard_playlists ?? 0} Playlists und {plan.discard_photos ?? 0} Foto-Verweise
                  werden gelöscht und {plan.discogs_total} Exemplare neu von Discogs eingelesen. Fotodateien, Wantlist, Konto, Einstellungen und
                  Sicherungen bleiben.
                </Notice>
              )}
              {plan.field_map.missing.length > 0 && (
                <Notice tone="warn">
                  Discogs-Feld nicht gefunden: {plan.field_map.missing.map((r) => roleLabels[r]).join(', ')}. Diese Werte werden nicht übernommen.
                  Unten unter „Feldzuordnung“ auswählen.
                </Notice>
              )}
              {plan.delete_blocked && plan.mode !== 'discard' && (
                <Notice tone="warn">
                  {plan.delete_blocked}
                  {plan.discogs_total > 0 && plan.mode === 'sync' && (
                    <label className="checkbox-row" style={{ marginTop: 6 }}>
                      <input type="checkbox" checked={confirmDeletes} onChange={(e) => setConfirmDeletes(e.target.checked)} />
                      <span>Ja, diese {plan.deletes.length} Exemplare in den Papierkorb legen</span>
                    </label>
                  )}
                </Notice>
              )}

              <Section title="Wartende Exemplare zuordnen (bitte bestätigen)" count={(plan.pending_confirm || []).length} open>
                <div style={{ ...muted, fontSize: '0.78rem' }}>
                  Diese lokal angelegten Exemplare lassen sich eindeutig zuordnen. Dabei würden Zustand oder Notizen mit den Werten von Discogs
                  überschrieben.
                </div>
                {(plan.pending_confirm || []).map((pm) => (
                  <Line
                    key={pm.local.item_id}
                    main={`${pm.local.artist} – ${pm.local.title}${pm.local.shelf_location ? ` (Standort: ${pm.local.shelf_location})` : ''}`}
                    sub={pm.changes.map((c, i) => (
                      <div key={i}>
                        {c.field}: „{c.old || '—'}“ → „{c.new || '—'}“
                      </div>
                    ))}
                  />
                ))}
                <label className="checkbox-row">
                  <input type="checkbox" checked={confirmPending} onChange={(e) => setConfirmPending(e.target.checked)} />
                  <span>Ja, zuordnen und überschreiben</span>
                </label>
              </Section>

              <Section title="Unklare Fälle" count={plan.issues.length} open>
                {plan.issues.map((iss) => (
                  <div key={iss.release_id} style={{ display: 'flex', flexDirection: 'column', gap: 6, padding: 8, borderRadius: 8, background: 'var(--bg-input)' }}>
                    <div style={{ fontWeight: 600, fontSize: '0.86rem' }}>
                      {iss.artist} – {iss.title}{' '}
                      <a href={`https://www.discogs.com/release/${iss.release_id}`} target="_blank" rel="noreferrer" style={{ fontSize: '0.76rem' }}>
                        Release {iss.release_id} <ExternalLink size={11} />
                      </a>
                    </div>
                    <div style={{ ...muted, fontSize: '0.78rem' }}>Grund: {iss.reason}</div>
                    <div style={{ fontSize: '0.78rem' }}>
                      Lokal:
                      {iss.local_items.map((l) => (
                        <div key={l.item_id} style={muted}>
                          • {l.shelf_location ? <strong style={{ color: 'var(--text)' }}>Standort: {l.shelf_location}</strong> : 'ohne Standort'} ·{' '}
                          {cond(l.media_condition, l.sleeve_condition, l.notes)}
                          {l.local_data.filter((d) => d !== 'Standort').length > 0 &&
                            ` · weitere eigene Daten: ${l.local_data.filter((d) => d !== 'Standort').join(', ')}`}
                        </div>
                      ))}
                    </div>
                    {iss.local_items.length === 1 && iss.instances.length > 1 && (
                      <div style={{ ...muted, fontSize: '0.78rem' }}>
                        Es reicht, dem lokalen Exemplar ein Discogs-Exemplar zuzuordnen. Die übrigen werden beim nächsten Abgleich als weitere
                        Exemplare neu angelegt.
                      </div>
                    )}
                    {iss.instances.map((inst) => (
                      <div key={inst.instance_id} style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                        <div style={{ fontSize: '0.78rem' }}>
                          Discogs-Exemplar {inst.instance_id}, hinzugefügt {formatDate(inst.date_added)}: {cond(inst.media_condition, inst.sleeve_condition, inst.notes)}
                        </div>
                        <div style={{ display: 'flex', gap: 6 }}>
                          <select
                            className="select"
                            style={{ flex: 1, minHeight: 40 }}
                            value={decisions[inst.instance_id] ?? ''}
                            onChange={(e) => setDecisions((d) => ({ ...d, [inst.instance_id]: e.target.value }))}
                          >
                            <option value="">Bitte wählen …</option>
                            {iss.local_items.map((l) => (
                              <option key={l.item_id} value={l.item_id}>
                                Gehört zu lokalem Exemplar{l.shelf_location ? ` (${l.shelf_location})` : ''}: {cond(l.media_condition, l.sleeve_condition, l.notes)}
                                {l.local_data.length ? ` (${l.local_data.join(', ')})` : ''}
                              </option>
                            ))}
                            <option value="__new__">Als weiteres Exemplar neu anlegen</option>
                          </select>
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            disabled={decisions[inst.instance_id] === undefined || decisions[inst.instance_id] === ''}
                            onClick={() => saveDecision(inst.instance_id)}
                          >
                            Speichern
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                ))}
              </Section>

              <Section title={plan.mode === 'discard' ? 'Nur lokal, geht verloren' : 'Nicht bei Discogs (bleiben erhalten)'} count={plan.local_only.length} open={plan.mode !== 'sync'}>
                {plan.local_only.map((lo) => (
                  <Line
                    key={lo.local.item_id}
                    main={`${lo.local.artist} – ${lo.local.title}`}
                    sub={`${lo.reason}${lo.local.shelf_location ? ` · Standort: ${lo.local.shelf_location}` : ''}${lo.local.local_data.length ? ` · eigene Daten: ${lo.local.local_data.join(', ')}` : ''}`}
                  />
                ))}
              </Section>

              <Section title="Wartet auf Discogs" count={(plan.waiting || []).length}>
                {(plan.waiting || []).map((w) => (
                  <Line
                    key={w.local.item_id}
                    main={`${w.local.artist} – ${w.local.title}`}
                    sub={w.local.shelf_location ? `Standort: ${w.local.shelf_location}` : 'ohne Standort'}
                  />
                ))}
              </Section>

              {plan.mode !== 'discard' && (
                <Section title="Entfällt (in den Papierkorb)" count={plan.deletes.length} open>
                  {plan.deletes.map((d) => (
                    <Line
                      key={d.local.item_id}
                      main={`${d.local.artist} – ${d.local.title}`}
                      sub={`${d.reason}${d.local.shelf_location ? ` · Standort: ${d.local.shelf_location}` : ''}${d.local.local_data.length ? ` · eigene Daten: ${d.local.local_data.join(', ')}` : ''}`}
                    />
                  ))}
                </Section>
              )}

              <Section title="Neu" count={plan.creates.length}>
                {plan.creates.slice(0, 200).map((c) => (
                  <Line key={c.instance.instance_id} main={`${c.instance.artist} – ${c.instance.title}`} sub={c.reason} />
                ))}
              </Section>

              <Section title="Geändert" count={plan.updates.length}>
                {plan.updates.slice(0, 300).map((u) => (
                  <Line
                    key={u.item_id}
                    main={`${u.artist} – ${u.title}`}
                    sub={
                      <>
                        {u.match && <div>Zuordnung: {u.match}</div>}
                        {(u.changes || []).map((c, i) => (
                          <div key={i}>
                            {c.field}: „{c.old || '—'}“ → „{c.new || '—'}“
                          </div>
                        ))}
                      </>
                    }
                  />
                ))}
              </Section>

              {plan.wants && (
                <Section title="Wantlist" count={plan.wants.creates.length + plan.wants.updates.length + plan.wants.deletes.length}>
                  {plan.wants.creates.map((w) => (
                    <Line key={'c' + w.release_id} main={`${w.artist} – ${w.title}`} sub="neu" />
                  ))}
                  {plan.wants.updates.map((w) => (
                    <Line key={'u' + w.item_id} main={`${w.artist} – ${w.title}`} sub={(w.changes || []).map((c) => c.field).join(', ') || 'zugeordnet'} />
                  ))}
                  {plan.wants.deletes.map((w) => (
                    <Line key={'d' + w.item_id} main={`${w.artist} – ${w.title}`} sub={plan.wants?.delete_blocked ? 'würde entfallen (zurückgehalten)' : 'entfällt (Papierkorb)'} />
                  ))}
                </Section>
              )}

              {plan.mode === 'discard' && !plan.delete_blocked && (
                <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: '0.84rem' }}>
                  Zum Bestätigen VERWERFEN eintippen
                  <input className="input" value={confirmWord} onChange={(e) => setConfirmWord(e.target.value)} autoCapitalize="characters" autoComplete="off" />
                </label>
              )}

              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className={plan.mode === 'sync' ? 'btn btn-primary' : 'btn btn-danger'}
                  style={bigBtn}
                  disabled={busy || (plan.mode === 'discard' && (confirmWord !== 'VERWERFEN' || Boolean(plan.delete_blocked)))}
                  onClick={applyPlan}
                >
                  {busy ? 'Wird eingespielt …' : modeLabels[plan.mode].apply}
                </button>
                <button type="button" className="btn btn-secondary" style={bigBtn} disabled={busy} onClick={() => setPlan(null)}>
                  Abbrechen
                </button>
              </div>
              <div style={{ ...muted, fontSize: '0.76rem' }}>Vor dem Einspielen wird automatisch eine Sicherung angelegt.</div>
            </div>
          )}

          {/* Release-Details im Hintergrund */}
          {details && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, borderTop: '1px solid var(--border)', paddingTop: 8 }}>
              <div style={{ fontWeight: 600, fontSize: '0.9rem' }}>Release-Details</div>
              <div style={muted}>
                {details.fresh} von {details.total} aktuell (jünger als 6 Stunden)
                {details.missing > 0 ? `, ${details.missing} noch nicht geladen` : ''}
                {details.failing > 0 ? `, ${details.failing} mit Fehler` : ''}.
                {details.last_fetch_at ? ` Zuletzt geladen ${formatDate(details.last_fetch_at)}.` : ''}
              </div>
              <div style={{ ...muted, fontSize: '0.76rem' }}>
                Land, Format, Tracklist und Barcodes werden laufend erneuert, höchstens 20 Anfragen pro Minute. Suche und Scan haben Vorrang.
              </div>
              {details.last_error && (
                <Notice tone="warn">
                  Letzter Fehler{details.last_error_at ? ` (${formatDate(details.last_error_at)})` : ''}: {details.last_error}
                </Notice>
              )}
              <button type="button" className="btn btn-secondary" style={{ minHeight: 44 }} onClick={toggleDetailPause}>
                {details.paused ? 'Laden fortsetzen' : 'Laden pausieren'}
              </button>
            </div>
          )}

          {/* Feldzuordnung */}
          {status.fields.length > 0 && (
            <details open={missing.length > 0} style={{ borderTop: '1px solid var(--border)', paddingTop: 8 }}>
              <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: '0.9rem', minHeight: 32 }}>
                Feldzuordnung {missing.length > 0 && <span style={{ color: '#fcd34d' }}>({missing.length} fehlt)</span>}
              </summary>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 8, marginTop: 8 }}>
                <div style={muted}>
                  Welches Discogs-Feld enthält Zustand und Notizen? Standard sind „Media Condition“, „Sleeve Condition“ und „Notes“. Alle
                  übrigen Discogs-Felder werden ebenfalls angezeigt.
                </div>
                {(['media', 'sleeve', 'notes'] as const).map((role) => {
                  const current = status.field_map?.[role] || 0
                  return (
                    <label key={role} style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: '0.84rem' }}>
                      {roleLabels[role]}
                      {current === 0 && <span style={{ color: '#fcd34d', fontSize: '0.76rem' }}>nicht gefunden</span>}
                      <select
                        className="select"
                        value={fieldMapDraft[role] ?? current ?? 0}
                        onChange={(e) => setFieldMapDraft((m) => ({ ...m, [role]: Number(e.target.value) }))}
                      >
                        <option value={0}>Automatisch über den Namen</option>
                        {status.fields.map((f) => (
                          <option key={f.id} value={f.id}>
                            {f.name}
                          </option>
                        ))}
                      </select>
                    </label>
                  )
                })}
                <button type="button" className="btn btn-secondary" style={{ minHeight: 44 }} onClick={saveFieldMap}>
                  Zuordnung speichern
                </button>
              </div>
            </details>
          )}

          {/* Papierkorb */}
          <details style={{ borderTop: '1px solid var(--border)', paddingTop: 8 }}>
            <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: '0.9rem', minHeight: 32 }}>
              <Trash2 size={14} style={{ verticalAlign: '-2px' }} /> Papierkorb ({trash.length})
            </summary>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 8 }}>
              <div style={muted}>Gelöschte Exemplare und Wantlist-Einträge bleiben 30 Tage hier.</div>
              {trash.map((t) => (
                <div key={t.id} style={{ display: 'flex', alignItems: 'center', gap: 8, borderBottom: '1px solid var(--border)', paddingBottom: 6 }}>
                  <div style={{ flex: 1, minWidth: 0, fontSize: '0.82rem' }}>
                    <div style={{ wordBreak: 'break-word' }}>
                      {t.kind === 'wantlist_item' ? 'Wantlist: ' : ''}
                      {t.label}
                    </div>
                    <div style={{ ...muted, fontSize: '0.74rem' }}>
                      {t.reason} · gelöscht {formatDate(t.deleted_at)} · endgültig ab {formatDate(t.expires_at)}
                    </div>
                  </div>
                  <button type="button" className="btn btn-secondary btn-sm" style={{ minHeight: 36 }} onClick={() => restoreFromTrash(t.id)}>
                    <RotateCcw size={14} /> Zurück
                  </button>
                </div>
              ))}
            </div>
          </details>

          {/* Komplett neu einlesen */}
          <details style={{ borderTop: '1px solid var(--border)', paddingTop: 8 }}>
            <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: '0.9rem', minHeight: 32 }}>Komplett neu aus Discogs einlesen</summary>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8, marginTop: 8 }}>
              <div style={muted}>
                <strong>Neu einlesen</strong> ersetzt alle Discogs-Daten. Standort, Fotos, Playlists, Abspielzähler und Kaufdaten bleiben, die internen
                IDs ebenfalls.
              </div>
              <button type="button" className="btn btn-secondary" style={{ minHeight: 44 }} disabled={running || busy} onClick={() => startPreview('reimport')}>
                Neu einlesen (Vorschau)
              </button>
              <div style={muted}>
                <strong>Alles verwerfen</strong> löscht zusätzlich alle lokalen Daten der Sammlung, auch Playlists. Konto, Einstellungen, Discogs-Zugang,
                Wantlist, Fotodateien und Sicherungen bleiben.
              </div>
              <button type="button" className="btn btn-danger" style={{ minHeight: 44 }} disabled={running || busy} onClick={() => startPreview('discard')}>
                Alles verwerfen (Vorschau)
              </button>
              <div style={{ ...muted, fontSize: '0.76rem' }}>Vor beiden Varianten wird automatisch eine Sicherung angelegt.</div>
            </div>
          </details>
        </>
      )}

      <DiscogsAttribution />
    </div>
  )
}
