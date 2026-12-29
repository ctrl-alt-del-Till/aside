import { useEffect, useMemo, useRef, useState } from 'react'
import { Disc3, Download, LayoutGrid, PenTool, Search, Shuffle, SlidersHorizontal, Sparkles, Tag, X } from 'lucide-react'
import { api } from '../api'
import {
  applyVaultFilter,
  autoGridForCount,
  countDrawerFilters,
  EMPTY_FILTER,
  extractFilterFacets,
  type VaultFilter,
} from '../filters'
import { type CollectionItem, type DemandTier } from '../types'
import { t } from '../i18n'
import { tn } from '../i18n/rich'
import { features } from '../features'

interface Props {
  items: CollectionItem[]
  ownerName: string
  customFolders?: string[]
  initialFilter?: VaultFilter
  onClose: () => void
}

type GridPresetId = 'auto' | '3x3' | '4x4' | '5x5' | '6x4' | '8x5'
const FIXED_PRESETS: Array<{ id: Exclude<GridPresetId, 'auto'>; label: string; cols: number; rows: number }> = [
  { id: '3x3', label: '3×3', cols: 3, rows: 3 },
  { id: '4x4', label: '4×4', cols: 4, rows: 4 },
  { id: '5x5', label: '5×5', cols: 5, rows: 5 },
  { id: '6x4', label: t('cw.wide'), cols: 6, rows: 4 },
  { id: '8x5', label: t('cw.poster'), cols: 8, rows: 5 },
]

function loadImage(src: string): Promise<HTMLImageElement | null> {
  return new Promise((resolve) => {
    const img = new Image()
    img.crossOrigin = 'anonymous'
    img.onload = () => resolve(img)
    img.onerror = () => resolve(null)
    img.src = src
  })
}

export function CoverWallModal({ items, ownerName, customFolders = [], initialFilter, onClose }: Props) {
  const hasInitial = Boolean(
    initialFilter &&
      (initialFilter.q || initialFilter.media !== 'all' || countDrawerFilters(initialFilter) > 0)
  )
  const [filter, setFilter] = useState<VaultFilter>(() => (hasInitial && initialFilter ? { ...initialFilter } : { ...EMPTY_FILTER }))
  const [presetId, setPresetId] = useState<GridPresetId>(hasInitial ? 'auto' : '4x4')
  const [filtersOpen, setFiltersOpen] = useState(false)
  const [showHeader, setShowHeader] = useState(true)
  const [seed, setSeed] = useState(0)
  const [rendering, setRendering] = useState(false)
  const canvasRef = useRef<HTMLCanvasElement | null>(null)

  const artItems = useMemo(() => items.filter((it) => it.cover_url || it.thumb_url), [items])
  const facets = useMemo(() => extractFilterFacets(artItems), [artItems])

  const pool = useMemo(() => {
    const matched = applyVaultFilter(artItems, filter)
    // Dedupe by master/title so the wall looks varied
    const seen = new Set<string>()
    const deduped: CollectionItem[] = []
    for (const it of matched) {
      const k = it.discogs_master_id ? `m:${it.discogs_master_id}` : `${it.artist.toLowerCase()}::${it.title.toLowerCase()}`
      if (!seen.has(k)) {
        seen.add(k)
        deduped.push(it)
      }
    }
    if (seed === 0) return deduped
    const copy = [...deduped]
    for (let i = copy.length - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1))
      ;[copy[i], copy[j]] = [copy[j], copy[i]]
    }
    return copy
  }, [artItems, filter, seed])

  const dims = useMemo(() => {
    if (presetId === 'auto') {
      return autoGridForCount(pool.length)
    }
    const found = FIXED_PRESETS.find((p) => p.id === presetId)
    return found ? { cols: found.cols, rows: found.rows } : { cols: 4, rows: 4 }
  }, [presetId, pool.length])

  const picked = useMemo(() => pool.slice(0, dims.cols * dims.rows), [pool, dims])

  useEffect(() => {
    let cancelled = false
    async function draw() {
      const canvas = canvasRef.current
      if (!canvas) return
      if (picked.length === 0) return
      setRendering(true)

      const tile = dims.cols >= 8 ? 220 : dims.cols >= 6 ? 260 : 320
      const gap = 8
      const pad = 28
      const headerH = showHeader ? 52 : 0
      const w = pad * 2 + dims.cols * tile + (dims.cols - 1) * gap
      const h = pad * 2 + headerH + dims.rows * tile + (dims.rows - 1) * gap

      canvas.width = w
      canvas.height = h
      const ctx = canvas.getContext('2d')
      if (!ctx) return

      const grad = ctx.createLinearGradient(0, 0, w, h)
      grad.addColorStop(0, '#0c0d10')
      grad.addColorStop(1, '#161822')
      ctx.fillStyle = grad
      ctx.fillRect(0, 0, w, h)

      if (showHeader) {
        const cy = pad + 20
        const cx = pad + 18
        const r = 17

        // Mini vinyl disc emblem
        ctx.save()
        ctx.beginPath()
        ctx.arc(cx, cy, r, 0, Math.PI * 2)
        ctx.fillStyle = '#181a24'
        ctx.fill()
        ctx.lineWidth = 2
        ctx.strokeStyle = '#f59e0b'
        ctx.stroke()

        // Subtle groove rings
        ctx.beginPath()
        ctx.arc(cx, cy, r * 0.72, 0, Math.PI * 2)
        ctx.lineWidth = 1
        ctx.strokeStyle = 'rgba(245, 158, 11, 0.35)'
        ctx.stroke()

        // Amber center label
        ctx.beginPath()
        ctx.arc(cx, cy, r * 0.42, 0, Math.PI * 2)
        ctx.fillStyle = '#f59e0b'
        ctx.fill()

        // Spindle hole
        ctx.beginPath()
        ctx.arc(cx, cy, r * 0.14, 0, Math.PI * 2)
        ctx.fillStyle = '#0c0d10'
        ctx.fill()
        ctx.restore()

        // Brand title in yellow/amber + username in large white
        ctx.font = '800 30px system-ui, -apple-system, sans-serif'
        ctx.textBaseline = 'middle'
        ctx.fillStyle = '#f59e0b'
        const brandX = pad + 46
        ctx.fillText(t('app.name'), brandX, cy + 1)

        if (ownerName) {
          const brandW = ctx.measureText(t('app.name')).width
          ctx.fillStyle = 'rgba(249, 250, 251, 0.35)'
          ctx.font = '700 28px system-ui, -apple-system, sans-serif'
          ctx.fillText('·', brandX + brandW + 12, cy + 1)
          const dotW = ctx.measureText('·').width
          ctx.fillStyle = '#f9fafb'
          ctx.font = '800 30px system-ui, -apple-system, sans-serif'
          ctx.fillText(ownerName, brandX + brandW + 12 + dotW + 12, cy + 1)
        }

        // Subtle right-aligned promo tagline when poster is wide enough
        if (w >= 720) {
          ctx.save()
          ctx.fillStyle = 'rgba(249, 250, 251, 0.45)'
          ctx.font = '600 14px system-ui, -apple-system, sans-serif'
          ctx.textAlign = 'right'
          ctx.textBaseline = 'middle'
          ctx.fillText('github.com/layolayo/vinyl-vault', w - pad, cy + 1)
          ctx.restore()
        }
        ctx.textBaseline = 'alphabetic'
      }

      const imgs = await Promise.all(
        picked.map((it) => {
          const raw = it.cover_url || it.thumb_url
          if (!raw) return Promise.resolve(null)
          const src = raw.startsWith('http') ? api.proxyImageSrc(raw) : raw
          return loadImage(src)
        })
      )
      if (cancelled) return

      for (let i = 0; i < dims.cols * dims.rows; i++) {
        const r = Math.floor(i / dims.cols)
        const c = i % dims.cols
        const x = pad + c * (tile + gap)
        const y = pad + headerH + r * (tile + gap)

        ctx.fillStyle = '#14161f'
        ctx.fillRect(x, y, tile, tile)

        const img = imgs[i]
        if (img && img.naturalWidth > 0) {
          const s = Math.min(img.naturalWidth, img.naturalHeight)
          const sx = (img.naturalWidth - s) / 2
          const sy = (img.naturalHeight - s) / 2
          ctx.drawImage(img, sx, sy, s, s, x, y, tile, tile)
        } else if (picked[i]) {
          ctx.fillStyle = '#9ca3af'
          ctx.font = '600 14px system-ui, sans-serif'
          ctx.fillText(picked[i].title.slice(0, 22), x + 12, y + tile / 2)
        }
      }

      if (!cancelled) setRendering(false)
    }
    draw()
    return () => {
      cancelled = true
    }
  }, [picked, dims, showHeader, ownerName])

  function handleDownload() {
    const canvas = canvasRef.current
    if (!canvas) return
    canvas.toBlob((blob) => {
      if (!blob) return
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = `vinylvault-wall-${dims.cols}x${dims.rows}.png`
      a.click()
      setTimeout(() => URL.revokeObjectURL(url), 1000)
    }, 'image/png')
  }

  const drawerCount = (filter.media !== 'all' ? 1 : 0) + countDrawerFilters(filter)

  function resetAll() {
    setFilter({ ...EMPTY_FILTER })
    setPresetId('4x4')
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-panel" style={{ maxWidth: 880 }} onClick={(e) => e.stopPropagation()}>
        <div className="modal-header">
          <h2 style={{ fontSize: '1.05rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
            <LayoutGrid size={18} color="#f59e0b" /> {t('cw.title')}
            <span style={{ fontSize: '0.78rem', fontWeight: 500, color: 'var(--text-muted)' }}>
              ({t('cw.matching', { n: pool.length })} · {dims.cols}×{dims.rows})
            </span>
          </h2>
          <button type="button" onClick={onClose} aria-label={t('common.close')}>
            <X size={20} />
          </button>
        </div>

        <div className="modal-body" style={{ gap: 12 }}>
          {/* Quick Search + Filters Toggle Bar (matches Collection toolbar) */}
          <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
            <div style={{ position: 'relative', flex: '1 1 220px' }}>
              <Search
                size={15}
                style={{
                  position: 'absolute',
                  left: 11,
                  top: '50%',
                  transform: 'translateY(-50%)',
                  color: 'var(--text-dim)',
                  pointerEvents: 'none',
                }}
              />
              <input
                className="input"
                placeholder={t('cw.searchPh')}
                value={filter.q}
                onChange={(e) => {
                  setFilter((f) => ({ ...f, q: e.target.value }))
                  if (e.target.value.trim()) setPresetId('auto')
                }}
                style={{ paddingLeft: 34, paddingRight: filter.q ? 30 : 12, paddingTop: 8, paddingBottom: 8, fontSize: '0.86rem' }}
              />
              {filter.q && (
                <button
                  type="button"
                  onClick={() => setFilter((f) => ({ ...f, q: '' }))}
                  aria-label={t('collection.clearSearch')}
                  style={{
                    position: 'absolute',
                    right: 8,
                    top: '50%',
                    transform: 'translateY(-50%)',
                    color: 'var(--text-muted)',
                    padding: 3,
                    display: 'grid',
                    placeItems: 'center',
                  }}
                >
                  <X size={14} />
                </button>
              )}
            </div>

            <button
              type="button"
              className={`btn ${filtersOpen || drawerCount > 0 ? 'btn-primary' : 'btn-secondary'}`}
              style={{ padding: '8px 12px', fontSize: '0.84rem', gap: 6 }}
              onClick={() => setFiltersOpen((v) => !v)}
              aria-expanded={filtersOpen}
            >
              <SlidersHorizontal size={15} />
              {t('filters.title')}
              {drawerCount > 0 && (
                <span
                  style={{
                    background: 'rgba(0,0,0,0.28)',
                    color: '#fff',
                    borderRadius: 999,
                    padding: '1px 7px',
                    fontSize: '0.74rem',
                    fontWeight: 700,
                  }}
                >
                  {drawerCount}
                </span>
              )}
            </button>

            {hasInitial && initialFilter && (
              <button
                type="button"
                className="btn btn-secondary"
                style={{
                  padding: '8px 11px',
                  fontSize: '0.8rem',
                  borderColor: 'rgba(245, 158, 11, 0.45)',
                  color: '#fcd34d',
                }}
                onClick={() => {
                  setFilter({ ...initialFilter })
                  setPresetId('auto')
                }}
                title={t('cw.matchCollectionTitle')}
              >
                <Sparkles size={13} /> {t('cw.matchCollection')}
              </button>
            )}
          </div>

          {/* Active Filter Chips */}
          {drawerCount > 0 && (() => {
            const chips: Array<{ key: string; label: string; onRemove: () => void }> = []
            if (filter.media !== 'all')
              chips.push({ key: 'media', label: t('cw.chipMedia', { v: filter.media.toUpperCase() }), onRemove: () => setFilter((f) => ({ ...f, media: 'all', vinylFormat: 'all' })) })
            if (filter.artist !== 'all')
              chips.push({ key: 'artist', label: t('chip.artist', { v: filter.artist }), onRemove: () => setFilter((f) => ({ ...f, artist: 'all' })) })
            if (filter.genre !== 'all')
              chips.push({ key: 'genre', label: t('chip.genre', { v: filter.genre }), onRemove: () => setFilter((f) => ({ ...f, genre: 'all' })) })
            if (filter.label !== 'all')
              chips.push({ key: 'label', label: t('chip.label', { v: filter.label }), onRemove: () => setFilter((f) => ({ ...f, label: 'all' })) })
            if (filter.country !== 'all')
              chips.push({ key: 'country', label: t('chip.country', { v: filter.country }), onRemove: () => setFilter((f) => ({ ...f, country: 'all' })) })
            if (filter.decade !== 'all')
              chips.push({ key: 'decade', label: t('chip.decade', { v: filter.decade }), onRemove: () => setFilter((f) => ({ ...f, decade: 'all' })) })
            if (filter.vinylFormat !== 'all')
              chips.push({ key: 'fmt', label: t('chip.format', { v: filter.vinylFormat }), onRemove: () => setFilter((f) => ({ ...f, vinylFormat: 'all' })) })
            if (filter.minGrade !== 'all')
              chips.push({ key: 'grade', label: t('chip.grade', { v: filter.minGrade }), onRemove: () => setFilter((f) => ({ ...f, minGrade: 'all' })) })
            if (filter.demand !== 'all')
              chips.push({ key: 'demand', label: t('chip.demand', { v: filter.demand[0].toUpperCase() + filter.demand.slice(1) }), onRemove: () => setFilter((f) => ({ ...f, demand: 'all' })) })
            if (filter.location !== 'all')
              chips.push({ key: 'loc', label: t('chip.location', { v: filter.location === '__unassigned__' ? t('filters.noLocation') : filter.location }), onRemove: () => setFilter((f) => ({ ...f, location: 'all' })) })
            if (filter.signedOnly)
              chips.push({ key: 'signed', label: t('filters.signed'), onRemove: () => setFilter((f) => ({ ...f, signedOnly: false })) })
            if (filter.neverSpunOnly)
              chips.push({ key: 'unspun', label: t('filters.neverSpun'), onRemove: () => setFilter((f) => ({ ...f, neverSpunOnly: false })) })
            if (filter.forSaleOnly)
              chips.push({ key: 'forsale', label: t('filters.forSale'), onRemove: () => setFilter((f) => ({ ...f, forSaleOnly: false })) })
            for (const c of filter.circles) {
              chips.push({
                key: `circle-${c}`,
                label: t('chip.group', { v: c === '__unassigned__' ? t('filters.noGroup') : c }),
                onRemove: () => setFilter((f) => ({ ...f, circles: f.circles.filter((x) => x !== c) })),
              })
            }
            return (
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                {chips.map((ch) => (
                  <button
                    key={ch.key}
                    type="button"
                    className="pill active"
                    style={{ padding: '3px 9px', fontSize: '0.75rem', display: 'inline-flex', alignItems: 'center', gap: 5 }}
                    onClick={ch.onRemove}
                  >
                    {ch.label}
                    <X size={12} />
                  </button>
                ))}
                <button
                  type="button"
                  style={{ fontSize: '0.75rem', color: 'var(--text-muted)', padding: '3px 6px', textDecoration: 'underline' }}
                  onClick={resetAll}
                >
                  {t('filters.clearAll')}
                </button>
              </div>
            )
          })()}

          {/* Collapsible Advanced Filters Drawer (same structure as Collection) */}
          {filtersOpen && (
            <div
              style={{
                background: 'var(--bg-input)',
                border: '1px solid var(--border)',
                borderRadius: 12,
                padding: '12px 14px',
                display: 'flex',
                flexDirection: 'column',
                gap: 12,
              }}
            >
              {/* Music */}
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <span style={{ fontSize: '0.68rem', fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.07em', color: 'var(--text-dim)' }}>
                  {t('filters.music')}
                </span>
                <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(145px, 1fr))', gap: 8 }}>
                  <select
                    className="select"
                    style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                    value={filter.artist}
                    onChange={(e) => {
                      setFilter((f) => ({ ...f, artist: e.target.value }))
                      if (e.target.value !== 'all') setPresetId('auto')
                    }}
                  >
                    <option value="all">{t('filters.allArtists', { n: facets.artists.length })}</option>
                    {facets.artists.map((a) => (
                      <option key={a.name} value={a.name}>
                        {a.name} ({a.count})
                      </option>
                    ))}
                  </select>

                  {facets.genres.length > 0 && (
                    <select
                      className="select"
                      style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                      value={filter.genre}
                      onChange={(e) => setFilter((f) => ({ ...f, genre: e.target.value }))}
                    >
                      <option value="all">{t('filters.allGenres')}</option>
                      {facets.genres.map((g) => (
                        <option key={g} value={g}>{g}</option>
                      ))}
                    </select>
                  )}

                  {facets.labels.length > 0 && (
                    <select
                      className="select"
                      style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                      value={filter.label}
                      onChange={(e) => setFilter((f) => ({ ...f, label: e.target.value }))}
                    >
                      <option value="all">{t('filters.allLabels')}</option>
                      {facets.labels.map((l) => (
                        <option key={l.name} value={l.name}>
                          {l.name} ({l.count})
                        </option>
                      ))}
                    </select>
                  )}

                  {facets.countries.length > 0 && (
                    <select
                      className="select"
                      style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                      value={filter.country}
                      onChange={(e) => setFilter((f) => ({ ...f, country: e.target.value }))}
                    >
                      <option value="all">{t('filters.allCountries')}</option>
                      {facets.countries.map((c) => (
                        <option key={c.name} value={c.name}>
                          {c.name} ({c.count})
                        </option>
                      ))}
                    </select>
                  )}

                  {facets.decades.length > 0 && (
                    <select
                      className="select"
                      style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                      value={filter.decade}
                      onChange={(e) => setFilter((f) => ({ ...f, decade: e.target.value }))}
                    >
                      <option value="all">{t('filters.allDecades')}</option>
                      {facets.decades.map((d) => (
                        <option key={d.name} value={d.name}>
                          {d.name} ({d.count})
                        </option>
                      ))}
                    </select>
                  )}
                </div>
              </div>

              {/* Format, Grade & Location */}
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <span style={{ fontSize: '0.68rem', fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.07em', color: 'var(--text-dim)' }}>
                  {t('cw.formatGradeLocation')}
                </span>
                <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(145px, 1fr))', gap: 8 }}>
                  <select
                    className="select"
                    style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                    value={filter.media}
                    onChange={(e) =>
                      setFilter((f) => ({
                        ...f,
                        media: e.target.value,
                        vinylFormat: e.target.value !== 'all' && e.target.value !== 'vinyl' ? 'all' : f.vinylFormat,
                      }))
                    }
                  >
                    <option value="all">{t('cw.allMedia')}</option>
                    <option value="vinyl">{t('mediaOne.vinyl')}</option>
                    <option value="cd">CD</option>
                    <option value="cassette">{t('mediaOne.cassette')}</option>
                    <option value="other">{t('mediaOne.other')}</option>
                  </select>

                  {(filter.media === 'all' || filter.media === 'vinyl') && (
                    <select
                      className="select"
                      style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                      value={filter.vinylFormat}
                      onChange={(e) => setFilter((f) => ({ ...f, vinylFormat: e.target.value }))}
                    >
                      <option value="all">{t('filters.allFormats')}</option>
                      <optgroup label={t('filters.releaseType')}>
                        <option value="lp">{t('fmt.lpAlbum')}</option>
                        <option value="ep">EP</option>
                        <option value="single">{t('fmt.single')}</option>
                        <option value="boxset">{t('fmt.boxset')}</option>
                      </optgroup>
                      <optgroup label={t('filters.sizeSpeed')}>
                        <option value="12">12&quot;</option>
                        <option value="10">10&quot;</option>
                        <option value="7">7&quot; / 45s</option>
                        <option value="45rpm">45 RPM</option>
                      </optgroup>
                    </select>
                  )}

                  <select
                    className="select"
                    style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                    value={filter.minGrade}
                    onChange={(e) => setFilter((f) => ({ ...f, minGrade: e.target.value }))}
                  >
                    <option value="all">{t('filters.anyGrade')}</option>
                    <option value="M">{t('filters.gradeM')}</option>
                    <option value="NM">{t('filters.gradeBetter', { g: 'NM' })}</option>
                    <option value="VG+">{t('filters.gradeBetter', { g: 'VG+' })}</option>
                    <option value="VG">{t('filters.gradeBetter', { g: 'VG' })}</option>
                  </select>

                  {facets.locations.length > 0 && (
                    <select
                      className="select"
                      style={{ padding: '6px 10px', fontSize: '0.8rem' }}
                      value={filter.location}
                      onChange={(e) => setFilter((f) => ({ ...f, location: e.target.value }))}
                    >
                      <option value="all">{t('filters.allLocations')}</option>
                      {facets.locations.map((loc) => (
                        <option key={loc.label} value={loc.label}>
                          {loc.depth > 0 ? `${'  '.repeat(loc.depth)}↳ ` : ''}
                          {loc.label} ({loc.count})
                        </option>
                      ))}
                      {facets.unassignedLocationCount > 0 && (
                        <option value="__unassigned__">{t('filters.noLocation')} ({facets.unassignedLocationCount})</option>
                      )}
                    </select>
                  )}
                </div>
              </div>

              {/* Market & Status */}
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <span style={{ fontSize: '0.68rem', fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.07em', color: 'var(--text-dim)' }}>
                  {t('filters.status')}
                </span>
                <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
                  {features.demand && (['all', 'grail', 'sought', 'steady', 'common'] as Array<'all' | DemandTier>).map((tier) => (
                    <button
                      key={tier}
                      type="button"
                      className={`pill ${filter.demand === tier ? 'active' : ''}`}
                      style={{ padding: '4px 9px', fontSize: '0.75rem' }}
                      onClick={() => setFilter((f) => ({ ...f, demand: tier }))}
                    >
                      {tier === 'all'
                        ? 'All Demand'
                        : `${tier[0].toUpperCase() + tier.slice(1)} (${facets.demandCounts[tier]})`}
                    </button>
                  ))}
                  <span className="pill-divider" aria-hidden="true" />
                  <button
                    type="button"
                    className={`pill pill-signed ${filter.signedOnly ? 'active' : ''}`}
                    style={{ padding: '4px 9px', fontSize: '0.75rem', display: 'inline-flex', alignItems: 'center', gap: 4 }}
                    onClick={() => setFilter((f) => ({ ...f, signedOnly: !f.signedOnly }))}
                  >
                    <PenTool size={11} /> {t('filters.signed')}
                  </button>
                  <button
                    type="button"
                    className={`pill ${filter.neverSpunOnly ? 'active' : ''}`}
                    style={{ padding: '4px 9px', fontSize: '0.75rem', display: 'inline-flex', alignItems: 'center', gap: 4 }}
                    onClick={() => setFilter((f) => ({ ...f, neverSpunOnly: !f.neverSpunOnly }))}
                  >
                    <Disc3 size={11} /> {t('filters.neverSpun')}
                  </button>
                  <button
                    type="button"
                    className={`pill ${filter.forSaleOnly ? 'active' : ''}`}
                    style={{ padding: '4px 9px', fontSize: '0.75rem', display: 'inline-flex', alignItems: 'center', gap: 4 }}
                    onClick={() => setFilter((f) => ({ ...f, forSaleOnly: !f.forSaleOnly }))}
                  >
                    <Tag size={11} /> {t('filters.forSale')}
                  </button>
                </div>
              </div>

              {/* Circles */}
              {customFolders.length > 0 && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                  <span style={{ fontSize: '0.68rem', fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.07em', color: 'var(--text-dim)' }}>
                    {t('filters.groups')}
                  </span>
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
                    {customFolders.map((c) => {
                      const active = filter.circles.includes(c)
                      return (
                        <button
                          key={c}
                          type="button"
                          className={`pill ${active ? 'active' : ''}`}
                          style={{ padding: '4px 9px', fontSize: '0.76rem' }}
                          onClick={() =>
                            setFilter((f) => ({
                              ...f,
                              circles: active ? f.circles.filter((x) => x !== c) : [...f.circles, c],
                            }))
                          }
                        >
                          {c}
                        </button>
                      )
                    })}
                    {filter.circles.length >= 2 && (
                      <button
                        type="button"
                        className="pill"
                        style={{ padding: '4px 8px', fontSize: '0.73rem', borderStyle: 'dashed', color: 'var(--accent)' }}
                        onClick={() =>
                          setFilter((f) => ({ ...f, circleMatchMode: f.circleMatchMode === 'any' ? 'all' : 'any' }))
                        }
                      >
                        {filter.circleMatchMode === 'any' ? t('filters.matchAny') : t('filters.matchAll')}
                      </button>
                    )}
                  </div>
                </div>
              )}

              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  paddingTop: 8,
                  borderTop: '1px solid var(--border)',
                }}
              >
                <span style={{ fontSize: '0.78rem', color: 'var(--text-muted)' }}>
                  {tn('cw.unique', { n: <strong>{pool.length}</strong> })}
                </span>
                <div style={{ display: 'flex', gap: 8 }}>
                  {(drawerCount > 0 || filter.q) && (
                    <button type="button" className="btn btn-secondary btn-sm" onClick={resetAll}>
                      {t('filters.resetAll')}
                    </button>
                  )}
                  <button type="button" className="btn btn-primary btn-sm" onClick={() => setFiltersOpen(false)}>
                    {t('common.done')}
                  </button>
                </div>
              </div>
            </div>
          )}

          {/* Wall Size & Action Row (outside of filters) */}
          <div style={{ display: 'flex', gap: 8, alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap' }}>
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
              <button
                type="button"
                className={`pill ${presetId === 'auto' ? 'active' : ''}`}
                style={{ padding: '4px 9px', fontSize: '0.76rem' }}
                onClick={() => setPresetId('auto')}
                title={t('cw.autoTitle')}
              >
                {t('cw.auto')} ({dims.cols}×{dims.rows})
              </button>
              {FIXED_PRESETS.map((p) => (
                <button
                  key={p.id}
                  type="button"
                  className={`pill ${presetId === p.id ? 'active' : ''}`}
                  style={{ padding: '4px 9px', fontSize: '0.76rem' }}
                  onClick={() => setPresetId(p.id)}
                >
                  {p.label}
                </button>
              ))}
            </div>

            <div style={{ display: 'flex', gap: 10, alignItems: 'center', flexWrap: 'wrap' }}>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: '0.8rem', cursor: 'pointer' }}>
                <input type="checkbox" checked={showHeader} onChange={(e) => setShowHeader(e.target.checked)} />
                <span>{t('cw.banner')}</span>
              </label>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setSeed((s) => s + 1)}>
                <Shuffle size={14} /> {t('cw.shuffle')}
              </button>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={rendering || picked.length === 0}
                onClick={handleDownload}
              >
                <Download size={14} /> {rendering ? t('cw.rendering') : t('cw.download')}
              </button>
            </div>
          </div>

          {/* Preview Canvas */}
          <div
            style={{
              background: '#090a0d',
              borderRadius: 12,
              border: '1px solid var(--border)',
              padding: 10,
              display: 'flex',
              justifyContent: 'center',
              alignItems: 'center',
              minHeight: 240,
              overflow: 'hidden',
            }}
          >
            {picked.length === 0 ? (
              <div style={{ color: 'var(--text-dim)', fontSize: '0.88rem' }}>
                {t('cw.none')}
              </div>
            ) : (
              <canvas
                ref={canvasRef}
                style={{ maxWidth: '100%', maxHeight: '52dvh', height: 'auto', borderRadius: 8, display: 'block' }}
              />
            )}
          </div>
        </div>
      </div>
    </div>
  )
}
