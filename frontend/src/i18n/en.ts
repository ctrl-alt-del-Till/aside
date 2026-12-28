import type { MessageKey } from './de'

// Englisch (britisch). Gleiche Schlüssel wie de.ts, sonst scheitert tsc.
export const en: Record<MessageKey, string> = {
  // Allgemein
  'common.save': "Save",
  'common.cancel': "Cancel",
  'common.close': "Close",
  'common.delete': "Delete",
  'common.edit': "Edit",
  'common.back': "Back",
  'common.loading': "Loading…",
  'common.saving': "Saving…",
  'common.yes': "Yes",
  'common.no': "No",
  'common.ok': "OK",
  'common.search': "Search",
  'common.retry': "Try again",
  'common.error': "Error",
  'common.none': "none",
  'common.unknown': "unknown",
  // Sammlung, Mehrzahl
  'collection.items_one': "{n} copy",
  'collection.items_other': "{n} copies",
  'collection.albums_one': "{n} album",
  'collection.albums_other': "{n} albums",
  'collection.versions_one': "{n} version",
  'collection.versions_other': "{n} versions",
  // Servertexte (Auswahl, Rest folgt mit backend/messages.go)
  'srv.sync_busy': "A sync, re-import or restore is already running.",
  'srv.sync_load_failed': "Loading from Discogs failed, nothing was changed: {detail}",
  // @@ENDE
}
