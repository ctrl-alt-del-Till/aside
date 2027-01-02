import type {
  AdminOverview,
  BackupFileInfo,
  DetailStatus,
  ReleaseDetails,
  BackupStatus,
  CsvSeparator,
  RestorePreview,
  SyncMode,
  SyncPlan,
  SyncStatus,
  TrashItem,
  CollectionItem,
  ItemPhoto,
  LocationList,
  LookupResult,
  OutboxStatus,
  Playlist,
  PortfolioStats,
  ReleaseDetail,
  User,
  UserPhoto,
  WantlistItem, DiscogsEditBase, CustomFieldList, CustomFieldType, CustomOption, CustomValue } from './types'
import { getLocale, t, tm } from './i18n'

// Fehler vom Server: Text in der gewählten Sprache anhand des Codes,
// sonst der Text des Servers, sonst „Anfrage fehlgeschlagen (Status)“.
export class ApiError extends Error {
  code?: string
  status: number
  params?: Record<string, unknown>
  constructor(message: string, status: number, code?: string, params?: Record<string, unknown>) {
    super(message)
    this.status = status
    this.code = code
    this.params = params
  }
}

function apiError(data: { error?: string; code?: string; params?: Record<string, unknown> }, status: number): ApiError {
  const text = tm({ code: data.code, params: data.params, text: data.error })
  return new ApiError(text || t('common.requestFailed', { status }), status, data.code, data.params)
}

// Die Anmeldung läuft nur noch über ein HttpOnly-Cookie. Ein früher im
// Browser gespeichertes Token wird entfernt.
try {
  localStorage.removeItem('vv_auth_token')
} catch {
  // ignore storage errors
}

// fetchFile lädt eine Datei vom Server und liefert sie als File-Objekt,
// damit sie über das Teilen-Menü (navigator.share) oder als Download
// weitergegeben werden kann.
async function fetchFile(path: string, fallbackName: string): Promise<File> {
  const res = await fetch(`${path}`, { credentials: 'same-origin' })
  if (!res.ok) {
    const data = await res.json().catch(() => ({}))
    throw apiError(data, res.status)
  }
  const match = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') || '')
  const blob = await res.blob()
  return new File([blob], match?.[1] || fallbackName, { type: blob.type || 'application/octet-stream' })
}

// saveFile löst einen normalen Download aus (Fallback ohne Teilen-Menü).
export function saveFile(file: File) {
  const url = URL.createObjectURL(file)
  const a = document.createElement('a')
  a.href = url
  a.download = file.name
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...(init.headers as Record<string, string> | undefined),
  }
  const res = await fetch(`${path}`, {
    ...init,
    headers,
    credentials: 'same-origin',
  })

  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw apiError(data, res.status)
  }
  return data as T
}

// Änderung eigener Felder: Feld-ID → neuer Wert, null leert.
export type CustomPatch = Record<string, CustomValue | null>
// Eine Änderung der Mehrfachbearbeitung (vorher/nachher, null = nicht angegeben)
export interface CustomUndoChange {
  id: string
  field: string
  before: unknown
  after: unknown
}

export const api = {
  // Auth
  registrationStatus() {
    return request<{ open: boolean }>('/api/auth/registration')
  },
  register(payload: { email: string; username: string; password: string; currency: string; locale: 'de' | 'en' }) {
    return request<{ user: User }>('/api/auth/register', {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
  login(payload: { email: string; password: string }) {
    return request<{ user: User }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
  async logout() {
    await request('/api/auth/logout', { method: 'POST' })
  },
  me() {
    return request<{ user: User }>('/api/auth/me')
  },
  updateProfile(payload: {
    username?: string
    currency?: string
    locale?: 'de' | 'en'
    discogs_personal_token?: string
    custom_folders?: string[]
    default_folder?: string
    assign_unassigned_to_default?: boolean
  }) {
    return request<{ user: User }>('/api/auth/profile', {
      method: 'PUT',
      body: JSON.stringify(payload),
    })
  },
  changePassword(payload: { current_password: string; new_password: string }) {
    return request<{ ok: boolean }>('/api/auth/password', {
      method: 'PUT',
      body: JSON.stringify(payload),
    })
  },
  forgotPassword(email: string) {
    return request<{ ok: boolean }>('/api/auth/forgot-password', {
      method: 'POST',
      body: JSON.stringify({ email }),
    })
  },
  resetPassword(token: string, new_password: string) {
    return request<{ ok: boolean }>('/api/auth/reset-password', {
      method: 'POST',
      body: JSON.stringify({ token, new_password }),
    })
  },
  resendVerification() {
    return request<{ ok: boolean }>('/api/auth/resend-verification', { method: 'POST' })
  },
  requestEmailChange(payload: { current_password: string; new_email: string }) {
    return request<{ ok: boolean }>('/api/auth/request-email-change', {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
  deleteAccount(password: string) {
    return request<{ deleted: boolean }>('/api/auth/account', {
      method: 'DELETE',
      body: JSON.stringify({ password }),
    })
  },

  // Collection
  // view 'list': schlanke Liste ohne Tracklists/Identifiers (Suche läuft im Server)
  listCollection(params: { q?: string; media_type?: string; vinyl_format?: string; genre?: string; folder?: string; sort?: string; signed?: boolean; view?: 'list' }) {
    const sp = new URLSearchParams()
    if (params.view) sp.set('view', params.view)
    if (params.q) sp.set('q', params.q)
    if (params.media_type && params.media_type !== 'all') sp.set('media_type', params.media_type)
    if (params.vinyl_format && params.vinyl_format !== 'all') sp.set('vinyl_format', params.vinyl_format)
    if (params.genre && params.genre !== 'all') sp.set('genre', params.genre)
    if (params.folder && params.folder !== 'all') sp.set('folder', params.folder)
    if (params.sort) sp.set('sort', params.sort)
    if (params.signed) sp.set('signed', 'true')
    // search_mode „fuzzy“: keine genauen Treffer, die Liste zeigt ähnliche
    return request<{ items: CollectionItem[]; count: number; search_mode?: 'exact' | 'fuzzy' }>(`/api/collection?${sp.toString()}`)
  },
  getItem(id: string) {
    return request<CollectionItem>(`/api/collection/${encodeURIComponent(id)}`)
  },
  // client_key: einmal je Speichern-Vorgang; doppeltes Antippen legt nur ein Exemplar an
  createItem(item: Partial<CollectionItem> & { client_key?: string; custom_values_patch?: CustomPatch }) {
    return request<CollectionItem>('/api/collection', {
      method: 'POST',
      body: JSON.stringify(item),
    })
  },
  // discogs_base: Zustand und Notizen beim Öffnen der Bearbeitung (verknüpfte Exemplare)
  updateItem(id: string, item: Partial<CollectionItem> & { discogs_base?: DiscogsEditBase; custom_values_patch?: CustomPatch }) {
    return request<CollectionItem>(`/api/collection/${id}`, {
      method: 'PUT',
      body: JSON.stringify(item),
    })
  },
  // discogs: „Hier und bei Discogs löschen“ (verknüpfte Exemplare)
  deleteItem(id: string, discogs = false) {
    return request<{ deleted: boolean }>(`/api/collection/${id}${discogs ? '?discogs=1' : ''}`, {
      method: 'DELETE',
    })
  },
  listArtists() {
    return request<{ artists: Array<{ artist: string; artist_sort: string; count: number }> }>('/api/collection/artists')
  },
  setArtistSort(artist: string, artistSort: string) {
    return request<{ artist: string; artist_sort: string; updated: number }>('/api/collection/artist-sort', {
      method: 'PUT',
      body: JSON.stringify({ artist, artist_sort: artistSort }),
    })
  },
  // Eigene Felder (nur in aside)
  listCustomFields() {
    return request<CustomFieldList>('/api/custom-fields')
  },
  createCustomField(payload: { name: string; type: CustomFieldType; options?: Array<{ label: string }> }) {
    return request<CustomFieldList & { id: string }>('/api/custom-fields', { method: 'POST', body: JSON.stringify(payload) })
  },
  updateCustomField(id: string, payload: { name?: string; type?: CustomFieldType; options?: Array<Partial<CustomOption> & { label: string }> }) {
    return request<CustomFieldList>(`/api/custom-fields/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(payload) })
  },
  orderCustomFields(ids: string[]) {
    return request<CustomFieldList>('/api/custom-fields/order', { method: 'PUT', body: JSON.stringify({ ids }) })
  },
  deleteCustomField(id: string) {
    return request<CustomFieldList & { value_count: number }>(`/api/custom-fields/${encodeURIComponent(id)}`, { method: 'DELETE' })
  },
  restoreCustomField(id: string, name?: string) {
    return request<CustomFieldList>(`/api/custom-fields/${encodeURIComponent(id)}/restore`, { method: 'POST', body: JSON.stringify(name ? { name } : {}) })
  },
  purgeCustomField(id: string) {
    return request<CustomFieldList>(`/api/custom-fields/${encodeURIComponent(id)}/purge`, { method: 'POST' })
  },
  // Benutzte Option: Werte nach moveTo übertragen oder leeren (clear).
  deleteCustomOption(fieldId: string, optionId: string, opts: { moveTo?: string; clear?: boolean } = {}) {
    const q = opts.moveTo ? `?move_to=${encodeURIComponent(opts.moveTo)}` : opts.clear ? '?clear=1' : ''
    return request<CustomFieldList & { value_count: number }>(
      `/api/custom-fields/${encodeURIComponent(fieldId)}/options/${encodeURIComponent(optionId)}${q}`,
      { method: 'DELETE' },
    )
  },
  undoCustomBulk(changes: CustomUndoChange[]) {
    return request<{ restored: number; skipped: number }>('/api/collection/custom-values/undo', { method: 'POST', body: JSON.stringify({ changes }) })
  },
  patchCustomValues(itemId: string, patch: CustomPatch) {
    return request<CollectionItem>(`/api/collection/${encodeURIComponent(itemId)}/custom-values`, { method: 'POST', body: JSON.stringify({ patch }) })
  },
  listLocations() {
    return request<LocationList>('/api/collection/locations')
  },
  addLocation(path: string) {
    return request<LocationList & { path: string }>('/api/collection/locations', {
      method: 'POST',
      body: JSON.stringify({ path }),
    })
  },
  // Umbenennen oder Verschieben; ein vorhandenes Ziel verlangt merge (sonst 409 location_exists).
  renameLocation(from: string, to: string, merge = false) {
    return request<LocationList & { updated: number }>('/api/collection/locations/rename', {
      method: 'PUT',
      body: JSON.stringify({ from, to, merge }),
    })
  },
  // Löschen samt Unterfächern; Exemplare kommen nach moveTo oder bleiben ohne Standort ('').
  deleteLocation(path: string, moveTo: string) {
    return request<LocationList & { updated: number }>('/api/collection/locations', {
      method: 'DELETE',
      body: JSON.stringify({ path, move_to: moveTo }),
    })
  },
  orderLocations(order: { paths: string[] } | { alphabetical: true }) {
    return request<LocationList>('/api/collection/locations/order', {
      method: 'PUT',
      body: JSON.stringify(order),
    })
  },
  bulkUpdateItems(payload: {
    item_ids: string[]
    shelf_location?: string
    add_circle?: string
    remove_circle?: string
    discogs_rating?: number
    discogs_folder_id?: number
    custom_values_patch?: CustomPatch
  }) {
    return request<{ updated: number; discogs_queued?: number; discogs_skipped?: number; custom_undo?: CustomUndoChange[] }>('/api/collection/bulk-update', {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
  autoDetectSurnames() {
    return request<{ running: boolean; total: number; processed: number; detected: number; last_artist?: string }>(
      '/api/collection/auto-detect-surnames',
      { method: 'POST' }
    )
  },
  autoDetectSurnamesStatus() {
    return request<{ running: boolean; total: number; processed: number; detected: number; last_artist?: string }>(
      '/api/collection/auto-detect-surnames-status'
    )
  },
  refreshValue(id: string) {
    return request<CollectionItem>(`/api/collection/${id}/refresh-value`, {
      method: 'POST',
    })
  },
  relinkItem(id: string, discogsReleaseId: number) {
    return request<CollectionItem>(`/api/collection/${id}/relink`, {
      method: 'POST',
      body: JSON.stringify({ discogs_release_id: discogsReleaseId }),
    })
  },
  logSpin(id: string, side = '', undo = false) {
    return request<CollectionItem>(`/api/collection/${id}/spin`, {
      method: 'POST',
      body: JSON.stringify({ side, undo }),
    })
  },
  listPhotos(itemId: string) {
    return request<{ photos: ItemPhoto[] }>(`/api/collection/${itemId}/photos`)
  },
  listAllPhotos() {
    return request<{ photos: UserPhoto[] }>('/api/photos')
  },
  async uploadPhoto(itemId: string, blob: Blob, caption: string, isSignature = false): Promise<ItemPhoto> {
    const fd = new FormData()
    fd.append('photo', blob, 'photo.jpg')
    if (caption.trim()) fd.append('caption', caption.trim())
    if (isSignature) fd.append('is_signature', 'true')
    const res = await fetch(`/api/collection/${itemId}/photos`, {
      method: 'POST',
      body: fd,
      credentials: 'same-origin',
    })
    const data = await res.json().catch(() => ({}))
    if (!res.ok) throw apiError(data, res.status)
    return data as ItemPhoto
  },
  updatePhoto(photoId: string, patch: { caption?: string; is_signature?: boolean }) {
    return request<ItemPhoto>(`/api/photos/${photoId}`, {
      method: 'PUT',
      body: JSON.stringify(patch),
    })
  },
  deletePhoto(photoId: string) {
    return request<{ deleted: boolean }>(`/api/photos/${photoId}`, { method: 'DELETE' })
  },
  photoSrc(url: string): string {
    return url
  },
  proxyImageSrc(externalUrl: string): string {
    return `/api/image-proxy?url=${encodeURIComponent(externalUrl)}`
  },
  stats() {
    return request<PortfolioStats>('/api/stats')
  },
  // Wantlist
  listWantlist() {
    return request<{ items: WantlistItem[]; count: number }>('/api/wantlist')
  },
  createWantlistItem(item: Partial<WantlistItem>) {
    return request<WantlistItem>('/api/wantlist', {
      method: 'POST',
      body: JSON.stringify(item),
    })
  },
  // set_discogs_notes / set_discogs_rating: Notizen und Bewertung von Discogs,
  // mit den Ausgangswerten beim Öffnen der Bearbeitung (discogs_base).
  updateWantlistItem(
    id: string,
    patch: Partial<WantlistItem> & {
      set_discogs_notes?: string
      set_discogs_rating?: number
      discogs_base?: { discogs_notes: string; discogs_rating: number }
    },
  ) {
    return request<WantlistItem>(`/api/wantlist/${id}`, {
      method: 'PUT',
      body: JSON.stringify(patch),
    })
  },
  deleteWantlistItem(id: string, discogs = false) {
    return request<{ deleted: boolean }>(`/api/wantlist/${id}${discogs ? '?discogs=1' : ''}`, { method: 'DELETE' })
  },
  wantAddToDiscogs(id: string) {
    return request<{ queued: boolean }>(`/api/wantlist/${id}/discogs-add`, { method: 'POST' })
  },
  refreshWantlistValue(id: string) {
    return request<WantlistItem>(`/api/wantlist/${id}/refresh-value`, { method: 'POST' })
  },
  moveWantToVault(
    id: string,
    payload: {
      purchase_price?: number
      media_condition?: string
      sleeve_condition?: string
      purchase_source?: string
      folders?: string[]
      custom_values_patch?: CustomPatch
    }
  ) {
    return request<CollectionItem>(`/api/wantlist/${id}/move-to-vault`, {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
  // Export & Sicherung (nur lokal, nichts an Discogs)
  exportCollection(format: 'csv' | 'json', sep: CsvSeparator = 'semicolon') {
    // CSV-Spaltenköpfe und Dateinamen in der gewählten Sprache; die JSON-Struktur ist sprachunabhängig.
    const lang = getLocale()
    const q = format === 'csv' ? `format=csv&sep=${sep}&lang=${lang}` : `format=json&lang=${lang}`
    const date = new Date().toISOString().slice(0, 10)
    return fetchFile(`/api/collection/export?${q}`, t(format === 'json' ? 'backup.fileJson' : 'backup.fileCsv', { date }))
  },
  backupStatus() {
    return request<BackupStatus>('/api/backup/status')
  },
  backupFiles() {
    return request<{ files: BackupFileInfo[] }>('/api/backup/files')
  },
  backupFile(name: string) {
    return fetchFile(`/api/backup/files/${encodeURIComponent(name)}`, name)
  },
  deleteBackupFile(name: string) {
    return request<{ deleted: string[] }>(`/api/backup/files/${encodeURIComponent(name)}`, { method: 'DELETE' })
  },
  restorePreview(backupJson: string) {
    return request<RestorePreview>('/api/backup/restore/preview', { method: 'POST', body: backupJson })
  },
  restoreBackup(backupJson: string) {
    return request<{ restored: Record<string, number>; pre_restore_backup: string }>('/api/backup/restore', {
      method: 'POST',
      body: backupJson,
    })
  },

  // Discogs-Abgleich (liest nur, schreibt nie zu Discogs)
  syncStatus() {
    return request<SyncStatus>('/api/discogs/sync/status')
  },
  syncPlan() {
    return request<{ job_id: string; phase: string; plan: SyncPlan }>('/api/discogs/sync/plan')
  },
  syncPreview(mode: SyncMode) {
    return request<{ started: boolean }>('/api/discogs/sync/preview', { method: 'POST', body: JSON.stringify({ mode }) })
  },
  syncRun() {
    return request<{ started: boolean }>('/api/discogs/sync/run', { method: 'POST' })
  },
  syncApply(payload: { job_id: string; fingerprint: string; confirm_deletes?: boolean; confirm_pending?: boolean; confirm_word?: string }) {
    return request<{ applied: boolean; backup: string }>('/api/discogs/sync/apply', { method: 'POST', body: JSON.stringify(payload) })
  },
  syncDecision(instanceId: number, itemId: string) {
    return request<{ saved: boolean }>('/api/discogs/sync/decisions', {
      method: 'POST',
      body: JSON.stringify({ instance_id: instanceId, item_id: itemId }),
    })
  },
  setFieldMap(map: { media?: number; sleeve?: number; notes?: number }) {
    return request<{ field_map: Record<string, number> }>('/api/discogs/field-map', { method: 'PUT', body: JSON.stringify(map) })
  },
  releaseDetails(releaseId: number) {
    return request<{ details?: ReleaseDetails; stale: boolean; error?: string }>(`/api/discogs/releases/${releaseId}`)
  },
  detailStatus() {
    return request<DetailStatus>('/api/discogs/details/status')
  },
  setDetailPause(paused: boolean) {
    return request<{ paused: boolean }>('/api/discogs/details/pause', { method: 'PUT', body: JSON.stringify({ paused }) })
  },
  // Warteschlange zu Discogs
  setItemDiscogs(itemId: string, change: { rating?: number; folder_id?: number }) {
    return request<CollectionItem>(`/api/collection/${encodeURIComponent(itemId)}/discogs`, {
      method: 'PUT',
      body: JSON.stringify(change),
    })
  },
  outboxStatus() {
    return request<OutboxStatus>('/api/discogs/outbox')
  },
  outboxItems() {
    return request<{ items: Record<string, 'pending' | 'failed'>; wants?: Record<string, 'pending' | 'failed'>; mode: string }>(
      '/api/discogs/outbox/items',
    )
  },
  outboxConfirm(fingerprint: string) {
    return request<{ confirmed: boolean; count: number }>('/api/discogs/outbox/confirm', { method: 'POST', body: JSON.stringify({ fingerprint }) })
  },
  outboxCancel(id: number) {
    return request<{ cancelled: boolean; restored?: boolean; trash_missing?: boolean }>(`/api/discogs/outbox/${id}/cancel`, { method: 'POST' })
  },
  outboxAdopt(id: number, instanceId: number) {
    return request<{ adopted: boolean }>(`/api/discogs/outbox/${id}/adopt`, { method: 'POST', body: JSON.stringify({ instance_id: instanceId }) })
  },
  outboxReleaseRemovals(word: string, kind?: 'want') {
    return request<{ released: number }>('/api/discogs/outbox/release-removals', { method: 'POST', body: JSON.stringify({ confirm_word: word, kind }) })
  },
  addToDiscogs(id: string) {
    return request<CollectionItem>(`/api/collection/${id}/discogs-add`, { method: 'POST', body: '{}' })
  },
  outboxRetry(id: number) {
    return request<{ retry: boolean }>(`/api/discogs/outbox/${id}/retry`, { method: 'POST' })
  },
  conflictTakeDiscogs(id: number) {
    return request<{ resolved: boolean }>(`/api/discogs/conflicts/${id}/take-discogs`, { method: 'POST' })
  },
  conflictDismiss(id: number) {
    return request<{ resolved: boolean }>(`/api/discogs/conflicts/${id}/dismiss`, { method: 'POST' })
  },
  setDiscogsStatus(itemId: string, status: 'pending' | 'local') {
    return request<{ status: string }>(`/api/collection/${encodeURIComponent(itemId)}/discogs-status`, {
      method: 'PUT',
      body: JSON.stringify({ status }),
    })
  },
  trash() {
    return request<{ items: TrashItem[]; retention_days: number }>('/api/trash')
  },
  restoreTrash(id: string) {
    return request<{ restored: boolean }>(`/api/trash/${encodeURIComponent(id)}/restore`, { method: 'POST' })
  },

  discogsDisconnect() {
    return request<{ user: User }>('/api/discogs/disconnect', { method: 'POST' })
  },
  lookupSearch(params: { barcode?: string; catno?: string; q?: string; media_type?: string }) {
    const sp = new URLSearchParams()
    if (params.barcode) sp.set('barcode', params.barcode)
    if (params.catno) sp.set('catno', params.catno)
    if (params.q) sp.set('q', params.q)
    if (params.media_type && params.media_type !== 'all') sp.set('media_type', params.media_type)
    return request<{ source: string; discogs_hint?: boolean; results: LookupResult[] }>(
      `/api/lookup/search?${sp.toString()}`
    )
  },
  lookupDiscogsRelease(releaseId: number) {
    return request<ReleaseDetail>(`/api/lookup/discogs/${releaseId}`)
  },
  lookupMusicBrainzRelease(mbid: string) {
    return request<ReleaseDetail>(`/api/lookup/musicbrainz/${encodeURIComponent(mbid)}`)
  },

  // Playlists
  listPlaylists() {
    return request<{ playlists: Playlist[] }>('/api/playlists')
  },
  createPlaylist(payload: {
    name: string
    description?: string
    kind: 'manual' | 'smart'
    item_ids?: string[]
    filter?: Record<string, unknown>
  }) {
    return request<Playlist>('/api/playlists', {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
  updatePlaylist(
    id: string,
    payload: {
      name?: string
      description?: string
      kind?: 'manual' | 'smart'
      item_ids?: string[]
      filter?: Record<string, unknown>
    }
  ) {
    return request<Playlist>(`/api/playlists/${id}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    })
  },
  deletePlaylist(id: string) {
    return request<{ deleted: boolean }>(`/api/playlists/${id}`, {
      method: 'DELETE',
    })
  },
  addPlaylistItem(playlistId: string, itemId: string) {
    return request<Playlist>(`/api/playlists/${playlistId}/items/${itemId}`, {
      method: 'POST',
    })
  },
  removePlaylistItem(playlistId: string, itemId: string) {
    return request<Playlist>(`/api/playlists/${playlistId}/items/${itemId}`, {
      method: 'DELETE',
    })
  },

  // Admin
  adminListUsers() {
    return request<AdminOverview>('/api/admin/users')
  },
  adminResetPassword(userId: string, newPassword: string) {
    return request<{ ok: boolean }>(`/api/admin/users/${userId}/reset-password`, {
      method: 'POST',
      body: JSON.stringify({ new_password: newPassword }),
    })
  },
  adminDisconnectDiscogs(userId: string) {
    return request<{ ok: boolean }>(`/api/admin/users/${userId}/disconnect-discogs`, {
      method: 'POST',
    })
  },
  adminSetRole(userId: string, isAdmin: boolean) {
    return request<{ ok: boolean; is_admin: boolean }>(`/api/admin/users/${userId}/role`, {
      method: 'PUT',
      body: JSON.stringify({ is_admin: isAdmin }),
    })
  },
  adminDeleteUser(userId: string) {
    return request<{ deleted: boolean }>(`/api/admin/users/${userId}`, {
      method: 'DELETE',
    })
  },
}
