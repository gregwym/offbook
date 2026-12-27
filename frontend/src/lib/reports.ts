import type { ReportDetailParams, ReportSummaryParams } from '../api/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'
import type {
  ReportCategoryOption,
  ReportEvery,
  ReportGroupBy,
  ReportOptions,
  ReportDirection,
} from '../types/reports'
import { INTERVALS, type Interval, type Period } from './period'

// The three ways to read the same report. Filters and grouping are shared
// between them.
export const REPORT_TABS = [
  { value: 'cash-flow', label: 'Cash Flow' },
  { value: 'spending', label: 'Spending' },
  { value: 'income', label: 'Income' },
] as const
export type ReportTab = (typeof REPORT_TABS)[number]['value']

export type ReportChart = 'sankey' | 'trend' | 'donut' | 'rank' | 'treemap'

// Each tab offers its own charts, with the first one as its default. The
// Cash Flow Trends share a name with the Spending and Income ones but belong
// to their own tab.
export const TAB_CHARTS: Record<ReportTab, readonly { value: ReportChart; label: string }[]> = {
  'cash-flow': [
    { value: 'sankey', label: 'Sankey' },
    { value: 'trend', label: 'Trend' },
  ],
  spending: [
    { value: 'donut', label: 'Donut' },
    { value: 'rank', label: 'Rank' },
    { value: 'trend', label: 'Trend' },
    { value: 'treemap', label: 'Treemap' },
  ],
  income: [
    { value: 'donut', label: 'Donut' },
    { value: 'rank', label: 'Rank' },
    { value: 'trend', label: 'Trend' },
    { value: 'treemap', label: 'Treemap' },
  ],
}

export const DEFAULT_CHART: Record<ReportTab, ReportChart> = {
  'cash-flow': 'sankey',
  spending: 'donut',
  income: 'donut',
}

// Each tab keeps its own chart in the address, so moving from Spending to
// Income and back restores what the user chose on each tab. `chart` from
// earlier addresses is still read as the active tab's chart.
const CHART_PARAM: Record<ReportTab, string> = {
  'cash-flow': 'cashflow_chart',
  spending: 'spending_chart',
  income: 'income_chart',
}

export type ReportBarLayout = 'stacked' | 'grouped'

export const GROUP_BY_OPTIONS: readonly { value: ReportGroupBy; label: string }[] = [
  { value: 'category', label: 'Category' },
  { value: 'merchant', label: 'Merchant' },
  { value: 'account', label: 'Account' },
]

// Auto asks for the interval period.ts picks for the chosen days. A manual
// choice is kept as the user's preference; the server reports the interval it
// actually used in summary.every.
export const REQUESTED_INTERVALS = [
  { value: 'auto', label: 'Auto' },
  { value: 'day', label: 'Day' },
  { value: 'week', label: 'Week' },
  { value: 'month', label: 'Month' },
  { value: 'quarter', label: 'Quarter' },
] as const
export type RequestedInterval = (typeof REQUESTED_INTERVALS)[number]['value']

// ReportViewFilters keeps the selected options in the form the options API
// uses: category keys are "category:<id>" or "category:none".
export type ReportViewFilters = {
  accounts: number[]
  categories: string[]
  merchant: string
  tag: string
}
export type FilterKey = keyof ReportViewFilters

export const EMPTY_REPORT_FILTERS: ReportViewFilters = { accounts: [], categories: [], merchant: '', tag: '' }

export type ReportViewState = {
  tab: ReportTab
  chart: ReportChart
  charts: Record<ReportTab, ReportChart>
  style: ReportBarLayout
  groupBy: ReportGroupBy
  interval: RequestedInterval
  filters: ReportViewFilters
}

const chartsFor = (params: URLSearchParams, tab: ReportTab, legacy: string | null): Record<ReportTab, ReportChart> => {
  const charts = { ...DEFAULT_CHART }
  for (const option of REPORT_TABS) {
    const raw = params.get(CHART_PARAM[option.value])
    const picked = TAB_CHARTS[option.value].find((chart) => chart.value === raw)?.value
    if (picked) charts[option.value] = picked
  }
  if (legacy && !params.has(CHART_PARAM[tab])) {
    const picked = TAB_CHARTS[tab].find((chart) => chart.value === legacy)?.value
    if (picked) charts[tab] = picked
  }
  return charts
}

export type ReportSummaryQuery = {
  from: string
  to: string
  interval: Interval
  groupBy: ReportGroupBy
  filter: ReportViewFilters
}

const FILTER_PARAMS = ['account_id', 'category_id', 'uncategorized', 'merchant', 'tag'] as const

const isInterval = (value: string | null): value is Interval =>
  value === 'day' || value === 'week' || value === 'month' || value === 'quarter'

export const isRequestedInterval = (value: string | null): value is RequestedInterval =>
  value === 'auto' || isInterval(value)

const idsOf = (values: string[]): number[] => {
  const out: number[] = []
  for (const raw of values) {
    for (const part of raw.split(',')) {
      const n = Number(part.trim())
      if (Number.isInteger(n) && n > 0 && !out.includes(n)) out.push(n)
    }
  }
  return out
}

function parseFilters(params: URLSearchParams, scope: Scope): ReportViewFilters {
  const ids = idsOf(params.getAll('category_id'))
  const categories = [
    ...ids.map((id) => `category:${id}`),
    ...(params.get('uncategorized') === 'true' || params.get('uncategorized') === '1' ? ['category:none'] : []),
  ]
  const uniqueCategories = [...new Set(categories)]
  if (scope === SCOPE_HOUSEHOLD) {
    // A shared book filters by category only; stale personal parameters from
    // another book or an old address never reach its requests.
    return { accounts: [], categories: uniqueCategories, merchant: '', tag: '' }
  }
  return {
    accounts: idsOf(params.getAll('account_id')),
    categories: uniqueCategories,
    merchant: params.get('merchant') ?? '',
    tag: params.get('tag') ?? '',
  }
}

// scopedReportParams keeps a view address from leaking into the other book.
// Household addresses carry book=household so a stale personal address is
// ignored on switch; a personal address carrying book=household is stale too.
// The Reports view then starts from defaults and clears the address.
export function scopedReportParams(params: URLSearchParams, scope: Scope): { params: URLSearchParams; stale: boolean } {
  const book = params.get('book')
  if (scope === SCOPE_HOUSEHOLD) {
    if (book !== 'household') return { params: new URLSearchParams(), stale: params.toString() !== '' }
    return { params: new URLSearchParams(params), stale: false }
  }
  if (book === 'household') return { params: new URLSearchParams(), stale: true }
  return { params: new URLSearchParams(params), stale: false }
}

// withReportScope tags a household address so it can be restored on reload
// without being mistaken for a personal address in the other book.
export function withReportScope(params: URLSearchParams, scope: Scope): URLSearchParams {
  const next = new URLSearchParams(params)
  if (scope === SCOPE_HOUSEHOLD) next.set('book', 'household')
  else next.delete('book')
  return next
}

export function readReportView(params: URLSearchParams, scope: Scope): ReportViewState {
  const tab = REPORT_TABS.find((t) => t.value === params.get('tab'))?.value ?? 'cash-flow'
  const rawGroup = params.get('group_by')
  const groupBy: ReportGroupBy = scope === SCOPE_HOUSEHOLD || (rawGroup !== 'merchant' && rawGroup !== 'account')
    ? 'category'
    : rawGroup
  const rawInterval = params.get('interval')
  const charts = chartsFor(params, tab, params.get('chart'))
  return {
    tab,
    chart: charts[tab],
    charts,
    style: params.get('style') === 'grouped' ? 'grouped' : 'stacked',
    groupBy,
    interval: isRequestedInterval(rawInterval) ? rawInterval : 'auto',
    filters: parseFilters(params, scope),
  }
}

export function writeReportTab(params: URLSearchParams, tab: ReportTab): URLSearchParams {
  const next = new URLSearchParams(params)
  const currentTab = REPORT_TABS.find((option) => option.value === next.get('tab'))?.value ?? 'cash-flow'
  const legacy = next.get('chart')
  if (legacy) {
    // Keep an older `chart` address with the tab it belonged to before the
    // tab switch, instead of letting the new tab inherit it.
    const picked = TAB_CHARTS[currentTab].find((chart) => chart.value === legacy)?.value
    if (picked && !next.has(CHART_PARAM[currentTab])) {
      if (picked === DEFAULT_CHART[currentTab]) next.delete(CHART_PARAM[currentTab])
      else next.set(CHART_PARAM[currentTab], picked)
    }
    next.delete('chart')
  }
  if (tab === 'cash-flow') next.delete('tab')
  else next.set('tab', tab)
  return next
}

export function writeReportChart(params: URLSearchParams, chart: ReportChart, tab: ReportTab): URLSearchParams {
  const next = new URLSearchParams(params)
  next.delete('chart')
  const key = CHART_PARAM[tab]
  if (!TAB_CHARTS[tab].some((option) => option.value === chart) || chart === DEFAULT_CHART[tab]) next.delete(key)
  else next.set(key, chart)
  return next
}

export function writeReportBarLayout(params: URLSearchParams, style: ReportBarLayout): URLSearchParams {
  const next = new URLSearchParams(params)
  if (style === 'grouped') next.set('style', 'grouped')
  else next.delete('style')
  return next
}

export function writeReportGroupBy(params: URLSearchParams, groupBy: ReportGroupBy): URLSearchParams {
  const next = new URLSearchParams(params)
  if (groupBy === 'category') next.delete('group_by')
  else next.set('group_by', groupBy)
  return next
}

export function writeReportInterval(params: URLSearchParams, interval: RequestedInterval): URLSearchParams {
  const next = new URLSearchParams(params)
  if (interval === 'auto') next.delete('interval')
  else next.set('interval', interval)
  return next
}

export function writeReportFilters(params: URLSearchParams, filters: ReportViewFilters, scope: Scope): URLSearchParams {
  const next = new URLSearchParams(params)
  for (const name of FILTER_PARAMS) next.delete(name)
  const categoryIDs = filters.categories
    .filter((key) => key.startsWith('category:') && key !== 'category:none')
    .map((key) => key.slice('category:'.length))
  if (scope !== SCOPE_HOUSEHOLD && filters.accounts.length > 0) next.set('account_id', filters.accounts.join(','))
  if (categoryIDs.length > 0) next.set('category_id', categoryIDs.join(','))
  if (filters.categories.includes('category:none')) next.set('uncategorized', 'true')
  if (scope !== SCOPE_HOUSEHOLD && filters.merchant) next.set('merchant', filters.merchant)
  if (scope !== SCOPE_HOUSEHOLD && filters.tag) next.set('tag', filters.tag)
  return next
}

export function clearReportFilters(params: URLSearchParams): URLSearchParams {
  const next = new URLSearchParams(params)
  for (const name of FILTER_PARAMS) next.delete(name)
  return next
}

export function removeReportFilter(params: URLSearchParams, key: FilterKey, scope: Scope): URLSearchParams {
  const filters = parseFilters(params, scope)
  if (key === 'accounts') filters.accounts = []
  else if (key === 'categories') filters.categories = []
  else if (key === 'merchant') filters.merchant = ''
  else filters.tag = ''
  return writeReportFilters(params, filters, scope)
}

export function filterCount(filters: ReportViewFilters): number {
  return [
    filters.accounts.length > 0,
    filters.categories.length > 0,
    filters.merchant !== '',
    filters.tag !== '',
  ].filter(Boolean).length
}

export function accountLabel(options: ReportOptions | null, id: number): string {
  return options?.accounts?.find((account) => account.id === id)?.name ?? `Account #${id}`
}

export function categoryLabel(options: ReportOptions | null, key: string): string {
  const option: ReportCategoryOption | undefined = options?.categories.find((category) => category.key === key)
  if (option) return option.name
  if (key === 'category:none') return 'Uncategorized'
  return key.startsWith('category:') ? `Category #${key.slice('category:'.length)}` : key
}

export type FilterChip = { key: FilterKey; label: string; text: string }

export function filterChips(filters: ReportViewFilters, options: ReportOptions | null, scope: Scope): FilterChip[] {
  const chips: FilterChip[] = []
  if (scope !== SCOPE_HOUSEHOLD && filters.accounts.length > 0) {
    const names = filters.accounts.map((id) => accountLabel(options, id))
    chips.push({ key: 'accounts', label: 'Account', text: `Account · ${names.join(', ')}` })
  }
  if (filters.categories.length > 0) {
    const names = filters.categories.map((key) => categoryLabel(options, key))
    chips.push({ key: 'categories', label: 'Category', text: `Category · ${names.join(', ')}` })
  }
  if (scope !== SCOPE_HOUSEHOLD && filters.merchant) {
    chips.push({ key: 'merchant', label: 'Merchant', text: `Merchant · ${filters.merchant}` })
  }
  if (scope !== SCOPE_HOUSEHOLD && filters.tag) {
    chips.push({ key: 'tag', label: 'Tag', text: `Tag · ${filters.tag}` })
  }
  return chips
}

// requestedInterval is what the client asked the server for: the manual
// preference if any, else the interval period.ts picks for the days.
export const requestedInterval = (period: Period, view: ReportViewState): Interval =>
  view.interval === 'auto' ? period.interval : view.interval

export function buildReportQuery(period: Period, view: ReportViewState, scope: Scope): ReportSummaryQuery {
  const filter = scope === SCOPE_HOUSEHOLD
    ? { accounts: [], categories: view.filters.categories, merchant: '', tag: '' }
    : view.filters
  return {
    from: period.from,
    to: period.to,
    interval: requestedInterval(period, view),
    groupBy: scope === SCOPE_HOUSEHOLD ? 'category' : view.groupBy,
    filter,
  }
}

type ReportFilterParams = Pick<ReportSummaryParams, 'account_id' | 'category_id' | 'uncategorized' | 'merchant' | 'tag'>

export function reportFilterParams(filter: ReportViewFilters): ReportFilterParams {
  const params: ReportFilterParams = {}
  if (filter.accounts.length > 0) params.account_id = filter.accounts.join(',')
  const categoryIDs = filter.categories
    .filter((key) => key.startsWith('category:') && key !== 'category:none')
    .map((key) => key.slice('category:'.length))
  if (categoryIDs.length > 0) params.category_id = categoryIDs.join(',')
  if (filter.categories.includes('category:none')) params.uncategorized = 'true'
  if (filter.merchant) params.merchant = filter.merchant
  if (filter.tag) params.tag = filter.tag
  return params
}

export function summaryRequestParams(query: ReportSummaryQuery): ReportSummaryParams {
  return {
    from: query.from,
    to: query.to,
    interval: query.interval,
    group_by: query.groupBy,
    ...reportFilterParams(query.filter),
  }
}

// ReportDetailQuery is the one predicate behind a personal drill-down: the
// summary's filters and grouping plus the selected direction, group and dates.
export type ReportDetailQuery = {
  from: string
  to: string
  direction: ReportDirection
  groupBy: ReportGroupBy
  groupKey?: string
  filter: ReportViewFilters
  // A merged parent category is a union of its own and visible children's
  // category IDs, never a single exact group_key. These IDs replace the
  // filter's category choice; the other filters still apply.
  categoryIDs?: number[]
}

// intersectCategoryIDs narrows a merged parent's members by the active
// category filter. No category filter means the whole group; any category
// constraint (including Uncategorized alone) means only matching members, and
// an empty intersection stays empty instead of widening to every category.
export function intersectCategoryIDs(filter: ReportViewFilters, categoryIDs: number[]): number[] {
  if (filter.categories.length === 0) return categoryIDs
  const active = new Set(filter.categories
    .filter((key) => key.startsWith('category:') && key !== 'category:none')
    .map((key) => Number(key.slice('category:'.length))))
  return categoryIDs.filter((id) => active.has(id))
}

export function detailRequestParams(query: ReportDetailQuery, limit: number, offset: number): ReportDetailParams {
  const params: ReportDetailParams = {
    from: query.from,
    to: query.to,
    direction: query.direction,
    group_by: query.groupBy,
    ...reportFilterParams(query.filter),
    limit,
    offset,
  }
  if (query.groupKey) params.group_key = query.groupKey
  if (query.categoryIDs) {
    delete params.uncategorized
    // Category 0 does not exist, so an empty intersection returns no rows.
    params.category_id = query.categoryIDs.length > 0 ? query.categoryIDs.join(',') : '0'
  }
  return params
}

// intervalNotice explains when the response had to use a coarser interval
// than requested (or one whole-range bucket when even quarterly does not
// fit), so the page never silently shows different steps than it asked for.
export function intervalNotice(requested: Interval, actual: ReportEvery): string | null {
  if (requested === actual) return null
  if (actual === 'total') return 'Showing the whole-range total because quarterly steps would be too many.'
  return `Showing ${INTERVALS[actual].name.toLowerCase()} to keep the full range.`
}

export function groupByLabel(groupBy: ReportGroupBy): string {
  return GROUP_BY_OPTIONS.find((option) => option.value === groupBy)?.label ?? 'Category'
}
