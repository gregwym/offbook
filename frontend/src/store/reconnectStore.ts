import { create } from 'zustand'
import { listItems } from '../api/plaid'
import type { PlaidItem } from '../types/plaid'
import { useAuthStore } from './authStore'

const CLOSED_KEY = 'offbook.reconnect.closed'

function readClosed(): number[] {
  try {
    const ids: unknown = JSON.parse(window.localStorage.getItem(CLOSED_KEY) ?? '[]')
    return Array.isArray(ids) ? ids.filter((id) => typeof id === 'number') : []
  } catch {
    return []
  }
}

function writeClosed(ids: number[]) {
  try {
    window.localStorage.setItem(CLOSED_KEY, JSON.stringify(ids))
  } catch { /* without storage the notice returns after a reload */ }
}

const signedIn = () => useAuthStore.getState().user?.id

type ReconnectState = {
  // Banks that stopped syncing until the user signs in to them again.
  waiting: PlaidItem[]
  // The ones whose notice the user closed.
  closed: number[]
  load: () => Promise<void>
  close: () => void
}

export const useReconnectStore = create<ReconnectState>((set, get) => ({
  waiting: [],
  closed: readClosed(),

  load: async () => {
    const user = signedIn()
    try {
      const { items } = await listItems()
      if (user !== signedIn()) return
      const waiting = items.filter((it) => it.last_sync_status === 'reauth_required')
      // A bank that works again may ask again the next time it stops.
      const closed = get().closed.filter((id) => waiting.some((it) => it.id === id))
      if (closed.length !== get().closed.length) writeClosed(closed)
      set({ waiting, closed })
    } catch {
      // This is a secondary signal and must never blank a page.
      set({ waiting: [] })
    }
  },

  close: () => {
    const closed = get().waiting.map((it) => it.id)
    writeClosed(closed)
    set({ closed })
  },
}))

// The next user in this tab has banks of their own.
useAuthStore.subscribe((now, before) => {
  if (now.user?.id !== before.user?.id) useReconnectStore.setState({ waiting: [] })
})
