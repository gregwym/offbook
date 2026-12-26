import { X } from 'lucide-react'
import { useEffect, useId, useLayoutEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { keepScroll } from '../lib/keptScroll'

const widths = {
  md: 'md:max-w-[29.75rem]',
  lg: 'md:max-w-[39.875rem]',
  xl: 'md:max-w-[60rem]',
} as const

const looks = {
  // A drawer on the right edge keeps the page it came from in sight.
  drawer: {
    backdrop: 'md:justify-end',
    panel: 'max-h-[94dvh] rounded-t-2xl md:h-full md:max-h-none md:rounded-none shadow-sheet',
  },
  // A short question.
  dialog: {
    backdrop: 'md:items-center md:justify-center md:p-6',
    panel: 'max-h-[94dvh] rounded-t-2xl md:rounded-2xl shadow-float',
  },
  // Work that needs the whole screen, such as Organize.
  full: {
    backdrop: 'md:items-center md:justify-center md:p-6',
    panel: 'h-dvh md:h-full md:max-w-[84rem] md:rounded-2xl shadow-float',
  },
} as const

// Open sheets, newest last. Escape and Tab belong to the newest one.
const open: symbol[] = []
// The page scrolls again once the last sheet is gone, in whatever order they go.
let pageOverflow = ''

const FOCUSABLE = 'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),summary,[tabindex]:not([tabindex="-1"])'

// ModalShell is the frame of every form and detail: a drawer on a computer or
// tablet, a sheet from the bottom edge on a phone. The heading and any
// `.sheet-foot` stay in view while the middle scrolls, so the actions are
// reachable however long the form gets (#548).
export function ModalShell({
  title,
  sub,
  children,
  onClose,
  closeDisabled = false,
  dismissable = false,
  size = 'md',
  look = 'drawer',
  headerExtra,
  place,
  'aria-label': ariaLabel,
}: {
  title: ReactNode
  sub?: ReactNode
  children: ReactNode
  onClose: () => void
  closeDisabled?: boolean
  // A click beside the sheet closes it. Leave it off where typing would be lost.
  dismissable?: boolean
  size?: keyof typeof widths
  look?: keyof typeof looks
  // Goes under the title and stays in view, such as steps or a search box.
  headerExtra?: ReactNode
  // Names the history entry the sheet belongs to, so the way back to it finds
  // it scrolled as it was.
  place?: string
  'aria-label'?: string
}) {
  const titleID = useId()
  const panel = useRef<HTMLDivElement>(null)
  // Read before React moves focus to an autoFocus field inside.
  const [opener] = useState(() => document.activeElement as HTMLElement | null)
  const latest = useRef({ onClose, closeDisabled })
  // Before the change is on screen, so that a key pressed right then finds it.
  useLayoutEffect(() => { latest.current = { onClose, closeDisabled } })

  useLayoutEffect(() => {
    if (place && panel.current) return keepScroll(`sheet:${place}`, panel.current)
  }, [place])

  useEffect(() => {
    const id = Symbol('sheet')
    const root = panel.current
    if (open.length === 0) {
      pageOverflow = document.body.style.overflow
      document.body.style.overflow = 'hidden'
    }
    open.push(id)
    if (root && !root.contains(document.activeElement)) root.focus({ preventScroll: true })

    const onKey = (e: KeyboardEvent) => {
      if (open.at(-1) !== id || e.defaultPrevented) return
      if (e.key === 'Escape') {
        if (!latest.current.closeDisabled) latest.current.onClose()
        return
      }
      if (e.key !== 'Tab' || !root) return
      const stops = Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((el) => el.offsetParent !== null)
      if (stops.length === 0) return
      const at = document.activeElement
      const outside = !root.contains(at)
      if (e.shiftKey ? at === stops[0] || at === root || outside : at === stops.at(-1) || outside) {
        e.preventDefault()
        stops[e.shiftKey ? stops.length - 1 : 0].focus()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('keydown', onKey)
      open.splice(open.indexOf(id), 1)
      if (open.length === 0) document.body.style.overflow = pageOverflow
      if (opener?.isConnected) opener.focus({ preventScroll: true })
    }
  }, [opener])

  const away = (e: MouseEvent) => {
    if (dismissable && !closeDisabled && e.target === e.currentTarget) onClose()
  }

  return (
    <div className={`fixed inset-0 z-50 flex items-end justify-center bg-[#0b132e59] backdrop-blur-[2px] md:items-stretch ${looks[look].backdrop}`} onMouseDown={away}>
      <div
        ref={panel}
        role="dialog"
        aria-modal="true"
        aria-label={ariaLabel}
        aria-labelledby={ariaLabel ? undefined : titleID}
        tabIndex={-1}
        className={`animate-sheet flex w-full flex-col overflow-y-auto overscroll-contain wrap-anywhere bg-surface outline-none ${look === 'full' ? '' : widths[size]} ${looks[look].panel}`}
      >
        <header className="sheet-head">
          <div className="flex items-center gap-3">
            <div className="min-w-0 flex-1">
              <h2 id={titleID} className="text-lg font-semibold leading-snug md:text-xl">{title}</h2>
              {sub && <div className="mt-0.5 text-[0.8125rem] text-sub">{sub}</div>}
            </div>
            <button type="button" onClick={onClose} disabled={closeDisabled} aria-label="Close" className="icon-btn -mr-1.5 self-start">
              <X size={19} />
            </button>
          </div>
          {headerExtra}
        </header>
        {children}
      </div>
    </div>
  )
}
