import { create } from 'zustand'
import {
  bulkEditTransactions,
  categorizeTransaction,
  createTransaction as apiCreate,
  deleteTransaction as apiDelete,
  listTransactions,
  updateTransaction as apiUpdate,
  type TransactionListFilter,
} from '../api/transactions'
import { undoChange } from '../api/changes'
import { getImprovements } from '../api/organize'
import type { Undone } from '../types/change'
import type {
  BulkEditAction,
  BulkEditResult,
  CategoryEdit,
  CreateTransactionInput,
  Transaction,
  UpdateTransactionInput,
} from '../types/transaction'
import { errMsg } from '../lib/errors'
import { isFixedAssetsCategory } from '../lib/fixedAssets'
import { answerTo, refresh, sharedAccounts, unchanged } from '../lib/readCache'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'
import { useAuthStore } from './authStore'
import { useCategoriesStore } from './categoriesStore'

type State = {
  // Which book this list reads.
  scope: Scope
  transactions: Transaction[]
  total: number
  // The spending figure behind a spending-lens list (#571); null otherwise.
  spendTotal: string | null
  // Its currency and whether every matched line had a rate on its day (#1187).
  spendCurrency: string | null
  spendComplete: boolean
  // Shared accounts the book counts but does not list row by row.
  reportsOnlyAccounts: number
  loading: boolean
  error: string | null
  filter: TransactionListFilter
  // The search term the rows in `transactions` were loaded with. `filter`
  // already holds the next term while a request is in flight or after it fails.
  appliedSearch: string
  // Pagination: 0-based page; computed offset = page * pageSize.
  page: number
  pageSize: number

  fetch: () => Promise<void>
  setFilter: (f: TransactionListFilter) => void
  setPage: (p: number) => void
  create: (input: CreateTransactionInput) => Promise<Transaction>
  // Optimistic update: applies locally, then PATCHes; reverts on failure. When
  // the merchant's other transactions took over the category, the list loads
  // again.
  setCategory: (id: number, categoryID: number | null) => Promise<CategoryEdit>
  update: (id: number, input: UpdateTransactionInput) => Promise<Transaction>
  remove: (id: number) => Promise<void>
  // How many answers Organize waits for, once the changes under way are saved:
  // transactions of any account nobody is sure about yet, and improvements.
  countWaiting: () => Promise<number>
  // Bulk category / hide edit and its undo (#567). Both reload the page
  // afterwards, since the edit can move rows in or out of the active filter.
  // Errors land in `error` and are rethrown.
  bulkEdit: (ids: number[], action: BulkEditAction) => Promise<BulkEditResult>
  // Undoes a change by its receipt.
  undo: (receiptID: number) => Promise<Undone>
}

const PAGE_SIZE = 50

// The rows as they are now, with those of a failed write as they were before.
function restored(before: Transaction[], now: Transaction[], failed: Set<number>): Transaction[] {
  const current = new Map(now.map((t) => [t.id, t]))
  return before.flatMap((t) => (failed.has(t.id) ? t : current.get(t.id) ?? []))
}

type List = Awaited<ReturnType<typeof listTransactions>>

// request is what a list asks the server for, and its place in the read cache.
export function request({ filter, page, pageSize, scope = SCOPE_PERSONAL }: Pick<State, 'filter' | 'page' | 'pageSize'> & { scope?: Scope }) {
  const query = { ...filter, limit: pageSize, offset: page * pageSize }
  return { query, key: `${scope}/transactions/${JSON.stringify(query)}` }
}

type TransactionScope = { account_id?: number; asset_id?: number; group_trades?: boolean }

export const createTransactionsStore = (book: Scope = SCOPE_PERSONAL, scope?: TransactionScope) => {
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
  scope: book,
  transactions: [],
  total: 0,
  spendTotal: null,
  spendCurrency: null,
  spendComplete: true,
  reportsOnlyAccounts: 0,
  loading: scope !== undefined,
  error: null,
  filter: scope ?? {},
  appliedSearch: '',
  page: 0,
  pageSize: PAGE_SIZE,

  fetch: (() => {
    let fetchSeq = 0
    // The request the rows on screen answer.
    let shown = ''
    const show = (key: string, filter: TransactionListFilter, answer: List) => {
      shown = key
      set({
        transactions: answer.items,
        total: answer.total,
        spendTotal: answer.spend_total ?? null,
        spendCurrency: answer.spend_currency ?? null,
        spendComplete: answer.spend_complete !== false,
        reportsOnlyAccounts: answer.reports_only_accounts ?? 0,
        appliedSearch: filter.search ?? '',
      })
    }
    return async () => {
      const seq = ++fetchSeq
      set({ loading: true, error: null })
      // The household list checks what is shared first: a change to a share
      // makes earlier cached household answers unusable for this read.
      if (book === SCOPE_HOUSEHOLD) await sharedAccounts().catch(() => { /* the list read says why */ })
      if (seq !== fetchSeq) return
      // A list that was open before shows while it is read again. One from
      // before a change would bring the old values back.
      const asked = request(get())
      const kept = answerTo<List>(asked.key)
      if (asked.key !== shown && kept.data && unchanged(kept) && underWay.size === 0) show(asked.key, asked.query, kept.data)
      while (underWay.size > 0) await Promise.allSettled(underWay)
      if (seq !== fetchSeq) return
      const { page, pageSize } = get()
      const { key, query } = request(get())
      const seen = writes
      try {
        const answer = await refresh(key, () => listTransactions(query, book))
        if (seq !== fetchSeq) return
        if (seen !== writes) return get().fetch()
        // A write elsewhere (bulk edit, delete) can shrink the list
        // so the page we asked for no longer exists (#708). Step back to the
        // last real page instead of showing an empty page with no way back.
        const last = lastPage(answer.total, pageSize)
        if (answer.items.length === 0 && page > last) {
          set({ page: last })
          return get().fetch()
        }
        show(key, query, answer)
        set({ loading: false })
      } catch (err) {
        if (seq !== fetchSeq) return
        // Any earlier list is better than none; the page says it is one.
        const last = answerTo<List>(key).data
        if (key !== shown && last) show(key, query, last)
        set({ loading: false, error: errMsg(err) })
      }
    }
  })(),

  setFilter: (f) => {
    // Other filters start at their first page: the old page number would show
    // ghost rows.
    const filter = { ...f, ...scope }
    const same = JSON.stringify(filter) === JSON.stringify(get().filter)
    set(same ? { filter } : { filter, page: 0 })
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
    // Picking or clearing a category is the owner's choice: the server sets
    // categorization_method to 'manual'. Mirror that without a full reload.
    const keepsFixedAsset = isFixedAssetsCategory(useCategoriesStore.getState().categories, categoryID)
    const next = before
      .map((t) =>
        t.id === id
          ? {
              ...t,
              category_id: categoryID,
              categorization_method: 'manual',
              ...(keepsFixedAsset ? {} : { fixed_asset_account_id: null }),
            }
          : t,
      )
      // If the active filter restricts to a different method (e.g.
      // 'plaid_default'), the updated row no longer belongs in this list.
      // Filtering happens after the map so the user sees the change before
      // the row vanishes.
      .filter((t) => (filterMethod ? t.categorization_method === filterMethod : true))
    set({ transactions: next })
    let edit: CategoryEdit
    try {
      edit = await track(categorizeTransaction(id, categoryID))
    } catch (err) {
      set({ transactions: restored(before, get().transactions, new Set([id])), error: errMsg(err) })
      throw err
    }
    if (edit.followed) await get().fetch()
    return edit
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

  undo: async (receiptID) => {
    set({ error: null })
    try {
      const res = await undoChange(receiptID)
      await get().fetch()
      return res
    } catch (err) {
      set({ error: errMsg(err) })
      throw err
    }
  },

  countWaiting: async () => {
    while (underWay.size > 0) await Promise.allSettled(underWay)
    const [unsettled, improvements] = await Promise.all([listTransactions({ unsettled: true, limit: 1 }), getImprovements()])
    return unsettled.total + improvements.length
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

// The user's own list of every transaction.
export let useTransactionsStore = createTransactionsStore()
// The household's merged list of transactions the user may read one by one.
export let useHouseholdTransactionsStore = createTransactionsStore(SCOPE_HOUSEHOLD)

// The other lists by history entry, such as one opened from a spending figure.
// The way back finds them with their filters and page.
export const visitedLists = new Map<string, TransactionsStore>()

// Lists belong to who is signed in. The next user in this tab starts with new
// ones, also when a request of the last user is still under way.
useAuthStore.subscribe((now, before) => {
  if (now.user?.id === before.user?.id) return
  useTransactionsStore = createTransactionsStore()
  useHouseholdTransactionsStore = createTransactionsStore(SCOPE_HOUSEHOLD)
  visitedLists.clear()
})

// Highest valid 0-based page for `total` rows (0 when the list is empty).
function lastPage(total: number, pageSize: number): number {
  return Math.max(0, Math.ceil(total / pageSize) - 1)
}
