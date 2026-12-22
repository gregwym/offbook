// useScopedInsights — single hook backing the InsightsPage 5 bands.
// Picks personal vs household data sources via the active scope and
// returns a normalized shape so the InsightsPage doesn't branch on scope.
//
// Household scope fans out to the aggregator (`service/household`). The
// aggregator is the only path for cross-user reads; this hook must never
// call household repos directly. Personal scope hits the existing per-user
// dashboard/portfolio/budget/goal/account endpoints.
import { useCallback, useEffect, useRef, useState } from 'react'
import { listAccounts } from '../api/accounts'
import { getBudgetSpend, listBudgets } from '../api/budgets'
import { listCategories } from '../api/categories'
import {
  getAllocation,
  getCashFlow,
  getCategoryTrend,
  getDashboardSummary,
  getNetWorth,
  getRecurring,
  getSpendByCategory,
  getTopMerchants,
} from '../api/dashboard'
import {
  getBudgetPace,
  getGoalProgress,
  getHouseholdAccountSummaries,
  getHouseholdAllocation,
  getHouseholdCashFlow,
  getHouseholdCategoryTrend,
  getHouseholdDashboard,
  getHouseholdSpendByCategory,
  getHouseholdNetWorthTrend,
  getHouseholdTopMerchants,
} from '../api/householdAggregator'
import { listItems } from '../api/plaid'
import { listGoals } from '../api/savingsGoals'
import { institutionLabel } from '../lib/accountGroups'
import { useScopeStore } from '../store/scopeStore'
import type { UnpricedAsset } from '../types/account'
import { SCOPE_HOUSEHOLD } from '../types/scope'

export type InsightsCategoryRow = {
  complete: boolean
  category_id: number | null
  name: string
  amount: string
}

export type InsightsTrendPoint = {
  date: string // YYYY-MM-DD (we slice off any time component)
  value: string
  // false when an asset held at this month-end had no available price, so
  // `value` is a partial sum (#282/#339).
  complete: boolean
  // Personal scope only: month-end value per asset kind (#374 drill-in).
  by_kind?: { kind: string; value: string; complete: boolean }[]
}

export type InsightsAllocationRow = {
  kind: string
  value: string
  // false when a position of this kind had no fresh price — `value` is a
  // partial sum (#282). Rendering of the flag lands with #339.
  complete: boolean
}

export type InsightsBudgetRow = {
  currency: string
  spending_complete: boolean
  id: number
  category_id: number
  category_name: string
  period: string
  limit: string
  // limit + any rolled-in balance (#613); pct and the bar measure against it.
  carryover: string
  available: string
  spent: string
  pct: number // spent / available, 0..N (>1.0 = over budget)
  // The current period's [start, end) window — personal scope only, for the
  // spending drill-down link (#571).
  period_start?: string
  period_end?: string
}

export type InsightsGoalRow = {
  id: number
  name: string
  target: string
  current: string
  progress_pct: number // 0..1
  target_date: string | null
}

export type InsightsAccountRow = {
  balance_checked_on?: string
  id: number
  name: string
  account_type: string
  currency: string
  balance: string
  // false when the balance leaves out unpriced or unconfirmed positions —
  // render as partial, never as a confident total (#339).
  balance_complete: boolean
  prices_from?: string
  // institution names where the account lives in the same words Accounts
  // uses (institutionLabel, #659): the linked bank's name or "Manual". Null in
  // household scope, where the aggregator doesn't say how an account is fed.
  institution: string | null
  last_synced_at: string | null
  // needs_attention surfaces the #370 unacknowledged-adjustment flag.
  // Personal scope only — the household aggregator doesn't expose
  // per-account reconciliation state (undefined in household scope).
  needs_attention?: boolean
  owner_user_id?: number
  visibility?: 'balance_only' | 'balance_and_txns'
}

// InsightsCategoryTrendRow is one category's month-over-month spend series
// plus the this-month vs. trailing-average comparison (#367).
export type InsightsCategoryTrendRow = {
  complete: boolean
  category_id: number | null
  name: string
  months: { month: string; amount: string }[]
  this_month: string
  trailing_average: string
  // Months trailing_average averages (#692); 0 = nothing earlier.
  trailing_months: number
  // #695: partial_month = this_month is month-to-date (the month in
  // progress); it is compared with expected_by_now, the trailing average
  // pro-rated server-side to elapsed_days of days_in_month.
  partial_month?: boolean
  expected_by_now?: string
  elapsed_days?: number
  days_in_month?: number
}

// InsightsMerchantRow is one row of the top-merchants view (#367).
export type InsightsMerchantRow = {
  complete: boolean
  merchant: string
  amount: string
  count: number
}

// InsightsCashFlowMonth is one month of the income-vs-spending trend (#367).
export type InsightsCashFlowMonth = {
  complete: boolean
  month: string
  inflow: string
  outflow: string
  net: string
}

// InsightsRecurringRow is one deterministically detected recurring charge
// (#368). Personal scope only — household needs its own aggregator design.
export type InsightsRecurringRow = {
  merchant: string
  cadence: 'weekly' | 'monthly' | 'annual'
  occurrences: number
  last_amount: string
  last_date: string
  next_expected_date: string
  monthly_equivalent: string
  // 'lapsed' once the charge stopped arriving (#653); not part of the
  // monthly total.
  status: 'active' | 'lapsed'
}

export type InsightsData = {
  scope: 'personal' | 'household'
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
  by_category: InsightsCategoryRow[]
  net_worth_trend: InsightsTrendPoint[]
  allocation: InsightsAllocationRow[]
  budgets: InsightsBudgetRow[]
  goals: InsightsGoalRow[]
  accounts: InsightsAccountRow[]
  // Spending depth (#367) — each fetched on its own so a failure degrades
  // just that section instead of blanking the page (empty array = no data or
  // the fetch failed), and arriving after the page is shown (#814): a key in
  // `pending` is still on its way.
  category_trend: InsightsCategoryTrendRow[]
  top_merchants: InsightsMerchantRow[]
  cash_flow: InsightsCashFlowMonth[]
  // Recurring charges (#368) — personal scope only; always empty in
  // household scope until that surface gets its own aggregator design.
  recurring: InsightsRecurringRow[]
  // Household-only counts. Surfaced so the page can render the
  // "live / in-grace" hint without re-fetching.
  live_member_count?: number
  in_grace_count?: number
  pending: ReadonlySet<DepthKey>
}

// The bands that render after the rest of the page (#814). They are the
// slowest reads (whole-history recurring detection, month-by-month series),
// so the page no longer waits for them.
export type DepthKey = 'by_category' | 'category_trend' | 'top_merchants' | 'cash_flow' | 'recurring'

type DepthRequests = { [K in DepthKey]?: Promise<InsightsData[K]> }

// A load starts every request at once; `core` resolves with the page minus
// the depth bands, which settle one by one.
type Load = { core: Promise<InsightsData>; depth: DepthRequests }

// A failed depth read shows as that band's empty state (#266 pattern).
function band<T>(request: Promise<T[]>): Promise<T[]> {
  return request.catch(() => [])
}

type Result =
  | { state: 'idle' }
  | { state: 'loading' }
  | { state: 'error'; error: string }
  | { state: 'ready'; data: InsightsData }

// reload refetches the active scope's data in place (used after actions
// that change what the bands should show, e.g. a price refresh).
export const TREND_RANGES = [
  { months: 3, label: '3M' },
  { months: 6, label: '6M' },
  { months: 12, label: '1Y' },
  { months: 36, label: '3Y' },
] as const

// The range the page opens on (1Y).
export const DEFAULT_TREND_MONTHS = 12

type TrendControls = {
  trendMonths: number
  trendLoading: boolean
  trendError: boolean
  setTrendMonths: (months: number) => void
}

export function useScopedInsights(): Result & { reload: () => void } & TrendControls {
  const { active, hydrated, householdId } = useScopeStore()
  const [result, setResult] = useState<Result>({ state: 'loading' })
  const [nonce, setNonce] = useState(0)
  const reload = useCallback(() => setNonce((n) => n + 1), [])
  const [trendMonths, setTrendMonthsState] = useState(DEFAULT_TREND_MONTHS)
  const [trendLoading, setTrendLoading] = useState(false)
  const [trendError, setTrendError] = useState(false)
  // Read by the full loaders so a reload keeps the user's chosen range;
  // changing the range refetches only the trend, not the whole page.
  const monthsRef = useRef(DEFAULT_TREND_MONTHS)
  const trendSeq = useRef(0)

  const setTrendMonths = useCallback(
    (months: number) => {
      const previous = monthsRef.current
      monthsRef.current = months
      setTrendMonthsState(months)
      setTrendLoading(true)
      setTrendError(false)
      const seq = ++trendSeq.current
      const fetchTrend =
        active === SCOPE_HOUSEHOLD && householdId != null
          ? getHouseholdNetWorthTrend(months).then((t) =>
              t.map((p) => ({ date: p.date.slice(0, 10), value: p.value, complete: p.complete, by_kind: p.by_kind })),
            )
          : getNetWorth(months).then((t) =>
              t.map((p) => ({ date: p.date.slice(0, 10), value: p.total, complete: p.complete, by_kind: p.by_kind })),
            )
      fetchTrend
        .then((trend) => {
          if (seq !== trendSeq.current) return
          setResult((r) =>
            r.state === 'ready' ? { state: 'ready', data: { ...r.data, net_worth_trend: trend } } : r,
          )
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
    [active, householdId],
  )

  useEffect(() => {
    if (!hydrated) return
    let cancelled = false

    const run = async () => {
      const { core, depth } =
        active === SCOPE_HOUSEHOLD && householdId != null
          ? loadHousehold(monthsRef.current)
          : loadPersonal(monthsRef.current)
      let data: InsightsData
      try {
        data = await core
      } catch (err) {
        if (!cancelled) setResult({ state: 'error', error: errMsg(err) })
        return
      }
      if (cancelled) return
      setResult({ state: 'ready', data })
      for (const key of Object.keys(depth) as DepthKey[]) {
        void depth[key]!.then((value) => {
          if (cancelled) return
          setResult((r) => {
            if (r.state !== 'ready') return r
            const pending = new Set(r.data.pending)
            pending.delete(key)
            return { state: 'ready', data: { ...r.data, [key]: value, pending } }
          })
        })
      }
    }
    void run()
    return () => {
      cancelled = true
    }
  }, [active, hydrated, householdId, nonce])

  return { ...result, reload, trendMonths, trendLoading, trendError, setTrendMonths }
}

function loadPersonal(trendMonths = 12): Load {
  // Everything starts now; nothing waits on an unrelated request (#814).
  const depth: DepthRequests = {
    // Positive spend per category (income excluded, negative = net refund);
    // summary.by_category is the signed ledger sum and is not a spending series.
    by_category: band(getSpendByCategory()),
    category_trend: band(getCategoryTrend(6)),
    top_merchants: band(getTopMerchants(10)),
    cash_flow: band(getCashFlow(6)),
    recurring: band(getRecurring()),
  }
  const accountsRequest = listAccounts({})
  // Linked accounts are labelled by their institution's name; only asked
  // for when some account is linked. A failure falls back to "Linked bank".
  const plaidNamesRequest = accountsRequest
    .then((resp) => (resp.items.some((a) => a.plaid_item_id) ? listItems() : { items: [], total: 0 }))
    .then(
      (resp) => {
        const names = new Map<string, string>()
        for (const it of resp.items) if (it.institution_name) names.set(it.plaid_item_id, it.institution_name)
        return names
      },
      () => new Map<string, string>(),
    )
  // Per-budget spend — fan out, drop silently on row failures so one
  // missing spend doesn't blank the band.
  const budgetsRequest = listBudgets().then(async (budgets) => {
    const active = budgets.filter((b) => b.is_active)
    const spend = await Promise.allSettled(active.map((b) => getBudgetSpend(b.id)))
    return active.map((b, i) => ({ budget: b, spend: spend[i] }))
  })

  const core = (async (): Promise<InsightsData> => {
    const [summary, trend, allocation, budgets, goals, accountsResp, categories, plaidNames] = await Promise.all([
      getDashboardSummary('current_month'),
      getNetWorth(trendMonths),
      getAllocation(),
      budgetsRequest,
      listGoals(),
      accountsRequest,
      listCategories(),
      plaidNamesRequest,
    ])

    const categoryName = new Map<number, string>()
    for (const c of categories) categoryName.set(c.id, c.name)

    const budgetRows: InsightsBudgetRow[] = []
    for (const { budget: b, spend: r } of budgets) {
      if (r.status !== 'fulfilled') continue
      budgetRows.push({
        id: b.id,
        category_id: b.category_id,
        category_name: categoryName.get(b.category_id) ?? '—',
        period: b.period,
        limit: r.value.limit,
        spending_complete: r.value.spending_complete,
        currency: r.value.currency,
        carryover: r.value.carryover,
        available: r.value.available,
        spent: r.value.spent,
        pct: r.value.pct,
        period_start: r.value.period_start,
        period_end: r.value.period_end,
      })
    }

    return {
      scope: 'personal',
      period: { from: summary.period.from, to: summary.period.to },
      net_worth: summary.net_worth,
      net_worth_complete: summary.net_worth_complete,
      net_worth_unpriced: summary.net_worth_unpriced,
      net_worth_prices_from: summary.net_worth_prices_from,
      net_worth_currency: summary.net_worth_currency,
      income: summary.income,
      spending: summary.spending,
      by_category: [],
      net_worth_trend: trend.map((p) => ({
        date: p.date.slice(0, 10),
        value: p.total,
        complete: p.complete,
        by_kind: p.by_kind,
      })),
      allocation: allocation.map((a) => ({ kind: a.kind, value: a.value, complete: a.complete })),
      budgets: budgetRows,
      goals: goals.map((g) => ({
        id: g.id,
        name: g.name,
        target: g.target_amount,
        current: g.current_amount,
        progress_pct: g.progress_pct,
        target_date: g.target_date ?? null,
      })),
      accounts: accountsResp.items.map((a) => ({
        id: a.id,
        name: a.name,
        account_type: a.account_type,
        currency: a.currency,
        balance: a.balance,
        balance_complete: a.balance_complete,
        prices_from: a.prices_from,
        institution: institutionLabel(a, plaidNames),
        last_synced_at: a.last_synced_at,
        needs_attention: a.needs_attention,
      })),
      category_trend: [],
      top_merchants: [],
      cash_flow: [],
      recurring: [],
      pending: new Set(Object.keys(depth) as DepthKey[]),
    }
  })()
  return { core, depth }
}

function loadHousehold(trendMonths = 12): Load {
  const depth: DepthRequests = {
    // Positive spend per category, income excluded — the personal predicate
    // (#619); dashboard.by_category is the signed ledger sum.
    by_category: band(getHouseholdSpendByCategory()),
    category_trend: band(getHouseholdCategoryTrend(6)),
    top_merchants: band(getHouseholdTopMerchants(10)),
    cash_flow: band(getHouseholdCashFlow(6)),
  }

  const core = (async (): Promise<InsightsData> => {
    const [dashboard, trend, allocation, accounts, budgetPace, goalProgress] = await Promise.all([
      getHouseholdDashboard('current_month'),
      getHouseholdNetWorthTrend(trendMonths),
      getHouseholdAllocation(),
      getHouseholdAccountSummaries(),
      getBudgetPace('current_month'),
      getGoalProgress(),
    ])

    // BudgetPace names each category server-side (#615); "Category #N"
    // only if the category is gone.
    const budgetRows: InsightsBudgetRow[] = budgetPace.map((p) => ({
      id: p.budget_id,
      category_id: p.category_id,
      category_name: p.category_name || `Category #${p.category_id}`,
      period: p.period,
      limit: p.budget,
      spending_complete: p.spending_complete,
      currency: p.currency,
      carryover: p.carryover,
      available: p.available,
      spent: p.spent,
      pct: Number.parseFloat(p.pace) || 0,
    }))

    return {
      scope: 'household',
      period: { from: dashboard.period.from, to: dashboard.period.to },
      net_worth: dashboard.net_worth,
      net_worth_currency: dashboard.net_worth_currency,
      net_worth_complete: dashboard.net_worth_complete,
      net_worth_unpriced: dashboard.net_worth_unpriced,
      net_worth_prices_from: dashboard.net_worth_prices_from,
      income: dashboard.income,
      spending: dashboard.spending,
      by_category: [],
      net_worth_trend: trend.map((p) => ({
        date: p.date.slice(0, 10),
        value: p.value,
        complete: p.complete,
        by_kind: p.by_kind,
      })),
      allocation: allocation.map((a) => ({ kind: a.kind, value: a.value, complete: a.complete })),
      budgets: budgetRows,
      goals: goalProgress.map((g) => ({
        id: g.goal_id,
        name: g.name,
        target: g.target_amount,
        current: g.current_amount,
        progress_pct: Number.parseFloat(g.progress) || 0,
        target_date: g.target_date ?? null,
      })),
      accounts: accounts.map((a) => ({
        id: a.account_id,
        name: a.name,
        account_type: a.account_type,
        currency: a.currency,
        balance: a.balance,
        balance_complete: a.complete,
        prices_from: a.prices_from,
        balance_checked_on: a.balance_checked_on,
        // Household-shared accounts can be either Plaid-linked or manual,
        // but the aggregator doesn't surface that distinction (would leak
        // a per-owner plaid_item indicator), so no institution is shown.
        institution: null,
        last_synced_at: null,
        owner_user_id: a.owner_user_id,
        visibility: a.visibility,
      })),
      category_trend: [],
      top_merchants: [],
      cash_flow: [],
      // Recurring detection is personal-scope only for #368 — household needs
      // its own aggregator design (privacy rules for cross-member cadence
      // data aren't defined yet).
      recurring: [],
      live_member_count: dashboard.live_member_count,
      in_grace_count: dashboard.in_grace_count,
      pending: new Set(Object.keys(depth) as DepthKey[]),
    }
  })()
  return { core, depth }
}

function errMsg(err: unknown): string {
  if (err && typeof err === 'object' && 'response' in err) {
    const r = (err as { response?: { data?: { error?: string } } }).response
    if (r?.data?.error) return r.data.error
  }
  if (err instanceof Error) return err.message
  return 'request failed'
}
