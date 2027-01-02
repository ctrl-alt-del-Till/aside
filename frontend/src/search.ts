import type { CollectionItem, CustomField } from './types'

// Suche (Phase 5a). Gleiche Regeln wie backend/search.go, gemeinsame Fälle in
// testdata/search_cases.json.
//
// Normalisierung: Kleinschreibung, Akzente entfernt, Satzzeichen trennen Wörter.
// Umlaute in zwei Formen („ü“ als „ue“ und als „u“), beide gelten als genau.
// „&“, „+“, „und“ und „and“ sind dasselbe Wort. Was ohne Leerzeichen
// zusammensteht („AC/DC“, „R.E.M.“, „a-ha“), gibt es zusätzlich zusammengeschrieben,
// auch für die Präfixe artist:, title: und label: (nie über Wortgrenzen).
// Erscheinungs- und Originaljahr zählen in der freien Suche nur als ganzes Wort.
//
// Stufen je Suchwort: 1 ganzes Wort, 2 Wortanfang, 3 Teilstring, 4 tolerant.
// Ein Exemplar bekommt die schlechteste Stufe seiner Wörter. Tolerant (ein
// Vertipper ab 4 Zeichen, zwei ab 8) nur in Künstler, Titel und Label, nur für
// Wörter ohne Ziffern und nur, wenn die ganze Sammlung keinen genauen Treffer
// hat. Wörter mit Ziffern vergleichen zusätzlich ohne Leerzeichen, Punkte und
// Bindestriche innerhalb eines Felds („SHVL804“ = „SHVL 804“).

export const SEARCH_MAX_CHARS = 200
export const SEARCH_MAX_TERMS = 12

export type SearchMode = 'exact' | 'fuzzy'

const COMMON: Record<string, string> = { ß: 'ss', æ: 'ae', œ: 'oe', ł: 'l', đ: 'd', ð: 'd', þ: 'th', ı: 'i', ς: 'σ' }
const FORM_A: Record<string, string> = { ...COMMON, ä: 'ae', ö: 'oe', ü: 'ue', ø: 'oe', å: 'aa' }
const FORM_B: Record<string, string> = { ...COMMON, ø: 'o' }
const SPECIAL = /[ßæœłđðþıςäöüøå]/g
const MARKS = /\p{M}/gu
const NON_ALNUM = /[^\p{L}\p{N}]+/u
const SEPARATORS = /[\t\n\v\f\r \u0085\p{Z}]+/u
const DIGIT = /[0-9]/

function normForm(s: string, table: Record<string, string>): string {
  return s
    .normalize('NFC')
    .toLowerCase()
    .replace(SPECIAL, (c) => table[c] ?? c)
    .normalize('NFD')
    .replace(MARKS, '')
}

// Wörter eines Textstücks ohne Leerzeichen, je Form.
function chunkWords(chunk: string, table: Record<string, string>): string[] {
  if (chunk === '&' || chunk === '+') return ['and']
  return normForm(chunk, table)
    .split(NON_ALNUM)
    .filter(Boolean)
    .map((w) => (w === 'und' ? 'and' : w))
}

function chunks(s: string): string[] {
  return s.split(SEPARATORS).filter(Boolean)
}

interface FieldForms {
  joined: string[] // je Form: Wörter mit Leerzeichen
  compact: string[] // je Form: Wörter ohne Leerzeichen
  glued: string[] // je Form: was ohne Leerzeichen zusammensteht, zusammengeschrieben („ac/dc live“ → „acdc live“)
}

function fieldForms(s: string): FieldForms {
  const joined: string[] = []
  const compact: string[] = []
  const glued: string[] = []
  for (const table of [FORM_A, FORM_B]) {
    const parts = chunks(s).map((c) => chunkWords(c, table)).filter((w) => w.length > 0)
    const words = parts.flat()
    const j = words.join(' ')
    if (!joined.includes(j)) {
      joined.push(j)
      compact.push(words.join(''))
      glued.push(parts.map((w) => w.join('')).join(' '))
    }
  }
  return { joined, compact, glued }
}

export interface SearchIndex {
  tokens: Set<string>
  tokenList: string[]
  fuzzyTokens: string[]
  compacts: string[]
  artist: FieldForms
  title: FieldForms
  label: FieldForms
  cat: FieldForms
  countries: FieldForms[]
  year: number | undefined
  years: string[] // Erscheinungs- und Originaljahr, nur als ganzes Wort
}

function addField(s: string, tokens: Set<string>, compacts: Set<string>) {
  for (const field of s.split('\n')) {
    for (const table of [FORM_A, FORM_B]) {
      const all: string[] = []
      for (const c of chunks(field)) {
        const words = chunkWords(c, table)
        for (const w of words) tokens.add(w)
        if (words.length > 1) tokens.add(words.join(''))
        all.push(...words)
      }
      if (all.length > 0) compacts.add(all.join(''))
    }
  }
}

// Suchtext aus Tracklists und Identifiers, wie searchExtraParts im Server.
// Die schlanke Liste liefert ihn fertig als search_extra.
function searchExtraParts(it: CollectionItem): string[] {
  if (it.search_extra !== undefined && it.search_extra !== '') return it.search_extra.split('\n')
  const parts: string[] = (it.tracklist || []).map((t) => t.title)
  const d = it.discogs_details
  if (d) {
    for (const t of d.tracklist || []) {
      if (!t.type_ || t.type_ === 'track') parts.push(t.title)
    }
    for (const id of d.identifiers || []) {
      parts.push(id.value)
      const digits = id.value.replace(/[^0-9]/g, '')
      if (digits.length >= 6 && digits !== id.value) parts.push(digits)
    }
  }
  return parts
}

function customTexts(it: CollectionItem, fields: CustomField[]): string[] {
  const vals = it.custom_values
  if (!vals) return []
  const out: string[] = []
  for (const f of fields) {
    const v = vals[f.id]
    if (typeof v !== 'string') continue
    if (f.type === 'text') out.push(v)
    else if (f.type === 'select') {
      const o = f.options.find((x) => x.id === v)
      if (o) out.push(o.label)
    }
  }
  return out
}

export function buildSearchIndex(it: CollectionItem, fields: CustomField[]): SearchIndex {
  const tokens = new Set<string>()
  const compacts = new Set<string>()
  const fuzzy = new Set<string>()
  for (const s of [it.artist, it.title, it.label]) {
    if (!s) continue
    addField(s, tokens, compacts)
    addField(s, fuzzy, new Set())
  }
  const d = it.discogs_details
  const rest: Array<string | undefined> = [
    it.catalog_number,
    it.matrix_runout,
    it.barcode,
    it.format_details,
    it.signed_by,
    it.shelf_location,
    it.notes,
    ...(it.folders || []),
    ...(it.genres || []),
    ...(it.styles || []),
    ...searchExtraParts(it),
    it.country,
    d?.country,
    ...(d?.formats || []).flatMap((f) => [f.name, f.text, ...(f.descriptions || [])]),
    ...(d?.labels || []).flatMap((l) => [l.name, l.catno]),
    ...customTexts(it, fields),
  ]
  for (const s of rest) if (s) addField(s, tokens, compacts)
  return {
    tokens,
    tokenList: Array.from(tokens),
    fuzzyTokens: Array.from(fuzzy),
    compacts: Array.from(compacts),
    artist: fieldForms(it.artist || ''),
    title: fieldForms(it.title || ''),
    label: fieldForms(it.label || ''),
    cat: fieldForms(it.catalog_number || ''),
    countries: [it.country, d?.country].filter((x): x is string => Boolean(x)).map(fieldForms),
    year: it.release_year,
    years: [it.release_year, it.original_year].filter((y): y is number => typeof y === 'number' && y > 0).map(String),
  }
}

// ---- Suchanfrage ----

const PREFIXES: Array<[string, string]> = [
  ['artist:', 'artist'],
  ['label:', 'label'],
  ['title:', 'title'],
  ['catno:', 'cat'],
  ['cat:', 'cat'],
  ['year:', 'year'],
  ['country:', 'country'],
]

function matchPrefix(p: string): { field: string; value: string } | null {
  const lower = p.toLowerCase()
  for (const [prefix, field] of PREFIXES) {
    if (lower.startsWith(prefix)) return { field, value: p.slice(prefix.length).trim() }
  }
  return null
}

interface SearchWord {
  forms: string[]
  digit: boolean
}

interface PrefixTerm {
  field: string
  value: string
  joined: string[]
  compact: string[]
  glued: string[]
  digit: boolean
}

export interface ParsedSearch {
  words: SearchWord[]
  prefixes: PrefixTerm[]
  empty: boolean
}

// Zerlegt wie bisher: Teile mit „;“; ein Teil mit Präfix und Leerzeichen danach
// („artist: The Beatles“) gilt als Ganzes für das Feld; sonst Wörter, ein Wort
// mit Präfix („year:1977“) gilt für das Feld. Höchstens 200 Zeichen und
// 12 Teile, der Rest wird ignoriert.
export function parseSearch(rawQ: string): ParsedSearch {
  const q = Array.from(rawQ).slice(0, SEARCH_MAX_CHARS).join('')
  const raw: Array<{ field: string; value: string }> = []
  for (const part of q.split(';')) {
    const p = part.trim()
    if (!p) continue
    const pre = matchPrefix(p)
    if (pre && /^[^:]*:[\t ]/.test(p)) {
      if (pre.value) raw.push(pre)
      continue
    }
    for (const word of chunks(p)) {
      const wp = matchPrefix(word)
      if (wp) {
        if (wp.value) raw.push(wp)
        continue
      }
      raw.push({ field: '', value: word })
    }
  }
  const words: SearchWord[] = []
  const prefixes: PrefixTerm[] = []
  for (const term of raw.slice(0, SEARCH_MAX_TERMS)) {
    if (term.field === '') {
      const forms: string[] = []
      for (const table of [FORM_A, FORM_B]) {
        const w = chunkWords(term.value, table).join('')
        if (w && !forms.includes(w)) forms.push(w)
      }
      if (forms.length > 0) words.push({ forms, digit: DIGIT.test(forms[0]) })
      continue
    }
    const ff = fieldForms(term.value)
    if (term.field !== 'year' && ff.joined.every((j) => j === '')) continue
    prefixes.push({
      field: term.field,
      value: term.value,
      joined: ff.joined,
      compact: ff.compact,
      glued: ff.glued,
      digit: DIGIT.test(ff.compact[0] || ''),
    })
  }
  // „the“/„die“ nur ignorieren, wenn noch ein anderes Wort bleibt („The The“).
  const isArticle = (w: SearchWord) => w.forms[0] === 'the' || w.forms[0] === 'die'
  const kept = words.some((w) => !isArticle(w)) ? words.filter((w) => !isArticle(w)) : words
  return { words: kept, prefixes, empty: kept.length === 0 && prefixes.length === 0 }
}

// ---- Vergleich ----

// glued: zusammengeschriebene Form vergleichen (nur artist, title, label).
function fieldMatches(f: FieldForms, p: PrefixTerm, glued = false): boolean {
  for (let i = 0; i < f.joined.length; i++) {
    for (let k = 0; k < p.joined.length; k++) {
      if (f.joined[i].includes(p.joined[k])) return true
      if (glued && f.glued[i].includes(p.glued[k])) return true
      if (p.digit && f.compact[i].includes(p.compact[k])) return true
    }
  }
  return false
}

function prefixOk(idx: SearchIndex, p: PrefixTerm): boolean {
  switch (p.field) {
    case 'artist':
      return fieldMatches(idx.artist, p, true)
    case 'title':
      return fieldMatches(idx.title, p, true)
    case 'label':
      return fieldMatches(idx.label, p, true)
    case 'cat':
      return fieldMatches(idx.cat, p)
    case 'country':
      return idx.countries.some((c) => fieldMatches(c, p))
    case 'year': {
      if (!/^[0-9]+$/.test(p.value)) return false
      return idx.year === Number(p.value)
    }
  }
  return false
}

// Stufe 1 bis 3 oder 0 (kein genauer Treffer).
function wordStage(idx: SearchIndex, w: SearchWord): number {
  let best = 0
  for (const f of w.forms) {
    if (idx.tokens.has(f)) return 1
    if (w.digit && idx.compacts.includes(f)) return 1
    if (idx.years.includes(f)) return 1
  }
  for (const f of w.forms) {
    for (const t of idx.tokenList) {
      if (t.startsWith(f)) return 2
      if (best === 0 && t.includes(f)) best = 3
    }
    if (w.digit && best === 0 && idx.compacts.some((c) => c.includes(f))) best = 3
  }
  return best
}

// Damerau-Levenshtein (benachbarte Vertauschung), Abbruch über max.
export function editDistance(a: string, b: string, max: number): number {
  const s = Array.from(a)
  const t = Array.from(b)
  if (Math.abs(s.length - t.length) > max) return max + 1
  let prev2: number[] = []
  let prev: number[] = Array.from({ length: t.length + 1 }, (_, j) => j)
  for (let i = 1; i <= s.length; i++) {
    const cur: number[] = [i]
    let rowMin = i
    for (let j = 1; j <= t.length; j++) {
      const cost = s[i - 1] === t[j - 1] ? 0 : 1
      let v = Math.min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + cost)
      if (i > 1 && j > 1 && s[i - 1] === t[j - 2] && s[i - 2] === t[j - 1]) v = Math.min(v, prev2[j - 2] + 1)
      cur.push(v)
      if (v < rowMin) rowMin = v
    }
    if (rowMin > max) return max + 1
    prev2 = prev
    prev = cur
  }
  return prev[t.length]
}

function fuzzyEligible(w: SearchWord): boolean {
  return !w.digit && w.forms.some((f) => Array.from(f).length >= 4)
}

function wordFuzzy(idx: SearchIndex, w: SearchWord): boolean {
  if (w.digit) return false
  for (const f of w.forms) {
    const n = Array.from(f).length
    if (n < 4) continue
    const max = n >= 8 ? 2 : 1
    for (const t of idx.fuzzyTokens) {
      if (editDistance(f, t, max) <= max) return true
    }
  }
  return false
}

// Stufe eines Exemplars: 0 kein Treffer, 1 bis 3 genau, 4 tolerant.
function itemStage(idx: SearchIndex, q: ParsedSearch, tolerant: boolean): number {
  for (const p of q.prefixes) if (!prefixOk(idx, p)) return 0
  let worst = 1
  for (const w of q.words) {
    let s = wordStage(idx, w)
    if (s === 0 && tolerant && wordFuzzy(idx, w)) s = 4
    if (s === 0) return 0
    if (s > worst) worst = s
  }
  return worst
}

// ---- Index je Exemplar, zwischengespeichert ----

let indexFields: CustomField[] = []
let indexVersion = 0
const indexCache = new WeakMap<CollectionItem, { v: number; idx: SearchIndex }>()

export function setSearchCustomFields(fields: CustomField[]) {
  indexFields = fields
  indexVersion++
}

export function searchIndexOf(it: CollectionItem): SearchIndex {
  const c = indexCache.get(it)
  if (c && c.v === indexVersion) return c.idx
  const idx = buildSearchIndex(it, indexFields)
  indexCache.set(it, { v: indexVersion, idx })
  return idx
}

let lastQ: string | null = null
let lastParsed: ParsedSearch | null = null
function parsedOf(q: string): ParsedSearch {
  if (q !== lastQ || !lastParsed) {
    lastParsed = parseSearch(q)
    lastQ = q
  }
  return lastParsed
}

// Nur genaue Treffer (Stufe 1 bis 3). Für Smart-Playlists, Filter und
// Mehrfachbearbeitung: dort nie tolerant.
export function matchesExact(it: CollectionItem, q: string): boolean {
  const p = parsedOf(q)
  if (p.empty) return true
  return itemStage(searchIndexOf(it), p, false) > 0
}

export interface SearchResult {
  mode: SearchMode
  hits: Array<{ item: CollectionItem; stage: number }>
}

// Suche über die ganze Sammlung: genaue Treffer nach Stufe sortiert (bei
// gleicher Stufe bleibt die Reihenfolge der Eingabe). Gibt es keinen genauen
// Treffer, tolerante Treffer (mode „fuzzy“).
export function searchCollection(items: CollectionItem[], q: string): SearchResult {
  const p = parsedOf(q)
  if (p.empty) return { mode: 'exact', hits: items.map((item) => ({ item, stage: 0 })) }
  const run = (tolerant: boolean) => {
    const hits: Array<{ item: CollectionItem; stage: number }> = []
    for (const item of items) {
      const stage = itemStage(searchIndexOf(item), p, tolerant)
      if (stage > 0) hits.push({ item, stage })
    }
    return hits.map((h, i) => ({ h, i })).sort((a, b) => a.h.stage - b.h.stage || a.i - b.i).map((x) => x.h)
  }
  const exact = run(false)
  if (exact.length > 0 || !p.words.some(fuzzyEligible)) return { mode: 'exact', hits: exact }
  const fuzzy = run(true)
  return { mode: fuzzy.length > 0 ? 'fuzzy' : 'exact', hits: fuzzy }
}
