import { useSyncExternalStore } from 'react'
import { api, type CustomPatch } from './api'
import { fmtDate, fmtNumber, getLocale, t } from './i18n'
import type { CustomField, CustomFieldList, CustomValue } from './types'

// Gemeinsame Liste der eigenen Felder (nur in aside) für Verwaltung,
// Detailansicht und Hinzufügen. Nach jeder Änderung liefert der Server die
// neue Liste; alle Ansichten folgen ihr.

let current: CustomFieldList = { fields: [], deleted: [] }
let loaded = false
let loading: Promise<void> | null = null
const listeners = new Set<() => void>()

export function setCustomFieldList(list: CustomFieldList) {
  current = { fields: list.fields || [], deleted: list.deleted || [] }
  loaded = true
  listeners.forEach((l) => l())
}

export function refreshCustomFields(): Promise<void> {
  if (!loading) {
    loading = api
      .listCustomFields()
      .then(setCustomFieldList)
      .catch(() => {})
      .finally(() => {
        loading = null
      })
  }
  return loading
}

export function useCustomFields(): CustomFieldList {
  const list = useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => current,
  )
  if (!loaded && !loading) void refreshCustomFields()
  return list
}

// Reines Datum des Geräts als JJJJ-MM-TT, ohne Verschiebung durch die
// Zeitzone (nie toISOString, das rechnet in UTC).
export function todayISO(d: Date = new Date()): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

// JJJJ-MM-TT als lokales Datum (Mitternacht), für die Anzeige.
export function parseISODate(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s)
  if (!m) return null
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  return d.getMonth() === Number(m[2]) - 1 ? d : null
}

// Anzeige eines Werts; leer heißt „nicht angegeben“.
export function formatCustomValue(f: CustomField, v: CustomValue | undefined): string {
  if (v === undefined || v === null) return ''
  switch (f.type) {
    case 'number':
      return typeof v === 'number' ? fmtNumber(v, { maximumFractionDigits: 10 }) : ''
    case 'date': {
      const d = typeof v === 'string' ? parseISODate(v) : null
      return d ? fmtDate(d) : ''
    }
    case 'bool':
      return v === true ? t('common.yes') : v === false ? t('common.no') : ''
    case 'select':
      return f.options.find((o) => o.id === v)?.label ?? ''
    default:
      return String(v)
  }
}

// Entwurf: Werte so, wie die Eingabefelder sie halten. Ja/Nein: null heißt
// „nicht angegeben“; sonst ist ein leerer Text „nicht angegeben“.
export type CustomDraftValue = string | boolean | null

export function toDraft(f: CustomField | undefined, v: CustomValue | undefined): CustomDraftValue {
  if (f?.type === 'bool') return typeof v === 'boolean' ? v : null
  if (v === undefined || v === null) return ''
  if (f?.type === 'number' && typeof v === 'number') {
    const s = String(v)
    return getLocale() === 'de' ? s.replace('.', ',') : s
  }
  return String(v)
}

function normDraft(d: CustomDraftValue): string {
  if (d === null) return ''
  if (typeof d === 'boolean') return d ? 'true' : 'false'
  return d.trim().replace(',', '.')
}

// buildCustomPatch: nur Felder, die gegenüber dem Stand beim Öffnen geändert
// wurden. So überschreibt ein Fenster nie Felder, die es nicht geändert hat.
// Felder, die inzwischen fehlen, gehen trotzdem mit: Der Server lehnt sie
// verständlich ab, die übrigen Eingaben bleiben im Fenster.
export function buildCustomPatch(fields: CustomField[], initial: Record<string, CustomValue> | undefined, draft: Record<string, CustomDraftValue>): CustomPatch {
  const patch: CustomPatch = {}
  for (const [id, d] of Object.entries(draft)) {
    const f = fields.find((x) => x.id === id)
    if (normDraft(d) === normDraft(toDraft(f, initial?.[id]))) continue
    if (typeof d === 'boolean') patch[id] = d
    else if (d === null || d.trim() === '') patch[id] = null
    else patch[id] = d.trim()
  }
  return patch
}

export const customFieldTypes = ['text', 'select', 'bool', 'date', 'number'] as const
