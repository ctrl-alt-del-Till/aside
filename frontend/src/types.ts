import { intlLocale, t, tp, type ServerMsg } from './i18n'
export type MediaType = 'vinyl' | 'cd' | 'cassette' | 'other'
export type Currency = 'GBP' | 'USD' | 'EUR'

export interface User {
  id: string
  email: string
  email_verified: boolean
  username: string
  currency: Currency
  locale: '' | 'de' | 'en'
  is_admin: boolean
  discogs_username: string
  discogs_connected: boolean
  has_personal_token: boolean
  discogs_connected_at?: string
  custom_folders: string[]
  custom_locations?: string[]
  default_folder: string
  created_at: string
}

export interface Track {
  position: string
  title: string
  duration: string
  section?: string
}

export interface ItemPhoto {
  id: string
  item_id: string
  url: string
  caption: string
  is_signature: boolean
  created_at: string
}

export interface UserPhoto extends ItemPhoto {
  artist: string
  title: string
  release_year?: number
  media_type: MediaType
}

export interface WantlistItem {
  id: string
  user_id: string
  media_type: MediaType
  artist: string
  title: string
  release_year?: number
  original_year?: number
  label: string
  catalog_number: string
  country: string
  format_details: string
  cover_url: string
  thumb_url: string
  discogs_release_id?: number
  discogs_master_id?: number
  discogs_url: string
  target_price?: number
  estimated_value?: number
  value_currency: Currency
  priority: 'high' | 'normal' | 'low'
  folders: string[]
  notes: string
  created_at: string
  updated_at: string
  discogs_notes?: string
  discogs_rating?: number
  discogs_date_added?: string
  discogs_synced_at?: string
  discogs_details?: ReleaseDetails
  discogs_details_stale?: boolean
}

export interface ReleaseDetails {
  release_id: number
  country: string
  year?: number
  formats: Array<{ name: string; qty: string; descriptions: string[] | null; text: string }>
  tracklist: Array<{ position: string; type_: string; title: string; duration: string }>
  labels: Array<{ name: string; catno: string }>
  identifiers: Array<{ type: string; value: string; description: string }>
  fetched_at: string
}

export interface DetailStatus {
  total: number
  fresh: number
  missing: number
  failing: number
  paused: boolean
  last_error: ServerMsg | null
  last_error_at?: string | null
  last_fetch_at?: string | null
}

export interface AdminUser {
  id: string
  email: string
  username: string
  currency: Currency
  is_admin: boolean
  discogs_username: string
  discogs_connected: boolean
  item_count: number
  photo_count: number
  created_at: string
  updated_at: string
}

export interface AdminOverview {
  summary: {
    total_users: number
    total_items: number
    total_photos: number
    discogs_connected: number
  }
  users: AdminUser[]
}

export interface CollectionItem {
  id: string
  user_id: string
  media_type: MediaType
  artist: string
  artist_sort?: string
  title: string
  release_year?: number
  original_year?: number
  label: string
  catalog_number: string
  matrix_runout: string
  runouts?: string[]
  barcode: string
  country: string
  disc_count: number
  vinyl_size: string
  release_format: string
  rpm: string
  format_details: string
  genres: string[]
  styles: string[]
  tracklist: Track[]
  cover_url: string
  thumb_url: string
  discogs_release_id?: number
  discogs_master_id?: number
  discogs_url: string
  media_condition: string
  sleeve_condition: string
  purchase_price?: number
  purchase_currency: Currency
  purchase_date?: string
  purchase_source: string
  estimated_value?: number
  value_low?: number
  value_median?: number
  value_high?: number
  value_currency: Currency
  value_source: string
  value_updated_at?: string
  is_signed: boolean
  signed_by: string
  lock_value: boolean
  folders: string[]
  play_count: number
  last_played_at?: string
  last_played_side?: string
  disc_plays?: Record<string, number>
  discogs_listing_id?: number
  discogs_listing_status?: string
  discogs_listing_price?: number
  discogs_listing_url?: string
  discogs_listing_allow_offers?: boolean
  community_have?: number
  community_want?: number
  shelf_location?: string
  notes: string
  // Discogs-Abgleich: nur lesbar
  discogs_instance_id?: number
  discogs_folder_id?: number
  discogs_rating?: number
  discogs_date_added?: string
  discogs_fields?: Record<string, string>
  discogs_synced_at?: string
  discogs_local_only_since?: string
  discogs_pending_since?: string
  discogs_keep_local?: boolean
  // Eigene Felder (nur in aside): Feld-ID → Wert. Nur lesbar; geschrieben
  // wird über custom_values_patch.
  custom_values?: Record<string, CustomValue>
  // Release-Details von Discogs, nur wenn jünger als sechs Stunden
  discogs_details?: ReleaseDetails
  discogs_details_stale?: boolean
  // Schlanke Liste: Tracktitel und Identifiers nur als Suchtext
  search_extra?: string
  profit_loss?: number
  profit_loss_pct?: number
  created_at: string
  updated_at: string
}

export interface PublicPhoto {
  id: string
  url: string
  caption: string
  is_signature: boolean
}

export interface PortfolioStats {
  currency: Currency
  total_items: number
  valued_items: number
  priced_items: number
  total_invested: number
  total_estimated_value: number
  total_profit_loss: number
  total_profit_loss_pct: number
  by_media_type: Record<string, number>
  top_valuable: CollectionItem[]
  top_gainers: CollectionItem[]
}

export interface LookupResult {
  source: 'discogs' | 'musicbrainz'
  discogs_release_id?: number
  discogs_master_id?: number
  mbid?: string
  title: string
  artist: string
  year: string
  country: string
  label: string
  catalog_number: string
  barcode: string
  format: string
  pressing_text?: string
  media_type: MediaType
  thumb_url: string
  cover_url: string
  community_have: number
  community_want: number
}

export interface PriceSuggestion {
  condition: string
  currency: string
  value: number
}

export interface ReleaseIdentifier {
  type: string
  value: string
  description?: string
}

export interface ReleaseCompany {
  role: string
  name: string
}

export interface ReleaseDetail {
  source: string
  discogs_release_id?: number
  discogs_master_id?: number
  discogs_url: string
  artist: string
  title: string
  release_year?: number
  original_year?: number
  released?: string
  label: string
  catalog_number: string
  matrix_runout: string
  runouts?: string[]
  identifiers?: ReleaseIdentifier[]
  companies?: ReleaseCompany[]
  notes?: string
  barcode: string
  country: string
  media_type: MediaType
  disc_count: number
  vinyl_size: string
  release_format: string
  rpm: string
  format_details: string
  genres: string[]
  styles: string[]
  tracklist: Track[]
  cover_url: string
  thumb_url: string
  images?: string[]
  community_have?: number
  community_want?: number
  price_suggestions?: Record<string, PriceSuggestion>
  lowest_price?: number
  num_for_sale: number
  currency: string
}

export const CONDITIONS = ['M', 'NM', 'VG+', 'VG', 'G+', 'G', 'F', 'P'] as const

export const CONDITION_LABELS: Record<string, string> = {
  M: 'Mint (M)',
  NM: 'Near Mint (NM)',
  'VG+': 'Very Good Plus (VG+)',
  VG: 'Very Good (VG)',
  'G+': 'Good Plus (G+)',
  G: 'Good (G)',
  F: 'Fair (F)',
  P: 'Poor (P)',
}

export function currencySymbol(c?: string): string {
  switch ((c || 'GBP').toUpperCase()) {
    case 'USD':
      return '$'
    case 'EUR':
      return '€'
    default:
      return '£'
  }
}

// Betrag in der eigenen Währung (Einstellung), Zahlenformat nach Sprache.
export function formatMoney(val?: number | null, cur?: string): string {
  if (val === undefined || val === null || Number.isNaN(val)) return '—'
  const currency = ['USD', 'EUR', 'GBP'].includes((cur || '').toUpperCase()) ? (cur as string).toUpperCase() : 'GBP'
  return new Intl.NumberFormat(intlLocale(), { style: 'currency', currency }).format(val)
}

export function formatBadge(
  item: Pick<CollectionItem, 'media_type' | 'disc_count' | 'vinyl_size' | 'release_format' | 'rpm' | 'format_details'>
): string {
  const count = item.disc_count && item.disc_count > 1 ? `${item.disc_count}x` : ''
  if (item.media_type !== 'vinyl') {
    const label = item.media_type === 'cassette' ? t('fmt.tape') : item.media_type === 'other' ? t('mediaOne.other') : item.media_type.toUpperCase()
    if (item.release_format === 'Box Set') {
      return count ? `${count}${label} Box` : t('fmt.boxset')
    }
    return `${count}${label}`
  }
  if (item.release_format === 'Box Set') return count ? `${count}LP Box` : t('fmt.boxset')
  if (item.vinyl_size === '7"') return `${count}7"`
  if (item.vinyl_size === '10"') return item.release_format === 'EP' ? `${count}10" EP` : `${count}10"`
  if (item.release_format === 'LP') return `${count}LP`
  if (item.release_format === 'EP') return item.vinyl_size ? `${count}${item.vinyl_size} EP` : `${count}EP`
  if (item.release_format === 'Single') {
    if (item.vinyl_size) return `${count}${item.vinyl_size} ${t('fmt.single')}`
    return `${count}${t('fmt.single')}`
  }
  if (item.vinyl_size === '12"') return `${count}12"`
  return `${count}Vinyl`
}

export function variantLabel(
  item: Pick<CollectionItem, 'format_details' | 'catalog_number' | 'country' | 'media_condition' | 'sleeve_condition'>
): string {
  const parts: string[] = []
  const cond =
    item.media_condition && item.sleeve_condition
      ? `${item.media_condition}/${item.sleeve_condition}`
      : item.media_condition || ''
  if (cond) parts.push(cond)

  const fd = item.format_details || ''
  // Extract Discogs edition/colour text (after " - ") or special keywords like Picture Disc / Mono
  const dashIdx = fd.indexOf(' - ')
  if (dashIdx !== -1) {
    const edition = fd.slice(dashIdx + 3).split(';')[0].trim()
    if (edition) parts.push(edition)
  } else if (/picture disc/i.test(fd)) {
    parts.push('Picture Disc')
  } else if (/\bmono\b/i.test(fd)) {
    parts.push('Mono')
  } else if (item.catalog_number) {
    parts.push(item.catalog_number)
  }

  return parts.join(' · ')
}

export function sectionDiscLabel(tracks: Track[], mediaType: MediaType): string {
  const discPrefixes = new Set<string>()
  const vinylSides = new Set<string>()
  let explicitMedia = ''

  for (const tr of tracks) {
    const pos = (tr.position || '').trim()
    if (!pos) continue
    const prefixMatch = pos.match(/^([A-Za-z]*\d+|BD|DVD|CD|LP)-/i)
    if (prefixMatch) {
      const p = prefixMatch[1].toUpperCase()
      discPrefixes.add(p)
      if (!explicitMedia) {
        if (p.startsWith('BD')) explicitMedia = 'Blu-ray'
        else if (p.startsWith('DVD')) explicitMedia = 'DVD'
        else if (p.startsWith('CD')) explicitMedia = 'CD'
        else if (p.startsWith('LP')) explicitMedia = 'LP'
      }
      continue
    }
    const sideMatch = pos.match(/^([A-Z])\d/i)
    if (sideMatch) {
      vinylSides.add(sideMatch[1].toUpperCase())
    }
  }

  if (discPrefixes.size > 0) {
    const n = discPrefixes.size
    const unit = explicitMedia || (mediaType === 'cd' ? 'CD' : mediaType === 'vinyl' ? 'LP' : 'disc')
    if (unit === 'disc') return tp('fmt.discs', n)
    return n > 1 ? `${n}x${unit}` : unit
  }
  if (vinylSides.size > 0) {
    const n = Math.ceil(vinylSides.size / 2)
    return n > 1 ? `${n}xLP` : 'LP'
  }
  return ''
}

export function vinylRpmInfo(
  item: Pick<CollectionItem, 'media_type' | 'rpm' | 'format_details'>
): { label: string; isHighlight: boolean } | null {
  if (item.media_type !== 'vinyl') return null
  const fd = item.format_details || ''
  const segs = fd.split(';').map((s) => s.trim()).filter(Boolean)
  const hasExplicit33 = /\b33(?:\s*1\/3|\s*⅓)?\s*RPM\b/i.test(fd)
  const hasExplicit45 = /\b45\s*RPM\b/i.test(fd)
  const hasExplicit78 = /\b78\s*RPM\b/i.test(fd)
  const hasImplied33LP = segs.some((s) => /\bLP\b/i.test(s) && !/\b45\s*RPM\b/i.test(s) && !/\b78\s*RPM\b/i.test(s))
  const rawRpm = (item.rpm || '').trim()

  const has33 = rawRpm === '33' || hasExplicit33 || (hasImplied33LP && hasExplicit45)
  const has45 = rawRpm === '45' || hasExplicit45
  const has78 = rawRpm === '78' || hasExplicit78

  if (has33 && has45) return { label: '33⅓ & 45 RPM', isHighlight: true }
  if (has45) return { label: '45 RPM', isHighlight: true }
  if (has78) return { label: '78 RPM', isHighlight: true }
  if (has33) return { label: '33⅓ RPM', isHighlight: false }
  return null
}

export interface Playlist {
  id: string
  name: string
  description: string
  kind: 'manual' | 'smart'
  item_ids: string[]
  filter?: Record<string, unknown>
  created_at: string
  updated_at: string
}

// Export & Sicherung
export type CsvSeparator = 'semicolon' | 'comma' | 'tab'

export interface BackupStatus {
  dir_writable: boolean
  dir_error: ServerMsg | null
  last_success_at?: string
  last_run_at?: string
  last_run_error: ServerMsg | null
  next_run_at?: string
  retention_days: number
  keep_min_daily: number
  keep_before: number
  schedule: ServerMsg
}

export interface BackupFileInfo {
  name: string
  kind: 'daily' | 'pre-restore'
  // Anlass: daily, abgleich, wiederherstellung, neueinlesen, verwerfen
  reason: string
  format: 'csv' | 'json'
  size: number
  created_at: string
}

export interface RestoreTablePreview {
  table: string
  label: string
  in_backup: number
  current: number
  new: number
  changed: number
  unchanged: number
  removed: number
  not_in_backup?: boolean
}

export interface RestorePreview {
  format_version: number
  exported_at: string
  tables: RestoreTablePreview[]
  missing_photos: string[]
  unknown_columns: string[]
  // Eigene Felder: Exemplare, die ihre Werte verlieren (ältere Sicherung),
  // umbenannte Felder („alt → neu“), verworfene Werte ohne Definition
  custom_values_lost?: number
  custom_fields_renamed?: string[]
  custom_values_dropped?: number
}

// Eigene Felder (Phase 4), nur lokal
export type CustomFieldType = 'text' | 'select' | 'bool' | 'date' | 'number'
export type CustomValue = string | number | boolean
export interface CustomOption {
  id: string
  label: string
}
export interface CustomField {
  id: string
  name: string
  type: CustomFieldType
  options: CustomOption[]
  position: number
  deleted_at?: string
  purge_at?: string
  value_count: number
  trash_value_count: number
  option_counts?: Record<string, number>
}
export interface CustomFieldList {
  fields: CustomField[]
  deleted: CustomField[]
}

// Discogs-Abgleich
export type SyncMode = 'sync' | 'reimport' | 'discard'

export interface SyncCounts {
  discogs_total: number
  local_total: number
  creates: number
  updates: number
  unchanged: number
  deletes: number
  local_only: number
  issues: number
  changes: number
  waiting?: number
  pending_confirm?: number
  wants_total?: number
  wants_creates?: number
  wants_updates?: number
  wants_deletes?: number
  wants_local_only?: number
}

export interface SyncJob {
  id: string
  mode: SyncMode
  trigger: string
  phase: 'laden' | 'vorschau' | 'einspielen' | 'fertig' | 'fehler'
  error?: ServerMsg | null
  started_at: string
  finished_at?: string
  counts?: SyncCounts
  delete_blocked?: ServerMsg | null
  fingerprint?: string
}

export interface FieldMap {
  media: number
  sleeve: number
  notes: number
  missing: Array<'media' | 'sleeve' | 'notes'>
}

export interface SyncStatus {
  connected: boolean
  discogs_user: string
  write_mode: 'off' | 'dry-run' | 'on'
  interval_h: number
  auto_enabled: boolean
  confirmed_at?: string | null
  last_run_at?: string | null
  last_success_at?: string | null
  last_error: ServerMsg | null
  stale: boolean
  next_auto_at?: string
  job?: SyncJob
  last_run?: {
    mode: SyncMode
    trigger: string
    status: string
    error: ServerMsg | null
    finished_at?: string
    counts?: SyncCounts
    delete_blocked?: ServerMsg | null
    wants_delete_blocked?: ServerMsg | null
  }
  fields: Array<{ id: number; name: string; type: string }>
  folders: Array<{ id: number; name: string; count: number }>
  field_map?: FieldMap
  user_field_map?: Record<string, number>
}

export interface SyncInstanceSummary {
  instance_id: number
  release_id: number
  artist: string
  title: string
  date_added: string
  media_condition: string
  sleeve_condition: string
  notes: string
}

export interface SyncLocalSummary {
  item_id: string
  artist: string
  title: string
  release_id: number
  media_condition: string
  sleeve_condition: string
  notes: string
  shelf_location: string
  local_data: Array<'shelf_location' | 'photos' | 'purchase' | 'playlists' | string>
}

export interface SyncFieldChange {
  field: string
  old: string
  new: string
}

export interface SyncPlan {
  mode: SyncMode
  fingerprint: string
  discogs_total: number
  local_total: number
  creates: Array<{ instance: SyncInstanceSummary; reason: ServerMsg }>
  updates: Array<{ item_id: string; instance_id: number; artist: string; title: string; match: ServerMsg; changes: SyncFieldChange[] | null }>
  unchanged: number
  deletes: Array<{ local: SyncLocalSummary; reason: ServerMsg }>
  local_only: Array<{ local: SyncLocalSummary; reason: ServerMsg; new: boolean }>
  issues: Array<{ release_id: number; artist: string; title: string; reason: ServerMsg; instances: SyncInstanceSummary[]; local_items: SyncLocalSummary[] }>
  delete_blocked: ServerMsg | null
  field_map: FieldMap
  waiting: Array<{ local: SyncLocalSummary; reason: ServerMsg }>
  pending_confirm: Array<{ local: SyncLocalSummary; instance: SyncInstanceSummary; changes: SyncFieldChange[] }>
  wants?: {
    creates: Array<{ release_id: number; artist: string; title: string }>
    updates: Array<{ item_id: string; artist: string; title: string; changes: SyncFieldChange[] | null }>
    deletes: Array<{ item_id: string; release_id: number; artist: string; title: string }>
    local_only: number
    unchanged: number
    delete_blocked: ServerMsg | null
    discogs_total: number
  }
  discard_playlists?: number
  discard_photos?: number
}

export interface TrashItem {
  id: string
  kind: 'collection_item' | 'wantlist_item'
  label: string
  reason: ServerMsg | null
  deleted_at: string
  expires_at: string
}

// Standorte: Pfade „Regal / Fach“, Eltern vor Kindern in der gewählten Reihenfolge.
export interface LocationSummary {
  path: string
  depth: number
  direct_count: number
  total_count: number
  in_list: boolean
}

export interface LocationList {
  locations: LocationSummary[]
  // Orte mit ähnlicher Schreibweise auf derselben Ebene (nur Vorschlag)
  similar: Array<{ paths: string[] }>
}

// Warteschlange zu Discogs (Phase 3)
export type OutboxState = 'pending' | 'sending' | 'unclear' | 'verifying' | 'done' | 'failed' | 'cancelled'
// Zustand und Notizen beim Öffnen der Bearbeitung (PUT /api/collection/{id})
export interface DiscogsEditBase {
  media_condition: string
  sleeve_condition: string
  notes: string
}

export type OutboxKind =
  | 'rating'
  | 'folder'
  | 'media'
  | 'sleeve'
  | 'notes'
  | 'add'
  | 'remove'
  | 'want_add'
  | 'want_remove'
  | 'want_notes'
  | 'want_rating'

export interface OutboxDryRun {
  outcome: 'send' | 'nothing' | 'gone' | 'check'
  method?: string
  path?: string
  body?: Record<string, unknown>
  discogs_value?: unknown
  conflict?: boolean
  // wird erst gesendet, wenn das Hinzufügen zur Sammlung bestätigt ist
  after_add?: boolean
}

export interface OutboxEntry {
  id: number
  item_id: string | null
  want_id?: string | null
  kind: OutboxKind
  label: string
  value: unknown
  base: unknown
  state: OutboxState
  attempts: number
  error: ServerMsg | null
  dry_run: OutboxDryRun | null
  dry_run_at: string | null
  created_at: string
  updated_at: string
  sent_at: string | null
  next_check_at: string | null
}

export interface OutboxConflict {
  id: number
  item_id: string | null
  kind: OutboxKind
  label: string
  reason: 'both_changed' | 'instance_gone'
  local_value: unknown
  discogs_value: unknown
  base_value: unknown
  created_at: string
}

export interface OutboxStatus {
  mode: 'off' | 'dry-run' | 'on'
  confirmed: boolean
  confirmed_at: string | null
  entries: OutboxEntry[]
  conflicts: OutboxConflict[]
  counts: { pending: number; verifying: number; failed: number; done: number }
  paused: { until: string; reason: ServerMsg } | null
  confirm_fingerprint: string
  // Schutz vor Massenlöschung
  removals?: OutboxRemovals
  want_removals?: OutboxRemovals
}

export interface OutboxRemovals {
  open: number
  sent_24h: number
  limit: number
  unreleased: number
  blocked: boolean
}
