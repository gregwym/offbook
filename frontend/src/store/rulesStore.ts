import { create } from 'zustand'
import {
  applyRules as apiApply,
  createRule as apiCreate,
  deleteRule as apiDelete,
  listRules,
  reorderRules,
  updateRule as apiUpdate,
} from '../api/categorizationRules'
import type {
  ApplyResult,
  ApplyScope,
  CategorizationRule,
  CreateRuleInput,
  UpdateRuleInput,
} from '../types/categorizationRule'
import { useAuthStore } from './authStore'

type State = {
  rules: CategorizationRule[]
  // The list was read at least once, so an empty one means no rules.
  loaded: boolean
  loading: boolean
  // error is the human-readable message; code is the machine-readable hint
  // (INVALID_REGEX, UNKNOWN_CATEGORY, ...). Forms switch on code to attach
  // the error to a specific field — see RulesPage.
  error: string | null
  code: string | null
  fetch: () => Promise<void>
  create: (input: CreateRuleInput) => Promise<CategorizationRule>
  update: (id: number, input: UpdateRuleInput) => Promise<CategorizationRule>
  remove: (id: number) => Promise<void>
  move: (id: number, offset: -1 | 1) => Promise<void>
  apply: (scope?: ApplyScope, dryRun?: boolean, includeManual?: boolean) => Promise<ApplyResult>
  clearError: () => void
}

const nothing = { rules: [], loaded: false, loading: false, error: null, code: null }

const signedIn = () => useAuthStore.getState().user?.id

export const useRulesStore = create<State>((set, get) => ({
  ...nothing,

  fetch: async () => {
    const user = signedIn()
    set({ loading: true, error: null, code: null })
    try {
      const items = await listRules()
      if (user === signedIn()) set({ rules: items, loaded: true, loading: false })
    } catch (err) {
      if (user === signedIn()) set({ loading: false, ...errInfo(err) })
    }
  },

  create: async (input) => {
    set({ error: null, code: null })
    try {
      const rule = await apiCreate(input)
      await get().fetch()
      return rule
    } catch (err) {
      set(errInfo(err))
      throw err
    }
  },

  update: async (id, input) => {
    set({ error: null, code: null })
    try {
      const rule = await apiUpdate(id, input)
      set({ rules: get().rules.map((r) => (r.id === id ? rule : r)) })
      return rule
    } catch (err) {
      set(errInfo(err))
      throw err
    }
  },

  remove: async (id) => {
    set({ error: null, code: null })
    try {
      await apiDelete(id)
      set({ rules: get().rules.filter((r) => r.id !== id) })
    } catch (err) {
      set(errInfo(err))
      throw err
    }
  },

  // move shifts a rule one place up (-1) or down (+1) in run order. The
  // list updates right away; on failure it goes back to the server order.
  move: async (id, offset) => {
    const rules = get().rules
    const from = rules.findIndex((r) => r.id === id)
    const to = from + offset
    if (from < 0 || to < 0 || to >= rules.length) return
    const next = [...rules]
    ;[next[from], next[to]] = [next[to], next[from]]
    set({ rules: next, error: null, code: null })
    try {
      set({ rules: await reorderRules(next.map((r) => r.id)) })
    } catch (err) {
      const info = errInfo(err)
      await get().fetch()
      set(info)
    }
  },

  apply: async (scope, dryRun, includeManual) => {
    set({ error: null, code: null })
    try {
      const result = await apiApply(scope, dryRun, includeManual)
      // Re-fetch transactions is a page-level concern; rules themselves
      // didn't change, so no rules-store refresh needed.
      return result
    } catch (err) {
      set(errInfo(err))
      throw err
    }
  },

  clearError: () => set({ error: null, code: null }),
}))

// The next user in this tab has rules of their own.
useAuthStore.subscribe((now, before) => {
  if (now.user?.id !== before.user?.id) useRulesStore.setState(nothing)
})

function errInfo(err: unknown): { error: string; code: string | null } {
  if (err && typeof err === 'object' && 'response' in err) {
    const r = (err as { response?: { data?: { error?: string; code?: string } } }).response
    if (r?.data?.error) return { error: r.data.error, code: r.data.code ?? null }
  }
  if (err instanceof Error) return { error: err.message, code: null }
  return { error: 'request failed', code: null }
}
