import { type CollectionItem, type CustomField } from './types'
import { effectiveCountry } from './versions'
import { matchesExact, setSearchCustomFields } from './search'
import { monthsBeforeISO, todayISO } from './customDates'

// Filter auf ein eigenes Feld. name ist der Feldname beim Anlegen des Filters:
// Fehlt das Feld später, nennt der Hinweis ihn.
//   unset     nicht angegeben (jeder Typ)
//   contains  Text enthält text
//   anyOf     Auswahl: eine der options, mit includeUnset auch „nicht angegeben“
//   yes / no  Ja/Nein
//   olderThan Datum vor mehr als months Monaten, mit includeUnset (Standard an)
//             auch Platten ohne Datum
//   between   Datum oder Zahl von from bis to (beide einschließlich, je optional)
export type CustomFilterOp = 'unset' | 'contains' | 'anyOf' | 'yes' | 'no' | 'olderThan' | 'between'

export interface CustomFilterRule {
  field: string
  name: string
  op: CustomFilterOp
  text?: string
  options?: string[]
  months?: number
  includeUnset?: boolean
  from?: string
  to?: string
}

// Aktive eigene Felder für Suche und Filter. customFields.ts setzt sie, sobald
// die Liste geladen ist oder sich ändert.
let filterFields: CustomField[] = []
let filterFieldsLoaded = false

export function setFilterCustomFields(fields: CustomField[]) {
  filterFields = fields
  filterFieldsLoaded = true
  setSearchCustomFields(fields)
}

export interface VaultFilter {
  q: string
  media: string // 'all' | 'vinyl' | 'cd' | 'cassette' | 'other'
  vinylFormat: string // 'all' | 'lp' | '12' | '10' | '7' | 'ep' | 'single' | 'boxset' | '45rpm'
  artist: string // 'all' or exact artist name
  genre: string // 'all' or genre/style
  label: string // 'all' or label
  country: string // 'all' or country
  decade: string // 'all' or '1970s', '1980s', etc.
  minGrade: string // 'all' | 'M' | 'NM' | 'VG+' | 'VG'
  location: string // 'all' | '__unassigned__' | normalized path
  circles: string[]
  circleMatchMode: 'any' | 'all'
  signedOnly: boolean
  neverSpunOnly: boolean
  duplicatesOnly: boolean
  custom?: CustomFilterRule[]
}

export const EMPTY_FILTER: VaultFilter = {
  q: '',
  media: 'all',
  vinylFormat: 'all',
  artist: 'all',
  genre: 'all',
  label: 'all',
  country: 'all',
  decade: 'all',
  minGrade: 'all',
  location: 'all',
  circles: [],
  circleMatchMode: 'any',
  signedOnly: false,
  neverSpunOnly: false,
  duplicatesOnly: false,
  custom: [],
}

const GRADE_RANK: Record<string, number> = {
  M: 8,
  NM: 7,
  'VG+': 6,
  VG: 5,
  'G+': 4,
  G: 3,
  F: 2,
  P: 1,
}

export function normalizeLoc(raw?: string): string {
  return (raw || '')
    .split(/\s*[/>]\s*/)
    .map((s) => s.trim())
    .filter(Boolean)
    .join(' / ')
}

export function itemEffectiveYear(it: CollectionItem): number | undefined {
  return it.original_year && it.original_year > 1940 ? it.original_year : it.release_year
}

// Freie Suche und Präfixe: search.ts. Hier nur genaue Treffer (nie tolerant),
// damit Smart-Playlists, Filter und Mehrfachbearbeitung nichts Ähnliches erfassen.
export function matchesTextQuery(it: CollectionItem, rawQ: string): boolean {
  return matchesExact(it, rawQ)
}

export function matchesVinylFormat(it: CollectionItem, fmt: string): boolean {
  if (!fmt || fmt === 'all') return true
  switch (fmt) {
    case 'lp':
      return it.release_format === 'LP'
    case '12':
      return it.vinyl_size === '12"'
    case '10':
      return it.vinyl_size === '10"'
    case '7':
      return it.vinyl_size === '7"' || (it.rpm === '45' && it.vinyl_size !== '12"')
    case 'ep':
      return it.release_format === 'EP'
    case 'single':
      return it.release_format === 'Single'
    case 'boxset':
      return it.release_format === 'Box Set'
    case '45rpm':
      return it.rpm === '45' || /\b45\s*RPM\b/i.test(it.format_details || '')
    default:
      return true
  }
}

const RULE_TYPES: Record<CustomFilterOp, string[]> = {
  unset: ['text', 'select', 'bool', 'date', 'number'],
  contains: ['text'],
  anyOf: ['select'],
  yes: ['bool'],
  no: ['bool'],
  olderThan: ['date'],
  between: ['date', 'number'],
}

// missingCustomRules: Regeln, deren Feld (oder Option) es nicht mehr gibt
// oder deren Art nicht mehr zum Typ passt. Solange die Felder noch nicht
// geladen sind, gilt keine Regel als fehlend.
export function missingCustomRules(f: Partial<VaultFilter> | null | undefined): CustomFilterRule[] {
  const rules = f?.custom || []
  if (!filterFieldsLoaded || rules.length === 0) return []
  return rules.filter((r) => {
    const fd = filterFields.find((x) => x.id === r.field)
    if (!fd || !(RULE_TYPES[r.op] || []).includes(fd.type)) return true
    if (r.op === 'anyOf') return (r.options || []).some((o) => !fd.options.some((x) => x.id === o))
    return false
  })
}

function parseRuleNumber(s: string | undefined): number | undefined {
  if (s === undefined || s.trim() === '') return undefined
  const n = Number(s.trim().replace(',', '.'))
  return Number.isFinite(n) ? n : undefined
}

export function matchesCustomRule(it: CollectionItem, r: CustomFilterRule, today: string = todayISO()): boolean {
  const v = it.custom_values?.[r.field]
  const unset = v === undefined || v === null
  switch (r.op) {
    case 'unset':
      return unset
    case 'contains':
      return typeof v === 'string' && v.toLowerCase().includes((r.text || '').trim().toLowerCase())
    case 'anyOf':
      return (r.includeUnset === true && unset) || (typeof v === 'string' && (r.options || []).includes(v))
    case 'yes':
      return v === true
    case 'no':
      return v === false
    case 'olderThan': {
      if (unset) return r.includeUnset !== false
      const cutoff = monthsBeforeISO(today, r.months ?? 6)
      return typeof v === 'string' && v < cutoff
    }
    case 'between': {
      if (unset) return false
      if (typeof v === 'number') {
        const lo = parseRuleNumber(r.from)
        const hi = parseRuleNumber(r.to)
        return (lo === undefined || v >= lo) && (hi === undefined || v <= hi)
      }
      if (typeof v === 'string') {
        return (!r.from || v >= r.from) && (!r.to || v <= r.to)
      }
      return false
    }
  }
  return false
}

export function applyVaultFilter(
  items: CollectionItem[],
  f: VaultFilter,
  opts?: { dupIds?: Set<string>; skipServerSyncedFields?: boolean }
): CollectionItem[] {
  const rules = f.custom || []
  // Fehlt ein Feld, nie stillschweigend alles zeigen: keine Treffer, die
  // Oberfläche weist auf das fehlende Feld hin.
  if (rules.length > 0 && (!filterFieldsLoaded || missingCustomRules(f).length > 0)) return []
  const today = todayISO()
  return items.filter((it) => {
    for (const r of rules) {
      if (!matchesCustomRule(it, r, today)) return false
    }
    if (!opts?.skipServerSyncedFields) {
      if (f.q && !matchesTextQuery(it, f.q)) return false
      if (f.media !== 'all' && it.media_type !== f.media) return false
      if (f.vinylFormat !== 'all' && !matchesVinylFormat(it, f.vinylFormat)) return false
      if (f.genre !== 'all') {
        const gLower = f.genre.toLowerCase()
        const hasG =
          (it.genres || []).some((g) => g.toLowerCase() === gLower) ||
          (it.styles || []).some((s) => s.toLowerCase() === gLower)
        if (!hasG) return false
      }
      if (f.signedOnly && !it.is_signed) return false
    } else {
      // Even when server handled media/q/genre/signed, 45rpm is client-side
      if (f.vinylFormat === '45rpm' && !matchesVinylFormat(it, '45rpm')) return false
    }

    if (f.artist !== 'all' && (it.artist || '').toLowerCase() !== f.artist.toLowerCase()) return false
    if (f.label !== 'all' && (it.label || '').toLowerCase() !== f.label.toLowerCase()) return false
    if (f.country !== 'all' && effectiveCountry(it).toLowerCase() !== f.country.toLowerCase()) return false

    if (f.decade !== 'all') {
      const yr = itemEffectiveYear(it)
      if (!yr || `${Math.floor(yr / 10) * 10}s` !== f.decade) return false
    }

    if (f.minGrade !== 'all') {
      const minRank = GRADE_RANK[f.minGrade] || 0
      const itemRank = GRADE_RANK[it.media_condition || ''] || 0
      if (itemRank < minRank) return false
    }

    if (f.location !== 'all') {
      const norm = normalizeLoc(it.shelf_location).toLowerCase()
      if (f.location === '__unassigned__') {
        if (norm !== '') return false
      } else {
        const target = f.location.toLowerCase()
        if (norm !== target && !norm.startsWith(target + ' / ')) return false
      }
    }

    if (f.circles.length > 0) {
      const itemCircles = it.folders || []
      const matchesOne = (c: string) =>
        c === '__unassigned__' ? itemCircles.length === 0 : itemCircles.includes(c)
      const ok =
        f.circleMatchMode === 'all' ? f.circles.every(matchesOne) : f.circles.some(matchesOne)
      if (!ok) return false
    }

    if (f.neverSpunOnly && (it.play_count || 0) > 0) return false

    if (f.duplicatesOnly && opts?.dupIds && !opts.dupIds.has(it.id)) return false

    return true
  })
}

export interface FilterFacets {
  artists: Array<{ name: string; count: number }>
  genres: string[]
  labels: Array<{ name: string; count: number }>
  countries: Array<{ name: string; count: number }>
  decades: Array<{ name: string; count: number }>
  locations: Array<{ label: string; depth: number; count: number }>
  unassignedLocationCount: number
}

export function extractFilterFacets(items: CollectionItem[]): FilterFacets {
  const artistMap = new Map<string, number>()
  const genreSet = new Set<string>()
  const labelMap = new Map<string, number>()
  const countryMap = new Map<string, number>()
  const decadeMap = new Map<string, number>()
  const locMap = new Map<string, { label: string; depth: number; count: number }>()
  let unassignedLocationCount = 0

  for (const it of items) {
    if (it.artist?.trim()) {
      artistMap.set(it.artist.trim(), (artistMap.get(it.artist.trim()) || 0) + 1)
    }
    for (const g of it.genres || []) {
      if (g.trim()) genreSet.add(g.trim())
    }
    if (it.label?.trim() && it.label.trim().toLowerCase() !== 'not on label') {
      labelMap.set(it.label.trim(), (labelMap.get(it.label.trim()) || 0) + 1)
    }
    const ctry = effectiveCountry(it).trim()
    if (ctry) {
      countryMap.set(ctry, (countryMap.get(ctry) || 0) + 1)
    }
    const yr = itemEffectiveYear(it)
    if (yr && yr > 1940) {
      const dec = `${Math.floor(yr / 10) * 10}s`
      decadeMap.set(dec, (decadeMap.get(dec) || 0) + 1)
    }

    const segs = (it.shelf_location || '')
      .split(/\s*[/>]\s*/)
      .map((s) => s.trim())
      .filter(Boolean)
    if (segs.length === 0) {
      unassignedLocationCount++
    } else {
      for (let i = 0; i < segs.length; i++) {
        const pathLabel = segs.slice(0, i + 1).join(' / ')
        const key = pathLabel.toLowerCase()
        const prev = locMap.get(key)
        if (prev) prev.count++
        else locMap.set(key, { label: pathLabel, depth: i, count: 1 })
      }
    }
  }

  return {
    artists: Array.from(artistMap.entries())
      .map(([name, count]) => ({ name, count }))
      .sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base' })),
    genres: Array.from(genreSet).sort(),
    labels: Array.from(labelMap.entries())
      .map(([name, count]) => ({ name, count }))
      .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name)),
    countries: Array.from(countryMap.entries())
      .map(([name, count]) => ({ name, count }))
      .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name)),
    decades: Array.from(decadeMap.entries())
      .map(([name, count]) => ({ name, count }))
      .sort((a, b) => a.name.localeCompare(b.name)),
    locations: Array.from(locMap.values()).sort((a, b) =>
      a.label.localeCompare(b.label, undefined, { sensitivity: 'base' })
    ),
    unassignedLocationCount,
  }
}

export function countDrawerFilters(f: VaultFilter): number {
  let n = 0
  if (f.vinylFormat !== 'all') n++
  if (f.artist !== 'all') n++
  if (f.genre !== 'all') n++
  if (f.label !== 'all') n++
  if (f.country !== 'all') n++
  if (f.decade !== 'all') n++
  if (f.minGrade !== 'all') n++
  if (f.location !== 'all') n++
  if (f.circles.length > 0) n += f.circles.length
  if (f.signedOnly) n++
  if (f.neverSpunOnly) n++
  if (f.duplicatesOnly) n++
  n += (f.custom || []).length
  return n
}

export function autoGridForCount(count: number): { cols: number; rows: number } {
  if (count <= 1) return { cols: 1, rows: 1 }
  if (count === 2) return { cols: 2, rows: 1 }
  if (count <= 4) return { cols: 2, rows: 2 }
  if (count <= 6) return { cols: 3, rows: 2 }
  if (count <= 9) return { cols: 3, rows: 3 }
  if (count <= 12) return { cols: 4, rows: 3 }
  if (count <= 16) return { cols: 4, rows: 4 }
  if (count <= 20) return { cols: 5, rows: 4 }
  if (count <= 25) return { cols: 5, rows: 5 }
  if (count <= 30) return { cols: 6, rows: 5 }
  if (count <= 36) return { cols: 6, rows: 6 }
  return { cols: 8, rows: 5 }
}
