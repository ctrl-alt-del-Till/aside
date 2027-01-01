import { Lock } from 'lucide-react'
import { t } from '../i18n'
import { todayISO } from '../customFields'
import type { CustomPatch } from '../api'
import type { CustomField } from '../types'

// Eigene Felder in der Mehrfachbearbeitung. Je Feld: „nicht ändern“
// (Standard), „setzen auf …“, bei Datum „Heute“, „leeren“. Leeren ist rot
// markiert und wird vor dem Anwenden mit der Zahl der Platten bestätigt.

export type BulkCustomMode = 'keep' | 'set' | 'today' | 'clear'
export type BulkCustomState = Record<string, { mode: BulkCustomMode; value: string | boolean | null }>

// bulkCustomPatch: Patch für den Server, nur Felder mit Aktion. null, wenn
// ein „setzen auf …“ noch keinen Wert hat (dann lässt sich nichts anwenden).
export function bulkCustomPatch(fields: CustomField[], state: BulkCustomState): CustomPatch | null {
  const patch: CustomPatch = {}
  for (const f of fields) {
    const st = state[f.id]
    if (!st || st.mode === 'keep') continue
    if (st.mode === 'clear') patch[f.id] = null
    else if (st.mode === 'today') patch[f.id] = todayISO()
    else if (typeof st.value === 'boolean') patch[f.id] = st.value
    else if (typeof st.value === 'string' && st.value.trim() !== '') patch[f.id] = st.value.trim()
    else return null
  }
  return patch
}

export function bulkCustomClears(fields: CustomField[], state: BulkCustomState): CustomField[] {
  return fields.filter((f) => state[f.id]?.mode === 'clear')
}

export function BulkCustomFields({
  fields,
  state,
  onChange,
}: {
  fields: CustomField[]
  state: BulkCustomState
  onChange: (s: BulkCustomState) => void
}) {
  if (fields.length === 0) return null
  const set = (id: string, v: Partial<BulkCustomState[string]>) =>
    onChange({ ...state, [id]: { ...(state[id] || { mode: 'keep', value: null }), ...v } })
  return (
    <div className="field" data-testid="bulk-custom" style={{ borderLeft: '3px solid #a78bfa', paddingLeft: 10, gap: 10 }}>
      <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: '#c4b5fd' }}>
        <Lock size={13} /> {t('bulk.customTitle')}
      </label>
      {fields.map((f) => {
        const st = state[f.id] || { mode: 'keep' as BulkCustomMode, value: null }
        const selId = `bulk-cf-${f.id}`
        return (
          <div key={f.id} data-testid="bulk-custom-row" data-field={f.name} style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <label htmlFor={selId} style={{ fontSize: '0.84rem', fontWeight: 600 }}>
              {f.name}
            </label>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              <select
                id={selId}
                className="select"
                style={{ width: 'auto', minWidth: 150, color: st.mode === 'clear' ? '#f87171' : undefined }}
                aria-label={t('bulk.customActionFor', { name: f.name })}
                value={st.mode}
                onChange={(e) => {
                  const mode = e.target.value as BulkCustomMode
                  set(f.id, { mode, value: mode === 'set' && f.type === 'bool' ? true : mode === 'set' ? st.value ?? '' : null })
                }}
              >
                <option value="keep">{t('bulk.noChange')}</option>
                <option value="set">{t('bulk.customSet')}</option>
                {f.type === 'date' && <option value="today">{t('bulk.customToday')}</option>}
                <option value="clear">{t('bulk.customClear')}</option>
              </select>
              {st.mode === 'set' && <BulkValueInput field={f} value={st.value} onChange={(v) => set(f.id, { value: v })} />}
            </div>
          </div>
        )
      })}
    </div>
  )
}

function BulkValueInput({ field: f, value, onChange }: { field: CustomField; value: string | boolean | null; onChange: (v: string | boolean) => void }) {
  const aria = t('bulk.customValueFor', { name: f.name })
  switch (f.type) {
    case 'bool':
      return (
        <div role="group" aria-label={aria} style={{ display: 'flex', gap: 6 }}>
          {[true, false].map((b) => (
            <button key={String(b)} type="button" className={`pill ${value === b ? 'active' : ''}`} aria-pressed={value === b} style={{ padding: '6px 12px', minHeight: 36 }} onClick={() => onChange(b)}>
              {b ? t('common.yes') : t('common.no')}
            </button>
          ))}
        </div>
      )
    case 'select':
      return (
        <select className="select" style={{ flex: '1 1 160px' }} aria-label={aria} value={typeof value === 'string' ? value : ''} onChange={(e) => onChange(e.target.value)}>
          <option value="">{t('bulk.customChoose')}</option>
          {f.options.map((o) => (
            <option key={o.id} value={o.id}>
              {o.label}
            </option>
          ))}
        </select>
      )
    case 'date':
      return (
        <div style={{ display: 'flex', gap: 6, flex: '1 1 200px', minWidth: 0 }}>
          <input className="input" type="date" style={{ flex: 1, minWidth: 0 }} aria-label={aria} value={typeof value === 'string' ? value : ''} onChange={(e) => onChange(e.target.value)} />
          <button type="button" className="btn btn-secondary btn-sm" style={{ minHeight: 36 }} onClick={() => onChange(todayISO())}>
            {t('cf.today')}
          </button>
        </div>
      )
    case 'number':
      return (
        <input className="input" inputMode="decimal" style={{ flex: '1 1 140px', minWidth: 0 }} aria-label={aria} placeholder={t('cf.numberPlaceholder')} value={typeof value === 'string' ? value : ''} onChange={(e) => onChange(e.target.value)} />
      )
    default:
      return <input className="input" style={{ flex: '1 1 180px', minWidth: 0 }} aria-label={aria} value={typeof value === 'string' ? value : ''} onChange={(e) => onChange(e.target.value)} />
  }
}
