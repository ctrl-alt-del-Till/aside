// Quelle aller Texte der Oberfläche (Deutsch). en.ts muss dieselben Schlüssel haben.
// Platzhalter: {name}. Mehrzahl: Schlüssel mit _one und _other, Zahl als {n}.
// Servertexte: srv.<code> (backend/messages.go), Feldnamen: field.<schlüssel>.
export const de = {
  // Allgemein
  'common.save': "Speichern",
  'common.cancel': "Abbrechen",
  'common.close': "Schließen",
  'common.delete': "Löschen",
  'common.edit': "Bearbeiten",
  'common.back': "Zurück",
  'common.loading': "Lädt …",
  'common.saving': "Speichert …",
  'common.yes': "Ja",
  'common.no': "Nein",
  'common.ok': "OK",
  'common.search': "Suchen",
  'common.retry': "Erneut versuchen",
  'common.error': "Fehler",
  'common.none': "keine",
  'common.unknown': "unbekannt",
  // Sammlung, Mehrzahl
  'collection.items_one': "{n} Exemplar",
  'collection.items_other': "{n} Exemplare",
  'collection.albums_one': "{n} Album",
  'collection.albums_other': "{n} Alben",
  'collection.versions_one': "{n} Version",
  'collection.versions_other': "{n} Versionen",
  // Servertexte (Auswahl, Rest folgt mit backend/messages.go)
  'srv.sync_busy': "Es läuft bereits ein Abgleich, ein Neueinlesen oder eine Wiederherstellung.",
  'srv.sync_load_failed': "Laden von Discogs fehlgeschlagen, es wurde nichts geändert: {detail}",
  // @@ENDE
}

export type MessageKey = keyof typeof de
