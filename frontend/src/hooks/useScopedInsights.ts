// useScopedInsights loads the Insights page for the active book (see
// README.md). Both books read the same reports; only the account list differs,
// because the household sees less about each account than its owner does.
import { useCallback, useEffect, useRef, useState } from 'react'
import { listAccounts } from '../api/accounts'
import { listBudgetSpend } from '../api/budgets'
import { listCategories } from '../api/categories'
import {
  getAccountBalances,
  getAllocation,
  getCashFlow,
  getCategoryTrend,
  getDashboardSummary,
  getNetWorth,
  getRecurring,
  getSpendByCategory,
  getTopMerchants,
} from '../api/dashboard'
import { listItems } from '../api/plaid'
import { listGoals } from '../api/savingsGoals'
import { institutionLabel } from '../lib/accountGroups'
import { errMsg } from '../lib/errors'
import type { UnpricedAsset } from '../types/account'
import type { BudgetSpend } from '../types/budget'
import type { Category } from '../types/category'
import type {
  AssetClassAllocation,
  CashFlowMonth,
  CategoryTrendItem,
  MerchantSpendItem,
  NetWorthPoint,
  RecurringItem,
  SpendByCategoryItem,
  TrendInterval,
} from '../types/dashboard'
import type { SavingsGoal } from '../types/savingsGoal'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'
import { useBook } from './useBook'

type InsightsAccountRow = {
  id: number
  name: string
  account_type: string
  currency: string
  balance: string
  // false when the balance leaves out unpriced or unconfirmed positions —
  // render as partial, never as a confident total (#339).
  balance_complete: boolean
  prices_from?: string
  balance_checked_on?: string
  // Where the account lives, in the same words Accounts uses
  // (institutionLabel, #659). Null in household scope: how a member's account
  // is connected is theirs to know.
  institution: string | null
  // The #370 unacknowledged-adjustment flag; personal scope only.
  needs_attention?: boolean
}

export type InsightsData = {
  scope: Scope
  period: { from: string; to: string }
  net_worth: string
  // Coverage includes both balances and prices.
  net_worth_complete: boolean
  // Missing prices visible in this scope. An empty list can accompany a partial total.
  net_worth_unpriced?: UnpricedAsset[]
  net_worth_prices_from?: string
  net_worth_currency?: string
  income: string
  spending: string
  net_worth_trend: NetWorthPoint[]
  trend_interval: TrendInterval
  categories: ReadonlyMap<number, Category>
  allocation: AssetClassAllocation[]
  budgets: (BudgetSpend & { category_name: string })[]
  goals: SavingsGoal[]
  accounts: InsightsAccountRow[]
  pending: ReadonlySet<DepthKey>
  // Parts that could not be read. Their rows are empty without meaning none.
  failed: ReadonlySet<DepthKey | 'budgets'>
} & Depth

// Spending depth (#367) — each fetched on its own so a failure stays in its
// own card instead of blanking the page, and arriving after the page is shown
// (#814): these are the slowest reads, so the page doesn't wait for them. A
// key in `pending` is still on its way.
type Depth = {
  // Positive spend per category (income excluded, negative = net refund);
  // the summary's by_category is the signed ledger sum.
  by_category: SpendByCategoryItem[]
  category_trend: CategoryTrendItem[]
  top_merchants: MerchantSpendItem[]
  cash_flow: CashFlowMonth[]
  recurring: RecurringItem[]
}
export type DepthKey = keyof Depth

const NO_DEPTH: Depth = { by_category: [], category_trend: [], top_merchants: [], cash_flow: [], recurring: [] }

const depthOf: { [K in DepthKey]: (scope: Scope) => Promise<Depth[K]> } = {
  by_category: (scope) => getSpendByCategory(scope),
  category_trend: (scope) => getCategoryTrend(scope, 6),
  top_merchants: (scope) => getTopMerchants(scope, 10),
  cash_flow: (scope) => getCashFlow(scope, 6),
  recurring: (scope) => getRecurring(scope),
}
const DEPTH_KEYS = Object.keys(depthOf) as DepthKey[]

type Result =
  | { state: 'loading' }
  | { state: 'error'; error: string }
  | { state: 'ready'; data: InsightsData }

// A short range has a real point per day, a longer one per week or month. The
// chart draws 3Y by quarter; its months stay in the details.
export const TREND_RANGES = [
  { months: 3, label: '3M', interval: 'day' },
  { months: 6, label: '6M', interval: 'week' },
  { months: 12, label: '1Y', interval: 'month' },
  { months: 36, label: '3Y', interval: 'month' },
] as const

async function loadTrend(scope: Scope, months: number) {
  const interval: TrendInterval = TREND_RANGES.find((r) => r.months === months)?.interval ?? 'month'
  return { net_worth_trend: await getNetWorth(scope, months, interval), trend_interval: interval }
}

// The range the page opens on (1Y).
export const DEFAULT_TREND_MONTHS = 12

type TrendControls = {
  trendMonths: number
  trendLoading: boolean
  trendError: boolean
  setTrendMonths: (months: number) => void
}

// reload refetches the active book's data in place (used after actions
// that change what the bands should show, e.g. a price refresh).
export function useScopedInsights(): Result & { reload: () => void; householdMissing: boolean } & TrendControls {
  const { scope, ready, householdMissing } = useBook()
  const [result, setResult] = useState<Result>({ state: 'loading' })
  const [nonce, setNonce] = useState(0)
  const reload = useCallback(() => setNonce((n) => n + 1), [])
  const [trendMonths, setTrendMonthsState] = useState(DEFAULT_TREND_MONTHS)
  const [trendLoading, setTrendLoading] = useState(false)
  const [trendError, setTrendError] = useState(false)
  // Read by the full load so a reload keeps the user's chosen range;
  // changing the range refetches only the trend, not the whole page.
  const monthsRef = useRef(DEFAULT_TREND_MONTHS)
  const trendSeq = useRef(0)

  // patch updates part of a page that is already shown.
  const patch = useCallback((change: (data: InsightsData) => Partial<InsightsData>) => {
    setResult((r) => (r.state === 'ready' ? { state: 'ready', data: { ...r.data, ...change(r.data) } } : r))
  }, [])

  const setTrendMonths = useCallback(
    (months: number) => {
      const previous = monthsRef.current
      monthsRef.current = months
      setTrendMonthsState(months)
      setTrendLoading(true)
      setTrendError(false)
      const seq = ++trendSeq.current
      loadTrend(scope, months)
        .then((trend) => {
          if (seq === trendSeq.current) patch(() => trend)
        })
        .catch(() => {
          if (seq !== trendSeq.current) return
          // Selection snaps back so the pressed button matches the chart.
          monthsRef.current = previous
          setTrendMonthsState(previous)
          setTrendError(true)
        })
        .finally(() => {
          if (seq === trendSeq.current) setTrendLoading(false)
        })
    },
    [scope, patch],
  )

  useEffect(() => {
    if (!ready) return
    let cancelled = false
    // Everything starts now; nothing waits on an unrelated request (#814).
    const core = loadCore(scope, monthsRef.current)
    const depth = DEPTH_KEYS.map((key) => ({ key, rows: depthOf[key](scope).catch(() => null) }))
    core.then(
      (data) => {
        if (cancelled) return
        setResult({ state: 'ready', data })
        for (const { key, rows } of depth) {
          void rows.then((value) => {
            if (cancelled) return
            patch(({ pending, failed }) => ({
              ...(value ? { [key]: value } : { failed: new Set([...failed, key]) }),
              pending: new Set([...pending].filter((k) => k !== key)),
            }))
          })
        }
      },
      (err: unknown) => {
        if (!cancelled) setResult({ state: 'error', error: errMsg(err) })
      },
    )
    return () => {
      cancelled = true
    }
  }, [ready, scope, nonce, patch])

  return { ...result, reload, householdMissing, trendMonths, trendLoading, trendError, setTrendMonths }
}

async function loadCore(scope: Scope, trendMonths: number): Promise<InsightsData> {
  const [summary, trend, allocation, budgets, goals, categories, accounts] = await Promise.all([
    getDashboardSummary(scope, 'current_month'),
    loadTrend(scope, trendMonths),
    getAllocation(scope),
    listBudgetSpend(scope).catch(() => null),
    listGoals(scope),
    listCategories(),
    scope === SCOPE_HOUSEHOLD ? householdAccounts(scope) : ownAccounts(),
  ])
  const byID = new Map(categories.map((c) => [c.id, c]))
  return {
    scope,
    period: { from: summary.period.from, to: summary.period.to },
    net_worth: summary.net_worth,
    net_worth_complete: summary.net_worth_complete,
    net_worth_unpriced: summary.net_worth_unpriced,
    net_worth_prices_from: summary.net_worth_prices_from,
    net_worth_currency: summary.net_worth_currency,
    income: summary.income,
    spending: summary.spending,
    ...trend,
    allocation,
    categories: byID,
    budgets: (budgets ?? [])
      .filter((b) => b.is_active)
      .map((b) => ({ ...b, category_name: byID.get(b.category_id)?.name ?? '—' })),
    goals,
    accounts,
    ...NO_DEPTH,
    pending: new Set(DEPTH_KEYS),
    failed: new Set(budgets ? [] : ['budgets']),
  }
}

async function ownAccounts(): Promise<InsightsAccountRow[]> {
  const { items } = await listAccounts({})
  // Linked accounts are labelled by their institution's name; only asked
  // for when some account is linked. A failure falls back to "Linked bank".
  const linked = items.some((a) => a.plaid_item_id) ? await listItems().catch(() => null) : null
  const names = new Map<string, string>()
  for (const it of linked?.items ?? []) if (it.institution_name) names.set(it.plaid_item_id, it.institution_name)
  return items.map((a) => ({
    id: a.id,
    name: a.name,
    account_type: a.account_type,
    currency: a.currency,
    balance: a.balance,
    balance_complete: a.balance_complete,
    prices_from: a.prices_from,
    institution: institutionLabel(a, names),
    needs_attention: a.needs_attention,
  }))
}

async function householdAccounts(scope: Scope): Promise<InsightsAccountRow[]> {
  const shared = await getAccountBalances(scope)
  return shared.map((a) => ({
    id: a.account_id,
    name: a.name,
    account_type: a.account_type,
    currency: a.currency,
    balance: a.balance,
    balance_complete: a.complete,
    prices_from: a.prices_from,
    balance_checked_on: a.balance_checked_on,
    institution: null,
  }))
}
