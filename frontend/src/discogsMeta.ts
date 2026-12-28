import { useEffect, useState } from 'react'
import { api } from './api'

// Namen der Discogs-Ordner und -Felder, einmal pro Sitzung geladen.
export interface DiscogsMeta {
  folders: Record<number, string>
  fields: Array<{ id: number; name: string }>
  writeMode: 'off' | 'dry-run' | 'on'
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
      }))
      .catch(() => {
        cache = null
        return { folders: {}, fields: [], writeMode: 'off' as const }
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
