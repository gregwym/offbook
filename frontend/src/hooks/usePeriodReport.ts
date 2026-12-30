// usePeriodReport loads everything on Insights that belongs to the chosen
// days: net worth over time, cash flow, spending, and the days to compare
// with. It arrives as one, so the cards always show the same days.
import { useCallback, useEffect, useState } from 'react'
import { listBudgetSpend } from '../api/budgets'
import { getCashFlow, getNetWorth, getPrincipalPaid, getSpendByCategory, getTopMerchants } from '../api/dashboard'
import { type FlowTotals, totalFlow } from '../lib/cashFlow'
import { budgetsOn } from '../lib/month'
import type { Period } from '../lib/period'
import { dayBefore } from '../lib/spendingLink'
import type { BudgetSpend } from '../types/budget'
import type { CashFlowStep, MerchantSpendItem, NetWorthPoint, PrincipalPaidSummary, SpendByCategoryItem } from '../types/dashboard'
import type { Scope } from '../types/scope'

// Null is a part that could not be read.
export type PeriodReport = {
  period: Period
  net_worth: NetWorthPoint[] | null
  flow: CashFlowStep[] | null
  categories: SpendByCategoryItem[] | null
  merchants: MerchantSpendItem[] | null
  // Net of loan payment rows; null until read or when it failed.
  principal: PrincipalPaidSummary | null
  // Those of the month the period ends in.
  budgets: BudgetSpend[] | null
  // The same figures for period.previous.
  before: { flow: FlowTotals; categories: SpendByCategoryItem[] } | null
}

const TOP_MERCHANTS = 10
const orNull = <T,>(read: Promise<T>) => read.catch(() => null)

async function load(scope: Scope, period: Period): Promise<PeriodReport> {
  const [net_worth, flow, categories, merchants, principal, budgets, before] = await Promise.all([
    orNull(getNetWorth(scope, period)),
    orNull(getCashFlow(scope, period)),
    orNull(getSpendByCategory(scope, period)),
    orNull(getTopMerchants(scope, TOP_MERCHANTS, period)),
    orNull(getPrincipalPaid(scope, period)),
    orNull(budgetsOf(scope, period)),
    orNull(previously(scope, period)),
  ])
  return { period, net_worth, flow, categories, merchants, principal, budgets, before }
}

// These are the budgets the Budgets page shows for that month. A weekly or
// annual one belongs to them only while its own week or year is going on (#577)
// and the chosen days reach into it.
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
// last report stays and `loading` is true.
export function usePeriodReport(scope: Scope, period: Period | null, version: number) {
  const [loaded, setLoaded] = useState<{ key: string; scope: Scope; report: PeriodReport } | null>(null)
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const key = period && [scope, period.key, period.from, period.to, version, attempt].join()

  useEffect(() => {
    if (!period || !key) return
    let cancelled = false
    void load(scope, period).then((report) => {
      if (!cancelled) setLoaded({ key, scope, report })
    })
    return () => { cancelled = true }
    // The key says when the days change; period is a new object on every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])

  return { report: loaded?.scope === scope ? loaded.report : null, loading: loaded?.key !== key, retry }
}
