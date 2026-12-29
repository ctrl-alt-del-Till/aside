import { useSyncExternalStore } from 'react'
import { de, type MessageKey } from './de'
import { en } from './en'

// Schlankes i18n ohne Zusatzbibliothek. de.ts ist die Quelle aller Texte,
// en.ts ist gegen deren Schlüssel geprüft (fehlende oder überzählige
// Schlüssel scheitern bei tsc). Mehrzahl über Schlüssel mit _one/_other.

export type Locale = 'de' | 'en'
export const LOCALES: Locale[] = ['de', 'en']
const STORAGE_KEY = 'aside.locale'
const dicts: Record<Locale, Record<MessageKey, string>> = { de, en }
const intlTag: Record<Locale, string> = { de: 'de-DE', en: 'en-GB' }

export function isLocale(v: unknown): v is Locale {
  return v === 'de' || v === 'en'
}

// Vor der Anmeldung: gespeicherte Wahl, sonst deutscher Browser Deutsch,
// alle anderen Englisch.
export function detectLocale(): Locale {
  try {
    const saved = localStorage.getItem(STORAGE_KEY)
    if (isLocale(saved)) return saved
  } catch {
    // kein Speicher verfügbar
  }
  const langs = typeof navigator !== 'undefined' ? navigator.languages?.length ? navigator.languages : [navigator.language] : []
  return langs[0]?.toLowerCase().startsWith('de') ? 'de' : 'en'
}

let current: Locale = typeof window === 'undefined' ? 'de' : detectLocale()
const listeners = new Set<() => void>()

function applyDocument() {
  if (typeof document !== 'undefined') document.documentElement.lang = current
}
applyDocument()

export function getLocale(): Locale {
  return current
}

export function setLocale(l: Locale) {
  if (!isLocale(l)) return
  try {
    localStorage.setItem(STORAGE_KEY, l)
  } catch {
    // ignorieren
  }
  if (l === current) return
  current = l
  applyDocument()
  listeners.forEach((fn) => fn())
}

function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

export type Vars = Record<string, string | number>

function fill(text: string, vars?: Vars): string {
  if (!vars) return text
  return text.replace(/\{(\w+)\}/g, (m, k) => (k in vars ? String(vars[k]) : m))
}

export function t(key: MessageKey, vars?: Vars): string {
  return fill(dicts[current][key] ?? de[key] ?? key, vars)
}

type PluralBase = MessageKey extends infer K ? (K extends `${infer B}_other` ? B : never) : never
const pluralRules: Partial<Record<Locale, Intl.PluralRules>> = {}

// tp('items.count', 3) → Schlüssel items.count_one oder items.count_other, mit {n}.
export function tp(base: PluralBase, n: number, vars?: Vars): string {
  const rules = (pluralRules[current] ??= new Intl.PluralRules(intlTag[current]))
  const cat = rules.select(n)
  const key = (`${base}_${cat}` in dicts[current] ? `${base}_${cat}` : `${base}_other`) as MessageKey
  return t(key, { n: fmtNumber(n), ...vars })
}

export function hasKey(key: string): key is MessageKey {
  return key in de
}

// Servertexte kommen als Code mit Werten (siehe backend/messages.go).
// Unbekannte Codes und alte gespeicherte Texte erscheinen unverändert.
export interface ServerMsg {
  code?: string
  params?: Record<string, unknown>
  text?: string
}

export function isServerMsg(v: unknown): v is ServerMsg {
  return !!v && typeof v === 'object' && ('code' in v || 'text' in v)
}

export function tm(m: ServerMsg | string | null | undefined): string {
  if (!m) return ''
  if (typeof m === 'string') return m
  const key = `srv.${m.code ?? ''}`
  if (!m.code || !hasKey(key)) return m.text ?? ''
  const vars: Vars = {}
  for (const [k, v] of Object.entries(m.params ?? {})) {
    if (isServerMsg(v)) vars[k] = tm(v)
    else if (typeof v === 'number') vars[k] = fmtNumber(v)
    else if (typeof v === 'string') vars[k] = v
    else if (v != null) vars[k] = String(v)
  }
  // Ohne Ursache (der Server schickt interne Fehlertexte nicht mit) entfällt
  // der Platzhalter samt Doppelpunkt davor.
  if (!('detail' in vars)) {
    return t(key, { ...vars, detail: '\u0000' }).replace(/[:：]?\s*\u0000/g, '')
  }
  return t(key, vars)
}

export function fmtNumber(n: number, opts?: Intl.NumberFormatOptions): string {
  return new Intl.NumberFormat(intlTag[current], opts).format(n)
}

export function fmtDate(d: string | number | Date | null | undefined, opts: Intl.DateTimeFormatOptions = { dateStyle: 'medium' }): string {
  if (d == null || d === '') return ''
  const date = d instanceof Date ? d : new Date(d)
  if (Number.isNaN(date.getTime())) return ''
  return new Intl.DateTimeFormat(intlTag[current], opts).format(date)
}

export function fmtDateTime(d: string | number | Date | null | undefined): string {
  return fmtDate(d, { dateStyle: 'medium', timeStyle: 'short' })
}

export function intlLocale(): string {
  return intlTag[current]
}

// Hook für Komponenten: rendert beim Sprachwechsel neu (ohne Neuladen).
export function useI18n() {
  const locale = useSyncExternalStore(subscribe, getLocale, getLocale)
  return { locale, t, tp, tm, fmtDate, fmtDateTime, fmtNumber }
}

export type { MessageKey }
