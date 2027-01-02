import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowUpDown,
  Copy,
  Disc3,
  Download,
  Heart,
  Images,
  Layers,
  LayoutGrid,
  Library,
  List,
  ListMusic,
  MapPin,
  Pencil,
  PenTool,
  Plus,
  ScanBarcode,
  Search,
  Settings,
  Shield,
  Shuffle,
  SlidersHorizontal,
  Sparkles,
  TrendingUp,
  X,
} from 'lucide-react'
import { api, ApiError, type CustomUndoChange } from './api'
import { formatBadge, formatMoney, variantLabel, type CollectionItem, type Playlist, type PortfolioStats, type User, type WantlistItem } from './types'
import { applyVaultFilter, countDrawerFilters, EMPTY_FILTER, extractFilterFacets, missingCustomRules, type CustomFilterRule, type VaultFilter } from './filters'
import { useCustomFields } from './customFields'
import { CustomFilterSection, customRuleLabel } from './components/CustomFilters'
import { AuthView } from './components/AuthView'
import { AddRecordModal } from './components/AddRecordModal'
import { RecordDetailModal } from './components/RecordDetailModal'
import { PortfolioView } from './components/PortfolioView'
import { SettingsView } from './components/SettingsView'
import { AdminView } from './components/AdminView'
import { CoverWallModal } from './components/CoverWallModal'
import { FilterChip } from './components/FilterChip'
import { BulkEditModal } from './components/BulkEditModal'
import { PlaylistModal } from './components/PlaylistModal'
import { WantlistView } from './components/WantlistView'
import { albumKey, discogsStatusLabel, groupByAlbum, groupSummary, locationsText, versionLabel } from './versions'
import { getLocale, isLocale, setLocale, t, tp, useI18n } from './i18n'
import { DiscogsDataNotice } from './components/DiscogsAttribution'
import { WriteStatePill } from './components/DiscogsValues'
import { useOutboxItems, type WriteState } from './outbox'

type ViewTab = 'collection' | 'wantlist' | 'portfolio' | 'settings' | 'admin'

export function App() {
  return <AuthenticatedApp />
}

const PREFS_KEY = 'vv_view_prefs'

function loadPrefs(): {
  mediaFilter: string
  vinylFormat: string
  genreFilter: string
  selectedCircles: string[]
  circleMatchMode: 'any' | 'all'
  signedOnly: boolean
  sortBy: string
  viewMode: 'grid' | 'list'
} {
  try {
    const raw = localStorage.getItem(PREFS_KEY)
    if (raw) {
      const p = JSON.parse(raw)
      return {
        mediaFilter: typeof p.mediaFilter === 'string' ? p.mediaFilter : 'all',
        vinylFormat: typeof p.vinylFormat === 'string' ? p.vinylFormat : 'all',
        genreFilter: typeof p.genreFilter === 'string' ? p.genreFilter : 'all',
        selectedCircles: Array.isArray(p.selectedCircles) ? p.selectedCircles.filter((x: unknown) => typeof x === 'string') : [],
        circleMatchMode: p.circleMatchMode === 'all' ? 'all' : 'any',
        signedOnly: Boolean(p.signedOnly),
        sortBy: typeof p.sortBy === 'string' ? p.sortBy : 'artist_asc',
        viewMode: p.viewMode === 'list' ? 'list' : 'grid',
      }
    }
  } catch {
    // ignore storage errors
  }
  return {
    mediaFilter: 'all',
    vinylFormat: 'all',
    genreFilter: 'all',
    selectedCircles: [],
    circleMatchMode: 'any',
    signedOnly: false,
    sortBy: 'artist_asc',
    viewMode: 'grid',
  }
}

// Schlüssel der serverseitigen Abfrage der Liste (Suche und Filter, ohne Sortierung)
function listKey(q: string, media: string, vinylFormat: string, genre: string, signed: boolean): string {
  return JSON.stringify([q, media, vinylFormat, genre, signed])
}

function AuthenticatedApp() {
  // Sprachwechsel rendert die ganze App neu (ohne Neuladen)
  useI18n()
  const [initialPrefs] = useState(loadPrefs)
  const [user, setUser] = useState<User | null>(null)
  const [booting, setBooting] = useState(true)

  const [activeTab, setActiveTab] = useState<ViewTab>('collection')
  const [items, setItems] = useState<CollectionItem[]>([])
  // Zu welcher Abfrage (Suche und serverseitige Filter) die angezeigte Liste
  // gehört und welche Art Treffer sie zeigt
  const [listResult, setListResult] = useState<{ key: string | null; mode: 'exact' | 'fuzzy' }>({ key: null, mode: 'exact' })
  // Letztes Laden der Liste fehlgeschlagen (Server nicht erreichbar)
  const [listLoadFailed, setListLoadFailed] = useState(false)
  const listRequestSeq = useRef(0)
  const [allItems, setAllItems] = useState<CollectionItem[]>([])
  const [wantlistItems, setWantlistItems] = useState<WantlistItem[]>([])
  const [playlists, setPlaylists] = useState<Playlist[]>([])
  const [activePlaylistId, setActivePlaylistId] = useState<string | null>(null)
  const [playlistModal, setPlaylistModal] = useState<{
    open: boolean
    editing?: Playlist | null
    initialMode?: 'manual' | 'smart'
  }>({ open: false })
  const [stats, setStats] = useState<PortfolioStats | null>(null)
  const [loadingList, setLoadingList] = useState(false)

  const [searchQ, setSearchQ] = useState('')
  const [mediaFilter, setMediaFilter] = useState(initialPrefs.mediaFilter)
  const [vinylFormat, setVinylFormat] = useState(initialPrefs.vinylFormat)
  const [genreFilter, setGenreFilter] = useState(initialPrefs.genreFilter)
  const [selectedCircles, setSelectedCircles] = useState<string[]>(initialPrefs.selectedCircles)
  const [circleMatchMode, setCircleMatchMode] = useState<'any' | 'all'>(initialPrefs.circleMatchMode)
  const [signedOnly, setSignedOnly] = useState(initialPrefs.signedOnly)
  const [duplicatesOnly, setDuplicatesOnly] = useState(false)
  const [neverSpunOnly, setNeverSpunOnly] = useState(false)
  const [locationFilter, setLocationFilter] = useState<string>('all')
  const [artistFilter, setArtistFilter] = useState<string>('all')
  const [labelFilter, setLabelFilter] = useState<string>('all')
  const [countryFilter, setCountryFilter] = useState<string>('all')
  const [decadeFilter, setDecadeFilter] = useState<string>('all')
  const [minGradeFilter, setMinGradeFilter] = useState<string>('all')
  // Filter auf eigene Felder (nicht gemerkt; gespeichert nur in Smart-Playlists)
  const [customRules, setCustomRules] = useState<CustomFilterRule[]>([])
  const customFieldList = useCustomFields()
  const customFields = customFieldList.fields
  // „Rückgängig“ nach der Mehrfachbearbeitung eigener Felder
  const [bulkUndo, setBulkUndo] = useState<{ changes: CustomUndoChange[]; n: number } | null>(null)
  const [filtersOpen, setFiltersOpen] = useState(false)
  // „Gleiche Alben zusammenfassen“: standardmäßig aus, auf dem Gerät gemerkt
  const [combineAlbums, setCombineAlbums] = useState<boolean>(() => {
    try {
      return localStorage.getItem('aside.combineAlbums') === '1'
    } catch {
      return false
    }
  })
  useEffect(() => {
    try {
      localStorage.setItem('aside.combineAlbums', combineAlbums ? '1' : '0')
    } catch {
      // ignore
    }
  }, [combineAlbums])
  const [sortBy, setSortBy] = useState(initialPrefs.sortBy)
  const [viewMode, setViewMode] = useState<'grid' | 'list'>(initialPrefs.viewMode)
  const [renderLimit, setRenderLimit] = useState(60)
  const loadMoreRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    try {
      localStorage.setItem(
        PREFS_KEY,
        JSON.stringify({ mediaFilter, vinylFormat, genreFilter, selectedCircles, circleMatchMode, signedOnly, sortBy, viewMode })
      )
    } catch {
      // ignore storage errors
    }
  }, [mediaFilter, vinylFormat, genreFilter, selectedCircles, circleMatchMode, signedOnly, sortBy, viewMode])

  const [addModalTab, setAddModalTab] = useState<'scan' | 'code' | 'manual' | null>(null)
  const [selectedItem, setSelectedItem] = useState<CollectionItem | null>(null)
  const [openSelectedInEdit, setOpenSelectedInEdit] = useState(false)
  const [stackChooser, setStackChooser] = useState<CollectionItem[] | null>(null)
  const [coverWallOpen, setCoverWallOpen] = useState(false)
  const [bulkEditOpen, setBulkEditOpen] = useState(false)
  const [installPrompt, setInstallPrompt] = useState<{ prompt: () => Promise<void>; userChoice: Promise<{ outcome: string }> } | null>(null)
  // Token zum Zurücksetzen einmal lesen und sofort aus der Adresszeile
  // entfernen (Verlauf, Lesezeichen, Weitergabe).
  const [resetToken, setResetToken] = useState<string | null>(() => {
    const url = new URL(window.location.href)
    const tok = url.searchParams.get('reset_token')
    if (tok) {
      url.searchParams.delete('reset_token')
      window.history.replaceState({}, '', url.pathname + url.search + url.hash)
    }
    return tok
  })
  const [toast, setToast] = useState<string | null>(null)

  useEffect(() => {
    const handler = (e: Event) => {
      e.preventDefault()
      setInstallPrompt(e as unknown as { prompt: () => Promise<void>; userChoice: Promise<{ outcome: string }> })
    }
    const installedHandler = () => setInstallPrompt(null)
    window.addEventListener('beforeinstallprompt', handler)
    window.addEventListener('appinstalled', installedHandler)
    return () => {
      window.removeEventListener('beforeinstallprompt', handler)
      window.removeEventListener('appinstalled', installedHandler)
    }
  }, [])

  // Status je Platte in der Warteschlange zu Discogs (wartet, Fehler)
  const writeStates = useOutboxItems()
  const groupWriteState = (group: CollectionItem[]): WriteState | undefined => {
    const states = group.map((g) => writeStates[g.id]).filter(Boolean)
    return states.includes('failed') ? 'failed' : states[0]
  }
  const dupMap = useMemo(() => {
    const source = allItems.length > 0 ? allItems : items
    const map = new Map<string, { kind: 'copy' | 'pressing'; index: number; total: number }>()

    const byRelease = new Map<number, CollectionItem[]>()
    const byAlbum = new Map<string, CollectionItem[]>()

    for (const it of source) {
      if (it.discogs_release_id && it.discogs_release_id > 0) {
        const arr = byRelease.get(it.discogs_release_id) || []
        arr.push(it)
        byRelease.set(it.discogs_release_id, arr)
      }
      const albumKey =
        it.discogs_master_id && it.discogs_master_id > 0
          ? `m:${it.discogs_master_id}`
          : `t:${(it.artist || '').trim().toLowerCase()}::${(it.title || '').trim().toLowerCase()}`
      const aArr = byAlbum.get(albumKey) || []
      aArr.push(it)
      byAlbum.set(albumKey, aArr)
    }

    for (const group of byRelease.values()) {
      if (group.length > 1) {
        const sorted = [...group].sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id))
        sorted.forEach((it, idx) => {
          map.set(it.id, { kind: 'copy', index: idx + 1, total: sorted.length })
        })
      }
    }

    for (const group of byAlbum.values()) {
      if (group.length > 1) {
        const sorted = [...group].sort((a, b) => (a.release_year || 9999) - (b.release_year || 9999) || a.created_at.localeCompare(b.created_at))
        sorted.forEach((it, idx) => {
          if (!map.has(it.id)) {
            map.set(it.id, { kind: 'pressing', index: idx + 1, total: sorted.length })
          }
        })
      }
    }

    return map
  }, [allItems, items])

  const dupCount = useMemo(() => {
    const source = allItems.length > 0 ? allItems : items
    const groupCounts = new Map<string, number>()
    for (const it of source) {
      const key =
        it.discogs_master_id && it.discogs_master_id > 0
          ? `m:${it.discogs_master_id}`
          : it.discogs_release_id && it.discogs_release_id > 0
            ? `r:${it.discogs_release_id}`
            : `t:${(it.artist || '').trim().toLowerCase()}::${(it.title || '').trim().toLowerCase()}`
      groupCounts.set(key, (groupCounts.get(key) || 0) + 1)
    }
    let groups = 0
    for (const c of groupCounts.values()) {
      if (c > 1) groups++
    }
    return groups
  }, [allItems, items])
  const filterCounts = useMemo(() => {
    const source = allItems.length > 0 ? allItems : items
    const counts = { all: source.length, vinyl: 0, cd: 0, cassette: 0, other: 0, signed: 0, neverSpun: 0 }
    for (const it of source) {
      if (it.media_type === 'vinyl') counts.vinyl++
      else if (it.media_type === 'cd') counts.cd++
      else if (it.media_type === 'cassette') counts.cassette++
      else counts.other++
      if (it.is_signed) counts.signed++
      if (!it.play_count || it.play_count === 0) counts.neverSpun++
    }
    return counts
  }, [allItems, items])

  const facets = useMemo(
    () => extractFilterFacets(allItems.length > 0 ? allItems : items),
    [allItems, items]
  )

  const currentFilter = useMemo<VaultFilter>(
    () => ({
      q: searchQ,
      media: mediaFilter,
      vinylFormat,
      artist: artistFilter,
      genre: genreFilter,
      label: labelFilter,
      country: countryFilter,
      decade: decadeFilter,
      minGrade: minGradeFilter,
      location: locationFilter,
      circles: selectedCircles,
      circleMatchMode,
      signedOnly,
      neverSpunOnly,
      duplicatesOnly,
      custom: customRules,
    }),
    [
      searchQ,
      mediaFilter,
      vinylFormat,
      artistFilter,
      genreFilter,
      labelFilter,
      countryFilter,
      decadeFilter,
      minGradeFilter,
      locationFilter,
      selectedCircles,
      circleMatchMode,
      signedOnly,
      neverSpunOnly,
      duplicatesOnly,
      customRules,
    ]
  )

  const drawerFilterCount = useMemo(() => countDrawerFilters(currentFilter), [currentFilter])
  const dupIdSet = useMemo(() => new Set(dupMap.keys()), [dupMap])

  const activePlaylist = useMemo(
    () => playlists.find((p) => p.id === activePlaylistId) || null,
    [playlists, activePlaylistId]
  )

  const { playlistCounts, inAnyPlaylistIds, unassignedPlaylistCount } = useMemo(() => {
    const source = allItems.length > 0 ? allItems : items
    const existingIds = new Set(source.map((x) => x.id))
    const map = new Map<string, number>()
    const inAny = new Set<string>()
    for (const pl of playlists) {
      if (pl.kind === 'smart' && pl.filter) {
        const f: VaultFilter = { ...EMPTY_FILTER, ...(pl.filter as Partial<VaultFilter>) }
        const matched = applyVaultFilter(source, f, { dupIds: dupIdSet })
        map.set(pl.id, matched.length)
        for (const m of matched) inAny.add(m.id)
      } else {
        const valid = (pl.item_ids || []).filter((id) => existingIds.has(id))
        map.set(pl.id, valid.length)
        for (const id of valid) inAny.add(id)
      }
    }
    let unassigned = 0
    for (const it of source) {
      if (!inAny.has(it.id)) unassigned++
    }
    return { playlistCounts: map, inAnyPlaylistIds: inAny, unassignedPlaylistCount: unassigned }
    // customFields: Treffer neu zählen, sobald sich die eigenen Felder ändern
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [playlists, allItems, items, dupIdSet, customFields])

  const visibleItems = useMemo(() => {
    let base = applyVaultFilter(items, currentFilter, { dupIds: dupIdSet, skipServerSyncedFields: true })
    if (activePlaylistId === '__unassigned__') {
      base = base.filter((it) => !inAnyPlaylistIds.has(it.id))
    } else if (activePlaylist) {
      if (activePlaylist.kind === 'smart' && activePlaylist.filter) {
        const pf: VaultFilter = { ...EMPTY_FILTER, ...(activePlaylist.filter as Partial<VaultFilter>) }
        base = applyVaultFilter(base, pf, { dupIds: dupIdSet })
      } else {
        const idSet = new Set(activePlaylist.item_ids || [])
        base = base.filter((it) => idSet.has(it.id))
      }
    }
    return base
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [items, currentFilter, dupIdSet, activePlaylistId, activePlaylist, inAnyPlaylistIds, customFields])

  // Fehlende Felder in aktuellem Filter oder aktiver Smart-Playlist: nie
  // stillschweigend alles zeigen, sondern darauf hinweisen.
  const missingInFilter = useMemo(
    () => missingCustomRules(currentFilter),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [currentFilter, customFields],
  )
  const missingInPlaylist = useMemo(
    () => (activePlaylist?.kind === 'smart' ? missingCustomRules(activePlaylist.filter as Partial<VaultFilter>) : []),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [activePlaylist, customFields],
  )
  const playlistHasMissing = useCallback(
    (pl: Playlist) => pl.kind === 'smart' && missingCustomRules(pl.filter as Partial<VaultFilter>).length > 0,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [customFields],
  )

  // Sortierung nach einem Feld, das es nicht mehr gibt: zurück auf Künstler.
  useEffect(() => {
    if (!sortBy.startsWith('cf:') || customFieldList.fields.length === 0 && customFieldList.deleted.length === 0) return
    const id = sortBy.split(':')[1]
    if (!customFields.some((f) => f.id === id)) setSortBy('artist_asc')
  }, [sortBy, customFields, customFieldList])

  // Zusammenfassen über die Master-ID, ohne Master-ID über die Release-ID
  const stackedGridGroups = useMemo(
    () => (combineAlbums ? groupByAlbum(visibleItems) : visibleItems.map((it) => [it])),
    [visibleItems, combineAlbums],
  )
  // Zähler „x Alben, y Exemplare“: immer sichtbar, unabhängig vom Zusammenfassen
  const albumTotal = useMemo(() => groupByAlbum(visibleItems).length, [visibleItems])
  const albumCountText = `${tp('collection.albums', albumTotal)}, ${tp('collection.items', visibleItems.length)}`

  const totalRenderedCount = stackedGridGroups.length
  const hasMoreToRender = renderLimit < totalRenderedCount

  const hasActiveFilter = Boolean(searchQ || mediaFilter !== 'all' || drawerFilterCount > 0 || activePlaylistId)

  const resetAllFilters = useCallback(() => {
    setSearchQ('')
    setMediaFilter('all')
    setVinylFormat('all')
    setArtistFilter('all')
    setGenreFilter('all')
    setLabelFilter('all')
    setCountryFilter('all')
    setDecadeFilter('all')
    setMinGradeFilter('all')
    setSignedOnly(false)
    setDuplicatesOnly(false)
    setNeverSpunOnly(false)
    setLocationFilter('all')
    setSelectedCircles([])
    setCustomRules([])
    setActivePlaylistId(null)
  }, [])

  useEffect(() => {
    if (genreFilter !== 'all' && allItems.length > 0) {
      const exists = allItems.some(
        (x) => (x.genres || []).includes(genreFilter) || (x.styles || []).includes(genreFilter)
      )
      if (!exists) setGenreFilter('all')
    }
  }, [genreFilter, allItems])

  useEffect(() => {
    setRenderLimit(60)
  }, [currentFilter, sortBy, viewMode])

  useEffect(() => {
    if (!hasMoreToRender || activeTab !== 'collection') return
    const el = loadMoreRef.current
    if (!el || typeof IntersectionObserver === 'undefined') return
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          setRenderLimit((n) => n + 60)
        }
      },
      { rootMargin: '400px' }
    )
    obs.observe(el)
    return () => obs.disconnect()
  }, [hasMoreToRender, activeTab, totalRenderedCount])

  const notify = useCallback((msg: string) => {
    setToast(msg)
    window.setTimeout(() => {
      setToast((cur) => (cur === msg ? null : cur))
    }, 3200)
  }, [])

  const listQueryKey = listKey(searchQ, mediaFilter, vinylFormat, genreFilter, signedOnly)

  const loadCollection = useCallback(async () => {
    setLoadingList(true)
    const seq = ++listRequestSeq.current
    const key = listKey(searchQ, mediaFilter, vinylFormat, genreFilter, signedOnly)
    try {
      const res = await api.listCollection({
        view: 'list',
        q: searchQ,
        media_type: mediaFilter,
        vinyl_format:
          (mediaFilter === 'all' || mediaFilter === 'vinyl') && vinylFormat !== '45rpm'
            ? vinylFormat
            : undefined,
        genre: genreFilter,
        sort: sortBy,
        signed: signedOnly || undefined,
      })
      // Ältere Antworten überschreiben keine neueren
      if (seq !== listRequestSeq.current) return
      const list = res.items || []
      setItems(list)
      setListResult({ key, mode: searchQ.trim() && res.search_mode === 'fuzzy' ? 'fuzzy' : 'exact' })
      setListLoadFailed(false)
      if (!searchQ && mediaFilter === 'all' && vinylFormat === 'all' && genreFilter === 'all' && !signedOnly) {
        setAllItems(list)
      }
    } catch (err) {
      // Abgemeldet (401 oder Abmelden während des Ladens): kein Hinweis
      if (seq === listRequestSeq.current && !(err instanceof ApiError && err.status === 401)) {
        setListLoadFailed(true)
      }
    } finally {
      if (seq === listRequestSeq.current) setLoadingList(false)
    }
  }, [searchQ, mediaFilter, vinylFormat, genreFilter, sortBy, signedOnly])

  // Hinweis und Sperre richten sich nach der angezeigten Liste: Zeigt sie
  // ähnliche statt genauer Treffer, sind Mehrfachbearbeitung und automatische
  // Playlist gesperrt (die nutzen nur genaue Treffer). Gehört sie nicht zur
  // aktuellen Abfrage (lädt noch oder Laden fehlgeschlagen), ebenso.
  const fuzzyShown = listResult.mode === 'fuzzy'
  const listStale = listResult.key !== listQueryKey
  const listLocked = fuzzyShown || listStale
  const listLockedTitle = fuzzyShown ? t('search.fuzzyLocked') : t('search.staleLocked')

  useEffect(() => {
    if (!user) return
    if (allItems.length > 0) return
    if (searchQ || mediaFilter !== 'all' || vinylFormat !== 'all' || genreFilter !== 'all' || signedOnly) {
      api
        .listCollection({ view: 'list' })
        .then((res) => setAllItems(res.items || []))
        .catch(() => {})
    }
  }, [user, allItems.length, searchQ, mediaFilter, vinylFormat, genreFilter, signedOnly])

  const loadStats = useCallback(async () => {
    try {
      const s = await api.stats()
      setStats(s)
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    api
      .me()
      .then((res) => {
        setUser(res.user)
      })
      .catch(() => setUser(null))
      .finally(() => setBooting(false))
  }, [])

  // Nach der Anmeldung gilt die Sprache im Konto. Ist dort noch keine
  // gewählt, wird die Sprache der Anmeldeseite übernommen.
  const userId = user?.id
  const userLocale = user?.locale
  useEffect(() => {
    if (!userId) return
    if (isLocale(userLocale)) {
      setLocale(userLocale)
    } else {
      api
        .updateProfile({ locale: getLocale() })
        .then((res) => setUser(res.user))
        .catch(() => {})
    }
  }, [userId, userLocale])

  // Hinweise nach Bestätigungslinks aus E-Mails
  useEffect(() => {
    const params = new URLSearchParams(window.location.search)
    const notice = params.get('notice')
    if (notice) {
      if (notice === 'email_verified') {
        notify(t('app.emailConfirmed'))
      } else if (notice === 'email_changed') {
        notify(t('app.emailUpdated'))
        api.me().then((res) => setUser(res.user)).catch(() => {})
      } else if (notice === 'email_taken') {
        notify(t('srv.email_taken'))
      } else if (notice === 'invalid_link') {
        notify(t('app.linkInvalid'))
      }
      window.history.replaceState({}, '', '/')
    }
  }, [notify])

  useEffect(() => {
    if (!user) return
    const timer = window.setTimeout(() => {
      loadCollection()
    }, 180)
    return () => window.clearTimeout(timer)
  }, [user, loadCollection])

  const loadWantlist = useCallback(async () => {
    try {
      const res = await api.listWantlist()
      setWantlistItems(res.items || [])
    } catch {
      // ignore
    }
  }, [])

  const loadPlaylists = useCallback(async () => {
    try {
      const res = await api.listPlaylists()
      setPlaylists(res.playlists || [])
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    if (!user) return
    loadStats()
    loadWantlist()
    loadPlaylists()
  }, [user, loadStats, loadWantlist, loadPlaylists])

  if (booting) {
    return (
      <div className="auth-page">
        <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 12 }}>
          <div className="brand-icon" style={{ width: 48, height: 48, borderRadius: 14 }}>
            <Disc3 size={28} />
          </div>
          <span style={{ color: 'var(--text-muted)' }}>{t('app.loading')}</span>
        </div>
      </div>
    )
  }

  if (!user || resetToken) {
    return (
      <AuthView
        initialResetToken={resetToken}
        onResetComplete={() => {
          setResetToken(null)
          window.history.replaceState({}, '', '/')
        }}
        onSuccess={(u) => {
          setUser(u)
          notify(t('app.welcome', { name: u.username }))
        }}
      />
    )
  }

  return (
    <div className="app-shell">
      {toast && <div className="toast">{toast}</div>}
      {bulkUndo && (
        <BulkUndoBar
          undo={bulkUndo}
          onDone={(msg) => {
            setBulkUndo(null)
            if (msg) notify(msg)
            loadCollection()
            api
              .listCollection({ view: 'list' })
              .then((res) => setAllItems(res.items || []))
              .catch(() => {})
          }}
          onClose={() => setBulkUndo(null)}
        />
      )}

      {/* Desktop Sidebar */}
      <aside className="sidebar">
        <div className="brand">
          <div className="brand-icon">
            <Disc3 size={20} />
          </div>
          {t('app.name')}
        </div>

        <button className="btn btn-primary" style={{ marginBottom: 12 }} onClick={() => setAddModalTab('scan')}>
          <ScanBarcode size={18} /> {t('nav.scanAdd')}
        </button>

        <button
          className={`nav-item ${activeTab === 'collection' ? 'active' : ''}`}
          onClick={() => setActiveTab('collection')}
        >
          <Library size={18} /> {t('nav.collection')}
        </button>
        <button
          className={`nav-item ${activeTab === 'wantlist' ? 'active' : ''}`}
          onClick={() => setActiveTab('wantlist')}
        >
          <Heart size={18} /> {t('nav.wantlist')}
          {wantlistItems.length > 0 && (
            <span style={{ marginLeft: 'auto', fontSize: '0.74rem', opacity: 0.78 }}>{wantlistItems.length}</span>
          )}
        </button>
        <button
          className={`nav-item ${activeTab === 'portfolio' ? 'active' : ''}`}
          onClick={() => setActiveTab('portfolio')}
        >
          <TrendingUp size={18} /> {t('nav.stats')}
        </button>
        {(allItems.length > 0 || items.length > 0) && (
          <button
            className="nav-item"
            onClick={() => setCoverWallOpen(true)}
          >
            <LayoutGrid size={18} /> {t('nav.coverWall')}
          </button>
        )}
        <button
          className={`nav-item ${activeTab === 'settings' ? 'active' : ''}`}
          onClick={() => setActiveTab('settings')}
        >
          <Settings size={18} /> {t('nav.settings')}
        </button>
        {user.is_admin && (
          <button
            className={`nav-item ${activeTab === 'admin' ? 'active' : ''}`}
            onClick={() => setActiveTab('admin')}
          >
            <Shield size={18} /> {t('nav.admin')}
          </button>
        )}

        <div className="sidebar-footer">
          <div style={{ fontSize: '0.84rem', fontWeight: 600 }}>{user.username}</div>
          <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>
            {stats ? `${tp('collection.items', stats.total_items)} · ${formatMoney(stats.total_estimated_value, stats.currency)}` : user.email}
          </div>
        </div>
      </aside>

      {/* Main Content */}
      <main className="main-content">
        <header className="mobile-header">
          <div className="brand">
            <div className="brand-icon">
              <Disc3 size={19} />
            </div>
            {t('app.name')}
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            {user.is_admin && (
              <button
                className={`pill ${activeTab === 'admin' ? 'active' : ''}`}
                style={{ display: 'inline-flex', alignItems: 'center', gap: 4, padding: '5px 10px', fontSize: '0.78rem' }}
                onClick={() => setActiveTab('admin')}
              >
                <Shield size={13} /> {t('nav.admin')}
              </button>
            )}
            {installPrompt && (
              <button
                className="btn btn-primary btn-sm"
                style={{ padding: '5px 10px', fontSize: '0.78rem' }}
                onClick={async () => {
                  await installPrompt.prompt()
                  await installPrompt.userChoice
                  setInstallPrompt(null)
                }}
              >
                <Download size={13} /> {t('app.install')}
              </button>
            )}
            {stats && (
              <button className="pill active" onClick={() => setActiveTab('portfolio')}>
                {formatMoney(stats.total_estimated_value, stats.currency)}
              </button>
            )}
          </div>
        </header>

        {activeTab === 'collection' && (
          <>
            <div className="toolbar">
              <div className="search-row">
                <div className="search-box">
                  <Search size={17} />
                  <input
                    className="input"
                    style={{ paddingRight: searchQ ? 36 : undefined }}
                    placeholder={t('collection.searchPlaceholder')}
                    value={searchQ}
                    onChange={(e) => setSearchQ(e.target.value)}
                  />
                  {searchQ && (
                    <button
                      type="button"
                      aria-label={t('collection.clearSearch')}
                      onClick={() => setSearchQ('')}
                      style={{
                        position: 'absolute',
                        right: 8,
                        top: '50%',
                        transform: 'translateY(-50%)',
                        color: 'var(--text-muted)',
                        padding: 4,
                        display: 'grid',
                        placeItems: 'center',
                      }}
                    >
                      <X size={16} />
                    </button>
                  )}
                </div>
                <button
                  className="btn btn-secondary"
                  style={{ padding: '10px 12px' }}
                  disabled={visibleItems.length === 0}
                  onClick={() => {
                    if (visibleItems.length === 0) return
                    const pick = visibleItems[Math.floor(Math.random() * visibleItems.length)]
                    setSelectedItem(pick)
                  }}
                  title={t('collection.randomTitle')}
                  aria-label={t('collection.random')}
                >
                  <Shuffle size={18} />
                </button>
                <button
                  className="btn btn-secondary"
                  style={{ padding: '10px 12px', fontSize: '0.8rem', whiteSpace: 'nowrap' }}
                  disabled={visibleItems.length === 0}
                  onClick={() => {
                    if (visibleItems.length === 0) return
                    const unplayed = visibleItems.filter((x) => !x.play_count || x.play_count === 0)
                    let pool = unplayed
                    let reason = t('dust.neverSpun')
                    if (pool.length === 0) {
                      const sortedOldest = [...visibleItems].sort((a, b) =>
                        (a.last_played_at || '').localeCompare(b.last_played_at || '')
                      )
                      pool = sortedOldest.slice(0, Math.max(1, Math.ceil(sortedOldest.length * 0.25)))
                      reason = t('dust.leastRecent')
                    }
                    const pick = pool[Math.floor(Math.random() * pool.length)]
                    setSelectedItem(pick)
                    notify(
                      activePlaylist
                        ? t('dust.pickPlaylist', { playlist: activePlaylist.name, title: pick.title, reason })
                        : activePlaylistId === '__unassigned__'
                          ? t('dust.pickUnlisted', { title: pick.title, reason })
                          : t('dust.pick', { title: pick.title, reason })
                    )
                  }}
                  aria-label={t('dust.label')}
                  title={
                    activePlaylist
                      ? t('dust.titlePlaylist', { playlist: activePlaylist.name })
                      : activePlaylistId === '__unassigned__'
                        ? t('dust.titleUnlisted')
                        : t('dust.title')
                  }
                >
                  <Sparkles size={15} color="#f59e0b" />{' '}
                  <span className="btn-label">
                    {activePlaylist
                      ? `${t('dust.label')} · ${activePlaylist.name}`
                      : activePlaylistId === '__unassigned__'
                        ? `${t('dust.label')} · ${t('playlists.unlistedShort')}`
                        : t('dust.label')}
                  </span>
                </button>
                <button
                  className={`btn ${combineAlbums ? 'btn-primary' : 'btn-secondary'}`}
                  style={{ padding: '10px 12px', fontSize: '0.8rem' }}
                  aria-pressed={combineAlbums}
                  onClick={() => setCombineAlbums((v) => !v)}
                  title={t('collection.combineTitle')}
                  aria-label={t('collection.combine')}
                >
                  <Copy size={15} /> <span className="btn-label">{t('collection.combine')}</span>
                </button>
                <button
                  className="btn btn-secondary"
                  style={{ padding: '10px 12px' }}
                  onClick={() => setViewMode(viewMode === 'grid' ? 'list' : 'grid')}
                  title={t('collection.viewTitle')}
                  aria-label={viewMode === 'grid' ? t('collection.showList') : t('collection.showGrid')}
                >
                  {viewMode === 'grid' ? <List size={18} /> : <LayoutGrid size={18} />}
                </button>
                {(allItems.length > 0 || items.length > 0) && (
                  <button
                    className="btn btn-secondary no-sidebar-only"
                    style={{ padding: '10px 12px' }}
                    onClick={() => setCoverWallOpen(true)}
                    title={t('nav.coverWall')}
                    aria-label={t('nav.coverWall')}
                    data-testid="cover-wall-button"
                  >
                    <Images size={18} />
                  </button>
                )}
              </div>
              {fuzzyShown && (
                <div className="search-fuzzy-hint" role="status" data-testid="search-fuzzy-hint">
                  {t('search.fuzzyHint')}
                </div>
              )}
              {listLoadFailed && listStale && (
                <div className="search-fuzzy-hint search-load-failed" role="alert" data-testid="search-load-failed">
                  <span>{t('search.loadFailed')}</span>
                  <button type="button" className="pill" onClick={() => loadCollection()} data-testid="search-retry">
                    {t('common.retry')}
                  </button>
                </div>
              )}

              {/* Album Playlists Bar */}
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                <span
                  style={{
                    fontSize: '0.75rem',
                    color: 'var(--text-dim)',
                    display: 'inline-flex',
                    alignItems: 'center',
                    gap: 4,
                    marginRight: 2,
                  }}
                >
                  <ListMusic size={13} color="#f59e0b" /> {t('playlists.label')}
                </span>
                <button
                  type="button"
                  className={`pill ${!activePlaylistId ? 'active' : ''}`}
                  style={{ padding: '4px 10px', fontSize: '0.76rem' }}
                  onClick={() => setActivePlaylistId(null)}
                >
                  {t('playlists.all')}
                </button>
                {playlists.map((pl) => {
                  const active = activePlaylistId === pl.id
                  const cnt = playlistCounts.get(pl.id) ?? 0
                  return (
                    <button
                      key={pl.id}
                      type="button"
                      className={`pill ${active ? 'active' : ''}`}
                      style={{
                        padding: '4px 10px',
                        fontSize: '0.76rem',
                        display: 'inline-flex',
                        alignItems: 'center',
                        gap: 5,
                      }}
                      onClick={() => setActivePlaylistId(active ? null : pl.id)}
                      title={pl.description || (pl.kind === 'smart' ? t('playlists.smartTitle') : t('playlists.manualTitle'))}
                    >
                      {pl.kind === 'smart' && <Sparkles size={11} color={active ? '#0c0d10' : '#f59e0b'} />}
                      {pl.name}
                      {playlistHasMissing(pl) ? (
                        <span data-testid="playlist-missing" style={{ fontSize: '0.78em', color: active ? '#0c0d10' : '#f87171' }}>
                          ⚠ {t('cff.playlistMissingShort')}
                        </span>
                      ) : (
                        <span style={{ opacity: 0.72, fontSize: '0.78em' }}>{cnt}</span>
                      )}
                    </button>
                  )
                })}
                {playlists.length > 0 && (
                  <button
                    type="button"
                    className={`pill ${activePlaylistId === '__unassigned__' ? 'active' : ''}`}
                    style={{
                      padding: '4px 10px',
                      fontSize: '0.76rem',
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: 5,
                    }}
                    onClick={() =>
                      setActivePlaylistId(activePlaylistId === '__unassigned__' ? null : '__unassigned__')
                    }
                    title={t('playlists.unlistedTitle')}
                  >
                    {t('playlists.unlisted')}
                    <span style={{ opacity: 0.72, fontSize: '0.78em' }}>{unassignedPlaylistCount}</span>
                  </button>
                )}
                {activePlaylist && (
                  <button
                    type="button"
                    className="pill"
                    style={{
                      padding: '4px 9px',
                      fontSize: '0.74rem',
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: 4,
                      color: 'var(--text-muted)',
                    }}
                    onClick={() => setPlaylistModal({ open: true, editing: activePlaylist })}
                    title={t('playlists.editTitle', { name: activePlaylist.name })}
                  >
                    <Pencil size={11} /> {t('common.edit')}
                  </button>
                )}
                <button
                  type="button"
                  className="pill"
                  style={{
                    padding: '4px 9px',
                    fontSize: '0.74rem',
                    borderStyle: 'dashed',
                    color: 'var(--accent)',
                    display: 'inline-flex',
                    alignItems: 'center',
                    gap: 4,
                  }}
                  onClick={() => setPlaylistModal({ open: true, editing: null, initialMode: 'manual' })}
                >
                  <Plus size={12} /> {t('playlists.new')}
                </button>
              </div>

              <div className="filter-row">
                <div className="pills">
                  {[
                    { id: 'all', label: t('media.all'), count: filterCounts.all },
                    { id: 'vinyl', label: t('media.vinyl'), count: filterCounts.vinyl },
                    { id: 'cd', label: t('media.cd'), count: filterCounts.cd },
                    { id: 'cassette', label: t('media.cassette'), count: filterCounts.cassette },
                    { id: 'other', label: t('media.other'), count: filterCounts.other },
                  ].map((f) => (
                    <button
                      key={f.id}
                      className={`pill ${mediaFilter === f.id ? 'active' : ''}`}
                      onClick={() => {
                        setMediaFilter(f.id)
                        if (f.id !== 'all' && f.id !== 'vinyl') setVinylFormat('all')
                      }}
                    >
                      {f.label}
                      {f.count > 0 && (
                        <span style={{ opacity: 0.7, fontSize: '0.78em', marginLeft: 5 }}>{f.count}</span>
                      )}
                    </button>
                  ))}
                </div>

                <div className="fit" style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                  <label className="sort-control">
                    <ArrowUpDown size={14} />
                    <span>{t('sort.label')}</span>
                    <select
                      className="select"
                      value={
                        sortBy === 'orig_year_desc'
                          ? 'year_desc'
                          : sortBy === 'orig_year_asc'
                            ? 'year_asc'
                            : sortBy
                      }
                      onChange={(e) => {
                        const v = e.target.value
                        const wasOrig = sortBy === 'orig_year_desc' || sortBy === 'orig_year_asc'
                        if (v === 'year_desc' && wasOrig) setSortBy('orig_year_desc')
                        else if (v === 'year_asc' && wasOrig) setSortBy('orig_year_asc')
                        else setSortBy(v)
                      }}
                      aria-label={t('sort.aria')}
                    >
                      <option value="created_desc">{t('sort.created_desc')}</option>
                      <option value="artist_asc">{t('sort.artist_asc')}</option>
                      <option value="title_asc">{t('sort.title_asc')}</option>
                      <option value="year_desc">{t('sort.year_desc')}</option>
                      <option value="year_asc">{t('sort.year_asc')}</option>
                      <option value="value_desc">{t('sort.value_desc')}</option>
                      <option value="played_desc">{t('sort.played_desc')}</option>
                      <option value="plays_desc">{t('sort.plays_desc')}</option>
                      {customFields.length > 0 && (
                        <optgroup label={t('sort.customGroup')}>
                          {customFields.flatMap((f) => [
                            <option key={`${f.id}-a`} value={`cf:${f.id}:asc`}>
                              {t('sort.customAsc', { name: f.name })}
                            </option>,
                            <option key={`${f.id}-d`} value={`cf:${f.id}:desc`}>
                              {t('sort.customDesc', { name: f.name })}
                            </option>,
                          ])}
                        </optgroup>
                      )}
                    </select>
                  </label>

                  {(sortBy === 'year_desc' || sortBy === 'year_asc' || sortBy === 'orig_year_desc' || sortBy === 'orig_year_asc') && (() => {
                    const isOrig = sortBy === 'orig_year_desc' || sortBy === 'orig_year_asc'
                    const flip = () => {
                      if (sortBy === 'year_desc') setSortBy('orig_year_desc')
                      else if (sortBy === 'orig_year_desc') setSortBy('year_desc')
                      else if (sortBy === 'year_asc') setSortBy('orig_year_asc')
                      else if (sortBy === 'orig_year_asc') setSortBy('year_asc')
                    }
                    return (
                      <button
                        type="button"
                        className="pill active"
                        style={{ padding: '5px 10px', fontSize: '0.78rem', whiteSpace: 'nowrap' }}
                        onClick={flip}
                        title={
                          isOrig
                            ? t('sort.origTitle')
                            : t('sort.pressTitle')
                        }
                      >
                        {isOrig ? t('sort.orig') : t('sort.press')}
                      </button>
                    )
                  })()}

                  <button
                    type="button"
                    className={`btn ${filtersOpen || drawerFilterCount > 0 ? 'btn-primary' : 'btn-secondary'}`}
                    style={{ padding: '7px 12px', fontSize: '0.84rem', gap: 6 }}
                    onClick={() => setFiltersOpen((v) => !v)}
                    aria-expanded={filtersOpen}
                  >
                    <SlidersHorizontal size={15} />
                    {t('filters.title')}
                    {drawerFilterCount > 0 && (
                      <span
                        style={{
                          background: 'rgba(0,0,0,0.28)',
                          color: '#fff',
                          borderRadius: 999,
                          padding: '1px 7px',
                          fontSize: '0.74rem',
                          fontWeight: 700,
                        }}
                      >
                        {drawerFilterCount}
                      </span>
                    )}
                  </button>
                </div>
              </div>

              {!hasActiveFilter && (
                <div className="collection-count" aria-live="polite" style={{ fontSize: '0.8rem', color: 'var(--text-muted)' }}>
                  <strong style={{ color: 'var(--text)' }}>{albumCountText}</strong>
                </div>
              )}
              {hasActiveFilter && (() => {
                const chips: Array<{ key: string; label: string; onRemove: () => void }> = []
                if (artistFilter !== 'all')
                  chips.push({ key: 'artist', label: t('chip.artist', { v: artistFilter }), onRemove: () => setArtistFilter('all') })
                if (genreFilter !== 'all')
                  chips.push({ key: 'genre', label: t('chip.genre', { v: genreFilter }), onRemove: () => setGenreFilter('all') })
                if (labelFilter !== 'all')
                  chips.push({ key: 'label', label: t('chip.label', { v: labelFilter }), onRemove: () => setLabelFilter('all') })
                if (countryFilter !== 'all')
                  chips.push({ key: 'country', label: t('chip.country', { v: countryFilter }), onRemove: () => setCountryFilter('all') })
                if (decadeFilter !== 'all')
                  chips.push({ key: 'decade', label: t('chip.decade', { v: decadeFilter }), onRemove: () => setDecadeFilter('all') })
                if (vinylFormat !== 'all') {
                  const fmtLabels: Record<string, string> = {
                    lp: 'LP',
                    ep: 'EP',
                    single: 'Single',
                    boxset: t('fmt.boxset'),
                    '12': '12"',
                    '10': '10"',
                    '7': '7" / 45s',
                    '45rpm': '45 RPM',
                  }
                  chips.push({
                    key: 'fmt',
                    label: t('chip.format', { v: fmtLabels[vinylFormat] || vinylFormat }),
                    onRemove: () => setVinylFormat('all'),
                  })
                }
                if (minGradeFilter !== 'all')
                  chips.push({ key: 'grade', label: t('chip.grade', { v: minGradeFilter }), onRemove: () => setMinGradeFilter('all') })
                if (locationFilter !== 'all')
                  chips.push({
                    key: 'loc',
                    label: t('chip.location', { v: locationFilter === '__unassigned__' ? t('filters.noLocation') : locationFilter }),
                    onRemove: () => setLocationFilter('all'),
                  })
                if (signedOnly)
                  chips.push({ key: 'signed', label: t('filters.signed'), onRemove: () => setSignedOnly(false) })
                if (neverSpunOnly)
                  chips.push({ key: 'unspun', label: t('filters.neverSpun'), onRemove: () => setNeverSpunOnly(false) })
                if (duplicatesOnly)
                  chips.push({ key: 'dups', label: t('filters.duplicates'), onRemove: () => setDuplicatesOnly(false) })
                for (const r of customRules) {
                  chips.push({
                    key: `cf-${r.field}`,
                    label: customRuleLabel(r, customFields.find((f) => f.id === r.field)),
                    onRemove: () => setCustomRules((prev) => prev.filter((x) => x.field !== r.field)),
                  })
                }
                for (const c of selectedCircles) {
                  chips.push({
                    key: `circle-${c}`,
                    label: t('chip.group', { v: c === '__unassigned__' ? t('filters.noGroup') : c }),
                    onRemove: () => setSelectedCircles((prev) => prev.filter((x) => x !== c)),
                  })
                }
                const filteredValue = visibleItems.reduce((sum, it) => sum + (it.estimated_value || 0), 0)
                return (
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                    <span
                      style={{
                        fontSize: '0.8rem',
                        color: 'var(--text-muted)',
                        marginRight: 4,
                        whiteSpace: 'nowrap',
                      }}
                    >
                      <strong style={{ color: 'var(--text)' }}>{albumCountText}</strong> {t('collection.ofTotal', { n: stats?.total_items || filterCounts.all })}
                      {filteredValue > 0 && (
                        <>
                          {' · '}
                          <strong style={{ color: 'var(--accent)' }}>
                            {formatMoney(filteredValue, stats?.currency || user.currency)}
                          </strong>
                        </>
                      )}
                    </span>
                    {chips.map((ch) => (
                      <FilterChip key={ch.key} label={ch.label} onRemove={ch.onRemove} />
                    ))}
                    <button
                      type="button"
                      style={{
                        fontSize: '0.76rem',
                        color: 'var(--text-muted)',
                        padding: '3px 8px',
                        textDecoration: 'underline',
                      }}
                      onClick={resetAllFilters}
                    >
                      {t('filters.clearAll')}
                    </button>
                    {visibleItems.length > 0 && (
                      <button
                        type="button"
                        className="pill"
                        style={{
                          padding: '3px 9px',
                          fontSize: '0.74rem',
                          borderColor: 'rgba(52, 211, 153, 0.45)',
                          color: '#6ee7b7',
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: 4,
                        }}
                        onClick={() => setBulkEditOpen(true)}
                        disabled={listLocked}
                        title={listLocked ? listLockedTitle : t('filters.bulkTitle')}
                        data-testid="bulk-edit"
                      >
                        <Layers size={11} /> {t('filters.bulk', { n: visibleItems.length })}
                      </button>
                    )}
                    {!activePlaylist && (searchQ || mediaFilter !== 'all' || drawerFilterCount > 0) && (
                      <button
                        type="button"
                        className="pill"
                        style={{
                          padding: '3px 9px',
                          fontSize: '0.74rem',
                          borderColor: 'rgba(245, 158, 11, 0.45)',
                          color: '#fcd34d',
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: 4,
                        }}
                        onClick={() => setPlaylistModal({ open: true, editing: null, initialMode: 'smart' })}
                        disabled={listLocked}
                        title={listLocked ? listLockedTitle : t('filters.saveSmartTitle')}
                        data-testid="save-smart"
                      >
                        <Sparkles size={11} /> {t('filters.saveSmart')}
                      </button>
                    )}
                  </div>
                )
              })()}

              {filtersOpen && (
                <div
                  style={{
                    background: 'var(--bg-elevated)',
                    border: '1px solid var(--border)',
                    borderRadius: 14,
                    padding: '14px 16px',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 14,
                  }}
                >
                  {/* 1. Music */}
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                    <span
                      style={{
                        fontSize: '0.7rem',
                        fontWeight: 700,
                        textTransform: 'uppercase',
                        letterSpacing: '0.07em',
                        color: 'var(--text-dim)',
                      }}
                    >
                      {t('filters.music')}
                    </span>
                    <div
                      style={{
                        display: 'grid',
                        gridTemplateColumns: 'repeat(auto-fit, minmax(150px, 1fr))',
                        gap: 8,
                      }}
                    >
                      <select
                        className="select"
                        style={{ padding: '7px 10px', fontSize: '0.82rem' }}
                        value={artistFilter}
                        onChange={(e) => setArtistFilter(e.target.value)}
                        aria-label={t('filters.artistAria')}
                      >
                        <option value="all">{t('filters.allArtists', { n: facets.artists.length })}</option>
                        {facets.artists.map((a) => (
                          <option key={a.name} value={a.name}>
                            {a.name} ({a.count})
                          </option>
                        ))}
                      </select>

                      {facets.genres.length > 0 && (
                        <select
                          className="select"
                          style={{ padding: '7px 10px', fontSize: '0.82rem' }}
                          value={genreFilter}
                          onChange={(e) => setGenreFilter(e.target.value)}
                          aria-label={t('filters.genreAria')}
                        >
                          <option value="all">{t('filters.allGenres')}</option>
                          {facets.genres.map((g) => (
                            <option key={g} value={g}>
                              {g}
                            </option>
                          ))}
                        </select>
                      )}

                      {facets.labels.length > 0 && (
                        <select
                          className="select"
                          style={{ padding: '7px 10px', fontSize: '0.82rem' }}
                          value={labelFilter}
                          onChange={(e) => setLabelFilter(e.target.value)}
                          aria-label={t('filters.labelAria')}
                        >
                          <option value="all">{t('filters.allLabels')}</option>
                          {facets.labels.map((l) => (
                            <option key={l.name} value={l.name}>
                              {l.name} ({l.count})
                            </option>
                          ))}
                        </select>
                      )}

                      {facets.countries.length > 0 && (
                        <select
                          className="select"
                          style={{ padding: '7px 10px', fontSize: '0.82rem' }}
                          value={countryFilter}
                          onChange={(e) => setCountryFilter(e.target.value)}
                          aria-label={t('filters.countryAria')}
                        >
                          <option value="all">{t('filters.allCountries')}</option>
                          {facets.countries.map((c) => (
                            <option key={c.name} value={c.name}>
                              {c.name} ({c.count})
                            </option>
                          ))}
                        </select>
                      )}

                      {facets.decades.length > 0 && (
                        <select
                          className="select"
                          style={{ padding: '7px 10px', fontSize: '0.82rem' }}
                          value={decadeFilter}
                          onChange={(e) => setDecadeFilter(e.target.value)}
                          aria-label={t('filters.decadeAria')}
                        >
                          <option value="all">{t('filters.allDecades')}</option>
                          {facets.decades.map((d) => (
                            <option key={d.name} value={d.name}>
                              {d.name} ({d.count})
                            </option>
                          ))}
                        </select>
                      )}
                    </div>
                  </div>

                  {/* 2. Format & Grade */}
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                    <span
                      style={{
                        fontSize: '0.7rem',
                        fontWeight: 700,
                        textTransform: 'uppercase',
                        letterSpacing: '0.07em',
                        color: 'var(--text-dim)',
                      }}
                    >
                      {t('filters.formatGrade')}
                    </span>
                    <div
                      style={{
                        display: 'grid',
                        gridTemplateColumns: 'repeat(auto-fit, minmax(170px, 1fr))',
                        gap: 8,
                      }}
                    >
                      {(mediaFilter === 'all' || mediaFilter === 'vinyl') && (
                        <select
                          className="select"
                          style={{ padding: '7px 10px', fontSize: '0.82rem' }}
                          value={vinylFormat}
                          onChange={(e) => setVinylFormat(e.target.value)}
                          aria-label={t('filters.formatAria')}
                        >
                          <option value="all">{t('filters.allFormats')}</option>
                          <optgroup label={t('filters.releaseType')}>
                            <option value="lp">{t('fmt.lpAlbum')}</option>
                            <option value="ep">EP</option>
                            <option value="single">{t('fmt.single')}</option>
                            <option value="boxset">{t('fmt.boxset')}</option>
                          </optgroup>
                          <optgroup label={t('filters.sizeSpeed')}>
                            <option value="12">12&quot;</option>
                            <option value="10">10&quot;</option>
                            <option value="7">7&quot; / 45s</option>
                            <option value="45rpm">45 RPM</option>
                          </optgroup>
                        </select>
                      )}

                      <select
                        className="select"
                        style={{ padding: '7px 10px', fontSize: '0.82rem' }}
                        value={minGradeFilter}
                        onChange={(e) => setMinGradeFilter(e.target.value)}
                        aria-label={t('filters.gradeAria')}
                      >
                        <option value="all">{t('filters.anyGrade')}</option>
                        <option value="M">{t('filters.gradeM')}</option>
                        <option value="NM">{t('filters.gradeBetter', { g: 'NM' })}</option>
                        <option value="VG+">{t('filters.gradeBetter', { g: 'VG+' })}</option>
                        <option value="VG">{t('filters.gradeBetter', { g: 'VG' })}</option>
                      </select>

                      {facets.locations.length > 0 && (
                        <select
                          className="select"
                          style={{ padding: '7px 10px', fontSize: '0.82rem' }}
                          value={locationFilter}
                          onChange={(e) => setLocationFilter(e.target.value)}
                          aria-label={t('filters.locationAria')}
                        >
                          <option value="all">{t('filters.allLocations')}</option>
                          {facets.locations.map((loc) => (
                            <option key={loc.label} value={loc.label}>
                              {loc.depth > 0 ? `${'  '.repeat(loc.depth)}↳ ` : ''}
                              {loc.label} ({loc.count})
                            </option>
                          ))}
                          {facets.unassignedLocationCount > 0 && (
                            <option value="__unassigned__">
                              {t('filters.noLocation')} ({facets.unassignedLocationCount})
                            </option>
                          )}
                        </select>
                      )}
                    </div>
                  </div>

                  {/* 3. Market & Status */}
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                    <span
                      style={{
                        fontSize: '0.7rem',
                        fontWeight: 700,
                        textTransform: 'uppercase',
                        letterSpacing: '0.07em',
                        color: 'var(--text-dim)',
                      }}
                    >
                      {t('filters.status')}
                    </span>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>

                      <button
                        type="button"
                        className={`pill pill-signed ${signedOnly ? 'active' : ''}`}
                        style={{ padding: '4px 10px', fontSize: '0.76rem', display: 'inline-flex', alignItems: 'center', gap: 5 }}
                        onClick={() => setSignedOnly((v) => !v)}
                      >
                        <PenTool size={12} /> {t('filters.signed')}
                        {filterCounts.signed > 0 && (
                          <span style={{ opacity: 0.75, fontSize: '0.78em' }}>{filterCounts.signed}</span>
                        )}
                      </button>

                      {filterCounts.neverSpun > 0 && (
                        <button
                          type="button"
                          className={`pill ${neverSpunOnly ? 'active' : ''}`}
                          style={{ padding: '4px 10px', fontSize: '0.76rem', display: 'inline-flex', alignItems: 'center', gap: 5 }}
                          onClick={() => setNeverSpunOnly((v) => !v)}
                        >
                          <Disc3 size={12} /> {t('filters.neverSpun')}
                          <span style={{ opacity: 0.72, fontSize: '0.78em' }}>{filterCounts.neverSpun}</span>
                        </button>
                      )}


                      {dupCount > 0 && (
                        <button
                          type="button"
                          className={`pill pill-dup ${duplicatesOnly ? 'active' : ''}`}
                          style={{ padding: '4px 10px', fontSize: '0.76rem', display: 'inline-flex', alignItems: 'center', gap: 5 }}
                          onClick={() => setDuplicatesOnly((v) => !v)}
                        >
                          <Copy size={12} /> {t('filters.duplicates')}
                          <span style={{ opacity: 0.75, fontSize: '0.78em' }}>{dupCount}</span>
                        </button>
                      )}
                    </div>
                  </div>

                  {/* 4. Circles */}
                  {(user.custom_folders || []).length > 0 && (() => {
                    const folders = user.custom_folders || []
                    const source = allItems.length > 0 ? allItems : items
                    const untaggedCount = source.filter((x) => !x.folders || x.folders.length === 0).length
                    const toggleCircle = (c: string) =>
                      setSelectedCircles((prev) =>
                        prev.includes(c) ? prev.filter((x) => x !== c) : [...prev, c]
                      )
                    return (
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                        <span
                          style={{
                            fontSize: '0.7rem',
                            fontWeight: 700,
                            textTransform: 'uppercase',
                            letterSpacing: '0.07em',
                            color: 'var(--text-dim)',
                          }}
                        >
                          {t('filters.groups')}
                        </span>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                          {folders.map((f) => {
                            const active = selectedCircles.includes(f)
                            const cnt = source.filter((x) => (x.folders || []).includes(f)).length
                            return (
                              <button
                                key={f}
                                type="button"
                                className={`pill ${active ? 'active' : ''}`}
                                style={{ padding: '4px 10px', fontSize: '0.78rem' }}
                                onClick={() => toggleCircle(f)}
                              >
                                {f}
                                {cnt > 0 && (
                                  <span style={{ opacity: 0.72, fontSize: '0.78em', marginLeft: 5 }}>{cnt}</span>
                                )}
                              </button>
                            )
                          })}
                          {untaggedCount > 0 && (
                            <button
                              type="button"
                              className={`pill ${selectedCircles.includes('__unassigned__') ? 'active' : ''}`}
                              style={{ padding: '4px 10px', fontSize: '0.78rem' }}
                              onClick={() => toggleCircle('__unassigned__')}
                            >
                              {t('filters.noGroup')}
                              <span style={{ opacity: 0.72, fontSize: '0.78em', marginLeft: 5 }}>
                                {untaggedCount}
                              </span>
                            </button>
                          )}
                          {selectedCircles.length >= 2 && (
                            <button
                              type="button"
                              className="pill"
                              style={{
                                padding: '4px 9px',
                                fontSize: '0.74rem',
                                borderStyle: 'dashed',
                                color: 'var(--accent)',
                              }}
                              onClick={() => setCircleMatchMode((m) => (m === 'any' ? 'all' : 'any'))}
                              title={t('filters.matchTitle')}
                            >
                              {circleMatchMode === 'any' ? t('filters.matchAny') : t('filters.matchAll')}
                            </button>
                          )}
                        </div>
                      </div>
                    )
                  })()}

                  <CustomFilterSection
                    fields={customFields}
                    rules={customRules}
                    onChange={setCustomRules}
                    source={allItems.length > 0 ? allItems : items}
                  />

                  {/* Drawer Footer */}
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      paddingTop: 10,
                      borderTop: '1px solid var(--border)',
                      gap: 10,
                    }}
                  >
                    <span style={{ fontSize: '0.8rem', color: 'var(--text-muted)' }}>
                      <strong>{albumCountText}</strong> {t('collection.ofTotal', { n: stats?.total_items || filterCounts.all })}
                    </span>
                    <div style={{ display: 'flex', gap: 8 }}>
                      {hasActiveFilter && (
                        <button
                          type="button"
                          className="btn btn-secondary"
                          style={{ padding: '5px 12px', fontSize: '0.8rem' }}
                          onClick={resetAllFilters}
                        >
                          {t('filters.resetAll')}
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-primary"
                        style={{ padding: '5px 14px', fontSize: '0.8rem' }}
                        onClick={() => setFiltersOpen(false)}
                      >
                        {t('common.done')}
                      </button>
                    </div>
                  </div>
                </div>
              )}
            </div>

            {(missingInFilter.length > 0 || missingInPlaylist.length > 0) && (
              <div
                role="alert"
                data-testid="custom-filter-missing"
                className="card"
                style={{ borderLeft: '3px solid #f87171', display: 'flex', flexDirection: 'column', gap: 8, marginBottom: 12 }}
              >
                <strong style={{ fontSize: '0.9rem' }}>{t('cff.missingTitle')}</strong>
                {missingInFilter.map((r) => (
                  <div key={`f-${r.field}`} style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap', fontSize: '0.84rem' }}>
                    <span className="wrap-any" style={{ flex: '1 1 220px' }}>{t('cff.missingText', { name: r.name })}</span>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      style={{ minHeight: 36 }}
                      onClick={() => setCustomRules((prev) => prev.filter((x) => x.field !== r.field))}
                    >
                      {t('cff.removeMissing')}
                    </button>
                  </div>
                ))}
                {activePlaylist && missingInPlaylist.length > 0 && (
                  <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap', fontSize: '0.84rem' }}>
                    <span className="wrap-any" style={{ flex: '1 1 220px' }}>
                      {t('cff.missingPlaylist', { pl: activePlaylist.name, name: missingInPlaylist.map((r) => r.name).join(', ') })}
                    </span>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      style={{ minHeight: 36 }}
                      onClick={() => setPlaylistModal({ open: true, editing: activePlaylist })}
                    >
                      {t('cff.editPlaylist')}
                    </button>
                  </div>
                )}
              </div>
            )}
            {loadingList && visibleItems.length === 0 ? (
              <div className="empty-state">{t('collection.loading')}</div>
            ) : visibleItems.length === 0 ? (
              <div className="empty-state">
                <Disc3 size={48} color="#4b5563" />
                <h3 style={{ color: 'var(--text)', fontSize: '1.1rem' }}>
                  {hasActiveFilter ? t('collection.noMatch') : t('collection.empty')}
                </h3>
                <p style={{ maxWidth: 340, fontSize: '0.88rem' }}>
                  {hasActiveFilter
                    ? t('collection.noMatchText')
                    : t('collection.emptyText')}
                </p>
                {hasActiveFilter ? (
                  <button className="btn btn-secondary" onClick={resetAllFilters}>
                    {t('filters.reset')}
                  </button>
                ) : (
                  <button className="btn btn-primary" onClick={() => setAddModalTab('scan')}>
                    <Plus size={18} /> {t('collection.addFirst')}
                  </button>
                )}
              </div>
            ) : viewMode === 'grid' ? (
              <div className="record-grid">
                {stackedGridGroups.slice(0, renderLimit).map((group) => {
                  const it = group[0]
                  const isStack = group.length > 1
                  const anySigned = group.some((g) => g.is_signed)
                  const totalValue = group.reduce((acc, g) => acc + (g.estimated_value ?? 0), 0)
                  const hasAnyValue = group.some((g) => g.estimated_value !== undefined)
                  const mediaLabelMap: Record<string, string> = { vinyl: t('mediaOne.vinyl'), cd: t('mediaOne.cd'), cassette: t('mediaOne.cassette'), other: t('mediaOne.other') }
                  const stackMediaLabel = (() => {
                    if (!isStack) return formatBadge(it)
                    const counts = new Map<string, number>()
                    for (const g of group) {
                      const lbl = mediaLabelMap[g.media_type] || t('mediaOne.other')
                      counts.set(lbl, (counts.get(lbl) || 0) + 1)
                    }
                    return Array.from(counts.entries())
                      .map(([lbl, n]) => `${n} ${lbl}`)
                      .join(' · ')
                  })()
                  const stackSubtitle = isStack ? groupSummary(group) : versionLabel(it) || variantLabel(it)
                  return (
                    <button
                      key={it.id}
                      className={`record-card ${isStack ? 'record-card-stacked' : ''}`}
                      onClick={() => (isStack ? setStackChooser(group) : setSelectedItem(it))}
                    >
                      <div className="cover-wrap">
                        {it.cover_url || it.thumb_url ? (
                          <img src={it.cover_url || it.thumb_url} alt={it.title} loading="lazy" />
                        ) : (
                          <div className="cover-placeholder">
                            <Disc3 size={44} />
                          </div>
                        )}
                        <span
                          className={`media-badge ${isStack ? 'media-badge-stack' : ''}`}
                          title={stackMediaLabel}
                        >
                          {isStack && <Copy size={10} style={{ marginRight: 4, verticalAlign: '-1px' }} />}
                          {stackMediaLabel}
                        </span>
                        {groupWriteState(group) && (
                          <span className="write-badge">
                            <WriteStatePill state={groupWriteState(group)!} />
                          </span>
                        )}
                        {anySigned && (
                          <span className="signed-badge">
                            <PenTool size={11} /> {t('filters.signed')}
                          </span>
                        )}
                      </div>
                      <div className="record-body">
                        <div className="record-title">{it.title}</div>
                        <div className="record-artist">{it.artist}</div>
                        <div
                          style={{
                            fontSize: '0.74rem',
                            color: 'var(--text-dim)',
                            whiteSpace: 'nowrap',
                            overflow: 'hidden',
                            textOverflow: 'ellipsis',
                          }}
                          title={isStack ? `${stackSubtitle} · ${locationsText(group)}` : versionLabel(it) || variantLabel(it)}
                        >
                          {stackSubtitle}
                        </div>
                        <div className="record-meta">
                          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5, minWidth: 0 }}>
                            {(() => {
                              const isOrigSort = sortBy === 'orig_year_desc' || sortBy === 'orig_year_asc'
                              const displayYear = isOrigSort
                                ? it.original_year || it.release_year
                                : it.release_year
                              const reissueHint =
                                it.original_year && it.release_year && it.original_year !== it.release_year
                                  ? t('record.yearHint', { orig: it.original_year, press: it.release_year })
                                  : undefined
                              return (
                                <span title={reissueHint}>
                                  {displayYear || '—'}
                                  {isOrigSort && reissueHint ? '*' : ''}
                                </span>
                              )
                            })()}
                          </span>
                          {isStack ? (
                            hasAnyValue ? (
                              <span style={{ color: 'var(--accent)', fontWeight: 600 }}>
                                {formatMoney(totalValue, it.value_currency)}
                              </span>
                            ) : (
                              <span>{tp('collection.items', group.length)}</span>
                            )
                          ) : it.estimated_value !== undefined ? (
                            <span style={{ color: 'var(--accent)', fontWeight: 600 }}>
                              {formatMoney(it.estimated_value, it.value_currency)}
                            </span>
                          ) : (
                            <span>{it.media_condition}</span>
                          )}
                        </div>
                        {(() => {
                          const locs = Array.from(
                            new Set(group.map((g) => (g.shelf_location || '').trim()).filter(Boolean))
                          )
                          if (locs.length === 0) return null
                          const locText = locs.join(' · ')
                          return (
                            <div
                              title={t('sync.shelf', { shelf: locText })}
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                gap: 4,
                                fontSize: '0.7rem',
                                color: '#6ee7b7',
                                opacity: 0.88,
                                marginTop: 2,
                                whiteSpace: 'nowrap',
                                overflow: 'hidden',
                                textOverflow: 'ellipsis',
                              }}
                            >
                              <MapPin size={11} style={{ flexShrink: 0 }} />
                              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>{locText}</span>
                            </div>
                          )
                        })()}
                      </div>
                    </button>
                  )
                })}
              </div>
            ) : (
              <div className="record-list">
                {stackedGridGroups.slice(0, renderLimit).map((group) => {
                  if (group.length > 1) {
                    const first = group[0]
                    return (
                      <button key={'g' + albumKey(first)} className="record-row" onClick={() => setStackChooser(group)}>
                        <div className="record-row-thumb">
                          {first.thumb_url || first.cover_url ? (
                            <img src={first.thumb_url || first.cover_url} alt="" style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                          ) : (
                            <Disc3 size={24} color="#6b7280" />
                          )}
                        </div>
                        <div style={{ minWidth: 0, flex: 1 }}>
                          <div className="record-title">{first.title}</div>
                          <div className="record-artist">
                            {first.artist} · <strong style={{ color: 'var(--accent)' }}>{groupSummary(group)}</strong>
                          </div>
                          <div style={{ fontSize: '0.74rem', color: '#6ee7b7' }}>{locationsText(group)}</div>
                        </div>
                      </button>
                    )
                  }
                  const it = group[0]
                  const dup = dupMap.get(it.id)
                  return (
                    <button key={it.id} className="record-row" onClick={() => setSelectedItem(it)}>
                      <div className="record-row-thumb">
                        {it.thumb_url || it.cover_url ? (
                          <img src={it.thumb_url || it.cover_url} alt="" style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                        ) : (
                          <Disc3 size={24} color="#6b7280" />
                        )}
                      </div>
                      <div style={{ minWidth: 0, flex: 1 }}>
                        <div className="record-title" style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                          <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>{it.title}</span>
                          {it.is_signed && (
                            <span className="signed-pill" style={{ flexShrink: 0, fontSize: '0.68rem', padding: '1px 6px' }}>
                              <PenTool size={10} /> {t('filters.signed')}
                            </span>
                          )}
                          {writeStates[it.id] && <WriteStatePill state={writeStates[it.id]} />}
                          {dup && (
                            <span className={`dup-pill ${dup.kind === 'pressing' ? 'dup-pill-pressing' : ''}`}>
                              <Copy size={10} />
                              {dup.kind === 'copy'
                                ? `${t('record.copyOf', { i: dup.index, n: dup.total })}${it.media_condition ? ` · ${it.media_condition}${it.sleeve_condition ? `/${it.sleeve_condition}` : ''}` : ''}`
                                : tp('collection.versions', dup.total)}
                            </span>
                          )}
                        </div>
                        <div className="record-artist">
                          {it.artist}{' '}
                          {(() => {
                            const isOrigSort = sortBy === 'orig_year_desc' || sortBy === 'orig_year_asc'
                            const yr = isOrigSort ? it.original_year || it.release_year : it.release_year
                            return yr ? `· ${yr}` : ''
                          })()}{' '}
                          · {versionLabel(it) || variantLabel(it)}
                          {it.shelf_location && (
                            <span style={{ color: '#6ee7b7', marginLeft: 6, display: 'inline-flex', alignItems: 'center', gap: 3 }}>
                              <MapPin size={11} /> {it.shelf_location}
                            </span>
                          )}
                        </div>
                      </div>
                      <div style={{ textAlign: 'right', flexShrink: 0 }}>
                        <div style={{ fontWeight: 700, fontSize: '0.9rem', color: 'var(--accent)' }}>
                          {formatMoney(it.estimated_value, it.value_currency)}
                        </div>
                      </div>
                    </button>
                  )
                })}
              </div>
            )}
            {hasMoreToRender && (
              <div
                ref={loadMoreRef}
                style={{ textAlign: 'center', padding: '18px 0', color: 'var(--text-dim)', fontSize: '0.82rem' }}
              >
                {t('collection.loadingMore')}
              </div>
            )}
          </>
        )}

        {activeTab === 'wantlist' && (
          <WantlistView
            items={wantlistItems}
            collectionItems={allItems.length > 0 ? allItems : items}
            defaultCurrency={user.currency}
            customFolders={user.custom_folders || []}
            defaultFolder={user.default_folder || ''}
            onChanged={loadWantlist}
            onMovedToVault={(created, openInEdit) => {
              setAllItems((prev) => [created, ...prev])
              loadCollection()
              loadStats()
              if (openInEdit) {
                setOpenSelectedInEdit(true)
                setSelectedItem(created)
              }
            }}
            notify={notify}
          />
        )}

        {activeTab === 'portfolio' && (
          <PortfolioView
            stats={stats}
            items={allItems.length > 0 ? allItems : items}
            ownerName={user.username}
            customFolders={user.custom_folders || []}
            onSelectRecord={(it) => setSelectedItem(it)}
          />
        )}

        {activeTab === 'settings' && (
          <SettingsView
            user={user}
            onUserUpdated={(u) => setUser(u)}
            onLoggedOut={() => {
              // Laufende Anfragen zählen nicht mehr, kein Hinweis
              listRequestSeq.current++
              setListLoadFailed(false)
              setLoadingList(false)
              setUser(null)
              setItems([])
              setStats(null)
            }}
            onCollectionImported={() => {
              loadCollection()
              loadStats()
            }}
            onOpenRecordById={(itemId) => {
              const found = (allItems.length > 0 ? allItems : items).find((x) => x.id === itemId)
              if (found) setSelectedItem(found)
            }}
            notify={notify}
          />
        )}
        {activeTab === 'admin' && user.is_admin && (
          <AdminView currentUserId={user.id} notify={notify} />
        )}
        <DiscogsDataNotice style={{ textAlign: 'center', padding: '16px 0 8px' }} />
      </main>

      {/* Mobile Bottom Navigation */}
      <nav className="bottom-nav">
        <button aria-label={t('nav.collection')} className={activeTab === 'collection' ? 'active' : ''} onClick={() => setActiveTab('collection')}>
          <Library size={21} />
          <span>{t('nav.collection')}</span>
        </button>
        <button aria-label={t('nav.wantlist')} className={activeTab === 'wantlist' ? 'active' : ''} onClick={() => setActiveTab('wantlist')}>
          <Heart size={21} />
          <span>{t('nav.wantlist')}</span>
        </button>
        <button className="scan-tab" aria-label={t('nav.scanAdd')} onClick={() => setAddModalTab('scan')}>
          <div className="scan-pill">
            <ScanBarcode size={22} />
          </div>
        </button>
        <button aria-label={t('nav.stats')} className={activeTab === 'portfolio' ? 'active' : ''} onClick={() => setActiveTab('portfolio')}>
          <TrendingUp size={21} />
          <span>{t('nav.statsShort')}</span>
        </button>
        <button aria-label={t('nav.settings')} className={activeTab === 'settings' ? 'active' : ''} onClick={() => setActiveTab('settings')}>
          <Settings size={21} />
          <span>{t('nav.settingsShort')}</span>
        </button>
      </nav>

      {addModalTab && (
        <AddRecordModal
          defaultCurrency={user.currency}
          customFolders={user.custom_folders || []}
          defaultFolder={user.default_folder || ''}
          existingItems={allItems.length > 0 ? allItems : items}
          initialTab={addModalTab}
          onClose={() => setAddModalTab(null)}
          onAdded={(item) => {
            setAllItems((prev) => [item, ...prev])
            loadCollection()
            loadStats()
          }}
          notify={notify}
        />
      )}

      {stackChooser && (
        <div className="modal-backdrop" onClick={() => setStackChooser(null)}>
          <div className="modal-panel" style={{ maxWidth: 520 }} onClick={(e) => e.stopPropagation()}>
            <div className="modal-header">
              <div>
                <h2 style={{ fontSize: '1.05rem', fontWeight: 700 }}>{stackChooser[0].title}</h2>
                <div style={{ fontSize: '0.82rem', color: 'var(--accent)', fontWeight: 600 }}>
                  {stackChooser[0].artist} · {groupSummary(stackChooser)}
                </div>
              </div>
              <button className="btn btn-secondary btn-sm" onClick={() => setStackChooser(null)}>
                {t('common.close')}
              </button>
            </div>
            <div className="modal-body" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {stackChooser.map((copy, idx) => (
                <button
                  key={copy.id}
                  type="button"
                  className="record-row"
                  style={{ width: '100%', textAlign: 'left' }}
                  onClick={() => {
                    setStackChooser(null)
                    setSelectedItem(copy)
                  }}
                >
                  <div className="record-row-thumb">
                    {copy.thumb_url || copy.cover_url ? (
                      <img src={copy.thumb_url || copy.cover_url} alt="" style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                    ) : (
                      <Disc3 size={24} color="#6b7280" />
                    )}
                  </div>
                  <div style={{ minWidth: 0, flex: 1 }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                      <span className="dup-pill">{t('record.copyN', { n: idx + 1 })}</span>
                      <span className="pl-badge" style={{ background: 'var(--accent-soft)', color: 'var(--accent)', fontSize: '0.7rem' }}>
                        {formatBadge(copy)}
                      </span>
                      <span className="pl-badge pl-neutral" style={{ fontSize: '0.7rem' }}>
                        {copy.media_condition || t('record.notGraded')}{copy.sleeve_condition ? ` / ${copy.sleeve_condition}` : ''}
                      </span>
                      {copy.is_signed && (
                        <span className="signed-pill" style={{ fontSize: '0.68rem', padding: '1px 6px' }}>
                          <PenTool size={10} /> {t('filters.signed')}
                        </span>
                      )}
                    </div>
                    <div style={{ fontSize: '0.8rem', color: 'var(--text-muted)', marginTop: 4 }}>
                      {versionLabel(copy) || [copy.release_year, copy.country, copy.label, copy.catalog_number].filter(Boolean).join(' · ')}
                    </div>
                    <div style={{ fontSize: '0.8rem', color: '#6ee7b7', marginTop: 2 }}>
                      {t('sync.shelf', { shelf: copy.shelf_location?.trim() || t('sync.noShelf') })}
                      {discogsStatusLabel(copy) ? ` · ${discogsStatusLabel(copy)}` : ''}
                    </div>
                    <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)', marginTop: 2 }}>
                      {variantLabel(copy)}
                      {copy.play_count > 0 ? ` · ${t('record.played', { n: copy.play_count })}` : ''}
                    </div>
                  </div>
                  <div style={{ textAlign: 'right', flexShrink: 0 }}>
                    <div style={{ fontWeight: 700, fontSize: '0.92rem', color: 'var(--accent)' }}>
                      {formatMoney(copy.estimated_value, copy.value_currency)}
                    </div>
                    {copy.purchase_price !== undefined && (
                      <div style={{ fontSize: '0.72rem', color: 'var(--text-dim)' }}>
                        {t('record.paid', { price: formatMoney(copy.purchase_price, copy.purchase_currency) })}
                      </div>
                    )}
                  </div>
                </button>
              ))}
            </div>
          </div>
        </div>
      )}


      {coverWallOpen && (
        <CoverWallModal
          items={activePlaylistId || fuzzyShown ? visibleItems : (allItems.length > 0 ? allItems : items)}
          ownerName={user.username}
          customFolders={user.custom_folders || []}
          initialFilter={activePlaylistId || fuzzyShown ? undefined : currentFilter}
          onClose={() => setCoverWallOpen(false)}
        />
      )}

      {bulkEditOpen && (
        <BulkEditModal
          items={visibleItems}
          customFolders={user.custom_folders || []}
          playlists={playlists}
          onApplied={(updatedPlaylists, undo) => {
            if (updatedPlaylists) setPlaylists(updatedPlaylists)
            setBulkUndo(undo && undo.changes.length > 0 ? undo : null)
            loadCollection()
            api
              .listCollection({ view: 'list' })
              .then((res) => setAllItems(res.items || []))
              .catch(() => {})
          }}
          onClose={() => setBulkEditOpen(false)}
          notify={notify}
        />
      )}

      {playlistModal.open && (
        <PlaylistModal
          allItems={allItems.length > 0 ? allItems : items}
          currentFilter={currentFilter}
          editingPlaylist={playlistModal.editing}
          initialMode={playlistModal.initialMode}
          fuzzySearch={listLocked}
          onSaved={(saved) => {
            setPlaylists((prev) => {
              const exists = prev.some((p) => p.id === saved.id)
              const next = exists ? prev.map((p) => (p.id === saved.id ? saved : p)) : [...prev, saved]
              return next.sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }))
            })
            setActivePlaylistId(saved.id)
          }}
          onDeleted={(id) => {
            setPlaylists((prev) => prev.filter((p) => p.id !== id))
            setActivePlaylistId((cur) => (cur === id ? null : cur))
          }}
          onClose={() => setPlaylistModal({ open: false })}
          notify={notify}
        />
      )}

      {selectedItem && (
        <RecordDetailModal
          item={selectedItem}
          customFolders={user.custom_folders || []}
          playlists={playlists}
          onPlaylistUpdated={(updatedPl) => {
            setPlaylists((prev) => prev.map((p) => (p.id === updatedPl.id ? updatedPl : p)))
          }}
          initialEditing={openSelectedInEdit}
          onClose={() => {
            setSelectedItem(null)
            setOpenSelectedInEdit(false)
          }}
          onUpdated={(updated) => {
            setSelectedItem(updated)
            setAllItems((prev) => prev.map((x) => (x.id === updated.id ? updated : x)))
            loadCollection()
            loadStats()
          }}
          onDeleted={(id) => {
            setItems((prev) => prev.filter((x) => x.id !== id))
            setAllItems((prev) => prev.filter((x) => x.id !== id))
            loadStats()
          }}
          onQuickFilter={({ q, genre, circle }) => {
            setSelectedItem(null)
            setActiveTab('collection')
            resetAllFilters()
            if (q !== undefined) {
              setSearchQ(q)
            } else if (genre !== undefined) {
              setGenreFilter(genre)
            } else if (circle !== undefined) {
              setSelectedCircles([circle])
            }
          }}
          notify={notify}
        />
      )}
    </div>
  )
}

// Leiste „Rückgängig“ nach der Mehrfachbearbeitung eigener Felder. Holt je
// Platte den vorigen Wert zurück, aber nur, wo das Feld seitdem unverändert ist.
function BulkUndoBar({
  undo,
  onDone,
  onClose,
}: {
  undo: { changes: CustomUndoChange[]; n: number }
  onDone: (msg?: string) => void
  onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    const id = window.setTimeout(onClose, 60000)
    return () => window.clearTimeout(id)
  }, [undo, onClose])
  return (
    <div
      role="status"
      data-testid="bulk-undo"
      className="toast"
      style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap', maxWidth: 'calc(100vw - 24px)' }}
    >
      <span style={{ flex: '1 1 160px' }}>{tp('bulk.customChanged', undo.n)}</span>
      <button
        type="button"
        className="btn btn-secondary btn-sm"
        style={{ minHeight: 36 }}
        disabled={busy}
        onClick={async () => {
          setBusy(true)
          try {
            const res = await api.undoCustomBulk(undo.changes)
            onDone(
              res.skipped > 0
                ? t('bulk.undoPartial', { n: res.restored, skipped: res.skipped })
                : tp('bulk.undone', res.restored),
            )
          } catch (err) {
            setBusy(false)
            onDone(err instanceof Error ? err.message : t('bulk.failed'))
          }
        }}
      >
        {t('cf.undo')}
      </button>
      <button type="button" aria-label={t('common.close')} style={{ minHeight: 36, minWidth: 36 }} onClick={onClose}>
        <X size={16} />
      </button>
    </div>
  )
}
