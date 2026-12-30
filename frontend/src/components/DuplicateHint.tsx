import { CheckCircle2 } from 'lucide-react'
import type { CollectionItem } from '../types'
import { discogsStatusLabel, locationsText, versionLabel } from '../versions'
import { t } from '../i18n'
import { tn } from '../i18n/rich'

// Hinweis beim Hinzufügen und Scannen: nur hinweisen, nie blockieren.
// Zählt alle Exemplare, auch lokale und auf Discogs wartende.
export function findOwnedCopies(existing: CollectionItem[], releaseId?: number, masterId?: number) {
  const same = releaseId ? existing.filter((x) => x.discogs_release_id === releaseId) : []
  const other =
    masterId && masterId > 0
      ? existing.filter((x) => x.discogs_master_id === masterId && x.discogs_release_id !== releaseId)
      : []
  return { same, other }
}

function statusNote(items: CollectionItem[]): string {
  const waiting = items.filter((i) => i.discogs_pending_since && i.discogs_instance_id == null).length
  const local = items.filter((i) => i.discogs_instance_id == null && !i.discogs_pending_since).length
  const parts = []
  if (waiting) parts.push(t('dup.waiting', { n: waiting }))
  if (local) parts.push(t('dup.local', { n: local }))
  return parts.length ? t('dup.ofWhich', { list: parts.join(', ') }) : ''
}

export function DuplicateHint({ existing, releaseId, masterId }: { existing: CollectionItem[]; releaseId?: number; masterId?: number }) {
  const { same, other } = findOwnedCopies(existing, releaseId, masterId)
  if (same.length === 0 && other.length === 0) return null
  return (
    <div
      style={{
        background: 'var(--accent-soft)',
        border: '1px solid rgba(245, 158, 11, 0.4)',
        color: 'var(--accent)',
        padding: '10px 12px',
        borderRadius: 10,
        fontSize: '0.84rem',
        display: 'flex',
        flexDirection: 'column',
        gap: 6,
      }}
    >
      {same.length > 0 && (
        <div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontWeight: 600 }}>
            <CheckCircle2 size={16} /> {t('dup.same', { n: same.length, locations: locationsText(same), status: statusNote(same) })}
          </div>
          {same.map((o) => (
            <div key={o.id} style={{ fontSize: '0.78rem', opacity: 0.9, marginLeft: 24 }}>
              • {o.shelf_location?.trim() || t('sync.noShelf')} · {o.media_condition || '—'}/{o.sleeve_condition || '—'}
              {discogsStatusLabel(o) ? ` · ${discogsStatusLabel(o)}` : ''}
            </div>
          ))}
        </div>
      )}
      {other.length > 0 && (
        <div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontWeight: 600 }}>
            <CheckCircle2 size={16} /> {t('dup.other', { n: other.length, status: statusNote(other) })}
          </div>
          {other.map((o) => (
            <div key={o.id} style={{ fontSize: '0.78rem', opacity: 0.9, marginLeft: 24 }}>
              • {versionLabel(o) || t('dup.versionUnknown')} · {o.shelf_location?.trim() || t('sync.noShelf')}
            </div>
          ))}
        </div>
      )}
      <div style={{ fontSize: '0.74rem', opacity: 0.8 }}>{t('dup.onlyHint')}</div>
    </div>
  )
}

// Solange nichts zu Discogs geschrieben wird: klar sagen, dass nur lokal gespeichert wird.
export function LocalSaveNotice({
  writeMode,
  keepLocal,
  onKeepLocal,
  hasRelease,
}: {
  writeMode: string
  keepLocal: boolean
  onKeepLocal: (v: boolean) => void
  hasRelease: boolean
}) {
  return (
    <div style={{ fontSize: '0.8rem', color: 'var(--text-muted)', display: 'flex', flexDirection: 'column', gap: 4 }}>
      {writeMode === 'off' && (
        <div>
          {tn('dup.localOnly', { aside: <strong>{t('dup.onlyInAside')}</strong> })}
          {hasRelease && !keepLocal && ` ${t('dup.willWait')}`}
        </div>
      )}
      {writeMode !== 'off' && hasRelease && !keepLocal && (
        <div data-testid="add-to-discogs-notice">{writeMode === 'on' ? t('dup.willAdd') : t('dup.willAddDry')}</div>
      )}
      {writeMode !== 'off' && (!hasRelease || keepLocal) && <div>{tn('dup.localOnly', { aside: <strong>{t('dup.onlyInAside')}</strong> })}</div>}
      {hasRelease && (
        <label className="checkbox-row" style={{ fontSize: '0.8rem' }}>
          <input type="checkbox" checked={keepLocal} onChange={(e) => onKeepLocal(e.target.checked)} />
          <span>{t('dup.keepLocal')}</span>
        </label>
      )}
    </div>
  )
}

// Schlüssel je Speichern-Vorgang: doppeltes Antippen legt nur ein Exemplar an.
// crypto.randomUUID gibt es nur über HTTPS; im Heimnetz über http ein Ersatz.
export function newClientKey(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function' && globalThis.isSecureContext) return c.randomUUID()
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}-${Math.random().toString(36).slice(2)}`
}
