import { useState } from 'react'
import { ChevronDown, ChevronRight, Lock } from 'lucide-react'
import { fmtDate, t } from '../i18n'
import { parseISODate, todayISO } from '../customFields'
import { matchesCustomRule, type CustomFilterRule } from '../filters'
import type { CollectionItem, CustomField } from '../types'

// Filter auf eigene Felder in der Filterleiste. Bei 390 px: ein eingeklappter
// Bereich „Eigene Felder“, je Feld eine Zeile; die Eingaben klappen erst beim
// Antippen auf. Aktive Filter erscheinen wie alle anderen als Chips.
// Die Zahlen an den Knöpfen zählen mit derselben Funktion wie Sammlung und
// Smart-Playlist (matchesCustomRule).

const sectionHead = {
  fontSize: '0.7rem',
  fontWeight: 700,
  textTransform: 'uppercase' as const,
  letterSpacing: '0.07em',
  color: 'var(--text-dim)',
}

const pillStyle = { padding: '6px 11px', fontSize: '0.78rem', minHeight: 36 }

function fmtISO(s?: string): string {
  const d = s ? parseISODate(s) : null
  return d ? fmtDate(d) : ''
}

// customRuleLabel: Text für Chip und Hinweis. field fehlt: „Feld fehlt“.
export function customRuleLabel(r: CustomFilterRule, field: CustomField | undefined): string {
  const name = field?.name || r.name
  if (!field) return t('cff.chipMissing', { name })
  let v = ''
  switch (r.op) {
    case 'unset':
      v = t('cf.notSet')
      break
    case 'contains':
      v = t('cff.containsValue', { v: r.text || '' })
      break
    case 'anyOf': {
      const labels = (r.options || []).map((o) => field.options.find((x) => x.id === o)?.label || '?')
      if (r.includeUnset) labels.push(t('cf.notSet'))
      v = labels.join(', ')
      break
    }
    case 'yes':
      v = t('common.yes')
      break
    case 'no':
      v = t('common.no')
      break
    case 'olderThan':
      v = r.includeUnset === false ? t('cff.olderValue', { n: r.months ?? 6 }) : t('cff.olderOrUnsetValue', { n: r.months ?? 6 })
      break
    case 'between': {
      const f = field.type === 'date' ? fmtISO(r.from) : r.from || ''
      const to = field.type === 'date' ? fmtISO(r.to) : r.to || ''
      v = f && to ? `${f} – ${to}` : f ? t('cff.fromValue', { v: f }) : to ? t('cff.toValue', { v: to }) : t('cff.anyValue')
      break
    }
  }
  return `${name}: ${v}`
}

interface Props {
  fields: CustomField[]
  rules: CustomFilterRule[]
  onChange: (rules: CustomFilterRule[]) => void
  source: CollectionItem[]
}

export function CustomFilterSection({ fields, rules, onChange, source }: Props) {
  const [open, setOpen] = useState<string | null>(null)
  const activeCount = rules.filter((r) => fields.some((f) => f.id === r.field)).length
  // Offen, wenn beim Öffnen der Filter schon einer aktiv ist; danach bestimmt
  // nur das Antippen (ein letzter entfernter Filter klappt nichts zu).
  const [secOpen, setSecOpen] = useState(activeCount > 0)
  if (fields.length === 0) return null
  const today = todayISO()
  const count = (r: CustomFilterRule) => source.filter((it) => matchesCustomRule(it, r, today)).length
  const ruleFor = (id: string) => rules.find((r) => r.field === id)
  const setRule = (f: CustomField, r: Omit<CustomFilterRule, 'field' | 'name'> | null) => {
    const rest = rules.filter((x) => x.field !== f.id)
    onChange(r ? [...rest, { ...r, field: f.id, name: f.name }] : rest)
  }

  return (
    <details
      data-testid="custom-filters"
      style={{ display: 'flex', flexDirection: 'column', gap: 6 }}
      open={secOpen}
      onToggle={(e) => setSecOpen((e.currentTarget as HTMLDetailsElement).open)}
    >
      <summary style={{ ...sectionHead, cursor: 'pointer', minHeight: 36, display: 'flex', alignItems: 'center', gap: 6 }}>
        <Lock size={11} /> {t('cff.title')}
        {activeCount > 0 && <span style={{ textTransform: 'none', letterSpacing: 0 }}>· {t('cff.active', { n: activeCount })}</span>}
      </summary>
      <div style={{ display: 'flex', flexDirection: 'column', gap: 4, marginTop: 6 }}>
        {fields.map((f) => {
          const r = ruleFor(f.id)
          const isOpen = open === f.id
          return (
            <div key={f.id} data-testid="custom-filter-row" data-field={f.name} style={{ border: '1px solid var(--border)', borderRadius: 10 }}>
              <button
                type="button"
                aria-expanded={isOpen}
                onClick={() => setOpen(isOpen ? null : f.id)}
                style={{ width: '100%', display: 'flex', alignItems: 'center', gap: 8, padding: '8px 10px', minHeight: 40, textAlign: 'left', color: 'var(--text)' }}
              >
                {isOpen ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                <span style={{ fontWeight: 600, fontSize: '0.84rem', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>{f.name}</span>
                <span style={{ fontSize: '0.74rem', color: r ? 'var(--accent)' : 'var(--text-muted)', marginLeft: 'auto', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>
                  {r ? customRuleLabel(r, f).slice(f.name.length + 2) : t(`cf.type.${f.type}`)}
                </span>
              </button>
              {isOpen && (
                <div style={{ padding: '0 10px 10px', display: 'flex', flexDirection: 'column', gap: 8 }}>
                  <RuleEditor field={f} rule={r} setRule={(x) => setRule(f, x)} count={count} />
                  {r && (
                    <button type="button" className="btn btn-secondary btn-sm" style={{ alignSelf: 'flex-start', minHeight: 36 }} onClick={() => setRule(f, null)}>
                      {t('cff.remove')}
                    </button>
                  )}
                </div>
              )}
            </div>
          )
        })}
      </div>
    </details>
  )
}

type RuleBody = Omit<CustomFilterRule, 'field' | 'name'>

function RuleEditor({
  field: f,
  rule: r,
  setRule,
  count,
}: {
  field: CustomField
  rule: CustomFilterRule | undefined
  setRule: (r: RuleBody | null) => void
  count: (r: CustomFilterRule) => number
}) {
  const probe = (b: RuleBody) => count({ ...b, field: f.id, name: f.name })
  const Pill = ({ active, label, body, onClick }: { active: boolean; label: string; body: RuleBody; onClick: () => void }) => (
    <button type="button" className={`pill ${active ? 'active' : ''}`} aria-pressed={active} style={pillStyle} onClick={onClick}>
      {label} <span style={{ opacity: 0.72, fontSize: '0.85em' }}>{probe(body)}</span>
    </button>
  )
  const unsetPill = (
    <Pill active={r?.op === 'unset'} label={t('cf.notSet')} body={{ op: 'unset' }} onClick={() => setRule(r?.op === 'unset' ? null : { op: 'unset' })} />
  )

  switch (f.type) {
    case 'bool':
      return (
        <div role="group" aria-label={f.name} style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
          <Pill active={r?.op === 'yes'} label={t('common.yes')} body={{ op: 'yes' }} onClick={() => setRule(r?.op === 'yes' ? null : { op: 'yes' })} />
          <Pill active={r?.op === 'no'} label={t('common.no')} body={{ op: 'no' }} onClick={() => setRule(r?.op === 'no' ? null : { op: 'no' })} />
          {unsetPill}
        </div>
      )
    case 'select': {
      const chosen = r?.op === 'anyOf' ? r.options || [] : []
      const withUnset = r?.op === 'unset' || (r?.op === 'anyOf' && r.includeUnset === true)
      const apply = (opts: string[], unset: boolean) =>
        setRule(opts.length > 0 ? { op: 'anyOf', options: opts, includeUnset: unset } : unset ? { op: 'unset' } : null)
      return (
        <div role="group" aria-label={f.name} style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
          {f.options.map((o) => {
            const on = chosen.includes(o.id)
            return (
              <Pill
                key={o.id}
                active={on}
                label={o.label}
                body={{ op: 'anyOf', options: [o.id] }}
                onClick={() => apply(on ? chosen.filter((x) => x !== o.id) : [...chosen, o.id], withUnset)}
              />
            )
          })}
          <Pill active={withUnset} label={t('cf.notSet')} body={{ op: 'unset' }} onClick={() => apply(chosen, !withUnset)} />
        </div>
      )
    }
    case 'text':
      return (
        <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
          <input
            className="input"
            style={{ flex: '1 1 160px', minWidth: 0 }}
            aria-label={t('cff.containsFor', { name: f.name })}
            placeholder={t('cff.containsPlaceholder')}
            value={r?.op === 'contains' ? r.text || '' : ''}
            onChange={(e) => setRule(e.target.value.trim() ? { op: 'contains', text: e.target.value } : null)}
          />
          {unsetPill}
        </div>
      )
    case 'number':
    case 'date': {
      const isDate = f.type === 'date'
      const mode = r?.op === 'olderThan' ? 'older' : r?.op === 'between' ? 'between' : r?.op === 'unset' ? 'unset' : ''
      const months = r?.op === 'olderThan' ? r.months ?? 6 : 6
      const includeUnset = r?.op === 'olderThan' ? r.includeUnset !== false : true
      const from = r?.op === 'between' ? r.from || '' : ''
      const to = r?.op === 'between' ? r.to || '' : ''
      const setBetween = (a: string, b: string) => setRule({ op: 'between', from: a || undefined, to: b || undefined })
      return (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <div role="group" aria-label={f.name} style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
            {unsetPill}
            {isDate && (
              <button
                type="button"
                className={`pill ${mode === 'older' ? 'active' : ''}`}
                aria-pressed={mode === 'older'}
                style={pillStyle}
                onClick={() => setRule(mode === 'older' ? null : { op: 'olderThan', months: 6, includeUnset: true })}
              >
                {t('cff.older')}
              </button>
            )}
            <button
              type="button"
              className={`pill ${mode === 'between' ? 'active' : ''}`}
              aria-pressed={mode === 'between'}
              style={pillStyle}
              onClick={() => setRule(mode === 'between' ? null : { op: 'between' })}
            >
              {t('cff.between')}
            </button>
          </div>
          {mode === 'older' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              <label style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', fontSize: '0.82rem' }}>
                {t('cff.olderPrefix')}
                <input
                  className="input"
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={600}
                  style={{ width: 80 }}
                  aria-label={t('cff.monthsFor', { name: f.name })}
                  value={months}
                  onChange={(e) => {
                    const n = Math.max(1, Math.min(600, Math.floor(Number(e.target.value) || 1)))
                    setRule({ op: 'olderThan', months: n, includeUnset })
                  }}
                />
                {t('cff.olderSuffix')}
              </label>
              <label style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: '0.82rem', minHeight: 36 }}>
                <input
                  type="checkbox"
                  checked={includeUnset}
                  onChange={(e) => setRule({ op: 'olderThan', months, includeUnset: e.target.checked })}
                  style={{ width: 20, height: 20 }}
                />
                {t('cff.includeUnset')}
              </label>
              <div style={{ fontSize: '0.78rem', color: 'var(--text-muted)' }} data-testid="custom-filter-count">
                {t('cff.matches', { n: probe({ op: 'olderThan', months, includeUnset }) })}
              </div>
            </div>
          )}
          {mode === 'between' && (
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
              <input
                className="input"
                type={isDate ? 'date' : 'text'}
                inputMode={isDate ? undefined : 'decimal'}
                style={{ flex: '1 1 130px', minWidth: 0 }}
                aria-label={t('cff.fromFor', { name: f.name })}
                placeholder={isDate ? undefined : t('cff.from')}
                value={from}
                onChange={(e) => setBetween(e.target.value, to)}
              />
              <span aria-hidden>–</span>
              <input
                className="input"
                type={isDate ? 'date' : 'text'}
                inputMode={isDate ? undefined : 'decimal'}
                style={{ flex: '1 1 130px', minWidth: 0 }}
                aria-label={t('cff.toFor', { name: f.name })}
                placeholder={isDate ? undefined : t('cff.to')}
                value={to}
                onChange={(e) => setBetween(from, e.target.value)}
              />
              <div style={{ fontSize: '0.78rem', color: 'var(--text-muted)', flexBasis: '100%' }}>
                {t('cff.matches', { n: probe({ op: 'between', from: from || undefined, to: to || undefined }) })}
              </div>
            </div>
          )}
        </div>
      )
    }
  }
  return null
}
