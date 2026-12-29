import { useEffect, useSyncExternalStore } from 'react'
import { api } from './api'

// Status je Platte in der Warteschlange zu Discogs: nur Exemplare mit offenem
// Eintrag („wartet“ oder „Fehler“). Fehlt ein Exemplar, ist es synchron.

export type WriteState = 'pending' | 'failed'

let current: Record<string, WriteState> = {}
let loading: Promise<void> | null = null
let loadedOnce = false
const listeners = new Set<() => void>()

export function refreshOutboxItems(): Promise<void> {
  if (!loading) {
    loading = api
      .outboxItems()
      .then((r) => {
        current = r.items || {}
        loadedOnce = true
        listeners.forEach((l) => l())
      })
      .catch(() => {})
      .finally(() => {
        loading = null
      })
  }
  return loading
}

export function useOutboxItems(): Record<string, WriteState> {
  const items = useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => current,
  )
  if (!loadedOnce && !loading) void refreshOutboxItems()
  // Solange etwas wartet, regelmäßig nachsehen.
  const waiting = Object.keys(items).length > 0
  useEffect(() => {
    if (!waiting) return
    const id = window.setInterval(() => void refreshOutboxItems(), 20000)
    return () => window.clearInterval(id)
  }, [waiting])
  return items
}
