import { useState } from 'react'
import { AlertTriangle, Clock } from 'lucide-react'
import { api } from '../api'
import type { CollectionItem, OutboxKind } from '../types'
import { t } from '../i18n'
import type { DiscogsMeta } from '../discogsMeta'
import { refreshOutboxItems, useOutboxItems, type WriteState } from '../outbox'

// Bewertung und Discogs-Ordner eines verknüpften Exemplars. Mit
// DISCOGS_WRITE_MODE=off nur lesbar; sonst wird jede Änderung lokal
// gespeichert und in die Warteschlange zu Discogs gestellt.

export function ratingText(v: unknown): string {
  const n = Math.max(0, Math.min(5, Number(v) || 0))
  return n ? '★'.repeat(n) + '☆'.repeat(5 - n) : t('common.none')
}

export function folderText(v: unknown, folders: Record<number, string>): string {
  const n = Number(v)
  return folders[n] || String(v ?? '—')
}

export function outboxValueText(kind: OutboxKind, v: unknown, folders: Record<number, string>): string {
  if (kind === 'rating' || kind === 'want_rating') return ratingText(v)
  if (kind === 'want_add') return v === true ? t('outbox.wantAddValue') : '—'
  if (kind === 'want_remove') return v === true ? t('outbox.wantRemoveValue') : '—'
  if (kind === 'folder') return folderText(v, folders)
  if (kind === 'remove') return v === true ? t('outbox.removeValue') : '—'
  if (kind === 'add') {
    // Hinzufügen: Wert ist { folder_id }, Ausgangswert leer
    const f = v && typeof v === 'object' ? (v as { folder_id?: number }).folder_id : undefined
    return f ? t('outbox.addTo', { folder: folderText(f, folders) }) : '—'
  }
  // Zustand und Notizen: Text, leer als „—“
  const s = typeof v === 'string' ? v : ''
  return s === '' ? '—' : s
}

export function WriteStatePill({ state, compact = false }: { state: WriteState; compact?: boolean }) {
  const failed = state === 'failed'
  const label = failed ? t('record.writeState.failed') : t('record.writeState.pending')
  return (
    <span
      className={`write-pill ${failed ? 'write-pill-failed' : ''}`}
      title={label}
      aria-label={label}
    >
      {failed ? <AlertTriangle size={10} /> : <Clock size={10} />}
      {!compact && label}
    </span>
  )
}

const row = { display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' as const }
const lbl = { color: 'var(--text-muted)' }

export function DiscogsValues({
  item,
  meta,
  onUpdated,
  notify,
}: {
  item: CollectionItem
  meta: DiscogsMeta | null
  onUpdated: (item: CollectionItem) => void
  notify: (msg: string) => void
}) {
  const writeStates = useOutboxItems()
  const [busy, setBusy] = useState(false)
  const mode = meta?.writeMode || 'off'
  const editable = mode !== 'off'
  const folders = meta?.folders || {}
  const state = writeStates[item.id]

  async function change(c: { rating?: number; folder_id?: number }) {
    setBusy(true)
    try {
      const updated = await api.setItemDiscogs(item.id, c)
      onUpdated({ ...item, discogs_rating: updated.discogs_rating, discogs_folder_id: updated.discogs_folder_id, updated_at: updated.updated_at })
      await refreshOutboxItems()
      notify(mode === 'on' ? t('record.discogsQueued') : t('record.discogsQueuedDry'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('record.statusFailed'))
    } finally {
      setBusy(false)
    }
  }

  const rating = item.discogs_rating || 0
  const folderIds = Object.keys(folders)
    .map(Number)
    .filter((id) => id !== 0)
    .sort((a, b) => a - b)

  return (
    <>
      <div style={row}>
        <strong style={lbl}>{t('record.f.writeState')}</strong>
        {state ? (
          <WriteStatePill state={state} />
        ) : (
          <span>{t('record.writeState.synced')}</span>
        )}
        {state && mode === 'dry-run' && <span style={{ fontSize: '0.74rem', color: 'var(--text-muted)' }}>{t('record.writeState.dryRun')}</span>}
      </div>
      {item.discogs_folder_id != null && !editable && (
        <div>
          <strong style={lbl}>{t('record.f.discogsFolder')}</strong> {folderText(item.discogs_folder_id, folders)}
        </div>
      )}
      {editable && (
        <label style={row}>
          <strong style={lbl}>{t('record.f.discogsFolder')}</strong>
          <select
            className="select"
            style={{ flex: '1 1 160px', minHeight: 40 }}
            value={item.discogs_folder_id ?? ''}
            disabled={busy}
            onChange={(e) => change({ folder_id: Number(e.target.value) })}
          >
            {item.discogs_folder_id != null && !folderIds.includes(item.discogs_folder_id) && (
              <option value={item.discogs_folder_id}>{item.discogs_folder_id}</option>
            )}
            {folderIds.map((id) => (
              <option key={id} value={id}>
                {folders[id]}
              </option>
            ))}
          </select>
        </label>
      )}
      <div style={row}>
        <strong style={lbl}>{t('record.f.rating')}</strong>
        {editable ? (
          <span role="group" aria-label={t('record.f.rating')} style={{ display: 'inline-flex', gap: 2 }}>
            {[1, 2, 3, 4, 5].map((n) => (
              <button
                key={n}
                type="button"
                className="rating-star"
                disabled={busy}
                aria-pressed={rating >= n}
                aria-label={t('record.ratingStar', { n })}
                onClick={() => change({ rating: rating === n ? 0 : n })}
              >
                {rating >= n ? '★' : '☆'}
              </button>
            ))}
            {rating > 0 && (
              <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => change({ rating: 0 })}>
                {t('record.ratingClear')}
              </button>
            )}
          </span>
        ) : (
          <span>{ratingText(rating)}</span>
        )}
      </div>
    </>
  )
}
