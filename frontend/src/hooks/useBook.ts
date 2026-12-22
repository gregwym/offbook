import { useEffect } from 'react'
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
  const { active: scope, hydrated, householdId } = useScopeStore()
  const { detail, load } = useHouseholdStore()
  const inHousehold = scope === SCOPE_HOUSEHOLD
  const householdMissing = inHousehold && householdId == null

  useEffect(() => {
    if (hydrated && inHousehold && householdId != null) void load(householdId)
  }, [hydrated, inHousehold, householdId, load])

  return {
    scope,
    ready: hydrated && !householdMissing,
    householdMissing,
    canMutate: !inHousehold || detail?.role === 'owner' || detail?.role === 'contributor',
  }
}
