import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useSearchParams } from 'react-router-dom'
import {
  type KeptPage,
  hasTimeLink,
  keepSharedTime,
  keepView,
  usesSharedTime,
  viewFor,
  visitToken,
} from '../lib/keptViews'
import { type PeriodChoice, readChoice } from '../lib/period'
import { useAuthStore } from '../store/authStore'

type Change = (now: URLSearchParams) => URLSearchParams

const sameChoice = (a: PeriodChoice, b: PeriodChoice) =>
  a.key === b.key && (a.key !== 'custom' || ('from' in a && 'from' in b && a.from === b.from && a.to === b.to))

// useKeptView is useSearchParams for a page that opens the way it was left
// (keptViews.ts). The view is always in the address, so a reload and the way
// back find it. Without a page it only reads and writes the address.
export function useKeptView(page: KeptPage | null): [URLSearchParams, (change: Change) => void] {
  const user = useAuthStore((s) => s.user?.id)
  const [address, setAddress] = useSearchParams()
  const { state } = useLocation()
  // A history entry that was opened before says so, for its view may be the
  // usual one and leave nothing in the address. A link with a time of its own
  // keeps that time for this visit only, not on a return to the entry.
  const visit = visitToken(user)
  const visited = (state as { visit?: string } | null)?.visit === visit
  const [linkVisit] = useState(() => {
    if (!page || user == null || visited) return false
    return hasTimeLink(page, address)
  })
  const params = useMemo(
    () => (page && user != null ? viewFor(user, page, address, { visited, link: linkVisit }) : address),
    [user, page, address, visited, linkVisit],
  )

  // Changes made together build on each other.
  const latest = useRef(params)
  useLayoutEffect(() => { latest.current = params }, [params])

  const write = useCallback((next: URLSearchParams) => {
    latest.current = next
    if (page && user != null) keepView(user, page, next)
    setAddress(next, { replace: true, state: { ...(state as object | null), visit } })
  }, [page, user, setAddress, state, visit])

  const moved = params.toString() !== address.toString() || !visited
  useEffect(() => {
    if (page && moved) write(params)
    // A change under way already holds the view it was made from.
  }, [page, moved, params, write])

  return [params, useCallback((change: Change) => {
    const before = latest.current
    const next = change(before)
    if (next.toString() === before.toString()) return
    // Only changing the time by hand changes the shared choice. A link's own
    // time and the page's other conditions leave it alone.
    if (page && user != null && usesSharedTime(page)) {
      const was = readChoice(before)
      const now = readChoice(next)
      if (!sameChoice(was, now)) keepSharedTime(user, now)
    }
    write(next)
  }, [page, user, write])]
}
