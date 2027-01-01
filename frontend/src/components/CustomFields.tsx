import { useEffect, useRef, useState } from 'react'
import { CalendarCheck, Lock } from 'lucide-react'
import { api } from '../api'
import { t } from '../i18n'
import { formatCustomValue, todayISO, toDraft, type CustomDraftValue } from '../customFields'
import type { CollectionItem, CustomField, CustomValue } from '../types'

const boxStyle = {
  background: 'var(--bg-input)',
  borderLeft: '3px solid #a78bfa',
  display: 'flex',
  flexDirection: 'column' as const,
  gap: 10,
}

const headStyle = {
  fontSize: '0.76rem',
  fontWeight: 800,
  textTransform: 'uppercase' as const,
  letterSpacing: '0.06em',
  color: '#c4b5fd',
  display: 'flex',
  alignItems: 'center',
  gap: 6,
}

// Kopf „Nur in aside“: eigene Felder gehen nie zu Discogs.
function OnlyHereHead() {
  return (
    <>
      <div style={headStyle}>
        <Lock size={12} /> {t('cf.onlyHere')}
      </div>
      <div style={{ fontSize: '0.78rem', color: 'var(--text-muted)', marginTop: -6 }}>{t('cf.onlyHereText')}</div>
    </>
  )
}

interface InputsProps {
  fields: CustomField[]
  initial?: Record<string, CustomValue>
  draft: Record<string, CustomDraftValue>
  onChange: (id: string, v: CustomDraftValue) => void
}

// Eingabefelder für Bearbeiten und Hinzufügen. Der Entwurf enthält nur
// angefasste Felder; die übrigen zeigen den Stand beim Öffnen.
export function CustomFieldInputs({ fields, initial, draft, onChange }: InputsProps) {
  if (fields.length === 0) return null
  return (
    <div className="card" data-testid="custom-fields-edit" style={boxStyle}>
      <OnlyHereHead />
      {fields.map((f) => {
        const v = f.id in draft ? draft[f.id] : toDraft(f, initial?.[f.id])
        const inputId = `cf-${f.id}`
        return (
          <div key={f.id} className="field" data-testid="custom-field-input" data-field={f.name}>
            <label htmlFor={f.type === 'bool' ? undefined : inputId}>{f.name}</label>
            {f.type === 'bool' ? (
              <div role="group" aria-label={f.name} style={{ display: 'flex', gap: 6 }}>
                {([true, false, null] as const).map((b) => (
                  <button
                    key={String(b)}
                    type="button"
                    className={`pill ${v === b ? 'active' : ''}`}
                    aria-pressed={v === b}
                    style={{ padding: '6px 12px', minHeight: 36 }}
                    onClick={() => onChange(f.id, b)}
                  >
                    {b === true ? t('common.yes') : b === false ? t('common.no') : t('cf.notSet')}
                  </button>
                ))}
              </div>
            ) : f.type === 'select' ? (
              <select id={inputId} className="select" value={typeof v === 'string' ? v : ''} onChange={(e) => onChange(f.id, e.target.value)}>
                <option value="">{t('cf.notSet')}</option>
                {f.options.map((o) => (
                  <option key={o.id} value={o.id}>
                    {o.label}
                  </option>
                ))}
              </select>
            ) : f.type === 'date' ? (
              <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                <input
                  id={inputId}
                  className="input"
                  type="date"
                  value={typeof v === 'string' ? v : ''}
                  onChange={(e) => onChange(f.id, e.target.value)}
                  style={{ flex: '1 1 150px', minWidth: 0 }}
                />
                <button type="button" className="btn btn-secondary btn-sm" style={{ minHeight: 36 }} onClick={() => onChange(f.id, todayISO())}>
                  <CalendarCheck size={14} /> {t('cf.today')}
                </button>
                {typeof v === 'string' && v !== '' && (
                  <button type="button" className="btn btn-secondary btn-sm" style={{ minHeight: 36 }} onClick={() => onChange(f.id, '')}>
                    {t('cf.clear')}
                  </button>
                )}
              </div>
            ) : (
              <input
                id={inputId}
                className="input"
                type="text"
                inputMode={f.type === 'number' ? 'decimal' : undefined}
                maxLength={f.type === 'text' ? 1000 : 40}
                placeholder={f.type === 'number' ? t('cf.numberPlaceholder') : undefined}
                value={typeof v === 'string' ? v : ''}
                onChange={(e) => onChange(f.id, e.target.value)}
              />
            )}
          </div>
        )
      })}
    </div>
  )
}

interface ViewProps {
  item: CollectionItem
  fields: CustomField[]
  onUpdated: (item: CollectionItem) => void
  notify: (msg: string) => void
}

// Anzeige in der Detailansicht. Datumsfelder haben „Heute“: ein Tipp, ohne
// erst „Bearbeiten“ zu öffnen, mit „Rückgängig“ in der Meldung.
export function CustomFieldsView({ item, fields, onUpdated, notify }: ViewProps) {
  const [busy, setBusy] = useState(false)
  const [undo, setUndo] = useState<{ fieldId: string; name: string; prev: CustomValue | null } | null>(null)
  const timer = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(timer.current), [])
  if (fields.length === 0) return null
  const values = item.custom_values || {}

  async function setToday(f: CustomField) {
    setBusy(true)
    try {
      const prev = values[f.id] ?? null
      const updated = await api.patchCustomValues(item.id, { [f.id]: todayISO() })
      onUpdated(updated)
      setUndo({ fieldId: f.id, name: f.name, prev })
      window.clearTimeout(timer.current)
      timer.current = window.setTimeout(() => setUndo(null), 10000)
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.custom_save_failed'))
    } finally {
      setBusy(false)
    }
  }

  async function doUndo() {
    if (!undo) return
    setBusy(true)
    try {
      const updated = await api.patchCustomValues(item.id, { [undo.fieldId]: undo.prev })
      onUpdated(updated)
      setUndo(null)
      notify(t('cf.undone', { name: undo.name }))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.custom_save_failed'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="card" data-testid="custom-fields-view" style={{ ...boxStyle, fontSize: '0.86rem' }}>
      <OnlyHereHead />
      {fields.map((f) => {
        const shown = formatCustomValue(f, values[f.id])
        return (
          <div key={f.id} data-testid="custom-field-row" data-field={f.name} style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', minHeight: 36 }}>
            <strong style={{ color: 'var(--text-muted)' }}>{f.name}</strong>
            <span style={{ color: shown ? undefined : 'var(--text-dim)', overflowWrap: 'anywhere', minWidth: 0 }}>{shown || t('cf.notSet')}</span>
            {f.type === 'date' && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                style={{ marginLeft: 'auto', minHeight: 36 }}
                disabled={busy}
                aria-label={t('cf.todayFor', { name: f.name })}
                onClick={() => void setToday(f)}
              >
                <CalendarCheck size={14} /> {t('cf.today')}
              </button>
            )}
          </div>
        )
      })}
      {undo && (
        <div role="status" data-testid="custom-undo" style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', padding: '6px 10px', borderRadius: 8, background: 'rgba(167, 139, 250, 0.12)' }}>
          <span style={{ flex: '1 1 160px', minWidth: 0 }}>{t('cf.setToday', { name: undo.name })}</span>
          <button type="button" className="btn btn-secondary btn-sm" style={{ minHeight: 36 }} disabled={busy} onClick={() => void doUndo()}>
            {t('cf.undo')}
          </button>
        </div>
      )}
    </div>
  )
}
