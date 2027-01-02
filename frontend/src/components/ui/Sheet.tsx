import { X } from 'lucide-react'
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { t } from '../../i18n'

// Blatt von unten (role="dialog", aria-modal).
// - Fokus bleibt im Blatt (Tab und Umschalt+Tab laufen im Kreis) und geht beim
//   Schließen an das Element zurück, das vorher den Fokus hatte.
// - Esc, Tippen auf den Hintergrund, der Schließen-Knopf und Zurück (Taste,
//   Geste) schließen es. Dafür legt das Blatt einen History-Eintrag an; Zurück
//   führt also eine Ebene zurück, nicht aus der App.
// - Der Inhalt dahinter scrollt nicht mit; seine Scrollposition bleibt.
// - Das Blatt passt sich dem sichtbaren Bereich an (visualViewport), damit die
//   Bildschirmtastatur am iPhone kein Feld verdeckt; ein fokussiertes Feld wird
//   in den sichtbaren Bereich geholt.
// Der Aufrufer zeigt das Blatt nur, solange es offen ist, und setzt in onClose
// seinen Zustand zurück.

const stack: string[] = []
let lockCount = 0
let lockedScrollY = 0

function lockScroll() {
  if (lockCount++ > 0) return
  lockedScrollY = window.scrollY
  const b = document.body.style
  b.position = 'fixed'
  b.top = `-${lockedScrollY}px`
  b.left = '0'
  b.right = '0'
  b.overflow = 'hidden'
}

function unlockScroll() {
  if (--lockCount > 0) return
  const b = document.body.style
  b.position = ''
  b.top = ''
  b.left = ''
  b.right = ''
  b.overflow = ''
  window.scrollTo(0, lockedScrollY)
}

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

function focusables(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((el) => el.getClientRects().length > 0)
}

function useVisualViewport() {
  const [vv, setVv] = useState<{ top: number; height: number } | null>(null)
  useEffect(() => {
    const v = window.visualViewport
    if (!v) return
    const update = () => setVv({ top: v.offsetTop, height: v.height })
    update()
    v.addEventListener('resize', update)
    v.addEventListener('scroll', update)
    return () => {
      v.removeEventListener('resize', update)
      v.removeEventListener('scroll', update)
    }
  }, [])
  return vv
}

export function Sheet({
  title,
  onClose,
  children,
  footer,
  testId,
}: {
  title: string
  onClose: () => void
  children: ReactNode
  footer?: ReactNode
  testId?: string
}) {
  const id = useId()
  const panelRef = useRef<HTMLDivElement>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose
  const mounted = useRef(false)
  const closedByHistory = useRef(false)
  const opener = useRef<Element | null>(null)
  const vv = useVisualViewport()

  // Fokus merken, bevor das Blatt ihn übernimmt.
  if (opener.current === null && typeof document !== 'undefined') opener.current = document.activeElement

  // History-Eintrag, Stapel, Scrollsperre. Die Sperre und der Eintrag
  // überstehen das doppelte Einhängen im StrictMode (Prüfung im Timeout).
  useLayoutEffect(() => {
    mounted.current = true
    stack.push(id)
    lockScroll()
    if ((window.history.state as { asideSheet?: string } | null)?.asideSheet !== id) {
      window.history.pushState({ ...(window.history.state || {}), asideSheet: id }, '')
    }
    const onPop = () => {
      if ((window.history.state as { asideSheet?: string } | null)?.asideSheet === id) return
      // Nur das oberste Blatt schließt; darunter liegende bleiben offen.
      if (stack[stack.length - 1] !== id) return
      closedByHistory.current = true
      onCloseRef.current()
    }
    window.addEventListener('popstate', onPop)
    const back = opener.current
    return () => {
      mounted.current = false
      window.removeEventListener('popstate', onPop)
      const i = stack.lastIndexOf(id)
      if (i >= 0) stack.splice(i, 1)
      unlockScroll()
      window.setTimeout(() => {
        if (mounted.current) return
        if (!closedByHistory.current && (window.history.state as { asideSheet?: string } | null)?.asideSheet === id) {
          window.history.back()
        }
        if (back instanceof HTMLElement && document.contains(back)) back.focus({ preventScroll: true })
      }, 0)
    }
  }, [id])

  // Anfangsfokus: erstes Eingabefeld, sonst das Blatt selbst.
  useEffect(() => {
    const panel = panelRef.current
    if (!panel) return
    const first = panel.querySelector<HTMLElement>('[data-autofocus]') || panel
    first.focus({ preventScroll: true })
  }, [])

  const requestClose = useCallback(() => {
    if ((window.history.state as { asideSheet?: string } | null)?.asideSheet === id) {
      // popstate schließt dann das Blatt
      window.history.back()
    } else {
      onCloseRef.current()
    }
  }, [id])

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (stack[stack.length - 1] !== id) return
    if (e.key === 'Escape') {
      e.stopPropagation()
      e.preventDefault()
      requestClose()
      return
    }
    if (e.key !== 'Tab') return
    const panel = panelRef.current
    if (!panel) return
    const list = focusables(panel)
    if (list.length === 0) {
      e.preventDefault()
      panel.focus()
      return
    }
    const first = list[0]
    const last = list[list.length - 1]
    const active = document.activeElement
    if (e.shiftKey && (active === first || active === panel || !panel.contains(active))) {
      e.preventDefault()
      last.focus()
    } else if (!e.shiftKey && (active === last || !panel.contains(active))) {
      e.preventDefault()
      first.focus()
    }
  }

  // Fokus, der das Blatt verlässt (z. B. per Klick daneben), zurückholen.
  useEffect(() => {
    const onFocusIn = (e: FocusEvent) => {
      const panel = panelRef.current
      if (!panel || stack[stack.length - 1] !== id) return
      if (e.target instanceof Node && !panel.contains(e.target)) panel.focus({ preventScroll: true })
    }
    document.addEventListener('focusin', onFocusIn)
    return () => document.removeEventListener('focusin', onFocusIn)
  }, [id])

  // Fokussiertes Feld über der Tastatur halten.
  const onFocusField = (e: React.FocusEvent) => {
    const el = e.target as HTMLElement
    if (!/^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName)) return
    window.setTimeout(() => el.scrollIntoView({ block: 'nearest' }), 300)
  }

  const style = vv ? { top: vv.top, height: vv.height, bottom: 'auto' } : undefined

  return createPortal(
    <div
      className="ui-sheet-backdrop"
      style={style}
      onClick={(e) => {
        if (e.target === e.currentTarget) requestClose()
      }}
      data-testid={testId ? `${testId}-backdrop` : undefined}
    >
      <div
        ref={panelRef}
        className="ui-sheet"
        role="dialog"
        aria-modal="true"
        aria-labelledby={`${id}-t`}
        tabIndex={-1}
        onKeyDown={onKeyDown}
        onFocus={onFocusField}
        data-testid={testId}
      >
        <div className="ui-sheet-handle" aria-hidden="true" />
        <div className="ui-sheet-head">
          <h2 className="ui-sheet-title" id={`${id}-t`}>
            {title}
          </h2>
          <button type="button" className="ui-sheet-close" aria-label={t('common.close')} onClick={requestClose}>
            <X size={20} aria-hidden="true" />
          </button>
        </div>
        <div ref={bodyRef} className="ui-sheet-body">
          {children}
        </div>
        {footer && <div className="ui-sheet-footer">{footer}</div>}
      </div>
    </div>,
    document.body,
  )
}
