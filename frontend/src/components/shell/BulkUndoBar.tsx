import { useState } from 'react'
import { api, type CustomUndoChange } from '../../api'
import { t, tp } from '../../i18n'
import { UndoNotice } from '../ui/UndoNotice'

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
  return (
    <UndoNotice
      key={undo.changes.length + ':' + undo.n}
      testId="bulk-undo"
      message={tp('bulk.customChanged', undo.n)}
      actionLabel={t('cf.undo')}
      busy={busy}
      timeoutMs={60000}
      onClose={onClose}
      onAction={async () => {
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
    />
  )
}
