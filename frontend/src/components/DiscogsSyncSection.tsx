import { CSSProperties, ReactNode, useCallback, useEffect, useState } from 'react'
import { AlertTriangle, ExternalLink, RefreshCw, RotateCcw, Trash2 } from 'lucide-react'
import { api } from '../api'
import type { DetailStatus, SyncFieldChange, SyncLocalSummary, SyncMode, SyncPlan, SyncStatus, TrashItem } from '../types'
import { fmtDateTime, hasKey, t, tm, tp, type MessageKey } from '../i18n'
import { DiscogsAttribution } from './DiscogsAttribution'

// Abgleich mit Discogs: liest nur, schreibt nie zu Discogs.

const formatDate = (iso?: string | null) => fmtDateTime(iso)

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

const modeTitle = (m: SyncMode) => t(`sync.mode.${m}` as MessageKey)
const modeApply = (m: SyncMode) => t(`sync.apply.${m}` as MessageKey)
const roleLabel = (r: 'media' | 'sleeve' | 'notes') => t(`sync.role.${r}` as MessageKey)

// Feldnamen der Änderungen kommen als Schlüssel (field.<name>), alte Vorschauen als Text.
export function fieldLabel(f: string) {
  return hasKey(`field.${f}`) ? t(`field.${f}` as MessageKey) : f
}
const localDataLabel = (d: string) => (hasKey(`sync.localData.${d}`) ? t(`sync.localData.${d}` as MessageKey) : d)
const localDataText = (l: SyncLocalSummary, skipShelf = false) =>
  l.local_data.filter((d) => !skipShelf || d !== 'shelf_location').map(localDataLabel).join(', ')
const changeText = (c: SyncFieldChange) => t('sync.change', { field: fieldLabel(c.field), old: c.old || '—', new: c.new || '—' })
const shelfText = (l: SyncLocalSummary) => (l.shelf_location ? t('sync.shelf', { shelf: l.shelf_location }) : '')
const localSub = (reason: Parameters<typeof tm>[0], l: SyncLocalSummary) =>
  [tm(reason), shelfText(l), l.local_data.length ? t('sync.ownData', { list: localDataText(l) }) : ''].filter(Boolean).join(' · ')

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
  const parts = [m && t('sync.cond.media', { v: m }), s && t('sync.cond.sleeve', { v: s }), n && t('sync.cond.notes', { v: n })].filter(Boolean)
  return parts.length ? parts.join(' · ') : t('sync.cond.none')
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
      setError(e instanceof Error ? e.message : t('srv.status_read_failed'))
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
    const timer = window.setInterval(loadDetails, 30000)
    return () => window.clearInterval(timer)
  }, [loadStatus, loadTrash, loadDetails])

  async function toggleDetailPause() {
    if (!details) return
    try {
      await api.setDetailPause(!details.paused)
      loadDetails()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('sync.err.pause'))
    }
  }

  const job = status?.job
  const running = job?.phase === 'laden' || job?.phase === 'einspielen'

  // Während ein Lauf arbeitet, Status abfragen
  useEffect(() => {
    if (!running) return
    const timer = window.setInterval(async () => {
      const st = await loadStatus()
      if (st?.job && (st.job.phase === 'fertig' || st.job.phase === 'fehler')) {
        loadTrash()
        onChanged?.()
      }
    }, 2000)
    return () => window.clearInterval(timer)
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
      .catch((e) => setError(e instanceof Error ? e.message : t('sync.err.planRead')))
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
      setError(e instanceof Error ? e.message : t('sync.err.previewStart'))
    }
  }

  async function runNow() {
    setError('')
    setMessage('')
    try {
      await api.syncRun()
      await loadStatus()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('sync.err.runStart'))
    }
  }

  async function applyPlan() {
    if (!plan || !planJob) return
    const title = modeTitle(plan.mode)
    if (plan.mode !== 'sync' && !window.confirm(t('sync.confirmBackup', { mode: title }))) return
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
      setMessage(t('sync.applied', { mode: title, backup: r.backup }))
      setPlan(null)
      await loadStatus()
      loadTrash()
      onChanged?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('sync.err.apply'))
    } finally {
      setBusy(false)
    }
  }

  async function saveDecision(instanceId: number) {
    const target = decisions[instanceId]
    if (target === undefined) return
    try {
      await api.syncDecision(instanceId, target === '__new__' ? '' : target)
      setMessage(t('sync.decisionSaved'))
    } catch (e) {
      setError(e instanceof Error ? e.message : t('srv.match_save_failed'))
    }
  }

  async function saveFieldMap() {
    try {
      await api.setFieldMap(fieldMapDraft)
      setMessage(t('sync.fieldMapSaved'))
      await loadStatus()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('sync.err.fieldMap'))
    }
  }

  async function restoreFromTrash(id: string) {
    try {
      await api.restoreTrash(id)
      setMessage(t('sync.restored'))
      loadTrash()
      onChanged?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('sync.err.restore'))
    }
  }

  if (!status) {
    return (
      <div className="card">
        <h3 style={{ fontSize: '1rem', fontWeight: 700 }}>{t('sync.title')}</h3>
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
          <RefreshCw size={18} color="var(--accent)" /> {t('sync.title')}
        </h3>
        <p style={{ ...muted, marginTop: 2 }}>
          {t(`sync.intro.${status.write_mode}` as MessageKey)}
        </p>
      </div>

      {!status.connected && <Notice tone="warn">{t('sync.connectFirst')}</Notice>}

      {status.connected && (
        <>
          {/* Status */}
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ fontSize: '0.9rem' }}>
              {t('sync.lastSuccess')} <strong>{status.last_success_at ? formatDate(status.last_success_at) : t('sync.never')}</strong>
            </div>
            <div style={muted}>
              {status.auto_enabled
                ? status.next_auto_at
                  ? t('sync.autoNext', { h: status.interval_h, next: formatDate(status.next_auto_at) })
                  : t('sync.auto', { h: status.interval_h })
                : t('sync.autoAfterConfirm')}
            </div>
            {status.stale && status.last_success_at && (
              <Notice tone="warn">{t('sync.stale')}</Notice>
            )}
            {status.last_error && <Notice tone="error">{tm(status.last_error)}</Notice>}
            {lr?.status === 'ok' && lr.counts && (
              <div style={muted}>
                {t('sync.lastRun', {
                  trigger: t(lr.trigger === 'auto' ? 'sync.trigger.auto' : 'sync.trigger.manual'),
                  date: formatDate(lr.finished_at),
                  total: lr.counts.discogs_total,
                  creates: lr.counts.creates,
                  updates: lr.counts.updates,
                  deletes: lr.counts.deletes,
                  issues: lr.counts.issues,
                  localOnly: lr.counts.local_only,
                })}
              </div>
            )}
            {lr?.delete_blocked && <Notice tone="warn">{tm(lr.delete_blocked)} {t('sync.openPreviewConfirm')}</Notice>}
            {lr?.wants_delete_blocked && <Notice tone="warn">{tm(lr.wants_delete_blocked)}</Notice>}
            {lr?.counts && (lr.counts.pending_confirm || 0) > 0 && (
              <Notice tone="warn">{tp('sync.pendingConfirmHint', lr.counts.pending_confirm || 0)}</Notice>
            )}
            {lr?.counts && lr.counts.issues > 0 && (
              <Notice tone="warn">{tp('sync.issuesHint', lr.counts.issues)}</Notice>
            )}
          </div>

          {/* Aktionen */}
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
            <button type="button" className="btn btn-primary" style={bigBtn} disabled={running || busy} onClick={() => startPreview('sync')}>
              {t('sync.createPreview')}
            </button>
            {status.auto_enabled && (
              <button type="button" className="btn btn-secondary" style={bigBtn} disabled={running || busy} onClick={runNow}>
                {t('sync.runNow')}
              </button>
            )}
          </div>
          {running && (
            <Notice tone="info">
              {job?.phase === 'laden' ? t('sync.loading') : t('sync.applying')}
            </Notice>
          )}
          {job?.phase === 'fehler' && <Notice tone="error">{tm(job.error)}</Notice>}
          {message && <Notice tone="info">{message}</Notice>}
          {error && <Notice tone="error">{error}</Notice>}

          {/* Vorschau */}
          {plan && job?.phase === 'vorschau' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10, padding: 12, borderRadius: 12, border: '1px solid var(--border-strong)' }}>
              <div style={{ fontWeight: 700 }}>{t('sync.previewOf', { mode: modeTitle(plan.mode) })}</div>
              <div style={{ fontSize: '0.84rem', display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: 4 }}>
                <span>{t('sync.count.discogs', { n: plan.discogs_total })}</span>
                <span>{t('sync.count.local', { n: plan.local_total })}</span>
                <span>{t('sync.count.creates', { n: plan.creates.length })}</span>
                <span>{t('sync.count.updates', { n: plan.updates.length })}</span>
                <span>{t('sync.count.unchanged', { n: plan.unchanged })}</span>
                <span>{t('sync.count.deletes', { n: plan.deletes.length })}</span>
                <span>{t('sync.count.localOnly', { n: plan.local_only.length })}</span>
                <span>{t('sync.count.issues', { n: plan.issues.length })}</span>
                <span>{t('sync.count.waiting', { n: (plan.waiting || []).length })}</span>
                <span>{t('sync.count.confirm', { n: (plan.pending_confirm || []).length })}</span>
              </div>
              {plan.wants && (
                <div style={muted}>
                  {t('sync.wantsSummary', {
                    total: plan.wants.discogs_total,
                    creates: plan.wants.creates.length,
                    updates: plan.wants.updates.length,
                    deletes: plan.wants.deletes.length,
                    localOnly: plan.wants.local_only,
                  })}
                </div>
              )}
              {plan.mode === 'discard' && plan.delete_blocked ? (
                <Notice tone="error">{tm(plan.delete_blocked)}</Notice>
              ) : plan.mode === 'discard' && (
                <Notice tone="error">
                  {t('sync.discardSummary', {
                    local: plan.local_total,
                    playlists: plan.discard_playlists ?? 0,
                    photos: plan.discard_photos ?? 0,
                    discogs: plan.discogs_total,
                  })}
                </Notice>
              )}
              {plan.field_map.missing.length > 0 && (
                <Notice tone="warn">
                  {t('sync.fieldMissing', { list: plan.field_map.missing.map(roleLabel).join(', ') })}
                </Notice>
              )}
              {plan.delete_blocked && plan.mode !== 'discard' && (
                <Notice tone="warn">
                  {tm(plan.delete_blocked)}
                  {plan.discogs_total > 0 && plan.mode === 'sync' && (
                    <label className="checkbox-row" style={{ marginTop: 6 }}>
                      <input type="checkbox" checked={confirmDeletes} onChange={(e) => setConfirmDeletes(e.target.checked)} />
                      <span>{tp('sync.confirmDeletes', plan.deletes.length)}</span>
                    </label>
                  )}
                </Notice>
              )}

              <Section title={t('sync.sec.pendingConfirm')} count={(plan.pending_confirm || []).length} open>
                <div style={{ ...muted, fontSize: '0.78rem' }}>{t('sync.pendingConfirmText')}</div>
                {(plan.pending_confirm || []).map((pm) => (
                  <Line
                    key={pm.local.item_id}
                    main={`${pm.local.artist} – ${pm.local.title}${pm.local.shelf_location ? ` (${shelfText(pm.local)})` : ''}`}
                    sub={pm.changes.map((c, i) => (
                      <div key={i}>{changeText(c)}</div>
                    ))}
                  />
                ))}
                <label className="checkbox-row">
                  <input type="checkbox" checked={confirmPending} onChange={(e) => setConfirmPending(e.target.checked)} />
                  <span>{t('sync.confirmPending')}</span>
                </label>
              </Section>

              <Section title={t('sync.sec.issues')} count={plan.issues.length} open>
                {plan.issues.map((iss) => (
                  <div key={iss.release_id} style={{ display: 'flex', flexDirection: 'column', gap: 6, padding: 8, borderRadius: 8, background: 'var(--bg-input)' }}>
                    <div style={{ fontWeight: 600, fontSize: '0.86rem' }}>
                      {iss.artist} – {iss.title}{' '}
                      <a href={`https://www.discogs.com/release/${iss.release_id}`} target="_blank" rel="noreferrer" style={{ fontSize: '0.76rem' }}>
                        {t('sync.release', { id: iss.release_id })} <ExternalLink size={11} />
                      </a>
                    </div>
                    <div style={{ ...muted, fontSize: '0.78rem' }}>{t('sync.reason', { reason: tm(iss.reason) })}</div>
                    <div style={{ fontSize: '0.78rem' }}>
                      {t('sync.localLabel')}
                      {iss.local_items.map((l) => (
                        <div key={l.item_id} style={muted}>
                          • {l.shelf_location ? <strong style={{ color: 'var(--text)' }}>{shelfText(l)}</strong> : t('sync.noShelf')} ·{' '}
                          {cond(l.media_condition, l.sleeve_condition, l.notes)}
                          {localDataText(l, true) && ` · ${t('sync.moreOwnData', { list: localDataText(l, true) })}`}
                        </div>
                      ))}
                    </div>
                    {iss.local_items.length === 1 && iss.instances.length > 1 && (
                      <div style={{ ...muted, fontSize: '0.78rem' }}>
                        {t('sync.oneLocalHint')}
                      </div>
                    )}
                    {iss.instances.map((inst) => (
                      <div key={inst.instance_id} style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                        <div style={{ fontSize: '0.78rem' }}>
                          {t('sync.discogsCopy', { id: inst.instance_id, date: formatDate(inst.date_added), cond: cond(inst.media_condition, inst.sleeve_condition, inst.notes) })}
                        </div>
                        <div style={{ display: 'flex', gap: 6 }}>
                          <select
                            className="select"
                            style={{ flex: 1, minHeight: 40 }}
                            value={decisions[inst.instance_id] ?? ''}
                            onChange={(e) => setDecisions((d) => ({ ...d, [inst.instance_id]: e.target.value }))}
                          >
                            <option value="">{t('common.choose')}</option>
                            {iss.local_items.map((l) => (
                              <option key={l.item_id} value={l.item_id}>
                                {t('sync.belongsTo', { shelf: l.shelf_location ? ` (${l.shelf_location})` : '', cond: cond(l.media_condition, l.sleeve_condition, l.notes) })}
                                {l.local_data.length ? ` (${localDataText(l)})` : ''}
                              </option>
                            ))}
                            <option value="__new__">{t('sync.addAsNew')}</option>
                          </select>
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            disabled={decisions[inst.instance_id] === undefined || decisions[inst.instance_id] === ''}
                            onClick={() => saveDecision(inst.instance_id)}
                          >
                            {t('common.save')}
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                ))}
              </Section>

              <Section title={plan.mode === 'discard' ? t('sync.sec.localLost') : t('sync.sec.localOnly')} count={plan.local_only.length} open={plan.mode !== 'sync'}>
                {plan.local_only.map((lo) => (
                  <Line
                    key={lo.local.item_id}
                    main={`${lo.local.artist} – ${lo.local.title}`}
                    sub={localSub(lo.reason, lo.local)}
                  />
                ))}
              </Section>

              <Section title={t('sync.sec.waiting')} count={(plan.waiting || []).length}>
                {(plan.waiting || []).map((w) => (
                  <Line
                    key={w.local.item_id}
                    main={`${w.local.artist} – ${w.local.title}`}
                    sub={shelfText(w.local) || t('sync.noShelf')}
                  />
                ))}
              </Section>

              {plan.mode !== 'discard' && (
                <Section title={t('sync.sec.deletes')} count={plan.deletes.length} open>
                  {plan.deletes.map((d) => (
                    <Line
                      key={d.local.item_id}
                      main={`${d.local.artist} – ${d.local.title}`}
                      sub={localSub(d.reason, d.local)}
                    />
                  ))}
                </Section>
              )}

              <Section title={t('sync.sec.creates')} count={plan.creates.length}>
                {plan.creates.slice(0, 200).map((c) => (
                  <Line key={c.instance.instance_id} main={`${c.instance.artist} – ${c.instance.title}`} sub={tm(c.reason)} />
                ))}
              </Section>

              <Section title={t('sync.sec.updates')} count={plan.updates.length}>
                {plan.updates.slice(0, 300).map((u) => (
                  <Line
                    key={u.item_id}
                    main={`${u.artist} – ${u.title}`}
                    sub={
                      <>
                        {tm(u.match) && <div>{t('sync.match', { reason: tm(u.match) })}</div>}
                        {(u.changes || []).map((c, i) => (
                          <div key={i}>{changeText(c)}</div>
                        ))}
                      </>
                    }
                  />
                ))}
              </Section>

              {plan.wants && (
                <Section title={t('sync.sec.wantlist')} count={plan.wants.creates.length + plan.wants.updates.length + plan.wants.deletes.length}>
                  {plan.wants.creates.map((w) => (
                    <Line key={'c' + w.release_id} main={`${w.artist} – ${w.title}`} sub={t('sync.want.new')} />
                  ))}
                  {plan.wants.updates.map((w) => (
                    <Line key={'u' + w.item_id} main={`${w.artist} – ${w.title}`} sub={(w.changes || []).map((c) => fieldLabel(c.field)).join(', ') || t('sync.want.matched')} />
                  ))}
                  {plan.wants.deletes.map((w) => (
                    <Line key={'d' + w.item_id} main={`${w.artist} – ${w.title}`} sub={plan.wants?.delete_blocked ? t('sync.want.held') : t('sync.want.deleted')} />
                  ))}
                </Section>
              )}

              {plan.mode === 'discard' && !plan.delete_blocked && (
                <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: '0.84rem' }}>
                  {t('sync.typeToConfirm', { word: t('sync.discardWord') })}
                  <input className="input" value={confirmWord} onChange={(e) => setConfirmWord(e.target.value)} autoCapitalize="characters" autoComplete="off" />
                </label>
              )}

              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className={plan.mode === 'sync' ? 'btn btn-primary' : 'btn btn-danger'}
                  style={bigBtn}
                  disabled={busy || (plan.mode === 'discard' && (confirmWord.trim() !== t('sync.discardWord') || Boolean(plan.delete_blocked)))}
                  onClick={applyPlan}
                >
                  {busy ? t('sync.applyingBtn') : modeApply(plan.mode)}
                </button>
                <button type="button" className="btn btn-secondary" style={bigBtn} disabled={busy} onClick={() => setPlan(null)}>
                  {t('common.cancel')}
                </button>
              </div>
              <div style={{ ...muted, fontSize: '0.76rem' }}>{t('sync.backupBefore')}</div>
            </div>
          )}

          {/* Release-Details im Hintergrund */}
          {details && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, borderTop: '1px solid var(--border)', paddingTop: 8 }}>
              <div style={{ fontWeight: 600, fontSize: '0.9rem' }}>{t('sync.details.title')}</div>
              <div style={muted}>
                {[
                  t('sync.details.fresh', { fresh: details.fresh, total: details.total }),
                  details.missing > 0 ? t('sync.details.missing', { n: details.missing }) : '',
                  details.failing > 0 ? t('sync.details.failing', { n: details.failing }) : '',
                ]
                  .filter(Boolean)
                  .join(', ')}
                .{details.last_fetch_at ? ` ${t('sync.details.lastFetch', { date: formatDate(details.last_fetch_at) })}` : ''}
              </div>
              <div style={{ ...muted, fontSize: '0.76rem' }}>{t('sync.details.text')}</div>
              {details.last_error && (
                <Notice tone="warn">
                  {details.last_error_at
                    ? t('sync.lastErrorAt', { date: formatDate(details.last_error_at), error: tm(details.last_error) })
                    : t('sync.lastError', { error: tm(details.last_error) })}
                </Notice>
              )}
              <button type="button" className="btn btn-secondary" style={{ minHeight: 44 }} onClick={toggleDetailPause}>
                {details.paused ? t('sync.details.resume') : t('sync.details.pause')}
              </button>
            </div>
          )}

          {/* Feldzuordnung */}
          {status.fields.length > 0 && (
            <details open={missing.length > 0} style={{ borderTop: '1px solid var(--border)', paddingTop: 8 }}>
              <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: '0.9rem', minHeight: 32 }}>
                {t('sync.fieldMap.title')} {missing.length > 0 && <span style={{ color: '#fcd34d' }}>{t('sync.fieldMap.missingCount', { n: missing.length })}</span>}
              </summary>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 8, marginTop: 8 }}>
                <div style={muted}>{t('sync.fieldMap.text')}</div>
                {(['media', 'sleeve', 'notes'] as const).map((role) => {
                  const current = status.field_map?.[role] || 0
                  return (
                    <label key={role} style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: '0.84rem' }}>
                      {roleLabel(role)}
                      {current === 0 && <span style={{ color: '#fcd34d', fontSize: '0.76rem' }}>{t('sync.fieldMap.notFound')}</span>}
                      <select
                        className="select"
                        value={fieldMapDraft[role] ?? current ?? 0}
                        onChange={(e) => setFieldMapDraft((m) => ({ ...m, [role]: Number(e.target.value) }))}
                      >
                        <option value={0}>{t('sync.fieldMap.auto')}</option>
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
                  {t('sync.fieldMap.save')}
                </button>
              </div>
            </details>
          )}

          {/* Papierkorb */}
          <details style={{ borderTop: '1px solid var(--border)', paddingTop: 8 }}>
            <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: '0.9rem', minHeight: 32 }}>
              <Trash2 size={14} style={{ verticalAlign: '-2px' }} /> {t('sync.trash.title', { n: trash.length })}
            </summary>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 8 }}>
              <div style={muted}>{t('sync.trash.text')}</div>
              {trash.map((item) => (
                <div key={item.id} style={{ display: 'flex', alignItems: 'center', gap: 8, borderBottom: '1px solid var(--border)', paddingBottom: 6 }}>
                  <div style={{ flex: 1, minWidth: 0, fontSize: '0.82rem' }}>
                    <div style={{ wordBreak: 'break-word' }}>
                      {item.kind === 'wantlist_item' ? t('sync.trash.wantPrefix') : ''}
                      {item.label}
                    </div>
                    <div style={{ ...muted, fontSize: '0.74rem' }}>
                      {[tm(item.reason), t('sync.trash.dates', { deleted: formatDate(item.deleted_at), expires: formatDate(item.expires_at) })].filter(Boolean).join(' · ')}
                    </div>
                  </div>
                  <button type="button" className="btn btn-secondary btn-sm" style={{ minHeight: 36 }} onClick={() => restoreFromTrash(item.id)}>
                    <RotateCcw size={14} /> {t('sync.trash.restore')}
                  </button>
                </div>
              ))}
            </div>
          </details>

          {/* Komplett neu einlesen */}
          <details style={{ borderTop: '1px solid var(--border)', paddingTop: 8 }}>
            <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: '0.9rem', minHeight: 32 }}>{t('sync.reimport.title')}</summary>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8, marginTop: 8 }}>
              <div style={muted}>
                <strong>{t('sync.mode.reimport')}</strong> {t('sync.reimport.text')}
              </div>
              <button type="button" className="btn btn-secondary" style={{ minHeight: 44 }} disabled={running || busy} onClick={() => startPreview('reimport')}>
                {t('sync.reimport.btn')}
              </button>
              <div style={muted}>
                <strong>{t('sync.mode.discard')}</strong> {t('sync.discard.text')}
              </div>
              <button type="button" className="btn btn-danger" style={{ minHeight: 44 }} disabled={running || busy} onClick={() => startPreview('discard')}>
                {t('sync.discard.btn')}
              </button>
              <div style={{ ...muted, fontSize: '0.76rem' }}>{t('sync.backupBeforeBoth')}</div>
            </div>
          </details>
        </>
      )}

      <DiscogsAttribution />
    </div>
  )
}
