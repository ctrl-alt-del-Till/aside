import { describe, expect, it } from 'vitest'
import { de } from '../src/i18n/de'
import { en } from '../src/i18n/en'
import { setLocale, t, tm, tp } from '../src/i18n'

const placeholders = (s: string) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort()

describe('Wörterbücher', () => {
  it('haben dieselben Schlüssel', () => {
    expect(Object.keys(en).sort()).toEqual(Object.keys(de).sort())
  })

  it('haben dieselben Platzhalter', () => {
    const wrong = Object.keys(de).filter(
      (k) => placeholders(de[k as keyof typeof de]).join() !== placeholders(en[k as keyof typeof en]).join(),
    )
    expect(wrong).toEqual([])
  })

  it('haben keine leeren Texte', () => {
    const empty = Object.keys(de).filter((k) => !de[k as keyof typeof de].trim() || !en[k as keyof typeof en].trim())
    expect(empty).toEqual([])
  })

  it('haben zu jeder Mehrzahl beide Formen', () => {
    const keys = Object.keys(de)
    const bad = keys
      .filter((k) => k.endsWith('_one') || k.endsWith('_other'))
      .map((k) => k.replace(/_(one|other)$/, ''))
      .filter((b) => !keys.includes(`${b}_one`) || !keys.includes(`${b}_other`))
    expect(bad).toEqual([])
    for (const k of keys.filter((x) => x.endsWith('_one') || x.endsWith('_other'))) {
      expect(placeholders(de[k as keyof typeof de])).toContain('n')
    }
  })
})

describe('Übersetzen', () => {
  it('wechselt die Sprache ohne Neuladen', () => {
    setLocale('de')
    expect(t('common.save')).toBe('Speichern')
    setLocale('en')
    expect(t('common.save')).toBe('Save')
  })

  it('wählt die Mehrzahl', () => {
    setLocale('de')
    expect(tp('collection.items', 1)).toBe('1 Exemplar')
    expect(tp('collection.items', 2)).toBe('2 Exemplare')
    expect(tp('collection.items', 1234)).toBe('1.234 Exemplare')
    setLocale('en')
    expect(tp('collection.items', 1)).toBe('1 copy')
    expect(tp('collection.items', 1234)).toBe('1,234 copies')
  })

  it('übersetzt Servertexte anhand des Codes, alte Texte unverändert', () => {
    setLocale('en')
    expect(tm({ code: 'sync_busy', text: 'Es läuft bereits ein Abgleich' })).toBe(t('srv.sync_busy'))
    expect(tm({ code: 'gibt_es_nicht', text: 'Alter Text' })).toBe('Alter Text')
    expect(tm('Gespeicherter alter Text')).toBe('Gespeicherter alter Text')
    expect(tm({ code: 'sync_load_failed', params: { detail: { code: 'sync_busy' } }, text: 'x' })).toContain(t('srv.sync_busy'))
  })
})

describe('Fehler ohne Ursache', () => {
  it('lässt den Platzhalter samt Doppelpunkt weg', () => {
    setLocale('de')
    expect(tm({ code: 'record_save_failed', text: 'x' })).toBe('Exemplar konnte nicht gespeichert werden')
    expect(tm({ code: 'restore_invalid', text: 'x', params: { detail: { code: 'backup_table_missing', text: 'y', params: { table: 'playlists' } } } })).toContain('Die Sicherung ist ungültig: ')
    setLocale('en')
    expect(tm({ code: 'record_save_failed', text: 'x' })).not.toContain('{detail}')
  })
})
