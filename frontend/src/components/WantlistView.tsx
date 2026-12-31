import { DuplicateHint } from './DuplicateHint'
import { FormEvent, useMemo, useState } from 'react'
import {
  Check,
  Disc3,
  ExternalLink,
  Heart,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  ShoppingBag,
  Sparkles,
  Star,
  Tag,
  Trash2,
  X,
} from 'lucide-react'
import { api, ApiError } from '../api'
import { refreshOutboxItems, useOutboxWants } from '../outbox'
import { WriteStatePill, ratingText } from './DiscogsValues'
import { CrateDigModal } from './CrateDigModal'
import { QuickVaultModal, type QuickVaultValues } from './QuickVaultModal'
import {
  currencySymbol,
  formatMoney,
  type CollectionItem,
  type Currency,
  type LookupResult,
  type MediaType,
  type WantlistItem,
} from '../types'
import { t } from '../i18n'
import { safeHref } from '../links'

interface Props {
  items: WantlistItem[]
  collectionItems: CollectionItem[]
  defaultCurrency: Currency
  customFolders: string[]
  defaultFolder: string
  onChanged: () => void
  onMovedToVault: (created: CollectionItem, openInEdit?: boolean) => void
  notify: (msg: string) => void
}

export function WantlistView({
  items,
  collectionItems,
  defaultCurrency,
  customFolders,
  defaultFolder,
  onChanged,
  onMovedToVault,
  notify,
}: Props) {
  const [crateDigOpen, setCrateDigOpen] = useState(false)
  const [searchQ, setSearchQ] = useState('')
  const [filterMode, setFilterMode] = useState<'all' | 'high' | 'vinyl' | 'cd'>('all')
  const [circleFilter, setCircleFilter] = useState<string>('all')
  const [refreshingId, setRefreshingId] = useState<string | null>(null)

  // Add to Wantlist modal
  const [addOpen, setAddOpen] = useState(false)
  const [lookupQ, setLookupQ] = useState('')
  const [searching, setSearching] = useState(false)
  const [results, setResults] = useState<LookupResult[]>([])
  const [manualMode, setManualMode] = useState(false)
  const [draftArtist, setDraftArtist] = useState('')
  const [draftTitle, setDraftTitle] = useState('')
  const [draftYear, setDraftYear] = useState('')
  const [draftLabel, setDraftLabel] = useState('')
  const [draftMediaType, setDraftMediaType] = useState<MediaType>('vinyl')
  const [draftTargetPrice, setDraftTargetPrice] = useState('')
  const [draftPriority, setDraftPriority] = useState<'high' | 'normal' | 'low'>('normal')
  const [draftFolders, setDraftFolders] = useState<string[]>(defaultFolder ? [defaultFolder] : [])
  const [draftNotes, setDraftNotes] = useState('')
  const [pickedResult, setPickedResult] = useState<LookupResult | null>(null)
  const [savingAdd, setSavingAdd] = useState(false)

  // Edit existing wantlist item
  const [editingItem, setEditingItem] = useState<WantlistItem | null>(null)
  const [editTarget, setEditTarget] = useState('')
  const [editPriority, setEditPriority] = useState<'high' | 'normal' | 'low'>('normal')
  const [editFolders, setEditFolders] = useState<string[]>([])
  const [editNotes, setEditNotes] = useState('')
  const [savingEdit, setSavingEdit] = useState(false)

  // Notizen und Bewertung von Discogs: nur für Einträge auf der Discogs-Wantlist
  // und nur bei dry-run oder on. Ausgangswerte beim Öffnen (discogs_base), damit
  // Werte aus einem offenen Fenster neuere nie überschreiben.
  const [editDiscogsNotes, setEditDiscogsNotes] = useState('')
  const [editDiscogsRating, setEditDiscogsRating] = useState(0)
  const [editBase, setEditBase] = useState<{ discogs_notes: string; discogs_rating: number } | null>(null)
  const [editConflict, setEditConflict] = useState<{ discogs_notes?: string; discogs_rating?: number } | null>(null)
  const { wants: wantStates, mode: writeMode } = useOutboxWants()
  const canWrite = writeMode === 'on' || writeMode === 'dry-run'

  // Move to Vault modal
  const [movingItem, setMovingItem] = useState<WantlistItem | null>(null)
  const [movingBusy, setMovingBusy] = useState(false)

  const filtered = useMemo(() => {
    const q = searchQ.trim().toLowerCase()
    return items.filter((it) => {
      if (filterMode === 'high' && it.priority !== 'high') return false
      if (filterMode === 'vinyl' && it.media_type !== 'vinyl') return false
      if (filterMode === 'cd' && it.media_type !== 'cd') return false
      if (circleFilter !== 'all') {
        if (circleFilter === '__unassigned__') {
          if ((it.folders || []).length > 0) return false
        } else if (!(it.folders || []).includes(circleFilter)) {
          return false
        }
      }
      if (!q) return true
      return (
        it.artist.toLowerCase().includes(q) ||
        it.title.toLowerCase().includes(q) ||
        it.label.toLowerCase().includes(q) ||
        it.catalog_number.toLowerCase().includes(q) ||
        it.notes.toLowerCase().includes(q)
      )
    })
  }, [items, searchQ, filterMode, circleFilter])

  const counts = useMemo(() => {
    let high = 0
    let vinyl = 0
    let cd = 0
    for (const it of items) {
      if (it.priority === 'high') high++
      if (it.media_type === 'vinyl') vinyl++
      if (it.media_type === 'cd') cd++
    }
    return { all: items.length, high, vinyl, cd }
  }, [items])

  function openAddModal() {
    setLookupQ('')
    setResults([])
    setPickedResult(null)
    setManualMode(false)
    setDraftArtist('')
    setDraftTitle('')
    setDraftYear('')
    setDraftLabel('')
    setDraftMediaType('vinyl')
    setDraftTargetPrice('')
    setDraftPriority('normal')
    setDraftFolders(defaultFolder ? [defaultFolder] : [])
    setDraftNotes('')
    setAddOpen(true)
  }

  async function runSearch(e: FormEvent) {
    e.preventDefault()
    if (!lookupQ.trim()) return
    setSearching(true)
    setPickedResult(null)
    try {
      const res = await api.lookupSearch({ q: lookupQ.trim() })
      setResults(res.results || [])
    } catch (err) {
      notify(err instanceof Error ? err.message : t('add.searchFailed'))
    } finally {
      setSearching(false)
    }
  }

  async function handleAddSubmit(e: FormEvent) {
    e.preventDefault()
    const artist = (pickedResult?.artist || draftArtist).trim()
    const title = (pickedResult?.title || draftTitle).trim()
    if (!artist || !title) {
      notify(t('srv.artist_title_required'))
      return
    }
    setSavingAdd(true)
    try {
      const tp = draftTargetPrice.trim() !== '' ? parseFloat(draftTargetPrice) : undefined
      const yr = pickedResult?.year
        ? parseInt(pickedResult.year, 10)
        : draftYear.trim()
          ? parseInt(draftYear, 10)
          : undefined
      await api.createWantlistItem({
        media_type: pickedResult?.media_type || draftMediaType,
        artist,
        title,
        release_year: yr && !Number.isNaN(yr) ? yr : undefined,
        label: pickedResult?.label || draftLabel.trim(),
        catalog_number: pickedResult?.catalog_number || '',
        country: pickedResult?.country || '',
        format_details: [pickedResult?.format, pickedResult?.pressing_text].filter(Boolean).join(' — '),
        cover_url: pickedResult?.cover_url || '',
        thumb_url: pickedResult?.thumb_url || '',
        discogs_release_id: pickedResult?.discogs_release_id,
        discogs_master_id: pickedResult?.discogs_master_id,
        target_price: tp !== undefined && !Number.isNaN(tp) ? tp : undefined,
        value_currency: defaultCurrency,
        priority: draftPriority,
        folders: draftFolders,
        notes: draftNotes.trim(),
      })
      setAddOpen(false)
      onChanged()
      notify(t('want.added'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.wantlist_save_failed'))
    } finally {
      setSavingAdd(false)
    }
  }

  async function handleRefreshPrice(it: WantlistItem) {
    setRefreshingId(it.id)
    try {
      await api.refreshWantlistValue(it.id)
      onChanged()
      notify(t('want.priceUpdated'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('record.valueRefreshFailed'))
    } finally {
      setRefreshingId(null)
    }
  }

  function openEdit(it: WantlistItem) {
    setEditingItem(it)
    setEditTarget(it.target_price !== undefined && it.target_price !== null ? String(it.target_price) : '')
    setEditPriority(it.priority || 'normal')
    setEditFolders(it.folders || [])
    setEditNotes(it.notes || '')
    setEditDiscogsNotes(it.discogs_notes || '')
    setEditDiscogsRating(it.discogs_rating || 0)
    setEditBase({ discogs_notes: it.discogs_notes || '', discogs_rating: it.discogs_rating || 0 })
    setEditConflict(null)
  }

  // Konflikt: meinen Wert behalten (Ausgangswert = aktueller Stand) oder den von Discogs übernehmen.
  function resolveConflict(keepMine: boolean) {
    if (!editConflict || !editBase) return
    const next = { ...editBase }
    if (editConflict.discogs_notes !== undefined) {
      next.discogs_notes = editConflict.discogs_notes
      if (!keepMine) setEditDiscogsNotes(editConflict.discogs_notes)
    }
    if (editConflict.discogs_rating !== undefined) {
      next.discogs_rating = editConflict.discogs_rating
      if (!keepMine) setEditDiscogsRating(editConflict.discogs_rating)
    }
    setEditBase(next)
    setEditConflict(null)
  }

  async function handleSaveEdit(e: FormEvent) {
    e.preventDefault()
    if (!editingItem) return
    setSavingEdit(true)
    try {
      const tp = editTarget.trim() !== '' ? parseFloat(editTarget) : undefined
      const discogs = editingItem.discogs_synced_at && canWrite && editBase
      await api.updateWantlistItem(editingItem.id, {
        target_price: tp !== undefined && !Number.isNaN(tp) ? tp : undefined,
        priority: editPriority,
        folders: editFolders,
        notes: editNotes.trim(),
        ...(discogs ? { set_discogs_notes: editDiscogsNotes, set_discogs_rating: editDiscogsRating, discogs_base: editBase } : {}),
      })
      setEditingItem(null)
      onChanged()
      void refreshOutboxItems()
      notify(t('want.updated'))
    } catch (err) {
      if (err instanceof ApiError && err.code === 'discogs_field_changed') {
        setEditConflict((err.params?.current || {}) as { discogs_notes?: string; discogs_rating?: number })
      }
      notify(err instanceof Error ? err.message : t('settings.saveFailed'))
    } finally {
      setSavingEdit(false)
    }
  }

  // Steht der Eintrag auf der Discogs-Wantlist: Rückfrage „Hier und bei Discogs
  // löschen“. Gelöschtes liegt im Papierkorb.
  async function handleRemove(it: WantlistItem) {
    const linked = !!it.discogs_synced_at
    if (linked && !canWrite) {
      notify(t('want.linkedNoDelete'))
      return
    }
    if (linked && !window.confirm(t('want.deleteDiscogsConfirm', { title: it.title }))) return
    try {
      await api.deleteWantlistItem(it.id, linked)
      onChanged()
      void refreshOutboxItems()
      notify(linked ? t('want.removedDiscogs') : t('want.removed'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.wantlist_save_failed'))
    }
  }

  async function handleAddToDiscogs(it: WantlistItem) {
    try {
      await api.wantAddToDiscogs(it.id)
      void refreshOutboxItems()
      notify(writeMode === 'on' ? t('want.addQueued') : t('want.addQueuedDry'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.wantlist_save_failed'))
    }
  }

  async function handleMoveToVault(vals: QuickVaultValues) {
    if (!movingItem) return
    setMovingBusy(true)
    try {
      const created = await api.moveWantToVault(movingItem.id, vals)
      setMovingItem(null)
      onChanged()
      onMovedToVault(created, false)
      notify(t('want.moved', { title: created.title }))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.wantlist_move_failed'))
    } finally {
      setMovingBusy(false)
    }
  }

  const toggleCircle = (list: string[], setList: (v: string[]) => void, name: string) => {
    setList(list.includes(name) ? list.filter((x) => x !== name) : [...list, name])
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      {/* Header Row */}
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
        <div>
          <h1 style={{ fontSize: '1.35rem', fontWeight: 800, display: 'flex', alignItems: 'center', gap: 8 }}>
            <Heart size={20} color="#f59e0b" /> {t('want.titleN', { n: items.length })}
          </h1>
          <div style={{ fontSize: '0.82rem', color: 'var(--text-muted)', marginTop: 2 }}>
            {t('want.intro')}
          </div>
        </div>
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
          <button
            type="button"
            className="btn btn-sm"
            style={{
              background: 'rgba(245, 158, 11, 0.16)',
              border: '1px solid rgba(245, 158, 11, 0.5)',
              color: '#fcd34d',
              fontWeight: 700,
            }}
            onClick={() => setCrateDigOpen(true)}
          >
            <Sparkles size={14} /> {t('dig.short')}
          </button>
          <button type="button" className="btn btn-primary btn-sm" onClick={openAddModal}>
            <Plus size={15} /> {t('want.add')}
          </button>
        </div>
      </div>

      {/* Filter & Search Bar */}
      <div style={{ display: 'flex', gap: 10, flexWrap: 'wrap', alignItems: 'center' }}>
        <div className="search-box" style={{ flex: '1 1 220px', maxWidth: 360 }}>
          <Search size={16} />
          <input
            className="input"
            placeholder={t('want.search')}
            value={searchQ}
            onChange={(e) => setSearchQ(e.target.value)}
            style={{ paddingRight: searchQ ? 32 : undefined }}
          />
          {searchQ && (
            <button
              type="button"
              aria-label={t('collection.clearSearch')}
              onClick={() => setSearchQ('')}
              style={{
                position: 'absolute',
                right: 8,
                top: '50%',
                transform: 'translateY(-50%)',
                color: 'var(--text-muted)',
                padding: 2,
                display: 'grid',
                placeItems: 'center',
              }}
            >
              <X size={15} />
            </button>
          )}
        </div>

        <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
          <button className={`pill ${filterMode === 'all' ? 'active' : ''}`} onClick={() => setFilterMode('all')}>
            {t('media.all')} <span style={{ opacity: 0.72, fontSize: '0.8em' }}>{counts.all}</span>
          </button>
          <button
            className={`pill pill-signed ${filterMode === 'high' ? 'active' : ''}`}
            onClick={() => setFilterMode(filterMode === 'high' ? 'all' : 'high')}
            style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}
          >
            <Star size={12} /> {t('want.highPriority')} <span style={{ opacity: 0.78, fontSize: '0.8em' }}>{counts.high}</span>
          </button>
          <button className={`pill ${filterMode === 'vinyl' ? 'active' : ''}`} onClick={() => setFilterMode('vinyl')}>
            {t('media.vinyl')} <span style={{ opacity: 0.72, fontSize: '0.8em' }}>{counts.vinyl}</span>
          </button>
          <button className={`pill ${filterMode === 'cd' ? 'active' : ''}`} onClick={() => setFilterMode('cd')}>
            CD <span style={{ opacity: 0.72, fontSize: '0.8em' }}>{counts.cd}</span>
          </button>
        </div>
      </div>

      {/* Circles Filter Strip */}
      {customFolders.length > 0 && (
        <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
          <span style={{ fontSize: '0.72rem', color: 'var(--text-dim)', textTransform: 'uppercase', letterSpacing: '0.05em', fontWeight: 700, marginRight: 2 }}>
            {t('want.groupsLabel')}
          </span>
          <button
            className="pill"
            onClick={() => setCircleFilter('all')}
            style={
              circleFilter === 'all'
                ? { background: 'rgba(168, 85, 247, 0.22)', borderColor: 'rgba(192, 132, 252, 0.65)', color: '#e9d5ff', fontWeight: 700 }
                : undefined
            }
          >
            {t('media.all')}
          </button>
          {customFolders.map((f) => {
            const active = circleFilter === f
            const cnt = items.filter((it) => (it.folders || []).includes(f)).length
            return (
              <button
                key={f}
                className="pill"
                onClick={() => setCircleFilter(active ? 'all' : f)}
                style={
                  active
                    ? { background: 'rgba(168, 85, 247, 0.22)', borderColor: 'rgba(192, 132, 252, 0.65)', color: '#e9d5ff', fontWeight: 700 }
                    : undefined
                }
              >
                {f} <span style={{ opacity: 0.72, fontSize: '0.8em' }}>{cnt}</span>
              </button>
            )
          })}
        </div>
      )}

      {/* List */}
      {filtered.length === 0 ? (
        <div className="empty-state card">
          <Heart size={36} color="var(--text-dim)" />
          <div style={{ fontWeight: 700, fontSize: '1rem', color: 'var(--text)' }}>
            {items.length === 0 ? t('want.empty') : t('want.noMatch')}
          </div>
          <div style={{ fontSize: '0.84rem', maxWidth: 360 }}>
            {items.length === 0
              ? t('want.emptyText')
              : t('want.noMatchText')}
          </div>
          {items.length === 0 && (
            <div style={{ display: 'flex', gap: 8, marginTop: 4 }}>
              <button type="button" className="btn btn-primary btn-sm" onClick={openAddModal}>
                <Plus size={15} /> {t('want.add')}
              </button>
            </div>
          )}
        </div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          {filtered.map((it) => {
            const goodDeal =
              it.target_price !== undefined &&
              it.target_price !== null &&
              it.estimated_value !== undefined &&
              it.estimated_value !== null &&
              it.estimated_value <= it.target_price
            return (
              <div
                key={it.id}
                className="card"
                style={{
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                  borderLeft: it.priority === 'high' ? '3px solid #f59e0b' : undefined,
                }}
              >
                <div style={{ display: 'flex', gap: 12, alignItems: 'flex-start' }}>
                  <div
                    style={{
                      width: 60,
                      height: 60,
                      borderRadius: 10,
                      overflow: 'hidden',
                      background: '#0f1015',
                      border: '1px solid var(--border)',
                      flexShrink: 0,
                      display: 'grid',
                      placeItems: 'center',
                    }}
                  >
                    {it.thumb_url || it.cover_url ? (
                      <img src={it.thumb_url || it.cover_url} alt={it.title} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                    ) : (
                      <Disc3 size={26} color="#4b5563" />
                    )}
                  </div>

                  <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', gap: 3 }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                      <span style={{ fontWeight: 700, fontSize: '0.95rem', lineHeight: 1.25 }}>{it.title}</span>
                      {it.priority === 'high' && (
                        <span className="signed-pill" style={{ fontSize: '0.68rem', padding: '1px 6px' }}>
                          <Star size={10} /> {t('want.high')}
                        </span>
                      )}
                      {(it.folders || []).map((f) => (
                        <span
                          key={f}
                          className="pl-badge"
                          style={{
                            background: 'rgba(168, 85, 247, 0.18)',
                            border: '1px solid rgba(192, 132, 252, 0.55)',
                            color: '#d8b4fe',
                            fontSize: '0.68rem',
                            display: 'inline-flex',
                            alignItems: 'center',
                            gap: 3,
                          }}
                        >
                          <Tag size={9} /> {f}
                        </span>
                      ))}
                    </div>
                    <div style={{ fontSize: '0.86rem', color: 'var(--accent)', fontWeight: 600 }}>{it.artist}</div>
                    <div style={{ fontSize: '0.76rem', color: 'var(--text-muted)' }}>
                      {[it.media_type.toUpperCase(), it.release_year, it.label, it.catalog_number].filter(Boolean).join(' · ')}
                    </div>
                    {it.discogs_details && (it.discogs_details.country || it.discogs_details.formats.some((f) => f.text)) && (
                      <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>
                        {[it.discogs_details.formats.map((f) => f.text).filter(Boolean).join('; '), it.discogs_details.country].filter(Boolean).join(' · ')}
                      </div>
                    )}
                    {it.discogs_notes && (
                      <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>{t('want.discogsNotes', { v: it.discogs_notes })}</div>
                    )}
                    <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center', fontSize: '0.74rem', color: 'var(--text-dim)' }}>
                      {wantStates[it.id] && <WriteStatePill state={wantStates[it.id]} />}
                      {!it.discogs_release_id ? (
                        <span data-testid="want-local-hint">{t('want.localNoRelease')}</span>
                      ) : !it.discogs_synced_at && !wantStates[it.id] ? (
                        <span data-testid="want-local-hint">{t('want.localOnly')}</span>
                      ) : null}
                    </div>
                    {it.notes && (
                      <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>{it.notes}</div>
                    )}
                  </div>

                  <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 4, flexShrink: 0, textAlign: 'right' }}>
                    <div>
                      {it.discogs_url || it.discogs_release_id ? (
                        <a
                          href={safeHref(it.discogs_url) || `https://www.discogs.com/release/${it.discogs_release_id}`}
                          target="_blank"
                          rel="noreferrer"
                          className="filter-link"
                          title={t('record.openDiscogs')}
                          style={{
                            fontSize: '0.78rem',
                            fontWeight: 700,
                            color: 'var(--accent)',
                            display: 'inline-flex',
                            alignItems: 'center',
                            gap: 4,
                            textDecoration: 'none',
                          }}
                        >
                          Discogs <ExternalLink size={11} />
                        </a>
                      ) : (
                        <div style={{ fontSize: '0.72rem', textTransform: 'uppercase', color: 'var(--text-dim)' }}>Discogs</div>
                      )}
                      <div style={{ fontWeight: 700, fontSize: '0.94rem', color: goodDeal ? 'var(--green)' : 'var(--text)' }}>
                        {formatMoney(it.estimated_value, it.value_currency)}
                      </div>
                    </div>
                    {it.target_price !== undefined && it.target_price !== null && (
                      <div>
                        <div style={{ fontSize: '0.64rem', textTransform: 'uppercase', color: 'var(--text-dim)' }}>{t('want.target')}</div>
                        <div style={{ fontWeight: 700, fontSize: '0.82rem' }}>{formatMoney(it.target_price, it.value_currency)}</div>
                      </div>
                    )}
                  </div>
                </div>

                {/* Full-width Action Bar */}
                <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', justifyContent: 'space-between', alignItems: 'center', paddingTop: 8, borderTop: '1px solid var(--border)' }}>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => setMovingItem(it)}
                  >
                    <ShoppingBag size={13} /> {t('want.gotIt')}
                  </button>
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', justifyContent: 'flex-end' }}>
                    {canWrite && it.discogs_release_id && !it.discogs_synced_at && !wantStates[it.id] && (
                      <button type="button" className="btn btn-secondary btn-sm" data-testid="want-add-discogs" onClick={() => void handleAddToDiscogs(it)}>
                        <Plus size={13} /> {t('want.addToDiscogs')}
                      </button>
                    )}
                    {it.discogs_release_id && (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        title={t('want.refreshPrice')}
                        disabled={refreshingId === it.id}
                        onClick={() => handleRefreshPrice(it)}
                      >
                        <RefreshCw size={13} />
                      </button>
                    )}
                    {it.discogs_url && (
                      <a
                        href={safeHref(it.discogs_url)}
                        target="_blank"
                        rel="noreferrer"
                        className="btn btn-secondary btn-sm"
                        title={t('record.openDiscogs')}
                      >
                        <ExternalLink size={13} />
                      </a>
                    )}
                    <button type="button" className="btn btn-secondary btn-sm" title={t('common.edit')} onClick={() => openEdit(it)}>
                      <Pencil size={13} />
                    </button>
                    <button type="button" className="btn btn-danger btn-sm" title={t('common.delete')} aria-label={t('common.delete')} onClick={() => void handleRemove(it)}>
                      <Trash2 size={13} />
                    </button>
                  </div>
                </div>
              </div>
            )
          })}
        </div>
      )}

      {/* Add to Wantlist Modal */}
      {addOpen && (
        <div className="modal-backdrop" onClick={() => setAddOpen(false)}>
          <div className="modal-panel" style={{ height: 'min(720px, 88dvh)' }} onClick={(e) => e.stopPropagation()}>
            <div className="modal-header" style={{ flexShrink: 0 }}>
              <h2 style={{ fontSize: '1.05rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
                <Heart size={17} color="#f59e0b" /> {t('want.add')}
              </h2>
              <button type="button" onClick={() => setAddOpen(false)} aria-label={t('common.close')}>
                <X size={20} />
              </button>
            </div>
            <div className="modal-body" style={{ flex: 1 }}>
              {!manualMode && !pickedResult ? (
                <>
                  <form onSubmit={runSearch} style={{ display: 'flex', gap: 8 }}>
                    <input
                      className="input"
                      autoFocus
                      placeholder={t('want.searchPlaceholder')}
                      value={lookupQ}
                      onChange={(e) => setLookupQ(e.target.value)}
                      style={{ flex: 1 }}
                    />
                    <button type="submit" className="btn btn-primary btn-sm" disabled={searching}>
                      <Search size={14} /> {searching ? t('record.searching') : t('common.search')}
                    </button>
                  </form>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                    <span style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>
                      {results.length > 0 ? t('want.matches', { n: results.length }) : t('want.searchOrManual')}
                    </span>
                    <button type="button" className="btn btn-secondary btn-sm" onClick={() => setManualMode(true)}>
                      {t('want.manual')}
                    </button>
                  </div>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                    {results.map((r, idx) => (
                      <button
                        key={`${r.discogs_release_id || idx}`}
                        type="button"
                        className="record-row"
                        onClick={() => setPickedResult(r)}
                      >
                        <div className="record-row-thumb">
                          {r.thumb_url ? (
                            <img src={r.thumb_url} alt="" style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                          ) : (
                            <Disc3 size={22} color="#6b7280" />
                          )}
                        </div>
                        <div style={{ flex: 1, minWidth: 0, textAlign: 'left' }}>
                          <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                            <span style={{ fontWeight: 700, fontSize: '0.88rem' }}>{r.title}</span>
                            {r.discogs_release_id && (
                              <span style={{ fontSize: '0.72rem', color: 'var(--text-dim)', fontFamily: 'monospace' }}>
                                #{r.discogs_release_id}
                              </span>
                            )}
                          </div>
                          <div style={{ fontSize: '0.8rem', color: 'var(--accent)' }}>{r.artist}</div>
                          <div style={{ fontSize: '0.74rem', color: 'var(--text-muted)' }}>
                            {[r.year, r.country, r.label, r.catalog_number, r.format].filter(Boolean).join(' · ')}
                          </div>
                        </div>
                      </button>
                    ))}
                  </div>
                </>
              ) : (
                <form id="want-add-form" onSubmit={handleAddSubmit} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                  {pickedResult ? (
                    <div className="card" style={{ background: 'var(--bg-input)', display: 'flex', gap: 12, alignItems: 'center' }}>
                      {pickedResult.thumb_url && (
                        <img src={pickedResult.thumb_url} alt="" style={{ width: 56, height: 56, borderRadius: 8, objectFit: 'cover' }} />
                      )}
                      <div style={{ flex: 1, minWidth: 0 }}>
                        <div style={{ fontWeight: 700 }}>{pickedResult.title}</div>
                        <div style={{ color: 'var(--accent)', fontSize: '0.86rem' }}>{pickedResult.artist}</div>
                        <div style={{ fontSize: '0.76rem', color: 'var(--text-muted)' }}>
                          {[pickedResult.year, pickedResult.country, pickedResult.label, pickedResult.catalog_number].filter(Boolean).join(' · ')}
                        </div>
                      </div>
                      <button type="button" className="btn btn-secondary btn-sm" onClick={() => setPickedResult(null)}>
                        {t('want.change')}
                      </button>
                    </div>
                  ) : (
                    <>
                      <div className="form-grid form-grid-2">
                        <div className="field">
                          <label>{t('field.artist')}</label>
                          <input className="input" required value={draftArtist} onChange={(e) => setDraftArtist(e.target.value)} />
                        </div>
                        <div className="field">
                          <label>{t('field.title')}</label>
                          <input className="input" required value={draftTitle} onChange={(e) => setDraftTitle(e.target.value)} />
                        </div>
                      </div>
                      <div className="form-grid form-grid-3">
                        <div className="field">
                          <label>{t('field.release_format')}</label>
                          <select className="select" value={draftMediaType} onChange={(e) => setDraftMediaType(e.target.value as MediaType)}>
                            <option value="vinyl">{t('mediaOne.vinyl')}</option>
                            <option value="cd">CD</option>
                            <option value="cassette">{t('mediaOne.cassette')}</option>
                            <option value="other">{t('mediaOne.other')}</option>
                          </select>
                        </div>
                        <div className="field">
                          <label>{t('field.year')}</label>
                          <input className="input" type="number" value={draftYear} onChange={(e) => setDraftYear(e.target.value)} />
                        </div>
                        <div className="field">
                          <label>{t('field.label')}</label>
                          <input className="input" value={draftLabel} onChange={(e) => setDraftLabel(e.target.value)} />
                        </div>
                      </div>
                    </>
                  )}

                  <div className="form-grid form-grid-2">
                    <div className="field">
                      <label>{t('want.targetPrice', { cur: currencySymbol(defaultCurrency) })}</label>
                      <input
                        className="input"
                        type="number"
                        step="0.01"
                        placeholder={`${currencySymbol(defaultCurrency)}0.00`}
                        value={draftTargetPrice}
                        onChange={(e) => setDraftTargetPrice(e.target.value)}
                      />
                    </div>
                    <div className="field">
                      <label>{t('want.priority')}</label>
                      <div style={{ display: 'flex', gap: 6 }}>
                        {(['high', 'normal', 'low'] as const).map((p) => (
                          <button
                            key={p}
                            type="button"
                            className={`pill ${draftPriority === p ? 'active' : ''}`}
                            style={{ padding: '6px 12px', textTransform: 'capitalize' }}
                            onClick={() => setDraftPriority(p)}
                          >
                            {p}
                          </button>
                        ))}
                      </div>
                    </div>
                  </div>

                  {customFolders.length > 0 && (
                    <div className="field">
                      <label>{t('filters.groups')}</label>
                      <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                        {customFolders.map((f) => {
                          const active = draftFolders.includes(f)
                          return (
                            <button
                              key={f}
                              type="button"
                              className="pill"
                              style={
                                active
                                  ? { background: 'rgba(168, 85, 247, 0.22)', borderColor: 'rgba(192, 132, 252, 0.65)', color: '#e9d5ff', fontWeight: 700 }
                                  : undefined
                              }
                              onClick={() => toggleCircle(draftFolders, setDraftFolders, f)}
                            >
                              {f}
                            </button>
                          )
                        })}
                      </div>
                    </div>
                  )}

                  <div className="field">
                    <label>{t('field.notes')}</label>
                    <textarea
                      className="textarea"
                      placeholder={t('want.notesPlaceholder')}
                      value={draftNotes}
                      onChange={(e) => setDraftNotes(e.target.value)}
                    />
                  </div>
                </form>
              )}
            </div>
            <div style={{ flexShrink: 0, padding: '10px 16px', borderTop: '1px solid var(--border)', display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setAddOpen(false)}>
                {t('common.cancel')}
              </button>
              {(pickedResult || manualMode) && (
                <button type="submit" form="want-add-form" className="btn btn-primary btn-sm" disabled={savingAdd}>
                  <Check size={14} /> {savingAdd ? t('common.saving') : t('want.add')}
                </button>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Edit Wantlist Item Modal */}
      {editingItem && (
        <div className="modal-backdrop" onClick={() => setEditingItem(null)}>
          <div className="modal-panel" style={{ maxWidth: 520 }} onClick={(e) => e.stopPropagation()}>
            <div className="modal-header">
              <h2 style={{ fontSize: '1rem', fontWeight: 700 }}>{t('want.editTitle')}</h2>
              <button type="button" onClick={() => setEditingItem(null)} aria-label={t('common.close')}>
                <X size={20} />
              </button>
            </div>
            <form onSubmit={handleSaveEdit} className="modal-body" style={{ gap: 12 }}>
              <div style={{ fontWeight: 700 }}>
                {editingItem.title} <span style={{ color: 'var(--accent)', fontWeight: 600 }}>— {editingItem.artist}</span>
              </div>
              <div className="form-grid form-grid-2">
                <div className="field">
                  <label>{t('want.targetPrice', { cur: currencySymbol(editingItem.value_currency) })}</label>
                  <input className="input" type="number" step="0.01" value={editTarget} onChange={(e) => setEditTarget(e.target.value)} />
                </div>
                <div className="field">
                  <label>{t('want.priority')}</label>
                  <div style={{ display: 'flex', gap: 6 }}>
                    {(['high', 'normal', 'low'] as const).map((p) => (
                      <button
                        key={p}
                        type="button"
                        className={`pill ${editPriority === p ? 'active' : ''}`}
                        style={{ padding: '5px 10px', textTransform: 'capitalize' }}
                        onClick={() => setEditPriority(p)}
                      >
                        {p}
                      </button>
                    ))}
                  </div>
                </div>
              </div>
              {customFolders.length > 0 && (
                <div className="field">
                  <label>{t('filters.groups')}</label>
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    {customFolders.map((f) => {
                      const active = editFolders.includes(f)
                      return (
                        <button
                          key={f}
                          type="button"
                          className="pill"
                          style={
                            active
                              ? { background: 'rgba(168, 85, 247, 0.22)', borderColor: 'rgba(192, 132, 252, 0.65)', color: '#e9d5ff', fontWeight: 700 }
                              : undefined
                          }
                          onClick={() => toggleCircle(editFolders, setEditFolders, f)}
                        >
                          {f}
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}
              <div className="field">
                <label>{t('want.ownNotes')}</label>
                <textarea className="textarea" value={editNotes} onChange={(e) => setEditNotes(e.target.value)} />
              </div>
              <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>{t('want.ownFieldsLocal')}</div>
              {editingItem.discogs_synced_at && (
                <div data-testid="want-discogs-fields" style={{ display: 'flex', flexDirection: 'column', gap: 10, borderTop: '1px solid var(--border)', paddingTop: 10 }}>
                  <div style={{ fontWeight: 600, fontSize: '0.88rem' }}>{t('want.discogsFields')}</div>
                  <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>
                    {canWrite ? (writeMode === 'on' ? t('want.discogsEditable') : t('want.discogsEditableDry')) : t('want.discogsReadOnly')}
                  </div>
                  <div className="field">
                    <label>{t('want.discogsNotesLabel')}</label>
                    <textarea
                      className="textarea"
                      value={editDiscogsNotes}
                      disabled={!canWrite}
                      onChange={(e) => setEditDiscogsNotes(e.target.value)}
                    />
                  </div>
                  <div className="field">
                    <label>{t('want.discogsRatingLabel')}</label>
                    <select
                      className="select"
                      value={editDiscogsRating}
                      disabled={!canWrite}
                      onChange={(e) => setEditDiscogsRating(Number(e.target.value))}
                    >
                      {[0, 1, 2, 3, 4, 5].map((n) => (
                        <option key={n} value={n}>
                          {ratingText(n)}
                        </option>
                      ))}
                    </select>
                  </div>
                  {editConflict && (
                    <div data-testid="want-conflict" style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: '0.82rem' }}>
                      <div>{t('want.conflictText')}</div>
                      {editConflict.discogs_notes !== undefined && (
                        <div>{t('want.conflictNotes', { discogs: editConflict.discogs_notes || '—', mine: editDiscogsNotes || '—' })}</div>
                      )}
                      {editConflict.discogs_rating !== undefined && (
                        <div>
                          {t('want.conflictRating', { discogs: ratingText(editConflict.discogs_rating), mine: ratingText(editDiscogsRating) })}
                        </div>
                      )}
                      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                        <button type="button" className="btn btn-secondary btn-sm" onClick={() => resolveConflict(true)}>
                          {t('record.conflict.keepMine')}
                        </button>
                        <button type="button" className="btn btn-secondary btn-sm" onClick={() => resolveConflict(false)}>
                          {t('record.conflict.takeCurrent')}
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              )}
              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => setEditingItem(null)}>
                  {t('common.cancel')}
                </button>
                <button type="submit" className="btn btn-primary btn-sm" disabled={savingEdit}>
                  <Check size={14} /> {savingEdit ? t('common.saving') : t('common.save')}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Move to Vault Modal */}
      {movingItem && (
        <QuickVaultModal
          hint={<DuplicateHint existing={collectionItems} releaseId={movingItem.discogs_release_id} masterId={movingItem.discogs_master_id} />}
          heading={t('qv.move')}
          title={movingItem.title}
          artist={movingItem.artist}
          defaultCurrency={defaultCurrency}
          customFolders={customFolders}
          initialPrice={movingItem.target_price}
          initialFolders={
            movingItem.folders && movingItem.folders.length > 0
              ? movingItem.folders
              : defaultFolder
                ? [defaultFolder]
                : []
          }
          busy={movingBusy}
          onCancel={() => setMovingItem(null)}
          onConfirm={handleMoveToVault}
        />
      )}
      {crateDigOpen && (
        <CrateDigModal
          collectionItems={collectionItems}
          wantlistItems={items}
          defaultCurrency={defaultCurrency}
          customFolders={customFolders}
          defaultFolder={defaultFolder}
          onAddedToVault={(created) => onMovedToVault(created, false)}
          onWantlistChanged={onChanged}
          onClose={() => setCrateDigOpen(false)}
          notify={notify}
        />
      )}
    </div>
  )
}
