import { useSyncExternalStore } from 'react'
import { api } from './api'
import type { LocationList } from './types'

// Gemeinsame Liste der Standorte für Auswahl und Verwaltung. Nach jeder
// Änderung liefert der Server die neue Liste; alle Ansichten folgen ihr.

let current: LocationList = { locations: [], similar: [] }
let loaded = false
let loading: Promise<void> | null = null
const listeners = new Set<() => void>()

export function setLocationList(list: LocationList) {
  current = { locations: list.locations || [], similar: list.similar || [] }
  loaded = true
  listeners.forEach((l) => l())
}

export function refreshLocations(): Promise<void> {
  if (!loading) {
    loading = api
      .listLocations()
      .then(setLocationList)
      .catch(() => {})
      .finally(() => {
        loading = null
      })
  }
  return loading
}

export function useLocations(): LocationList {
  const list = useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => current,
  )
  if (!loaded && !loading) void refreshLocations()
  return list
}

// Zuletzt genutzte Orte, je Gerät, neueste zuerst.
const RECENT_KEY = 'aside.recentLocations'
const RECENT_MAX = 5

export function recentLocations(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(RECENT_KEY) || '[]')
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string').slice(0, RECENT_MAX) : []
  } catch {
    return []
  }
}

export function rememberLocation(path: string) {
  if (!path.trim()) return
  const key = path.toLowerCase()
  const next = [path, ...recentLocations().filter((p) => p.toLowerCase() !== key)].slice(0, RECENT_MAX)
  try {
    localStorage.setItem(RECENT_KEY, JSON.stringify(next))
  } catch {
    // ignore storage errors
  }
}

// Ähnliche Schreibweise wie im Server: ohne Leerzeichen, Bindestriche, Unterstriche.
export function similarKey(s: string): string {
  return s.toLowerCase().replace(/[\s\-_–]/g, '')
}

export function leafOf(path: string): string {
  const segs = path.split(' / ')
  return segs[segs.length - 1]
}

export function parentOf(path: string): string {
  const segs = path.split(' / ')
  return segs.slice(0, -1).join(' / ')
}

// isUnder: path ist parent selbst oder liegt darunter (segmentweise, ohne Groß-/Kleinschreibung).
export function isUnder(path: string, parent: string): boolean {
  const a = path.toLowerCase().split(' / ')
  const b = parent.toLowerCase().split(' / ')
  return a.length >= b.length && b.every((s, i) => a[i] === s)
}

// moveSibling: Ort samt Unterfächern um eine Stelle unter seinen Geschwistern
// verschieben. paths ist die Liste in Reihenfolge (Eltern vor Kindern).
// Liefert die neue vollständige Reihenfolge oder null.
export function moveSibling(paths: string[], path: string, dir: -1 | 1): string[] | null {
  type Node = { path: string; children: Node[] }
  const root: Node = { path: '', children: [] }
  const byKey = new Map<string, Node>()
  for (const p of paths) {
    const node: Node = { path: p, children: [] }
    const parent = byKey.get(parentOf(p).toLowerCase()) ?? root
    parent.children.push(node)
    byKey.set(p.toLowerCase(), node)
  }
  const parent = byKey.get(parentOf(path).toLowerCase()) ?? root
  const i = parent.children.findIndex((n) => n.path === path)
  const j = i + dir
  if (i < 0 || j < 0 || j >= parent.children.length) return null
  ;[parent.children[i], parent.children[j]] = [parent.children[j], parent.children[i]]
  const out: string[] = []
  const walk = (n: Node) => n.children.forEach((c) => (out.push(c.path), walk(c)))
  walk(root)
  return out
}
