import { create } from 'zustand'
import { deleteHousehold, getHousehold, leaveHousehold, renameHousehold } from '../api/households'
import { errMsg } from '../lib/errors'
import type { HouseholdDetail } from '../types/household'
import { useAuthStore } from './authStore'

type State = {
  detail: HouseholdDetail | null
  error: string | null

  // load keeps the detail on screen while it reads a newer one.
  load: () => Promise<void>
  rename: (name: string) => Promise<void>
  leave: (id: number) => Promise<void>
  remove: (id: number) => Promise<void>
  clearError: () => void
}

const signedIn = () => useAuthStore.getState().user?.id

export const useHouseholdStore = create<State>((set, get) => {
  // write runs one change and shows why it failed; the caller still sees the
  // failure, so it can stay on the page.
  const write = async (change: Promise<unknown>) => {
    set({ error: null })
    try {
      await change
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  }

  return {
    detail: null,
    error: null,

    load: async () => {
      const user = signedIn()
      try {
        const detail = await getHousehold()
        if (user === signedIn()) set({ detail, error: null })
      } catch (err) {
        if (user === signedIn()) set({ error: errMsg(err) })
      }
    },

    rename: async (name) => {
      await write(renameHousehold(name))
      await get().load()
    },

    leave: async (id) => {
      await write(leaveHousehold(id))
      set({ detail: null })
    },

    remove: async (id) => {
      await write(deleteHousehold(id))
      set({ detail: null })
    },

    clearError: () => set({ error: null }),
  }
})

// The next user in this tab may belong to another household, or none.
useAuthStore.subscribe((now, before) => {
  if (now.user?.id !== before.user?.id) useHouseholdStore.setState({ detail: null, error: null })
})
