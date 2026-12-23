import { create } from 'zustand'
import { deleteHousehold, getHousehold, leaveHousehold, renameHousehold } from '../api/households'
import { errMsg } from '../lib/errors'
import type { HouseholdDetail } from '../types/household'

type State = {
  detail: HouseholdDetail | null
  loading: boolean
  error: string | null

  load: () => Promise<void>
  // refresh keeps the shown detail while it loads, for use after a change.
  refresh: () => Promise<void>
  rename: (name: string) => Promise<void>
  leave: (id: number) => Promise<void>
  remove: (id: number) => Promise<void>
  clearError: () => void
}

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
    loading: false,
    error: null,

    load: async () => {
      set({ loading: true, error: null, detail: null })
      await get().refresh()
      set({ loading: false })
    },

    refresh: async () => {
      try {
        set({ detail: await getHousehold() })
      } catch (err) {
        set({ error: errMsg(err) })
      }
    },

    rename: async (name) => {
      await write(renameHousehold(name))
      await get().refresh()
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
