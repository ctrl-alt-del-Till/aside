import { X } from 'lucide-react'
import { useI18n } from '../i18n'

// Etikett eines aktiven Filters mit ✕. Lange Texte werden mit … gekürzt, der
// volle Text steht im title; das ✕ bleibt immer sichtbar und antippbar.
export function FilterChip({ label, onRemove, small }: { label: string; onRemove: () => void; small?: boolean }) {
  const { t } = useI18n()
  return (
    <button
      type="button"
      className="pill active filter-chip"
      style={small ? { fontSize: '0.75rem' } : undefined}
      onClick={onRemove}
      title={t('chip.remove', { v: label })}
    >
      <span className="filter-chip-label">{label}</span>
      <X size={12} />
    </button>
  )
}
