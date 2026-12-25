import type { CashFlowMonth } from '../types/dashboard'
import { addDecimal } from './decimal'
import { monthLabel, monthTicks } from './month'
import { num } from './money'

// One month, or one quarter, of income and spending.
export type FlowPeriod = { key: string; tick: string; label: string; inflow: string; outflow: string; net: string; complete: boolean }

// activeMonths starts at the first month with income or spending (#692):
// earlier months are before the user had any data, not months of zero.
export function activeMonths(months: CashFlowMonth[]): CashFlowMonth[] {
  const first = months.findIndex((m) => m.complete === false || num(m.inflow) !== 0 || num(m.outflow) !== 0)
  return first < 0 ? [] : months.slice(first)
}

export function byMonth(months: CashFlowMonth[]): FlowPeriod[] {
  const ticks = monthTicks(months.map((m) => m.month))
  return months.map((m, i) => ({ ...m, key: m.month.slice(0, 7), tick: ticks[i].month, label: monthLabel(m.month.slice(0, 7)), complete: m.complete !== false }))
}

// byQuarter adds up whole calendar quarters; the first and last can hold fewer months.
export function byQuarter(months: CashFlowMonth[]): FlowPeriod[] {
  const out: FlowPeriod[] = []
  for (const m of months) {
    const [year, month] = m.month.split('-').map(Number)
    const quarter = `Q${Math.ceil(month / 3)}`
    const key = `${year}-${quarter}`
    const last = out.at(-1)
    if (last?.key !== key) {
      out.push({ key, tick: `${quarter} ’${String(year).slice(2)}`, label: `${quarter} ${year}`, inflow: m.inflow, outflow: m.outflow, net: m.net, complete: m.complete !== false })
      continue
    }
    last.inflow = addDecimal(last.inflow, m.inflow)
    last.outflow = addDecimal(last.outflow, m.outflow)
    last.net = addDecimal(last.net, m.net)
    last.complete &&= m.complete !== false
  }
  return out
}
