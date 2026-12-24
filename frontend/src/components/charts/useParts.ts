import { useState } from 'react'
import { num } from '../../lib/money'
import type { Part, Pick, Slice } from './SliceRows'
import { SERIES } from './style'

// useParts colors the parts of a whole and holds the one being read: the one
// under the mouse, else the one that was tapped.
export function useParts(slices: Slice[]) {
  const [over, hover] = useState<string | null>(null)
  const [pinned, pin] = useState<string | null>(null)
  const parts: Part[] = slices.map((s, i) => ({ ...s, value: Math.max(num(s.amount), 0), color: SERIES[i % SERIES.length] }))
  const pick: Pick = { pinned, hover, pin }
  return { parts, sum: parts.reduce((all, p) => all + p.value, 0), on: parts.find((p) => p.key === (over ?? pinned)), pick }
}
