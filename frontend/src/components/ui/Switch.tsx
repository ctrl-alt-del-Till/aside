import { useId, type ReactNode } from 'react'

// Schalter als ganze Zeile (role="switch"): Name, Erklärung, Schiebeschalter.
// Die ganze Zeile ist die Tippfläche.
export function SwitchRow({
  label,
  description,
  checked,
  onChange,
  disabled,
  testId,
}: {
  label: ReactNode
  description?: ReactNode
  checked: boolean
  onChange: (next: boolean) => void
  disabled?: boolean
  testId?: string
}) {
  const id = useId()
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-labelledby={`${id}-l`}
      aria-describedby={description != null ? `${id}-d` : undefined}
      className="ui-row ui-row-button ui-switch-row"
      disabled={disabled}
      onClick={() => onChange(!checked)}
      data-testid={testId}
    >
      <span className="ui-row-text">
        <span className="ui-row-label" id={`${id}-l`}>{label}</span>
        {description != null && (
          <span className="ui-row-desc" id={`${id}-d`}>
            {description}
          </span>
        )}
      </span>
      <span className={`ui-switch${checked ? ' on' : ''}`} aria-hidden="true">
        <span className="ui-switch-knob" />
      </span>
    </button>
  )
}
