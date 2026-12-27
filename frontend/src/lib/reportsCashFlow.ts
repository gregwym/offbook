// Cash Flow calculations shared by the Reports Cash Flow card: totals,
// Savings rate, the Sankey's income/refund/spending/net nodes and the Trend
// buckets. All input comes from the server summary; nothing is recomputed
// from raw transactions here.
import type { ReportDirection, ReportGroup, ReportGroupBy, ReportOptions, ReportSummary } from '../types/reports'
import { absDecimal } from './decimal'
import { num, percentText } from './money'
import { rangeLabel } from './month'
import { stepLabel, stepTick } from './period'

// Category colours come first from the server; other groupings and missing
// colours use the chart series tokens, stable for the same visible value list.
export const REPORT_SERIES = [1, 2, 3, 4, 5, 6].map((n) => `var(--color-series-${n})`)

export function reportGroupColor(group: ReportGroup, groupBy: ReportGroupBy, options: ReportOptions | null): string {
  if (group.color) return group.color
  if (groupBy === 'merchant') {
    const names = [...(options?.merchants ?? [])].sort((a, b) => a.localeCompare(b))
    const at = names.indexOf(group.name)
    if (at >= 0) return REPORT_SERIES[at % REPORT_SERIES.length]
  } else if (groupBy === 'account') {
    const names = (options?.accounts ?? []).map((account) => account.name).sort((a, b) => a.localeCompare(b))
    const at = names.indexOf(group.name)
    if (at >= 0) return REPORT_SERIES[at % REPORT_SERIES.length]
  } else {
    const categories = [...(options?.categories ?? [])].sort((a, b) => a.name.localeCompare(b.name))
    const at = categories.findIndex((category) => category.key === group.key || category.name === group.name)
    if (at >= 0) return categories[at].color || REPORT_SERIES[at % REPORT_SERIES.length]
  }
  let hash = 0
  for (const ch of group.key) hash = (hash * 31 + ch.charCodeAt(0)) >>> 0
  return REPORT_SERIES[hash % REPORT_SERIES.length]
}

export type ReportSide = 'income' | 'spending'

export type CashFlowSelection = {
  key: string
  name: string
  amount: string
  showPlus?: boolean
  kind: 'whole' | 'group' | 'refund' | 'net' | 'bucket' | 'part'
  count?: number
  partial?: boolean
  series?: ReportSide
  direction?: ReportDirection
  groupKey?: string
  from?: string
  to?: string
}

export type CashFlowGroupRow = {
  key: string
  groupKey: string
  name: string
  // Signed in its own direction: spending is negative for a net refund.
  amount: string
  magnitude: string
  value: number
  color: string
  partial: boolean
  refund: boolean
  selection: CashFlowSelection
}

// cashFlowSideGroups lists one side's groups, largest signed amount first.
// A net refund group stays on the Spending side with its negative amount.
// The summary's group count spans both directions, so no single-direction
// group or refund selection carries it; only the whole net keeps its count.
export function cashFlowSideGroups(summary: ReportSummary, side: ReportSide, options: ReportOptions | null): CashFlowGroupRow[] {
  const rows: CashFlowGroupRow[] = []
  for (const group of summary.groups) {
    const amount = side === 'income' ? group.income : group.spending
    if (num(amount) === 0) continue
    const complete = side === 'income' ? group.income_complete : group.spending_complete
    const key = `${side}:${group.key}`
    const partial = !complete
    rows.push({
      key,
      groupKey: group.key,
      name: group.name,
      amount,
      magnitude: absDecimal(amount),
      value: num(amount),
      color: reportGroupColor(group, summary.group_by, options),
      partial,
      refund: side === 'spending' && num(amount) < 0,
      selection: {
        key, name: group.name, amount, kind: 'group', partial,
        direction: side, groupKey: group.key,
      },
    })
  }
  rows.sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
  return rows
}

export type SankeyNode = {
  key: string
  name: string
  // Positive magnitude shown in the diagram and used for its width.
  amount: string
  value: number
  color: string
  selection: CashFlowSelection
}

export type CashFlowSankey = {
  left: SankeyNode[]
  right: SankeyNode[]
  total: number
  empty: boolean
}

export const reportPartial = (report: ReportSummary): boolean =>
  !report.complete || (report.missing?.length ?? 0) > 0

// cashFlowSankey turns the summary groups into the two sides of the flow:
// income and refunds on the left, spending on the right, plus Net left when
// there is a surplus or Shortfall when spending was higher. A shortfall is
// never added to income. Both sides always carry the same total.
export function cashFlowSankey(summary: ReportSummary, options: ReportOptions | null): CashFlowSankey {
  const income = cashFlowSideGroups(summary, 'income', options).filter((row) => row.value > 0)
  const spending = cashFlowSideGroups(summary, 'spending', options)
  const refunds = spending.filter((row) => row.value < 0)
  const purchases = spending.filter((row) => row.value > 0)
  const partial = reportPartial(summary)

  const left: SankeyNode[] = [
    ...income.map((row) => ({
      key: row.key,
      name: row.name,
      amount: row.amount,
      value: row.value,
      color: row.color,
      selection: row.selection,
    })),
    ...refunds.map((row) => {
      const key = `refund:${row.groupKey}`
      const name = `${row.name} refunds`
      return {
        key,
        name,
        amount: row.magnitude,
        value: -row.value,
        color: row.color,
        selection: {
          // The node width and label use the magnitude, while the selection
          // and its drill-down use the signed spending amount (a net refund
          // is negative) so the selection bar and detail total agree.
          key, name, amount: row.amount, kind: 'refund' as const, partial: row.partial,
          direction: 'spending' as const, groupKey: row.groupKey,
        },
      }
    }),
  ]
  const right: SankeyNode[] = purchases.map((row) => ({
    key: row.key,
    name: row.name,
    amount: row.amount,
    value: row.value,
    color: row.color,
    selection: row.selection,
  }))

  const net = num(summary.net)
  if (net > 0) {
    right.push({
      key: 'net-left',
      name: 'Net left',
      amount: summary.net,
      value: net,
      color: 'var(--color-gain)',
      selection: {
        key: 'net-left', name: 'Net left', amount: summary.net, showPlus: true,
        kind: 'net', count: summary.count, partial, direction: 'net',
      },
    })
  } else if (net < 0) {
    left.push({
      key: 'shortfall',
      name: 'Shortfall',
      amount: absDecimal(summary.net),
      value: -net,
      color: 'var(--color-loss)',
      selection: {
        key: 'shortfall', name: 'Shortfall', amount: summary.net, showPlus: true,
        kind: 'net', count: summary.count, partial, direction: 'net',
      },
    })
  }
  const total = left.reduce((sum, node) => sum + node.value, 0)
  return { left, right, total, empty: total <= 0 || right.length === 0 }
}

export type TrendPartView = {
  key: string
  series: ReportSide
  name: string
  color: string
  // The signed amount of this part, as stored in the summary.
  amount: string
  // What the bar draws: positive rises from zero, negative falls from zero.
  plot: number
  // Where a stacked part starts, relative to zero.
  offset: number
  partial: boolean
  selection: CashFlowSelection
}

export type TrendBucketView = {
  key: string
  from: string
  to: string
  label: string
  tick: string
  net: string
  partial: boolean
  hasData: boolean
  selection: CashFlowSelection
  parts: TrendPartView[]
}

export type CashFlowTrend = {
  dense: boolean
  buckets: TrendBucketView[]
  partial: boolean
}

const monthName = (date: string) =>
  new Date(`${date}T00:00:00Z`).toLocaleString('en-US', { month: 'short', timeZone: 'UTC' })

const daysBetween = (from: string, to: string) =>
  Math.round((Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / 86_400_000) + 1

// trendTick is the short label under a bar. A year or less of months keeps
// the month name alone; longer ranges add the two-digit year.
export function trendTick(from: string, every: ReportSummary['every'], rangeFrom: string, rangeTo: string): string {
  if (every === 'total') return 'Total'
  if (every === 'quarter') return stepTick(from, 'quarter')
  if (every === 'month') {
    const month = monthName(from)
    return daysBetween(rangeFrom, rangeTo) > 366 ? `${month} ’${from.slice(2, 4)}` : month
  }
  return stepTick(from, every)
}

// Trend buckets use the backend's [from, to) days, so stepLabel can name a
// whole month, quarter or day and falls back to the inclusive range.
export const trendLabel = (from: string, to: string, every: ReportSummary['every']): string =>
  every === 'total' ? rangeLabel(from, to) : stepLabel({ from, to })

// cashFlowTrend builds one bar per returned trend bucket. Up to 16 buckets
// income and spending stand side by side; more buckets stack income above
// zero and spending below it so every bucket stays visible on a phone.
export function cashFlowTrend(summary: ReportSummary): CashFlowTrend {
  const raw = summary.trend ?? []
  const dense = raw.length > 16
  const buckets = raw.map((bucket): TrendBucketView => {
    const label = trendLabel(bucket.from, bucket.to, summary.every)
    const tick = trendTick(bucket.from, summary.every, summary.from, summary.to)
    const partial = !bucket.income_complete || !bucket.spending_complete
    const hasData = num(bucket.income) !== 0 || num(bucket.spending) !== 0
    const parts: TrendPartView[] = []
    let plus = 0
    let minus = 0
    const addPart = (series: ReportSide, amount: string, complete: boolean, color: string, name: string) => {
      const rawValue = num(amount)
      const plot = dense && series === 'spending' ? -rawValue : rawValue
      const offset = dense ? (plot >= 0 ? plus : minus) : 0
      if (dense) {
        if (plot >= 0) plus += plot
        else minus += plot
      }
      const key = `part:${series}:${bucket.from}`
      parts.push({
        key,
        series,
        name,
        color,
        amount,
        plot,
        offset,
        partial: !complete,
        selection: {
          key, name: `${name} · ${label}`, amount, kind: 'part', partial: !complete, series,
          direction: series, from: bucket.from, to: bucket.to,
        },
      })
    }
    addPart('income', bucket.income, bucket.income_complete, 'var(--color-income)', 'Income')
    addPart('spending', bucket.spending, bucket.spending_complete, 'var(--color-chart)', 'Spending')
    return {
      key: bucket.from,
      from: bucket.from,
      to: bucket.to,
      label,
      tick,
      net: bucket.net,
      partial,
      hasData,
      selection: {
        key: `bucket:${bucket.from}`, name: label, amount: bucket.net, showPlus: true, kind: 'bucket', partial,
        direction: 'net', from: bucket.from, to: bucket.to,
      },
      parts,
    }
  })
  return { dense, buckets, partial: reportPartial(summary) }
}

export type CashFlowStats = {
  income: string
  spending: string
  net: string
  incomeLabel: string
  spendingLabel: string
  netLabel: string
  savingsRate: string | null
}

// savingsRate is only for a complete, unfiltered Personal book with positive
// income. A shortfall is a negative rate, not extra income.
export function savingsRate(report: ReportSummary, personal: boolean, hasFilters: boolean): string | null {
  if (!personal || hasFilters || !report.complete || report.missing?.length) return null
  if (num(report.income) <= 0) return null
  return percentText(num(report.net) / num(report.income), 1)
}

export function cashFlowStats(report: ReportSummary, personal: boolean, hasFilters: boolean): CashFlowStats {
  const missing = report.missing ?? []
  const partial = reportPartial(report)
  return {
    income: report.income,
    spending: report.spending,
    net: report.net,
    incomeLabel: missing.some((item) => num(item.income) !== 0) ? 'Income *' : 'Income',
    spendingLabel: missing.some((item) => num(item.spending) !== 0) ? 'Spending *' : 'Spending',
    netLabel: personal ? (partial ? 'Partial net' : hasFilters ? 'Filtered net' : 'Net') : 'Shared net',
    savingsRate: savingsRate(report, personal, hasFilters),
  }
}
