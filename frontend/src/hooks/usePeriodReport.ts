// usePeriodReport loads everything on Insights that belongs to the chosen
// days: net worth over time, cash flow, spending, and the days to compare
// with. Each part shows as soon as it arrives, so one slow chart or figure
// never holds the rest of the days back.
import { useCallback, useEffect, useRef, useState } from 'react'
import { listBudgetSpend } from '../api/budgets'
import { getCashFlow, getNetWorth, getPrincipalPaid, getSpendByCategory, getTopMerchants } from '../api/dashboard'
import { type FlowTotals, totalFlow } from '../lib/cashFlow'
import { budgetsOn } from '../lib/month'
import type { Period } from '../lib/period'
import { dayBefore } from '../lib/spendingLink'
import type { BudgetSpend } from '../types/budget'
import type { CashFlowStep, MerchantSpendItem, NetWorthPoint, PrincipalPaidSummary, SpendByCategoryItem } from '../types/dashboard'
import type { Scope } from '../types/scope'

// A part that has not arrived yet is undefined; null is a part that could not
// be read.
export type PeriodReport = {
  period: Period
  net_worth: NetWorthPoint[] | null | undefined
  flow: CashFlowStep[] | null | undefined
  categories: SpendByCategoryItem[] | null | undefined
  merchants: MerchantSpendItem[] | null | undefined
  // Net of loan payment rows; null when it failed, undefined until read.
  principal: PrincipalPaidSummary | null | undefined
  // Those of the month the period ends in.
  budgets: BudgetSpend[] | null | undefined
  // The same figures for period.previous.
  before: { flow: FlowTotals; categories: SpendByCategoryItem[] } | null | undefined
}

const TOP_MERCHANTS = 10
const orNull = <T,>(read: Promise<T>) => read.catch(() => null)

async function budgetsOf(scope: Scope, { to }: Period) {
  const last = dayBefore(to)
  const on = budgetsOn(last.slice(0, 7))
  return (await listBudgetSpend(scope, on)).filter((b) => b.is_active && (b.period === 'monthly' || (!on && b.period_start.slice(0, 10) <= last)))
}

async function previously(scope: Scope, { previous }: Period) {
  if (!previous) return null
  const [flow, categories] = await Promise.all([
    getCashFlow(scope, { ...previous, interval: 'quarter' }),
    getSpendByCategory(scope, previous),
  ])
  return { flow: totalFlow(flow), categories }
}

// period null means the days are not known yet. While other days load, the
// last complete report stays and `loading` is true. On the first load each part
// appears as soon as it arrives, with the parts still pending marked undefined.
export function usePeriodReport(scope: Scope, period: Period | null, version: number) {
  const [loaded, setLoaded] = useState<{ key: string; scope: Scope; report: PeriodReport; complete: boolean } | null>(null)
  const loadedRef = useRef<{ key: string; scope: Scope; report: PeriodReport; complete: boolean } | null>(null)
  useEffect(() => { loadedRef.current = loaded }, [loaded])
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const key = period && [scope, period.key, period.from, period.to, version, attempt].join()

  useEffect(() => {
    if (!period || !key) return
    let cancelled = false
    const previous = loadedRef.current?.scope === scope ? loadedRef.current : null
    const report: PeriodReport = {
      period,
      net_worth: undefined,
      flow: undefined,
      categories: undefined,
      merchants: undefined,
      principal: undefined,
      budgets: undefined,
      before: undefined,
    }
    let remaining = 7
    const publish = () => {
      if (cancelled) return
      // The first read fills each card in place. When the days change, hold
      // the complete report already on screen until every new part is here.
      if (previous && remaining > 0) return
      setLoaded({ key, scope, report: { ...report }, complete: remaining === 0 })
    }
    // Each part is null when its read failed, never left pending.
    const settle = <T,>(read: Promise<T | null>, apply: (value: T | null) => void) => {
      void orNull(read).then((value) => {
        if (cancelled) return
        apply(value)
        remaining--
        publish()
      })
    }
    settle(getNetWorth(scope, period), (v) => { report.net_worth = v })
    settle(getCashFlow(scope, period), (v) => { report.flow = v })
    settle(getSpendByCategory(scope, period), (v) => { report.categories = v })
    settle(getTopMerchants(scope, TOP_MERCHANTS, period), (v) => { report.merchants = v })
    settle(getPrincipalPaid(scope, period), (v) => { report.principal = v })
    settle(budgetsOf(scope, period), (v) => { report.budgets = v })
    settle(previously(scope, period), (v) => { report.before = v })
    return () => { cancelled = true }
    // The key says when the days change; period is a new object on every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])

  return {
    report: loaded?.scope === scope ? loaded.report : null,
    loading: loaded?.key !== key,
    complete: loaded?.key === key && loaded.complete,
    retry,
  }
}
