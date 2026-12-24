import { useState } from 'react'
import type { DepthKey, InsightsData } from '../../hooks/useScopedInsights'
import { usePastMonthSpending } from '../../hooks/usePastMonthSpending'
import { currentMonth, monthLabel, monthWindow } from '../../lib/month'

// useMonthView is the month the cash flow and spending cards show (#607).
// month null is the current one, served from the page's own load; an earlier
// one loads by itself.
export function useMonthView(data: InsightsData, reload: () => void) {
  const [month, setMonth] = useState<string | null>(null)
  const past = usePastMonthSpending(month, data.scope)
  const shown = month ?? currentMonth()
  const loaded = past.state === 'ready' ? past : null
  return {
    month,
    setMonth,
    shown,
    label: monthLabel(shown),
    period: month ? monthWindow(month) : { from: data.period.from, to: data.period.to },
    categories: month ? (loaded?.byCategory ?? []) : data.by_category,
    merchants: month ? (loaded?.topMerchants ?? []) : data.top_merchants,
    trend: month ? (loaded?.categoryTrend ?? []) : data.category_trend,
    flow: month ? (loaded?.cashFlowSeries ?? []) : data.cash_flow,
    totals: month ? (loaded?.cashFlow ?? null) : (data.cash_flow.find((m) => m.month.slice(0, 7) === shown) ?? null),
    failed: (key: DepthKey) => (month ? past.state === 'error' : data.failed.has(key)),
    retry: month ? past.retry : reload,
    // The current month's figures arrive after the page shows (#814).
    waiting: (key: DepthKey) => (month ? past.state === 'loading' : data.pending.has(key)),
  }
}

export type MonthView = ReturnType<typeof useMonthView>
