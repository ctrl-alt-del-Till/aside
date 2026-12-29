import { FormEvent, useRef, useState } from 'react'
import { ArrowDown, ArrowUp, ArrowDownAZ, Plus, Tag, Trash2 } from 'lucide-react'
import { api, ApiError } from '../api'
import { t, tp } from '../i18n'
import { tn } from '../i18n/rich'
import { isUnder, leafOf, moveSibling, parentOf, setLocationList, useLocations } from '../locations'
import type { LocationList } from '../types'

interface Props {
  notify: (msg: string) => void
  // Standorte von Exemplaren haben sich geändert: Sammlung neu laden
  onChanged: () => void
}

const TOP = '__root__'

// Standorte verwalten: anlegen, Unterfach, umbenennen, verschieben, sortieren,
// zusammenführen und löschen. Ähnliche Schreibweisen werden nur vorgeschlagen.
export function LocationManager({ notify, onChanged }: Props) {
  const { locations, similar } = useLocations()
  const [busy, setBusy] = useState(false)
  const [newPath, setNewPath] = useState('')
  const [editing, setEditing] = useState<{ path: string; mode: 'rename' | 'move' | 'delete' } | null>(null)
  const [draft, setDraft] = useState('')
  const newRef = useRef<HTMLInputElement>(null)
  const byPath = new Map(locations.map((l) => [l.path, l]))
  const countOf = (p: string) => byPath.get(p)?.total_count ?? 0

  async function run<T extends LocationList>(fn: () => Promise<T>, done: (res: T) => string | null) {
    setBusy(true)
    try {
      const res = await fn()
      setLocationList(res)
      setEditing(null)
      onChanged()
      const msg = done(res)
      if (msg) notify(msg)
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.location_save_failed'))
    } finally {
      setBusy(false)
    }
  }

  // Umbenennen oder Verschieben. Gibt es das Ziel schon: Rückfrage, dann zusammenführen.
  async function rename(from: string, to: string, kind: 'renamed' | 'moved') {
    setBusy(true)
    try {
      let res
      try {
        res = await api.renameLocation(from, to)
      } catch (err) {
        if (!(err instanceof ApiError) || err.code !== 'location_exists') throw err
        const target = String(err.params?.target ?? to)
        const n = Number(err.params?.items ?? countOf(from))
        if (!window.confirm(tp('loc.mergeConfirm', n, { from, to: target }))) return
        res = await api.renameLocation(from, to, true)
        setLocationList(res)
        setEditing(null)
        onChanged()
        notify(tp('loc.merged', res.updated, { from, to: target }))
        return
      }
      setLocationList(res)
      setEditing(null)
      onChanged()
      notify(tp(kind === 'moved' ? 'loc.moved' : 'loc.renamed', res.updated, { from, to }))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.locations_update_failed'))
    } finally {
      setBusy(false)
    }
  }

  async function mergeGroup(paths: string[]) {
    const target = [...paths].sort((a, b) => countOf(b) - countOf(a))[0]
    const others = paths.filter((p) => p !== target)
    const n = others.reduce((s, p) => s + countOf(p), 0)
    if (!window.confirm(tp('loc.mergeSimilarConfirm', n, { from: others.join('“, „'), to: target }))) return
    setBusy(true)
    try {
      let last: LocationList | null = null
      for (const p of others) last = await api.renameLocation(p, target, true)
      if (last) setLocationList(last)
      onChanged()
      notify(tp('loc.merged', n, { from: others.join(', '), to: target }))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.locations_update_failed'))
    } finally {
      setBusy(false)
    }
  }

  function moveTargets(path: string) {
    return locations.filter((l) => !isUnder(l.path, path) && l.path.toLowerCase() !== parentOf(path).toLowerCase())
  }

  function submitAdd(e: FormEvent) {
    e.preventDefault()
    const p = newPath.trim()
    if (!p) return
    void run(() => api.addLocation(p), (res) => {
      setNewPath('')
      return t('loc.added', { path: res.path })
    })
  }

  return (
    <div className="card" data-testid="location-manager" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
        <h3 style={{ fontSize: '1rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
          <Tag size={18} color="#34d399" /> {t('loc.title')}
        </h3>
        <span style={{ fontSize: '0.78rem', color: 'var(--text-dim)' }}>{tp('loc.count', locations.length)}</span>
      </div>
      <p style={{ fontSize: '0.84rem', color: 'var(--text-muted)' }}>{t('loc.text')}</p>

      <form onSubmit={submitAdd} style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
        <input
          ref={newRef}
          className="input"
          value={newPath}
          onChange={(e) => setNewPath(e.target.value)}
          placeholder={t('loc.newPlaceholder')}
          aria-label={t('loc.add')}
          style={{ flex: '1 1 220px', minWidth: 0 }}
        />
        <button type="submit" className="btn btn-primary btn-sm" disabled={busy || !newPath.trim()}>
          <Plus size={15} /> {t('loc.add')}
        </button>
        {locations.length > 1 && (
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            disabled={busy}
            onClick={() => void run(() => api.orderLocations({ alphabetical: true }), () => t('loc.sorted'))}
          >
            <ArrowDownAZ size={15} /> {t('loc.sortAlpha')}
          </button>
        )}
      </form>

      {similar.length > 0 && (
        <div data-testid="location-similar" style={{ display: 'flex', flexDirection: 'column', gap: 6, padding: '10px 12px', borderRadius: 10, border: '1px dashed var(--border)' }}>
          <strong style={{ fontSize: '0.86rem' }}>{t('loc.similarTitle')}</strong>
          <span style={{ fontSize: '0.8rem', color: 'var(--text-muted)' }}>{t('loc.similarText')}</span>
          {similar.map((g) => (
            <div key={g.paths.join('|')} style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
              <span style={{ fontSize: '0.84rem', flex: '1 1 160px', minWidth: 0 }}>{g.paths.map((p) => `„${p}“`).join(', ')}</span>
              <button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={() => void mergeGroup(g.paths)}>
                {t('loc.mergeSimilar')}
              </button>
            </div>
          ))}
        </div>
      )}

      {locations.length === 0 ? (
        <div style={{ fontSize: '0.84rem', color: 'var(--text-dim)' }}>{t('loc.empty')}</div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
          {locations.map((loc) => {
            const parent = parentOf(loc.path)
            const leaf = leafOf(loc.path)
            const mode = editing?.path === loc.path ? editing.mode : null
            const order = locations.map((l) => l.path)
            const up = moveSibling(order, loc.path, -1)
            const down = moveSibling(order, loc.path, 1)
            return (
              <div
                key={loc.path}
                data-testid="location-row"
                data-path={loc.path}
                style={{ display: 'flex', flexDirection: 'column', gap: 6, padding: '8px 10px', paddingLeft: 10 + loc.depth * 16, borderRadius: 10, background: 'var(--bg-input)', border: '1px solid var(--border)' }}
              >
                <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
                  {loc.depth > 0 && <span style={{ color: 'var(--text-dim)', fontSize: '0.8rem' }}>↳</span>}
                  <span style={{ fontWeight: loc.depth === 0 ? 700 : 600, fontSize: '0.88rem', overflow: 'hidden', textOverflow: 'ellipsis', minWidth: 0 }}>{leaf}</span>
                  <span className="pill" style={{ padding: '2px 7px', fontSize: '0.7rem', flexShrink: 0 }}>{loc.total_count}</span>
                  <span style={{ marginLeft: 'auto', display: 'flex', gap: 4, flexShrink: 0 }}>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      aria-label={t('loc.up', { path: loc.path })}
                      disabled={busy || !up}
                      onClick={() => up && void run(() => api.orderLocations({ paths: up }), () => null)}
                    >
                      <ArrowUp size={14} />
                    </button>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      aria-label={t('loc.down', { path: loc.path })}
                      disabled={busy || !down}
                      onClick={() => down && void run(() => api.orderLocations({ paths: down }), () => null)}
                    >
                      <ArrowDown size={14} />
                    </button>
                  </span>
                </div>

                {mode === 'rename' ? (
                  <form
                    onSubmit={(e) => {
                      e.preventDefault()
                      const clean = draft.replace(/[/>]/g, ' ').trim()
                      if (!clean) return
                      const next = parent ? `${parent} / ${clean}` : clean
                      if (next === loc.path) return setEditing(null)
                      void rename(loc.path, next, 'renamed')
                    }}
                    style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}
                  >
                    <input className="input" autoFocus value={draft} onChange={(e) => setDraft(e.target.value)} aria-label={t('loc.nodeName')} style={{ flex: '1 1 150px', minWidth: 0 }} />
                    <button type="submit" className="btn btn-primary btn-sm" disabled={busy || !draft.trim()}>{t('common.save')}</button>
                    <button type="button" className="btn btn-secondary btn-sm" onClick={() => setEditing(null)}>{t('common.cancel')}</button>
                  </form>
                ) : mode === 'move' ? (
                  <form
                    onSubmit={(e) => {
                      e.preventDefault()
                      const dest = draft === TOP ? leaf : `${draft} / ${leaf}`
                      void rename(loc.path, dest, 'moved')
                    }}
                    style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}
                  >
                    <span style={{ fontSize: '0.82rem', color: 'var(--text-muted)' }}>{tn('loc.moveInto', { name: <strong>{leaf}</strong> })}</span>
                    <select className="select" autoFocus value={draft} onChange={(e) => setDraft(e.target.value)} style={{ flex: '1 1 160px', minWidth: 0 }}>
                      {parent !== '' && <option value={TOP}>{t('loc.topLevel')}</option>}
                      {moveTargets(loc.path).map((mt) => (
                        <option key={mt.path} value={mt.path}>{mt.path}</option>
                      ))}
                    </select>
                    <button type="submit" className="btn btn-primary btn-sm" disabled={busy || !draft}>{t('loc.moveHere')}</button>
                    <button type="button" className="btn btn-secondary btn-sm" onClick={() => setEditing(null)}>{t('common.cancel')}</button>
                  </form>
                ) : mode === 'delete' ? (
                  <form
                    onSubmit={(e) => {
                      e.preventDefault()
                      void run(() => api.deleteLocation(loc.path, draft), (res) =>
                        draft ? tp('loc.deletedMoved', res.updated, { path: loc.path, to: draft }) : tp('loc.deleted', res.updated, { path: loc.path }),
                      )
                    }}
                    style={{ display: 'flex', flexDirection: 'column', gap: 6 }}
                  >
                    {loc.total_count > 0 && (
                      <label style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center', fontSize: '0.82rem' }}>
                        {t('loc.deleteMoveTo')}
                        <select className="select" value={draft} onChange={(e) => setDraft(e.target.value)} data-testid="location-delete-target" style={{ flex: '1 1 160px', minWidth: 0 }}>
                          <option value="">{t('loc.pick.none')}</option>
                          {locations.filter((l) => !isUnder(l.path, loc.path)).map((l) => (
                            <option key={l.path} value={l.path}>{l.path}</option>
                          ))}
                        </select>
                      </label>
                    )}
                    <span style={{ fontSize: '0.8rem', color: 'var(--text-muted)' }}>
                      {loc.total_count === 0
                        ? t('loc.deleteEmpty', { path: loc.path })
                        : draft
                          ? tp('loc.deleteConfirmMove', loc.total_count, { path: loc.path, to: draft })
                          : tp('loc.deleteConfirmNone', loc.total_count, { path: loc.path })}
                    </span>
                    <div style={{ display: 'flex', gap: 6 }}>
                      <button type="submit" className="btn btn-danger btn-sm" disabled={busy}>
                        <Trash2 size={13} /> {t('loc.delete')}
                      </button>
                      <button type="button" className="btn btn-secondary btn-sm" onClick={() => setEditing(null)}>{t('common.cancel')}</button>
                    </div>
                  </form>
                ) : (
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      disabled={busy}
                      title={t('loc.subTitle', { path: loc.path })}
                      onClick={() => {
                        setNewPath(`${loc.path} / `)
                        setTimeout(() => newRef.current?.focus(), 20)
                      }}
                    >
                      <Plus size={13} /> {t('loc.sub')}
                    </button>
                    <button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={() => (setEditing({ path: loc.path, mode: 'rename' }), setDraft(leaf))}>
                      {t('loc.rename')}
                    </button>
                    {(parent !== '' || moveTargets(loc.path).length > 0) && (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        disabled={busy}
                        onClick={() => (setEditing({ path: loc.path, mode: 'move' }), setDraft(parent !== '' ? TOP : moveTargets(loc.path)[0]?.path || ''))}
                      >
                        {t('loc.move')}
                      </button>
                    )}
                    <button type="button" className="btn btn-danger btn-sm" disabled={busy} onClick={() => (setEditing({ path: loc.path, mode: 'delete' }), setDraft(''))}>
                      {t('loc.delete')}
                    </button>
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
