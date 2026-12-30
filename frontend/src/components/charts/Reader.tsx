import { type PointerEvent, type ReactNode, useRef } from 'react'
import { type Reading, useLetGo } from './useReading'

const bound = (v: number, max: number) => Math.max(0, Math.min(max, v))

// Reader lies over a chart's drawing area and turns a pointer or the arrow keys
// into the point to show. A tap keeps the point, a second tap or a tap outside
// the card lets it go. It only reads: nothing here leads to another page. A
// finger moving up or down still scrolls, and the browser then cancels the read.
export function Reader({ reading, count, bands = false, positions, label, valueText, inset, children }: {
  reading: Reading
  count: number
  // Points sit on the edges of the area; bands divide it equally.
  bands?: boolean
  // Where each point sits across the area (0..1) when it is not evenly spaced.
  positions?: number[]
  label: string
  valueText: (at: number) => string
  inset: { top?: number; right?: number; bottom?: number; left?: number }
  children?: ReactNode
}) {
  const area = useRef<HTMLDivElement>(null)
  const start = useRef<{ x: number; moved: boolean } | null>(null)
  const last = count - 1
  const { at, pinned, hover, pin } = reading

  useLetGo(area, pinned, pin)

  const pointAt = (e: PointerEvent) => {
    const box = area.current!.getBoundingClientRect()
    const share = (e.clientX - box.left) / (box.width || 1)
    if (positions && positions.length > 0) {
      let best = 0
      for (let i = 1; i < positions.length; i++) {
        if (Math.abs(positions[i] - share) < Math.abs(positions[best] - share)) best = i
      }
      return bound(best, last)
    }
    return bound(bands ? Math.floor(share * count) : Math.round(share * last), last)
  }
  const stop = () => {
    start.current = null
    hover(null)
  }
  return (
    <div
      ref={area}
      role="slider"
      tabIndex={0}
      aria-label={label}
      aria-readonly="true"
      aria-valuemin={0}
      aria-valuemax={last}
      aria-valuenow={bound(at ?? last, last)}
      aria-valuetext={valueText(bound(at ?? last, last))}
      className="absolute cursor-crosshair touch-pan-y select-none rounded-sm outline-offset-4"
      style={{ top: 0, right: 0, bottom: 0, left: 0, ...inset }}
      onPointerDown={(e) => {
        if (e.button !== 0 || !e.isPrimary) return
        start.current = { x: e.clientX, moved: false }
        e.currentTarget.setPointerCapture?.(e.pointerId)
        hover(pointAt(e))
      }}
      onPointerMove={(e) => {
        if (start.current && Math.abs(e.clientX - start.current.x) > 4) start.current.moved = true
        if (start.current || e.pointerType === 'mouse') hover(pointAt(e))
      }}
      onPointerUp={(e) => {
        if (!start.current) return
        const point = pointAt(e)
        pin(!start.current.moved && point === pinned ? null : point)
        start.current = null
        hover(null)
      }}
      onPointerCancel={stop}
      onPointerLeave={() => { if (!start.current) hover(null) }}
      onKeyDown={(e) => {
        const now = at ?? last
        const next = { ArrowLeft: now - 1, ArrowDown: now - 1, ArrowRight: now + 1, ArrowUp: now + 1, Home: 0, End: last }[e.key]
        if (next != null) {
          e.preventDefault()
          pin(bound(next, last))
        } else if (e.key === 'Escape' && pinned != null) {
          e.stopPropagation()
          pin(null)
        }
      }}
    >
      {children}
    </div>
  )
}
