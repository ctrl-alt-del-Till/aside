import { X } from 'lucide-react'
import { useEffect, useRef, type ReactNode } from 'react'
import { t } from '../../i18n'

// Hinweis unten mit „Rückgängig“ (oder einer anderen Aktion) und Schließen.
// Verschwindet nach timeoutMs von selbst; über der unteren Leiste.
export function UndoNotice({
  message,
  actionLabel,
  onAction,
  onClose,
  busy,
  timeoutMs = 10000,
  testId,
}: {
  message: ReactNode
  actionLabel: string
  onAction: () => void
  onClose: () => void
  busy?: boolean
  timeoutMs?: number
  testId?: string
}) {
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  // Zeit läuft ab dem Erscheinen, nicht ab jedem neuen Zeichnen.
  useEffect(() => {
    if (!timeoutMs) return
    const id = window.setTimeout(() => closeRef.current(), timeoutMs)
    return () => window.clearTimeout(id)
  }, [timeoutMs])
  return (
    <div className="ui-undo" role="status" data-testid={testId}>
      <span className="ui-undo-text">{message}</span>
      <button type="button" className="ui-undo-action" disabled={busy} onClick={onAction}>
        {actionLabel}
      </button>
      <button type="button" className="ui-undo-close" aria-label={t('common.close')} onClick={onClose}>
        <X size={18} aria-hidden="true" />
      </button>
    </div>
  )
}
