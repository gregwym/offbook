import { describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { periodOf } from './period'
import {
  breakdownRows,
  buildReportQuery,
  clearReportFilters,
  EMPTY_REPORT_FILTERS,
  filterChips,
  filterCount,
  intervalNotice,
  readReportView,
  removeReportFilter,
  requestedInterval,
  scopedReportParams,
  summaryRequestParams,
  withReportScope,
  writeReportChart,
  writeReportFilters,
  writeReportGroupBy,
  writeReportInterval,
  writeReportTab,
} from './reports'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL } from '../types/scope'

describe('Reports view in the address', () => {
  it('round-trips tab, chart, grouping, interval and filters', () => {
    let params = new URLSearchParams('period=1y')
    params = writeReportTab(params, 'spending')
    params = writeReportChart(params, 'rank', 'spending')
    params = writeReportGroupBy(params, 'merchant')
    params = writeReportInterval(params, 'week')
    params = writeReportFilters(params, {
      accounts: [1, 2],
      categories: ['category:1', 'category:none'],
      merchant: 'Nori House',
      tag: 'trip',
    }, SCOPE_PERSONAL)
    const view = readReportView(params, SCOPE_PERSONAL)
    expect(view).toEqual({
      tab: 'spending',
      chart: 'rank',
      groupBy: 'merchant',
      interval: 'week',
      filters: { accounts: [1, 2], categories: ['category:1', 'category:none'], merchant: 'Nori House', tag: 'trip' },
    })
    expect(params.toString()).toContain('account_id=1%2C2')
    expect(params.toString()).toContain('category_id=1')
    expect(params.get('uncategorized')).toBe('true')
    expect(params.get('merchant')).toBe('Nori House')
    expect(params.get('tag')).toBe('trip')
  })

  it('falls back to safe defaults for unknown values and keeps a trailing merchant space', () => {
    const view = readReportView(new URLSearchParams('tab=nope&chart=donut&group_by=tag&interval=hour&merchant=Space+Shop+'), SCOPE_PERSONAL)
    expect(view).toEqual({
      tab: 'cash-flow',
      chart: 'sankey',
      groupBy: 'category',
      interval: 'auto',
      filters: { accounts: [], categories: [], merchant: 'Space Shop ', tag: '' },
    })
    expect(readReportView(new URLSearchParams('chart=trend'), SCOPE_PERSONAL).chart).toBe('trend')
    expect(readReportView(new URLSearchParams('chart=trend'), SCOPE_HOUSEHOLD).chart).toBe('trend')
    // A chart belongs to its tab: switching tabs drops the old one.
    let params = writeReportChart(new URLSearchParams(''), 'trend', 'cash-flow')
    expect(params.get('chart')).toBe('trend')
    params = writeReportTab(params, 'spending')
    expect(params.get('chart')).toBeNull()
    expect(readReportView(params, SCOPE_PERSONAL).chart).toBe('donut')
    expect(writeReportChart(new URLSearchParams('chart=trend'), 'donut', 'spending').get('chart')).toBeNull()
    expect(writeReportChart(new URLSearchParams(''), 'sankey', 'cash-flow').get('chart')).toBeNull()
  })

  it('household ignores personal grouping and filters and sends categories only', () => {
    const params = new URLSearchParams('group_by=merchant&account_id=1&merchant=Nori+House&tag=trip&category_id=1&uncategorized=true')
    const view = readReportView(params, SCOPE_HOUSEHOLD)
    expect(view.groupBy).toBe('category')
    expect(view.filters).toEqual({ accounts: [], categories: ['category:1', 'category:none'], merchant: '', tag: '' })
    const query = buildReportQuery(periodOf({ key: 'month' }, '2026-12-27', null), view, SCOPE_HOUSEHOLD)
    expect(summaryRequestParams(query)).toEqual({
      from: '2026-12-01',
      to: '2026-12-28',
      interval: 'day',
      group_by: 'category',
      category_id: '1',
      uncategorized: 'true',
    })
  })

  it('ignores an address left over from the other book and tags Household addresses', () => {
    const personal = scopedReportParams(new URLSearchParams('category_id=1&merchant=Nori+House'), SCOPE_HOUSEHOLD)
    expect(personal.params.toString()).toBe('')
    expect(personal.stale).toBe(true)
    const household = scopedReportParams(new URLSearchParams('book=household&category_id=1'), SCOPE_HOUSEHOLD)
    expect(household.stale).toBe(false)
    expect(household.params.get('category_id')).toBe('1')
    expect(scopedReportParams(new URLSearchParams('book=household&period=1y'), SCOPE_PERSONAL).stale).toBe(true)
    expect(withReportScope(new URLSearchParams('period=3y'), SCOPE_HOUSEHOLD).toString()).toBe('period=3y&book=household')
    expect(withReportScope(new URLSearchParams('period=3y&book=household'), SCOPE_PERSONAL).toString()).toBe('period=3y')
  })

  it('removes one filter or clears all while keeping the other view settings', () => {
    let params = new URLSearchParams('tab=income&period=3y&account_id=1&category_id=1&merchant=Nori+House&tag=trip&interval=quarter')
    params = removeReportFilter(params, 'categories', SCOPE_PERSONAL)
    expect(params.get('category_id')).toBeNull()
    expect(params.get('account_id')).toBe('1')
    expect(params.get('merchant')).toBe('Nori House')
    expect(params.get('tab')).toBe('income')
    expect(params.get('interval')).toBe('quarter')
    params = clearReportFilters(params)
    expect(params.get('account_id')).toBeNull()
    expect(params.get('merchant')).toBeNull()
    expect(params.get('tag')).toBeNull()
    expect(params.get('period')).toBe('3y')
    expect(params.get('tab')).toBe('income')
  })
})

describe('Reports filters and query', () => {
  it('builds chips and counts each active dimension once', () => {
    const filters = { accounts: [1, 2], categories: ['category:1', 'category:2'], merchant: 'Nori House', tag: '' }
    expect(filterCount(filters)).toBe(3)
    expect(filterChips(filters, fx.reportOptions, SCOPE_PERSONAL).map((chip) => chip.text)).toEqual([
      'Account · Checking, Savings',
      'Category · Groceries, Dining',
      'Merchant · Nori House',
    ])
    expect(filterCount(EMPTY_REPORT_FILTERS)).toBe(0)
    expect(filterChips(EMPTY_REPORT_FILTERS, fx.reportOptions, SCOPE_PERSONAL)).toEqual([])
  })

  it('uses the period interval for Auto, a manual preference otherwise, and sends all filters', () => {
    const period = periodOf({ key: '3m' }, '2026-12-27', null)
    const auto = readReportView(new URLSearchParams('category_id=1,2&account_id=1&merchant=Nori+House&tag=trip'), SCOPE_PERSONAL)
    expect(requestedInterval(period, auto)).toBe('day')
    const query = buildReportQuery(period, auto, SCOPE_PERSONAL)
    expect(summaryRequestParams(query)).toEqual({
      from: '2026-09-27',
      to: '2026-12-28',
      interval: 'day',
      group_by: 'category',
      account_id: '1',
      category_id: '1,2',
      merchant: 'Nori House',
      tag: 'trip',
    })
    const manual = clientView('interval=day&group_by=account')
    expect(requestedInterval(period, manual)).toBe('day')
    expect(buildReportQuery(period, { ...manual, interval: 'quarter' }, SCOPE_PERSONAL).interval).toBe('quarter')
  })

  it('explains a coarser actual interval or one whole-range total', () => {
    expect(intervalNotice('day', 'day')).toBeNull()
    expect(intervalNotice('day', 'week')).toBe('Showing weekly to keep the full range.')
    expect(intervalNotice('month', 'quarter')).toBe('Showing quarterly to keep the full range.')
    expect(intervalNotice('day', 'total')).toBe('Showing the whole-range total because quarterly steps would be too many.')
  })
})

describe('Reports breakdown rows', () => {
  it('orders by the tab amount and shares only positive groups of complete totals', () => {
    const spending = breakdownRows(fx.reportSummary, 'spending')
    expect(spending.map((row) => row.name)).toEqual(['Groceries', 'Dining'])
    expect(spending.map((row) => row.share)).toEqual(['67%', '33%'])
    const income = breakdownRows(fx.reportSummary, 'income')
    expect(income.map((row) => row.name)).toEqual(['Salary'])
    expect(income[0].share).toBe('100%')
    const cash = breakdownRows(fx.reportSummary, 'cash-flow')
    expect(cash.map((row) => row.name)).toEqual(['Salary', 'Groceries', 'Dining'])
  })

  it('hides shares when a rate is missing or a refund makes a group non-positive', () => {
    const partial = { ...fx.reportSummary, complete: false, missing: [{ currency: 'EUR', income: '0', spending: '68', count: 1 }] }
    expect(breakdownRows(partial, 'spending').every((row) => row.share == null)).toBe(true)
    const refund = {
      ...fx.reportSummary,
      groups: [
        { key: 'category:1', id: 1, name: 'Shopping', income: '0', spending: '-370', income_complete: true, spending_complete: true },
        { key: 'category:2', id: 2, name: 'Dining', income: '0', spending: '100', income_complete: true, spending_complete: true },
      ],
    }
    const rows = breakdownRows(refund, 'spending')
    expect(rows.map((row) => [row.name, row.share])).toEqual([['Dining', '100%'], ['Shopping', null]])
  })
})

function clientView(query: string) {
  return readReportView(new URLSearchParams(query), SCOPE_PERSONAL)
}
