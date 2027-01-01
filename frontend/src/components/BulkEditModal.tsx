import { FormEvent, useMemo, useState } from 'react'
import { BulkCustomFields, bulkCustomPatch, bulkCustomClears, type BulkCustomState } from './BulkCustomFields'
import { useCustomFields } from '../customFields'
import type { CustomUndoChange } from '../api'
import { Check, Disc3, Layers, ListMusic, MapPin, Tag, X } from 'lucide-react'
import { api } from '../api'
import type { CollectionItem, Playlist } from '../types'
import { t, tp } from '../i18n'
import { tn } from '../i18n/rich'
import { LocationPicker } from './LocationPicker'
import { useDiscogsMeta } from '../discogsMeta'
import { refreshOutboxItems } from '../outbox'

interface Props {
  items: CollectionItem[]
  customFolders: string[]
  playlists: Playlist[]
  onApplied: (updatedPlaylists?: Playlist[], undo?: { changes: CustomUndoChange[]; n: number }) => void
  onClose: () => void
  notify: (msg: string) => void
}

export function BulkEditModal({
  items,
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

  // Discogs-Werte (nur verknüpfte Exemplare, nur wenn Schreiben nicht aus ist)
  const meta = useDiscogsMeta()
  const [dcFolder, setDcFolder] = useState('')
  const [dcRating, setDcRating] = useState('')
  const linkedCount = items.filter((x) => selectedIds.includes(x.id) && x.discogs_instance_id != null).length
  const discogsEditable = !!meta && meta.writeMode !== 'off' && items.some((x) => x.discogs_instance_id != null)
  const folderIds = Object.keys(meta?.folders || {})
    .map(Number)
    .filter((id) => id !== 0)
    .sort((a, b) => a - b)

  const [busy, setBusy] = useState(false)

  // Eigene Felder: je Feld „nicht ändern“ (Standard), „setzen auf …“, „Heute“
  // (Datum) oder „leeren“ (nur nach Rückfrage mit Zahl der Platten).
  const customFields = useCustomFields().fields
  const [custom, setCustom] = useState<BulkCustomState>({})
  const [confirmClear, setConfirmClear] = useState(false)
  const customPatch = bulkCustomPatch(customFields, custom)
  const customClears = bulkCustomClears(customFields, custom)

  const selectedSet = useMemo(() => new Set(selectedIds), [selectedIds])

  const hasAnyAction =
    (locAction === 'set' && locValue.trim() !== '') ||
    locAction === 'clear' ||
    (circleAction !== 'none' && circleValue !== '') ||
    (playlistAction !== 'none' && playlistId !== '') ||
    (discogsEditable && (dcFolder !== '' || dcRating !== '')) ||
    (customPatch !== null && Object.keys(customPatch).length > 0)

  function toggleOne(id: string) {
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  async function handleApply(e: FormEvent) {
    e.preventDefault()
    if (selectedIds.length === 0 || !hasAnyAction || customPatch === null) return
    // Leeren nie ohne Rückfrage.
    if (customClears.length > 0 && !confirmClear) {
      setConfirmClear(true)
      return
    }
    setConfirmClear(false)
    setBusy(true)
    try {
      const summaryParts: string[] = []

      // 1. Location & Circle bulk update
      const hasCustom = Object.keys(customPatch).length > 0
      let undo: { changes: CustomUndoChange[]; n: number } | undefined
      const needsItemUpdate =
        hasCustom ||
        locAction === 'clear' ||
        (locAction === 'set' && locValue.trim() !== '') ||
        (circleAction !== 'none' && circleValue !== '') ||
        (discogsEditable && (dcFolder !== '' || dcRating !== ''))

      if (needsItemUpdate) {
        const res = await api.bulkUpdateItems({
          item_ids: selectedIds,
          shelf_location: locAction === 'set' ? locValue.trim() : locAction === 'clear' ? '' : undefined,
          add_circle: circleAction === 'add' ? circleValue : undefined,
          remove_circle: circleAction === 'remove' ? circleValue : undefined,
          discogs_folder_id: discogsEditable && dcFolder !== '' ? Number(dcFolder) : undefined,
          discogs_rating: discogsEditable && dcRating !== '' ? Number(dcRating) : undefined,
          custom_values_patch: hasCustom ? customPatch : undefined,
        })
        if (hasCustom) {
          const changes = res.custom_undo || []
          undo = { changes, n: new Set(changes.map((c) => c.id)).size }
          summaryParts.push(tp('bulk.sum.custom', undo.n))
        }
        if (res.discogs_queued !== undefined && (dcFolder !== '' || dcRating !== '')) {
          summaryParts.push(t('bulk.sum.discogs', { n: res.discogs_queued, skipped: res.discogs_skipped || 0 }))
          void refreshOutboxItems()
        }
        if (locAction === 'set') summaryParts.push(t('bulk.sum.location', { v: locValue.trim() }))
        else if (locAction === 'clear') summaryParts.push(t('bulk.sum.locationCleared'))
        if (circleAction === 'add') summaryParts.push(t('bulk.sum.groupAdded', { v: circleValue }))
        else if (circleAction === 'remove') summaryParts.push(t('bulk.sum.groupRemoved', { v: circleValue }))
        if (summaryParts.length === 0) summaryParts.push(tp('bulk.sum.updated', res.updated))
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
            playlistAction === 'add' ? t('bulk.sum.plAdded', { v: targetPl.name }) : t('bulk.sum.plRemoved', { v: targetPl.name })
          )
        }
      }

      notify(tp('bulk.done', selectedIds.length, { list: summaryParts.join(', ') }))
      onApplied(updatedPlaylists, undo)
      onClose()
    } catch (err) {
      notify(err instanceof Error ? err.message : t('bulk.failed'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-panel" style={{ maxWidth: 580 }} onClick={(e) => e.stopPropagation()}>
        <div className="modal-header">
          <h2 style={{ fontSize: '1.05rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
            <Layers size={18} color="#f59e0b" /> {t('bulk.title')}
          </h2>
          <button type="button" onClick={onClose} aria-label={t('common.close')}>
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
                {tn('bulk.selected', { n: <strong>{selectedIds.length}</strong>, total: String(items.length) })}
              </span>
              <div style={{ display: 'flex', gap: 6 }}>
                <button
                  type="button"
                  className="pill"
                  style={{ padding: '3px 9px', fontSize: '0.74rem' }}
                  onClick={() => setShowList((v) => !v)}
                >
                  {showList ? t('artists.hide') : t('bulk.pick')}
                </button>
                {selectedIds.length < items.length ? (
                  <button
                    type="button"
                    className="pill"
                    style={{ padding: '3px 9px', fontSize: '0.74rem' }}
                    onClick={() => setSelectedIds(items.map((x) => x.id))}
                  >
                    {t('bulk.selectAll')}
                  </button>
                ) : (
                  <button
                    type="button"
                    className="pill"
                    style={{ padding: '3px 9px', fontSize: '0.74rem' }}
                    onClick={() => setSelectedIds([])}
                  >
                    {t('bulk.clear')}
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
              <MapPin size={14} color="#34d399" /> {t('record.f.locationLabel')}
            </label>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              <select
                className="select"
                style={{ width: 'auto', minWidth: 150 }}
                value={locAction}
                onChange={(e) => setLocAction(e.target.value as 'none' | 'set' | 'clear')}
              >
                <option value="none">{t('bulk.noChange')}</option>
                <option value="set">{t('bulk.setLocation')}</option>
                <option value="clear">{t('bulk.clearLocation')}</option>
              </select>
              {locAction === 'set' && (
                <div style={{ flex: '1 1 220px', minWidth: 0 }}>
                  <LocationPicker value={locValue} onChange={setLocValue} allowNone={false} />
                </div>
              )}
            </div>
          </div>

          {/* 2. Circles */}
          {customFolders.length > 0 && (
            <div className="field">
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                <Tag size={14} color="#f59e0b" /> {t('bulk.group')}
              </label>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <select
                  className="select"
                  style={{ width: 'auto', minWidth: 150 }}
                  value={circleAction}
                  onChange={(e) => setCircleAction(e.target.value as 'none' | 'add' | 'remove')}
                >
                  <option value="none">{t('bulk.noChange')}</option>
                  <option value="add">{t('bulk.addGroup')}</option>
                  <option value="remove">{t('bulk.removeGroup')}</option>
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

          {/* Discogs-Werte */}
          {discogsEditable && (
            <div className="field">
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                <Disc3 size={14} color="#f59e0b" /> {t('bulk.discogsTitle', { n: linkedCount })}
              </label>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <select
                  className="select"
                  style={{ flex: '1 1 160px' }}
                  aria-label={t('bulk.discogsFolder')}
                  value={dcFolder}
                  onChange={(e) => setDcFolder(e.target.value)}
                >
                  <option value="">{t('bulk.discogsFolderNoChange')}</option>
                  {folderIds.map((id) => (
                    <option key={id} value={id}>
                      {meta?.folders[id]}
                    </option>
                  ))}
                </select>
                <select
                  className="select"
                  style={{ flex: '1 1 140px' }}
                  aria-label={t('bulk.discogsRating')}
                  value={dcRating}
                  onChange={(e) => setDcRating(e.target.value)}
                >
                  <option value="">{t('bulk.discogsRatingNoChange')}</option>
                  {[0, 1, 2, 3, 4, 5].map((n) => (
                    <option key={n} value={n}>
                      {n === 0 ? t('common.none') : '★'.repeat(n)}
                    </option>
                  ))}
                </select>
              </div>
            </div>
          )}

          <BulkCustomFields
            fields={customFields}
            state={custom}
            onChange={(next) => {
              setCustom(next)
              setConfirmClear(false)
            }}
          />

          {/* 3. Curated Playlists */}
          {manualPlaylists.length > 0 && (
            <div className="field">
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                <ListMusic size={14} color="#f59e0b" /> {t('bulk.playlist')}
              </label>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <select
                  className="select"
                  style={{ width: 'auto', minWidth: 150 }}
                  value={playlistAction}
                  onChange={(e) => setPlaylistAction(e.target.value as 'none' | 'add' | 'remove')}
                >
                  <option value="none">{t('bulk.noChange')}</option>
                  <option value="add">{t('bulk.addPlaylist')}</option>
                  <option value="remove">{t('bulk.removePlaylist')}</option>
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

          {confirmClear && (
            <div role="alert" data-testid="bulk-clear-confirm" className="card" style={{ borderLeft: '3px solid #f87171', display: 'flex', flexDirection: 'column', gap: 6 }}>
              <strong style={{ fontSize: '0.88rem' }}>{t('bulk.clearConfirmTitle')}</strong>
              {customClears.map((f) => {
                const n = items.filter((x) => selectedSet.has(x.id) && x.custom_values?.[f.id] !== undefined).length
                return (
                  <span key={f.id} style={{ fontSize: '0.84rem' }}>
                    {tp('bulk.clearConfirmField', n, { name: f.name, total: selectedIds.length })}
                  </span>
                )
              })}
              <span style={{ fontSize: '0.78rem', color: 'var(--text-muted)' }}>{t('bulk.clearConfirmHint')}</span>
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
            <button type="button" className="btn btn-secondary btn-sm" onClick={confirmClear ? () => setConfirmClear(false) : onClose}>
              {t('common.cancel')}
            </button>
            <button
              type="submit"
              className="btn btn-primary btn-sm"
              disabled={busy || selectedIds.length === 0 || !hasAnyAction}
            >
              {busy ? t('bulk.applying') : confirmClear ? t('bulk.clearConfirmApply') : tp('bulk.apply', selectedIds.length)}
            </button>
          </div>
        </form>
      </div>
    </div>
  )
}
