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
import { claimCopy, emptyCopy, readCopy, restore } from '../lib/deviceCopy'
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

type Session = Pick<AuthState, 'setup' | 'user'>

// A sign-out the server has not confirmed. Only the server can end the session
// of its cookie, so until it does, this browser must not open with it again.
const SIGNING_OUT = 'offbook.signingOut'

function noteSigningOut(on: boolean) {
  try {
    if (on) window.localStorage.setItem(SIGNING_OUT, '1')
    else window.localStorage.removeItem(SIGNING_OUT)
  } catch { /* without storage only this page knows */ }
}

function signingOut(): boolean {
  try {
    return window.localStorage.getItem(SIGNING_OUT) != null
  } catch {
    return false
  }
}

async function endSession() {
  noteSigningOut(true)
  await apiSignout(PATIENCE)
  noteSigningOut(false)
}

// ask learns from the server who is signed in, after it ended a session that
// was left. Setup status comes first: a new instance has nobody to ask about.
async function ask(): Promise<Session> {
  if (signingOut()) await endSession()
  const setup = await getSetupStatus()
  return { setup, user: setup.bootstrapped ? await signedIn() : null }
}

// How long to wait for the server before what this device kept is shown, or
// before a sign-out goes on without it.
const PATIENCE = 4000
const patience = () => new Promise<null>((resolve) => { setTimeout(() => resolve(null), PATIENCE) })

export const useAuthStore = create<AuthState>((set) => ({
  setup: null,
  user: null,
  hydrated: false,
  unreachable: false,
  error: null,

  hydrate: async () => {
    const copy = await readCopy<Session>()
    const asked = ask()
    const heard = asked.catch(() => null)
    const answer = await (copy ? Promise.race([heard, patience()]) : heard)
    const session = answer ?? copy?.session
    if (!session) {
      set({ user: null, hydrated: true, unreachable: true, error: 'Couldn’t reach Offbook. Try again in a moment.' })
      return
    }
    set({ ...session, hydrated: true, unreachable: false, error: null })
    if (!session.user) void emptyCopy()
    else if (copy?.session.user?.id === session.user.id) restore(copy.rows)
    if (answer) return
    // A late answer can still name somebody else, or nobody.
    const late = await heard
    if (late && late.user?.id !== session.user?.id) set(late)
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
    // First, for the server may not answer.
    void emptyCopy()
    try {
      await endSession()
    } catch {
      // The server hears of it the next time Offbook opens.
    }
    set({ user: null })
  },

  clearError: () => set({ error: null }),
}))

// The tabs of this browser share one session, so each tells the others who is
// signed in.
const SESSION = 'offbook.session'

// What is kept belongs to who is signed in: the next account must not see the
// last one's. The device copy changes hands before other stores hear of it.
useAuthStore.subscribe((now, before) => {
  if (now.user?.id === before.user?.id) return
  if (before.user) {
    useCategoriesStore.getState().reset()
    useAccountViewsStore.getState().reset()
  }
  if (now.user) {
    // Signing in replaced the session that was left.
    noteSigningOut(false)
    void claimCopy(now.user.id, { setup: now.setup, user: now.user } satisfies Session)
  } else void emptyCopy()
  try {
    window.localStorage.setItem(SESSION, String(now.user?.id ?? ''))
  } catch { /* another tab finds out with its next request */ }
})
window.addEventListener('storage', ({ key, newValue }) => {
  const { user, hydrate } = useAuthStore.getState()
  if (key === SESSION && user && newValue !== String(user.id)) void hydrate()
})
