import { afterEach, describe, expect, it } from 'vitest'
import { buildCustomPatch, formatCustomValue, parseISODate, todayISO, toDraft } from '../src/customFields'
import { setLocale } from '../src/i18n'
import type { CustomField } from '../src/types'

const f = (id: string, type: CustomField['type'], options: CustomField['options'] = []): CustomField => ({
  id, name: id, type, options, position: 0, value_count: 0, trash_value_count: 0,
})
const fields = [f('t', 'text'), f('n', 'number'), f('d', 'date'), f('b', 'bool'), f('s', 'select', [{ id: 'o1', label: 'Eins' }])]

afterEach(() => setLocale('de'))

describe('Eigene Felder', () => {
  it('„Heute“ ist das lokale Datum, ohne Verschiebung durch die Zeitzone', () => {
    // kurz vor Mitternacht und kurz danach (lokal): UTC läge hier oft am anderen Tag
    expect(todayISO(new Date(2026, 11, 31, 23, 59))).toBe('2026-12-31')
    expect(todayISO(new Date(2027, 0, 1, 0, 1))).toBe('2027-01-01')
    expect(todayISO(new Date(2026, 2, 29, 2, 30))).toBe('2026-03-29') // Zeitumstellung
  })
  it('liest JJJJ-MM-TT als lokales Datum und lehnt ungültige ab', () => {
    const d = parseISODate('2026-12-31')
    expect(d && [d.getFullYear(), d.getMonth(), d.getDate()]).toEqual([2026, 11, 31])
    expect(parseISODate('2026-02-30')).toBeNull()
    expect(parseISODate('31.12.2026')).toBeNull()
  })
  it('zeigt Werte je Typ, Ja/Nein mit drei Zuständen', () => {
    expect(formatCustomValue(fields[3], true)).toBe('Ja')
    expect(formatCustomValue(fields[3], false)).toBe('Nein')
    expect(formatCustomValue(fields[3], undefined)).toBe('')
    expect(formatCustomValue(fields[4], 'o1')).toBe('Eins')
    expect(formatCustomValue(fields[4], 'weg')).toBe('')
    expect(formatCustomValue(fields[1], 2.5)).toBe('2,5')
    expect(formatCustomValue(fields[2], '2026-12-31')).toBe('31.12.2026')
    setLocale('en')
    expect(formatCustomValue(fields[3], false)).toBe('No')
  })
  it('Entwurf: Zahl mit Komma auf Deutsch, Ja/Nein ohne Wert ist null', () => {
    expect(toDraft(fields[1], 2.5)).toBe('2,5')
    expect(toDraft(fields[3], undefined)).toBeNull()
    setLocale('en')
    expect(toDraft(fields[1], 2.5)).toBe('2.5')
  })
  it('schickt nur geänderte Felder, leeren mit null', () => {
    const initial = { t: 'alt', n: 2.5, b: true, s: 'o1' }
    // angefasst, aber unverändert: nicht senden (auch 2,5 gegen 2.5)
    expect(buildCustomPatch(fields, initial, { t: ' alt ', n: '2,5', b: true, s: 'o1' })).toEqual({})
    expect(buildCustomPatch(fields, initial, { t: 'neu', b: null, s: '', d: '2026-12-31' })).toEqual({ t: 'neu', b: null, s: null, d: '2026-12-31' })
    expect(buildCustomPatch(fields, initial, { b: false })).toEqual({ b: false })
    // Feld inzwischen gelöscht: trotzdem senden, der Server lehnt verständlich ab
    expect(buildCustomPatch(fields, initial, { weg: 'x' })).toEqual({ weg: 'x' })
  })
})
