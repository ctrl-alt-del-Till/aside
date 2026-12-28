import type { CollectionItem } from './types'

// Versionen und gleiche Alben (Phase 2b). Release-Details nur, wenn der
// Server sie mitliefert (jünger als sechs Stunden).

const linked = (it: CollectionItem) => it.discogs_instance_id != null

export function effectiveCountry(it: CollectionItem): string {
  if (linked(it) && it.discogs_details?.country) return it.discogs_details.country
  return it.discogs_details?.country || it.country || ''
}

// „Ausführung“: Freitext der Discogs-Formate, unverändert, ohne Deutung.
export function editionText(it: CollectionItem): string {
  return (it.discogs_details?.formats || [])
    .map((f) => (f.text || '').trim())
    .filter(Boolean)
    .join('; ')
}

export function versionParts(it: CollectionItem): string[] {
  return [editionText(it), effectiveCountry(it), it.release_year ? String(it.release_year) : '', it.catalog_number || ''].filter(Boolean)
}

export function versionLabel(it: CollectionItem): string {
  return versionParts(it).join(' · ')
}

// Gleiches Album: Master-ID, ohne Master-ID die Release-ID, sonst einzeln.
export function albumKey(it: CollectionItem): string {
  if (it.discogs_master_id && it.discogs_master_id > 0) return `m:${it.discogs_master_id}`
  if (it.discogs_release_id && it.discogs_release_id > 0) return `r:${it.discogs_release_id}`
  return `i:${it.id}`
}

export function groupByAlbum(items: CollectionItem[]): CollectionItem[][] {
  const groups: CollectionItem[][] = []
  const idx = new Map<string, number>()
  for (const it of items) {
    const k = albumKey(it)
    const i = idx.get(k)
    if (i === undefined) {
      idx.set(k, groups.length)
      groups.push([it])
    } else {
      groups[i].push(it)
    }
  }
  return groups
}

export function versionCount(group: CollectionItem[]): number {
  return new Set(group.map((g) => (g.discogs_release_id && g.discogs_release_id > 0 ? `r:${g.discogs_release_id}` : `i:${g.id}`))).size
}

export function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`
}

export function groupSummary(group: CollectionItem[]): string {
  const v = versionCount(group)
  return `${plural(group.length, 'Exemplar', 'Exemplare')}, ${plural(v, 'Version', 'Versionen')}`
}

export function discogsStatusLabel(it: CollectionItem): string {
  if (linked(it)) return 'bei Discogs'
  if (it.discogs_keep_local) return 'nur lokal'
  if (it.discogs_pending_since) return 'wartet auf Discogs'
  if (it.discogs_local_only_since) return 'nicht bei Discogs'
  return ''
}

// Alle Standorte, gleiche zusammengezählt: „Regal links, 2x ohne Standort“
export function locationsText(items: CollectionItem[]): string {
  const counts = new Map<string, number>()
  for (const i of items) {
    const loc = i.shelf_location?.trim() || 'ohne Standort'
    counts.set(loc, (counts.get(loc) || 0) + 1)
  }
  return Array.from(counts.entries())
    .map(([loc, n]) => (n > 1 ? `${n}x ${loc}` : loc))
    .join(', ')
}
