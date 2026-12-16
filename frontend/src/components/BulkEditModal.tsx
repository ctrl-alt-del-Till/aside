import { FormEvent, useMemo, useState } from 'react'
import { Check, Layers, ListMusic, MapPin, Tag, X } from 'lucide-react'
import { api } from '../api'
import type { CollectionItem, Playlist } from '../types'

interface Props {
  items: CollectionItem[]
  knownLocations: string[]
  customFolders: string[]
  playlists: Playlist[]
  onApplied: (updatedPlaylists?: Playlist[]) => void
  onClose: () => void
  notify: (msg: string) => void
}

export function BulkEditModal({
  items,
  knownLocations,
  customFolders,
  playlists,
  onApplied,
  onClose,
  notify,
}: Props) {
  const [selectedIds, setSelectedIds] = useState<string[]>(() => items.map((x) => x.id))
  const [showList, setShowList] = useState(false)

  const [locAction, setLocAction] = useState<'none' | 'set' | 'clear'>('none')
  const [locValue, setLocValue] = useState('')

  const [circleAction, setCircleAction] = useState<'none' | 'add' | 'remove'>('none')
  const [circleValue, setCircleValue] = useState(customFolders[0] || '')

  const manualPlaylists = useMemo(() => playlists.filter((p) => p.kind === 'manual'), [playlists])
  const [playlistAction, setPlaylistAction] = useState<'none' | 'add' | 'remove'>('none')
  const [playlistId, setPlaylistId] = useState(manualPlaylists[0]?.id || '')

  const [busy, setBusy] = useState(false)

  const selectedSet = useMemo(() => new Set(selectedIds), [selectedIds])

  const hasAnyAction =
    (locAction === 'set' && locValue.trim() !== '') ||
    locAction === 'clear' ||
    (circleAction !== 'none' && circleValue !== '') ||
    (playlistAction !== 'none' && playlistId !== '')

  function toggleOne(id: string) {
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  async function handleApply(e: FormEvent) {
    e.preventDefault()
    if (selectedIds.length === 0 || !hasAnyAction) return
    setBusy(true)
    try {
      const summaryParts: string[] = []

      // 1. Location & Circle bulk update
      const needsItemUpdate =
        locAction === 'clear' ||
        (locAction === 'set' && locValue.trim() !== '') ||
        (circleAction !== 'none' && circleValue !== '')

      if (needsItemUpdate) {
        const res = await api.bulkUpdateItems({
          item_ids: selectedIds,
          shelf_location: locAction === 'set' ? locValue.trim() : locAction === 'clear' ? '' : undefined,
          add_circle: circleAction === 'add' ? circleValue : undefined,
          remove_circle: circleAction === 'remove' ? circleValue : undefined,
        })
        if (locAction === 'set') summaryParts.push(`location → "${locValue.trim()}"`)
        else if (locAction === 'clear') summaryParts.push('cleared location')
        if (circleAction === 'add') summaryParts.push(`added circle "${circleValue}"`)
        else if (circleAction === 'remove') summaryParts.push(`removed circle "${circleValue}"`)
        if (summaryParts.length === 0) summaryParts.push(`updated ${res.updated} records`)
      }

      // 2. Playlist bulk add/remove
      let updatedPlaylists: Playlist[] | undefined
      if (playlistAction !== 'none' && playlistId) {
        const targetPl = manualPlaylists.find((p) => p.id === playlistId)
        if (targetPl) {
          const cur = targetPl.item_ids || []
          const next =
            playlistAction === 'add'
              ? Array.from(new Set([...cur, ...selectedIds]))
              : cur.filter((id) => !selectedSet.has(id))
          const savedPl = await api.updatePlaylist(targetPl.id, { item_ids: next })
          updatedPlaylists = playlists.map((p) => (p.id === savedPl.id ? savedPl : p))
          summaryParts.push(
            playlistAction === 'add' ? `added to "${targetPl.name}"` : `removed from "${targetPl.name}"`
          )
        }
      }

      notify(`Updated ${selectedIds.length} record${selectedIds.length === 1 ? '' : 's'}: ${summaryParts.join(', ')}`)
      onApplied(updatedPlaylists)
      onClose()
    } catch (err) {
      notify(err instanceof Error ? err.message : 'Bulk update failed')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-panel" style={{ maxWidth: 580 }} onClick={(e) => e.stopPropagation()}>
        <div className="modal-header">
          <h2 style={{ fontSize: '1.05rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
            <Layers size={18} color="#f59e0b" /> Bulk Update Filtered Group
          </h2>
          <button type="button" onClick={onClose} aria-label="Close">
            <X size={20} />
          </button>
        </div>

        <form className="modal-body" onSubmit={handleApply} style={{ gap: 14 }}>
          {/* Selection summary */}
          <div
            style={{
              background: 'var(--bg-input)',
              border: '1px solid var(--border)',
              borderRadius: 10,
              padding: '10px 12px',
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
              <span style={{ fontSize: '0.86rem' }}>
                Selected <strong>{selectedIds.length}</strong> of {items.length} matching record{items.length === 1 ? '' : 's'}
              </span>
              <div style={{ display: 'flex', gap: 6 }}>
                <button
                  type="button"
                  className="pill"
                  style={{ padding: '3px 9px', fontSize: '0.74rem' }}
                  onClick={() => setShowList((v) => !v)}
                >
                  {showList ? 'Hide List' : 'Review / Pick Items'}
                </button>
                {selectedIds.length < items.length ? (
                  <button
                    type="button"
                    className="pill"
                    style={{ padding: '3px 9px', fontSize: '0.74rem' }}
                    onClick={() => setSelectedIds(items.map((x) => x.id))}
                  >
                    Select All
                  </button>
                ) : (
                  <button
                    type="button"
                    className="pill"
                    style={{ padding: '3px 9px', fontSize: '0.74rem' }}
                    onClick={() => setSelectedIds([])}
                  >
                    Clear
                  </button>
                )}
              </div>
            </div>

            {showList && (
              <div style={{ maxHeight: 190, overflowY: 'auto', display: 'flex', flexDirection: 'column', gap: 4 }}>
                {items.map((it) => {
                  const checked = selectedSet.has(it.id)
                  return (
                    <button
                      key={it.id}
                      type="button"
                      onClick={() => toggleOne(it.id)}
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        gap: 8,
                        padding: '5px 8px',
                        borderRadius: 7,
                        textAlign: 'left',
                        background: checked ? 'rgba(245, 158, 11, 0.1)' : 'transparent',
                        border: '1px solid var(--border)',
                        fontSize: '0.8rem',
                        color: 'var(--text)',
                        cursor: 'pointer',
                      }}
                    >
                      <span
                        style={{
                          width: 16,
                          height: 16,
                          borderRadius: 4,
                          border: checked ? '1px solid var(--accent)' : '1px solid var(--border)',
                          background: checked ? 'var(--accent)' : 'transparent',
                          color: '#0c0d10',
                          display: 'grid',
                          placeItems: 'center',
                          flexShrink: 0,
                        }}
                      >
                        {checked && <Check size={11} strokeWidth={3} />}
                      </span>
                      <span style={{ fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {it.artist} — {it.title}
                      </span>
                    </button>
                  )
                })}
              </div>
            )}
          </div>

          {/* 1. Shelf / Crate Location */}
          <div className="field">
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
              <MapPin size={14} color="#34d399" /> Shelf / Crate Location
            </label>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              <select
                className="select"
                style={{ width: 'auto', minWidth: 150 }}
                value={locAction}
                onChange={(e) => setLocAction(e.target.value as 'none' | 'set' | 'clear')}
              >
                <option value="none">No change</option>
                <option value="set">Set location to…</option>
                <option value="clear">Clear location</option>
              </select>
              {locAction === 'set' && (
                <>
                  <input
                    className="input"
                    list="vv-bulk-locations"
                    placeholder="e.g. Dining Room / Kallax"
                    value={locValue}
                    onChange={(e) => setLocValue(e.target.value)}
                    style={{ flex: '1 1 200px' }}
                    required
                  />
                  <datalist id="vv-bulk-locations">
                    {knownLocations.map((loc) => (
                      <option key={loc} value={loc} />
                    ))}
                  </datalist>
                </>
              )}
            </div>
          </div>

          {/* 2. Circles */}
          {customFolders.length > 0 && (
            <div className="field">
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                <Tag size={14} color="#f59e0b" /> Circle
              </label>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <select
                  className="select"
                  style={{ width: 'auto', minWidth: 150 }}
                  value={circleAction}
                  onChange={(e) => setCircleAction(e.target.value as 'none' | 'add' | 'remove')}
                >
                  <option value="none">No change</option>
                  <option value="add">Add to Circle…</option>
                  <option value="remove">Remove from Circle…</option>
                </select>
                {circleAction !== 'none' && (
                  <select
                    className="select"
                    style={{ flex: '1 1 180px' }}
                    value={circleValue}
                    onChange={(e) => setCircleValue(e.target.value)}
                  >
                    {customFolders.map((c) => (
                      <option key={c} value={c}>
                        {c}
                      </option>
                    ))}
                  </select>
                )}
              </div>
            </div>
          )}

          {/* 3. Curated Playlists */}
          {manualPlaylists.length > 0 && (
            <div className="field">
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                <ListMusic size={14} color="#f59e0b" /> Curated Playlist
              </label>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <select
                  className="select"
                  style={{ width: 'auto', minWidth: 150 }}
                  value={playlistAction}
                  onChange={(e) => setPlaylistAction(e.target.value as 'none' | 'add' | 'remove')}
                >
                  <option value="none">No change</option>
                  <option value="add">Add all to Playlist…</option>
                  <option value="remove">Remove all from Playlist…</option>
                </select>
                {playlistAction !== 'none' && (
                  <select
                    className="select"
                    style={{ flex: '1 1 180px' }}
                    value={playlistId}
                    onChange={(e) => setPlaylistId(e.target.value)}
                  >
                    {manualPlaylists.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </select>
                )}
              </div>
            </div>
          )}

          <div
            style={{
              display: 'flex',
              justifyContent: 'flex-end',
              gap: 8,
              paddingTop: 10,
              borderTop: '1px solid var(--border)',
            }}
          >
            <button type="button" className="btn btn-secondary btn-sm" onClick={onClose}>
              Cancel
            </button>
            <button
              type="submit"
              className="btn btn-primary btn-sm"
              disabled={busy || selectedIds.length === 0 || !hasAnyAction}
            >
              {busy ? 'Applying…' : `Apply to ${selectedIds.length} Record${selectedIds.length === 1 ? '' : 's'}`}
            </button>
          </div>
        </form>
      </div>
    </div>
  )
}
