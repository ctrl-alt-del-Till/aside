import { FormEvent, useMemo, useState } from 'react'
import { Check, Disc3, ListMusic, Plus, Search, Sparkles, Trash2, X } from 'lucide-react'
import { api } from '../api'
import { applyVaultFilter, countDrawerFilters, EMPTY_FILTER, type VaultFilter } from '../filters'
import type { CollectionItem, Playlist } from '../types'
import { t, tp } from '../i18n'

interface Props {
  allItems: CollectionItem[]
  currentFilter: VaultFilter
  editingPlaylist?: Playlist | null
  initialMode?: 'manual' | 'smart'
  // Die Liste zeigt ähnliche statt genauer Treffer: der aktuelle Filter lässt
  // sich dann nicht als automatische Playlist speichern.
  fuzzySearch?: boolean
  onSaved: (playlist: Playlist) => void
  onDeleted?: (id: string) => void
  onClose: () => void
  notify: (msg: string) => void
}

export function PlaylistModal({
  allItems,
  currentFilter,
  editingPlaylist,
  initialMode = 'manual',
  fuzzySearch = false,
  onSaved,
  onDeleted,
  onClose,
  notify,
}: Props) {
  const isEditing = Boolean(editingPlaylist)
  const hasCurrentFilter = Boolean(
    currentFilter.q || currentFilter.media !== 'all' || countDrawerFilters(currentFilter) > 0
  )

  const [kind, setKind] = useState<'manual' | 'smart'>(
    editingPlaylist?.kind || (fuzzySearch && initialMode === 'smart' ? 'manual' : initialMode),
  )
  const [name, setName] = useState(editingPlaylist?.name || '')
  const [description, setDescription] = useState(editingPlaylist?.description || '')
  const [selectedIds, setSelectedIds] = useState<string[]>(editingPlaylist?.item_ids || [])
  const [replaceSmartFilter, setReplaceSmartFilter] = useState(false)
  const [itemSearch, setItemSearch] = useState('')
  const [showOnlySelected, setShowOnlySelected] = useState(false)
  const [saving, setSaving] = useState(false)
  const [deleting, setDeleting] = useState(false)

  const selectedSet = useMemo(() => new Set(selectedIds), [selectedIds])

  const currentViewMatches = useMemo(
    () => (hasCurrentFilter ? applyVaultFilter(allItems, currentFilter) : []),
    [allItems, currentFilter, hasCurrentFilter]
  )

  const smartMatchItems = useMemo(() => {
    const f: VaultFilter =
      isEditing && editingPlaylist?.kind === 'smart' && editingPlaylist.filter && !replaceSmartFilter
        ? { ...EMPTY_FILTER, ...(editingPlaylist.filter as Partial<VaultFilter>) }
        : currentFilter
    return applyVaultFilter(allItems, f)
  }, [allItems, currentFilter, editingPlaylist, isEditing, replaceSmartFilter])
  const smartMatchCount = smartMatchItems.length

  const filteredCatalog = useMemo(() => {
    const q = itemSearch.trim().toLowerCase()
    let list = showOnlySelected ? allItems.filter((it) => selectedSet.has(it.id)) : allItems
    if (q) {
      list = list.filter(
        (it) =>
          (it.artist || '').toLowerCase().includes(q) ||
          (it.title || '').toLowerCase().includes(q) ||
          (it.label || '').toLowerCase().includes(q) ||
          (it.genres || []).some((g) => g.toLowerCase().includes(q)) ||
          (it.styles || []).some((s) => s.toLowerCase().includes(q))
      )
    }
    return list.slice(0, 80)
  }, [allItems, itemSearch, showOnlySelected, selectedSet])

  function toggleItem(id: string) {
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault()
    if (!name.trim()) return
    if (fuzzySearch && kind === 'smart' && (!isEditing || replaceSmartFilter)) {
      notify(t('search.fuzzyLocked'))
      return
    }
    setSaving(true)
    try {
      let saved: Playlist
      if (isEditing && editingPlaylist) {
        saved = await api.updatePlaylist(editingPlaylist.id, {
          name: name.trim(),
          description: description.trim(),
          kind,
          item_ids: kind === 'manual' ? selectedIds : [],
          filter:
            kind === 'smart' && replaceSmartFilter
              ? (currentFilter as unknown as Record<string, unknown>)
              : undefined,
        })
        notify(t('pl.updated', { name: saved.name }))
      } else {
        saved = await api.createPlaylist({
          name: name.trim(),
          description: description.trim(),
          kind,
          item_ids: kind === 'manual' ? selectedIds : [],
          filter: kind === 'smart' ? (currentFilter as unknown as Record<string, unknown>) : undefined,
        })
        notify(t('pl.created', { name: saved.name }))
      }
      onSaved(saved)
      onClose()
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.playlist_save_failed'))
    } finally {
      setSaving(false)
    }
  }

  async function handleDelete() {
    if (!editingPlaylist) return
    if (!window.confirm(t('pl.confirmDelete', { name: editingPlaylist.name }))) return
    setDeleting(true)
    try {
      await api.deletePlaylist(editingPlaylist.id)
      notify(t('pl.deleted', { name: editingPlaylist.name }))
      onDeleted?.(editingPlaylist.id)
      onClose()
    } catch (err) {
      notify(err instanceof Error ? err.message : t('pl.deleteFailed'))
    } finally {
      setDeleting(false)
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-panel" style={{ maxWidth: 620 }} onClick={(e) => e.stopPropagation()}>
        <div className="modal-header">
          <h2 style={{ fontSize: '1.05rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
            <ListMusic size={18} color="#f59e0b" />
            {isEditing ? t('pl.edit') : t('playlists.new')}
          </h2>
          <button type="button" onClick={onClose} aria-label={t('common.close')}>
            <X size={20} />
          </button>
        </div>

        <form className="modal-body" onSubmit={handleSubmit} style={{ gap: 14 }}>
          {!isEditing && (
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
              <button
                type="button"
                className={`pill ${kind === 'manual' ? 'active' : ''}`}
                style={{
                  padding: '10px 12px',
                  borderRadius: 10,
                  display: 'flex',
                  flexDirection: 'column',
                  alignItems: 'flex-start',
                  gap: 2,
                  textAlign: 'left',
                }}
                onClick={() => setKind('manual')}
              >
                <span style={{ fontWeight: 700, fontSize: '0.84rem', display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                  <ListMusic size={14} /> {t('bulk.playlist')}
                </span>
                <span style={{ fontSize: '0.73rem', opacity: 0.78 }}>{t('pl.manualText')}</span>
              </button>
              <button
                type="button"
                className={`pill ${kind === 'smart' ? 'active' : ''}`}
                style={{
                  padding: '10px 12px',
                  borderRadius: 10,
                  display: 'flex',
                  flexDirection: 'column',
                  alignItems: 'flex-start',
                  gap: 2,
                  textAlign: 'left',
                  opacity: hasCurrentFilter && !fuzzySearch ? 1 : 0.55,
                }}
                disabled={fuzzySearch}
                title={fuzzySearch ? t('search.fuzzyLocked') : undefined}
                onClick={() => setKind('smart')}
              >
                <span style={{ fontWeight: 700, fontSize: '0.84rem', display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                  <Sparkles size={14} /> {t('pl.smart')}
                </span>
                <span style={{ fontSize: '0.73rem', opacity: 0.78 }}>
                  {fuzzySearch
                    ? t('search.fuzzyLocked')
                    : hasCurrentFilter
                      ? tp('pl.smartSaves', smartMatchCount)
                      : t('pl.smartAuto')}
                </span>
              </button>
            </div>
          )}

          <div className="field">
            <label>{t('pl.name')}</label>
            <input
              className="input"
              autoFocus
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={kind === 'smart' ? t('pl.namePhSmart') : t('pl.namePh')}
            />
          </div>

          <div className="field">
            <label>{t('pl.description')}</label>
            <input
              className="input"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t('pl.descriptionPh')}
            />
          </div>

          {kind === 'smart' ? (
            <div
              style={{
                background: 'var(--bg-input)',
                border: '1px solid var(--border)',
                borderRadius: 10,
                padding: '12px 14px',
                fontSize: '0.82rem',
                color: 'var(--text-muted)',
                display: 'flex',
                flexDirection: 'column',
                gap: 10,
              }}
            >
              <div>
                <Sparkles size={14} color="#f59e0b" style={{ verticalAlign: 'middle', marginRight: 6 }} />
                {isEditing
                  ? replaceSmartFilter
                    ? tp('pl.willUpdate', smartMatchCount)
                    : tp('pl.matches', smartMatchCount)
                  : hasCurrentFilter
                    ? tp('pl.willSave', smartMatchCount)
                    : t('pl.tip')}
              </div>

              {isEditing && (
                <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => {
                      setSelectedIds(smartMatchItems.map((x) => x.id))
                      setKind('manual')
                      setShowOnlySelected(true)
                    }}
                  >
                    <ListMusic size={14} /> {t('pl.convert', { n: smartMatchCount })}
                  </button>
                  {hasCurrentFilter && !replaceSmartFilter && !fuzzySearch && (
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => setReplaceSmartFilter(true)}
                    >
                      <Sparkles size={14} /> {t('pl.updateFilter', { n: currentViewMatches.length })}
                    </button>
                  )}
                </div>
              )}
            </div>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 6 }}>
                <label style={{ fontSize: '0.82rem', fontWeight: 600, color: 'var(--text-muted)' }}>
                  {t('pl.albums', { n: selectedIds.length })}
                </label>
                <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                  {hasCurrentFilter && !fuzzySearch && currentViewMatches.length > 0 && (
                    <button
                      type="button"
                      className="pill"
                      style={{
                        padding: '3px 9px',
                        fontSize: '0.74rem',
                        borderColor: 'rgba(245, 158, 11, 0.45)',
                        color: '#fcd34d',
                      }}
                      onClick={() => {
                        setSelectedIds((prev) =>
                          Array.from(new Set([...prev, ...currentViewMatches.map((x) => x.id)]))
                        )
                      }}
                      title={t('pl.addCurrentTitle')}
                    >
                      {t('pl.addCurrent', { n: currentViewMatches.length })}
                    </button>
                  )}
                  {selectedIds.length > 0 && (
                    <button
                      type="button"
                      className={`pill ${showOnlySelected ? 'active' : ''}`}
                      style={{ padding: '3px 9px', fontSize: '0.74rem' }}
                      onClick={() => setShowOnlySelected((v) => !v)}
                    >
                      {showOnlySelected ? t('pl.showAll') : t('pl.selectedOnly', { n: selectedIds.length })}
                    </button>
                  )}
                </div>
              </div>

              <div style={{ position: 'relative' }}>
                <Search
                  size={15}
                  style={{
                    position: 'absolute',
                    left: 10,
                    top: '50%',
                    transform: 'translateY(-50%)',
                    color: 'var(--text-dim)',
                    pointerEvents: 'none',
                  }}
                />
                <input
                  className="input"
                  value={itemSearch}
                  onChange={(e) => setItemSearch(e.target.value)}
                  placeholder={t('pl.searchPh')}
                  style={{ paddingLeft: 32, paddingTop: 7, paddingBottom: 7, fontSize: '0.84rem' }}
                />
              </div>

              <div
                style={{
                  maxHeight: 260,
                  overflowY: 'auto',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 5,
                  paddingRight: 2,
                }}
              >
                {filteredCatalog.length === 0 ? (
                  <div style={{ fontSize: '0.82rem', color: 'var(--text-dim)', textAlign: 'center', padding: 18 }}>
                    {t('pl.noMatch')}
                  </div>
                ) : (
                  filteredCatalog.map((it) => {
                    const checked = selectedSet.has(it.id)
                    return (
                      <button
                        key={it.id}
                        type="button"
                        onClick={() => toggleItem(it.id)}
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          gap: 10,
                          padding: '6px 9px',
                          borderRadius: 9,
                          textAlign: 'left',
                          background: checked ? 'rgba(245, 158, 11, 0.12)' : 'var(--bg-input)',
                          border: checked ? '1px solid rgba(245, 158, 11, 0.5)' : '1px solid var(--border)',
                          cursor: 'pointer',
                        }}
                      >
                        <div
                          style={{
                            width: 20,
                            height: 20,
                            borderRadius: 6,
                            border: checked ? '1px solid var(--accent)' : '1px solid var(--border)',
                            background: checked ? 'var(--accent)' : 'transparent',
                            color: '#0c0d10',
                            display: 'grid',
                            placeItems: 'center',
                            flexShrink: 0,
                          }}
                        >
                          {checked && <Check size={13} strokeWidth={3} />}
                        </div>
                        <div
                          style={{
                            width: 34,
                            height: 34,
                            borderRadius: 6,
                            overflow: 'hidden',
                            background: '#0f1015',
                            flexShrink: 0,
                            display: 'grid',
                            placeItems: 'center',
                          }}
                        >
                          {it.thumb_url || it.cover_url ? (
                            <img src={it.thumb_url || it.cover_url} alt="" style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                          ) : (
                            <Disc3 size={16} color="#6b7280" />
                          )}
                        </div>
                        <div style={{ minWidth: 0, flex: 1 }}>
                          <div style={{ fontWeight: 600, fontSize: '0.84rem', color: 'var(--text)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                            {it.title}
                          </div>
                          <div style={{ fontSize: '0.74rem', color: 'var(--text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                            {it.artist}
                            {it.release_year ? ` · ${it.release_year}` : ''}
                            {it.play_count ? ` · ${t('record.played', { n: it.play_count })}` : ` · ${t('filters.neverSpun')}`}
                          </div>
                        </div>
                      </button>
                    )
                  })
                )}
              </div>
            </div>
          )}

          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              gap: 8,
              paddingTop: 10,
              borderTop: '1px solid var(--border)',
            }}
          >
            {isEditing ? (
              <button
                type="button"
                className="btn btn-danger btn-sm"
                disabled={deleting || saving}
                onClick={handleDelete}
              >
                <Trash2 size={14} /> {deleting ? t('pl.deleting') : t('common.delete')}
              </button>
            ) : (
              <span />
            )}
            <div style={{ display: 'flex', gap: 8 }}>
              <button type="button" className="btn btn-secondary btn-sm" onClick={onClose}>
                {t('common.cancel')}
              </button>
              <button type="submit" className="btn btn-primary btn-sm" disabled={saving || !name.trim()}>
                {saving ? t('common.saving') : isEditing ? t('common.save') : <><Plus size={14} /> {t('pl.create')}</>}
              </button>
            </div>
          </div>
        </form>
      </div>
    </div>
  )
}
