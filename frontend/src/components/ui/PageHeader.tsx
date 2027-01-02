import { ChevronLeft } from 'lucide-react'
import type { ReactNode } from 'react'

// Kopf einer Seite: großer Titel, daneben kleine Angabe (z. B. Anzahl), rechts
// Aktionen (z. B. Drei-Punkte-Menü). Optional darüber „‹ Zurück“.
export function PageHeader({
  title,
  meta,
  back,
  actions,
}: {
  title: string
  meta?: ReactNode
  back?: { label: string; onClick: () => void }
  actions?: ReactNode
}) {
  return (
    <header className="ui-page-header">
      {back && (
        <button type="button" className="ui-back" onClick={back.onClick}>
          <ChevronLeft size={20} aria-hidden="true" />
          <span>{back.label}</span>
        </button>
      )}
      <div className="ui-page-header-row">
        <h1 className="ui-page-title">
          {title}
          {meta != null && <span className="ui-page-meta">{meta}</span>}
        </h1>
        {actions && <div className="ui-page-actions">{actions}</div>}
      </div>
    </header>
  )
}
