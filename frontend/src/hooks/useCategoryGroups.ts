import { useMemo } from 'react'
import { useAuthStore } from '../store/authStore'
import { categoryViewKey, useCategoryGroupsStore } from '../store/categoryGroupsStore'
import { useScopeStore } from '../store/scopeStore'
import type { Scope } from '../types/scope'

const NO_KEYS: string[] = []

// useCategoryViewKey names the current user's book for in-memory expansion.
export function useCategoryViewKey(scope: Scope): string {
  const userId = useAuthStore((state) => state.user?.id ?? null)
  const householdId = useScopeStore((state) => state.householdId)
  return categoryViewKey(scope, userId, householdId)
}

// useExpandedCategories reads and toggles the open groups of one view key.
export function useExpandedCategories(viewKey: string) {
  const stored = useCategoryGroupsStore((state) => state.expanded[viewKey])
  const toggleStored = useCategoryGroupsStore((state) => state.toggle)
  const keys = stored ?? NO_KEYS
  const expanded = useMemo(() => new Set(keys), [keys])
  return {
    expanded,
    toggle: (key: string) => toggleStored(viewKey, key),
  }
}
