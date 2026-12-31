import type { ReactNode } from 'react'

// Ausklappfeld für lange Listen (Sicherungen, Papierkorb), standardmäßig zu.
// Die Kopfzeile ist mindestens 36 px hoch und nennt z. B. Anzahl und Größe.
export function Collapsible({ title, meta, children, testId }: { title: ReactNode; meta?: ReactNode; children: ReactNode; testId?: string }) {
  return (
    <details data-testid={testId} style={{ borderTop: '1px solid var(--border)', paddingTop: 4 }}>
      <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: '0.9rem', lineHeight: '20px', padding: '8px 0', minHeight: 36 }}>
        {title}
        {meta != null && <span style={{ fontWeight: 400, color: 'var(--text-muted)', fontSize: '0.82rem' }}> · {meta}</span>}
      </summary>
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 6 }}>{children}</div>
    </details>
  )
}
