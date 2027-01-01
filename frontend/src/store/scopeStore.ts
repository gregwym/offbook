import { create } from 'zustand'
import { getScope, setScope as apiSetScope } from '../api/scope'
import { keepStore } from '../lib/deviceCopy'
import { useAuthStore } from './authStore'
import { SCOPE_PERSONAL, type Scope, type ScopeView } from '../types/scope'

type ScopeState = {
  // active is the book the mounted page is allowed to use. AppShell keeps it
  // in sync with the URL after checking the available books.
  active: Scope
  // preferred is the server-persisted last_scope from GET/PATCH /me/scope.
  // Direct links, refreshes and history navigation never write it.
  preferred: Scope
  available: Scope[]
  householdId: number | null
  hydrated: boolean
  // From an earlier visit, and not read again yet.
  earlier: boolean
  loading: boolean
  error: string | null
  hydrate: () => Promise<void>
  setScope: (scope: Scope) => Promise<ScopeView | null>
  syncActive: (scope: Scope) => void
}

// Shared in-flight GET /me/scope so overlapping hydrate() calls (for example
// a double click on Retry) reuse one request instead of stacking reads.
let hydrateRequest: Promise<void> | null = null

// scopeStore is the canonical client-side reflection of /me/scope. The
// AppShell route gate decides the mounted book from the URL plus `available`
// and `householdId`; mutations go through PATCH /me/scope only on an explicit
// switch. We never mutate the server preference locally without persisting.
const nothing = {
  active: SCOPE_PERSONAL as Scope,
  preferred: SCOPE_PERSONAL as Scope,
  available: [SCOPE_PERSONAL] as Scope[],
  householdId: null,
  hydrated: false,
  earlier: false,
  loading: false,
  error: null,
}

export const useScopeStore = create<ScopeState>((set) => ({
  ...nothing,

  hydrate: () => {
    if (hydrateRequest) return hydrateRequest
    set({ loading: true, error: null })
    hydrateRequest = (async () => {
      try {
        const view = await getScope()
        set((s) => ({
          // Settings has no book of its own, so opening it first shows the
          // last chosen one. Every other page takes the book from its URL.
          active: s.hydrated ? s.active : view.active,
          preferred: view.active,
          available: view.available,
          householdId: view.household_id ?? null,
          hydrated: true,
          earlier: false,
        }))
      } catch (err) {
        set({
          error: err instanceof Error ? err.message : 'failed to load scope',
        })
      } finally {
        set({ loading: false })
        hydrateRequest = null
      }
    })()
    return hydrateRequest
  },

  setScope: async (scope) => {
    set({ loading: true, error: null })
    try {
      const view = await apiSetScope(scope)
      set({
        preferred: view.active,
        available: view.available,
        householdId: view.household_id ?? null,
        loading: false,
      })
      return view
    } catch (err) {
      set({
        error: err instanceof Error ? err.message : 'failed to set scope',
        loading: false,
      })
      return null
    }
  },

  // Page code reads scopeStore.active; AppShell flips it only after the URL's
  // requested book has been verified as available. This never calls the API.
  syncActive: (scope) => set({ active: scope }),
}))

// The next user in this tab may belong to another household, or none.
useAuthStore.subscribe((now, before) => {
  if (before.user && now.user?.id !== before.user.id) useScopeStore.setState(nothing)
})

keepStore('scope', useScopeStore, ({ hydrated, preferred, available, householdId }) =>
  (hydrated ? { hydrated, preferred, active: preferred, available, householdId, earlier: true } : null))
