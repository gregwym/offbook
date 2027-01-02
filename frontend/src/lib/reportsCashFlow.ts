// Cash Flow calculations shared by the Reports Cash Flow card: totals,
// Savings rate, the Sankey's income/refund/spending/net nodes and the Trend
// buckets. All input comes from the server summary; nothing is recomputed
// from raw transactions here.
import type { ReportDirection, ReportGroup, ReportGroupBy, ReportOptions, ReportSummary } from '../types/reports'
import { groupReportCategories, reportGroupTarget, targetCategoryIDs, type ReportCategoryGroup, type SpendTarget } from './categoryGroups'
import { categoryDisplayColor } from './categoryColor'
import { type CategoryCatalog } from './categoryTree'
import { outflowColor, sumOutflows } from './cashFlow'
import { absDecimal, subDecimal } from './decimal'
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
  kind: 'whole' | 'group' | 'refund' | 'net' | 'outflow' | 'bucket' | 'part'
  count?: number
  partial?: boolean
  // What a part of one period is part of, by name.
  series?: string
  direction?: ReportDirection
  groupKey?: string
  // Merged parent category union and its components' parent link.
  categoryIDs?: number[]
  parentKey?: string
  // The choice a child goes back to when its expanded parent closes.
  parentSelectionKey?: string
  from?: string
  to?: string
}

export type CashFlowGroupRow = {
  key: string
  groupKey: string
  identity?: string
  name: string
  // Signed in its own direction: spending is negative for a net refund and income
  // for a net correction.
  amount: string
  magnitude: string
  value: number
  color: string
  partial: boolean
  negative: boolean
  selection: CashFlowSelection
  depth?: 0 | 1
  expandable?: boolean
  expanded?: boolean
  parentKey?: string
}

const EMPTY_CATALOG: CategoryCatalog = new Map()
const EMPTY_EXPANDED: ReadonlySet<string> = new Set()

function sideColor(row: ReportGroup, options: ReportOptions | null, catalog: CategoryCatalog): string {
  if (catalog.size === 0) return reportGroupColor(row, 'category', options)
  const raw = row.key.startsWith('category:') ? row.key.slice('category:'.length) : ''
  const id = Number(raw)
  const known = Number.isInteger(id) && id > 0 && String(id) === raw ? id : null
  const entry = known != null ? catalog.get(known) : undefined
  return categoryDisplayColor(entry ?? (known != null ? { id: known, color: row.color ?? null } : null), row.color)
    ?? reportGroupColor(row, 'category', options)
}

function groupSideColor(group: ReportCategoryGroup, options: ReportOptions | null, catalog: CategoryCatalog): string {
  if (group.direct) return sideColor(group.direct, options, catalog)
  if (group.categoryID != null) {
    const color = categoryDisplayColor(catalog.get(group.categoryID) ?? { id: group.categoryID, color: group.color ?? null }, group.color)
    if (color) return color
  }
  return categoryDisplayColor(null, group.color) ?? reportGroupColor(
    { key: group.key, name: group.name, color: group.color, income: group.income, spending: group.spending, income_complete: true, spending_complete: true },
    'category', options,
  )
}

function activePartKeys(summary: ReportSummary, side: ReportSide): Set<string> {
  const keys = new Set<string>()
  for (const bucket of summary.trend ?? []) {
    for (const part of bucket.parts) {
      if (num(part[side]) !== 0) keys.add(part.key)
    }
  }
  return keys
}

function sideRowFromGroup(
  group: ReportCategoryGroup,
  side: ReportSide,
  merged: boolean,
  target: SpendTarget,
  color: string,
  active: boolean,
  expanded: boolean,
): CashFlowGroupRow | null {
  const amount = side === 'income' ? group.income : group.spending
  const value = num(amount)
  if (!active) return null
  if (!merged && value === 0) return null
  const complete = side === 'income' ? group.incomeComplete : group.spendingComplete
  const key = `${side}:${group.key}`
  const selection: CashFlowSelection = merged
    ? {
        key, name: group.name, amount, kind: 'group', partial: !complete,
        direction: side, categoryIDs: targetCategoryIDs(target),
      }
    : {
        key, name: group.name, amount, kind: 'group', partial: !complete,
        direction: side, groupKey: group.key,
      }
  return {
    key,
    groupKey: group.key,
    identity: group.key,
    name: group.name,
    amount,
    magnitude: absDecimal(amount),
    value,
    color,
    partial: !complete,
    negative: value < 0,
    selection,
    depth: 0,
    expandable: merged,
    expanded: merged && expanded,
  }
}

function sideComponents(
  group: ReportCategoryGroup,
  side: ReportSide,
  options: ReportOptions | null,
  catalog: CategoryCatalog,
  groupColor: string,
  activeKeys: ReadonlySet<string>,
): CashFlowGroupRow[] {
  const parent = { key: group.key, target: reportGroupTarget(group) }
  const rows: CashFlowGroupRow[] = []
  const members = [
    ...group.children.map((row) => ({ row, name: row.name, identity: row.key, color: sideColor(row, options, catalog) })),
    ...(group.direct ? [{ row: group.direct, name: `Directly in ${group.name}`, identity: `direct:${group.key}`, color: groupColor }] : []),
  ]
  for (const member of members) {
    const amount = side === 'income' ? member.row.income : member.row.spending
    const value = num(amount)
    if (value === 0 && !activeKeys.has(member.row.key)) continue
    const complete = side === 'income' ? member.row.income_complete : member.row.spending_complete
    const key = `${side}:${member.identity}`
    const selection: CashFlowSelection = {
      key, name: member.name, amount, kind: 'group', partial: !complete,
      direction: side, groupKey: member.row.key, parentKey: parent.key,
    }
    rows.push({
      key,
      groupKey: member.row.key,
      identity: member.identity,
      name: member.name,
      amount,
      magnitude: absDecimal(amount),
      value,
      color: member.color,
      partial: !complete,
      negative: value < 0,
      selection,
      depth: 1,
      parentKey: parent.key,
    })
  }
  return rows.sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
}

// cashFlowSideGroups lists one side's groups, largest signed amount first.
// A net refund group stays on the Spending side with its negative amount.
// The summary's group count spans both directions, so no single-direction
// group or refund selection carries it; only the whole net keeps its count.
// Category grouping collapses processors under their parent and expands a
// group into its children/direct postings when open.
export function cashFlowSideGroups(
  summary: ReportSummary,
  side: ReportSide,
  options: ReportOptions | null,
  catalog: CategoryCatalog = EMPTY_CATALOG,
  expanded: ReadonlySet<string> = EMPTY_EXPANDED,
): CashFlowGroupRow[] {
  if (summary.group_by !== 'category') return flatCashFlowSideGroups(summary, side, options)
  const activeKeys = activePartKeys(summary, side)
  const groups = groupReportCategories(summary, catalog, side)
  type Model = { group: ReportCategoryGroup; merged: boolean; target: SpendTarget; color: string; value: number; active: boolean; rows: CashFlowGroupRow[] }
  const models: Model[] = groups.map((group) => {
    const merged = group.children.length > 0
    const target = reportGroupTarget(group)
    const color = groupSideColor(group, options, catalog)
    const value = num(side === 'income' ? group.income : group.spending)
    const leafActive = (group.direct != null && (num(side === 'income' ? group.direct.income : group.direct.spending) !== 0 || activeKeys.has(group.direct.key)))
      || group.children.some((row) => num(side === 'income' ? row.income : row.spending) !== 0 || activeKeys.has(row.key))
    const active = merged ? (value !== 0 || leafActive) : value !== 0
    return { group, merged, target, color, value, active, rows: [] }
  }).filter((model) => model.active)
  models.sort((a, b) => b.value - a.value || a.group.name.localeCompare(b.group.name))
  const out: CashFlowGroupRow[] = []
  for (const model of models) {
    const open = model.merged && expanded.has(model.group.key)
    const row = sideRowFromGroup(model.group, side, model.merged, model.target, model.color, true, open)
    if (!row) continue
    out.push(row)
    if (open) out.push(...sideComponents(model.group, side, options, catalog, model.color, activeKeys))
  }
  return out
}

function flatCashFlowSideGroups(summary: ReportSummary, side: ReportSide, options: ReportOptions | null): CashFlowGroupRow[] {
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
      identity: group.key,
      name: group.name,
      amount,
      magnitude: absDecimal(amount),
      value: num(amount),
      color: reportGroupColor(group, summary.group_by, options),
      partial,
      negative: num(amount) < 0,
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
  // Positive magnitude shown in the label.
  amount: string
  // What the diagram draws. An expanded parent is as wide as the branches
  // behind it; subcategories on the other side are drawn there.
  value: number
  color: string
  selection: CashFlowSelection
  // The side list row this node stands for. A net refund is drawn on the
  // left but is still a Spending row.
  rowKey?: string
  // The row of the expanded parent this node belongs to.
  parentRowKey?: string
  // Set for a parent with subcategories: the group that activating it opens
  // or closes.
  toggleKey?: string
  expanded?: boolean
  // The subcategories of an expanded parent that flow the same way.
  children?: SankeyNode[]
}

export type CashFlowSankey = {
  left: SankeyNode[]
  right: SankeyNode[]
  total: number
  empty: boolean
}

export const reportPartial = (report: ReportSummary): boolean =>
  !report.complete || (report.missing?.length ?? 0) > 0

// outflowSelections open the loan payment rows behind each other outflow.
export const outflowSelections = (summary: ReportSummary): CashFlowSelection[] =>
  (summary.other_outflows ?? []).map((item) => ({
    key: `outflow:${item.key}`, name: item.name, amount: item.amount, kind: 'outflow',
    partial: !item.complete, direction: 'principal', groupKey: item.key,
  }))

// sankeySide places one side list in the flow: amounts that run with the
// side on its own side, reversed ones (refunds, income taken back) on the
// other. An expanded parent keeps its place and carries its subcategories;
// those that run the other way stand on the other side by themselves.
function sankeySide(rows: CashFlowGroupRow[], side: ReportSide): { own: SankeyNode[]; reversed: SankeyNode[] } {
  const node = (row: CashFlowGroupRow): SankeyNode => {
    const link = {
      rowKey: row.key,
      ...(row.parentKey ? { parentRowKey: `${side}:${row.parentKey}` } : {}),
      ...(row.expandable ? { toggleKey: row.groupKey, expanded: row.expanded === true } : {}),
    }
    const base = { amount: row.magnitude, value: Math.abs(row.value), color: row.color, ...link }
    if (row.value >= 0) return { ...base, key: row.key, name: row.name, selection: row.selection }
    if (side === 'income') return { ...base, key: row.key, name: `${row.name} (negative)`, selection: row.selection }
    // The label shows the magnitude, while the selection keeps the signed
    // spending amount so the selection bar and detail total agree.
    const key = `refund:${row.identity ?? row.groupKey}`
    const name = `${row.name} refunds`
    return { ...base, key, name, selection: { ...row.selection, key, name, kind: 'refund' } }
  }
  const own: SankeyNode[] = []
  const reversed: SankeyNode[] = []
  const put = (row: CashFlowGroupRow, item: SankeyNode) => (row.value > 0 ? own : reversed).push(item)
  for (const row of rows) {
    if (row.depth === 1) continue
    if (!row.expanded) {
      if (row.value !== 0) put(row, node(row))
      continue
    }
    const children = rows.filter((child) => child.parentKey === row.groupKey && child.value !== 0)
    const along = children.filter((child) => child.value * row.value > 0)
    if (along.length > 0) {
      put(row, { ...node(row), value: along.reduce((sum, child) => sum + Math.abs(child.value), 0), children: along.map(node) })
    }
    for (const child of children) if (!along.includes(child)) put(child, node(child))
  }
  return { own, reversed }
}

// cashFlowSankey turns the summary groups into the two sides of the flow:
// income and refunds on the left, spending and income taken back on the
// right. Each other outflow is a branch of its own on the right, because it
// is money out that is not spending. What is then left is Net left, or Shortfall
// on the left when more went out than came in; a shortfall is never added to
// income. Both sides always carry the same total.
export function cashFlowSankey(
  summary: ReportSummary,
  options: ReportOptions | null,
  catalog: CategoryCatalog = EMPTY_CATALOG,
  expanded: ReadonlySet<string> = EMPTY_EXPANDED,
): CashFlowSankey {
  const income = sankeySide(cashFlowSideGroups(summary, 'income', options, catalog, expanded), 'income')
  const spending = sankeySide(cashFlowSideGroups(summary, 'spending', options, catalog, expanded), 'spending')
  const left = [...income.own, ...spending.reversed]
  const right = [...spending.own, ...income.reversed]

  // A negative other outflow runs the other way: loan interest added to what
  // is owed, or a fixed asset sold or refunded. It is drawn on the left, but
  // it is not income. Fixed assets opens into one branch per asset and Other
  // fixed assets, the same way a parent category opens.
  for (const item of summary.other_outflows ?? []) {
    const paid = num(item.amount)
    if (paid === 0) continue
    const selection: CashFlowSelection = {
      key: `outflow:${item.key}`, name: item.name, amount: item.amount, kind: 'outflow',
      partial: !item.complete, direction: 'principal', groupKey: item.key,
    }
    const positive = paid > 0
    const side = positive ? right : left
    const shares = item.key === 'fixed_assets' ? (item.shares ?? []).filter((share) => num(share.amount) !== 0) : []
    const expandable = item.key === 'fixed_assets'
      && (shares.length > 1 || (shares.length === 1 && shares[0].key !== `${item.key}:other`))
    const toggleKey = selection.key
    const open = expandable && expanded.has(toggleKey)
    const children: SankeyNode[] = []
    const opposite: SankeyNode[] = []
    if (open) {
      for (const share of shares) {
        const sharePaid = num(share.amount)
        const refundName = `${share.name} refunds`
        const key = `outflow:${share.key}`
        const shareSelection: CashFlowSelection = {
          key, name: share.name, amount: share.amount, kind: 'outflow', partial: !share.complete,
          direction: 'principal', groupKey: share.key, parentKey: toggleKey, parentSelectionKey: selection.key,
        }
        const child: SankeyNode = {
          key, name: sharePaid > 0 ? share.name : refundName, amount: absDecimal(share.amount),
          value: Math.abs(sharePaid), color: outflowColor(item.key), selection: shareSelection,
          parentRowKey: selection.key,
        }
        if ((sharePaid > 0) === positive) children.push(child)
        else opposite.push(child)
      }
    }
    const negativeName = item.key === 'debt' ? 'Added to loans' : `${item.name} refunds`
    side.push({
      key: selection.key,
      rowKey: selection.key,
      name: positive ? item.name : negativeName,
      amount: absDecimal(item.amount),
      value: open && children.length > 0 ? children.reduce((sum, child) => sum + child.value, 0) : Math.abs(paid),
      color: outflowColor(item.key),
      selection,
      ...(expandable ? { toggleKey, expanded: open } : {}),
      ...(open && children.length > 0 ? { children } : {}),
    })
    for (const child of opposite) (num(child.selection.amount) > 0 ? right : left).push(child)
  }
  const net = num(summary.net)
  if (net !== 0) {
    const [key, name, color] = net > 0
      ? ['net-left', 'Net left', 'var(--color-gain)']
      : ['shortfall', 'Shortfall', 'var(--color-loss)']
    const side = net > 0 ? right : left
    side.push({
      key, name, color, amount: absDecimal(summary.net), value: Math.abs(net),
      selection: {
        key, name, amount: summary.net, showPlus: true, kind: 'net', count: summary.count,
        partial: reportPartial(summary), direction: 'net',
      },
    })
  }
  const total = left.reduce((sum, node) => sum + node.value, 0)
  return { left, right, total, empty: total <= 0 || right.length === 0 }
}

export type TrendPartView = {
  key: string
  income: boolean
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
  // What the bars beside or below income are made of, by name.
  out: string[]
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
// Other outflows continue the spending bar as parts of their own.
export function cashFlowTrend(summary: ReportSummary): CashFlowTrend {
  const raw = summary.trend ?? []
  const dense = raw.length > 16
  const buckets = raw.map((bucket): TrendBucketView => {
    const label = trendLabel(bucket.from, bucket.to, summary.every)
    const tick = trendTick(bucket.from, summary.every, summary.from, summary.to)
    const outflows = (bucket.other_outflows ?? []).filter((item) => num(item.amount) !== 0)
    const partial = !bucket.income_complete || !bucket.spending_complete || outflows.some((item) => !item.complete)
    const hasData = num(bucket.income) !== 0 || num(bucket.spending) !== 0 || outflows.length > 0
    const parts: TrendPartView[] = []
    let plus = 0
    let minus = 0
    const addPart = (direction: 'income' | 'spending' | 'principal', amount: string, complete: boolean, color: string, name: string, groupKey?: string) => {
      const income = direction === 'income'
      const rawValue = num(amount)
      const plot = dense && !income ? -rawValue : rawValue
      // Only what runs the same way stacks.
      const stacks = dense || !income
      const offset = !stacks ? 0 : plot >= 0 ? plus : minus
      if (stacks) {
        if (plot >= 0) plus += plot
        else minus += plot
      }
      const key = `part:${groupKey ?? direction}:${bucket.from}`
      parts.push({
        key,
        income,
        name,
        color,
        amount,
        plot,
        offset,
        partial: !complete,
        selection: {
          key, name: `${name} · ${label}`, amount, kind: 'part', partial: !complete, series: name,
          direction, groupKey, from: bucket.from, to: bucket.to,
        },
      })
    }
    addPart('income', bucket.income, bucket.income_complete, 'var(--color-income)', 'Income')
    addPart('spending', bucket.spending, bucket.spending_complete, 'var(--color-chart)', 'Spending')
    for (const item of outflows) addPart('principal', item.amount, item.complete, outflowColor(item.key), item.name, item.key)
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
  return {
    dense, buckets, partial: reportPartial(summary),
    out: ['Spending', ...sumOutflows(raw).filter((item) => buckets.some((bucket) => bucket.parts.some((part) => part.name === item.name))).map((item) => item.name.toLowerCase())],
  }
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
// income. Overspending is a negative rate, not extra income. Other outflows
// count as saved: they pay for something owned or lower what is owed.
export function savingsRate(report: ReportSummary, personal: boolean, hasFilters: boolean): string | null {
  if (!personal || hasFilters || !report.complete || report.missing?.length) return null
  if (num(report.income) <= 0) return null
  return percentText(num(subDecimal(report.income, report.spending)) / num(report.income), 1)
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
