import { create } from 'zustand'
import { createCategory, deleteCategory, listCategories, renameCategory, updateCategory, type CategoryPatch } from '../api/categories'
import { keepStore } from '../lib/deviceCopy'
import type { Category, CategoryUsage } from '../types/category'

type State = {
  categories: Category[]
  loaded: boolean
  loading: boolean
  error: string | null
  // fetch reads the shared catalog the first time, and re-reads an already
  // loaded one in the background without clearing what is on screen, so every
  // page using categories picks up settings changed in another session.
  fetch: () => Promise<void>
  // reset drops the cached catalog and ignores any response still on its way.
  reset: () => void
  // create/update/rename write through the API and update the cached list, so
  // every category picker sees the shared catalog change without a reload.
  create: (input: { name: string; parent_id?: number | null }) => Promise<Category>
  update: (id: number, input: CategoryPatch) => Promise<Category>
  rename: (id: number, name: string) => Promise<Category>
  // remove deletes or merges a category (#575), then reloads the list:
  // subcategories may have moved under the replacement.
  remove: (id: number, replaceWith: number | 'none') => Promise<CategoryUsage>
}

const byName = (a: Category, b: Category) => a.name.localeCompare(b.name)

// One request at a time: a page mount, focus and visibility change together
// share the load already on its way.
let inflight: Promise<void> | null = null
let generation = 0

export const useCategoriesStore = create<State>((set, get) => {
  const load = (): Promise<void> => {
    if (inflight) return inflight
    const mine = generation
    const request = (async () => {
      try {
        const cats = await listCategories()
        if (mine !== generation) return
        set({ categories: cats, loaded: true, loading: false, error: null })
      } catch (err) {
        if (mine !== generation) return
        // A failed background refresh keeps the last good catalog; only a
        // first load with nothing to show reports the error.
        if (get().loaded) set({ loading: false })
        else set({ loading: false, error: err instanceof Error ? err.message : 'failed' })
      }
    })()
    inflight = request
    void request.then(() => {
      if (inflight === request) inflight = null
    })
    return request
  }

  return {
    categories: [],
    loaded: false,
    loading: false,
    error: null,
    fetch: async () => {
      if (!get().loaded && !get().loading) set({ loading: true, error: null })
      await load()
    },
    reset: () => {
      generation += 1
      inflight = null
      set({ categories: [], loaded: false, loading: false, error: null })
    },
    create: async (input) => {
      const c = await createCategory(input)
      set({ categories: [...get().categories, c].sort(byName) })
      return c
    },
    update: async (id, input) => {
      const c = await updateCategory(id, input)
      set({ categories: get().categories.map((x) => (x.id === id ? c : x)).sort(byName) })
      return c
    },
    rename: async (id, name) => {
      const c = await renameCategory(id, name)
      set({ categories: get().categories.map((x) => (x.id === id ? c : x)).sort(byName) })
      return c
    },
    remove: async (id, replaceWith) => {
      const moved = await deleteCategory(id, replaceWith)
      set({ categories: get().categories.filter((x) => x.id !== id) })
      const mine = generation
      try {
        const cats = await listCategories()
        if (mine === generation) set({ categories: cats })
      } catch {
        // The delete succeeded; a stale parent label is all that's left.
      }
      return moved
    },
  }
})

keepStore('categories', useCategoriesStore, ({ categories, loaded }) => (loaded ? { categories, loaded } : null))

function refreshOnForeground() {
  const { loaded, loading, error, fetch } = useCategoriesStore.getState()
  if (loaded || loading || error) void fetch()
}

if (typeof window !== 'undefined') {
  // Back to this tab or window: re-read the shared catalog that another
  // device or account may have changed. Both events often fire together and
  // the store's in-flight request keeps that to one call.
  window.addEventListener('focus', refreshOnForeground)
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') refreshOnForeground()
  })
}
