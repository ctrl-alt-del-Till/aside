// Suche im Browser mit 1000 und 5000 Exemplaren. Nur grobe Grenze, damit CI
// nicht zufällig scheitert; die gemessenen Zeiten stehen in der Ausgabe.
import { describe, expect, it } from 'vitest'
import { searchCollection } from '../src/search'
import { matchesTextQuery } from '../src/filters'
import type { CollectionItem } from '../src/types'

function makeItems(n: number): CollectionItem[] {
  return Array.from({ length: n }, (_, g) => ({
    id: `i${g}`,
    artist: `Künstler ${g}`,
    title: `Album Nummer ${g}`,
    label: `Label ${g % 50}`,
    catalog_number: `CAT-${g}`,
    notes: `Notiz zur Pressung ${g}`,
    genres: ['Rock', 'Jazz'],
    styles: [],
    folders: [],
    tracklist: Array.from({ length: 12 }, (_, k) => ({ position: `A${k + 1}`, title: `Lied ${k + 1} von ${g}`, duration: '3:00' })),
  }) as unknown as CollectionItem)
}

describe('Suche: Laufzeit', () => {
  for (const n of [1000, 5000]) {
    it(`${n} Exemplare`, () => {
      const items = makeItems(n)
      for (const q of ['album 4711', 'lied', 'kunstler 12', 'albun nummer']) {
        let t0 = performance.now()
        const first = searchCollection(items, q)
        const cold = performance.now() - t0
        t0 = performance.now()
        const again = searchCollection(items, q)
        const warm = performance.now() - t0
        t0 = performance.now()
        const viaFilter = items.filter((it) => matchesTextQuery(it, q)).length
        const filterMs = performance.now() - t0
        console.log(`${n} Exemplare, ${JSON.stringify(q)}: ${first.hits.length} Treffer (${first.mode}), kalt ${cold.toFixed(0)} ms, danach ${warm.toFixed(0)} ms, Filter ${filterMs.toFixed(0)} ms`)
        expect(again.hits.length).toBe(first.hits.length)
        if (first.mode === 'exact') expect(viaFilter).toBe(first.hits.length)
        expect(cold).toBeLessThan(20000)
      }
    })
  }
})
