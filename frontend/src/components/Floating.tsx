import { useEffect, useLayoutEffect, useRef, type HTMLAttributes } from 'react'
import { createPortal } from 'react-dom'

const GAP = 6
const EDGE = 8
// A search box and three choices. With less room the panel covers its button.
const MIN_HEIGHT = 176

type Props = Omit<HTMLAttributes<HTMLDivElement>, 'style'> & {
  // The button it belongs to.
  anchor: HTMLElement
  align?: 'start' | 'end'
  // As wide as the button, or as a list needs. Longer names wrap.
  matchWidth?: boolean
  // A press outside the panel and its button.
  onAway: () => void
}

// Floating is a panel that opens from a button. It is portalled out of the
// boxes that could clip or cover it, and stays inside the visible part of the
// screen, above a phone's keyboard: it moves sideways, opens on the side with
// room, and scrolls inside when neither side is high enough.
export function Floating({ anchor, align = 'start', matchWidth = false, onAway, className = '', ...rest }: Props) {
  const panel = useRef<HTMLDivElement>(null)

  useLayoutEffect(() => {
    const place = () => {
      const el = panel.current
      if (!el) return
      const button = anchor.getBoundingClientRect()
      // The keyboard of a phone shrinks only the visual viewport.
      const view = window.visualViewport
      const top = (view?.offsetTop ?? 0) + EDGE
      const bottom = (view?.offsetTop ?? 0) + (view?.height ?? window.innerHeight) - EDGE
      el.style.maxHeight = ''
      if (matchWidth) el.style.width = `${Math.max(256, button.width)}px`
      const { offsetWidth: width, offsetHeight: height } = el
      // The button itself can be off the visible part, such as under the keyboard.
      const visible = (y: number) => Math.max(top, Math.min(y, bottom))
      const above = visible(button.top - GAP)
      const below = visible(button.bottom + GAP)
      const up = height > bottom - below && above - top > bottom - below
      const least = Math.min(height, MIN_HEIGHT, bottom - top)
      const start = up ? Math.max(above, top + least) : Math.min(below, bottom - least)
      const left = align === 'end' ? button.right - width : button.left
      Object.assign(el.style, {
        left: `${Math.max(EDGE, Math.min(left, window.innerWidth - width - EDGE))}px`,
        top: `${start}px`,
        // Upward, its bottom stays at the button when a search shortens the list.
        transform: up ? 'translateY(-100%)' : '',
        maxHeight: `${up ? start - top : bottom - start}px`,
      })
    }
    // Scrolling the panel itself doesn't move its button.
    const onScroll = (e: Event) => { if (!panel.current?.contains(e.target as Node)) place() }
    place()
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', place)
    window.visualViewport?.addEventListener('resize', place)
    window.visualViewport?.addEventListener('scroll', place)
    return () => {
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', place)
      window.visualViewport?.removeEventListener('resize', place)
      window.visualViewport?.removeEventListener('scroll', place)
    }
  }, [anchor, align, matchWidth])

  const away = useRef(onAway)
  useEffect(() => { away.current = onAway })
  useEffect(() => {
    const onPointer = (e: Event) => {
      const target = e.target as Node
      if (!panel.current?.contains(target) && !anchor.contains(target)) away.current()
    }
    document.addEventListener('pointerdown', onPointer)
    return () => document.removeEventListener('pointerdown', onPointer)
  }, [anchor])

  return createPortal(
    <div
      ref={panel}
      {...rest}
      className={`fixed left-0 top-0 z-[60] w-max max-w-[calc(100vw-1rem)] rounded-lg border border-line bg-surface shadow-float ${className}`}
    />,
    // Inside its dialog, so focus and screen readers stay in the dialog.
    anchor.closest('[role=dialog]') ?? document.body,
  )
}
