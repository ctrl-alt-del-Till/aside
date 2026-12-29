import { describe, expect, it } from 'vitest'
import { safeHref } from '../src/links'

describe('safeHref', () => {
  it('lässt nur https-Links zu', () => {
    expect(safeHref('https://www.discogs.com/release/1')).toBe('https://www.discogs.com/release/1')
    for (const bad of ['javascript:alert(1)', 'JavaScript:alert(1)', ' javascript:alert(1)', 'data:text/html,x', 'http://www.discogs.com/', 'vbscript:x', '', null, undefined]) {
      expect(safeHref(bad as string)).toBeUndefined()
    }
  })
})
