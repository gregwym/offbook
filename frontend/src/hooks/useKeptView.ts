import { useCallback, useEffect, useLayoutEffect, useMemo, useRef } from 'react'
import { useLocation, useSearchParams } from 'react-router-dom'
import { type KeptPage, keepView, viewFor } from '../lib/keptViews'
import { useAuthStore } from '../store/authStore'
import type { Scope } from '../types/scope'

type Change = (now: URLSearchParams) => URLSearchParams

// useKeptView is useSearchParams for a page that opens the way it was left
// (keptViews.ts). The view is always in the address, so a reload and the way
// back find it. Without a page it only reads and writes the address.
export function useKeptView(scope: Scope, page: KeptPage | null): [URLSearchParams, (change: Change) => void] {
  const user = useAuthStore((s) => s.user?.id)
  const [address, setAddress] = useSearchParams()
  const { state } = useLocation()
  // A history entry that was opened before says so, for its view may be the
  // usual one and leave nothing in the address.
  const visit = `${user}/${scope}`
  const visited = (state as { visit?: string } | null)?.visit === visit
  const params = useMemo(
    () => (page && user != null ? viewFor(user, scope, page, address, visited) : address),
    [user, scope, page, address, visited],
  )

  // Changes made together build on each other.
  const latest = useRef(params)
  useLayoutEffect(() => { latest.current = params }, [params])

  const write = useCallback((next: URLSearchParams) => {
    latest.current = next
    if (page && user != null) keepView(user, scope, page, next)
    setAddress(next, { replace: true, state: { ...(state as object | null), visit } })
  }, [page, user, scope, setAddress, state, visit])

  const moved = params.toString() !== address.toString() || !visited
  useEffect(() => {
    if (page && moved) write(params)
    // A change under way already holds the view it was made from.
  }, [page, moved, params, write])

  return [params, useCallback((change: Change) => {
    const next = change(latest.current)
    if (next.toString() !== latest.current.toString()) write(next)
  }, [write])]
}
