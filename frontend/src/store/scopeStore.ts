import { create } from 'zustand'
import { getScope, setScope as apiSetScope } from '../api/scope'
import { keepStore } from '../lib/deviceCopy'
import { forgetAccountFilters } from '../lib/keptViews'
import { useAuthStore } from './authStore'
import { SCOPE_PERSONAL, type Scope, type ScopeView } from '../types/scope'

type ScopeState = {
  // active is the book the mounted page uses. A switch shows the chosen book
  // at once; AppShell also keeps it in sync with the URL.
  active: Scope
  // preferred is the book last chosen (or the server's last choice). Direct
  // links, refreshes and history navigation never write it.
  preferred: Scope
  available: Scope[]
  householdId: number | null
  hydrated: boolean
  // From an earlier visit, and not read again yet.
  earlier: boolean
  loading: boolean
  error: string | null
  hydrate: (routeBook?: Scope) => Promise<void>
  // Shows `scope` at once and saves the choice in the background. Later
  // switches win over earlier answers; a failed save leaves the page on the
  // chosen book and is tried again on the next switch.
  setScope: (scope: Scope) => Promise<ScopeView | null>
  syncActive: (scope: Scope) => void
}

// Shared in-flight GET /me/scope so overlapping hydrate() calls (for example
// a double click on Retry) reuse one request instead of stacking reads.
let hydrateRequest: Promise<void> | null = null
// Every explicit choice gets a number. Answers for an older choice are
// discarded, so rapid clicks settle on the last one.
let choiceVersion = 0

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

export const useScopeStore = create<ScopeState>((set, get) => ({
  ...nothing,

  hydrate: (routeBook) => {
    if (hydrateRequest) return hydrateRequest
    const version = choiceVersion
    set({ loading: true, error: null })
    hydrateRequest = (async () => {
      try {
        const view = await getScope()
        set((s) => {
          // A choice made while the read was in flight stays; the read still
          // tells us which books exist.
          if (version !== choiceVersion) {
            return {
              available: view.available,
              householdId: view.household_id ?? null,
              hydrated: true,
              earlier: false,
              loading: false,
            }
          }
          // A refresh keeps the book this device was showing (for example
          // through Accounts on the way back from a personal link), even when
          // the server's saved preference is the other one. Without a copy
          // from an earlier visit, the page's own address decides the first
          // book, so opening a personal link does not look like a switch.
          const active = s.hydrated ? s.active : (routeBook ?? view.active)
          if (active !== s.active) forgetAccountFilters(useAuthStore.getState().user?.id)
          return {
            active,
            preferred: view.active,
            available: view.available,
            householdId: view.household_id ?? null,
            hydrated: true,
            earlier: false,
            loading: false,
          }
        })
      } catch (err) {
        set({
          error: err instanceof Error ? err.message : 'failed to load scope',
          loading: false,
        })
      } finally {
        set({ loading: false })
        hydrateRequest = null
      }
    })()
    return hydrateRequest
  },

  setScope: async (scope) => {
    const version = ++choiceVersion
    // Remembered account filters belong to the book being left, whichever
    // entry led here: header switch, deep link, history back or removal.
    if (get().active !== scope) forgetAccountFilters(useAuthStore.getState().user?.id)
    // Show the chosen book at once; the save is only remembered for later.
    set({ active: scope, preferred: scope, error: null, loading: false })
    try {
      const view = await apiSetScope(scope)
      if (version !== choiceVersion) return view
      set((s) => ({
        preferred: view.active,
        active: s.preferred === view.active ? s.active : view.active,
        available: view.available,
        householdId: view.household_id ?? null,
        loading: false,
        error: null,
      }))
      return view
    } catch {
      // Staying on the chosen book matters more than the saved preference.
      // The next switch tries to save again.
      if (version === choiceVersion) set({ loading: false, error: null })
      return null
    }
  },

  // Page code reads scopeStore.active; AppShell flips it when the URL's book
  // changes (history, direct links, removal from a household). This never
  // calls the API. The book change is the one shared place that forgets the
  // other book's remembered account filters.
  syncActive: (scope) => {
    if (get().active !== scope) forgetAccountFilters(useAuthStore.getState().user?.id)
    set({ active: scope })
  },
}))

// The next user in this tab may belong to another household, or none.
useAuthStore.subscribe((now, before) => {
  if (before.user && now.user?.id !== before.user.id) {
    choiceVersion++
    useScopeStore.setState(nothing)
  }
})

keepStore('scope', useScopeStore, ({ hydrated, preferred, active, available, householdId }) =>
  (hydrated ? { hydrated, preferred, active, available, householdId, earlier: true } : null))
