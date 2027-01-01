// Saved Reports views follow the account; the browser keys below hold the
// pre-upgrade copy so the first sign-in can bring it up and then clear it.
// Recent views still live only in this browser. Both hold view settings,
// filters and the saved name: never transactions, amounts or report results.
// When browser storage is blocked an in-memory fallback keeps recent views
// usable for this session.
import { PERIODS, readChoice, writeChoice, type PeriodChoice } from './period'
import {
  REPORT_TABS,
  TAB_CHARTS,
  filterChips,
  readReportView,
  writeReportBarLayout,
  writeReportChart,
  writeReportFilters,
  writeReportGroupBy,
  writeReportInterval,
  writeReportTab,
  type ReportViewFilters,
  type ReportViewState,
} from './reports'
import type { Scope } from '../types/scope'
import type { ReportOptions } from '../types/reports'

export type SavedReport = { name: string; query: string }
export type ReportViewSnapshot = { choice: PeriodChoice; view: ReportViewState }

const SAVED_PREFIX = 'offbook.reports.saved'
const RECENT_PREFIX = 'offbook.reports.recent'

const VIEW_PARAMS = [
  'period', 'from', 'to', 'tab', 'chart', 'cashflow_chart', 'spending_chart', 'income_chart',
  'style', 'group_by', 'interval', 'account_id', 'category_id', 'uncategorized', 'merchant', 'tag',
] as const

// Used only when browser storage refuses a write. Clearing it in test resets
// keeps the session fallback from leaking between isolated runs.
const fallback = new Map<string, string>()

export function resetReportViewMemory(): void {
  fallback.clear()
}

const storageKey = (prefix: string, userId: number, scope: Scope) => `${prefix}.${userId}.${scope}`

function readRaw(key: string): string | null {
  if (fallback.has(key)) return fallback.get(key) ?? null
  try {
    return window.localStorage.getItem(key)
  } catch {
    return null
  }
}

function writeRaw(key: string, value: string | null): boolean {
  if (value == null) {
    fallback.delete(key)
    try {
      window.localStorage.removeItem(key)
    } catch {
      // Storage is blocked; nothing else to clear in the session fallback.
    }
    return true
  }
  try {
    window.localStorage.setItem(key, value)
  } catch {
    fallback.set(key, value)
    return false
  }
  try {
    window.localStorage.getItem(key)
    fallback.delete(key)
    return true
  } catch {
    // Writing works but reading is blocked; keep the latest value this session.
    fallback.set(key, value)
    return false
  }
}

// readLegacySavedReports returns the pre-upgrade list left on this device.
// present is true whenever the key exists, even if its content is damaged, so
// the caller can clear it once it has handled what could be read.
export function readLegacySavedReports(userId: number, scope: Scope): { present: boolean; reports: SavedReport[] } {
  const key = storageKey(SAVED_PREFIX, userId, scope)
  const raw = readRaw(key)
  if (raw === null) return { present: false, reports: [] }
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return { present: true, reports: [] }
    const out: SavedReport[] = []
    for (const item of parsed) {
      if (!item || typeof item !== 'object') continue
      const value = item as { name?: unknown; query?: unknown }
      if (typeof value.name !== 'string' || value.name.trim() === '' || typeof value.query !== 'string') continue
      out.push({ name: value.name.trim(), query: value.query })
    }
    return { present: true, reports: out }
  } catch {
    return { present: true, reports: [] }
  }
}

export function readSavedReports(userId: number, scope: Scope): SavedReport[] {
  return readLegacySavedReports(userId, scope).reports
}

export function writeSavedReports(userId: number, scope: Scope, reports: SavedReport[]): boolean {
  return writeRaw(storageKey(SAVED_PREFIX, userId, scope), JSON.stringify(reports))
}

export function removeLegacySavedReports(userId: number, scope: Scope): void {
  writeRaw(storageKey(SAVED_PREFIX, userId, scope), null)
}

export function readRecentReportQuery(userId: number, scope: Scope): string | null {
  const raw = readRaw(storageKey(RECENT_PREFIX, userId, scope))
  return raw && raw.trim() !== '' ? raw : null
}

export function writeRecentReportQuery(userId: number, scope: Scope, query: string): boolean {
  if (query.trim() === '') return writeRaw(storageKey(RECENT_PREFIX, userId, scope), null)
  return writeRaw(storageKey(RECENT_PREFIX, userId, scope), query)
}

export function hasReportViewParams(params: URLSearchParams): boolean {
  return VIEW_PARAMS.some((name) => params.has(name))
}

export function reportViewParams(choice: PeriodChoice, view: ReportViewState): URLSearchParams {
  let params = writeChoice(new URLSearchParams(), choice)
  params = writeReportTab(params, view.tab)
  for (const tab of REPORT_TABS) {
    const chart = view.charts[tab.value] ?? (tab.value === view.tab ? view.chart : undefined)
    if (chart) params = writeReportChart(params, chart, tab.value)
  }
  params = writeReportBarLayout(params, view.style)
  params = writeReportGroupBy(params, view.groupBy)
  params = writeReportInterval(params, view.interval)
  params = writeReportFilters(params, view.filters)
  return params
}

export function reportQueryFromState(choice: PeriodChoice, view: ReportViewState): string {
  return reportViewParams(choice, view).toString()
}

export function reportStateFromQuery(query: string): ReportViewSnapshot {
  const params = new URLSearchParams(query.startsWith('?') ? query.slice(1) : query)
  return { choice: readChoice(params), view: readReportView(params) }
}

export function filtersEqual(a: ReportViewFilters, b: ReportViewFilters): boolean {
  return a.merchant === b.merchant && a.tag === b.tag
    && a.accounts.length === b.accounts.length && a.accounts.every((id, index) => id === b.accounts[index])
    && a.categories.length === b.categories.length && a.categories.every((key, index) => key === b.categories[index])
}

// sanitizeFilters keeps only filter values the current options still offer.
// A saved view with a missing value becomes Unavailable instead of silently
// dropping part of its conditions.
export function sanitizeFilters(filters: ReportViewFilters, options: ReportOptions): ReportViewFilters {
  const categoryKeys = new Set(options.categories.map((category) => category.key))
  const categories = filters.categories.filter((key) => categoryKeys.has(key))
  const accountIDs = new Set((options.accounts ?? []).map((account) => account.id))
  const accounts = filters.accounts.filter((id) => accountIDs.has(id))
  const merchant = filters.merchant && !(options.merchants ?? []).includes(filters.merchant) ? '' : filters.merchant
  const tag = filters.tag && !(options.tags ?? []).includes(filters.tag) ? '' : filters.tag
  return { accounts, categories, merchant, tag }
}

export function filtersPermitted(filters: ReportViewFilters, options: ReportOptions): boolean {
  return filtersEqual(filters, sanitizeFilters(filters, options))
}

export function savedViewPermitted(snapshot: ReportViewSnapshot, options: ReportOptions): boolean {
  return filtersPermitted(snapshot.view.filters, options)
}

export function defaultSavedViewName(choice: PeriodChoice, view: ReportViewState): string {
  const tab = REPORT_TABS.find((item) => item.value === view.tab)?.label ?? 'Cash Flow'
  const period = PERIODS.find((item) => item.key === choice.key)?.label ?? 'This month'
  return `${tab} · ${period}`
}

export function savedViewSummary(snapshot: ReportViewSnapshot, options: ReportOptions | null): string {
  const { choice, view } = snapshot
  const tab = REPORT_TABS.find((item) => item.value === view.tab)?.label ?? 'Cash Flow'
  const chart = TAB_CHARTS[view.tab].find((item) => item.value === view.chart)?.label ?? view.chart
  const period = PERIODS.find((item) => item.key === choice.key)?.label ?? choice.key
  const filterValues = filterChips(view.filters, options)
    .map((chip) => chip.text.split(' · ').slice(1).join(' · '))
  return [tab, chart, period, ...filterValues].join(' · ')
}
