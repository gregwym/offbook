import { create } from 'zustand'
import {
  bulkEditTransactions,
  createTransaction as apiCreate,
  deleteTransaction as apiDelete,
  listTransactions,
  setTransactionsReviewed,
  undoBulkEdit as apiUndoBulkEdit,
  updateTransaction as apiUpdate,
  type TransactionListFilter,
} from '../api/transactions'
import type {
  BulkEditAction,
  BulkEditPrior,
  BulkEditResult,
  CreateTransactionInput,
  Transaction,
  UpdateTransactionInput,
} from '../types/transaction'
import { errMsg } from '../lib/errors'

type State = {
  transactions: Transaction[]
  total: number
  // The spending figure behind a spending-lens list (#571); null otherwise.
  spendTotal: string | null
  loading: boolean
  error: string | null
  filter: TransactionListFilter
  // Pagination: 0-based page; computed offset = page * pageSize.
  page: number
  pageSize: number
  // Review writes still in flight (#633). The inbox must not claim "all
  // caught up" while the server has not yet saved that state.
  reviewPending: number

  fetch: () => Promise<void>
  setFilter: (f: TransactionListFilter) => void
  setPage: (p: number) => void
  create: (input: CreateTransactionInput) => Promise<Transaction>
  // Optimistic update: applies locally, then PATCHes; reverts on failure.
  setCategory: (id: number, categoryID: number | null) => Promise<void>
  update: (id: number, input: UpdateTransactionInput) => Promise<Transaction>
  remove: (id: number) => Promise<void>
  // Optimistic bulk review/undo (#424). In the review inbox (filter.reviewed
  // === false) reviewed rows leave the list immediately; reverts on failure.
  // Writes are sent one at a time in click order, so the last action is the
  // one the server keeps (#633).
  markReviewed: (ids: number[], reviewed: boolean) => Promise<void>
  // Bulk category / hide edit and its undo (#567). Both reload the page
  // afterwards, since the edit can move rows in or out of the active filter.
  // Errors land in `error` and are rethrown.
  bulkEdit: (ids: number[], action: BulkEditAction) => Promise<BulkEditResult>
  undoBulkEdit: (undo: BulkEditPrior[]) => Promise<{ restored: number; kept: number }>
}

const PAGE_SIZE = 50

// Tail of the review-write chain (#633). Each markReviewed POST waits for the
// previous one to settle, so an Undo and a quick re-review can't reach the
// server out of order.
let reviewChain: Promise<unknown> = Promise.resolve()

// The rows as they are now, with those of a failed write as they were before.
function restored(before: Transaction[], now: Transaction[], failed: Set<number>): Transaction[] {
  const current = new Map(now.map((t) => [t.id, t]))
  return before.flatMap((t) => (failed.has(t.id) ? t : current.get(t.id) ?? []))
}

type TransactionScope = { account_id: number; asset_id?: number; group_trades?: boolean }

export const createTransactionsStore = (scope?: TransactionScope) => {
  // A list the server read before a change to a row was saved must not replace
  // what is on screen. So a load waits for the changes under way, and starts
  // again if another one began in the meantime.
  let writes = 0
  const underWay = new Set<Promise<unknown>>()
  const track = <T,>(write: Promise<T>): Promise<T> => {
    writes++
    underWay.add(write)
    const done = () => { underWay.delete(write) }
    write.then(done, done)
    return write
  }

  return create<State>((set, get) => ({
  transactions: [],
  total: 0,
  spendTotal: null,
  loading: scope !== undefined,
  error: null,
  filter: scope ?? {},
  page: 0,
  pageSize: PAGE_SIZE,
  reviewPending: 0,

  fetch: (() => {
    let fetchSeq = 0
    return async () => {
      const seq = ++fetchSeq
      set({ loading: true, error: null })
      while (underWay.size > 0) await Promise.allSettled(underWay)
      if (seq !== fetchSeq) return
      const { filter, page, pageSize } = get()
      const seen = writes
      try {
        const { items, total, spend_total } = await listTransactions({
          ...filter,
          limit: pageSize,
          offset: page * pageSize,
        })
        if (seq !== fetchSeq) return
        if (seen !== writes) return get().fetch()
        // A write elsewhere (review, bulk edit, delete) can shrink the list
        // so the page we asked for no longer exists (#708). Step back to the
        // last real page instead of showing an empty page with no way back.
        const last = lastPage(total, pageSize)
        if (items.length === 0 && page > last) {
          set({ page: last })
          return get().fetch()
        }
        set({ transactions: items, total, spendTotal: spend_total ?? null, loading: false })
      } catch (err) {
        if (seq !== fetchSeq) return
        set({ loading: false, error: errMsg(err) })
      }
    }
  })(),

  setFilter: (f) => {
    // Reset to first page whenever filters change — pagination of stale results
    // produces ghost rows.
    set({ filter: { ...f, ...scope }, page: 0 })
    void get().fetch()
  },

  setPage: (p) => {
    set({ page: Math.max(0, p) })
    void get().fetch()
  },

  create: async (input) => {
    set({ error: null })
    try {
      const t = await apiCreate(input)
      // Refetch (server-side filter + ordering wins).
      await get().fetch()
      return t
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  setCategory: async (id, categoryID) => {
    const before = get().transactions
    const filterMethod = get().filter.categorization_method
    // Picking a category server-side flips categorization_method to
    // 'manual' (clearing it nulls the method out). Mirror that locally
    // so a row immediately leaves the "Needs review" view per the v6 §04
    // acceptance criterion — no full reload.
    const newMethod: string | null = categoryID === null ? null : 'manual'
    const next = before
      .map((t) =>
        t.id === id
          ? { ...t, category_id: categoryID, categorization_method: newMethod ?? undefined }
          : t,
      )
      // If the active filter restricts to a different method (e.g.
      // 'plaid_default'), the updated row no longer belongs in this list.
      // Filtering happens after the map so the user sees the change before
      // the row vanishes.
      .filter((t) => (filterMethod ? t.categorization_method === filterMethod : true))
    set({ transactions: next })
    try {
      if (categoryID === null) {
        await track(apiUpdate(id, { clear_category: true }))
      } else {
        await track(apiUpdate(id, { category_id: categoryID }))
      }
    } catch (err) {
      set({ transactions: restored(before, get().transactions, new Set([id])), error: errMsg(err) })
      throw err
    }
  },

  update: async (id, input) => {
    set({ error: null })
    try {
      const t = await track(apiUpdate(id, input))
      set({ transactions: get().transactions.map((x) => (x.id === id ? t : x)) })
      return t
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  bulkEdit: async (ids, action) => {
    set({ error: null })
    try {
      const res = await bulkEditTransactions(ids, action)
      await get().fetch()
      return res
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  undoBulkEdit: async (undo) => {
    set({ error: null })
    try {
      const res = await apiUndoBulkEdit(undo)
      await get().fetch()
      return res
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  markReviewed: async (ids, reviewed) => {
    const { transactions: before, total: totalBefore, filter } = get()
    const idSet = new Set(ids)
    const stamp = new Date().toISOString()
    let next = before.map((t) =>
      idSet.has(t.id) ? { ...t, reviewed_at: reviewed ? (t.reviewed_at ?? stamp) : null } : t,
    )
    let total = totalBefore
    if (filter.reviewed !== undefined) {
      const leaving = next.filter((t) => idSet.has(t.id) && (t.reviewed_at != null) !== filter.reviewed)
      next = next.filter((t) => !leaving.includes(t))
      total = Math.max(0, totalBefore - leaving.length)
    }
    set({ transactions: next, total, error: null, reviewPending: get().reviewPending + 1 })
    const write = track(reviewChain.then(() => setTransactionsReviewed(ids, reviewed)))
    reviewChain = write.catch(() => undefined)
    let ok = false
    try {
      await write
      ok = true
    } catch (err) {
      set({ transactions: restored(before, get().transactions, idSet), total: get().total + totalBefore - total, error: errMsg(err) })
      throw err
    } finally {
      const pending = get().reviewPending - 1
      const s = get()
      // The rows on screen all left the filter but more still match it
      // (e.g. the sole row on page 2 of 51, #708): reload a real page
      // rather than announce an empty inbox. Only once the last queued
      // write has landed, so the reload sees every saved review.
      if (ok && pending === 0 && s.transactions.length === 0 && s.total > 0) {
        set({ reviewPending: 0, page: Math.min(s.page, lastPage(s.total, s.pageSize)), loading: true })
        void get().fetch()
      } else {
        set({ reviewPending: pending })
      }
    }
  },

  remove: async (id) => {
    set({ error: null })
    try {
      await track(apiDelete(id))
      const { transactions, total } = get()
      const next = transactions.filter((t) => t.id !== id)
      set({ transactions: next, total: Math.max(0, total - (transactions.length - next.length)) })
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },
  }))
}

export type TransactionsStore = ReturnType<typeof createTransactionsStore>
export const useTransactionsStore = createTransactionsStore()

// Highest valid 0-based page for `total` rows (0 when the list is empty).
function lastPage(total: number, pageSize: number): number {
  return Math.max(0, Math.ceil(total / pageSize) - 1)
}
