import { useEffect, useLayoutEffect, useRef, type HTMLAttributes } from 'react'
import { createPortal } from 'react-dom'

const GAP = 6
const EDGE = 8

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
// screen: it moves sideways, opens on the side with room, and scrolls inside
// when neither side is high enough.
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
      const below = bottom - button.bottom - GAP
      const above = button.top - GAP - top
      const up = height > below && above > below
      const room = Math.max(0, up ? above : below)
      const left = align === 'end' ? button.right - width : button.left
      Object.assign(el.style, {
        left: `${Math.max(EDGE, Math.min(left, window.innerWidth - width - EDGE))}px`,
        top: up ? 'auto' : `${button.bottom + GAP}px`,
        bottom: up ? `${window.innerHeight - button.top + GAP}px` : 'auto',
        maxHeight: height > room ? `${room}px` : '',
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
