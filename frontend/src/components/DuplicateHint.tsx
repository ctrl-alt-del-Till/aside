import { CheckCircle2 } from 'lucide-react'
import type { CollectionItem } from '../types'
import { discogsStatusLabel, locationsText, versionLabel } from '../versions'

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
  if (waiting) parts.push(`${waiting} wartet auf Discogs`)
  if (local) parts.push(`${local} nur lokal`)
  return parts.length ? `, davon ${parts.join(', ')}` : ''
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
            <CheckCircle2 size={16} /> Schon {same.length}x vorhanden ({locationsText(same)}){statusNote(same)}. Weiteres Exemplar hinzufügen?
          </div>
          {same.map((o) => (
            <div key={o.id} style={{ fontSize: '0.78rem', opacity: 0.9, marginLeft: 24 }}>
              • {o.shelf_location?.trim() || 'ohne Standort'} · {o.media_condition || '—'}/{o.sleeve_condition || '—'}
              {discogsStatusLabel(o) ? ` · ${discogsStatusLabel(o)}` : ''}
            </div>
          ))}
        </div>
      )}
      {other.length > 0 && (
        <div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontWeight: 600 }}>
            <CheckCircle2 size={16} /> Andere Version dieses Albums schon vorhanden: {other.length}x{statusNote(other)}
          </div>
          {other.map((o) => (
            <div key={o.id} style={{ fontSize: '0.78rem', opacity: 0.9, marginLeft: 24 }}>
              • {versionLabel(o) || 'Version ohne Angaben'} · {o.shelf_location?.trim() || 'ohne Standort'}
            </div>
          ))}
        </div>
      )}
      <div style={{ fontSize: '0.74rem', opacity: 0.8 }}>Nur ein Hinweis, das Speichern ist trotzdem möglich.</div>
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
      {writeMode !== 'on' && (
        <div>
          Wird vorerst <strong>nur in aside</strong> gespeichert, nicht bei Discogs.
          {hasRelease && !keepLocal && ' Es wartet auf Discogs und wird zugeordnet, sobald du es dort anlegst.'}
        </div>
      )}
      {hasRelease && (
        <label className="checkbox-row" style={{ fontSize: '0.8rem' }}>
          <input type="checkbox" checked={keepLocal} onChange={(e) => onKeepLocal(e.target.checked)} />
          <span>Dauerhaft nur lokal (nie mit Discogs verknüpfen)</span>
        </label>
      )}
    </div>
  )
}
