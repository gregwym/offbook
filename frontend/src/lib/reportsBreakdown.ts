// Spending and Income breakdown calculations shared by the Donut, Rank,
// Trend and Treemap charts. Everything comes from the server summary; this
// module only orders groups, computes positive-group shares, lays out the
// treemap and turns trend buckets into signed, stackable parts.
import type { ReportChart, ReportBarLayout } from './reports'
import type { ReportGroup, ReportOptions, ReportSummary } from '../types/reports'
import { addDecimal, absDecimal } from './decimal'
import { num, share } from './money'
import { reportGroupColor, trendLabel, trendTick } from './reportsCashFlow'

export type BreakdownSide = 'income' | 'spending'

export type BreakdownSelection = {
  key: string
  name: string
  amount: string
  kind: 'whole' | 'group' | 'part' | 'bucket'
  count?: number
  partial?: boolean
  groupKey?: string
  direction?: BreakdownSide
  from?: string
  to?: string
}

export type BreakdownGroupRow = {
  key: string
  groupKey: string
  name: string
  // Signed in its own direction: spending is negative for a net refund.
  amount: string
  magnitude: string
  value: number
  color: string
  count?: number
  partial: boolean
  refund: boolean
  share: string | null
  selection: BreakdownSelection
}

export type BreakdownGroups = {
  side: BreakdownSide
  rows: BreakdownGroupRow[]
  total: string
  totalValue: number
  positiveTotal: string
  negativeTotal: string
  hasNegative: boolean
  partial: boolean
  sharesAllowed: boolean
  whole: BreakdownSelection
}

export const sideComplete = (summary: ReportSummary, side: BreakdownSide): boolean =>
  side === 'income' ? summary.income_complete : summary.spending_complete

// sideMissingEntries lists the original-currency amounts of this side that had
// no exchange rate. A missing rate on income does not hide spending shares.
export const sideMissingEntries = (summary: ReportSummary, side: BreakdownSide) =>
  (summary.missing ?? []).filter((item) => num(item[side]) !== 0)

export const sideHasMissing = (summary: ReportSummary, side: BreakdownSide): boolean =>
  !sideComplete(summary, side) || sideMissingEntries(summary, side).length > 0

const sideTitle = (side: BreakdownSide): string => side === 'income' ? 'Income' : 'Spending'

function groupRow(group: ReportGroup, summary: ReportSummary, side: BreakdownSide, options: ReportOptions | null): BreakdownGroupRow {
  const amount = side === 'income' ? group.income : group.spending
  const value = num(amount)
  const groupComplete = side === 'income' ? group.income_complete : group.spending_complete
  const selectionKey = `group:${side}:${group.key}`
  return {
    key: `${side}:${group.key}`,
    groupKey: group.key,
    name: group.name,
    amount,
    magnitude: absDecimal(amount),
    value,
    color: reportGroupColor(group, summary.group_by, options),
    count: group.count,
    partial: !groupComplete,
    refund: side === 'spending' && value < 0,
    share: null,
    selection: {
      key: selectionKey,
      name: group.name,
      amount,
      kind: 'group',
      count: group.count,
      partial: !groupComplete,
      groupKey: group.key,
      direction: side,
    },
  }
}

function trendGroupTotals(summary: ReportSummary, side: BreakdownSide) {
  const totals = new Map<string, string>()
  for (const bucket of summary.trend) {
    for (const part of bucket.parts) {
      const amount = part[side]
      if (num(amount) === 0) continue
      totals.set(part.key, addDecimal(totals.get(part.key) ?? '0', amount))
    }
  }
  return totals
}

// breakdownGroups orders the side's groups from the largest signed amount to
// the smallest, so net refunds fall to the bottom with their negative amount.
// Shares divide by positive groups only and disappear when a rate is missing.
export function breakdownGroups(summary: ReportSummary, side: BreakdownSide, options: ReportOptions | null): BreakdownGroups {
  const complete = sideComplete(summary, side)
  const missing = sideMissingEntries(summary, side).length > 0
  const sharesAllowed = complete && !missing
  const total = side === 'income' ? summary.income : summary.spending
  let positiveTotal = '0'
  let negativeTotal = '0'
  const rows: BreakdownGroupRow[] = []
  for (const group of summary.groups) {
    const row = groupRow(group, summary, side, options)
    if (row.value === 0) continue
    if (row.value > 0) positiveTotal = addDecimal(positiveTotal, row.amount)
    else negativeTotal = addDecimal(negativeTotal, row.amount)
    rows.push(row)
  }
  // If every group nets to zero, keep the active groups in signed Rank
  // so the tab still offers Trend and its individual periods.
  if (rows.length === 0) {
    const active = trendGroupTotals(summary, side)
    for (const group of summary.groups) {
      if (active.has(group.key)) rows.push(groupRow(group, summary, side, options))
    }
  }
  rows.sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
  if (sharesAllowed && num(positiveTotal) > 0) {
    const positive = num(positiveTotal)
    for (const row of rows) {
      row.share = row.value > 0 ? share(row.value, positive) : null
    }
  }
  const partial = !complete || missing
  const whole: BreakdownSelection = {
    key: `whole:${side}`,
    name: sideTitle(side),
    amount: total,
    kind: 'whole',
    count: summary.count,
    partial,
    direction: side,
  }
  return {
    side,
    rows,
    total,
    totalValue: num(total),
    positiveTotal,
    negativeTotal,
    hasNegative: rows.some((row) => row.value < 0),
    partial,
    sharesAllowed,
    whole,
  }
}

export type AreaFallback = 'missing' | 'nonpositive' | null

// areaFallback explains why Donut and Treemap cannot use area for this side:
// a missing exchange rate hides shares, and zero or negative net spending
// cannot be drawn as positive areas. Both fall back to a signed Rank.
export function areaFallback(summary: ReportSummary, side: BreakdownSide, chart: ReportChart): AreaFallback {
  if (chart !== 'donut' && chart !== 'treemap') return null
  if (sideHasMissing(summary, side)) return 'missing'
  const total = num(side === 'income' ? summary.income : summary.spending)
  return total <= 0 ? 'nonpositive' : null
}

export type DonutSlice = {
  row: BreakdownGroupRow
  fraction: number
  offset: number
}

export type DonutModel = {
  slices: DonutSlice[]
  positiveTotal: string
  centerLabel: string
  centerAmount: string
  hasNegative: boolean
}

// donutModel draws only positive groups. A net refund is never given a
// negative slice; it stays in the ranking beside the ring instead.
export function donutModel(groups: BreakdownGroups, sideLabel: string): DonutModel {
  const total = num(groups.positiveTotal)
  const slices: DonutSlice[] = []
  let offset = 0
  for (const row of groups.rows) {
    if (row.value <= 0 || !(total > 0)) continue
    const fraction = row.value / total
    slices.push({ row, fraction, offset })
    offset += fraction
  }
  return {
    slices,
    positiveTotal: groups.positiveTotal,
    centerLabel: groups.hasNegative ? 'Positive groups' : sideLabel,
    centerAmount: groups.positiveTotal,
    hasNegative: groups.hasNegative,
  }
}

export type TreemapTile = {
  row: BreakdownGroupRow
  x: number
  y: number
  w: number
  h: number
  showLabel: boolean
}

// treemapLayout slices the positive groups into rectangles filling the
// 100% × 100% box. Net refund groups are not given area and stay in the
// ranking below.
export function treemapLayout(rows: BreakdownGroupRow[], narrow: boolean): TreemapTile[] {
  const tiles: TreemapTile[] = []
  const positive = rows.filter((row) => row.value > 0)
  if (positive.length === 0) return tiles
  const split = (list: BreakdownGroupRow[], x: number, y: number, w: number, h: number) => {
    if (list.length === 1) {
      const row = list[0]
      tiles.push({ row, x, y, w, h, showLabel: w * (narrow ? 3 : 6) > 55 && h > 13 })
      return
    }
    const total = list.reduce((sum, row) => sum + row.value, 0)
    if (!(total > 0)) return
    let i = 1
    let first = list[0].value
    while (i < list.length - 1 && Math.abs(first + list[i].value - total / 2) < Math.abs(first - total / 2)) {
      first += list[i].value
      i++
    }
    const f = first / total
    if (!(f > 0 && f < 1)) return
    if (w * (narrow ? 1 : 2) > h) {
      split(list.slice(0, i), x, y, w * f, h)
      split(list.slice(i), x + w * f, y, w * (1 - f), h)
    } else {
      split(list.slice(0, i), x, y, w, h * f)
      split(list.slice(i), x, y + h * f, w, h * (1 - f))
    }
  }
  split(positive, 0, 0, 100, 100)
  return tiles
}

export type BreakdownTrendPart = {
  key: string
  groupKey: string
  name: string
  color: string
  amount: string
  plot: number
  offset: number
  partial: boolean
  selection: BreakdownSelection
}

export type BreakdownTrendBucket = {
  key: string
  from: string
  to: string
  label: string
  tick: string
  amount: string
  partial: boolean
  hasData: boolean
  selection: BreakdownSelection
  parts: BreakdownTrendPart[]
}

export type BreakdownTrend = {
  side: BreakdownSide
  groups: BreakdownGroupRow[]
  buckets: BreakdownTrendBucket[]
  layout: ReportBarLayout
  stacked: boolean
  compact: boolean
  partial: boolean
}

// breakdownTrend turns each returned bucket into parts. Its groups come from
// the amounts actually present in each period, so a category whose purchases
// and refunds cancel over the whole range still appears in the periods where
// it moved. Stacked (or too-dense Grouped) parts stack positives up and
// refunds down from zero; Grouped bars otherwise stand side by side at zero.
export function breakdownTrend(
  summary: ReportSummary,
  side: BreakdownSide,
  options: ReportOptions | null,
  layout: ReportBarLayout,
  wide: boolean,
): BreakdownTrend {
  const groups = breakdownGroups(summary, side, options)
  const rawBuckets = summary.trend ?? []
  const groupTotals = trendGroupTotals(summary, side)
  const ranked = new Map(groups.rows.map((row) => [row.groupKey, row]))
  const fromSummary = new Map(summary.groups.map((group) => [group.key, group]))
  const complete = sideComplete(summary, side)
  const rows: BreakdownGroupRow[] = []
  for (const key of groupTotals.keys()) {
    const existing = ranked.get(key)
    if (existing) {
      rows.push(existing)
      continue
    }
    const group: ReportGroup = fromSummary.get(key) ?? {
      key, name: key, income: '0', spending: '0', income_complete: complete, spending_complete: complete,
    }
    rows.push(groupRow(group, summary, side, options))
  }
  rows.sort((a, b) => num(groupTotals.get(b.groupKey) ?? '0') - num(groupTotals.get(a.groupKey) ?? '0') || a.name.localeCompare(b.name))
  const compact = layout === 'grouped' && rawBuckets.length * Math.max(1, rows.length) > (wide ? 165 : 63)
  const stacked = layout === 'stacked' || compact
  const buckets = rawBuckets.map((bucket): BreakdownTrendBucket => {
    const label = trendLabel(bucket.from, bucket.to, summary.every)
    const tick = trendTick(bucket.from, summary.every, summary.from, summary.to)
    const bucketAmount = side === 'income' ? bucket.income : bucket.spending
    const bucketComplete = side === 'income' ? bucket.income_complete : bucket.spending_complete
    const partByKey = new Map(bucket.parts.map((part) => [part.key, part]))
    const collected: { row: BreakdownGroupRow; amount: string; value: number; partial: boolean }[] = []
    for (const row of rows) {
      const part = partByKey.get(row.groupKey)
      if (!part) continue
      const amount = side === 'income' ? part.income : part.spending
      const value = num(amount)
      if (value === 0) continue
      const partComplete = side === 'income' ? part.income_complete : part.spending_complete
      collected.push({ row, amount, value, partial: !partComplete })
    }
    let plus = 0
    let minus = 0
    const parts: BreakdownTrendPart[] = collected.map((item) => {
      const offset = stacked ? (item.value >= 0 ? plus : minus) : 0
      if (stacked) {
        if (item.value >= 0) plus += item.value
        else minus += item.value
      }
      const key = `part:${side}:${item.row.groupKey}:${bucket.from}`
      return {
        key,
        groupKey: item.row.groupKey,
        name: item.row.name,
        color: item.row.color,
        amount: item.amount,
        plot: item.value,
        offset,
        partial: item.partial,
        selection: {
          key,
          name: `${item.row.name} · ${label}`,
          amount: item.amount,
          kind: 'part',
          partial: item.partial,
          groupKey: item.row.groupKey,
          direction: side,
          from: bucket.from,
          to: bucket.to,
        },
      }
    })
    const bucketKey = `bucket:${side}:${bucket.from}`
    return {
      key: bucketKey,
      from: bucket.from,
      to: bucket.to,
      label,
      tick,
      amount: bucketAmount,
      partial: !bucketComplete,
      hasData: parts.length > 0 || num(bucketAmount) !== 0,
      selection: {
        key: bucketKey,
        name: label,
        amount: bucketAmount,
        kind: 'bucket',
        partial: !bucketComplete,
        direction: side,
        from: bucket.from,
        to: bucket.to,
      },
      parts,
    }
  })
  return {
    side,
    groups: rows,
    buckets,
    layout,
    stacked,
    compact,
    partial: groups.partial,
  }
}
