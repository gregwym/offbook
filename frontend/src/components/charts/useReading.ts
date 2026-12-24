import { useState } from 'react'

export type Reading = {
  // The point being read: hovered or dragged over, else the one that was tapped.
  at: number | null
  pinned: number | null
  hover: (at: number | null) => void
  pin: (at: number | null) => void
}

// useReading holds which point of a chart is being read.
export function useReading(initial: number | null = null): Reading {
  const [over, hover] = useState<number | null>(null)
  const [pinned, pin] = useState<number | null>(initial)
  return { at: over ?? pinned, pinned, hover, pin }
}
