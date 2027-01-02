import { ChevronRight } from 'lucide-react'
import type { ReactNode } from 'react'

// Zeile einer Liste ohne Rahmen: Name links, Wert rechts, optional Pfeil.
// Mit onClick eine Schaltfläche (mindestens 44 px hoch), sonst reine Anzeige.
export function Row({
  label,
  value,
  description,
  onClick,
  chevron,
  trailing,
  danger,
  testId,
}: {
  label: ReactNode
  value?: ReactNode
  description?: ReactNode
  onClick?: () => void
  chevron?: boolean
  trailing?: ReactNode
  danger?: boolean
  testId?: string
}) {
  const body = (
    <>
      <span className="ui-row-text">
        <span className={`ui-row-label${danger ? ' ui-danger' : ''}`}>{label}</span>
        {description != null && <span className="ui-row-desc">{description}</span>}
      </span>
      {value != null && <span className="ui-row-value">{value}</span>}
      {trailing}
      {chevron && <ChevronRight size={18} className="ui-row-chevron" aria-hidden="true" />}
    </>
  )
  if (onClick) {
    return (
      <button type="button" className="ui-row ui-row-button" onClick={onClick} data-testid={testId}>
        {body}
      </button>
    )
  }
  return (
    <div className="ui-row" data-testid={testId}>
      {body}
    </div>
  )
}
