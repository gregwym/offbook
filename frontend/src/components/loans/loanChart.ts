import { num } from '../../lib/money'
import type { LoanExtraSummary, LoanView } from '../../types/loan'

export type BalanceChartRow = {
  t: number
  date: string
  actual?: number
  future?: number
  extra?: number
}

function timeOf(date: string): number {
  const [y, m, d] = date.slice(0, 10).split('-').map(Number)
  return Date.UTC(y, m - 1, d)
}

// buildBalanceChartRows joins the past ledger balances, today's balance and
// the projected monthly balances on one time axis. The extra projection adds
// its own line on the same axis.
export function buildBalanceChartRows(view: LoanView, extra: LoanExtraSummary | null) {
  const byDate = new Map<string, BalanceChartRow>()
  const ensure = (date: string) => {
    const key = date.slice(0, 10)
    let row = byDate.get(key)
    if (!row) {
      row = { t: timeOf(key), date: key }
      byDate.set(key, row)
    }
    return row
  }
  for (const point of view.balance_history) {
    ensure(point.date).actual = num(point.principal)
  }
  const anchor = ensure(view.as_of)
  anchor.actual = num(view.principal)
  const baseSchedule = view.projection.schedule ?? []
  if (baseSchedule.length > 0) {
    anchor.future = num(view.principal)
    for (const row of baseSchedule) ensure(row.date).future = num(row.balance)
  }
  const extraSchedule = extra?.projection.schedule ?? []
  if (extra && extraSchedule.length > 0) {
    anchor.extra = num(view.principal)
    for (const row of extraSchedule) ensure(row.date).extra = num(row.balance)
  }
  const rows = [...byDate.values()].sort((a, b) => a.t - b.t)
  const minT = rows[0]?.t ?? 0
  const maxT = rows[rows.length - 1]?.t ?? 0
  const span = Math.max(maxT - minT, 1)
  const positions = rows.map((row) => (row.t - minT) / span)
  const top = Math.max(...rows.flatMap((row) => [row.actual, row.future, row.extra].filter((v): v is number => v != null)), 0)
  return { rows, minT, maxT, positions, top }
}
