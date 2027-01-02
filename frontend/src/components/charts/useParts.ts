import { type PointerEvent, useEffect, useRef, useState } from 'react'
import { num } from '../../lib/money'
import type { Part, Pick, Slice } from './SliceRows'
import { SERIES } from './style'
import { useLetGo } from './useReading'

// useParts colors the parts of a whole and holds the one being read: the one
// under the mouse, else the one that was tapped. `area` goes on the element
// around the chart and its list.
export function useParts(slices: Slice[]) {
  const [over, setOver] = useState<string | null>(null)
  const [pinned, pin] = useState<string | null>(null)
  const chart = useRef<HTMLDivElement>(null)
  // A tap also sends mouse events, but no finger is there to leave the part.
  const mouse = useRef(true)
  useLetGo(chart, pinned, pin)
  // The ring redraws under the mouse, so the part that was left may be gone and
  // never say so. Where the mouse arrives always does.
  useEffect(() => {
    const arrived = (e: Event) => { if (!chart.current?.contains(e.target as Node)) setOver(null) }
    document.addEventListener('pointerover', arrived)
    return () => document.removeEventListener('pointerover', arrived)
  }, [])
  const parts: Part[] = slices.map((s, i) => ({ ...s, value: Math.max(num(s.amount), 0), color: s.color ?? SERIES[i % SERIES.length] }))
  const counted = parts.filter((p) => !p.unshared)
  const pick: Pick = {
    pinned,
    hover: (key) => setOver(mouse.current ? key : null),
    toggle: (key) => pin(key === pinned ? null : key),
  }
  return {
    parts,
    sum: counted.reduce((all, p) => all + p.value, 0),
    on: parts.find((p) => p.key === (over ?? pinned)),
    pick,
    area: {
      ref: chart,
      onPointerOverCapture: (e: PointerEvent) => { mouse.current = e.pointerType !== 'touch' },
      onPointerLeave: () => setOver(null),
    },
  }
}
