import { useCallback, useEffect, useState } from 'react'
import { getCashFlow, getCategoryTrend, getSpendByCategory, getTopMerchants } from '../api/dashboard'
import { monthWindow } from '../lib/month'
import type { CashFlowMonth, CategoryTrendItem, MerchantSpendItem, SpendByCategoryItem } from '../types/dashboard'
import type { Scope } from '../types/scope'

type Spending = {
  byCategory: SpendByCategoryItem[]
  topMerchants: MerchantSpendItem[]
  // The month's income / spending / net (#609); null if the server
  // returned no row for it.
  cashFlow: CashFlowMonth | null
  // The income-vs-spending trend window ending at this month (#658).
  cashFlowSeries: CashFlowMonth[]
  // The month vs. the months before it (#611).
  categoryTrend: CategoryTrendItem[]
}

export type PastMonthSpending = { retry: () => void } & (
  | { state: 'idle' | 'loading' | 'error' }
  | ({ state: 'ready' } & Spending)
)

// The trend shows six months, ending at the stepped-to month (#658) — the
// same window the page's own load uses for the current month.
const TREND_MONTHS = 6

// usePastMonthSpending loads one earlier month's category spend, top
// merchants (#607), income / spending totals (#609) and category trend
// against the months before it (#611); month null (the current month) loads
// nothing. Results are keyed by scope + month + attempt, so a slow response
// for a month the user has already stepped away from can't paint the wrong
// month.
export function usePastMonthSpending(month: string | null, scope: Scope = 'personal'): PastMonthSpending {
  const [attempt, setAttempt] = useState(0)
  const [loaded, setLoaded] = useState<{ key: string; spending: Spending | null } | null>(null)
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const key = month == null ? null : `${scope}:${month}#${attempt}`

  useEffect(() => {
    if (month == null || key == null) return
    let cancelled = false
    load(scope, month)
      .catch(() => null)
      .then((spending) => {
        if (!cancelled) setLoaded({ key, spending })
      })
    return () => {
      cancelled = true
    }
  }, [month, scope, key])

  if (key == null) return { state: 'idle', retry }
  if (loaded?.key !== key) return { state: 'loading', retry }
  if (!loaded.spending) return { state: 'error', retry }
  return { state: 'ready', ...loaded.spending, retry }
}

async function load(scope: Scope, month: string): Promise<Spending> {
  const window = monthWindow(month)
  const [byCategory, topMerchants, cashFlowSeries, categoryTrend] = await Promise.all([
    getSpendByCategory(scope, window),
    getTopMerchants(scope, 10, window),
    getCashFlow(scope, TREND_MONTHS, month),
    getCategoryTrend(scope, TREND_MONTHS, month),
  ])
  const cashFlow = cashFlowSeries.find((m) => m.month.slice(0, 7) === month) ?? null
  return { byCategory, topMerchants, cashFlow, cashFlowSeries, categoryTrend }
}
