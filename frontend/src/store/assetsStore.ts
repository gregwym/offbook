import { create } from 'zustand'
import { ensureAsset as apiEnsure, listAssets } from '../api/assets'
import type { Asset, EnsureAssetInput } from '../types/asset'

type State = {
  assets: Asset[]
  loaded: boolean
  loading: boolean
  error: string | null
  fetch: () => Promise<void>
  // refresh reloads the catalog even after the initial load, coalescing
  // concurrent callers into one request. Used when transactions reference
  // assets that a sync added after this session's catalog was cached.
  refresh: () => Promise<void>
  // ensure adds the returned asset to the cache when it wasn't there yet.
  ensure: (input: EnsureAssetInput) => Promise<Asset>
}

// Assets are global reference data — cache once per session and refresh on
// ensure-create. A transaction page can ask refresh for a newly referenced
// asset once per data round; failed or still-missing assets do not retry.
export const useAssetsStore = create<State>((set, get) => {
  let pending: Promise<void> | null = null

  const loadCatalog = () => {
    if (pending) return pending
    set({ loading: true, error: null })
    pending = listAssets().then(
      (assets) => {
        // Clear the in-flight marker before publishing: a listener may react to
        // the fresh catalog by asking for another refresh right away.
        pending = null
        // Keep any asset added to the cache by ensure() while the request was
        // in flight; the catalog response is otherwise authoritative.
        set((state) => {
          const byID = new Map(assets.map((asset) => [asset.id, asset]))
          for (const existing of state.assets) {
            if (!byID.has(existing.id)) byID.set(existing.id, existing)
          }
          return { assets: [...byID.values()], loaded: true, loading: false }
        })
      },
      (err) => {
        pending = null
        set({ loading: false, error: err instanceof Error ? err.message : 'failed' })
      },
    )
    return pending
  }

  return {
    assets: [],
    loaded: false,
    loading: false,
    error: null,
    fetch: async () => {
      if (get().loaded || get().loading) return
      await loadCatalog()
    },
    refresh: async () => {
      await loadCatalog()
    },
    ensure: async (input) => {
      const a = await apiEnsure(input)
      const existing = get().assets.find((x) => x.id === a.id)
      if (!existing) {
        set({ assets: [...get().assets, a] })
      }
      return a
    },
  }
})
