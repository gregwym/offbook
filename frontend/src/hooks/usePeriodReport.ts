// usePeriodReport reads everything on Insights that belongs to the chosen
// days: net worth over time, cash flow, spending, and the days to compare
// with. Each part shows as soon as it is there, so one slow chart or figure
// never holds the rest of the days back.
import { useState } from 'react'
import { listBudgetSpend } from '../api/budgets'
import { getCashFlow, getNetWorth, getSpendByCategory, getTopMerchants } from '../api/dashboard'
import { type FlowTotals, totalFlow } from '../lib/cashFlow'
import { budgetsOn } from '../lib/month'
import type { Period } from '../lib/period'
import { type Answer, outdated } from '../lib/readCache'
import { dayBefore } from '../lib/spendingLink'
import type { BudgetSpend } from '../types/budget'
import type { CashFlowStep, MerchantSpendItem, NetWorthPoint, SpendByCategoryItem } from '../types/dashboard'
import type { Scope } from '../types/scope'
import { useAnswer } from './useAnswer'

// A part that has not arrived yet is undefined; null is a part that could not
// be read.
export type PeriodReport = {
  period: Period
  net_worth: NetWorthPoint[] | null | undefined
  flow: CashFlowStep[] | null | undefined
  categories: SpendByCategoryItem[] | null | undefined
  merchants: MerchantSpendItem[] | null | undefined
  // Those of the month the period ends in.
  budgets: BudgetSpend[] | null | undefined
  // The same figures for period.previous.
  before: { flow: FlowTotals; categories: SpendByCategoryItem[] } | null | undefined
}

const TOP_MERCHANTS = 10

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

const partOf = <T,>({ data, error }: Answer<T>) => data ?? (error != null ? null : data)

// period null means the days are not known yet. While other days load, the
// last complete report stays and `loading` is true. Without one each part
// appears as soon as it arrives, with the parts still pending undefined.
export function usePeriodReport(scope: Scope, period: Period | null) {
  const key = (part: string) => period && `${scope}/insights/${part}/${[period.key, period.from, period.to].join()}`
  // useAnswer reads only with a key, so only once there are days.
  const netWorth = useAnswer(key('net-worth'), () => getNetWorth(scope, period!))
  const flow = useAnswer(key('cash-flow'), () => getCashFlow(scope, period!))
  const categories = useAnswer(key('categories'), () => getSpendByCategory(scope, period!))
  const merchants = useAnswer(key('merchants'), () => getTopMerchants(scope, TOP_MERCHANTS, period!))
  const budgets = useAnswer(key('budgets'), () => budgetsOf(scope, period!))
  const before = useAnswer(key('before'), () => previously(scope, period!))

  const answers = [netWorth, flow, categories, merchants, budgets, before]
  const now: PeriodReport | null = period && {
    period,
    net_worth: partOf(netWorth),
    flow: partOf(flow),
    categories: partOf(categories),
    merchants: partOf(merchants),
    budgets: partOf(budgets),
    before: partOf(before),
  }
  const complete = now != null && Object.values(now).every((part) => part !== undefined)
  const [held, setHeld] = useState<{ scope: Scope; report: PeriodReport } | null>(null)
  if (complete && (held?.scope !== scope || !sameReport(held.report, now))) setHeld({ scope, report: now })
  const earlier = held?.scope === scope ? held.report : null

  return {
    report: complete ? now : earlier ?? now,
    // The days on screen are not yet the ones asked for, or a change is not in
    // the figures yet.
    loading: (!complete && earlier != null) || answers.some(outdated),
    complete,
    answers,
    reload: () => { for (const answer of answers) answer.reload() },
  }
}

// The period is a new object on every render; the answers are not.
function sameReport({ period: a, ...before }: PeriodReport, { period: b, ...now }: PeriodReport) {
  return a.key === b.key && a.from === b.from && a.to === b.to &&
    (Object.keys(now) as (keyof typeof now)[]).every((part) => before[part] === now[part])
}
