import { useCallback, useEffect, useState } from 'react'
import { Send } from 'lucide-react'
import { api, ApiError } from '../api'
import type { OutboxConflict, OutboxEntry, OutboxStatus } from '../types'
import { fmtDateTime, t, tm, type MessageKey } from '../i18n'
import { useDiscogsMeta } from '../discogsMeta'
import { refreshOutboxItems } from '../outbox'
import { Notice } from './DiscogsSyncSection'
import { folderText, outboxValueText } from './DiscogsValues'

// Änderungen zu Discogs: Warteschlange, Probelauf, „Senden starten“ und Konflikte.

const muted = { fontSize: '0.84rem', color: 'var(--text-muted)' }
const OPEN = new Set(['pending', 'sending', 'unclear', 'verifying', 'failed'])
const SHOW_FIRST = 20

export function OutboxSection({ onChanged, notify }: { onChanged?: () => void; notify: (msg: string) => void }) {
  const [st, setSt] = useState<OutboxStatus | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [showAll, setShowAll] = useState(false)
  const [releaseWord, setReleaseWord] = useState({ collection: '', want: '' })
  const meta = useDiscogsMeta()
  const folders = meta?.folders || {}

  const load = useCallback(async () => {
    try {
      setSt(await api.outboxStatus())
      setError('')
    } catch (err) {
      setError(err instanceof Error ? err.message : t('outbox.loadFailed'))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const waiting = (st?.counts.pending || 0) + (st?.counts.verifying || 0) > 0
  useEffect(() => {
    if (!waiting) return
    const id = window.setInterval(() => void load(), 10000)
    return () => window.clearInterval(id)
  }, [waiting, load])

  async function act(fn: () => Promise<unknown>, done?: string) {
    setBusy(true)
    try {
      await fn()
      if (done) notify(done)
      onChanged?.()
    } catch (err) {
      notify(err instanceof Error ? err.message : t('outbox.actionFailed'))
      if (err instanceof ApiError && err.code === 'outbox_list_changed') setError(err.message)
    } finally {
      await load()
      await refreshOutboxItems()
      setBusy(false)
    }
  }

  if (!st) {
    return error ? (
      <div className="card">
        <Notice tone="error">{error}</Notice>
      </div>
    ) : null
  }

  const open = st.entries.filter((e) => OPEN.has(e.state))
  const recent = st.entries.filter((e) => !OPEN.has(e.state))
  const sendable = st.counts.pending
  const visible = showAll ? open : open.slice(0, SHOW_FIRST)
  const needConfirm = st.mode === 'on' && !st.confirmed

  return (
    <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="outbox-section">
      <div>
        <h3 style={{ fontSize: '1rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
          <Send size={18} color="var(--accent)" /> {t('outbox.title')}
        </h3>
        <p style={{ ...muted, marginTop: 2 }}>{t(`outbox.mode.${st.mode}` as MessageKey)}</p>
      </div>

      {error && <Notice tone="error">{error}</Notice>}
      {st.paused && (
        <Notice tone="warn">{t('outbox.paused', { time: fmtDateTime(st.paused.until), reason: tm(st.paused.reason) })}</Notice>
      )}

      {needConfirm && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <Notice tone="warn">{sendable ? t('outbox.confirmIntro') : t('outbox.confirmEmpty')}</Notice>
          <button
            type="button"
            className="btn btn-primary"
            style={{ minHeight: 44 }}
            disabled={busy}
            onClick={() => {
              if (!window.confirm(t('outbox.confirmAsk', { n: sendable }))) return
              void act(() => api.outboxConfirm(st.confirm_fingerprint), t('outbox.confirmDone'))
            }}
          >
            <Send size={15} /> {t('outbox.confirmBtn', { n: sendable })}
          </button>
        </div>
      )}
      {st.mode === 'on' && st.confirmed && st.confirmed_at && (
        <div style={muted}>{t('outbox.confirmed', { date: fmtDateTime(st.confirmed_at) })}</div>
      )}

      <div style={muted}>{t('outbox.counts', { pending: st.counts.pending, failed: st.counts.failed })}</div>
      {st.counts.verifying > 0 && <div style={muted}>{t('outbox.countsVerifying', { n: st.counts.verifying })}</div>}
      {open.length === 0 && <div style={muted}>{t('outbox.empty')}</div>}
      {/* Schutz vor Massenlöschung: Sammlung und Wantlist getrennt gezählt und freigegeben */}
      {([
        ['collection', st.removals],
        ['want', st.want_removals],
      ] as const).map(([kind, rm]) =>
        rm?.blocked ? (
          <div key={kind} data-testid={kind === 'want' ? 'want-removals-blocked' : 'removals-blocked'} style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <Notice tone="error">
              {t(kind === 'want' ? 'outbox.wantRemovals.blocked' : 'outbox.removals.blocked', { open: rm.open, sent: rm.sent_24h, limit: rm.limit })}
            </Notice>
            <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: '0.84rem' }}>
              {t('outbox.removals.typeWord', { word: t('outbox.removals.word') })}
              <input
                className="input"
                value={releaseWord[kind]}
                onChange={(e) => setReleaseWord({ ...releaseWord, [kind]: e.target.value })}
                autoComplete="off"
              />
            </label>
            <button
              type="button"
              className="btn btn-sm btn-danger"
              disabled={busy || releaseWord[kind].trim() !== t('outbox.removals.word')}
              onClick={() =>
                void act(async () => {
                  await api.outboxReleaseRemovals(releaseWord[kind].trim(), kind === 'want' ? 'want' : undefined)
                  setReleaseWord({ ...releaseWord, [kind]: '' })
                }, t('outbox.removals.released'))
              }
            >
              {t(kind === 'want' ? 'outbox.wantRemovals.release' : 'outbox.removals.release', { n: rm.unreleased })}
            </button>
          </div>
        ) : null,
      )}
      {visible.map((e) => (
        <EntryRow
          key={e.id}
          e={e}
          folders={folders}
          showDry={st.mode !== 'on' || !st.confirmed}
          busy={busy}
          onCancel={() => {
            if (!window.confirm(t('outbox.cancelConfirm'))) return
            void act(async () => {
              const res = await api.outboxCancel(e.id)
              // Verworfenes Löschen: Exemplar zurück aus dem Papierkorb, sonst Hinweis.
              notify(res.restored ? t('outbox.removeCancelled') : res.trash_missing ? t('outbox.removeCancelledTrashMissing') : t('outbox.cancelled'))
            })
          }}
          onRetry={() => void act(() => api.outboxRetry(e.id))}
          onAdopt={(iid) => void act(() => api.outboxAdopt(e.id, iid), t('outbox.adopted'))}
        />
      ))}

      {visible.length < open.length && (
        <button type="button" className="btn btn-sm btn-secondary" onClick={() => setShowAll(true)}>
          {t('outbox.showAll', { n: open.length })}
        </button>
      )}

      {st.conflicts.length > 0 && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <h4 style={{ fontSize: '0.92rem', fontWeight: 700 }}>{t('outbox.conflicts')}</h4>
          {st.conflicts.map((c) => (
            <ConflictRow
              key={c.id}
              c={c}
              folders={folders}
              busy={busy}
              canTake={st.mode !== 'off'}
              onTake={() => void act(() => api.conflictTakeDiscogs(c.id), t('outbox.taken'))}
              onDismiss={() => void act(() => api.conflictDismiss(c.id))}
            />
          ))}
        </div>
      )}

      {recent.length > 0 && (
        <details>
          <summary style={{ cursor: 'pointer', fontSize: '0.86rem' }}>{t('outbox.recent', { n: recent.length })}</summary>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 8 }}>
            {recent.map((e) => (
              <div key={e.id} style={muted}>
                {e.label} · {changeText(e, folders)} · {stateText(e.state)}
                {e.error ? ` · ${tm(e.error)}` : ''}
              </div>
            ))}
          </div>
        </details>
      )}
    </div>
  )
}

function stateText(s: OutboxEntry['state']) {
  return t(`outbox.state.${s}` as MessageKey)
}

function changeText(e: OutboxEntry, folders: Record<number, string>) {
  return t('outbox.change', {
    field: t(`outbox.kind.${e.kind}` as MessageKey),
    from: outboxValueText(e.kind, e.base, folders),
    to: outboxValueText(e.kind, e.value, folders),
  })
}

function EntryRow({
  e,
  folders,
  showDry,
  busy,
  onCancel,
  onRetry,
  onAdopt,
}: {
  e: OutboxEntry
  folders: Record<number, string>
  showDry: boolean
  busy: boolean
  onCancel: () => void
  onRetry: () => void
  onAdopt: (instanceId: number) => void
}) {
  const dr = e.dry_run
  // Hinzufügen und Löschen mit unklarem Ausgang lassen sich erst nach dem Nachsehen verwerfen.
  const cancellable =
    e.state === 'pending' || e.state === 'failed' || (e.state === 'unclear' && e.kind !== 'add' && e.kind !== 'remove' && e.kind !== 'want_remove')
  // Mehrere neue Exemplare bei Discogs: das richtige auswählen
  const candidates =
    e.state === 'failed' && e.error?.code === 'outbox_add_ambiguous'
      ? ((e.error.params?.candidates as Array<{ instance_id: number; folder_id: number; date_added: string }>) || [])
      : []
  return (
    <div
      data-testid="outbox-entry"
      style={{ border: '1px solid var(--border)', borderRadius: 10, padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 6 }}
    >
      <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
        <strong style={{ fontSize: '0.88rem', minWidth: 0, overflowWrap: 'anywhere' }}>{e.label}</strong>
        <span className={`write-pill ${e.state === 'failed' ? 'write-pill-failed' : ''}`}>{stateText(e.state)}</span>
      </div>
      <div style={{ fontSize: '0.86rem' }}>{changeText(e, folders)}</div>
      {e.error && e.state === 'failed' && <Notice tone="error">{tm(e.error)}</Notice>}
      {dr?.after_add && showDry && <div style={muted}>{t('outbox.afterAdd')}</div>}
      {(e.state === 'verifying' || (e.state === 'unclear' && e.kind === 'add')) && e.next_check_at && (
        <div style={muted}>{t('outbox.nextCheck', { date: fmtDateTime(e.next_check_at) })}</div>
      )}
      {candidates.length > 0 && (
        <div data-testid="add-candidates" style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
          {candidates.map((c) => (
            <div key={c.instance_id} style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', fontSize: '0.82rem' }}>
              <span style={{ flex: '1 1 160px', minWidth: 0 }}>
                {t('outbox.candidate', {
                  id: String(c.instance_id),
                  folder: folderText(c.folder_id, folders),
                  date: c.date_added ? fmtDateTime(c.date_added) : '—',
                })}
              </span>
              <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => onAdopt(c.instance_id)}>
                {t('outbox.adopt')}
              </button>
            </div>
          ))}
        </div>
      )}
      {showDry && (
        <div style={muted}>
          {!dr && t('outbox.dry.pending')}
          {dr?.outcome === 'send' && t('outbox.dry.send')}
          {dr?.outcome === 'nothing' && t('outbox.dry.nothing')}
          {dr?.outcome === 'gone' && t('outbox.dry.gone')}
          {dr?.outcome === 'check' && t('outbox.dry.check')}
          {dr?.conflict && (
            <div style={{ color: '#fcd34d' }}>{t('outbox.dry.conflict', { value: outboxValueText(e.kind, dr.discogs_value, folders) })}</div>
          )}
        </div>
      )}
      {dr?.method && (
        <details>
          <summary style={{ cursor: 'pointer', fontSize: '0.8rem', color: 'var(--text-muted)' }}>{t('outbox.request')}</summary>
          <code style={{ display: 'block', fontSize: '0.76rem', overflowWrap: 'anywhere', marginTop: 4 }}>
            {dr.method} {dr.path} {dr.body ? JSON.stringify(dr.body) : ''}
          </code>
        </details>
      )}
      {(cancellable || e.state === 'failed') && (
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
          {e.state === 'failed' && candidates.length === 0 && (
            <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={onRetry}>
              {t('outbox.retry')}
            </button>
          )}
          {cancellable && (
            <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={onCancel}>
              {t('outbox.cancel')}
            </button>
          )}
        </div>
      )}
    </div>
  )
}

function ConflictRow({
  c,
  folders,
  busy,
  canTake,
  onTake,
  onDismiss,
}: {
  c: OutboxConflict
  folders: Record<number, string>
  busy: boolean
  canTake: boolean
  onTake: () => void
  onDismiss: () => void
}) {
  const local = outboxValueText(c.kind, c.local_value, folders)
  const field = t(`outbox.kind.${c.kind}` as MessageKey)
  return (
    <div
      data-testid="outbox-conflict"
      style={{ border: '1px solid rgba(245, 158, 11, 0.45)', borderRadius: 10, padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 6 }}
    >
      <strong style={{ fontSize: '0.88rem', overflowWrap: 'anywhere' }}>{c.label}</strong>
      <div style={{ fontSize: '0.84rem' }}>
        {c.reason === 'both_changed'
          ? t('outbox.conflictBoth', { field, local, discogs: outboxValueText(c.kind, c.discogs_value, folders) })
          : t('outbox.conflictGone', { field, local })}
      </div>
      <div style={muted}>{fmtDateTime(c.created_at)}</div>
      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
        {c.reason === 'both_changed' && canTake && (
          <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={onTake}>
            {t('outbox.takeDiscogs')}
          </button>
        )}
        <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={onDismiss}>
          {t('outbox.dismiss')}
        </button>
      </div>
    </div>
  )
}
