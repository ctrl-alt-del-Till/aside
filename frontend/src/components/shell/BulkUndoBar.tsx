import { X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { api, type CustomUndoChange } from '../../api'
import { t, tp } from '../../i18n'

// Leiste „Rückgängig“ nach der Mehrfachbearbeitung eigener Felder. Holt je
// Platte den vorigen Wert zurück, aber nur, wo das Feld seitdem unverändert ist.
export function BulkUndoBar({
  undo,
  onDone,
  onClose,
}: {
  undo: { changes: CustomUndoChange[]; n: number }
  onDone: (msg?: string) => void
  onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    const id = window.setTimeout(onClose, 60000)
    return () => window.clearTimeout(id)
  }, [undo, onClose])
  return (
    <div
      role="status"
      data-testid="bulk-undo"
      className="toast"
      style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap', maxWidth: 'calc(100vw - 24px)' }}
    >
      <span style={{ flex: '1 1 160px' }}>{tp('bulk.customChanged', undo.n)}</span>
      <button
        type="button"
        className="btn btn-secondary btn-sm"
        style={{ minHeight: 36 }}
        disabled={busy}
        onClick={async () => {
          setBusy(true)
          try {
            const res = await api.undoCustomBulk(undo.changes)
            onDone(
              res.skipped > 0
                ? t('bulk.undoPartial', { n: res.restored, skipped: res.skipped })
                : tp('bulk.undone', res.restored),
            )
          } catch (err) {
            setBusy(false)
            onDone(err instanceof Error ? err.message : t('bulk.failed'))
          }
        }}
      >
        {t('cf.undo')}
      </button>
      <button type="button" aria-label={t('common.close')} style={{ minHeight: 36, minWidth: 36 }} onClick={onClose}>
        <X size={16} />
      </button>
    </div>
  )
}
