import { beforeEach, describe, expect, it } from 'vitest'
import { applyVaultFilter, countDrawerFilters, EMPTY_FILTER, matchesCustomRule, missingCustomRules, setFilterCustomFields, type CustomFilterRule } from '../src/filters'
import { monthsBeforeISO } from '../src/customDates'
import type { CollectionItem, CustomField } from '../src/types'

const WASH = 'f-wash'
const INNER = 'f-inner'
const MOOD = 'f-mood'
const COUNT = 'f-count'
const NOTE = 'f-note'

const fields: CustomField[] = [
  { id: WASH, name: 'Zuletzt gewaschen', type: 'date', options: [], position: 0 },
  { id: INNER, name: 'Innenhülle erneuert', type: 'bool', options: [], position: 1 },
  { id: MOOD, name: 'Stimmung', type: 'select', options: [{ id: 'o1', label: 'ruhig' }, { id: 'o2', label: 'laut' }], position: 2 },
  { id: COUNT, name: 'Waschgänge', type: 'number', options: [], position: 3 },
  { id: NOTE, name: 'Notiz', type: 'text', options: [], position: 4 },
] as CustomField[]

function item(id: string, cv: Record<string, string | number | boolean>): CollectionItem {
  return { id, artist: 'A', title: id, custom_values: cv } as unknown as CollectionItem
}

const items = [
  item('nie', {}),
  item('alt', { [WASH]: '2026-01-15', [INNER]: true, [MOOD]: 'o1', [COUNT]: 2, [NOTE]: 'Kratzer Seite B' }),
  item('grenze', { [WASH]: '2026-07-01', [INNER]: false, [MOOD]: 'o2', [COUNT]: 10 }),
  item('neu', { [WASH]: '2026-12-31', [COUNT]: -1.5 }),
]

const rule = (r: Partial<CustomFilterRule> & Pick<CustomFilterRule, 'field' | 'op'>): CustomFilterRule => ({ name: 'x', ...r })
const ids = (rules: CustomFilterRule[], today?: string) =>
  items.filter((it) => rules.every((r) => matchesCustomRule(it, r, today))).map((x) => x.id)

beforeEach(() => setFilterCustomFields(fields))

describe('monthsBeforeISO', () => {
  it('begrenzt am Monatsende und über den Jahreswechsel', () => {
    expect(monthsBeforeISO('2027-08-31', 6)).toBe('2027-02-28')
    expect(monthsBeforeISO('2028-08-31', 6)).toBe('2028-02-29')
    expect(monthsBeforeISO('2027-01-01', 6)).toBe('2026-07-01')
    expect(monthsBeforeISO('2027-03-31', 1)).toBe('2027-02-28')
    expect(monthsBeforeISO('2027-01-15', 13)).toBe('2025-12-15')
  })
})

describe('Filter eigener Felder', () => {
  it('Datum: vor mehr als … Monaten, „auch nicht angegeben“ standardmäßig an', () => {
    const today = '2027-01-01'
    // Grenze 2026-07-01: genau sechs Monate ist nicht „mehr als“.
    expect(ids([rule({ field: WASH, op: 'olderThan', months: 6 })], today)).toEqual(['nie', 'alt'])
    expect(ids([rule({ field: WASH, op: 'olderThan', months: 6, includeUnset: true })], today)).toEqual(['nie', 'alt'])
    expect(ids([rule({ field: WASH, op: 'olderThan', months: 6, includeUnset: false })], today)).toEqual(['alt'])
    expect(ids([rule({ field: WASH, op: 'olderThan', months: 6, includeUnset: false })], '2027-01-02')).toEqual(['alt', 'grenze'])
  })
  it('Datum: nicht angegeben und von – bis (einschließlich)', () => {
    expect(ids([rule({ field: WASH, op: 'unset' })])).toEqual(['nie'])
    expect(ids([rule({ field: WASH, op: 'between', from: '2026-07-01', to: '2026-12-31' })])).toEqual(['grenze', 'neu'])
    expect(ids([rule({ field: WASH, op: 'between', to: '2026-06-30' })])).toEqual(['alt'])
  })
  it('Ja/Nein mit drei Zuständen', () => {
    expect(ids([rule({ field: INNER, op: 'yes' })])).toEqual(['alt'])
    expect(ids([rule({ field: INNER, op: 'no' })])).toEqual(['grenze'])
    expect(ids([rule({ field: INNER, op: 'unset' })])).toEqual(['nie', 'neu'])
  })
  it('Auswahl, Zahl und Text', () => {
    expect(ids([rule({ field: MOOD, op: 'anyOf', options: ['o1', 'o2'] })])).toEqual(['alt', 'grenze'])
    expect(ids([rule({ field: MOOD, op: 'anyOf', options: ['o2'], includeUnset: true })])).toEqual(['nie', 'grenze', 'neu'])
    expect(ids([rule({ field: COUNT, op: 'between', from: '-2', to: '2' })])).toEqual(['alt', 'neu'])
    expect(ids([rule({ field: COUNT, op: 'between', from: '2,5' })])).toEqual(['grenze'])
    expect(ids([rule({ field: NOTE, op: 'contains', text: 'kratzer' })])).toEqual(['alt'])
  })
  it('mehrere Regeln gelten zusammen', () => {
    expect(ids([rule({ field: WASH, op: 'olderThan', months: 6 }), rule({ field: INNER, op: 'unset' })], '2027-01-01')).toEqual(['nie'])
  })
})

describe('fehlendes Feld', () => {
  it('zeigt nie die ganze Sammlung, sondern keine Treffer mit Hinweis', () => {
    // Gerade „nicht angegeben“ träfe bei einem fehlenden Feld jede Platte.
    for (const r of [
      rule({ field: 'weg', name: 'Gelöscht', op: 'unset' }),
      rule({ field: 'weg', name: 'Gelöscht', op: 'olderThan', months: 6 }),
      rule({ field: 'weg', name: 'Gelöscht', op: 'yes' }),
    ]) {
      const f = { ...EMPTY_FILTER, custom: [r] }
      expect(missingCustomRules(f).map((x) => x.name)).toEqual(['Gelöscht'])
      expect(applyVaultFilter(items, f)).toEqual([])
      expect(countDrawerFilters(f)).toBe(1)
    }
  })
  it('gelöschte Option oder geänderter Typ gilt als fehlend', () => {
    expect(missingCustomRules({ custom: [rule({ field: MOOD, op: 'anyOf', options: ['o9'] })] })).toHaveLength(1)
    expect(missingCustomRules({ custom: [rule({ field: NOTE, op: 'yes' })] })).toHaveLength(1)
    expect(missingCustomRules({ custom: [rule({ field: NOTE, op: 'contains', text: 'a' })] })).toHaveLength(0)
  })
  it('alte Smart-Playlist ohne eigene Felder filtert wie bisher', () => {
    const { custom: _c, ...old } = EMPTY_FILTER
    void _c
    expect(applyVaultFilter(items, { ...old } as typeof EMPTY_FILTER)).toHaveLength(4)
  })
})
