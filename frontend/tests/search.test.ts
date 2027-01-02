// Gemeinsame Suchfälle mit dem Server (backend: TestSearchSharedCases).
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { applyVaultFilter, EMPTY_FILTER, matchesTextQuery, setFilterCustomFields } from '../src/filters'
import { searchCollection } from '../src/search'
import type { CollectionItem, CustomField } from '../src/types'

interface CaseFile {
  items: Array<{
    id: string
    artist: string
    title: string
    label: string
    catalog_number: string
    country: string
    notes: string
    shelf_location: string
    genres: string[]
    tracklist: string[]
    release_year?: number
    original_year?: number
    custom_values: Record<string, string | number>
  }>
  custom_fields: Array<CustomField & { deleted?: boolean }>
  cases: Array<{ q: string; expect: string[]; why: string; mode?: 'exact' | 'fuzzy'; groups?: string[][] }>
}

const data: CaseFile = JSON.parse(readFileSync(new URL('../../testdata/search_cases.json', import.meta.url), 'utf8'))

// Wie im Server: nur aktive Felder zählen.
setFilterCustomFields(data.custom_fields.filter((f) => !f.deleted))

const items = data.items.map(
  (x) =>
    ({
      ...x,
      tracklist: x.tracklist.map((t, i) => ({ position: `A${i + 1}`, title: t, duration: '3:00' })),
      styles: [],
      folders: [],
    }) as unknown as CollectionItem,
)

describe('Suche wie im Server', () => {
  for (const c of data.cases) {
    it(`${JSON.stringify(c.q)}: ${c.why}`, () => {
      const res = searchCollection(items, c.q)
      const got = res.hits.map((h) => h.item.id)
      expect([...got].sort()).toEqual([...c.expect].sort())
      expect(res.mode).toBe(c.mode || 'exact')
      if (c.groups) {
        let pos = 0
        for (const g of c.groups) {
          expect([...got.slice(pos, pos + g.length)].sort()).toEqual([...g].sort())
          pos += g.length
        }
      }
    })
  }
})

// Smart-Playlists, Filter und Mehrfachbearbeitung nutzen matchesTextQuery und
// applyVaultFilter: dort nie tolerant.
describe('Filter und Smart-Playlists suchen nie tolerant', () => {
  for (const c of data.cases) {
    it(`${JSON.stringify(c.q)}`, () => {
      const exact = items.filter((it) => matchesTextQuery(it, c.q)).map((it) => it.id).sort()
      const viaFilter = applyVaultFilter(items, { ...EMPTY_FILTER, q: c.q }).map((it) => it.id).sort()
      expect(viaFilter).toEqual(exact)
      if (c.mode === 'fuzzy') expect(exact).toEqual([])
      else expect(exact).toEqual([...c.expect].sort())
    })
  }
})
