import { describe, expect, it } from 'vitest'
import { isUnder, moveSibling, similarKey } from '../src/locations'

const order = ['A', 'A / 1', 'A / 2', 'A / 2 / x', 'B', 'B / 1', 'C']

describe('Standorte', () => {
  it('verschiebt einen Ort samt Unterfächern unter seinen Geschwistern', () => {
    expect(moveSibling(order, 'B', -1)).toEqual(['B', 'B / 1', 'A', 'A / 1', 'A / 2', 'A / 2 / x', 'C'])
    expect(moveSibling(order, 'A / 2', -1)).toEqual(['A', 'A / 2', 'A / 2 / x', 'A / 1', 'B', 'B / 1', 'C'])
    expect(moveSibling(order, 'C', 1)).toBeNull()
    expect(moveSibling(order, 'A', -1)).toBeNull()
  })
  it('vergleicht segmentweise ohne Groß-/Kleinschreibung', () => {
    expect(isUnder('Regal / Fach 2', 'regal')).toBe(true)
    expect(isUnder('Regal 10', 'Regal 1')).toBe(false)
    expect(isUnder('Regal', 'Regal / Fach')).toBe(false)
  })
  it('ähnliche Schreibweisen, aber nie Regal 1 und Regal 2', () => {
    expect(similarKey('Regal1')).toBe(similarKey('Regal 1'))
    expect(similarKey('Regal-1')).toBe(similarKey('regal 1'))
    expect(similarKey('Regal 1')).not.toBe(similarKey('Regal 2'))
  })
})
