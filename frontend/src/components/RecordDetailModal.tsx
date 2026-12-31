import { ChangeEvent, FormEvent, useEffect, useRef, useState } from 'react'
import { ArrowLeft, ArrowLeftRight, Camera, Check, Disc3, ExternalLink, ImagePlus, ListMusic, Lock, Pencil, PenTool, Play, RefreshCw, Search, Tag, Trash2, X } from 'lucide-react'
import { api, ApiError } from '../api'
import {
  CONDITIONS,
  CONDITION_LABELS,
  currencySymbol,
  formatBadge,
  formatMoney,
  sectionDiscLabel,
  vinylRpmInfo,
  type CollectionItem,
  type ItemPhoto,
  type LookupResult,
  type MediaType,
  type Playlist,
  type ReleaseDetail,
} from '../types'
import { fmtDate, fmtNumber, t, tp } from '../i18n'
import { tn } from '../i18n/rich'
import { PhotoCropModal } from './PhotoCropModal'
import { CameraCaptureModal } from './CameraCaptureModal'
import { ReleaseInspector } from './ReleaseInspector'
import { DiscogsDataNotice } from './DiscogsAttribution'
import { discogsFieldEditable, discogsRawCondition, useDiscogsMeta } from '../discogsMeta'
import { discogsStatusLabel, editionText, effectiveCountry } from '../versions'
import type { CustomValue, DiscogsEditBase, ReleaseDetails } from '../types'
import { safeHref } from '../links'
import { LocationPicker } from './LocationPicker'
import { CustomFieldInputs, CustomFieldsView } from './CustomFields'
import { buildCustomPatch, useCustomFields, type CustomDraftValue } from '../customFields'
import { DiscogsValues } from './DiscogsValues'
import { refreshOutboxItems, useOutboxItems } from '../outbox'

interface Props {
  item: CollectionItem
  customFolders?: string[]
  playlists?: Playlist[]
  onPlaylistUpdated?: (playlist: Playlist) => void
  initialEditing?: boolean
  onClose: () => void
  onUpdated: (item: CollectionItem) => void
  onDeleted: (id: string) => void
  onQuickFilter?: (filter: { q?: string; genre?: string; circle?: string }) => void
  notify: (msg: string) => void
}

// Tracklist wird in der Detailansicht nicht bearbeitet und nicht mitgeschickt:
// Der Server behält sie, auch wenn die schlanke Liste sie nicht enthält.
function savableItem(it: CollectionItem): Partial<CollectionItem> {
  const { tracklist: _t, search_extra: _s, discogs_details: _d, discogs_details_stale: _ds, custom_values: _cv, ...rest } = it
  return rest
}

export function RecordDetailModal({ item: listItem, customFolders = [], playlists = [], onPlaylistUpdated, initialEditing = false, onClose, onUpdated, onDeleted, onQuickFilter, notify }: Props) {
  // Die Liste ist schlank (ohne Tracklist): vollständiges Exemplar nachladen.
  const [fullItem, setFullItem] = useState<CollectionItem | null>(null)
  useEffect(() => {
    let alive = true
    api
      .getItem(listItem.id)
      .then((it) => alive && setFullItem(it))
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [listItem.id, listItem.updated_at])
  const item: CollectionItem =
    fullItem && fullItem.id === listItem.id ? { ...listItem, tracklist: fullItem.tracklist, discogs_details: fullItem.discogs_details ?? listItem.discogs_details } : listItem

  const [editing, setEditing] = useState(initialEditing)
  const [detailTab, setDetailTab] = useState<'overview' | 'tracks' | 'pressing' | 'photos' | 'listen'>('overview')
  const [pressingDetail, setPressingDetail] = useState<ReleaseDetail | null>(null)
  const [loadingPressing, setLoadingPressing] = useState(false)
  const [pressingError, setPressingError] = useState('')
  const [refPhotoZoom, setRefPhotoZoom] = useState<string | null>(null)
  const [switching, setSwitching] = useState(false)
  const [switchQuery, setSwitchQuery] = useState('')
  const [switchSearching, setSwitchSearching] = useState(false)
  const [switchResults, setSwitchResults] = useState<LookupResult[]>([])
  const [switchLoadingDetail, setSwitchLoadingDetail] = useState(false)
  const [switchDetail, setSwitchDetail] = useState<ReleaseDetail | null>(null)
  const [switchSaving, setSwitchSaving] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [saving, setSaving] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)

  // Photos & Signatures
  const [photos, setPhotos] = useState<ItemPhoto[]>([])
  const [pendingPhotoFile, setPendingPhotoFile] = useState<File | null>(null)
  const [pendingIsSignature, setPendingIsSignature] = useState(false)
  const [cameraOpen, setCameraOpen] = useState(false)
  const [photoCaption, setPhotoCaption] = useState(item.is_signed ? t('photo.signedSleeve') : '')
  const [lightboxPhoto, setLightboxPhoto] = useState<ItemPhoto | null>(null)
  const [editingPhotoNote, setEditingPhotoNote] = useState(false)
  const [lightboxNoteDraft, setLightboxNoteDraft] = useState('')
  const [savingPhotoNote, setSavingPhotoNote] = useState(false)
  const [coverZoomOpen, setCoverZoomOpen] = useState(false)
  const cameraInputRef = useRef<HTMLInputElement | null>(null)
  const galleryInputRef = useRef<HTMLInputElement | null>(null)
  const signaturePhotos = photos.filter((p) => p.is_signature)

  useEffect(() => {
    api
      .listPhotos(item.id)
      .then((res) => setPhotos(res.photos || []))
      .catch(() => {})
  }, [item.id])

  useEffect(() => {
    setPressingDetail(null)
    setPressingError('')
  }, [item.discogs_release_id])

  async function openPressingTab() {
    setDetailTab('pressing')
    if (pressingDetail || loadingPressing || !item.discogs_release_id) return
    setLoadingPressing(true)
    setPressingError('')
    try {
      const d = await api.lookupDiscogsRelease(item.discogs_release_id)
      setPressingDetail(d)
    } catch (err) {
      setPressingError(err instanceof Error ? err.message : t('record.pressingLoadFailed'))
    } finally {
      setLoadingPressing(false)
    }
  }

  function handleFileSelected(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (!file) return
    setPendingPhotoFile(file)
  }

  function triggerTakePhoto(isSig: boolean, defaultCaption: string) {
    setPendingIsSignature(isSig)
    setPhotoCaption(defaultCaption)
    if (typeof navigator !== 'undefined' && typeof navigator.mediaDevices?.getUserMedia === 'function') {
      setCameraOpen(true)
    } else {
      cameraInputRef.current?.click()
    }
  }

  async function handleCroppedUpload(blob: Blob, caption: string) {
    try {
      const created = await api.uploadPhoto(item.id, blob, caption, pendingIsSignature)
      setPhotos((prev) => [...prev, created])
      setPendingPhotoFile(null)
      setPendingIsSignature(false)
      setPhotoCaption('')
      notify(created.is_signature ? t('photo.signatureSaved') : t('photo.saved'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('photo.uploadFailed'))
    }
  }

  async function handleSavePhotoNote(e: FormEvent) {
    e.preventDefault()
    if (!lightboxPhoto) return
    setSavingPhotoNote(true)
    try {
      const updated = await api.updatePhoto(lightboxPhoto.id, { caption: lightboxNoteDraft })
      setPhotos((prev) => prev.map((p) => (p.id === updated.id ? updated : p)))
      setLightboxPhoto(updated)
      setEditingPhotoNote(false)
      notify(t('photo.noteSaved'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.photo_save_failed'))
    } finally {
      setSavingPhotoNote(false)
    }
  }

  async function handleTogglePhotoSignature(photo: ItemPhoto) {
    try {
      const updated = await api.updatePhoto(photo.id, { is_signature: !photo.is_signature })
      setPhotos((prev) => prev.map((p) => (p.id === updated.id ? updated : p)))
      setLightboxPhoto(updated)
      notify(updated.is_signature ? t('photo.markedSignature') : t('photo.unmarkedSignature'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.photo_save_failed'))
    }
  }

  async function handleDeletePhoto(photoId: string) {
    try {
      await api.deletePhoto(photoId)
      setPhotos((prev) => prev.filter((p) => p.id !== photoId))
      if (lightboxPhoto?.id === photoId) setLightboxPhoto(null)
      notify(t('photo.deleted'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.photo_delete_failed'))
    }
  }

  const [mediaType, setMediaType] = useState<MediaType>(item.media_type)
  const [discCount, setDiscCount] = useState(String(item.disc_count || 1))
  const [releaseFormat, setReleaseFormat] = useState(item.release_format || '')
  const [vinylSize, setVinylSize] = useState(item.vinyl_size || '')
  const [rpm, setRpm] = useState(item.rpm || '')
  const [artist, setArtist] = useState(item.artist)
  const [artistSort, setArtistSort] = useState(item.artist_sort || '')
  const [title, setTitle] = useState(item.title)
  const [releaseYear, setReleaseYear] = useState(item.release_year ? String(item.release_year) : '')
  const [label, setLabel] = useState(item.label)
  const [catalogNumber, setCatalogNumber] = useState(item.catalog_number)
  const [matrixRunout, setMatrixRunout] = useState(item.matrix_runout)
  const [barcode, setBarcode] = useState(item.barcode)
  const [formatDetails, setFormatDetails] = useState(item.format_details)
  const [genresText, setGenresText] = useState((item.genres || []).join('; '))
  const [stylesText, setStylesText] = useState((item.styles || []).join('; '))
  const [mediaCondition, setMediaCondition] = useState(item.media_condition)
  const [sleeveCondition, setSleeveCondition] = useState(item.sleeve_condition)
  const [purchasePrice, setPurchasePrice] = useState(
    item.purchase_price !== undefined && item.purchase_price !== null ? String(item.purchase_price) : ''
  )
  const [estimatedValue, setEstimatedValue] = useState(
    item.estimated_value !== undefined && item.estimated_value !== null ? String(item.estimated_value) : ''
  )
  const [purchaseSource, setPurchaseSource] = useState(item.purchase_source)
  const [shelfLocation, setShelfLocation] = useState(item.shelf_location || '')
  const [isSigned, setIsSigned] = useState(Boolean(item.is_signed))
  const [signedBy, setSignedBy] = useState(item.signed_by || '')
  const [lockValue, setLockValue] = useState(Boolean(item.lock_value))
  // Ausgangswerte von Zustand und Notizen beim Öffnen der Bearbeitung. Sie
  // ändern sich nicht, wenn das Exemplar im Hintergrund neu geladen wird.
  const [editBase, setEditBase] = useState<DiscogsEditBase>(() => ({
    media_condition: item.media_condition || '',
    sleeve_condition: item.sleeve_condition || '',
    notes: item.notes || '',
  }))
  // Eigene Felder: Stand beim Öffnen der Bearbeitung und angefasste Felder.
  // Gesendet werden nur geänderte Felder (custom_values_patch).
  const { fields: customFields } = useCustomFields()
  const [customInitial, setCustomInitial] = useState<Record<string, CustomValue>>(() => ({ ...(item.custom_values || {}) }))
  const [customDraft, setCustomDraft] = useState<Record<string, CustomDraftValue>>({})
  // Inzwischen geänderte Felder (409 discogs_field_changed): aktueller Wert je Feld
  const [fieldConflict, setFieldConflict] = useState<Partial<DiscogsEditBase> | null>(null)

  function startEdit() {
    setMediaCondition(item.media_condition)
    setSleeveCondition(item.sleeve_condition)
    setNotes(item.notes)
    setEditBase({ media_condition: item.media_condition || '', sleeve_condition: item.sleeve_condition || '', notes: item.notes || '' })
    setFieldConflict(null)
    setCustomInitial({ ...(item.custom_values || {}) })
    setCustomDraft({})
    setEditing(true)
  }

  // Konflikt auflösen: meinen Wert behalten (Ausgangswert = aktueller Stand)
  // oder den aktuellen Wert übernehmen. Eingegebener Text bleibt erhalten.
  function resolveFieldConflict(key: keyof DiscogsEditBase, takeCurrent: boolean) {
    const cur = fieldConflict?.[key] ?? ''
    setEditBase((b) => ({ ...b, [key]: cur }))
    if (takeCurrent) {
      if (key === 'media_condition') setMediaCondition(cur)
      else if (key === 'sleeve_condition') setSleeveCondition(cur)
      else setNotes(cur)
    }
    setFieldConflict((c) => {
      if (!c) return null
      const next = { ...c }
      delete next[key]
      return Object.keys(next).length ? next : null
    })
  }
  const [folders, setFolders] = useState<string[]>(item.folders || [])
  const [loggingSpin, setLoggingSpin] = useState(false)
  const [spinPickerOpen, setSpinPickerOpen] = useState(false)
  const [contentsOpen, setContentsOpen] = useState(false)
  const [openSections, setOpenSections] = useState<Record<string, boolean>>({})
  const [notes, setNotes] = useState(item.notes)
  // Mit Discogs verknüpft: Zustand, Notizen, Bewertung und Ordner kommen von Discogs und sind nur lesbar.
  const linked = item.discogs_instance_id != null
  const discogsMeta = useDiscogsMeta()
  const rawMedia = discogsRawCondition(item, discogsMeta, 'media')
  const rawSleeve = discogsRawCondition(item, discogsMeta, 'sleeve')
  // Zustand und Notizen verknüpfter Exemplare gehen über die Warteschlange zu Discogs.
  const mediaEditable = !linked || discogsFieldEditable(discogsMeta, 'media')
  const sleeveEditable = !linked || discogsFieldEditable(discogsMeta, 'sleeve')
  const notesEditable = !linked || discogsFieldEditable(discogsMeta, 'notes')
  const toDiscogsHint = discogsMeta?.writeMode === 'on' ? t('record.toDiscogs') : t('record.toDiscogsDry')
  // Release-Details: beim Öffnen laden; ältere als sechs Stunden lädt der Server sofort neu.
  const [relDetails, setRelDetails] = useState<ReleaseDetails | undefined>(item.discogs_details)
  const [relLoading, setRelLoading] = useState(false)
  const [statusBusy, setStatusBusy] = useState(false)
  useEffect(() => {
    if (!item.discogs_release_id) return
    let alive = true
    setRelLoading(true)
    api
      .releaseDetails(item.discogs_release_id)
      .then((r) => {
        if (alive) setRelDetails(r.details)
      })
      .catch(() => {})
      .finally(() => alive && setRelLoading(false))
    return () => {
      alive = false
    }
  }, [item.discogs_release_id])
  const detailItem = { ...item, discogs_details: relDetails }

  const writeStates = useOutboxItems()
  // „Zu Discogs hinzufügen“ für nicht verknüpfte Exemplare mit Release-ID
  async function addToDiscogs() {
    setStatusBusy(true)
    try {
      const updated = await api.addToDiscogs(item.id)
      onUpdated(updated)
      await refreshOutboxItems()
      notify(discogsMeta?.writeMode === 'on' ? t('record.addQueued') : t('record.addQueuedDry'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('record.statusFailed'))
    } finally {
      setStatusBusy(false)
    }
  }

  async function changeDiscogsStatus(status: 'pending' | 'local') {
    setStatusBusy(true)
    try {
      await api.setDiscogsStatus(item.id, status)
      const now = new Date().toISOString()
      onUpdated({
        ...item,
        discogs_pending_since: status === 'pending' ? now : undefined,
        discogs_keep_local: status === 'local',
        discogs_local_only_since: status === 'pending' ? undefined : item.discogs_local_only_since,
      })
      notify(status === 'pending' ? t('record.nowPending') : t('record.nowKeepLocal'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('record.statusFailed'))
    } finally {
      setStatusBusy(false)
    }
  }

  // Unique sub-album / disc section headings from Discogs (e.g. box sets).
  // If later tracks have headings but the opening tracks don't (e.g. Disc 1 followed by "Bonus Disc"),
  // label the opening untitled tracks with the album's own title.
  const anyTrackHasSection = (item.tracklist || []).some((tr) => Boolean(tr.section?.trim()))
  const effectiveSection = (tr: { section?: string }) => {
    const s = tr.section?.trim()
    if (s) return s
    return anyTrackHasSection ? item.title : ''
  }
  const sectionSummaries: Array<{ name: string; trackCount: number; discLabel: string }> = []
  const sectionTracksMap = new Map<string, typeof item.tracklist>()
  for (const tr of item.tracklist || []) {
    const sec = effectiveSection(tr)
    if (!sec) continue
    const existing = sectionTracksMap.get(sec)
    if (existing) {
      existing.push(tr)
    } else {
      sectionTracksMap.set(sec, [tr])
    }
  }
  for (const [name, list] of sectionTracksMap.entries()) {
    sectionSummaries.push({
      name,
      trackCount: list.length,
      discLabel: sectionDiscLabel(list, item.media_type),
    })
  }
  const trackSections = sectionSummaries.map((s) => s.name)
  const hasSubAlbums = trackSections.length >= 2

  function jumpToSection(secIdx: number) {
    const name = trackSections[secIdx]
    if (name) {
      setOpenSections((prev) => ({ ...prev, [name]: true }))
    }
    setContentsOpen(false)
    setDetailTab('tracks')
    setTimeout(() => {
      document.getElementById(`vault-track-sec-${secIdx}`)?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    }, 50)
  }

  async function handleLogSpin(side = '', undo = false) {
    setLoggingSpin(true)
    try {
      const updated = await api.logSpin(item.id, side, undo)
      onUpdated(updated)
      notify(undo ? t('spin.removed') : side ? t('spin.loggedSide', { side }) : t('spin.logged'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.spin_failed'))
    } finally {
      setLoggingSpin(false)
    }
  }

  async function handleRefreshValue() {
    setRefreshing(true)
    try {
      const updated = await api.refreshValue(item.id)
      onUpdated(updated)
      if (updated.estimated_value !== undefined) {
        setEstimatedValue(String(updated.estimated_value))
      }
      notify(t('record.valueRefreshed'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('record.valueRefreshFailed'))
    } finally {
      setRefreshing(false)
    }
  }

  async function runSwitchSearch(query: string, useCatno = false) {
    const trimmed = query.trim()
    if (!trimmed) return
    setSwitchSearching(true)
    setSwitchDetail(null)
    try {
      const res = await api.lookupSearch(
        useCatno
          ? { catno: trimmed, media_type: item.media_type }
          : { q: trimmed, media_type: item.media_type }
      )
      setSwitchResults((res.results || []).filter((r) => r.source === 'discogs' && r.discogs_release_id))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('record.searchFailed'))
    } finally {
      setSwitchSearching(false)
    }
  }

  function openSwitchPressing() {
    setEditing(false)
    setSwitching(true)
    setSwitchDetail(null)
    const initial = item.catalog_number?.trim() || `${item.artist} ${item.title}`.trim()
    setSwitchQuery(initial)
    runSwitchSearch(initial, Boolean(item.catalog_number?.trim()))
  }

  async function handlePickSwitchCandidate(r: LookupResult) {
    if (!r.discogs_release_id) return
    setSwitchLoadingDetail(true)
    try {
      const detail = await api.lookupDiscogsRelease(r.discogs_release_id)
      setSwitchDetail(detail)
    } catch (err) {
      notify(err instanceof Error ? err.message : t('record.pressingLoadFailed'))
    } finally {
      setSwitchLoadingDetail(false)
    }
  }

  async function handleConfirmSwitch() {
    if (!switchDetail?.discogs_release_id) return
    setSwitchSaving(true)
    try {
      const updated = await api.relinkItem(item.id, switchDetail.discogs_release_id)
      onUpdated(updated)
      setMediaType(updated.media_type)
      setDiscCount(String(updated.disc_count || 1))
      setReleaseFormat(updated.release_format || '')
      setVinylSize(updated.vinyl_size || '')
      setRpm(updated.rpm || '')
      setArtist(updated.artist)
      setTitle(updated.title)
      setReleaseYear(updated.release_year ? String(updated.release_year) : '')
      setLabel(updated.label)
      setCatalogNumber(updated.catalog_number)
      setMatrixRunout(updated.matrix_runout)
      setBarcode(updated.barcode)
      setFormatDetails(updated.format_details)
      setGenresText((updated.genres || []).join('; '))
      setStylesText((updated.styles || []).join('; '))
      if (updated.estimated_value !== undefined && updated.estimated_value !== null) {
        setEstimatedValue(String(updated.estimated_value))
      }
      setSwitching(false)
      setSwitchDetail(null)
      notify(t('record.pressingSwitched'))
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.pressing_switch_failed'))
    } finally {
      setSwitchSaving(false)
    }
  }

  async function handleSaveEdit(e: FormEvent) {
    e.preventDefault()
    setSaving(true)
    try {
      const yr = parseInt(releaseYear, 10)
      const pp = purchasePrice.trim() !== '' ? parseFloat(purchasePrice) : undefined
      const ev = estimatedValue.trim() !== '' ? parseFloat(estimatedValue) : undefined
      const updated = await api.updateItem(item.id, {
        ...savableItem(item),
        media_type: mediaType,
        disc_count: Math.max(1, parseInt(discCount, 10) || 1),
        release_format: releaseFormat,
        vinyl_size: mediaType === 'vinyl' ? vinylSize : '',
        rpm: mediaType === 'vinyl' ? rpm : '',
        artist: artist.trim(),
        artist_sort: artistSort.trim(),
        title: title.trim(),
        release_year: !Number.isNaN(yr) && yr > 0 ? yr : undefined,
        label: label.trim(),
        catalog_number: catalogNumber.trim(),
        matrix_runout: matrixRunout.trim(),
        barcode: barcode.trim(),
        format_details: formatDetails.trim(),
        genres: (genresText.includes(';') ? genresText.split(';') : genresText.replace(/Folk,\s*World,\s*&\s*Country/gi, 'Folk__World__Country').split(','))
          .map((s) => s.trim().replace(/Folk__World__Country/g, 'Folk, World, & Country'))
          .filter(Boolean),
        styles: (stylesText.includes(';') ? stylesText.split(';') : stylesText.split(','))
          .map((s) => s.trim())
          .filter(Boolean),
        media_condition: mediaEditable ? mediaCondition : item.media_condition,
        sleeve_condition: sleeveEditable ? sleeveCondition : item.sleeve_condition,
        purchase_price: pp !== undefined && !Number.isNaN(pp) ? pp : undefined,
        estimated_value: ev !== undefined && !Number.isNaN(ev) ? ev : undefined,
        value_source: lockValue ? 'manual' : item.value_source,
        purchase_source: purchaseSource.trim(),
        shelf_location: shelfLocation.trim(),
        is_signed: isSigned,
        signed_by: signedBy.trim(),
        lock_value: lockValue,
        folders,
        notes: notesEditable ? notes.trim() : item.notes,
        ...(linked ? { discogs_base: editBase } : {}),
        custom_values_patch: buildCustomPatch(customFields, customInitial, customDraft),
      })
      const conditionChanged = mediaCondition !== item.media_condition
      let finalItem = updated
      let refreshedVal = false
      if (conditionChanged && !lockValue && updated.discogs_release_id) {
        try {
          finalItem = await api.refreshValue(updated.id)
          if (finalItem.estimated_value !== undefined && finalItem.estimated_value !== null) {
            setEstimatedValue(String(finalItem.estimated_value))
          }
          refreshedVal = true
        } catch {
          // Keep saved record even if Discogs valuation refresh fails
        }
      }
      onUpdated(finalItem)
      if (linked) void refreshOutboxItems()
      setEditing(false)
      notify(refreshedVal ? t('record.savedRefreshed') : t('record.saved'))
    } catch (err) {
      if (err instanceof ApiError && err.code === 'discogs_field_changed') {
        const cur = (err.params?.current || {}) as Partial<DiscogsEditBase>
        setFieldConflict(cur)
      }
      notify(err instanceof Error ? err.message : t('settings.saveFailed'))
    } finally {
      setSaving(false)
    }
  }

  async function handleDelete() {
    try {
      if (linked) {
        // Kein „nur hier löschen“: verknüpfte Exemplare hier und bei Discogs, mit Rückfrage
        const version = [effectiveCountry(detailItem), item.release_year, item.catalog_number, editionText(detailItem)].filter(Boolean).join(' · ')
        if (!window.confirm(t('record.deleteDiscogsConfirm', { title: `${item.artist} – ${item.title}`, version: version || '—' }))) return
      }
      await api.deleteItem(item.id, linked)
      if (linked) void refreshOutboxItems()
      onDeleted(item.id)
      notify(linked ? t('record.trashedDiscogs') : t('record.trashed'))
      onClose()
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.record_delete_failed'))
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div
        className="modal-panel"
        style={{ height: 'min(740px, 88dvh)' }}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="modal-header" style={{ flexShrink: 0 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', minWidth: 0 }}>
            {hasSubAlbums && !switching && !editing ? (
              <button
                type="button"
                className="pill active"
                onClick={() => setContentsOpen((o) => !o)}
                title={t('record.sectionsTitle')}
                style={{ padding: '4px 10px', fontSize: '0.74rem', fontWeight: 700, flexShrink: 0, cursor: 'pointer', display: 'inline-flex', alignItems: 'center', gap: 4 }}
              >
                {formatBadge(item)} <span style={{ fontSize: '0.68rem', opacity: 0.85 }}>{contentsOpen ? '▴' : '▾'}</span>
              </button>
            ) : (
              <span className="pill active" style={{ padding: '4px 10px', fontSize: '0.74rem', fontWeight: 700, flexShrink: 0 }}>
                {formatBadge(item)}
              </span>
            )}
            {(() => {
              const rpmInfo = vinylRpmInfo(item)
              if (!rpmInfo) return null
              return (
                <span
                  className="pill"
                  title={t('record.speedTitle', { speed: rpmInfo.label })}
                  style={{
                    padding: '4px 10px',
                    fontSize: '0.74rem',
                    fontWeight: 700,
                    flexShrink: 0,
                    ...(rpmInfo.isHighlight
                      ? {
                          background: 'rgba(244, 63, 94, 0.18)',
                          borderColor: 'rgba(251, 113, 133, 0.55)',
                          color: '#fda4af',
                        }
                      : {
                          background: 'rgba(56, 189, 248, 0.15)',
                          borderColor: 'rgba(56, 189, 248, 0.45)',
                          color: '#7dd3fc',
                        }),
                  }}
                >
                  {rpmInfo.label}
                </span>
              )
            })()}
            {switching || editing ? (
              <h2 style={{ fontSize: '1.05rem', fontWeight: 700, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', marginLeft: 4 }}>
                {switching ? t('record.switchPressing') : t('record.edit')}
              </h2>
            ) : (
              (() => {
                const gradePalette: Record<string, { background: string; borderColor: string; color: string }> = {
                  M: { background: 'rgba(16, 185, 129, 0.18)', borderColor: 'rgba(52, 211, 153, 0.5)', color: '#6ee7b7' },
                  NM: { background: 'rgba(34, 197, 94, 0.16)', borderColor: 'rgba(74, 222, 128, 0.45)', color: '#86efac' },
                  'VG+': { background: 'rgba(132, 204, 22, 0.16)', borderColor: 'rgba(163, 230, 53, 0.45)', color: '#bef264' },
                  VG: { background: 'rgba(234, 179, 8, 0.16)', borderColor: 'rgba(250, 204, 21, 0.45)', color: '#fde047' },
                  'G+': { background: 'rgba(245, 158, 11, 0.16)', borderColor: 'rgba(251, 191, 36, 0.45)', color: '#fcd34d' },
                  G: { background: 'rgba(249, 115, 22, 0.16)', borderColor: 'rgba(251, 146, 60, 0.45)', color: '#fdba74' },
                  F: { background: 'rgba(239, 68, 68, 0.16)', borderColor: 'rgba(248, 113, 113, 0.45)', color: '#fca5a5' },
                  P: { background: 'rgba(220, 38, 38, 0.2)', borderColor: 'rgba(239, 68, 68, 0.55)', color: '#f87171' },
                }
                const gradeStyle = (cond?: string) => gradePalette[(cond || '').toUpperCase()]
                return (
                  <>
                    <span className="pill-divider" style={{ height: 18, margin: '0 2px' }} />
                    <span className="pill" style={{ padding: '4px 10px', fontSize: '0.74rem', fontWeight: 700, flexShrink: 0, ...gradeStyle(item.media_condition) }}>
                      {t('sync.cond.media', { v: item.media_condition || rawMedia || '—' })}
                    </span>
                    <span className="pill" style={{ padding: '4px 10px', fontSize: '0.74rem', fontWeight: 700, flexShrink: 0, ...gradeStyle(item.sleeve_condition) }}>
                      {t('sync.cond.sleeve', { v: item.sleeve_condition || rawSleeve || '—' })}
                    </span>
                    {(item.is_signed || item.lock_value || (item.folders && item.folders.length > 0)) && (
                      <span className="pill-divider" style={{ height: 18, margin: '0 2px' }} />
                    )}
                    {item.is_signed && (
                      signaturePhotos.length > 0 ? (
                        <button
                          type="button"
                          className="pill"
                          onClick={() => setLightboxPhoto(signaturePhotos[0])}
                          title={t('record.viewSignature')}
                          style={{
                            padding: '4px 10px',
                            fontSize: '0.74rem',
                            fontWeight: 700,
                            flexShrink: 0,
                            cursor: 'pointer',
                            display: 'inline-flex',
                            alignItems: 'center',
                            gap: 4,
                            background: 'rgba(245, 158, 11, 0.2)',
                            borderColor: 'rgba(245, 158, 11, 0.55)',
                            color: '#fcd34d',
                          }}
                        >
                          <PenTool size={11} /> {t('filters.signed')}{item.signed_by ? `: ${item.signed_by}` : ''}
                          <Camera size={11} style={{ marginLeft: 2, opacity: 0.85 }} />
                        </button>
                      ) : (
                        <span
                          className="pill"
                          style={{
                            padding: '4px 10px',
                            fontSize: '0.74rem',
                            fontWeight: 700,
                            flexShrink: 0,
                            display: 'inline-flex',
                            alignItems: 'center',
                            gap: 4,
                            background: 'rgba(245, 158, 11, 0.2)',
                            borderColor: 'rgba(245, 158, 11, 0.55)',
                            color: '#fcd34d',
                          }}
                        >
                          <PenTool size={11} /> {t('filters.signed')}{item.signed_by ? `: ${item.signed_by}` : ''}
                        </span>
                      )
                    )}
                    {item.lock_value && (
                      <span
                        className="pill"
                        title={t('record.lockedTitle')}
                        style={{
                          padding: '4px 10px',
                          fontSize: '0.74rem',
                          fontWeight: 700,
                          flexShrink: 0,
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: 4,
                        }}
                      >
                        <Lock size={11} /> {t('record.locked')}
                      </span>
                    )}
                    {(item.is_signed || item.lock_value) && (item.folders && item.folders.length > 0) && (
                      <span className="pill-divider" style={{ height: 18, margin: '0 2px' }} />
                    )}
                    {(item.folders || []).map((f) => (
                      <button
                        key={`c-${f}`}
                        type="button"
                        className="pill"
                        title={t('record.filterBy', { v: f })}
                        onClick={() => onQuickFilter?.({ circle: f })}
                        style={{
                          padding: '4px 10px',
                          fontSize: '0.74rem',
                          fontWeight: 700,
                          flexShrink: 0,
                          cursor: onQuickFilter ? 'pointer' : 'default',
                          background: 'rgba(168, 85, 247, 0.18)',
                          borderColor: 'rgba(192, 132, 252, 0.55)',
                          color: '#d8b4fe',
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: 4,
                        }}
                      >
                        <Tag size={11} /> {f}
                      </button>
                    ))}
                  </>
                )
              })()
            )}
          </div>
          <button onClick={onClose} aria-label={t('common.close')}>
            <X size={20} />
          </button>
        </div>

        {contentsOpen && hasSubAlbums && !switching && !editing && (
          <div
            style={{
              flexShrink: 0,
              padding: '10px 16px',
              background: 'var(--bg-input)',
              borderBottom: '1px solid var(--border)',
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
              <span style={{ fontSize: '0.74rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.05em', color: 'var(--accent)' }}>
                {item.release_format === 'Box Set' ? t('record.boxContents') : t('record.sections')}
              </span>
              <button
                type="button"
                onClick={() => setContentsOpen(false)}
                aria-label={t('common.close')}
                style={{ color: 'var(--text-muted)', padding: 2 }}
              >
                <X size={14} />
              </button>
            </div>
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', maxHeight: 150, overflowY: 'auto' }}>
              {sectionSummaries.map((s, idx) => {
                const plays = item.disc_plays?.[s.name] || 0
                return (
                  <button
                    key={s.name}
                    type="button"
                    className="pill"
                    onClick={() => jumpToSection(idx)}
                    style={{ padding: '4px 10px', fontSize: '0.76rem', display: 'inline-flex', alignItems: 'center', gap: 5 }}
                  >
                    <span>{s.name}</span>
                    {s.discLabel ? (
                      <span style={{ color: 'var(--text-muted)', fontSize: '0.7rem', fontWeight: 600 }}>· {s.discLabel}</span>
                    ) : (
                      <span style={{ color: 'var(--text-dim)', fontSize: '0.7rem' }}>({s.trackCount})</span>
                    )}
                    {plays > 0 && <span style={{ color: 'var(--accent)', fontWeight: 700, fontSize: '0.7rem' }}>{plays}×</span>}
                  </button>
                )
              })}
            </div>
          </div>
        )}

        <div
          className={`modal-body ${(!switching && !editing) || (switching && !switchDetail) ? 'detail-body-pinned' : ''}`}
          style={{ flex: 1 }}
        >
          {switching ? (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 12, flex: !switchDetail ? 1 : undefined, minHeight: 0 }}>
              <div style={{ fontSize: '0.82rem', color: 'var(--text-muted)', background: 'var(--bg-input)', padding: '9px 12px', borderRadius: 10, border: '1px solid var(--border)', display: 'flex', flexDirection: 'column', gap: 4 }}>
                <div>
                  {t('record.switchIntro')}
                </div>
                {item.discogs_release_id ? (
                  <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)', display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                    <span>{t('record.currentPressing')}</span>
                    <span style={{ color: 'var(--accent)', fontWeight: 700, fontFamily: 'monospace' }}>#{item.discogs_release_id}</span>
                    <span>
                      {[item.release_year, item.country, item.label, item.catalog_number, item.format_details].filter(Boolean).join(' · ')}
                    </span>
                  </div>
                ) : null}
              </div>

              {!switchDetail ? (
                <>
                  <form
                    onSubmit={(e) => {
                      e.preventDefault()
                      runSwitchSearch(switchQuery, false)
                    }}
                    style={{ display: 'flex', gap: 8 }}
                  >
                    <input
                      className="input"
                      placeholder={t('record.switchSearchPlaceholder')}
                      value={switchQuery}
                      onChange={(e) => setSwitchQuery(e.target.value)}
                      style={{ flex: 1 }}
                    />
                    <button type="submit" className="btn btn-primary btn-sm" disabled={switchSearching}>
                      <Search size={15} /> {switchSearching ? t('record.searching') : t('common.search')}
                    </button>
                  </form>

                  {switchLoadingDetail ? (
                    <div style={{ textAlign: 'center', padding: '24px 0', color: 'var(--text-muted)', fontSize: '0.88rem' }}>
                      {t('record.loadingPressing')}
                    </div>
                  ) : switchSearching ? (
                    <div style={{ textAlign: 'center', padding: '24px 0', color: 'var(--text-muted)', fontSize: '0.88rem' }}>
                      {t('record.searchingPressings')}
                    </div>
                  ) : switchResults.length === 0 ? (
                    <div style={{ textAlign: 'center', padding: '20px 0', color: 'var(--text-dim)', fontSize: '0.86rem' }}>
                      {t('record.noPressings')}
                    </div>
                  ) : (
                    (() => {
                      // Always pin the currently selected pressing at the very top, then prioritise pressings with purple notes
                      const ordered: LookupResult[] = []
                      const rest: LookupResult[] = []
                      let foundCurrent = false
                      for (const r of switchResults) {
                        if (item.discogs_release_id && r.discogs_release_id === item.discogs_release_id) {
                          ordered.unshift(r)
                          foundCurrent = true
                        } else {
                          rest.push(r)
                        }
                      }
                      if (item.discogs_release_id && !foundCurrent) {
                        ordered.unshift({
                          source: 'discogs',
                          discogs_release_id: item.discogs_release_id,
                          discogs_master_id: item.discogs_master_id,
                          artist: item.artist,
                          title: item.title,
                          year: item.release_year ? String(item.release_year) : '',
                          country: item.country || '',
                          label: item.label || '',
                          catalog_number: item.catalog_number || '',
                          barcode: item.barcode || '',
                          format: item.format_details || '',
                          pressing_text: '',
                          media_type: item.media_type,
                          thumb_url: item.thumb_url || '',
                          cover_url: item.cover_url || '',
                          community_have: 0,
                          community_want: 0,
                        })
                      }
                      rest.sort((a, b) => {
                        const ha = Boolean(a.pressing_text?.trim())
                        const hb = Boolean(b.pressing_text?.trim())
                        if (ha !== hb) return ha ? -1 : 1
                        return (b.community_have || 0) - (a.community_have || 0)
                      })
                      const finalList = [...ordered, ...rest]
                      return (
                        <div className="detail-tab-pane" style={{ gap: 8 }}>
                          <div style={{ fontSize: '0.74rem', color: 'var(--text-dim)' }}>
                            {tp('record.editionsShown', finalList.length)}
                          </div>
                          {finalList.map((r) => {
                            const isCurrent = Boolean(item.discogs_release_id && r.discogs_release_id === item.discogs_release_id)
                            return (
                              <button
                                key={r.discogs_release_id}
                                type="button"
                                onClick={() => handlePickSwitchCandidate(r)}
                                style={{
                                  display: 'flex',
                                  gap: 10,
                                  alignItems: 'center',
                                  textAlign: 'left',
                                  padding: 10,
                                  borderRadius: 10,
                                  background: 'var(--bg-input)',
                                  border: isCurrent ? '1px solid var(--accent)' : '1px solid var(--border)',
                                  cursor: 'pointer',
                                  width: '100%',
                                }}
                              >
                                <div style={{ width: 48, height: 48, borderRadius: 8, overflow: 'hidden', background: '#0f1015', flexShrink: 0, display: 'grid', placeItems: 'center' }}>
                                  {r.thumb_url || r.cover_url ? (
                                    <img src={r.thumb_url || r.cover_url} alt={r.title} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                                  ) : (
                                    <Disc3 size={22} color="#4b5563" />
                                  )}
                                </div>
                                <div style={{ flex: 1, minWidth: 0 }}>
                                  <div style={{ display: 'flex', alignItems: 'flex-start', justifyContent: 'space-between', gap: 8 }}>
                                    <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', minWidth: 0 }}>
                                      <span style={{ fontWeight: 700, fontSize: '0.88rem', color: 'var(--text)' }}>{r.title}</span>
                                      {isCurrent && (
                                        <span className="pl-badge" style={{ background: 'var(--accent-soft)', color: 'var(--accent)', fontSize: '0.68rem' }}>
                                          {t('record.current')}
                                        </span>
                                      )}
                                    </div>
                                    {r.discogs_release_id ? (
                                      <span style={{ fontSize: '0.72rem', color: 'var(--text-dim)', fontFamily: 'monospace', flexShrink: 0 }}>
                                        #{r.discogs_release_id}
                                      </span>
                                    ) : null}
                                  </div>
                                  <div style={{ fontSize: '0.78rem', color: 'var(--text-muted)', marginTop: 2 }}>
                                    {[r.year, r.country, r.label, r.catalog_number].filter(Boolean).join(' · ')}
                                  </div>
                                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginTop: 4, alignItems: 'center' }}>
                                    {r.pressing_text && (
                                      <span className="pl-badge" style={{ background: 'rgba(139, 92, 246, 0.16)', color: '#c4b5fd', fontSize: '0.7rem' }}>
                                        {r.pressing_text}
                                      </span>
                                    )}
                                    {r.format && (
                                      <span style={{ fontSize: '0.72rem', color: 'var(--text-dim)' }}>{r.format}</span>
                                    )}
                                    {r.community_have !== undefined && r.community_have > 0 && (
                                      <span style={{ fontSize: '0.7rem', color: 'var(--text-dim)' }}>
                                        · {t('record.have', { n: fmtNumber(r.community_have) })}
                                      </span>
                                    )}
                                  </div>
                                </div>
                              </button>
                            )
                          })}
                        </div>
                      )
                    })()
                  )}
                </>
              ) : (
                <ReleaseInspector
                  detail={switchDetail}
                  defaultCurrency={item.value_currency}
                  highlightCondition={item.media_condition}
                />
              )}
            </div>
          ) : !editing ? (
            <>
              <div className="detail-hero">
                <button
                  type="button"
                  className="detail-hero-cover"
                  onClick={() => {
                    if (item.cover_url || item.thumb_url) setCoverZoomOpen(true)
                  }}
                  title={item.cover_url || item.thumb_url ? t('record.enlargeCover') : undefined}
                  style={{
                    borderRadius: 12,
                    overflow: 'hidden',
                    background: '#0f1015',
                    border: '1px solid var(--border)',
                    flexShrink: 0,
                    display: 'grid',
                    placeItems: 'center',
                    cursor: item.cover_url || item.thumb_url ? 'zoom-in' : 'default',
                  }}
                >
                  {item.cover_url || item.thumb_url ? (
                    <img
                      src={item.cover_url || item.thumb_url}
                      alt={item.title}
                      style={{ width: '100%', height: '100%', objectFit: 'cover' }}
                    />
                  ) : (
                    <Disc3 size={48} color="#4b5563" />
                  )}
                </button>

                <div className="detail-hero-info">
                  <h3 style={{ fontSize: '1.25rem', fontWeight: 800, lineHeight: 1.2 }}>{item.title}</h3>
                  <div>
                    <button
                      type="button"
                      className={onQuickFilter ? 'filter-link' : undefined}
                      onClick={() => onQuickFilter?.({ q: `artist:${item.artist}` })}
                      title={onQuickFilter ? t('record.showByArtist', { v: item.artist }) : undefined}
                      style={{ fontSize: '1rem', color: 'var(--accent)', fontWeight: 600, textAlign: 'left', padding: 0 }}
                    >
                      {item.artist}
                    </button>
                  </div>
                  <div style={{ fontSize: '0.84rem', color: 'var(--text-muted)', display: 'flex', flexWrap: 'wrap', gap: 4, alignItems: 'center' }}>
                    {(() => {
                      const segs: Array<{ key: string; node: JSX.Element | string }> = []
                      if (item.release_year) {
                        const yrText =
                          item.original_year && item.original_year < item.release_year
                            ? `${item.release_year} (Orig. ${item.original_year})`
                            : String(item.release_year)
                        segs.push({ key: 'y', node: yrText })
                      }
                      if (effectiveCountry(detailItem)) segs.push({ key: 'c', node: effectiveCountry(detailItem) })
                      if (item.label) {
                        segs.push({
                          key: 'l',
                          node: onQuickFilter ? (
                            <button
                              type="button"
                              className="filter-link"
                              onClick={() => onQuickFilter({ q: `label:${item.label}` })}
                              title={t('record.showByLabel', { v: item.label })}
                              style={{ color: 'var(--text)', fontWeight: 500, fontSize: 'inherit', padding: 0 }}
                            >
                              {item.label}
                            </button>
                          ) : (
                            item.label
                          ),
                        })
                      }
                      if (item.catalog_number) segs.push({ key: 'cat', node: item.catalog_number })
                      return segs.map((s, idx) => (
                        <span key={s.key} style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                          {idx > 0 && <span style={{ opacity: 0.6 }}>·</span>}
                          {s.node}
                        </span>
                      ))
                    })()}
                  </div>
                  {item.format_details && (
                    <div style={{ fontSize: '0.82rem', color: 'var(--text-dim)' }}>{item.format_details}</div>
                  )}
                  {((item.genres && item.genres.length > 0) || (item.styles && item.styles.length > 0)) && (
                    <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginTop: 4 }}>
                      {(item.genres || []).map((g) => (
                        <button
                          key={`g-${g}`}
                          type="button"
                          className="pl-badge"
                          title={onQuickFilter ? t('record.filterBy', { v: g }) : undefined}
                          onClick={() => onQuickFilter?.({ genre: g })}
                          style={{
                            background: 'var(--accent-soft)',
                            color: 'var(--accent)',
                            cursor: onQuickFilter ? 'pointer' : 'default',
                          }}
                        >
                          {g}
                        </button>
                      ))}
                      {(item.styles || []).map((s) => (
                        <button
                          key={`s-${s}`}
                          type="button"
                          className="pl-badge pl-neutral"
                          title={onQuickFilter ? t('record.filterBy', { v: s }) : undefined}
                          onClick={() => onQuickFilter?.({ genre: s })}
                          style={{ cursor: onQuickFilter ? 'pointer' : 'default' }}
                        >
                          {s}
                        </button>
                      ))}
                    </div>
                  )}
                </div>

                {/* Right-side Quick Actions: Discogs + Log Spin */}
                <div className="detail-hero-actions">
                  {item.discogs_url && (
                    <a
                      href={safeHref(item.discogs_url)}
                      target="_blank"
                      rel="noreferrer"
                      className="btn btn-secondary btn-sm"
                      style={{ color: 'var(--accent)', borderColor: 'rgba(245, 158, 11, 0.45)', padding: '5px 10px', justifyContent: 'center' }}
                      title={t('record.openDiscogs')}
                    >
                      Discogs <ExternalLink size={13} />
                    </a>
                  )}
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={loggingSpin}
                    onClick={() => {
                      if (hasSubAlbums) {
                        setSpinPickerOpen((o) => !o)
                      } else {
                        handleLogSpin('')
                      }
                    }}
                    style={{ padding: '5px 10px', justifyContent: 'center' }}
                    title={item.last_played_at ? t('spin.last', { v: fmtDate(item.last_played_at) }) : t('spin.log')}
                  >
                    <Disc3 size={14} /> {loggingSpin ? t('spin.logging') : t('spin.log')}
                  </button>
                  <div className="detail-hero-spin-meta" style={{ fontSize: '0.74rem', color: item.play_count > 0 ? 'var(--text-muted)' : 'var(--text-dim)' }}>
                    {item.play_count > 0 ? (
                      <>
                        {t('spin.count')} <strong style={{ color: 'var(--text)' }}>{item.play_count}×</strong>
                      </>
                    ) : (
                      t('filters.neverSpun')
                    )}
                    {item.last_played_side && (
                      <div
                        title={t('spin.last', { v: item.last_played_side })}
                        style={{
                          fontSize: '0.68rem',
                          color: 'var(--accent)',
                          maxWidth: 118,
                          overflow: 'hidden',
                          textOverflow: 'ellipsis',
                          whiteSpace: 'nowrap',
                        }}
                      >
                        {item.last_played_side}
                      </div>
                    )}
                  </div>
                </div>
              </div>

              {spinPickerOpen && hasSubAlbums && (
                <div
                  className="card"
                  style={{
                    background: 'var(--bg-input)',
                    borderColor: 'rgba(245, 158, 11, 0.45)',
                    padding: '10px 12px',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 8,
                    flexShrink: 0,
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                    <span style={{ fontSize: '0.76rem', fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.05em', color: 'var(--accent)' }}>
                      {t('spin.which')}
                    </span>
                    <button
                      type="button"
                      onClick={() => setSpinPickerOpen(false)}
                      aria-label={t('common.close')}
                      style={{ color: 'var(--text-muted)', padding: 2 }}
                    >
                      <X size={15} />
                    </button>
                  </div>
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    {trackSections.map((sec) => {
                      const cnt = item.disc_plays?.[sec] || 0
                      return (
                        <button
                          key={sec}
                          type="button"
                          className="pill"
                          disabled={loggingSpin}
                          style={{
                            padding: '5px 10px',
                            fontSize: '0.78rem',
                            borderColor: cnt > 0 ? 'rgba(245, 158, 11, 0.45)' : undefined,
                          }}
                          onClick={async () => {
                            setSpinPickerOpen(false)
                            await handleLogSpin(sec)
                          }}
                        >
                          {sec}
                          {cnt > 0 && (
                            <span style={{ marginLeft: 5, color: 'var(--accent)', fontWeight: 700 }}>{cnt}×</span>
                          )}
                        </button>
                      )
                    })}
                    <button
                      type="button"
                      className="pill"
                      disabled={loggingSpin}
                      style={{ padding: '5px 10px', fontSize: '0.78rem', color: 'var(--text-dim)' }}
                      onClick={async () => {
                        setSpinPickerOpen(false)
                        await handleLogSpin('')
                      }}
                    >
                      {t('spin.wholeBox')}
                    </button>
                  </div>
                </div>
              )}

              {/* Detail Tabs */}
              <div className="tabs detail-tabs" style={{ flexShrink: 0 }}>
                <button
                  type="button"
                  className={`tab-btn ${detailTab === 'overview' ? 'active' : ''}`}
                  onClick={() => setDetailTab('overview')}
                >
                  {t('record.tab.overview')}
                </button>
                <button
                  type="button"
                  className={`tab-btn ${detailTab === 'tracks' ? 'active' : ''}`}
                  onClick={() => setDetailTab('tracks')}
                >
                  {t('record.tab.tracks')}
                  {(item.tracklist?.length || 0) > 0 && (
                    <span style={{ opacity: 0.72, fontSize: '0.8em' }}>({item.tracklist.length})</span>
                  )}
                </button>
                {item.discogs_release_id && (
                  <button
                    type="button"
                    className={`tab-btn ${detailTab === 'pressing' ? 'active' : ''}`}
                    onClick={openPressingTab}
                  >
                    {t('record.tab.pressing')}
                  </button>
                )}
                <button
                  type="button"
                  className={`tab-btn ${detailTab === 'photos' ? 'active' : ''}`}
                  onClick={() => setDetailTab('photos')}
                >
                  {t('record.tab.photos')}
                  {photos.length > 0 && (
                    <span style={{ opacity: 0.72, fontSize: '0.8em' }}>({photos.length})</span>
                  )}
                </button>
                <button
                  type="button"
                  className={`tab-btn ${detailTab === 'listen' ? 'active' : ''}`}
                  onClick={() => setDetailTab('listen')}
                >
                  {t('record.tab.listen')}
                </button>
              </div>

              <div className="detail-tab-pane">
              {detailTab === 'overview' && (
                <>
              {/* Financial & P/L Card */}
              <div className="card" style={{ background: 'var(--bg-input)', display: 'grid', gridTemplateColumns: 'repeat(2, 1fr)', gap: 10, textAlign: 'center' }}>
                <div>
                  <div className="stat-label">{t('record.paidLabel')}</div>
                  <div style={{ fontSize: '1.15rem', fontWeight: 700 }}>
                    {formatMoney(item.purchase_price, item.purchase_currency)}
                  </div>
                </div>
                <div>
                  <div className="stat-label">{t('record.estValue')} {item.lock_value ? t('record.custom') : ''}</div>
                  <div style={{ fontSize: '1.15rem', fontWeight: 700, color: 'var(--accent)' }}>
                    {formatMoney(item.estimated_value, item.value_currency)}
                  </div>
                  {item.lock_value && item.value_median !== undefined && item.value_median !== null && (
                    <div style={{ fontSize: '0.72rem', color: 'var(--text-dim)' }}>
                      {t('record.discogsUnsigned', { v: formatMoney(item.value_median, item.value_currency) })}
                    </div>
                  )}
                </div>
              </div>

              {/* Discogs Market Price Scale & Demand (Detail view only) */}
              {(() => {
                const hasScale =
                  item.value_low !== undefined ||
                  item.value_median !== undefined ||
                  item.value_high !== undefined
                if (!hasScale) return null
                return (
                <div className="card" style={{ background: 'var(--bg-input)', display: 'flex', flexDirection: 'column', gap: 10 }}>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8, fontSize: '0.78rem', color: 'var(--text-muted)' }}>
                    <span style={{ textTransform: 'uppercase', letterSpacing: '0.05em', fontWeight: 600 }}>
                      {t('record.marketScale')}
                    </span>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      {item.value_source === 'discogs_stats' && item.value_high === undefined && (
                        <a
                          href="https://www.discogs.com/settings/seller"
                          target="_blank"
                          rel="noreferrer"
                          style={{ fontSize: '0.74rem' }}
                        >
                          {t('record.sellerSettingsLink')}
                        </a>
                      )}
                    </div>
                  </div>

                  <div style={{ display: 'grid', gridTemplateColumns: 'repeat(3, 1fr)', gap: 8, textAlign: 'center' }}>
                    <div>
                      <div style={{ fontSize: '0.72rem', color: 'var(--text-dim)', textTransform: 'uppercase' }}>{t('record.low')}</div>
                      <div style={{ fontWeight: 700, fontSize: '0.95rem' }}>
                        {formatMoney(item.value_low, item.value_currency)}
                      </div>
                    </div>
                    <div>
                      <div style={{ fontSize: '0.72rem', color: 'var(--text-dim)', textTransform: 'uppercase' }}>{t('record.median')}</div>
                      <div style={{ fontWeight: 700, fontSize: '0.95rem', color: 'var(--accent)' }}>
                        {formatMoney(item.value_median, item.value_currency)}
                      </div>
                    </div>
                    <div>
                      <div style={{ fontSize: '0.72rem', color: 'var(--text-dim)', textTransform: 'uppercase' }}>{t('record.high')}</div>
                      <div style={{ fontWeight: 700, fontSize: '0.95rem', color: 'var(--green)' }}>
                        {formatMoney(item.value_high, item.value_currency)}
                      </div>
                    </div>
                  </div>

                  {item.value_low !== undefined &&
                    item.value_high !== undefined &&
                    item.value_high > item.value_low &&
                    item.estimated_value !== undefined && (
                      <div style={{ position: 'relative', height: 8, borderRadius: 999, background: 'linear-gradient(90deg, #6b7280 0%, #f59e0b 50%, #10b981 100%)', marginTop: 2 }}>
                        <div
                          title={t('record.yourCopy', { v: formatMoney(item.estimated_value, item.value_currency) })}
                          style={{
                            position: 'absolute',
                            top: '50%',
                            left: `${Math.max(0, Math.min(100, ((item.estimated_value - item.value_low) / (item.value_high - item.value_low)) * 100))}%`,
                            transform: 'translate(-50%, -50%)',
                            width: 14,
                            height: 14,
                            borderRadius: '50%',
                            background: '#fff',
                            border: '2px solid #0c0d10',
                            boxShadow: '0 0 0 2px var(--accent)',
                          }}
                        />
                      </div>
                    )}
                </div>
                )
              })()}

              {/* Box Set / Multi-Disc Contents Synopsis */}
              {hasSubAlbums && (
                <div className="card" style={{ background: 'var(--bg-input)', display: 'flex', flexDirection: 'column', gap: 8 }}>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                    <span style={{ fontSize: '0.76rem', textTransform: 'uppercase', letterSpacing: '0.05em', fontWeight: 700, color: 'var(--accent)' }}>
                      {item.release_format === 'Box Set' ? t('record.boxContents') : t('record.sections')}
                    </span>
                    <span style={{ fontSize: '0.72rem', color: 'var(--text-dim)' }}>{t('record.jumpToTracks')}</span>
                  </div>
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    {sectionSummaries.map((s, idx) => {
                      const plays = item.disc_plays?.[s.name] || 0
                      return (
                        <button
                          key={s.name}
                          type="button"
                          className="pill"
                          onClick={() => jumpToSection(idx)}
                          style={{ padding: '4px 10px', fontSize: '0.78rem', display: 'inline-flex', alignItems: 'center', gap: 5 }}
                        >
                          <span>{s.name}</span>
                          {s.discLabel ? (
                            <span style={{ color: 'var(--text-muted)', fontSize: '0.7rem', fontWeight: 600 }}>· {s.discLabel}</span>
                          ) : (
                            <span style={{ color: 'var(--text-dim)', fontSize: '0.7rem' }}>({s.trackCount})</span>
                          )}
                          {plays > 0 && <span style={{ color: 'var(--accent)', fontWeight: 700, fontSize: '0.7rem' }}>{plays}×</span>}
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}

              {/* Playlists 1-tap toggles */}
              {(() => {
                const manualPlaylists = playlists.filter((p) => p.kind === 'manual')
                if (manualPlaylists.length === 0) return null
                return (
                  <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                    <div style={{ fontSize: '0.78rem', fontWeight: 700, color: 'var(--text-muted)', display: 'flex', alignItems: 'center', gap: 6 }}>
                      <ListMusic size={14} color="#f59e0b" /> {t('record.playlists')}
                    </div>
                    <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                      {manualPlaylists.map((pl) => {
                        const inPl = (pl.item_ids || []).includes(item.id)
                        return (
                          <button
                            key={pl.id}
                            type="button"
                            className={`pill ${inPl ? 'active' : ''}`}
                            style={{ padding: '4px 10px', fontSize: '0.78rem', display: 'inline-flex', alignItems: 'center', gap: 5 }}
                            onClick={async () => {
                              try {
                                const updated = inPl
                                  ? await api.removePlaylistItem(pl.id, item.id)
                                  : await api.addPlaylistItem(pl.id, item.id)
                                onPlaylistUpdated?.(updated)
                                notify(inPl ? t('record.removedFrom', { name: pl.name }) : t('record.addedTo', { name: pl.name }))
                              } catch (err) {
                                notify(err instanceof Error ? err.message : t('srv.playlist_save_failed'))
                              }
                            }}
                          >
                            {inPl && <Check size={12} />}
                            {pl.name}
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )
              })()}

              {/* Pressing & Identifiers */}
              {(item.barcode || item.matrix_runout || item.purchase_source || item.shelf_location || item.notes) && (
                <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: '0.86rem' }}>
                  {item.shelf_location && (
                    <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.location')}</strong> {item.shelf_location}</div>
                  )}
                  {item.barcode && (
                    <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.barcode')}</strong> {item.barcode}</div>
                  )}
                  {item.matrix_runout && (
                    <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.matrix')}</strong> {item.matrix_runout}</div>
                  )}
                  {item.purchase_source && (
                    <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.boughtFrom')}</strong> {item.purchase_source}</div>
                  )}
                  {item.notes && (
                    <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.notes')}</strong> {item.notes}</div>
                  )}
                </div>
              )}

              {/* Eigene Felder (nur in aside) */}
              <CustomFieldsView item={item} fields={customFields} onUpdated={onUpdated} notify={notify} />

              {/* Release-Details von Discogs (höchstens sechs Stunden alt) */}
              {item.discogs_release_id && (
                <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: '0.86rem' }}>
                  <div style={{ fontWeight: 700 }}>{t('record.discogsDetails')}</div>
                  {relDetails ? (
                    <>
                      {relDetails.country && (
                        <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.country')}</strong> {relDetails.country}</div>
                      )}
                      {relDetails.formats.length > 0 && (
                        <div>
                          <strong style={{ color: 'var(--text-muted)' }}>{t('record.f.format')}</strong>{' '}
                          {relDetails.formats.map((f) => [f.qty && f.qty !== '1' ? `${f.qty}×` : '', f.name, (f.descriptions || []).join(', ')].filter(Boolean).join(' ')).join('; ')}
                        </div>
                      )}
                      {editionText(detailItem) && (
                        <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.edition')}</strong> {editionText(detailItem)}</div>
                      )}
                      {relDetails.identifiers.filter((i) => i.type === 'Barcode').length > 0 && (
                        <div>
                          <strong style={{ color: 'var(--text-muted)' }}>{t('record.f.barcode')}</strong>{' '}
                          {relDetails.identifiers.filter((i) => i.type === 'Barcode').map((i) => i.value).join(', ')}
                        </div>
                      )}
                      {relDetails.identifiers.filter((i) => i.type.toLowerCase().startsWith('matrix')).length > 0 && (
                        <div>
                          <strong style={{ color: 'var(--text-muted)' }}>{t('record.f.matrix')}</strong>{' '}
                          {relDetails.identifiers
                            .filter((i) => i.type.toLowerCase().startsWith('matrix'))
                            .map((i) => (i.description ? `${i.value} (${i.description})` : i.value))
                            .join(' · ')}
                        </div>
                      )}
                      <DiscogsDataNotice href={safeHref(item.discogs_url) || `https://www.discogs.com/release/${item.discogs_release_id}`} />
                    </>
                  ) : (
                    <div style={{ color: 'var(--text-muted)' }}>{relLoading ? t('record.updating') : t('record.detailsStale')}</div>
                  )}
                </div>
              )}

              {/* Status gegenüber Discogs für nicht verknüpfte Exemplare */}
              {!linked && item.discogs_release_id && (
                <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 8, fontSize: '0.86rem' }}>
                  <div>
                    <strong style={{ color: 'var(--text-muted)' }}>{t('record.f.discogsStatus')}</strong> {discogsStatusLabel(item) || t('status.notAtDiscogs')}
                  </div>
                  <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                    <button
                      type="button"
                      className={`btn btn-sm ${item.discogs_pending_since && !item.discogs_keep_local ? 'btn-primary' : 'btn-secondary'}`}
                      disabled={statusBusy}
                      onClick={() => changeDiscogsStatus('pending')}
                    >
                      {t('status.pendingBtn')}
                    </button>
                    <button
                      type="button"
                      className={`btn btn-sm ${item.discogs_keep_local ? 'btn-primary' : 'btn-secondary'}`}
                      disabled={statusBusy}
                      onClick={() => changeDiscogsStatus('local')}
                    >
                      {t('status.keepLocalBtn')}
                    </button>
                  </div>
                  {discogsMeta && discogsMeta.writeMode !== 'off' && !writeStates[item.id] && (
                    <button type="button" className="btn btn-sm btn-secondary" disabled={statusBusy} onClick={addToDiscogs}>
                      {t('record.addToDiscogs')}
                    </button>
                  )}
                  <div style={{ fontSize: '0.74rem', color: 'var(--text-muted)' }}>
                    {t('status.explain')}
                  </div>
                </div>
              )}

              {/* Discogs-Exemplar: Werte von Discogs, nur lesbar */}
              {linked && (
                <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: '0.86rem' }}>
                  <div style={{ fontWeight: 700 }}>{t('record.discogs')}</div>
                  {linked ? (
                    <>
                      <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.status')}</strong> {t('record.linkedInstance', { id: String(item.discogs_instance_id) })}</div>
                      <DiscogsValues item={item} meta={discogsMeta} onUpdated={onUpdated} notify={notify} />
                      {item.discogs_date_added && (
                        <div>
                          <strong style={{ color: 'var(--text-muted)' }}>{t('record.f.addedAtDiscogs')}</strong>{' '}
                          {fmtDate(item.discogs_date_added)}
                        </div>
                      )}
                      {(discogsMeta?.fields || [])
                        .filter((f) => item.discogs_fields?.[String(f.id)])
                        .map((f) => (
                          <div key={f.id}>
                            <strong style={{ color: 'var(--text-muted)' }}>{f.name}:</strong> {item.discogs_fields?.[String(f.id)]}
                          </div>
                        ))}
                      <div style={{ fontSize: '0.74rem', color: 'var(--text-muted)' }}>
                        {discogsMeta && discogsMeta.writeMode !== 'off' ? t('record.discogsEditable') : t('record.discogsReadOnly')}
                      </div>
                      <DiscogsDataNotice
                        href={safeHref(item.discogs_url) || (item.discogs_release_id ? `https://www.discogs.com/release/${item.discogs_release_id}` : undefined)}
                      />
                    </>
                  ) : (
                    <div><strong style={{ color: 'var(--text-muted)' }}>{t('record.f.status')}</strong> {t('status.notAtDiscogs')}</div>
                  )}
                </div>
              )}
                </>
              )}

              {detailTab === 'pressing' && (() => {
                if (loadingPressing) {
                  return (
                    <div style={{ textAlign: 'center', padding: '28px 0', color: 'var(--text-muted)', fontSize: '0.88rem' }}>
                      {t('record.loadingPressingDetails')}
                    </div>
                  )
                }
                if (pressingError) {
                  return (
                    <div className="card" style={{ background: 'var(--bg-input)', textAlign: 'center', padding: 18, display: 'flex', flexDirection: 'column', gap: 10, alignItems: 'center' }}>
                      <div style={{ color: '#fca5a5', fontSize: '0.86rem' }}>{pressingError}</div>
                      <button type="button" className="btn btn-secondary btn-sm" onClick={openPressingTab}>
                        <RefreshCw size={14} /> {t('common.retry')}
                      </button>
                    </div>
                  )
                }
                if (!pressingDetail) return null

                const runoutIds = (pressingDetail.identifiers || []).filter((id) => {
                  const t = id.type.toLowerCase()
                  return t.includes('matrix') || t.includes('runout')
                })
                const fallbackRunouts =
                  runoutIds.length > 0
                    ? runoutIds
                    : (pressingDetail.runouts || []).map((v) => ({ type: 'Matrix / Runout', value: v, description: '' }))
                const otherIds = (pressingDetail.identifiers || []).filter((id) => {
                  const t = id.type.toLowerCase()
                  return !t.includes('matrix') && !t.includes('runout')
                })
                const refImages = pressingDetail.images || []

                return (
                  <>
                    <div className="runout-panel">
                      <div className="runout-title">{t('record.runouts', { n: fallbackRunouts.length })}</div>
                      {fallbackRunouts.length > 0 ? (
                        <div className="runout-list">
                          {fallbackRunouts.map((ro, i) => (
                            <div key={i} className="runout-row">
                              {ro.description && <div className="runout-desc">{ro.description}</div>}
                              <div className="runout-code">{ro.value}</div>
                            </div>
                          ))}
                        </div>
                      ) : (
                        <div style={{ fontSize: '0.82rem', color: 'var(--text-dim)' }}>
                          {t('record.noRunouts')}
                        </div>
                      )}
                    </div>

                    {otherIds.length > 0 && (
                      <div className="card" style={{ background: 'var(--bg-input)', display: 'flex', flexDirection: 'column', gap: 6 }}>
                        <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: '#7dd3fc' }}>
                          {t('record.identifiers', { n: otherIds.length })}
                        </div>
                        {otherIds.map((id, i) => (
                          <div key={i} style={{ fontSize: '0.84rem', padding: '4px 0', borderBottom: i < otherIds.length - 1 ? '1px solid var(--border)' : 'none' }}>
                            <strong style={{ color: 'var(--text-muted)' }}>
                              {id.type}{id.description ? ` (${id.description})` : ''}:
                            </strong>{' '}
                            <span style={{ fontFamily: 'monospace', color: 'var(--text)', fontWeight: 600 }}>{id.value}</span>
                          </div>
                        ))}
                      </div>
                    )}

                    {pressingDetail.notes && (
                      <div className="notes-panel">
                        <div className="notes-panel-title">{t('record.pressingNotes')}</div>
                        <div className="notes-panel-body">{pressingDetail.notes}</div>
                      </div>
                    )}

                    {pressingDetail.companies && pressingDetail.companies.length > 0 && (
                      <div className="card" style={{ background: 'var(--bg-input)', display: 'flex', flexDirection: 'column', gap: 5 }}>
                        <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: '#6ee7b7' }}>
                          {t('record.credits')}
                        </div>
                        {pressingDetail.companies.map((c, i) => (
                          <div key={i} style={{ fontSize: '0.82rem' }}>
                            <strong style={{ color: 'var(--text-muted)' }}>{c.role}:</strong> {c.name}
                          </div>
                        ))}
                      </div>
                    )}

                    {refImages.length > 0 && (
                      <div className="card" style={{ background: 'var(--bg-input)', display: 'flex', flexDirection: 'column', gap: 8 }}>
                        <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: 'var(--text-muted)' }}>
                          {t('record.refPhotos', { n: refImages.length })}
                        </div>
                        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(96px, 1fr))', gap: 8 }}>
                          {refImages.map((src, i) => (
                            <button
                              key={i}
                              type="button"
                              onClick={() => setRefPhotoZoom(src)}
                              style={{
                                aspectRatio: '1 / 1',
                                borderRadius: 8,
                                overflow: 'hidden',
                                border: '1px solid var(--border)',
                                background: '#000',
                                padding: 0,
                                cursor: 'zoom-in',
                              }}
                            >
                              <img src={src} alt={t('record.refPhoto', { n: i + 1 })} loading="lazy" style={{ width: '100%', height: '100%', objectFit: 'cover', display: 'block' }} />
                            </button>
                          ))}
                        </div>
                      </div>
                    )}
                  </>
                )
              })()}

              {detailTab === 'listen' && (() => {
                const q = `${item.artist} ${item.title}`.trim()
                const links = [
                  {
                    label: 'Spotify',
                    href: `https://open.spotify.com/search/${encodeURIComponent(q)}`,
                    bg: 'rgba(29, 185, 84, 0.14)',
                    border: 'rgba(29, 185, 84, 0.45)',
                    color: '#4ade80',
                  },
                  {
                    label: 'YouTube',
                    href: `https://www.youtube.com/results?search_query=${encodeURIComponent(q)}`,
                    bg: 'rgba(239, 68, 68, 0.14)',
                    border: 'rgba(239, 68, 68, 0.45)',
                    color: '#f87171',
                  },
                  {
                    label: 'YouTube Music',
                    href: `https://music.youtube.com/search?q=${encodeURIComponent(q)}`,
                    bg: 'rgba(244, 63, 94, 0.14)',
                    border: 'rgba(244, 63, 94, 0.45)',
                    color: '#fb7185',
                  },
                  {
                    label: 'Bandcamp',
                    href: `https://bandcamp.com/search?q=${encodeURIComponent(q)}&item_type=a`,
                    bg: 'rgba(56, 189, 248, 0.14)',
                    border: 'rgba(56, 189, 248, 0.45)',
                    color: '#38bdf8',
                  },
                  {
                    label: 'Apple Music',
                    href: `https://music.apple.com/search?term=${encodeURIComponent(q)}`,
                    bg: 'rgba(236, 72, 153, 0.14)',
                    border: 'rgba(236, 72, 153, 0.45)',
                    color: '#f472b6',
                  },
                ]
                return (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                    <div style={{ fontSize: '0.84rem', color: 'var(--text-muted)' }}>
                      {tn('record.listenOn', { title: <strong>{item.title}</strong> })}
                    </div>
                    <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(160px, 1fr))', gap: 10 }}>
                      {links.map((l) => (
                        <a
                          key={l.label}
                          href={safeHref(l.href)}
                          target="_blank"
                          rel="noreferrer"
                          className="btn"
                          style={{
                            background: l.bg,
                            border: `1px solid ${l.border}`,
                            color: l.color,
                            padding: '12px 14px',
                            fontSize: '0.88rem',
                            fontWeight: 700,
                            justifyContent: 'center',
                          }}
                        >
                          <Play size={15} /> {l.label}
                        </a>
                      ))}
                    </div>
                  </div>
                )
              })()}

              {detailTab === 'photos' && (
              <div className="card" style={{ background: 'var(--bg-input)', display: 'flex', flexDirection: 'column', gap: 12 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
                  <span style={{ fontSize: '0.78rem', textTransform: 'uppercase', letterSpacing: '0.05em', fontWeight: 700, color: 'var(--text-muted)' }}>
                    {t('record.photosSignatures', { n: photos.length })}
                  </span>
                  <div style={{ display: 'flex', gap: 6 }}>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      onClick={() => triggerTakePhoto(false, '')}
                    >
                      <Camera size={14} /> {t('photo.take')}
                    </button>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => {
                        setPendingIsSignature(false)
                        setPhotoCaption('')
                        galleryInputRef.current?.click()
                      }}
                    >
                      <ImagePlus size={14} /> {t('photo.upload')}
                    </button>
                  </div>
                </div>

                {photos.length > 0 ? (
                  <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(104px, 1fr))', gap: 8 }}>
                    {photos.map((p) => (
                      <button
                        key={p.id}
                        type="button"
                        onClick={() => setLightboxPhoto(p)}
                        style={{
                          position: 'relative',
                          aspectRatio: '1 / 1',
                          borderRadius: 10,
                          overflow: 'hidden',
                          border: '1px solid var(--border)',
                          background: '#000',
                        }}
                      >
                        <img
                          src={api.photoSrc(p.url)}
                          alt={p.caption || t('photo.alt')}
                          style={{ width: '100%', height: '100%', objectFit: 'cover', display: 'block' }}
                        />
                        {p.is_signature && (
                          <span
                            title={t('photo.signature')}
                            style={{
                              position: 'absolute',
                              top: 5,
                              left: 5,
                              background: 'rgba(245, 158, 11, 0.92)',
                              color: '#111',
                              fontSize: '0.62rem',
                              fontWeight: 800,
                              padding: '2px 5px',
                              borderRadius: 999,
                              display: 'inline-flex',
                              alignItems: 'center',
                              gap: 3,
                            }}
                          >
                            <PenTool size={9} /> {t('filters.signed')}
                          </span>
                        )}
                        {p.caption && (
                          <span
                            style={{
                              position: 'absolute',
                              left: 0,
                              right: 0,
                              bottom: 0,
                              background: 'rgba(0,0,0,0.72)',
                              color: '#fff',
                              fontSize: '0.68rem',
                              padding: '3px 5px',
                              whiteSpace: 'nowrap',
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                            }}
                          >
                            {p.caption}
                          </span>
                        )}
                      </button>
                    ))}
                  </div>
                ) : (
                  <div style={{ textAlign: 'center', padding: '18px 0', color: 'var(--text-dim)', fontSize: '0.84rem' }}>
                    {t('photo.none')}
                  </div>
                )}
              </div>
              )}

              {detailTab === 'tracks' && linked && (
                relDetails ? (
                  <div className="tracklist">
                    {relDetails.tracklist.map((tr, i) =>
                      tr.type_ === 'heading' ? (
                        <div key={i} style={{ fontWeight: 700, fontSize: '0.8rem', marginTop: 6 }}>{tr.title}</div>
                      ) : (
                        <div key={i} className="track-row" style={{ display: 'flex', gap: 8, fontSize: '0.86rem' }}>
                          <span style={{ width: 36, color: 'var(--text-dim)' }}>{tr.position}</span>
                          <span style={{ flex: 1 }}>{tr.title}</span>
                          <span style={{ color: 'var(--text-dim)' }}>{tr.duration}</span>
                        </div>
                      ),
                    )}
                    <DiscogsDataNotice style={{ marginTop: 8 }} href={safeHref(item.discogs_url) || `https://www.discogs.com/release/${item.discogs_release_id}`} />
                  </div>
                ) : (
                  <div style={{ textAlign: 'center', padding: '24px 0', color: 'var(--text-dim)', fontSize: '0.86rem' }}>
                    {relLoading ? t('record.loadingTracklist') : t('record.detailsStale')}
                  </div>
                )
              )}
              {detailTab === 'tracks' && !linked && (
                item.tracklist && item.tracklist.length > 0 ? (
                  hasSubAlbums ? (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                      <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
                        {(() => {
                          const allOpen = trackSections.every((s) => openSections[s])
                          return (
                            <button
                              type="button"
                              className="btn btn-secondary btn-sm"
                              style={{ padding: '3px 9px', fontSize: '0.72rem' }}
                              onClick={() => {
                                const next: Record<string, boolean> = {}
                                for (const s of trackSections) next[s] = !allOpen
                                setOpenSections(next)
                              }}
                            >
                              {allOpen ? t('record.collapseAll') : t('record.expandAll')}
                            </button>
                          )
                        })()}
                      </div>
                      {sectionSummaries.map((secSummary, secIdx) => {
                        const isOpen = Boolean(openSections[secSummary.name])
                        const secPlays = item.disc_plays?.[secSummary.name] || 0
                        const secTracks = item.tracklist.filter((tr) => effectiveSection(tr) === secSummary.name)
                        return (
                          <div
                            key={secSummary.name}
                            id={`vault-track-sec-${secIdx}`}
                            className="tracklist"
                            style={{ borderColor: isOpen ? 'rgba(245, 158, 11, 0.45)' : 'var(--border)' }}
                          >
                            <div
                              role="button"
                              tabIndex={0}
                              onClick={() =>
                                setOpenSections((prev) => ({ ...prev, [secSummary.name]: !prev[secSummary.name] }))
                              }
                              onKeyDown={(e) => {
                                if (e.key === 'Enter' || e.key === ' ') {
                                  e.preventDefault()
                                  setOpenSections((prev) => ({ ...prev, [secSummary.name]: !prev[secSummary.name] }))
                                }
                              }}
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                justifyContent: 'space-between',
                                gap: 8,
                                padding: '9px 12px',
                                background: isOpen ? 'rgba(245, 158, 11, 0.12)' : 'var(--bg-input)',
                                borderBottom: isOpen ? '1px solid var(--border)' : 'none',
                                cursor: 'pointer',
                                userSelect: 'none',
                              }}
                            >
                              <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
                                <span style={{ color: 'var(--accent)', fontSize: '0.78rem', width: 12, textAlign: 'center', flexShrink: 0 }}>
                                  {isOpen ? '▾' : '▸'}
                                </span>
                                <span style={{ fontSize: '0.84rem', fontWeight: 700, color: isOpen ? 'var(--accent)' : 'var(--text)' }}>
                                  {secSummary.name}
                                </span>
                                {secSummary.discLabel && (
                                  <span style={{ fontSize: '0.72rem', color: 'var(--text-muted)', fontWeight: 600, flexShrink: 0 }}>
                                    · {secSummary.discLabel}
                                  </span>
                                )}
                                <span style={{ fontSize: '0.74rem', color: 'var(--text-dim)', flexShrink: 0 }}>
                                  ({secSummary.trackCount})
                                </span>
                              </div>
                              <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexShrink: 0 }}>
                                {secPlays > 0 && (
                                  <span style={{ fontSize: '0.72rem', color: 'var(--accent)', fontWeight: 700 }}>
                                    {secPlays}×
                                  </span>
                                )}
                                <button
                                  type="button"
                                  className="btn btn-secondary btn-sm"
                                  disabled={loggingSpin}
                                  style={{ padding: '2px 8px', fontSize: '0.72rem' }}
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    handleLogSpin(secSummary.name)
                                  }}
                                >
                                  <Disc3 size={11} /> {t('spin.short')}
                                </button>
                              </div>
                            </div>
                            {isOpen &&
                              secTracks.map((tr, i) => (
                                <div key={i} className="track-item">
                                  <span className="track-pos">{tr.position || i + 1}</span>
                                  <span>{tr.title}</span>
                                  {tr.duration && <span className="track-dur">{tr.duration}</span>}
                                </div>
                              ))}
                          </div>
                        )
                      })}
                    </div>
                  ) : (
                    <div className="tracklist">
                      {item.tracklist.map((tr, i) => (
                        <div key={i} className="track-item">
                          <span className="track-pos">{tr.position || i + 1}</span>
                          <span>{tr.title}</span>
                          {tr.duration && <span className="track-dur">{tr.duration}</span>}
                        </div>
                      ))}
                    </div>
                  )
                ) : (
                  <div style={{ textAlign: 'center', padding: '24px 0', color: 'var(--text-dim)', fontSize: '0.86rem' }}>
                    {t('record.noTracklist')}{item.discogs_release_id ? ` ${t('record.noTracklistHint')}` : ''}
                  </div>
                )
              )}
              </div>
            </>
          ) : (
            <form id="edit-record-form" onSubmit={handleSaveEdit} style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
              {/* Circles (top of Edit when configured) */}
              {customFolders.length > 0 && (
                <div
                  className="card"
                  style={{
                    background: 'var(--bg-input)',
                    borderLeft: '3px solid #a855f7',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 8,
                  }}
                >
                  <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: '#d8b4fe' }}>
                    {t('filters.groups')}
                  </div>
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    {customFolders.map((f) => {
                      const active = folders.includes(f)
                      return (
                        <button
                          key={f}
                          type="button"
                          className="pill"
                          style={{
                            padding: '5px 11px',
                            fontSize: '0.8rem',
                            ...(active
                              ? {
                                  background: 'rgba(168, 85, 247, 0.22)',
                                  borderColor: 'rgba(192, 132, 252, 0.65)',
                                  color: '#e9d5ff',
                                  fontWeight: 700,
                                }
                              : {}),
                          }}
                          onClick={() =>
                            setFolders((prev) => (prev.includes(f) ? prev.filter((x) => x !== f) : [...prev, f]))
                          }
                        >
                          {f}
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}

              {/* Section 1: Release & Format */}
              <div
                className="card"
                style={{
                  background: 'var(--bg-input)',
                  borderLeft: '3px solid #14b8a6',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                }}
              >
                <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: '#5eead4' }}>
                  {t('record.sec.release')}
                </div>
                <div className="form-grid form-grid-2">
                  <div className="field">
                    <label>{t('field.artist')}</label>
                    <input className="input" required value={artist} onChange={(e) => setArtist(e.target.value)} />
                  </div>
                  <div className="field">
                    <label>{t('record.f.artistSort')}</label>
                    <input
                      className="input"
                      placeholder={t('record.artistSortPlaceholder')}
                      value={artistSort}
                      onChange={(e) => setArtistSort(e.target.value)}
                    />
                  </div>
                </div>
                <div className="field">
                  <label>{t('field.title')}</label>
                  <input className="input" required value={title} onChange={(e) => setTitle(e.target.value)} />
                </div>
                <div className="form-grid form-grid-3">
                  <div className="field">
                    <label>{t('record.f.mediaType')}</label>
                    <select className="select" value={mediaType} onChange={(e) => setMediaType(e.target.value as MediaType)}>
                      <option value="vinyl">{t('mediaOne.vinyl')}</option>
                      <option value="cd">CD</option>
                      <option value="cassette">{t('mediaOne.cassette')}</option>
                      <option value="other">{t('mediaOne.other')}</option>
                    </select>
                  </div>
                  <div className="field">
                    <label>{t('field.disc_count')}</label>
                    <input className="input" type="number" min={1} max={50} value={discCount} onChange={(e) => setDiscCount(e.target.value)} />
                  </div>
                  <div className="field">
                    <label>{t('record.f.formatType')}</label>
                    <select
                      className="select"
                      value={releaseFormat}
                      onChange={(e) => {
                        const val = e.target.value
                        setReleaseFormat(val)
                        if (mediaType === 'vinyl' && val === 'LP') {
                          if (!vinylSize) setVinylSize('12"')
                          if (!rpm) setRpm('33')
                        }
                      }}
                    >
                      <option value="">{t('record.unspecified')}</option>
                      <option value="LP">LP</option>
                      <option value="EP">EP</option>
                      <option value="Single">{t('fmt.single')}</option>
                      <option value="Box Set">{t('fmt.boxset')}</option>
                      <option value="Mini-Album">Mini-Album</option>
                      <option value="Album">Album</option>
                    </select>
                  </div>
                </div>
                {mediaType === 'vinyl' && (
                  <div className="form-grid form-grid-2">
                    <div className="field">
                      <label>{t('field.vinyl_size')}</label>
                      <select
                        className="select"
                        value={vinylSize}
                        onChange={(e) => {
                          const val = e.target.value
                          setVinylSize(val)
                          if (val === '7"' && !rpm) setRpm('45')
                        }}
                      >
                        <option value="">{t('record.unspecified')}</option>
                        <option value='12"'>12&quot;</option>
                        <option value='10"'>10&quot;</option>
                        <option value='7"'>7&quot;</option>
                      </select>
                    </div>
                    <div className="field">
                      <label>{t('record.f.speed')}</label>
                      <select className="select" value={rpm} onChange={(e) => setRpm(e.target.value)}>
                        <option value="">{t('record.unspecified')}</option>
                        <option value="33">33 ⅓ RPM</option>
                        <option value="45">45 RPM</option>
                        <option value="78">78 RPM</option>
                      </select>
                    </div>
                  </div>
                )}
                <div className="form-grid form-grid-2">
                  <div className="field">
                    <label>{t('field.year')}</label>
                    <input className="input" type="number" value={releaseYear} onChange={(e) => setReleaseYear(e.target.value)} />
                  </div>
                  <div className="field">
                    <label>{t('field.label')}</label>
                    <input className="input" value={label} onChange={(e) => setLabel(e.target.value)} />
                  </div>
                </div>
                {!linked && (
                  <div className="field">
                    <label>{t('field.format_details')}</label>
                    <input className="input" value={formatDetails} onChange={(e) => setFormatDetails(e.target.value)} />
                  </div>
                )}
              </div>

              {/* Section 2: Grading & Value */}
              <div
                className="card"
                style={{
                  background: 'var(--bg-input)',
                  borderLeft: '3px solid #10b981',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                }}
              >
                <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: '#6ee7b7' }}>
                  {t('record.sec.grading')}
                </div>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                  {(() => {
                    const gradePalette: Record<string, { background: string; border: string; color: string }> = {
                      M: { background: 'rgba(16, 185, 129, 0.22)', border: '1px solid #34d399', color: '#6ee7b7' },
                      NM: { background: 'rgba(34, 197, 94, 0.2)', border: '1px solid #4ade80', color: '#86efac' },
                      'VG+': { background: 'rgba(132, 204, 22, 0.2)', border: '1px solid #a3e635', color: '#bef264' },
                      VG: { background: 'rgba(234, 179, 8, 0.2)', border: '1px solid #facc15', color: '#fde047' },
                      'G+': { background: 'rgba(245, 158, 11, 0.2)', border: '1px solid #fbbf24', color: '#fcd34d' },
                      G: { background: 'rgba(249, 115, 22, 0.2)', border: '1px solid #fb923c', color: '#fdba74' },
                      F: { background: 'rgba(239, 68, 68, 0.2)', border: '1px solid #f87171', color: '#fca5a5' },
                      P: { background: 'rgba(220, 38, 38, 0.24)', border: '1px solid #ef4444', color: '#f87171' },
                    }
                    const renderGradePills = (labelText: string, value: string, onChange: (v: string) => void) => (
                      <div className="field">
                        <label>
                          {labelText}{' '}
                          <span style={{ color: 'var(--text-dim)', fontWeight: 400 }}>
                            — {value ? CONDITION_LABELS[value] || value : t('record.notGraded')}
                          </span>
                        </label>
                        <div style={{ display: 'flex', gap: 5, flexWrap: 'wrap' }}>
                          {CONDITIONS.map((c) => {
                            const active = value === c
                            return (
                              <button
                                key={c}
                                type="button"
                                title={CONDITION_LABELS[c]}
                                className="pill"
                                style={{
                                  padding: '5px 10px',
                                  fontSize: '0.78rem',
                                  fontWeight: active ? 800 : 500,
                                  ...(active ? gradePalette[c] : {}),
                                }}
                                onClick={() => onChange(active ? '' : c)}
                              >
                                {c}
                              </button>
                            )
                          })}
                        </div>
                      </div>
                    )
                    if (linked && (mediaEditable || sleeveEditable)) {
                      return (
                        <>
                          <div style={{ fontSize: '0.76rem', color: 'var(--text-muted)' }}>
                            <span className="pill" style={{ fontSize: '0.7rem', padding: '1px 8px' }}>{t('record.fromDiscogs')}</span> {toDiscogsHint}
                          </div>
                          {mediaEditable ? (
                            <>
                              {renderGradePills(t('field.media_condition'), mediaCondition, setMediaCondition)}
                              {rawMedia && !mediaCondition && <div data-testid="raw-media" style={{ fontSize: '0.76rem', color: 'var(--text-muted)' }}>{t('record.discogsRaw', { v: rawMedia })}</div>}
                            </>
                          ) : (
                            <div style={{ fontSize: '0.86rem' }}>{t('sync.cond.media', { v: mediaCondition || rawMedia || '—' })}</div>
                          )}
                          {sleeveEditable ? (
                            <>
                              {renderGradePills(t('field.sleeve_condition'), sleeveCondition, setSleeveCondition)}
                              {rawSleeve && !sleeveCondition && <div data-testid="raw-sleeve" style={{ fontSize: '0.76rem', color: 'var(--text-muted)' }}>{t('record.discogsRaw', { v: rawSleeve })}</div>}
                            </>
                          ) : (
                            <div style={{ fontSize: '0.86rem' }}>{t('sync.cond.sleeve', { v: sleeveCondition || rawSleeve || '—' })}</div>
                          )}
                        </>
                      )
                    }
                    if (linked) {
                      return (
                        <div className="field">
                          <label>
                            {t('record.condition')} <span className="pill" style={{ fontSize: '0.7rem', padding: '1px 8px' }}>{t('record.fromDiscogs')}</span>
                          </label>
                          <div style={{ fontSize: '0.86rem' }}>
                            {t('sync.cond.media', { v: mediaCondition || rawMedia || '—' })} · {t('sync.cond.sleeve', { v: sleeveCondition || rawSleeve || '—' })}
                          </div>
                          <div style={{ fontSize: '0.76rem', color: 'var(--text-muted)' }}>
                            {t('record.conditionReadOnly')}
                          </div>
                        </div>
                      )
                    }
                    return (
                      <>
                        {renderGradePills(t('field.media_condition'), mediaCondition, setMediaCondition)}
                        {renderGradePills(t('field.sleeve_condition'), sleeveCondition, setSleeveCondition)}
                      </>
                    )
                  })()}
                </div>
                <div className="form-grid form-grid-2">
                  <div className="field">
                    <label>{t('record.f.pricePaid', { cur: currencySymbol(item.purchase_currency) })}</label>
                    <input className="input" type="number" step="0.01" placeholder={`${currencySymbol(item.purchase_currency)}0.00`} value={purchasePrice} onChange={(e) => setPurchasePrice(e.target.value)} />
                  </div>
                  <div className="field">
                    <label>{t('record.f.estValue', { cur: currencySymbol(item.value_currency) })}</label>
                    <input
                      className="input"
                      type="number"
                      step="0.01"
                      placeholder={`${currencySymbol(item.value_currency)}0.00`}
                      value={estimatedValue}
                      onChange={(e) => {
                        setEstimatedValue(e.target.value)
                        if (e.target.value.trim() !== '') setLockValue(true)
                      }}
                    />
                  </div>
                </div>
                <label className="checkbox-row">
                  <input type="checkbox" checked={lockValue} onChange={(e) => setLockValue(e.target.checked)} />
                  <span>{t('record.lockValue')}</span>
                </label>
                <div className="form-grid form-grid-2">
                  <div className="field">
                    <label>{t('record.f.boughtFromLabel')}</label>
                    <input className="input" placeholder={t('record.boughtFromPlaceholder')} value={purchaseSource} onChange={(e) => setPurchaseSource(e.target.value)} />
                  </div>
                  <div className="field">
                    <label>{t('record.f.locationLabel')}</label>
                    <LocationPicker value={shelfLocation} onChange={setShelfLocation} />
                  </div>
                </div>
              </div>

              {/* Eigene Felder (nur in aside) */}
              <CustomFieldInputs
                fields={customFields}
                initial={customInitial}
                draft={customDraft}
                onChange={(id, v) => setCustomDraft((d) => ({ ...d, [id]: v }))}
              />

              {/* Section 3: Signed */}
              <div
                className="card"
                style={{
                  background: 'var(--bg-input)',
                  borderLeft: '3px solid #f59e0b',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                }}
              >
                <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: '#fcd34d' }}>
                  {t('filters.signed')}
                </div>
                <label className="checkbox-row">
                  <input type="checkbox" checked={isSigned} onChange={(e) => setIsSigned(e.target.checked)} />
                  <span style={{ fontWeight: 600 }}>{t('record.signedByArtist')}</span>
                </label>
                {isSigned && (
                  <>
                    <div className="field">
                      <label>{t('record.f.signedBy')}</label>
                      <input
                        className="input"
                        placeholder={t('record.signedByPlaceholder')}
                        value={signedBy}
                        onChange={(e) => setSignedBy(e.target.value)}
                      />
                    </div>
                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8, paddingTop: 2 }}>
                      <span style={{ fontSize: '0.78rem', color: 'var(--text-muted)' }}>
                        {signaturePhotos.length > 0 ? t('record.signaturePhotosN', { n: signaturePhotos.length }) : t('record.signaturePhoto')}
                      </span>
                      <div style={{ display: 'flex', gap: 6 }}>
                        <button
                          type="button"
                          className="btn btn-sm"
                          style={{
                            background: 'rgba(245, 158, 11, 0.16)',
                            border: '1px solid rgba(245, 158, 11, 0.45)',
                            color: '#fcd34d',
                          }}
                          onClick={() =>
                            triggerTakePhoto(
                              true,
                              signedBy.trim() ? t('photo.signedBy', { v: signedBy.trim() }) : t('photo.signedSleeve')
                            )
                          }
                        >
                          <Camera size={14} /> {t('photo.take')}
                        </button>
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          onClick={() => {
                            setPendingIsSignature(true)
                            setPhotoCaption(signedBy.trim() ? t('photo.signedBy', { v: signedBy.trim() }) : t('photo.signedSleeve'))
                            galleryInputRef.current?.click()
                          }}
                        >
                          <ImagePlus size={14} /> {t('photo.upload')}
                        </button>
                      </div>
                    </div>
                    {signaturePhotos.length > 0 && (
                      <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                        {signaturePhotos.map((p) => (
                          <button
                            key={p.id}
                            type="button"
                            onClick={() => setLightboxPhoto(p)}
                            title={p.caption || t('record.viewSignature')}
                            style={{
                              width: 52,
                              height: 52,
                              borderRadius: 8,
                              overflow: 'hidden',
                              border: '1px solid rgba(245, 158, 11, 0.45)',
                              padding: 0,
                              background: '#000',
                              flexShrink: 0,
                            }}
                          >
                            <img
                              src={api.photoSrc(p.url)}
                              alt={p.caption || t('photo.signature')}
                              style={{ width: '100%', height: '100%', objectFit: 'cover', display: 'block' }}
                            />
                          </button>
                        ))}
                      </div>
                    )}
                  </>
                )}
              </div>

              {/* Section 4: Notes */}
              <div
                className="card"
                style={{
                  background: 'var(--bg-input)',
                  borderLeft: '3px solid #38bdf8',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                }}
              >
                <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: '#7dd3fc' }}>
                  {t('field.notes')}
                </div>
                <div className="field">
                  {linked && notesEditable && (
                    <div style={{ fontSize: '0.76rem', color: 'var(--text-muted)' }}>
                      <span className="pill" style={{ fontSize: '0.7rem', padding: '1px 8px' }}>{t('record.fromDiscogs')}</span> {toDiscogsHint}
                    </div>
                  )}
                  {linked && !notesEditable && (
                    <label>
                      <span className="pill" style={{ fontSize: '0.7rem', padding: '1px 8px' }}>{t('record.fromDiscogs')}</span> {t('record.readOnly')}
                    </label>
                  )}
                  <textarea
                    className="textarea"
                    placeholder={t('record.notesPlaceholder')}
                    value={notes}
                    readOnly={!notesEditable}
                    style={!notesEditable ? { opacity: 0.7 } : undefined}
                    onChange={(e) => setNotes(e.target.value)}
                  />
                </div>
              </div>

              {/* Section 4: Pressing & Tags */}
              <div
                className="card"
                style={{
                  background: 'var(--bg-input)',
                  borderLeft: '3px solid #818cf8',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                }}
              >
                <div style={{ fontSize: '0.76rem', fontWeight: 800, textTransform: 'uppercase', letterSpacing: '0.06em', color: '#c7d2fe' }}>
                  {t('record.sec.pressing')}
                </div>
                <div className="form-grid form-grid-3">
                  <div className="field">
                    <label>{t('field.catalog_number')}</label>
                    <input
                      className="input"
                      autoCapitalize="characters"
                      autoCorrect="off"
                      spellCheck={false}
                      value={catalogNumber}
                      onChange={(e) => setCatalogNumber(e.target.value.toUpperCase())}
                    />
                  </div>
                  <div className="field">
                    <label>{t('record.f.matrixLabel')}</label>
                    <input
                      className="input"
                      autoCapitalize="characters"
                      autoCorrect="off"
                      spellCheck={false}
                      value={matrixRunout}
                      onChange={(e) => setMatrixRunout(e.target.value.toUpperCase())}
                    />
                  </div>
                  <div className="field">
                    <label>{t('record.f.barcodeLabel')}</label>
                    <input className="input" value={barcode} onChange={(e) => setBarcode(e.target.value)} />
                  </div>
                </div>
                <div className="form-grid form-grid-2">
                  <div className="field">
                    <label>{t('record.f.genres')}</label>
                    <input className="input" placeholder={t('record.genresPlaceholder')} value={genresText} onChange={(e) => setGenresText(e.target.value)} />
                  </div>
                  <div className="field">
                    <label>{t('record.f.styles')}</label>
                    <input className="input" placeholder={t('record.stylesPlaceholder')} value={stylesText} onChange={(e) => setStylesText(e.target.value)} />
                  </div>
                </div>
              </div>
            </form>
          )}
        </div>

        {switching && (
          <div
            style={{
              flexShrink: 0,
              padding: '10px 16px',
              borderTop: '1px solid var(--border)',
              display: 'flex',
              gap: 10,
              justifyContent: switchDetail ? 'space-between' : 'flex-end',
              alignItems: 'center',
              background: 'var(--bg-elevated)',
            }}
          >
            {switchDetail ? (
              <>
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={() => setSwitchDetail(null)}
                >
                  <ArrowLeft size={14} /> {t('record.backToList')}
                </button>
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={switchSaving}
                  onClick={handleConfirmSwitch}
                >
                  <Check size={15} /> {switchSaving ? t('record.switching') : t('record.confirmSwitch')}
                </button>
              </>
            ) : (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => {
                  setSwitchDetail(null)
                  setSwitching(false)
                }}
              >
                {t('common.cancel')}
              </button>
            )}
          </div>
        )}

        {editing && (
          <div style={{ flexShrink: 0, borderTop: '1px solid var(--border)', background: 'var(--bg-elevated)' }}>
            {fieldConflict && (
              <div data-testid="field-conflict" style={{ padding: '10px 16px 0', display: 'flex', flexDirection: 'column', gap: 8, maxHeight: '40vh', overflowY: 'auto' }}>
                <strong style={{ fontSize: '0.84rem' }}>{t('record.conflict.title')}</strong>
                {(Object.keys(fieldConflict) as Array<keyof DiscogsEditBase>).map((key) => {
                  const mine = key === 'media_condition' ? mediaCondition : key === 'sleeve_condition' ? sleeveCondition : notes.trim()
                  return (
                    <div key={key} data-testid={`field-conflict-${key}`} className="card" style={{ padding: 10, display: 'flex', flexDirection: 'column', gap: 6, fontSize: '0.82rem' }}>
                      <strong>{t(`field.${key}`)}</strong>
                      <div style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{t('record.conflict.mine', { v: mine || '—' })}</div>
                      <div style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{t('record.conflict.current', { v: fieldConflict[key] || '—' })}</div>
                      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                        <button className="btn btn-secondary btn-sm" type="button" onClick={() => resolveFieldConflict(key, false)}>
                          {t('record.conflict.keepMine')}
                        </button>
                        <button className="btn btn-secondary btn-sm" type="button" onClick={() => resolveFieldConflict(key, true)}>
                          {t('record.conflict.takeCurrent')}
                        </button>
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
            <div style={{ padding: '10px 16px', display: 'flex', gap: 10, justifyContent: 'flex-end', alignItems: 'center' }}>
              <button className="btn btn-secondary btn-sm" type="button" onClick={() => setEditing(false)}>
                {t('common.cancel')}
              </button>
              <button className="btn btn-primary btn-sm" type="submit" form="edit-record-form" disabled={saving || !!fieldConflict}>
                <Check size={14} /> {saving ? t('common.saving') : t('common.save')}
              </button>
            </div>
          </div>
        )}

        {!switching && !editing && (
          <div className="detail-footer">
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
              {item.discogs_release_id && (
                <button className="btn btn-primary btn-sm" disabled={refreshing} onClick={handleRefreshValue}>
                  <RefreshCw size={14} /> {refreshing ? t('record.refreshing') : t('record.refreshValue')}
                </button>
              )}
              {!linked && (
                <button className="btn btn-secondary btn-sm" onClick={openSwitchPressing}>
                  <ArrowLeftRight size={14} /> {t('record.switchPressing')}
                </button>
              )}
              <button className="btn btn-secondary btn-sm" onClick={startEdit}>
                <Pencil size={14} /> {t('common.edit')}
              </button>
            </div>

            {linked && discogsMeta?.writeMode !== 'on' && discogsMeta?.writeMode !== 'dry-run' ? (
              <span style={{ fontSize: '0.74rem', color: 'var(--text-muted)' }}>{t('record.linkedNoDelete')}</span>
            ) : linked ? (
              <button className="btn btn-danger btn-sm" onClick={handleDelete}>
                <Trash2 size={14} /> {t('record.deleteHereAndDiscogs')}
              </button>
            ) : !confirmDelete ? (
              <button className="btn btn-danger btn-sm" onClick={() => setConfirmDelete(true)}>
                <Trash2 size={14} /> {t('common.delete')}
              </button>
            ) : (
              <div style={{ display: 'flex', gap: 6 }}>
                <button className="btn btn-danger btn-sm" onClick={handleDelete}>
                  {t('common.confirm')}
                </button>
                <button className="btn btn-secondary btn-sm" onClick={() => setConfirmDelete(false)}>
                  {t('common.cancel')}
                </button>
              </div>
            )}
          </div>
        )}

        <input
          ref={cameraInputRef}
          type="file"
          accept="image/*"
          capture="environment"
          style={{ display: 'none' }}
          onClick={(e) => e.stopPropagation()}
          onChange={handleFileSelected}
        />
        <input
          ref={galleryInputRef}
          type="file"
          accept="image/*"
          style={{ display: 'none' }}
          onClick={(e) => e.stopPropagation()}
          onChange={handleFileSelected}
        />
      </div>


      {cameraOpen && (
        <CameraCaptureModal
          onCancel={() => setCameraOpen(false)}
          onUseSystemCamera={() => {
            setCameraOpen(false)
            cameraInputRef.current?.click()
          }}
          onCapture={(file) => {
            setCameraOpen(false)
            setPendingPhotoFile(file)
          }}
        />
      )}

      {pendingPhotoFile && (
        <PhotoCropModal
          file={pendingPhotoFile}
          initialCaption={photoCaption}
          onCancel={() => setPendingPhotoFile(null)}
          onConfirm={handleCroppedUpload}
        />
      )}

      {refPhotoZoom && (
        <div
          className="modal-backdrop"
          style={{ zIndex: 90, alignItems: 'center', padding: 16 }}
          onClick={(e) => {
            e.stopPropagation()
            setRefPhotoZoom(null)
          }}
        >
          <div
            style={{
              maxWidth: 720,
              width: '100%',
              background: 'var(--bg-elevated)',
              border: '1px solid var(--border)',
              borderRadius: 16,
              overflow: 'hidden',
              display: 'flex',
              flexDirection: 'column',
            }}
            onClick={(e) => e.stopPropagation()}
          >
            <img
              src={refPhotoZoom}
              alt={t('record.refPhoto', { n: '' })}
              style={{ width: '100%', maxHeight: '78dvh', objectFit: 'contain', background: '#000' }}
            />
            <div style={{ padding: '10px 16px', display: 'flex', justifyContent: 'flex-end' }}>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setRefPhotoZoom(null)}>
                {t('common.close')}
              </button>
            </div>
          </div>
        </div>
      )}

      {coverZoomOpen && (item.cover_url || item.thumb_url) && (
        <div
          className="modal-backdrop"
          style={{ zIndex: 80, alignItems: 'center', padding: 16 }}
          onClick={(e) => {
            e.stopPropagation()
            setCoverZoomOpen(false)
          }}
        >
          <div
            style={{
              maxWidth: 680,
              width: '100%',
              background: 'var(--bg-elevated)',
              border: '1px solid var(--border)',
              borderRadius: 16,
              overflow: 'hidden',
              display: 'flex',
              flexDirection: 'column',
            }}
            onClick={(e) => e.stopPropagation()}
          >
            <img
              src={item.cover_url || item.thumb_url}
              alt={item.title}
              style={{ width: '100%', maxHeight: '76dvh', objectFit: 'contain', background: '#000' }}
            />
            <div style={{ padding: '12px 16px', display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10 }}>
              <div style={{ minWidth: 0 }}>
                <div style={{ fontWeight: 700, fontSize: '0.94rem' }}>{item.title}</div>
                <div style={{ fontSize: '0.82rem', color: 'var(--text-muted)' }}>{item.artist}</div>
              </div>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setCoverZoomOpen(false)}
              >
                {t('common.close')}
              </button>
            </div>
          </div>
        </div>
      )}

      {lightboxPhoto && (
        <div
          className="modal-backdrop"
          style={{ zIndex: 80, alignItems: 'center', padding: 16 }}
          onClick={(e) => {
            e.stopPropagation()
            setLightboxPhoto(null)
            setEditingPhotoNote(false)
          }}
        >
          <div
            style={{
              maxWidth: 720,
              width: '100%',
              maxHeight: '90dvh',
              background: 'var(--bg-elevated)',
              border: '1px solid var(--border)',
              borderRadius: 16,
              overflow: 'hidden',
              display: 'flex',
              flexDirection: 'column',
            }}
            onClick={(e) => e.stopPropagation()}
          >
            <img
              src={api.photoSrc(lightboxPhoto.url)}
              alt={lightboxPhoto.caption || t('photo.alt')}
              style={{ width: '100%', minHeight: 0, maxHeight: '60dvh', objectFit: 'contain', background: '#000', flexShrink: 1 }}
            />
            {editingPhotoNote ? (
              <form
                onSubmit={handleSavePhotoNote}
                style={{ padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 10, flexShrink: 0, borderTop: '1px solid var(--border)' }}
              >
                <textarea
                  className="textarea"
                  autoFocus
                  rows={2}
                  maxLength={200}
                  placeholder={t('photo.notePlaceholder')}
                  value={lightboxNoteDraft}
                  onChange={(e) => setLightboxNoteDraft(e.target.value)}
                  style={{ width: '100%', minHeight: 58 }}
                />
                <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => setEditingPhotoNote(false)}
                  >
                    {t('common.cancel')}
                  </button>
                  <button type="submit" className="btn btn-primary btn-sm" disabled={savingPhotoNote}>
                    <Check size={14} /> {savingPhotoNote ? t('common.saving') : t('common.save')}
                  </button>
                </div>
              </form>
            ) : (
              <div style={{ padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 10, flexShrink: 0, borderTop: '1px solid var(--border)' }}>
                <div
                  style={{
                    fontSize: '0.9rem',
                    lineHeight: 1.45,
                    color: lightboxPhoto.caption ? 'var(--text)' : 'var(--text-dim)',
                    whiteSpace: 'pre-wrap',
                    wordBreak: 'break-word',
                    maxHeight: '22dvh',
                    overflowY: 'auto',
                  }}
                >
                  {lightboxPhoto.caption || t('photo.noNote')}
                </div>
                <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', justifyContent: 'flex-end' }}>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    style={
                      lightboxPhoto.is_signature
                        ? {
                            background: 'rgba(245, 158, 11, 0.18)',
                            borderColor: 'rgba(245, 158, 11, 0.5)',
                            color: '#fcd34d',
                          }
                        : undefined
                    }
                    onClick={() => handleTogglePhotoSignature(lightboxPhoto)}
                  >
                    <PenTool size={14} /> {lightboxPhoto.is_signature ? t('photo.signature') : t('photo.markSignature')}
                  </button>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => {
                      setLightboxNoteDraft(lightboxPhoto.caption || '')
                      setEditingPhotoNote(true)
                    }}
                  >
                    <Pencil size={14} /> {lightboxPhoto.caption ? t('photo.editNote') : t('photo.addNote')}
                  </button>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    onClick={() => handleDeletePhoto(lightboxPhoto.id)}
                  >
                    <Trash2 size={14} /> {t('common.delete')}
                  </button>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => {
                      setLightboxPhoto(null)
                      setEditingPhotoNote(false)
                    }}
                  >
                    {t('common.close')}
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
