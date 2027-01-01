import { isAxiosError } from 'axios'
import { create } from 'zustand'
import {
  getMe,
  getSetupStatus,
  setupAdmin as apiSetupAdmin,
  signin as apiSignin,
  signout as apiSignout,
  signup as apiSignup,
  signupWithInvite as apiSignupWithInvite,
} from '../api/auth'
import type { AuthUser, SetupStatus, SignupMode } from '../types/auth'
import { errMsg } from '../lib/errors'
import { useCategoriesStore } from './categoriesStore'
import { useAccountViewsStore } from './accountViewsStore'

// AuthState is the canonical "who am I, can I sign in here" client store.
// AppShell consults it before rendering protected routes; the auth pages
// consume it to trigger the actual signin/signup/setup calls.
type AuthState = {
  // Setup probe — null until hydrated; afterward the shape from the backend.
  setup: SetupStatus | null
  // Current user — null when unauthenticated. Distinct from setup so we can
  // render `/setup/admin` when bootstrapped=false even without a session.
  user: AuthUser | null
  // hydrated flips true on the first round-trip so the app can stop
  // showing "Loading…" the moment we know the auth state.
  hydrated: boolean
  // unreachable means the server never said who is signed in, so nobody is
  // sent to sign in again because of an outage.
  unreachable: boolean
  error: string | null

  hydrate: () => Promise<void>
  setupAdmin: (email: string, password: string, mode: SignupMode) => Promise<void>
  signin: (email: string, password: string) => Promise<void>
  signup: (email: string, password: string) => Promise<void>
  signupWithInvite: (email: string, password: string, token: string) => Promise<void>
  signout: () => Promise<void>
  clearError: () => void
}

// signedIn returns nobody when the server says so, and fails when it can't say.
async function signedIn(): Promise<AuthUser | null> {
  try {
    const me = await getMe()
    return { id: me.id, email: me.email, is_admin: me.is_admin === true }
  } catch (err) {
    if (isAxiosError(err) && (err.response?.status === 401 || err.response?.status === 403)) return null
    throw err
  }
}

export const useAuthStore = create<AuthState>((set) => ({
  setup: null,
  user: null,
  hydrated: false,
  unreachable: false,
  error: null,

  hydrate: async () => {
    // Setup status comes first: a new instance has nobody to ask about.
    try {
      const setup = await getSetupStatus()
      const me = setup.bootstrapped ? await signedIn() : null
      set({ setup, user: me, hydrated: true, unreachable: false, error: null })
    } catch {
      set({ user: null, hydrated: true, unreachable: true, error: 'Couldn’t reach Offbook. Try again in a moment.' })
    }
  },

  setupAdmin: async (email, password, mode) => {
    set({ error: null })
    try {
      const u = await apiSetupAdmin({ email, password, signup_mode: mode })
      set({
        user: u,
        unreachable: false,
        setup: { bootstrapped: true, signup_mode: mode },
      })
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  signin: async (email, password) => {
    set({ error: null })
    try {
      const u = await apiSignin(email, password)
      set({ user: u, unreachable: false })
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  signup: async (email, password) => {
    set({ error: null })
    try {
      const u = await apiSignup(email, password)
      set({ user: u, unreachable: false })
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  signupWithInvite: async (email, password, token) => {
    set({ error: null })
    try {
      const u = await apiSignupWithInvite(email, password, token)
      set({ user: u, unreachable: false })
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  signout: async () => {
    try {
      await apiSignout()
    } catch {
      // Best-effort — server might already have deleted the session.
    }
    // The next account must not see the previous session's cached categories.
    useCategoriesStore.getState().reset()
    useAccountViewsStore.getState().reset()
    set({ user: null })
  },

  clearError: () => set({ error: null }),
}))
