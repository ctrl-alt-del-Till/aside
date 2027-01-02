import { X } from 'lucide-react'
import type { ReactNode } from 'react'
import { t } from '../../i18n'

// Chip für einen aktiven Filter oder eine aktive Playlist. Mit onRemove ein
// Knopf „entfernen“ (Tippfläche 44 × 44 px), optional antippbar (onClick).
export function Chip({
  label,
  icon,
  onClick,
  onRemove,
  testId,
}: {
  label: string
  icon?: ReactNode
  onClick?: () => void
  onRemove?: () => void
  testId?: string
}) {
  return (
    <span className={`ui-chip${onRemove ? ' removable' : ''}`} data-testid={testId}>
      {onClick ? (
        <button type="button" className="ui-chip-body" onClick={onClick}>
          {icon}
          <span className="ui-chip-label">{label}</span>
        </button>
      ) : (
        <span className="ui-chip-body">
          {icon}
          <span className="ui-chip-label">{label}</span>
        </span>
      )}
      {onRemove && (
        <button type="button" className="ui-chip-remove" aria-label={t('ui.chipRemove', { label })} onClick={onRemove}>
          <X size={14} aria-hidden="true" />
        </button>
      )}
    </span>
  )
}
