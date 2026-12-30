import { useEffect, useState } from 'react'
import { api } from './api'
import type { FieldMap } from './types'

// Namen der Discogs-Ordner und -Felder, einmal pro Sitzung geladen.
export interface DiscogsMeta {
  folders: Record<number, string>
  fields: Array<{ id: number; name: string }>
  writeMode: 'off' | 'dry-run' | 'on'
  // Zugeordnete Discogs-Felder für Zustand und Notizen (0 = keines)
  fieldMap: Pick<FieldMap, 'media' | 'sleeve' | 'notes'>
}

const noFields = { media: 0, sleeve: 0, notes: 0 }

// Lässt sich das Feld eines verknüpften Exemplars ändern? Nur mit
// Schreibmodus dry-run oder on und zugeordnetem Discogs-Feld.
export function discogsFieldEditable(meta: DiscogsMeta | null, role: 'media' | 'sleeve' | 'notes'): boolean {
  return !!meta && meta.writeMode !== 'off' && meta.fieldMap[role] > 0
}

let cache: Promise<DiscogsMeta> | null = null

export function loadDiscogsMeta(force = false): Promise<DiscogsMeta> {
  if (!cache || force) {
    cache = api
      .syncStatus()
      .then((st) => ({
        folders: Object.fromEntries(st.folders.map((f) => [f.id, f.name])),
        fields: st.fields.map((f) => ({ id: f.id, name: f.name })),
        writeMode: st.write_mode,
        fieldMap: st.field_map ? { media: st.field_map.media, sleeve: st.field_map.sleeve, notes: st.field_map.notes } : noFields,
      }))
      .catch(() => {
        cache = null
        return { folders: {}, fields: [], writeMode: 'off' as const, fieldMap: noFields }
      })
  }
  return cache
}

export function useDiscogsMeta(): DiscogsMeta | null {
  const [meta, setMeta] = useState<DiscogsMeta | null>(null)
  useEffect(() => {
    let alive = true
    loadDiscogsMeta().then((m) => alive && setMeta(m))
    return () => {
      alive = false
    }
  }, [])
  return meta
}
