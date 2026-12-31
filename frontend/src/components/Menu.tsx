import { useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { Check } from 'lucide-react'
import { Floating } from './Floating'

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

// Menu is a button with a short list of actions or choices. Focus moves to the
// first item on open and back to the button on Escape or after a choice.
export function Menu({ label, triggerLabel, title, trigger, triggerClassName, items, header, align = 'end', disabled = false }: {
  label: string
  triggerLabel: string
  title?: string
  trigger: ReactNode
  triggerClassName: string
  items: MenuItem[]
  header?: ReactNode
  align?: 'start' | 'end'
  disabled?: boolean
}) {
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const list = useRef<HTMLDivElement>(null)

  const close = (refocus: boolean) => {
    setAnchor(null)
    if (refocus) anchor?.focus()
  }

  useLayoutEffect(() => {
    if (anchor) list.current?.querySelector<HTMLButtonElement>('[role^=menuitem]')?.focus({ preventScroll: true })
  }, [anchor])

  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const all = Array.from(list.current?.querySelectorAll<HTMLButtonElement>('[role^=menuitem]') ?? [])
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
        type="button"
        disabled={disabled}
        onClick={(e) => setAnchor(anchor ? null : e.currentTarget)}
        aria-label={triggerLabel}
        aria-haspopup="menu"
        aria-expanded={anchor != null}
        title={title}
        className={triggerClassName}
      >
        {trigger}
      </button>
      {anchor && (
        <Floating
          anchor={anchor}
          align={align}
          onAway={() => close(false)}
          role="menu"
          aria-label={label}
          onKeyDown={onKey}
          className="max-h-96 min-w-52 overflow-y-auto p-1.5 text-sm"
        >
          <div ref={list}>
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
          </div>
        </Floating>
      )}
    </>
  )
}
