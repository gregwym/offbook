import { afterEach, describe, expect, it, vi } from 'vitest'
import * as fx from '../test/fixtures'
import type { ReportViewFilters, ReportViewState } from './reports'
import {
  defaultSavedViewName,
  filtersPermitted,
  hasReportViewParams,
  readRecentReportQuery,
  readSavedReports,
  reportQueryFromState,
  reportStateFromQuery,
  reportViewParams,
  resetReportViewMemory,
  sanitizeFilters,
  savedViewSummary,
  writeRecentReportQuery,
  writeSavedReports,
} from './reportSavedViews'

const filters = (over: Partial<ReportViewFilters> = {}): ReportViewFilters => ({
  accounts: [], categories: [], merchant: '', tag: '', ...over,
})

const view = (over: Partial<ReportViewState> = {}): ReportViewState => ({
  tab: 'spending',
  chart: 'rank',
  charts: { 'cash-flow': 'trend', spending: 'rank', income: 'treemap' },
  style: 'grouped',
  groupBy: 'merchant',
  interval: 'week',
  filters: filters({ accounts: [1], categories: ['category:1'], merchant: 'Nori House', tag: 'trip' }),
  ...over,
})

afterEach(() => {
  vi.restoreAllMocks()
  resetReportViewMemory()
  window.localStorage.clear()
})

describe('report view queries', () => {
  it('round-trips every view setting and keeps preset periods dynamic', () => {
    const original = view()
    const query = reportQueryFromState({ key: 'month' }, original, 'personal')
    expect(query).not.toContain('period=')
    expect(query).not.toContain('from=')
    expect(query).toContain('spending_chart=rank')
    expect(query).toContain('cashflow_chart=trend')
    expect(query).toContain('income_chart=treemap')
    expect(query).toContain('style=grouped')
    expect(query).toContain('group_by=merchant')
    expect(query).toContain('interval=week')
    expect(query).toContain('account_id=1')
    expect(query).toContain('category_id=1')
    expect(query).toContain('merchant=Nori+House')
    expect(query).toContain('tag=trip')
    const parsed = reportStateFromQuery(query, 'personal')
    expect(parsed.choice).toEqual({ key: 'month' })
    expect(parsed.view).toEqual(original)
    expect(defaultSavedViewName(parsed.choice, parsed.view)).toBe('Spending · This month')
    expect(savedViewSummary(parsed, 'personal', fx.reportOptions)).toBe('Spending · Rank · This month · Checking · Groceries · Nori House · trip')

    const custom = reportQueryFromState({ key: 'custom', from: '2026-10-05', to: '2026-10-15' }, original, 'personal')
    expect(custom).toContain('period=custom')
    expect(custom).toContain('from=2026-10-05')
    expect(custom).toContain('to=2026-10-15')
    expect(reportStateFromQuery(custom, 'personal').choice).toEqual({ key: 'custom', from: '2026-10-05', to: '2026-10-15' })
  })

  it('writes Household views with categories only and recognises report address parameters', () => {
    const household = view({ groupBy: 'merchant', filters: filters({ categories: ['category:1'] }) })
    const query = reportQueryFromState({ key: '1y' }, household, 'household')
    expect(query).not.toContain('group_by=merchant')
    expect(query).toContain('category_id=1')
    expect(query).not.toMatch(/account_id=|merchant=|tag=/)
    expect(reportViewParams({ key: '1y' }, household, 'household').get('period')).toBe('1y')
    expect(reportStateFromQuery(query, 'household').view.groupBy).toBe('category')
    expect(hasReportViewParams(new URLSearchParams('book=household'))).toBe(false)
    expect(hasReportViewParams(new URLSearchParams('book=household&tab=spending'))).toBe(true)
    expect(hasReportViewParams(new URLSearchParams('merchant=Nori+House'))).toBe(true)
  })

  it('keeps only filter values the current options offer, including a category-only Household', () => {
    const revoked = filters({ accounts: [2, 9], categories: ['category:1', 'category:99'], merchant: 'Nori House', tag: 'gone' })
    expect(filtersPermitted(revoked, 'personal', fx.reportOptions)).toBe(false)
    const clean = sanitizeFilters(revoked, 'personal', fx.reportOptions)
    expect(clean).toEqual(filters({ accounts: [2], categories: ['category:1'], merchant: 'Nori House' }))

    const revokedHousehold = filters({ accounts: [1], categories: ['category:1', 'category:99'], merchant: 'Nori House', tag: 'trip' })
    expect(filtersPermitted(revokedHousehold, 'household', fx.reportOptions)).toBe(false)
    expect(sanitizeFilters(revokedHousehold, 'household', fx.reportOptions)).toEqual(filters({ categories: ['category:1'] }))
    expect(filtersPermitted(filters({ categories: ['category:1'] }), 'household', fx.reportOptions)).toBe(true)
    const removedCategory = sanitizeFilters(filters({ categories: ['category:99'] }), 'household', fx.reportOptions)
    expect(removedCategory).toEqual(filters())
    expect(filtersPermitted(filters({ categories: ['category:99'] }), 'household', fx.reportOptions)).toBe(false)
  })
})

describe('saved and recent view storage', () => {
  it('isolates saved and recent views by user and book and ignores malformed entries', () => {
    expect(writeSavedReports(1, 'personal', [{ name: 'Personal one', query: 'tab=spending' }])).toBe(true)
    expect(writeSavedReports(2, 'personal', [{ name: 'Other user', query: 'tab=income' }])).toBe(true)
    expect(writeSavedReports(1, 'household', [{ name: 'Shared one', query: 'category_id=1' }])).toBe(true)
    expect(readSavedReports(1, 'personal').map((item) => item.name)).toEqual(['Personal one'])
    expect(readSavedReports(2, 'personal').map((item) => item.name)).toEqual(['Other user'])
    expect(readSavedReports(1, 'household').map((item) => item.name)).toEqual(['Shared one'])
    expect(readSavedReports(3, 'personal')).toEqual([])

    window.localStorage.setItem('offbook.reports.saved.1.personal', JSON.stringify([
      { name: 'Good', query: 'period=1y' },
      { name: ' ', query: 'tab=income' },
      { name: 'No query' },
      null,
      'bad',
    ]))
    expect(readSavedReports(1, 'personal')).toEqual([{ name: 'Good', query: 'period=1y' }])
    window.localStorage.setItem('offbook.reports.saved.1.personal', '{oops')
    expect(readSavedReports(1, 'personal')).toEqual([])

    writeRecentReportQuery(1, 'personal', 'tab=spending&tag=trip')
    writeRecentReportQuery(2, 'personal', 'tab=income')
    expect(readRecentReportQuery(1, 'personal')).toBe('tab=spending&tag=trip')
    expect(readRecentReportQuery(2, 'personal')).toBe('tab=income')
    expect(readRecentReportQuery(1, 'household')).toBeNull()
    writeRecentReportQuery(1, 'personal', '')
    expect(readRecentReportQuery(1, 'personal')).toBeNull()
  })

  it('keeps saved views usable for the session when browser storage is blocked', () => {
    const blocked = () => { throw new DOMException('Storage is disabled', 'SecurityError') }
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(blocked)
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(blocked)
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(blocked)
    const report = { name: 'Session only', query: 'period=1y&tab=spending' }
    expect(writeSavedReports(1, 'personal', [report])).toBe(false)
    expect(readSavedReports(1, 'personal')).toEqual([report])
    expect(writeRecentReportQuery(1, 'personal', 'period=1y')).toBe(false)
    expect(readRecentReportQuery(1, 'personal')).toBe('period=1y')
    // The fallback is keyed like storage, so another user still sees nothing.
    expect(readSavedReports(2, 'personal')).toEqual([])
    expect(readRecentReportQuery(2, 'personal')).toBeNull()
    resetReportViewMemory()
    expect(readSavedReports(1, 'personal')).toEqual([])
  })
})
