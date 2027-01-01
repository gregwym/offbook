import type { CashFlowStep, OtherOutflow, SpendByCategoryItem } from '../types/dashboard'
import { addDecimal, subDecimal } from './decimal'
import { num } from './money'
import { type Interval, stepLabel, stepTick } from './period'

// The chart colour of each other outflow, in the order they are listed.
const OUTFLOW_COLORS: Record<string, string> = {
  fixed_assets: 'var(--color-series-4)',
  debt: 'var(--color-series-3)',
}

export const outflowColor = (key: string): string => OUTFLOW_COLORS[key] ?? 'var(--color-series-6)'

// sumOutflows adds up the other outflows of several steps, kind by kind.
export function sumOutflows(steps: { other_outflows?: OtherOutflow[] }[]): OtherOutflow[] {
  const sums = new Map<string, OtherOutflow>()
  for (const item of steps.flatMap((step) => step.other_outflows ?? [])) {
    const sum = sums.get(item.key)
    sums.set(item.key, sum ? { ...sum, amount: addDecimal(sum.amount, item.amount), complete: sum.complete && item.complete } : item)
  }
  const order = Object.keys(OUTFLOW_COLORS)
  return [...sums.values()].sort((a, b) => order.indexOf(a.key) - order.indexOf(b.key))
}

export type FlowTotals = { inflow: string; outflow: string; other_outflows?: OtherOutflow[]; net: string; complete: boolean }

// One day, week, month or quarter of money in and out.
export type FlowPeriod = FlowTotals & { key: string; to: string; tick: string; label: string }

// flowPeriods leaves out the steps before `start`, the first day with income or
// spending (#692): they are from before the user had any data, not zero.
export function flowPeriods(steps: CashFlowStep[], interval: Interval, start: string | null): FlowPeriod[] {
  return steps
    .filter((s) => start != null && s.to > start)
    .map(({ from, to, ...flow }) => ({ ...flow, key: from, to, tick: stepTick(from, interval), label: stepLabel({ from, to }) }))
}

export const totalFlow = (steps: FlowTotals[]): FlowTotals => ({
  ...steps.reduce((sum, s) => ({
    inflow: addDecimal(sum.inflow, s.inflow),
    outflow: addDecimal(sum.outflow, s.outflow),
    net: addDecimal(sum.net, s.net),
    complete: sum.complete && s.complete,
  }), { inflow: '0', outflow: '0', net: '0', complete: true }),
  other_outflows: sumOutflows(steps),
})

// CategoryChange is a category's spending against the period before. change is
// null when either side leaves out transactions.
export type CategoryChange = SpendByCategoryItem & { before: string; change: string | null }

// categoryChanges lists every category of either period, the largest move first.
export function categoryChanges(now: SpendByCategoryItem[], before: SpendByCategoryItem[]): CategoryChange[] {
  const earlier = new Map(before.map((c) => [c.category_id, c]))
  const gone = before.filter((c) => !now.some((n) => n.category_id === c.category_id))
  return [...now, ...gone.map((c) => ({ ...c, amount: '0', complete: true }))]
    .map((c) => {
      const was = earlier.get(c.category_id)
      const fair = c.complete && was?.complete !== false
      return { ...c, before: was?.amount ?? '0', change: fair ? subDecimal(c.amount, was?.amount ?? '0') : null }
    })
    .sort((a, b) => Math.abs(num(b.change ?? '0')) - Math.abs(num(a.change ?? '0')))
}
