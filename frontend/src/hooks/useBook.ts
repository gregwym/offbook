import { useEffect } from 'react'
import { useLocation } from 'react-router-dom'
import { bookForPath, isScopedPath } from '../lib/bookRoutes'
import { useHouseholdStore } from '../store/householdStore'
import { useScopeStore } from '../store/scopeStore'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'

export type Book = {
  scope: Scope
  // The scope has loaded and has something to read.
  ready: boolean
  // Household scope without a household: pages say how to join one.
  householdMissing: boolean
  // May this member change the book's budgets and goals? The backend decides;
  // this only hides controls that would be refused.
  canMutate: boolean
}

// useBook says which book a page is about: the user's own, or the one their
// household shares. Everything else about the two is the same.
export function useBook(): Book {
  const { active, hydrated, householdId } = useScopeStore()
  const { pathname } = useLocation()
  const { detail, load } = useHouseholdStore()
  // The address names the book of a scoped page; pass-through pages keep the
  // chosen one. Reading it here lets a switch show the new book's data at once,
  // without waiting for the store to catch up.
  const scope: Scope = isScopedPath(pathname) ? bookForPath(pathname) : active
  const inHousehold = scope === SCOPE_HOUSEHOLD
  const householdMissing = inHousehold && householdId == null

  useEffect(() => {
    if (hydrated && inHousehold && householdId != null) void load()
  }, [hydrated, inHousehold, householdId, load])

  return {
    scope,
    ready: hydrated && !householdMissing,
    householdMissing,
    canMutate: !inHousehold || detail?.role === 'owner' || detail?.role === 'contributor',
  }
}
