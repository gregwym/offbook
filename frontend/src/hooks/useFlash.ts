import { useCallback, useEffect, useState } from 'react'

// useFlash holds a short notice such as "Saved" and clears it after `ms`.
// Showing another one restarts the wait; leaving the page drops it.
export function useFlash<T>(ms: number): [T | null, (value: T) => void] {
  const [flash, setFlash] = useState<{ value: T } | null>(null)
  useEffect(() => {
    if (!flash) return
    const timer = window.setTimeout(() => setFlash(null), ms)
    return () => window.clearTimeout(timer)
  }, [flash, ms])
  const show = useCallback((value: T) => setFlash({ value }), [])
  return [flash?.value ?? null, show]
}
