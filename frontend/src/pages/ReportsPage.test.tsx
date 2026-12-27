import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { expectHealthySmoke, renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import type { ReportGroupBy, ReportOptions, ReportSummary } from '../types/reports'
import { ReportsPage } from './ReportsPage'

// Every test runs on Dec 27, 2026.
beforeEach(() => {
  resetStores()
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 27, 12) })
})
afterEach(() => { vi.useRealTimers() })

const item = <T,>(data: T) => HttpResponse.json({ data })

type Queries = { options: URLSearchParams[]; summary: URLSearchParams[] }

// reportServer captures every Reports request and answers the summary with
// the requested range unless a test overrides the response.
function reportServer(respond?: (query: URLSearchParams) => ReportSummary | undefined): Queries {
  const queries: Queries = { options: [], summary: [] }
  server.use(
    http.get('*/reports/options', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.options.push(query)
      const options: ReportOptions = query.get('scope') === 'household'
        ? { ...fx.reportOptions, accounts: undefined, merchants: undefined, tags: undefined }
        : fx.reportOptions
      return item(options)
    }),
    http.get('*/reports/summary', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.summary.push(query)
      const custom = respond?.(query)
      if (custom) return item(custom)
      const summary: ReportSummary = {
        ...fx.reportSummary,
        from: query.get('from') ?? fx.reportSummary.from,
        to: query.get('to') ?? fx.reportSummary.to,
        every: (query.get('interval') ?? fx.reportSummary.every) as ReportSummary['every'],
        group_by: (query.get('group_by') ?? fx.reportSummary.group_by) as ReportGroupBy,
      }
      return item(summary)
    }),
  )
  return queries
}

async function choosePeriod(label: string) {
  fireEvent.click(screen.getByRole('button', { name: /^Report period: / }))
  const dialog = await screen.findByRole('dialog', { name: 'Report period' })
  fireEvent.click(within(dialog).getByRole('button', { name: label }))
}

const rangeSummary = (overrides: Partial<ReportSummary> = {}): ReportSummary => ({
  ...fx.reportSummary,
  ...overrides,
})

describe('ReportsPage period and layout', () => {
  it('defaults to Personal This month with the date pinned at the top', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />)
    expect(await screen.findByRole('heading', { name: 'Reports' })).toBeVisible()
    await waitFor(() => expect(queries.summary).toHaveLength(1))
    const query = queries.summary[0]
    expect(query.get('from')).toBe('2026-12-01')
    expect(query.get('to')).toBe('2026-12-28')
    expect(query.get('interval')).toBe('day')
    expect(query.get('group_by')).toBe('category')
    expect(query.get('scope')).toBeNull()
    expect(query.get('account_id')).toBeNull()
    expect(queries.options[0].get('scope')).toBeNull()

    const header = screen.getByRole('heading', { name: 'Reports' }).closest('header')!
    expect(header.className).toContain('sticky')
    expect(header.textContent!.replace(/\u00a0/g, ' ')).toContain('Dec 1 – Dec 27, 2026')
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Cash Flow' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'false')
    expect(screen.getByRole('tab', { name: 'Income' })).toHaveAttribute('aria-selected', 'false')
    expect(screen.getByLabelText('Interval')).toHaveValue('auto')
    expect(screen.getByLabelText('Group by')).toHaveValue('category')

    const totals = await screen.findByLabelText('Report totals')
    expect(totals).toHaveTextContent('Income$5,000.00')
    expect(totals).toHaveTextContent('Spending$3,000.00')
    expect(totals).toHaveTextContent('Net+$2,000.00')
    const table = screen.getByRole('table', { name: 'Cash flow by category' })
    expect(within(table).getByRole('row', { name: /Groceries/ })).toHaveTextContent('$2,000.00')
    expect(within(table).getByRole('row', { name: /Salary/ })).toHaveTextContent('$5,000.00')
    await expectHealthySmoke()
  })

  it('lists every preset and Custom, requesting the period.ts range for each', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />)
    await screen.findByLabelText('Report totals')

    fireEvent.click(screen.getByRole('button', { name: /^Report period: / }))
    const dialog = await screen.findByRole('dialog', { name: 'Report period' })
    for (const label of ['This month', 'Last month', '3M', '6M', '1Y', '3Y', 'All time', 'Custom']) {
      expect(within(dialog).getByRole('button', { name: label })).toBeVisible()
    }
    fireEvent.click(within(dialog).getByRole('button', { name: 'Last month' }))

    const cases = [
      { label: 'Last month', from: '2026-11-01', to: '2026-12-01', interval: 'day' },
      { label: '3M', from: '2026-09-27', to: '2026-12-28', interval: 'day' },
      { label: '6M', from: '2026-06-21', to: '2026-12-28', interval: 'week' },
      { label: '1Y', from: '2026-01-01', to: '2026-12-28', interval: 'month' },
      { label: '3Y', from: '2024-01-01', to: '2026-12-28', interval: 'quarter' },
      { label: 'All time', from: '2024-01-15', to: '2026-12-28', interval: 'quarter' },
    ]
    for (const [index, expected] of cases.entries()) {
      if (index > 0) await choosePeriod(expected.label)
      await waitFor(() => expect(queries.summary).toHaveLength(index + 2))
      const query = queries.summary.at(-1)!
      expect([query.get('from'), query.get('to'), query.get('interval')]).toEqual([expected.from, expected.to, expected.interval])
      expect(screen.getByRole('button', { name: `Report period: ${expected.label}` })).toBeVisible()
    }

    await choosePeriod('Custom')
    const custom = await screen.findByRole('dialog', { name: 'Custom period' })
    fireEvent.change(within(custom).getByLabelText('From'), { target: { value: '2026-10-05' } })
    fireEvent.change(within(custom).getByLabelText('To'), { target: { value: '2026-10-15' } })
    fireEvent.click(within(custom).getByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(queries.summary).toHaveLength(cases.length + 2))
    const customQuery = queries.summary.at(-1)!
    expect([customQuery.get('from'), customQuery.get('to'), customQuery.get('interval')]).toEqual(['2026-10-05', '2026-10-16', 'day'])
    expect(screen.getByRole('heading', { name: 'Reports' }).closest('header')!.textContent!.replace(/\u00a0/g, ' ')).toMatch(/Oct 5\s*–\s*Oct 15, 2026/)
  })

  it('keeps a manual Day through a coarser response, explains the actual interval, and restores Day on a shorter range', async () => {
    const queries = reportServer((query) => {
      const from = query.get('from')!
      const to = query.get('to')!
      const requested = query.get('interval')!
      const every = requested === 'day' && from === '2015-01-01' ? 'week' : requested
      return rangeSummary({ from, to, every: every as ReportSummary['every'], group_by: 'category' })
    })
    renderPage(<ReportsPage />, '/?period=custom&from=2015-01-01&to=2026-12-31&interval=day')
    expect(await screen.findByText('Showing weekly to keep the full range.')).toBeVisible()
    await waitFor(() => expect(queries.summary).toHaveLength(1))
    expect(queries.summary[0].get('from')).toBe('2015-01-01')
    expect(queries.summary[0].get('to')).toBe('2027-01-01')
    expect(queries.summary[0].get('interval')).toBe('day')
    expect(screen.getByLabelText('Interval')).toHaveValue('day')
    expect(screen.getByRole('heading', { name: 'Reports' }).closest('header')!.textContent!.replace(/\u00a0/g, ' ')).toMatch(/Jan 1, 2015\s*–\s*Dec 31, 2026/)

    // Shorten the range: the Day preference is kept and now fits.
    await choosePeriod('3M')
    await waitFor(() => expect(queries.summary).toHaveLength(2))
    expect(queries.summary[1].get('interval')).toBe('day')
    expect(queries.summary[1].get('from')).toBe('2026-09-27')
    expect(screen.getByLabelText('Interval')).toHaveValue('day')
    await waitFor(() => expect(screen.queryByText(/Showing weekly/)).toBeNull())

    // A new manual interval is sent as requested.
    fireEvent.change(screen.getByLabelText('Interval'), { target: { value: 'week' } })
    await waitFor(() => expect(queries.summary).toHaveLength(3))
    expect(queries.summary[2].get('interval')).toBe('week')
    expect(screen.getByLabelText('Interval')).toHaveValue('week')
  })

  it('marks one whole-range total when even quarterly is coarser', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!,
      to: query.get('to')!,
      every: 'total',
      group_by: 'category',
    }))
    renderPage(<ReportsPage />, '/?period=1y')
    expect(await screen.findByText('Showing the whole-range total because quarterly steps would be too many.')).toBeVisible()
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('$5,000.00')
    expect(screen.getByRole('table', { name: 'Cash flow by category' })).toBeInTheDocument()
  })
})

describe('ReportsPage filters and grouping', () => {
  it('multi-selects Account and Category, intersects Merchant and Tag, and removes one or all filters', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />)
    await screen.findByLabelText('Report totals')

    fireEvent.click(screen.getByRole('button', { name: /^Filters$/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Filters' })
    for (const name of ['Checking', 'Savings', 'Groceries', 'Dining', 'Salary', 'Uncategorized']) {
      expect(within(dialog).getByRole('checkbox', { name })).toBeVisible()
    }
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Checking' }))
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Savings' }))
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Groceries' }))
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Dining' }))
    fireEvent.change(within(dialog).getByLabelText('Merchant'), { target: { value: 'Nori House' } })
    fireEvent.change(within(dialog).getByLabelText('Tag'), { target: { value: 'trip' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Apply filters' }))

    await waitFor(() => expect(queries.summary).toHaveLength(2))
    const combined = queries.summary[1]
    expect(combined.get('account_id')).toBe('1,2')
    expect(combined.get('category_id')).toBe('1,2')
    expect(combined.get('uncategorized')).toBeNull()
    expect(combined.get('merchant')).toBe('Nori House')
    expect(combined.get('tag')).toBe('trip')
    expect(screen.getByText('Account · Checking, Savings')).toBeVisible()
    expect(screen.getByText('Category · Groceries, Dining')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Filters · 4' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Remove Category · Groceries, Dining' }))
    await waitFor(() => expect(queries.summary).toHaveLength(3))
    const withoutCategory = queries.summary[2]
    expect(withoutCategory.get('category_id')).toBeNull()
    expect(withoutCategory.get('account_id')).toBe('1,2')
    expect(withoutCategory.get('merchant')).toBe('Nori House')
    expect(withoutCategory.get('tag')).toBe('trip')
    expect(screen.queryByText('Category · Groceries, Dining')).toBeNull()
    expect(screen.getByRole('button', { name: 'Filters · 3' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    await waitFor(() => expect(queries.summary).toHaveLength(4))
    const cleared = queries.summary[3]
    for (const name of ['account_id', 'category_id', 'uncategorized', 'merchant', 'tag']) {
      expect(cleared.get(name)).toBeNull()
    }
    expect(screen.queryByRole('button', { name: /^Remove / })).toBeNull()
    expect(screen.getByRole('button', { name: 'Filters' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Filters' }))
    const again = await screen.findByRole('dialog', { name: 'Filters' })
    fireEvent.click(within(again).getByRole('checkbox', { name: 'Uncategorized' }))
    fireEvent.click(within(again).getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary).toHaveLength(5))
    expect(queries.summary[4].get('uncategorized')).toBe('true')
    expect(queries.summary[4].get('category_id')).toBeNull()
    expect(screen.getByText('Category · Uncategorized')).toBeVisible()
  })

  it('groups Personal reports by Category, Merchant or Account', async () => {
    const queries = reportServer((query) => {
      const from = query.get('from')!
      const to = query.get('to')!
      const groupBy = (query.get('group_by') ?? 'category') as ReportGroupBy
      if (groupBy === 'merchant') {
        return rangeSummary({
          from, to, every: 'day', group_by: 'merchant',
          groups: [{ key: 'merchant:Green Market', name: 'Green Market', income: '0', spending: '3000', income_complete: true, spending_complete: true, count: 3 }],
        })
      }
      if (groupBy === 'account') {
        return rangeSummary({
          from, to, every: 'day', group_by: 'account',
          groups: [{ key: 'account:1', name: 'Checking', income: '0', spending: '3000', income_complete: true, spending_complete: true, count: 3 }],
        })
      }
      return undefined
    })
    renderPage(<ReportsPage />)
    expect(await screen.findByRole('table', { name: 'Cash flow by category' })).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'merchant' } })
    await waitFor(() => expect(queries.summary).toHaveLength(2))
    expect(queries.summary[1].get('group_by')).toBe('merchant')
    const merchantTable = await screen.findByRole('table', { name: 'Cash flow by merchant' })
    expect(within(merchantTable).getByRole('row', { name: /Green Market/ })).toBeVisible()

    fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'account' } })
    await waitFor(() => expect(queries.summary).toHaveLength(3))
    expect(queries.summary[2].get('group_by')).toBe('account')
    const accountTable = await screen.findByRole('table', { name: 'Cash flow by account' })
    expect(within(accountTable).getByRole('row', { name: /Checking/ })).toBeVisible()
  })

  it('keeps the same shared filters when switching tabs', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />, '/?category_id=1&merchant=Nori+House&tab=spending')
    const spendingTable = await screen.findByRole('table', { name: 'Spending by category' })
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(within(spendingTable).queryByRole('row', { name: /Salary/ })).toBeNull()
    expect(queries.summary[0].get('category_id')).toBe('1')
    expect(queries.summary[0].get('merchant')).toBe('Nori House')

    fireEvent.click(screen.getByRole('tab', { name: 'Income' }))
    expect(screen.getByRole('tab', { name: 'Income' })).toHaveAttribute('aria-selected', 'true')
    const incomeTable = await screen.findByRole('table', { name: 'Income by category' })
    expect(within(incomeTable).getByRole('row', { name: /Salary/ })).toBeVisible()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()

    fireEvent.click(screen.getByRole('tab', { name: 'Cash Flow' }))
    expect(screen.getByRole('tab', { name: 'Cash Flow' })).toHaveAttribute('aria-selected', 'true')
    expect(await screen.findByRole('table', { name: 'Cash flow by category' })).toBeInTheDocument()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(queries.summary).toHaveLength(1)
    expect(queries.summary.every((query) => query.get('category_id') === '1' && query.get('merchant') === 'Nori House')).toBe(true)
  })

  it('restores the view and filters from the address', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />, '/?period=3y&tab=income&group_by=account&interval=quarter&category_id=1&uncategorized=true&account_id=2&merchant=Nori+House&tag=trip')
    await screen.findByRole('table', { name: 'Income by account' })
    const query = queries.summary[0]
    expect(query.get('from')).toBe('2024-01-01')
    expect(query.get('to')).toBe('2026-12-28')
    expect(query.get('interval')).toBe('quarter')
    expect(query.get('group_by')).toBe('account')
    expect(query.get('account_id')).toBe('2')
    expect(query.get('category_id')).toBe('1')
    expect(query.get('uncategorized')).toBe('true')
    expect(query.get('merchant')).toBe('Nori House')
    expect(query.get('tag')).toBe('trip')
    expect(screen.getByRole('button', { name: 'Report period: 3Y' })).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Income' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByLabelText('Group by')).toHaveValue('account')
    expect(screen.getByLabelText('Interval')).toHaveValue('quarter')
    expect(screen.getByText('Account · Savings')).toBeVisible()
    expect(screen.getByText('Category · Groceries, Uncategorized')).toBeVisible()
  })
})

describe('ReportsPage book switch', () => {
  it('clears old conditions and results on switch and keeps Household category-only', async () => {
    const queries = reportServer((query) => {
      const from = query.get('from')!
      const to = query.get('to')!
      if (query.get('scope') === 'household') {
        return rangeSummary({
          from, to, every: 'day', group_by: 'category', count: undefined, missing: undefined,
          history_from: '2026-12-01', flows_from: '2026-12-01',
          groups: [{ key: 'category:1', id: 1, name: 'Shared Unique', color: '#6c9cf3', income: '0', spending: '865', income_complete: true, spending_complete: true }],
        })
      }
      return rangeSummary({
        from, to, every: 'week', group_by: (query.get('group_by') ?? 'category') as ReportGroupBy,
        groups: [{ key: 'merchant:Personal Unique', name: 'Personal Unique', income: '0', spending: '1500', income_complete: true, spending_complete: true, count: 2 }],
      })
    })
    renderPage(<ReportsPage />, '/?period=1y&tab=spending&group_by=merchant&interval=day&category_id=1&merchant=Nori+House&account_id=1&tag=trip')
    expect(await screen.findByRole('table', { name: 'Spending by merchant' })).toBeInTheDocument()
    expect(screen.getByText('Personal Unique')).toBeVisible()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(queries.summary[0].get('account_id')).toBe('1')
    expect(queries.summary[0].get('merchant')).toBe('Nori House')

    act(() => setHouseholdScope(1))

    // The old book's conditions and figures disappear immediately.
    expect(screen.queryByText('Personal Unique')).toBeNull()
    expect(screen.queryByText('Category · Groceries')).toBeNull()
    expect(screen.queryByText('Merchant · Nori House')).toBeNull()

    const householdTable = await screen.findByRole('table', { name: 'Cash flow by category' })
    expect(within(householdTable).getByRole('row', { name: /Shared Unique/ })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()
    expect(screen.queryByLabelText('Group by')).toBeNull()
    expect(screen.getByText('By category')).toBeVisible()
    expect(screen.getByText('Shared accounts only · Balance-only accounts are excluded.')).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Cash Flow' })).toHaveAttribute('aria-selected', 'true')

    const householdRequests = queries.summary.filter((query) => query.get('scope') === 'household')
    expect(householdRequests).toHaveLength(1)
    const household = householdRequests[0]
    expect(household.get('from')).toBe('2026-12-01')
    expect(household.get('to')).toBe('2026-12-28')
    expect(household.get('interval')).toBe('day')
    expect(household.get('group_by')).toBe('category')
    for (const name of ['account_id', 'category_id', 'uncategorized', 'merchant', 'tag']) {
      expect(household.get(name)).toBeNull()
    }
    expect(queries.options.some((query) => query.get('scope') === 'household')).toBe(true)

    // Household filters offer categories only.
    fireEvent.click(screen.getByRole('button', { name: 'Filters' }))
    const filters = await screen.findByRole('dialog', { name: 'Filters' })
    expect(within(filters).queryByText('Account')).toBeNull()
    expect(within(filters).queryByLabelText('Merchant')).toBeNull()
    expect(within(filters).queryByLabelText('Tag')).toBeNull()
    expect(within(filters).getByRole('checkbox', { name: 'Groceries' })).toBeVisible()
    fireEvent.click(within(filters).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'Filters' })).toBeNull()
  })

  it('restores a Household address marked for the household book', async () => {
    setHouseholdScope(1)
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category',
      count: undefined, missing: undefined, history_from: '2026-12-01', flows_from: '2026-12-01',
    }))
    renderPage(<ReportsPage />, '/?book=household&tab=spending&category_id=1')
    expect(await screen.findByRole('table', { name: 'Spending by category' })).toBeInTheDocument()
    const query = queries.summary[0]
    expect(query.get('scope')).toBe('household')
    expect(query.get('category_id')).toBe('1')
    expect(query.get('from')).toBe('2026-12-01')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
  })
})

describe('ReportsPage empty and partial states', () => {
  it('explains no matching spending with filters and clears them to recover', async () => {
    const queries = reportServer((query) => {
      if (query.get('merchant') === 'Nori House') {
        return rangeSummary({
          from: query.get('from')!, to: query.get('to')!, income: '0', spending: '0', net: '0', count: 0,
          groups: [], trend: [], missing: [], complete: true,
        })
      }
      return undefined
    })
    renderPage(<ReportsPage />, '/?tab=spending&merchant=Nori+House')
    expect(await screen.findByRole('heading', { name: 'No matching spending' })).toBeVisible()
    expect(screen.getByText('Try another date range or clear your filters.')).toBeVisible()
    expect(screen.queryByLabelText('Report totals')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => expect(queries.summary).toHaveLength(2))
    expect(queries.summary[1].get('merchant')).toBeNull()
    expect(await screen.findByRole('table', { name: 'Spending by category' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'No matching spending' })).toBeNull()
  })

  it('explains no matches without filters and shows the Household no-shared-flows state', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, income: '0', spending: '0', net: '0', count: 0,
      groups: [], trend: [], missing: [], complete: true,
    }))
    renderPage(<ReportsPage />, '/?period=last-month')
    expect(await screen.findByRole('heading', { name: 'No matching transactions' })).toBeVisible()
    expect(screen.getByText('Try another date range.')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Clear filters' })).toBeNull()
  })

  it('says No shared transactions instead of zero for a balance-only Household', async () => {
    setHouseholdScope(1)
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category',
      income: '0', spending: '0', net: '0', count: undefined, missing: undefined,
      history_from: null, flows_from: null, groups: [], trend: [],
    }))
    renderPage(<ReportsPage />)
    expect(await screen.findByRole('heading', { name: 'No shared transactions' })).toBeVisible()
    expect(screen.getByText('Balances alone cannot show cash flow.')).toBeVisible()
    expect(screen.getByText('Shared accounts only · Balance-only accounts are excluded.')).toBeVisible()
    expect(screen.queryByLabelText('Report totals')).toBeNull()
    expect(screen.queryByText(/\$0/)).toBeNull()
  })

  it('shows the covered start date when the chosen range starts before history', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'quarter', group_by: 'category',
      history_from: '2024-01-10', flows_from: '2024-01-15',
    }))
    renderPage(<ReportsPage />, '/?period=3y')
    const history = await screen.findByText(/History starts/)
    expect(history).toHaveTextContent('History starts Jan 15, 2024.')
    expect(screen.getByText(/Ledger history starts/)).toHaveTextContent('Ledger history starts Jan 10, 2024.')
    expect(await screen.findByRole('table', { name: 'Cash flow by category' })).toBeInTheDocument()
  })

  it('shows the covered start date on an empty range that ends before the first flow', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month', group_by: 'category',
      income: '0', spending: '0', net: '0', count: 0, groups: [], trend: [], missing: [], complete: true,
      history_from: '2024-05-01', flows_from: '2024-05-06',
    }))
    renderPage(<ReportsPage />, '/?period=custom&from=2024-01-01&to=2024-03-31')
    expect(await screen.findByRole('heading', { name: 'No matching transactions' })).toBeVisible()
    expect(screen.getByText(/History starts/)).toHaveTextContent('History starts May 6, 2024.')
    expect(screen.getByText(/Ledger history starts/)).toHaveTextContent('Ledger history starts May 1, 2024.')
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('treats a tab with only the other direction as no match, with and without filters', async () => {
    const salaryOnly = (query: URLSearchParams) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, income: '5000', spending: '0', net: '5000', count: 1,
      groups: [fx.reportSummary.groups[2]],
    })
    const queries = reportServer((query) => query.get('category_id') === '3' ? salaryOnly(query) : undefined)
    const { unmount } = renderPage(<ReportsPage />, '/?tab=spending&category_id=3')
    expect(await screen.findByRole('heading', { name: 'No matching spending' })).toBeVisible()
    expect(screen.getByText('Try another date range or clear your filters.')).toBeVisible()
    expect(screen.queryByRole('table')).toBeNull()
    expect(screen.queryByLabelText('Report totals')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => expect(queries.summary).toHaveLength(2))
    expect(queries.summary[1].get('category_id')).toBeNull()
    expect(await screen.findByRole('table', { name: 'Spending by category' })).toBeInTheDocument()
    unmount()

    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, income: '0', spending: '3000', net: '-3000', count: 3,
      groups: fx.reportSummary.groups.slice(0, 2),
    }))
    renderPage(<ReportsPage />, '/?tab=income')
    expect(await screen.findByRole('heading', { name: 'No matching income' })).toBeVisible()
    expect(screen.getByText('Try another date range.')).toBeVisible()
    expect(screen.queryByRole('table')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Clear filters' })).toBeNull()
  })

  it('shows shares for complete totals and hides them plus lists original currency when a rate is missing', async () => {
    reportServer()
    const { unmount } = renderPage(<ReportsPage />, '/?tab=spending')
    const completeTable = await screen.findByRole('table', { name: 'Spending by category' })
    expect(within(completeTable).getByRole('columnheader', { name: 'Share' })).toBeVisible()
    expect(within(completeTable).getByRole('row', { name: /Groceries/ })).toHaveTextContent('67%')
    expect(within(completeTable).getByRole('row', { name: /Dining/ })).toHaveTextContent('33%')
    unmount()

    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, complete: false, spending_complete: false,
      missing: [{ currency: 'EUR', income: '0', spending: '68', count: 1 }],
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const table = await screen.findByRole('table', { name: 'Spending by category' })
    expect(screen.getByText('Partial')).toBeVisible()
    expect(screen.getByText('No exchange rate for 1 transaction.')).toBeVisible()
    const excluded = screen.getByLabelText('Excluded original amounts')
    expect(excluded).toHaveTextContent('EUR')
    expect(excluded).toHaveTextContent('€68.00')
    expect(within(table).queryByRole('columnheader', { name: 'Share' })).toBeNull()
    expect(within(table).queryByText(/%/)).toBeNull()
    expect(screen.queryByText(/%/)).toBeNull()
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('$5,000.00')
  })

  it('marks a shared summary partial without exposing original currency', async () => {
    setHouseholdScope(1)
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category',
      complete: false, spending_complete: false, count: undefined, missing: undefined,
      history_from: '2026-12-01', flows_from: '2026-12-01',
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    expect(await screen.findByText('Partial')).toBeVisible()
    expect(screen.getByText('Totals leave out transactions without an exchange rate on their date.')).toBeVisible()
    expect(screen.queryByText('EUR')).toBeNull()
    expect(screen.queryByText(/€/)).toBeNull()
    expect(screen.queryByLabelText('Excluded original amounts')).toBeNull()
  })

  it('offers Retry when the summary or options fail and recovers', async () => {
    let summaryCalls = 0
    reportServer()
    server.use(http.get('*/reports/summary', ({ request }) => {
      summaryCalls++
      if (summaryCalls === 1) return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
      const query = new URL(request.url).searchParams
      return item(rangeSummary({
        from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category',
      }))
    }))
    const first = renderPage(<ReportsPage />)
    expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t load reports for Dec 1 – Dec 27, 2026.')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('$5,000.00')
    expect(summaryCalls).toBe(2)
    expect(screen.queryByRole('alert')).toBeNull()
    first.unmount()

    let optionCalls = 0
    reportServer()
    server.use(http.get('*/reports/options', () => {
      optionCalls++
      if (optionCalls === 1) return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
      return item(fx.reportOptions)
    }))
    renderPage(<ReportsPage />)
    expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t load report filters.')
    expect(screen.getByRole('button', { name: 'Filters' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(optionCalls).toBe(2))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Filters' })).toBeEnabled())
    expect(screen.queryByRole('alert')).toBeNull()
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('$5,000.00')
  })

  it('does not bring back an old failure after another range succeeds and the failed one loads again', async () => {
    let decemberCalls = 0
    reportServer()
    server.use(http.get('*/reports/summary', ({ request }) => {
      const query = new URL(request.url).searchParams
      if (query.get('from') === '2026-12-01') {
        decemberCalls++
        if (decemberCalls === 1) return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
      }
      return item(rangeSummary({
        from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category',
      }))
    }))
    renderPage(<ReportsPage />)
    expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t load reports for Dec 1 – Dec 27, 2026.')
    await choosePeriod('Last month')
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('$5,000.00')
    await choosePeriod('This month')
    await waitFor(() => expect(decemberCalls).toBe(2))
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('$5,000.00')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByText(/Couldn’t load reports/)).toBeNull()
  })
})
