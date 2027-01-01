import { FormEvent, useState } from 'react'
import { ArrowDown, ArrowUp, ChevronDown, ChevronRight, ListPlus, Lock, Plus, RotateCcw, Trash2 } from 'lucide-react'
import { api, ApiError } from '../api'
import { fmtDate, t, tp } from '../i18n'
import { customFieldTypes, setCustomFieldList, useCustomFields } from '../customFields'
import { Collapsible } from './Collapsible'
import type { CustomField, CustomFieldList, CustomFieldType } from '../types'

interface Props {
  notify: (msg: string) => void
  // Werte von Exemplaren haben sich geändert: Sammlung neu laden
  onChanged: () => void
}

type Edit =
  | { id: string; mode: 'rename'; draft: string }
  | { id: string; mode: 'delete' }
  | { id: string; mode: 'option'; optionId: string; draft: string }
  | { id: string; mode: 'optionDelete'; optionId: string; moveTo: string }
  | null

const typeLabel = (ty: CustomFieldType) => t(`cf.type.${ty}`)

// Vorschläge, die man mit einem Tipp anlegt (nie ungefragt).
const suggestions: Array<{ key: 'cf.suggest.washed' | 'cf.suggest.sleeve'; type: CustomFieldType }> = [
  { key: 'cf.suggest.washed', type: 'date' },
  { key: 'cf.suggest.sleeve', type: 'bool' },
]

// Eigene Felder verwalten: anlegen, umbenennen, sortieren, Optionen, löschen
// und wiederherstellen. Nur in aside, nie zu Discogs.
export function CustomFieldManager({ notify, onChanged }: Props) {
  const { fields, deleted } = useCustomFields()
  const [busy, setBusy] = useState(false)
  const [newName, setNewName] = useState('')
  const [newType, setNewType] = useState<CustomFieldType>('text')
  const [newOption, setNewOption] = useState<Record<string, string>>({})
  const [edit, setEdit] = useState<Edit>(null)
  // Zugeklappt: nur Name, Typ und Anzahl; Knöpfe erst nach dem Antippen.
  const [openId, setOpenId] = useState<string | null>(null)
  const taken = new Set(fields.map((f) => f.name.toLowerCase()))

  async function run<T extends CustomFieldList>(fn: () => Promise<T>, done?: (res: T) => string | null, changed = false) {
    setBusy(true)
    try {
      const res = await fn()
      setCustomFieldList(res)
      setEdit(null)
      if (changed) onChanged()
      const msg = done?.(res)
      if (msg) notify(msg)
      return res
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.custom_save_failed'))
      return null
    } finally {
      setBusy(false)
    }
  }

  function create(name: string, type: CustomFieldType) {
    return run(() => api.createCustomField({ name, type }), () => t('cf.created', { name }))
  }

  function submitNew(e: FormEvent) {
    e.preventDefault()
    const n = newName.trim()
    if (!n) return
    void create(n, newType).then((res) => res && setNewName(''))
  }

  function move(id: string, dir: -1 | 1) {
    const ids = fields.map((f) => f.id)
    const i = ids.indexOf(id)
    const j = i + dir
    if (i < 0 || j < 0 || j >= ids.length) return
    ;[ids[i], ids[j]] = [ids[j], ids[i]]
    void run(() => api.orderCustomFields(ids))
  }

  function changeType(f: CustomField, type: CustomFieldType) {
    void run(() => api.updateCustomField(f.id, { type }), () => t('cf.typeChanged', { name: f.name, type: typeLabel(type) }))
  }

  function addOption(f: CustomField) {
    const label = (newOption[f.id] || '').trim()
    if (!label) return
    void run(() => api.updateCustomField(f.id, { options: [...f.options, { label }] }), () => null).then((res) => {
      if (res) setNewOption((m) => ({ ...m, [f.id]: '' }))
    })
  }

  function renameOption(f: CustomField, optionId: string, label: string) {
    const clean = label.trim()
    if (!clean) return
    void run(() => api.updateCustomField(f.id, { options: f.options.map((o) => (o.id === optionId ? { id: o.id, label: clean } : o)) }), () => null, true)
  }

  async function restore(f: CustomField) {
    setBusy(true)
    try {
      let res: CustomFieldList
      try {
        res = await api.restoreCustomField(f.id)
      } catch (err) {
        if (!(err instanceof ApiError) || err.code !== 'custom_field_name_taken') throw err
        const name = window.prompt(t('cf.restoreNewName', { name: f.name }), `${f.name} (2)`)
        if (!name || !name.trim()) return
        res = await api.restoreCustomField(f.id, name.trim())
      }
      setCustomFieldList(res)
      onChanged()
      notify(t('cf.restored', { name: f.name }))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.custom_save_failed'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="card" data-testid="custom-field-manager" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
        <h3 style={{ fontSize: '1rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
          <ListPlus size={18} color="#a78bfa" /> {t('cf.title')}
        </h3>
        <span style={{ fontSize: '0.78rem', color: 'var(--text-dim)' }}>{tp('cf.count', fields.length)}</span>
      </div>
      <p style={{ fontSize: '0.84rem', color: 'var(--text-muted)', display: 'flex', gap: 6, alignItems: 'flex-start' }}>
        <Lock size={14} style={{ flexShrink: 0, marginTop: 2 }} /> {t('cf.text')}
      </p>

      {suggestions.some((s) => !taken.has(t(s.key).toLowerCase())) && (
        <div data-testid="custom-suggestions" style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
          <span style={{ fontSize: '0.82rem', color: 'var(--text-muted)' }}>{t('cf.suggestions')}</span>
          {suggestions
            .filter((s) => !taken.has(t(s.key).toLowerCase()))
            .map((s) => (
              <button key={s.key} type="button" className="btn btn-secondary btn-sm" style={{ minHeight: 36 }} disabled={busy} onClick={() => void create(t(s.key), s.type)}>
                <Plus size={13} /> {t(s.key)} ({typeLabel(s.type)})
              </button>
            ))}
        </div>
      )}

      <form onSubmit={submitNew} style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
        <input
          className="input"
          value={newName}
          maxLength={60}
          onChange={(e) => setNewName(e.target.value)}
          placeholder={t('cf.newPlaceholder')}
          aria-label={t('cf.newName')}
          style={{ flex: '1 1 180px', minWidth: 0 }}
        />
        <select className="select" value={newType} onChange={(e) => setNewType(e.target.value as CustomFieldType)} aria-label={t('cf.typeLabel')} style={{ flex: '0 1 140px', minWidth: 0 }}>
          {customFieldTypes.map((ty) => (
            <option key={ty} value={ty}>
              {typeLabel(ty)}
            </option>
          ))}
        </select>
        <button type="submit" className="btn btn-primary btn-sm" style={{ minHeight: 36 }} disabled={busy || !newName.trim()}>
          <Plus size={15} /> {t('cf.add')}
        </button>
      </form>

      {fields.length === 0 ? (
        <div style={{ fontSize: '0.84rem', color: 'var(--text-dim)' }}>{t('cf.empty')}</div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
          {fields.map((f, i) => {
            const mode = edit?.id === f.id ? edit : null
            const used = f.value_count + f.trash_value_count > 0
            const isOpen = openId === f.id || edit?.id === f.id
            return (
              <div
                key={f.id}
                data-testid="custom-field-row-settings"
                data-field={f.name}
                style={{ display: 'flex', flexDirection: 'column', gap: 6, padding: '8px 10px', borderRadius: 10, background: 'var(--bg-input)', border: '1px solid var(--border)' }}
              >
                <button
                  type="button"
                  data-testid="custom-field-toggle"
                  aria-expanded={isOpen}
                  onClick={() => {
                    setOpenId(isOpen ? null : f.id)
                    if (isOpen) setEdit(null)
                  }}
                  style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0, minHeight: 36, width: '100%', textAlign: 'left', color: 'var(--text)' }}
                >
                  {isOpen ? <ChevronDown size={14} style={{ flexShrink: 0 }} /> : <ChevronRight size={14} style={{ flexShrink: 0 }} />}
                  <span style={{ fontWeight: 700, fontSize: '0.88rem', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>{f.name}</span>
                  <span className="pill" style={{ padding: '2px 7px', fontSize: '0.7rem', flexShrink: 0 }}>{typeLabel(f.type)}</span>
                  <span style={{ fontSize: '0.74rem', color: 'var(--text-dim)', marginLeft: 'auto', flexShrink: 0 }}>{f.value_count}</span>
                </button>

                {isOpen && (
                  <>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                    <span style={{ fontSize: '0.74rem', color: 'var(--text-dim)' }}>{tp('cf.records', f.value_count)}</span>
                    <span style={{ marginLeft: 'auto', display: 'flex', gap: 4, flexShrink: 0 }}>
                      <button type="button" className="btn btn-secondary btn-sm" aria-label={t('cf.up', { name: f.name })} disabled={busy || i === 0} onClick={() => move(f.id, -1)}>
                        <ArrowUp size={14} />
                      </button>
                      <button type="button" className="btn btn-secondary btn-sm" aria-label={t('cf.down', { name: f.name })} disabled={busy || i === fields.length - 1} onClick={() => move(f.id, 1)}>
                        <ArrowDown size={14} />
                      </button>
                    </span>
                  </div>

                  {f.type === 'select' && (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 4, paddingLeft: 4 }}>
                      {f.options.map((o) => {
                        const n = f.option_counts?.[o.id] ?? 0
                        if (mode?.mode === 'option' && mode.optionId === o.id) {
                          return (
                            <form
                              key={o.id}
                              onSubmit={(e) => {
                                e.preventDefault()
                                renameOption(f, o.id, mode.draft)
                              }}
                              style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}
                            >
                              <input
                                className="input"
                                autoFocus
                                maxLength={60}
                                value={mode.draft}
                                aria-label={t('cf.optionName')}
                                onChange={(e) => setEdit({ ...mode, draft: e.target.value })}
                                style={{ flex: '1 1 140px', minWidth: 0 }}
                              />
                              <button type="submit" className="btn btn-primary btn-sm" disabled={busy || !mode.draft.trim()}>
                                {t('common.save')}
                              </button>
                              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setEdit(null)}>
                                {t('common.cancel')}
                              </button>
                            </form>
                          )
                        }
                        if (mode?.mode === 'optionDelete' && mode.optionId === o.id) {
                          const others = f.options.filter((x) => x.id !== o.id)
                          return (
                            <div key={o.id} data-testid="custom-option-delete" style={{ display: 'flex', flexDirection: 'column', gap: 6, padding: 8, borderRadius: 8, border: '1px dashed var(--border)' }}>
                              <span style={{ fontSize: '0.82rem' }}>
                                {n === 0 ? t('cf.optionDeleteUnused', { label: o.label }) : tp('cf.optionDeleteUsed', n, { label: o.label })}
                              </span>
                              {n > 0 && others.length > 0 && (
                                <label style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center', fontSize: '0.82rem' }}>
                                  {t('cf.optionMoveTo')}
                                  <select className="select" value={mode.moveTo} onChange={(e) => setEdit({ ...mode, moveTo: e.target.value })} style={{ flex: '1 1 140px', minWidth: 0 }}>
                                    <option value="">{t('cf.optionClear')}</option>
                                    {others.map((x) => (
                                      <option key={x.id} value={x.id}>
                                        {x.label}
                                      </option>
                                    ))}
                                  </select>
                                </label>
                              )}
                              <div style={{ display: 'flex', gap: 6 }}>
                                <button
                                  type="button"
                                  className="btn btn-danger btn-sm"
                                  disabled={busy}
                                  onClick={() =>
                                    void run(
                                      () => api.deleteCustomOption(f.id, o.id, mode.moveTo ? { moveTo: mode.moveTo } : { clear: true }),
                                      () => t('cf.optionDeleted', { label: o.label }),
                                      true,
                                    )
                                  }
                                >
                                  <Trash2 size={13} /> {t('cf.optionDelete')}
                                </button>
                                <button type="button" className="btn btn-secondary btn-sm" onClick={() => setEdit(null)}>
                                  {t('common.cancel')}
                                </button>
                              </div>
                            </div>
                          )
                        }
                        return (
                          <div key={o.id} data-testid="custom-option" style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', fontSize: '0.84rem' }}>
                            <span style={{ overflowWrap: 'anywhere', minWidth: 0 }}>• {o.label}</span>
                            <span style={{ fontSize: '0.72rem', color: 'var(--text-dim)' }}>{n}</span>
                            <span style={{ marginLeft: 'auto', display: 'flex', gap: 4 }}>
                              <button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={() => setEdit({ id: f.id, mode: 'option', optionId: o.id, draft: o.label })}>
                                {t('cf.rename')}
                              </button>
                              <button
                                type="button"
                                className="btn btn-secondary btn-sm"
                                aria-label={t('cf.optionDeleteAria', { label: o.label })}
                                disabled={busy}
                                onClick={() => setEdit({ id: f.id, mode: 'optionDelete', optionId: o.id, moveTo: '' })}
                              >
                                <Trash2 size={13} />
                              </button>
                            </span>
                          </div>
                        )
                      })}
                      <form
                        onSubmit={(e) => {
                          e.preventDefault()
                          addOption(f)
                        }}
                        style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}
                      >
                        <input
                          className="input"
                          maxLength={60}
                          value={newOption[f.id] || ''}
                          onChange={(e) => setNewOption((m) => ({ ...m, [f.id]: e.target.value }))}
                          placeholder={t('cf.optionPlaceholder')}
                          aria-label={t('cf.optionAdd', { name: f.name })}
                          style={{ flex: '1 1 140px', minWidth: 0 }}
                        />
                        <button type="submit" className="btn btn-secondary btn-sm" disabled={busy || !(newOption[f.id] || '').trim()}>
                          <Plus size={13} /> {t('cf.optionAddShort')}
                        </button>
                      </form>
                    </div>
                  )}

                  {mode?.mode === 'rename' ? (
                    <form
                      onSubmit={(e) => {
                        e.preventDefault()
                        const n = mode.draft.trim()
                        if (!n || n === f.name) return setEdit(null)
                        void run(() => api.updateCustomField(f.id, { name: n }), () => t('cf.renamed', { from: f.name, to: n }), true)
                      }}
                      style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}
                    >
                      <input
                        className="input"
                        autoFocus
                        maxLength={60}
                        value={mode.draft}
                        aria-label={t('cf.newName')}
                        onChange={(e) => setEdit({ ...mode, draft: e.target.value })}
                        style={{ flex: '1 1 150px', minWidth: 0 }}
                      />
                      <button type="submit" className="btn btn-primary btn-sm" disabled={busy || !mode.draft.trim()}>
                        {t('common.save')}
                      </button>
                      <button type="button" className="btn btn-secondary btn-sm" onClick={() => setEdit(null)}>
                        {t('common.cancel')}
                      </button>
                    </form>
                  ) : mode?.mode === 'delete' ? (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                      <span style={{ fontSize: '0.82rem' }} data-testid="custom-delete-confirm">
                        {f.value_count === 0 ? t('cf.deleteUnused', { name: f.name }) : tp('cf.deleteConfirm', f.value_count, { name: f.name })}
                      </span>
                      <div style={{ display: 'flex', gap: 6 }}>
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          disabled={busy}
                          onClick={() => void run(() => api.deleteCustomField(f.id), () => t('cf.deleted', { name: f.name }), true)}
                        >
                          <Trash2 size={13} /> {t('cf.delete')}
                        </button>
                        <button type="button" className="btn btn-secondary btn-sm" onClick={() => setEdit(null)}>
                          {t('common.cancel')}
                        </button>
                      </div>
                    </div>
                  ) : (
                    <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
                      <button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={() => setEdit({ id: f.id, mode: 'rename', draft: f.name })}>
                        {t('cf.rename')}
                      </button>
                      <select
                        className="select"
                        value={f.type}
                        disabled={busy || used}
                        title={used ? t('cf.typeLocked') : undefined}
                        aria-label={t('cf.typeFor', { name: f.name })}
                        onChange={(e) => changeType(f, e.target.value as CustomFieldType)}
                        style={{ flex: '0 1 130px', minWidth: 0, minHeight: 32, padding: '4px 8px' }}
                      >
                        {customFieldTypes.map((ty) => (
                          <option key={ty} value={ty}>
                            {typeLabel(ty)}
                          </option>
                        ))}
                      </select>
                      <button type="button" className="btn btn-danger btn-sm" disabled={busy} onClick={() => setEdit({ id: f.id, mode: 'delete' })}>
                        {t('cf.delete')}
                      </button>
                      {used && <span style={{ fontSize: '0.72rem', color: 'var(--text-dim)', flexBasis: '100%' }}>{t('cf.typeLocked')}</span>}
                    </div>
                  )}
                  </>
                )}
              </div>
            )
          })}
        </div>
      )}

      {deleted.length > 0 && (
        <Collapsible testId="custom-deleted" title={t('cf.deletedTitle')} meta={String(deleted.length)}>
          <span style={{ fontSize: '0.8rem', color: 'var(--text-muted)' }}>{t('cf.deletedText')}</span>
          {deleted.map((f) => (
            <div key={f.id} data-testid="custom-deleted-row" data-field={f.name} style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', fontSize: '0.84rem' }}>
              <span style={{ fontWeight: 600, overflowWrap: 'anywhere', minWidth: 0 }}>{f.name}</span>
              <span style={{ fontSize: '0.74rem', color: 'var(--text-dim)' }}>
                {tp('cf.records', f.value_count)} · {t('cf.purgeAt', { date: fmtDate(f.purge_at) })}
              </span>
              <span style={{ marginLeft: 'auto', display: 'flex', gap: 4 }}>
                <button type="button" className="btn btn-secondary btn-sm" style={{ minHeight: 36 }} disabled={busy} onClick={() => void restore(f)}>
                  <RotateCcw size={13} /> {t('cf.restore')}
                </button>
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  style={{ minHeight: 36 }}
                  disabled={busy}
                  onClick={() => {
                    if (window.confirm(tp('cf.purgeConfirm', f.value_count, { name: f.name }))) {
                      void run(() => api.purgeCustomField(f.id), () => t('cf.purged', { name: f.name }), true)
                    }
                  }}
                >
                  {t('cf.purge')}
                </button>
              </span>
            </div>
          ))}
        </Collapsible>
      )}
    </div>
  )
}
