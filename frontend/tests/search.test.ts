// Gemeinsame Suchfälle mit dem Server (backend: TestSearchSharedCases).
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { matchesTextQuery, setFilterCustomFields } from '../src/filters'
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
    release_year: number
    custom_values: Record<string, string | number>
  }>
  custom_fields: Array<CustomField & { deleted?: boolean }>
  cases: Array<{ q: string; expect: string[]; why: string }>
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
      const got = items.filter((it) => matchesTextQuery(it, c.q)).map((it) => it.id).sort()
      expect(got).toEqual([...c.expect].sort())
    })
  }
})
