import type { CSSProperties } from 'react'
import { safeHref } from '../links'

// Hinweise laut Discogs-API-Bedingungen. Wortlaut an einer Stelle, damit er
// bei Bedarf leicht angepasst werden kann.

export const DISCOGS_DATA_NOTICE = 'Data provided by Discogs.'
export const DISCOGS_AFFILIATION_NOTICE =
  'This application uses Discogs’ API but is not affiliated with, sponsored or endorsed by Discogs. ‘Discogs’ is a trademark of Zink Media, LLC.'

// Kurzhinweis direkt bei angezeigten Discogs-Daten. href: Seite der Daten
// (z. B. das Release), sonst die Discogs-Startseite.
export function DiscogsDataNotice({ style, href }: { style?: CSSProperties; href?: string }) {
  return (
    <div style={{ fontSize: '0.72rem', color: 'var(--text-dim, var(--text-muted))', ...style }}>
      <a href={safeHref(href) || 'https://www.discogs.com/'} target="_blank" rel="noreferrer">
        {DISCOGS_DATA_NOTICE}
      </a>
    </div>
  )
}

// Vollständiger Hinweis (Daten, keine Verbindung zu Discogs, Marke)
export function DiscogsAttribution() {
  return (
    <div style={{ fontSize: '0.72rem', color: 'var(--text-dim, var(--text-muted))', display: 'flex', flexDirection: 'column', gap: 2 }}>
      <a href="https://www.discogs.com/" target="_blank" rel="noreferrer">
        {DISCOGS_DATA_NOTICE}
      </a>
      <span>{DISCOGS_AFFILIATION_NOTICE}</span>
    </div>
  )
}
