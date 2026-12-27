// Which category groups are open is view state, not a saved setting: it lives
// in memory for the current browsing session, isolated by user and book.
import { create } from 'zustand'
import type { Scope } from '../types/scope'

type State = {
  // view key -> expanded group keys ("category:<id>")
  expanded: Record<string, string[]>
  toggle: (view: string, key: string) => void
}

export const useCategoryGroupsStore = create<State>((set) => ({
  expanded: {},
  toggle: (view, key) => set((state) => {
    const now = state.expanded[view] ?? []
    const next = now.includes(key) ? now.filter((item) => item !== key) : [...now, key]
    return { expanded: { ...state.expanded, [view]: next } }
  }),
}))

// categoryViewKey isolates one person's book. Insights and Reports share a
// key so walking from one to the other and back keeps the same open groups.
export function categoryViewKey(scope: Scope, userId: number | null | undefined, householdId: number | null): string {
  const book = scope === 'household' ? `household:${householdId ?? 'none'}` : 'personal'
  return `${scope}:${userId ?? 'anonymous'}:${book}`
}

// Tests reset module state between isolated runs.
export function resetCategoryGroupsMemory(): void {
  useCategoryGroupsStore.setState({ expanded: {} })
}
