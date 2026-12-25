import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Check } from 'lucide-react'

export type MenuItem = {
  key: string
  // Accessible name when the visible label is short, such as "Delete Coffee".
  ariaLabel?: string
  label: ReactNode
  onSelect: () => void
  danger?: boolean
  // Set on a menu of choices: the current one gets a check mark.
  checked?: boolean
}

// Menu is a button with a short list of actions or choices. The list is
// portalled to <body> and fixed against the button, so no scroll box can clip
// it, and it opens upward near the bottom of the screen. Focus moves to the
// first item on open and back to the button on Escape or after a choice.
export function Menu({ label, triggerLabel, title, trigger, triggerClassName, items, header, align = 'end' }: {
  label: string
  triggerLabel: string
  title?: string
  trigger: ReactNode
  triggerClassName: string
  items: MenuItem[]
  header?: ReactNode
  align?: 'start' | 'end'
}) {
  const [open, setOpen] = useState(false)
  const [style, setStyle] = useState<CSSProperties>({})
  const triggerRef = useRef<HTMLButtonElement>(null)
  const menuRef = useRef<HTMLDivElement>(null)

  const close = (refocus: boolean) => {
    setOpen(false)
    if (refocus) triggerRef.current?.focus()
  }

  useLayoutEffect(() => {
    if (!open || !triggerRef.current) return
    const r = triggerRef.current.getBoundingClientRect()
    const side = align === 'end'
      ? { right: Math.max(8, window.innerWidth - r.right) }
      : { left: Math.max(8, r.left) }
    const below = window.innerHeight - r.bottom
    const height = menuRef.current?.offsetHeight ?? 0
    setStyle(below >= height + 8 || r.top < height + 8
      ? { top: r.bottom + 6, ...side }
      : { bottom: window.innerHeight - r.top + 6, ...side })
    menuRef.current?.querySelector<HTMLButtonElement>('[role^=menuitem]')?.focus({ preventScroll: true })
  }, [open, align])

  useEffect(() => {
    if (!open) return
    const onPointer = (e: PointerEvent) => {
      const t = e.target as Node
      if (menuRef.current?.contains(t) || triggerRef.current?.contains(t)) return
      close(false)
    }
    // A queued scroll may arrive after opening. Only close if the button moved.
    const anchor = triggerRef.current?.getBoundingClientRect()
    const onMove = (event: Event) => {
      const rect = triggerRef.current?.getBoundingClientRect()
      if (event.type === 'resize' || rect?.top !== anchor?.top || rect?.right !== anchor?.right) close(false)
    }
    document.addEventListener('pointerdown', onPointer)
    window.addEventListener('scroll', onMove, true)
    window.addEventListener('resize', onMove)
    return () => {
      document.removeEventListener('pointerdown', onPointer)
      window.removeEventListener('scroll', onMove, true)
      window.removeEventListener('resize', onMove)
    }
  }, [open])

  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const all = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>('[role^=menuitem]') ?? [])
    const i = all.indexOf(document.activeElement as HTMLButtonElement)
    if (e.key === 'Escape') {
      e.preventDefault()
      close(true)
    } else if (e.key === 'Tab') {
      close(false)
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      const step = e.key === 'ArrowDown' ? 1 : -1
      all[(i + step + all.length) % all.length]?.focus()
    } else if (e.key === 'Home' || e.key === 'End') {
      e.preventDefault()
      all[e.key === 'Home' ? 0 : all.length - 1]?.focus()
    }
  }

  if (items.length === 0) return null
  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-label={triggerLabel}
        aria-haspopup="menu"
        aria-expanded={open}
        title={title}
        className={triggerClassName}
      >
        {trigger}
      </button>
      {open && createPortal(
        <div
          ref={menuRef}
          role="menu"
          aria-label={label}
          onKeyDown={onKey}
          style={style}
          className="fixed z-[60] max-h-[min(24rem,80dvh)] min-w-52 max-w-[calc(100vw-1rem)] overflow-y-auto rounded-lg border border-line bg-surface p-1.5 text-sm shadow-float"
        >
          {header && <div className="px-3 pb-2 pt-1.5 text-xs text-sub">{header}</div>}
          {items.map((item) => (
            <button
              key={item.key}
              type="button"
              role={item.checked === undefined ? 'menuitem' : 'menuitemradio'}
              aria-checked={item.checked}
              aria-label={item.ariaLabel}
              onClick={() => {
                close(true)
                item.onSelect()
              }}
              className={`flex min-h-10 w-full items-center gap-2.5 rounded-lg px-3 text-left hover:bg-muted focus:bg-muted focus:outline-none pointer-coarse:min-h-11 ${item.danger ? 'text-loss' : 'text-body'}`}
            >
              {item.label}
              {item.checked && <Check size={16} className="ml-auto text-accent" aria-hidden="true" />}
            </button>
          ))}
        </div>,
        document.body,
      )}
    </>
  )
}
