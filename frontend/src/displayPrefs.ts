import { useSyncExternalStore } from 'react'

// Anzeige-Einstellungen je Gerät (localStorage), nicht im Konto und nicht in
// der Sicherung. Die Auswahl dafür kommt mit „Anzeige und Sprache“ (O1b).
export interface DisplayPrefs {
  // Text unter den Symbolen der unteren Leiste
  navLabels: boolean
}

const KEY = 'aside.display'
const DEFAULTS: DisplayPrefs = { navLabels: false }

function read(): DisplayPrefs {
  try {
    const raw = localStorage.getItem(KEY)
    if (!raw) return DEFAULTS
    const p = JSON.parse(raw) as Partial<DisplayPrefs>
    return { navLabels: p.navLabels === true }
  } catch {
    return DEFAULTS
  }
}

let current = read()
const listeners = new Set<() => void>()

export function setDisplayPrefs(patch: Partial<DisplayPrefs>) {
  current = { ...current, ...patch }
  try {
    localStorage.setItem(KEY, JSON.stringify(current))
  } catch {
    // ignore storage errors
  }
  listeners.forEach((l) => l())
}

export function useDisplayPrefs(): DisplayPrefs {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => current,
  )
}
