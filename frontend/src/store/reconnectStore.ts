import { create } from 'zustand'
import { listItems } from '../api/plaid'
import { consentOf } from '../lib/plaidConsent'
import type { PlaidItem } from '../types/plaid'
import { useAuthStore } from './authStore'

const CLOSED_KEY = 'offbook.reconnect.closed'

// What a closed notice was about: a bank that stopped, or the date one is
// about to stop on. Closing the early notice does not close the later one.
export type NoticeKey = number | string

export const stoppedKey = (it: PlaidItem): NoticeKey => it.id
export const expiringKey = (it: PlaidItem): NoticeKey => `${it.id} ${it.consent_expires_at}`

function readClosed(): NoticeKey[] {
  try {
    const keys: unknown = JSON.parse(window.localStorage.getItem(CLOSED_KEY) ?? '[]')
    return Array.isArray(keys) ? keys.filter((key) => typeof key === 'number' || typeof key === 'string') : []
  } catch {
    return []
  }
}

function writeClosed(keys: NoticeKey[]) {
  try {
    window.localStorage.setItem(CLOSED_KEY, JSON.stringify(keys))
  } catch { /* without storage the notice returns after a reload */ }
}

const signedIn = () => useAuthStore.getState().user?.id

type ReconnectState = {
  // Banks that stopped syncing until the user signs in to them again.
  waiting: PlaidItem[]
  // Banks that still work and will stop soon unless the user does (#875).
  expiring: PlaidItem[]
  // The notices the user closed.
  closed: NoticeKey[]
  load: () => Promise<void>
  close: (keys: NoticeKey[]) => void
}

export const useReconnectStore = create<ReconnectState>((set, get) => ({
  waiting: [],
  expiring: [],
  closed: readClosed(),

  load: async () => {
    const user = signedIn()
    try {
      const items = (await listItems()).items.filter((it) => !it.all_hidden)
      if (user !== signedIn()) return
      const stopped = (it: PlaidItem) => it.last_sync_status === 'reauth_required' || consentOf(it)?.state === 'expired'
      const waiting = items.filter(stopped)
      const expiring = items.filter((it) => !stopped(it) && consentOf(it)?.state === 'soon')
      // A bank that works again may ask again the next time it stops.
      const current = [...waiting.map(stoppedKey), ...expiring.map(expiringKey)]
      const closed = get().closed.filter((key) => current.includes(key))
      if (closed.length !== get().closed.length) writeClosed(closed)
      set({ waiting, expiring, closed })
    } catch {
      // This is a secondary signal and must never blank a page.
      set({ waiting: [], expiring: [] })
    }
  },

  close: (keys) => {
    const closed = [...new Set([...get().closed, ...keys])]
    writeClosed(closed)
    set({ closed })
  },
}))

// The next user in this tab has banks of their own.
useAuthStore.subscribe((now, before) => {
  if (now.user?.id !== before.user?.id) useReconnectStore.setState({ waiting: [], expiring: [] })
})
