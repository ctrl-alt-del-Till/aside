import { useMemo, useRef, useState } from 'react'
import { ChevronDown, MapPin, Plus, Search, X } from 'lucide-react'
import { api } from '../api'
import { t } from '../i18n'
import { leafOf, recentLocations, rememberLocation, setLocationList, similarKey, useLocations } from '../locations'

interface Props {
  value: string
  onChange: (path: string) => void
  // Ohne „Ohne Standort“ (z. B. Mehrfachbearbeitung „Setzen“)
  allowNone?: boolean
  id?: string
}

// Standort als Auswahl statt Freitext: Suchfeld, die zuletzt genutzten Orte
// oben, alle Orte eingerückt nach Ebene, „Neuen Ort anlegen …“.
export function LocationPicker({ value, onChange, allowNone = true, id }: Props) {
  const { locations } = useLocations()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [creating, setCreating] = useState(false)
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const searchRef = useRef<HTMLInputElement>(null)

  const known = useMemo(() => new Set(locations.map((l) => l.path.toLowerCase())), [locations])
  const recents = useMemo(() => (open ? recentLocations().filter((p) => known.has(p.toLowerCase())) : []), [open, known])
  const q = query.trim().toLowerCase()
  const filtered = q
    ? locations.filter((l) => l.path.toLowerCase().includes(q) || similarKey(l.path).includes(similarKey(q)))
    : locations

  function choose(path: string) {
    rememberLocation(path)
    onChange(path)
    setOpen(false)
    setQuery('')
    setCreating(false)
  }

  async function create() {
    const path = draft.trim()
    if (!path) return
    setBusy(true)
    setError('')
    try {
      const res = await api.addLocation(path)
      setLocationList(res)
      choose(res.path)
    } catch (err) {
      setError(err instanceof Error ? err.message : t('srv.location_save_failed'))
    } finally {
      setBusy(false)
    }
  }

  const optionStyle = (selected: boolean, depth = 0) => ({
    display: 'flex',
    alignItems: 'center',
    gap: 6,
    width: '100%',
    textAlign: 'left' as const,
    padding: '8px 10px',
    paddingLeft: 10 + depth * 16,
    minHeight: 40,
    borderRadius: 8,
    background: selected ? 'var(--accent-soft)' : 'transparent',
    fontWeight: selected ? 700 : depth === 0 ? 600 : 500,
    fontSize: '0.88rem',
    color: 'var(--text)',
  })

  return (
    <div data-testid="location-picker" style={{ display: 'flex', flexDirection: 'column', gap: 6, minWidth: 0 }}>
      <button
        type="button"
        id={id}
        className="input"
        aria-expanded={open}
        onClick={() => {
          setOpen((o) => !o)
          setTimeout(() => searchRef.current?.focus(), 30)
        }}
        style={{ display: 'flex', alignItems: 'center', gap: 8, textAlign: 'left', cursor: 'pointer', minHeight: 42 }}
      >
        <MapPin size={15} style={{ flexShrink: 0, color: 'var(--text-dim)' }} />
        <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', color: value ? 'var(--text)' : 'var(--text-dim)' }}>
          {value || t('loc.pick.none')}
        </span>
        <ChevronDown size={15} style={{ flexShrink: 0, transform: open ? 'rotate(180deg)' : undefined }} />
      </button>

      {open && (
        <div
          role="listbox"
          aria-label={t('loc.pick.choose')}
          style={{ border: '1px solid var(--border)', borderRadius: 10, background: 'var(--bg-elevated, var(--bg-input))', padding: 8, display: 'flex', flexDirection: 'column', gap: 6 }}
        >
          <div style={{ position: 'relative' }}>
            <Search size={14} style={{ position: 'absolute', left: 10, top: '50%', transform: 'translateY(-50%)', color: 'var(--text-dim)' }} />
            <input
              ref={searchRef}
              className="input"
              data-testid="location-search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t('loc.pick.search')}
              aria-label={t('loc.pick.search')}
              style={{ paddingLeft: 30, width: '100%' }}
            />
          </div>

          {!q && recents.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
              <div style={{ fontSize: '0.72rem', fontWeight: 700, textTransform: 'uppercase', color: 'var(--text-dim)', padding: '2px 4px' }}>
                {t('loc.pick.recent')}
              </div>
              {recents.map((p) => (
                <button key={'r-' + p} type="button" role="option" aria-selected={p === value} data-testid="location-recent" onClick={() => choose(p)} style={optionStyle(p === value)}>
                  {p}
                </button>
              ))}
              <div style={{ borderTop: '1px solid var(--border)', margin: '4px 0' }} />
            </div>
          )}

          <div style={{ maxHeight: 260, overflowY: 'auto', display: 'flex', flexDirection: 'column', gap: 2 }}>
            {allowNone && !q && (
              <button type="button" role="option" aria-selected={!value} onClick={() => choose('')} style={{ ...optionStyle(!value), color: 'var(--text-muted)' }}>
                {t('loc.pick.none')}
              </button>
            )}
            {filtered.map((l) => (
              <button
                key={l.path}
                type="button"
                role="option"
                aria-selected={l.path === value}
                data-testid="location-option"
                title={l.path}
                onClick={() => choose(l.path)}
                style={optionStyle(l.path === value, q ? 0 : l.depth)}
              >
                {!q && l.depth > 0 && <span style={{ color: 'var(--text-dim)' }}>↳</span>}
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>{q ? l.path : leafOf(l.path)}</span>
                {l.total_count > 0 && (
                  <span className="pill" style={{ marginLeft: 'auto', padding: '1px 6px', fontSize: '0.68rem', flexShrink: 0 }}>
                    {l.total_count}
                  </span>
                )}
              </button>
            ))}
            {q && filtered.length === 0 && <div style={{ fontSize: '0.84rem', color: 'var(--text-dim)', padding: '6px 10px' }}>{t('loc.pick.noMatch')}</div>}
          </div>

          {creating ? (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              <div style={{ display: 'flex', gap: 6 }}>
                <input
                  className="input"
                  autoFocus
                  data-testid="location-new-input"
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault()
                      void create()
                    }
                  }}
                  placeholder={t('loc.pick.newPlaceholder')}
                  aria-label={t('loc.pick.new')}
                  style={{ flex: 1, minWidth: 0 }}
                />
                <button type="button" className="btn btn-primary btn-sm" disabled={busy || !draft.trim()} onClick={() => void create()}>
                  {t('loc.pick.create')}
                </button>
                <button type="button" className="btn btn-secondary btn-sm" aria-label={t('common.cancel')} onClick={() => setCreating(false)}>
                  <X size={14} />
                </button>
              </div>
              <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>{t('loc.pick.newHint')}</div>
              {error && <div style={{ fontSize: '0.8rem', color: 'var(--danger, #f87171)' }}>{error}</div>}
            </div>
          ) : (
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              data-testid="location-new"
              onClick={() => {
                setCreating(true)
                setDraft(query.trim())
              }}
              style={{ justifyContent: 'center' }}
            >
              <Plus size={14} /> {t('loc.pick.new')}
            </button>
          )}
        </div>
      )}
    </div>
  )
}
