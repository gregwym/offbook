// Spending and Income breakdown calculations shared by the Donut, Rank,
// Trend and Treemap charts. Everything comes from the server summary; this
// module only orders groups, computes positive-group shares, lays out the
// treemap and turns trend buckets into signed, stackable parts. When grouped
// by Category it arranges visible rows under their shared catalog parent;
// merchant and account groupings keep their flat rows unchanged.
import type { ReportChart, ReportBarLayout } from './reports'
import type { ReportCategoryGroup, ReportCategoryRow } from './categoryGroups'
import { groupReportCategories, reportGroupTarget, targetCategoryIDs, type SpendTarget } from './categoryGroups'
import { type CategoryCatalog } from './categoryTree'
import { categoryDisplayColor } from './categoryColor'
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
  // A merged parent category drills through its own and its visible children's
  // category IDs instead of one exact group_key.
  categoryIDs?: number[]
  // The top-level group a child/direct row belongs to; used to move a selected
  // component to its parent when that group collapses.
  parentKey?: string
  direction?: BreakdownSide
  from?: string
  to?: string
}

export type BreakdownGroupRow = {
  key: string
  groupKey: string
  // Parent identity, category:<id> / category:none, when the row is a group or
  // a component inside one.
  identity?: string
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
  // List hierarchy: a parent heading can expand, children sit one level in.
  depth?: 0 | 1
  expandable?: boolean
  expanded?: boolean
  heading?: boolean
  parentKey?: string
}

export type BreakdownGroups = {
  side: BreakdownSide
  // Rows drawn in the chart (Donut slices, Rank entries, Treemap tiles):
  // collapsed groups, or an expanded group's children/direct postings in its
  // place. The parent subtotal is not a chart block while expanded.
  rows: BreakdownGroupRow[]
  // Rows for the ranking list: the same rows, plus the parent subtotal as a
  // heading with its children indented when expanded.
  listRows: BreakdownGroupRow[]
  total: string
  totalValue: number
  positiveTotal: string
  negativeTotal: string
  hasNegative: boolean
  partial: boolean
  sharesAllowed: boolean
  whole: BreakdownSelection
}

const EMPTY_CATALOG: CategoryCatalog = new Map()
const EMPTY_EXPANDED: ReadonlySet<string> = new Set()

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
    identity: group.key,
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

// A category row's colour follows the shared catalog first (matching the
// category icon/colour everywhere else), then the server row, then the
// existing Reports fallback. Nothing changes for merchant/account groupings.
function categoryRowColor(row: ReportGroup, options: ReportOptions | null, catalog: CategoryCatalog): string {
  if (catalog.size === 0) return reportGroupColor(row, 'category', options)
  const raw = row.key.startsWith('category:') ? row.key.slice('category:'.length) : ''
  const id = Number(raw)
  const known = Number.isInteger(id) && id > 0 && String(id) === raw ? id : null
  const entry = known != null ? catalog.get(known) : undefined
  return categoryDisplayColor(entry ?? (known != null ? { id: known, color: row.color ?? null } : null), row.color)
    ?? reportGroupColor(row, 'category', options)
}

function categoryGroupColor(group: ReportCategoryGroup, options: ReportOptions | null, catalog: CategoryCatalog): string {
  if (group.direct) return categoryRowColor(group.direct, options, catalog)
  if (group.categoryID != null) {
    const entry = catalog.get(group.categoryID)
    const color = categoryDisplayColor(entry ?? { id: group.categoryID, color: group.color ?? null }, group.color)
    if (color) return color
  }
  return categoryDisplayColor(null, group.color) ?? reportGroupColor(
    { key: group.key, name: group.name, color: group.color, income: group.income, spending: group.spending, income_complete: true, spending_complete: true },
    'category', options,
  )
}

type BreakdownComponent = {
  row: ReportCategoryRow
  name: string
  identity: string
  amount: string
  value: number
  complete: boolean
  color: string
  selection: BreakdownSelection
  listRow: BreakdownGroupRow
}

type BreakdownCategoryModel = {
  group: ReportCategoryGroup
  key: string
  name: string
  color: string
  amount: string
  value: number
  complete: boolean
  target: SpendTarget
  merged: boolean
  active: boolean
  components: BreakdownComponent[]
  summaryRow: BreakdownGroupRow
}

const isMerged = (group: ReportCategoryGroup): boolean => group.children.length > 0

function buildComponent(
  side: BreakdownSide,
  options: ReportOptions | null,
  catalog: CategoryCatalog,
  parent: { key: string; name: string; categoryID: number | null; target: SpendTarget },
  row: ReportCategoryRow,
  name: string,
  identity: string,
): BreakdownComponent {
  const amount = side === 'income' ? row.income : row.spending
  const value = num(amount)
  const complete = side === 'income' ? row.income_complete : row.spending_complete
  const color = categoryRowColor(row, options, catalog)
  const selectionKey = `group:${side}:${identity}`
  const selection: BreakdownSelection = {
    key: selectionKey,
    name,
    amount,
    kind: 'group',
    count: row.count,
    partial: !complete,
    groupKey: row.key,
    parentKey: parent.key,
    direction: side,
  }
  const listRow: BreakdownGroupRow = {
    key: `${side}:${identity}`,
    groupKey: row.key,
    identity,
    name,
    amount,
    magnitude: absDecimal(amount),
    value,
    color,
    count: row.count,
    partial: !complete,
    refund: side === 'spending' && value < 0,
    share: null,
    selection,
    depth: 1,
    parentKey: parent.key,
  }
  return { row, name, identity, amount, value, complete, color, selection, listRow }
}

function buildCategoryModels(
  summary: ReportSummary,
  side: BreakdownSide,
  options: ReportOptions | null,
  catalog: CategoryCatalog,
  activeKeys: ReadonlySet<string>,
): BreakdownCategoryModel[] {
  const groups = groupReportCategories(summary, catalog)
  return groups.map((group) => {
    const merged = isMerged(group)
    const amount = side === 'income' ? group.income : group.spending
    const value = num(amount)
    const complete = side === 'income' ? group.incomeComplete : group.spendingComplete
    const color = categoryGroupColor(group, options, catalog)
    const target = reportGroupTarget(group)
    const selectionKey = `group:${side}:${group.key}`
    const selection: BreakdownSelection = merged
      ? {
          key: selectionKey,
          name: group.name,
          amount,
          kind: 'group',
          partial: !complete,
          categoryIDs: targetCategoryIDs(target),
          direction: side,
        }
      : {
          key: selectionKey,
          name: group.name,
          amount,
          kind: 'group',
          count: group.direct?.count,
          partial: !complete,
          groupKey: group.key,
          direction: side,
        }
    const summaryRow: BreakdownGroupRow = {
      key: `${side}:${group.key}`,
      groupKey: group.key,
      identity: group.key,
      name: group.name,
      amount,
      magnitude: absDecimal(amount),
      value,
      color,
      count: merged ? undefined : group.direct?.count,
      partial: !complete,
      refund: side === 'spending' && value < 0,
      share: null,
      selection,
      depth: 0,
      expandable: merged,
      expanded: merged && false,
    }
    const parent = { key: group.key, name: group.name, categoryID: group.categoryID, target }
    const children = group.children.map((row) =>
      buildComponent(side, options, catalog, parent, row, row.name, row.key))
    const direct = group.direct && merged
      ? [buildComponent(side, options, catalog, parent, group.direct, `Directly in ${group.name}`, `direct:${group.key}`)]
      : []
    const components = [...children, ...direct]
      .filter((component) => component.value !== 0 || activeKeys.has(component.row.key))
      .sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
    const active = merged
      ? value !== 0
        || group.children.some((row) => num(side === 'income' ? row.income : row.spending) !== 0 || activeKeys.has(row.key))
        || (group.direct != null && (num(side === 'income' ? group.direct.income : group.direct.spending) !== 0 || activeKeys.has(group.direct.key)))
      : value !== 0 || activeKeys.has(group.key)
    return { group, key: group.key, name: group.name, color, amount, value, complete, target, merged, active, components, summaryRow }
  })
}

function withExpansion(model: BreakdownCategoryModel, expanded: ReadonlySet<string>) {
  const open = model.merged && expanded.has(model.key)
  const summaryRow: BreakdownGroupRow = {
    ...model.summaryRow,
    expanded: open,
    heading: open,
    share: null,
  }
  return { open, summaryRow }
}

function finishGroups(
  side: BreakdownSide,
  summary: ReportSummary,
  models: BreakdownCategoryModel[],
  expanded: ReadonlySet<string>,
  total: string,
): BreakdownGroups {
  const complete = sideComplete(summary, side)
  const missing = sideMissingEntries(summary, side).length > 0
  const sharesAllowed = complete && !missing

  let included = models.filter((model) => model.merged ? model.active : model.value !== 0)
  // If every group nets to zero, keep the active groups in signed Rank so the
  // tab still offers Trend and its individual periods.
  if (included.length === 0) included = models.filter((model) => model.merged ? model.active : model.active)
  included.sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))

  const rows: BreakdownGroupRow[] = []
  const listRows: BreakdownGroupRow[] = []
  const display: { row: BreakdownGroupRow; listed: BreakdownGroupRow[] }[] = []
  for (const model of included) {
    const { open, summaryRow } = withExpansion(model, expanded)
    if (open) {
      const componentRows = model.components.map((component) => component.listRow)
      rows.push(...componentRows)
      listRows.push(summaryRow, ...componentRows)
      display.push({ row: summaryRow, listed: componentRows })
    } else {
      rows.push(summaryRow)
      listRows.push(summaryRow)
      display.push({ row: summaryRow, listed: [] })
    }
  }

  let positiveTotal = '0'
  let negativeTotal = '0'
  for (const row of rows) {
    if (row.value > 0) positiveTotal = addDecimal(positiveTotal, row.amount)
    else if (row.value < 0) negativeTotal = addDecimal(negativeTotal, row.amount)
  }
  const shareFor = (row: BreakdownGroupRow): string | null =>
    sharesAllowed && num(positiveTotal) > 0 && row.value > 0 ? share(row.value, num(positiveTotal)) : null
  for (const row of rows) row.share = shareFor(row)
  for (const entry of display) {
    if (entry.row.heading) {
      entry.row.share = null
      // The list shows the heading; chart rows exclude it.
      for (const child of entry.listed) child.share = shareFor(child)
    }
  }
  // listRows already shares row objects with rows; headings are only in listRows.
  const listedHeadings = new Set<BreakdownGroupRow>()
  for (const entry of display) if (entry.row.heading) listedHeadings.add(entry.row)
  for (const row of listRows) {
    if (listedHeadings.has(row)) row.share = null
  }

  const whole: BreakdownSelection = {
    key: `whole:${side}`,
    name: sideTitle(side),
    amount: total,
    kind: 'whole',
    count: summary.count,
    partial: !complete || missing,
    direction: side,
  }
  return {
    side,
    rows,
    listRows,
    total,
    totalValue: num(total),
    positiveTotal,
    negativeTotal,
    hasNegative: rows.some((row) => row.value < 0),
    partial: !complete || missing,
    sharesAllowed,
    whole,
  }
}

// breakdownGroups orders the side's groups from the largest signed amount to
// the smallest, so net refunds fall to the bottom with their negative amount.
// Shares divide by positive displayed groups only and disappear when a rate is
// missing. With grouped categories a parent replaces its children when
// collapsed and is replaced by them in the chart when expanded.
export function breakdownGroups(
  summary: ReportSummary,
  side: BreakdownSide,
  options: ReportOptions | null,
  catalog: CategoryCatalog = EMPTY_CATALOG,
  expanded: ReadonlySet<string> = EMPTY_EXPANDED,
): BreakdownGroups {
  if (summary.group_by !== 'category') return flatBreakdownGroups(summary, side, options)
  const total = side === 'income' ? summary.income : summary.spending
  const activeKeys = new Set(trendGroupTotals(summary, side).keys())
  const models = buildCategoryModels(summary, side, options, catalog, activeKeys)
  return finishGroups(side, summary, models, expanded, total)
}

function flatBreakdownGroups(summary: ReportSummary, side: BreakdownSide, options: ReportOptions | null): BreakdownGroups {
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
    listRows: rows,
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
// ranking below. It reads the list rows: an expanded group (a heading) keeps
// its rectangle and divides it among its positive components, so the other
// groups do not move. A zero or refund group has no rectangle to divide.
export function treemapLayout(rows: BreakdownGroupRow[], narrow: boolean): TreemapTile[] {
  const tiles: TreemapTile[] = []
  const positive = rows.filter((row) => row.depth !== 1 && row.value > 0)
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
  for (const block of tiles.splice(0)) {
    const { row, x, y, w, h } = block
    if (row.heading) split(rows.filter((part) => part.parentKey === row.groupKey && part.value > 0), x, y, w, h)
    else tiles.push(block)
  }
  return tiles
}

export type BreakdownTrendPart = {
  key: string
  groupKey: string
  // The legend/group selection this part belongs to.
  rowKey: string
  rowSelectionKey: string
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
  listRows: BreakdownGroupRow[]
  buckets: BreakdownTrendBucket[]
  layout: ReportBarLayout
  stacked: boolean
  compact: boolean
  partial: boolean
}

type TrendSeries = {
  key: string
  identity: string
  name: string
  color: string
  amount: string
  selection: BreakdownSelection
  // Leaf keys that contribute to this series in one trend bucket.
  parts: { key: string; amount: (p: ReportSummary['trend'][number]['parts'][number]) => string; complete: (p: ReportSummary['trend'][number]['parts'][number]) => boolean }[]
  // Parent merged group the series belongs to (for component rows), if any.
  parentKey?: string
  component?: boolean
  targetIDs?: number[]
}

// breakdownTrend turns each returned bucket into parts. Its groups come from
// the amounts actually present in each period, so a category whose purchases
// and refunds cancel over the whole range still appears in the periods where
// it moved. Collapsed parent groups aggregate each bucket; an expanded parent
// is replaced by its children and direct postings.
export function breakdownTrend(
  summary: ReportSummary,
  side: BreakdownSide,
  options: ReportOptions | null,
  layout: ReportBarLayout,
  wide: boolean,
  catalog: CategoryCatalog = EMPTY_CATALOG,
  expanded: ReadonlySet<string> = EMPTY_EXPANDED,
): BreakdownTrend {
  if (summary.group_by !== 'category') return flatBreakdownTrend(summary, side, options, layout, wide)
  const complete = sideComplete(summary, side)
  const rawBuckets = summary.trend ?? []
  const groupTotals = trendGroupTotals(summary, side)
  const activeKeys = new Set(groupTotals.keys())
  const models = buildCategoryModels(summary, side, options, catalog, activeKeys)
  const fromSummary = new Map<string, ReportCategoryRow>()
  for (const group of groupReportCategories(summary, catalog)) {
    if (group.direct) fromSummary.set(group.direct.key, group.direct)
    for (const child of group.children) fromSummary.set(child.key, child)
  }
  // Trend part keys without a summary row keep their old synthetic zero row.
  const known = new Set<string>()
  for (const model of models) {
    if (model.group.direct) known.add(model.group.direct.key)
    for (const child of model.group.children) known.add(child.key)
  }
  for (const key of groupTotals.keys()) {
    if (known.has(key)) continue
    const row: ReportCategoryRow = fromSummary.get(key) ?? {
      key, id: null, category_id: null, name: key, income: '0', spending: '0',
      income_complete: complete, spending_complete: complete,
    }
    const selectionKey = `group:${side}:${key}`
    const selection: BreakdownSelection = {
      key: selectionKey, name: row.name, amount: side === 'income' ? row.income : row.spending,
      kind: 'group', partial: false, groupKey: key, direction: side,
    }
    models.push({
      group: {
        key, categoryID: null, name: key, color: row.color, catalog: undefined,
        direct: row, children: [], hasChildren: false,
        income: row.income, spending: row.spending,
        incomeComplete: row.income_complete, spendingComplete: row.spending_complete,
      },
      key, name: key,
      color: categoryRowColor(row, options, catalog),
      amount: side === 'income' ? row.income : row.spending,
      value: num(side === 'income' ? row.income : row.spending),
      complete, target: { categoryID: null }, merged: false, active: true, components: [],
      summaryRow: {
        key: `${side}:${key}`, groupKey: key, identity: key, name: key,
        amount: side === 'income' ? row.income : row.spending,
        magnitude: absDecimal(side === 'income' ? row.income : row.spending),
        value: num(side === 'income' ? row.income : row.spending),
        color: categoryRowColor(row, options, catalog), partial: false,
        refund: false, share: null, selection, depth: 0,
      },
    })
  }

  // Chart series: collapsed top-level groups aggregate their members' parts;
  // expanded groups contribute their active components instead.
  type SeriesGroup = { model: BreakdownCategoryModel; open: boolean; series: TrendSeries[]; total: string; row: BreakdownGroupRow; list: BreakdownGroupRow[] }
  const seriesGroups: SeriesGroup[] = []
  for (const model of models) {
    const open = model.merged && expanded.has(model.key)
    const memberKeys: string[] = []
    if (model.group.direct) memberKeys.push(model.group.direct.key)
    for (const child of model.group.children) memberKeys.push(child.key)
    const trendTotal = memberKeys.reduce((sum, key) => addDecimal(sum, groupTotals.get(key) ?? '0'), '0')
    const inTrend = memberKeys.some((key) => groupTotals.has(key))
    if (!inTrend) continue
    const summaryRow = { ...model.summaryRow, expanded: open, heading: open }
    let series: TrendSeries[]
    let list: BreakdownGroupRow[]
    if (open) {
      series = model.components
        .filter((component) => groupTotals.has(component.row.key))
        .map((component) => ({
          key: component.listRow.key,
          identity: component.identity,
          name: component.name,
          color: component.color,
          amount: component.amount,
          selection: component.selection,
          parentKey: model.key,
          component: true,
          targetIDs: undefined,
          parts: [{ key: component.row.key, amount: (part) => side === 'income' ? part.income : part.spending, complete: (part) => side === 'income' ? part.income_complete : part.spending_complete }],
        }))
      const listed = model.components
        .filter((component) => groupTotals.has(component.row.key))
        .map((component) => component.listRow)
      list = [summaryRow, ...listed]
    } else {
      series = [{
        key: summaryRow.key,
        identity: model.key,
        name: model.name,
        color: model.color,
        amount: model.amount,
        selection: model.merged
          ? { ...summaryRow.selection, key: summaryRow.selection.key }
          : summaryRow.selection,
        targetIDs: model.merged ? targetCategoryIDs(model.target) : undefined,
        parts: memberKeys.map((key) => ({
          key,
          amount: (part) => side === 'income' ? part.income : part.spending,
          complete: (part) => side === 'income' ? part.income_complete : part.spending_complete,
        })),
      }]
      list = [summaryRow]
    }
    seriesGroups.push({ model, open, series, total: trendTotal, row: summaryRow, list })
  }
  seriesGroups.sort((a, b) => num(b.total) - num(a.total) || a.model.name.localeCompare(b.model.name))

  const rows: BreakdownGroupRow[] = []
  const listRows: BreakdownGroupRow[] = []
  const series: TrendSeries[] = []
  for (const entry of seriesGroups) {
    if (entry.open) {
      rows.push(...entry.series.map((item) => {
        const component = entry.model.components.find((c) => c.identity === item.identity)!
        return component.listRow
      }))
      listRows.push(...entry.list)
    } else {
      rows.push(entry.row)
      listRows.push(entry.row)
    }
    series.push(...entry.series)
  }
  for (const row of rows) row.share = null

  const compact = layout === 'grouped' && rawBuckets.length * Math.max(1, series.length) > (wide ? 165 : 63)
  const stacked = layout === 'stacked' || compact
  const buckets = rawBuckets.map((bucket): BreakdownTrendBucket => {
    const label = trendLabel(bucket.from, bucket.to, summary.every)
    const tick = trendTick(bucket.from, summary.every, summary.from, summary.to)
    const bucketAmount = side === 'income' ? bucket.income : bucket.spending
    const bucketComplete = side === 'income' ? bucket.income_complete : bucket.spending_complete
    const partByKey = new Map(bucket.parts.map((part) => [part.key, part]))
    const collected: { item: TrendSeries; amount: string; value: number; partial: boolean }[] = []
    for (const item of series) {
      let amount = '0'
      let partial = false
      let found = false
      for (const contributor of item.parts) {
        const part = partByKey.get(contributor.key)
        if (!part) continue
        const value = contributor.amount(part)
        if (num(value) === 0 && item.parts.length === 1) {
          // A zero part contributes nothing, as before.
          if (!contributor.complete(part)) partial = true
          continue
        }
        found = true
        amount = addDecimal(amount, value)
        if (!contributor.complete(part)) partial = true
      }
      if (!found || num(amount) === 0) continue
      collected.push({ item, amount, value: num(amount), partial })
    }
    let plus = 0
    let minus = 0
    const parts: BreakdownTrendPart[] = collected.map(({ item, amount, value, partial }) => {
      const offset = stacked ? (value >= 0 ? plus : minus) : 0
      if (stacked) {
        if (value >= 0) plus += value
        else minus += value
      }
      const partKey = `part:${side}:${item.identity}:${bucket.from}`
      const selection: BreakdownSelection = item.component
        ? {
            key: partKey,
            name: `${item.name} · ${label}`,
            amount,
            kind: 'part',
            partial,
            groupKey: item.parts[0].key,
            parentKey: item.parentKey,
            direction: side,
            from: bucket.from,
            to: bucket.to,
          }
        : item.targetIDs
          ? {
              key: partKey,
              name: `${item.name} · ${label}`,
              amount,
              kind: 'part',
              partial,
              categoryIDs: item.targetIDs,
              direction: side,
              from: bucket.from,
              to: bucket.to,
            }
          : {
              key: partKey,
              name: `${item.name} · ${label}`,
              amount,
              kind: 'part',
              partial,
              groupKey: item.parts[0]?.key ?? item.identity,
              direction: side,
              from: bucket.from,
              to: bucket.to,
            }
      return {
        key: partKey,
        groupKey: item.parts.length === 1 ? item.parts[0].key : item.identity,
        rowKey: item.key,
        rowSelectionKey: item.selection.key,
        name: item.name,
        color: item.color,
        amount,
        plot: value,
        offset,
        partial,
        selection,
      }
    })
    const bucketKey = `bucket:${side}:${bucket.from}`
    const bucketSelection: BreakdownSelection = {
      key: bucketKey,
      name: label,
      amount: bucketAmount,
      kind: 'bucket',
      partial: !bucketComplete,
      direction: side,
      from: bucket.from,
      to: bucket.to,
    }
    return {
      key: bucketKey,
      from: bucket.from,
      to: bucket.to,
      label,
      tick,
      amount: bucketAmount,
      partial: !bucketComplete,
      hasData: parts.length > 0 || num(bucketAmount) !== 0,
      selection: bucketSelection,
      parts,
    }
  })
  return {
    side,
    groups: rows,
    listRows,
    buckets,
    layout,
    stacked,
    compact,
    partial: !complete || sideMissingEntries(summary, side).length > 0,
  }
}

function flatBreakdownTrend(
  summary: ReportSummary,
  side: BreakdownSide,
  options: ReportOptions | null,
  layout: ReportBarLayout,
  wide: boolean,
): BreakdownTrend {
  const groups = flatBreakdownGroups(summary, side, options)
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
        rowKey: item.row.key,
        rowSelectionKey: item.row.selection.key,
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
  return { side, groups: rows, listRows: rows, buckets, layout, stacked, compact, partial: groups.partial }
}
