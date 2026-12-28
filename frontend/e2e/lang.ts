import { test } from '@playwright/test'
import { de } from '../src/i18n/de'
import { en } from '../src/i18n/en'

// Texte für die Browsertests aus denselben Wörterbüchern wie die App.
export type Lang = 'de' | 'en'
type Key = keyof typeof de

export function lang(): Lang {
  return test.info().project.name.endsWith('-en') ? 'en' : 'de'
}

export function tx(key: Key, vars: Record<string, string | number> = {}, l: Lang = lang()): string {
  const text = (l === 'en' ? en : de)[key]
  return text.replace(/\{(\w+)\}/g, (m, k) => (k in vars ? String(vars[k]) : m))
}

// Mehrzahl wie tp(): _one bei 1, sonst _other (Deutsch und Englisch).
export function txp(base: string, n: number, vars: Record<string, string | number> = {}, l: Lang = lang()): string {
  return tx(`${base}_${n === 1 ? 'one' : 'other'}` as Key, { n, ...vars }, l)
}

export function escapeRe(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

// Regulärer Ausdruck aus einem Text: angegebene Werte eingesetzt, übrige Platzhalter beliebig.
export function rx(key: Key, vars: Record<string, string | number> = {}, l: Lang = lang()): RegExp {
  const text = (l === 'en' ? en : de)[key]
  const parts = text.split(/(\{\w+\})/)
  return new RegExp(
    parts
      .map((p) => {
        const m = p.match(/^\{(\w+)\}$/)
        if (!m) return escapeRe(p)
        return m[1] in vars ? escapeRe(String(vars[m[1]])) : '.*'
      })
      .join(''),
  )
}
