import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Link, Outlet, RouterProvider, createMemoryRouter, useNavigate } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { expectHealthySmoke, renderPage, resetStores, signInAs, setHouseholdScope } from '../test/testUtils'
import { keepSharedTime, keepView } from '../lib/keptViews'
import { emptyReadCache } from '../lib/readCache'
import { useScopeStore } from '../store/scopeStore'
import { backendReportsFor, createBackendReport } from '../test/accountBackend'
import type { ReportGroup, ReportGroupBy, ReportOptions, ReportSummary, ReportTrendBucket } from '../types/reports'
import type { Category } from '../types/category'
import type { Transaction, TransactionSplit } from '../types/transaction'
import { ReportsPage } from './ReportsPage'

// Every test runs on Dec 27, 2026.
beforeEach(() => {
  resetStores()
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 27, 12) })
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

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
      return item(fx.reportOptions)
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

// renderBooks opens Reports in Personal and returns the way to either book, as
// the book switch leads there.
function renderBooks(search: string) {
  // The page stays mounted across a switch, as in AppShell.
  const router = createMemoryRouter([{ path: '*', element: <ReportsPage /> }], { initialEntries: [`/reports${search}`] })
  const view = render(<RouterProvider router={router} />)
  const switchTo = (book: 'personal' | 'household') => act(async () => {
    if (book === 'household') setHouseholdScope(1)
    else useScopeStore.setState({ active: 'personal', preferred: 'personal' })
    const path = book === 'household' ? '/h/reports' : '/reports'
    await router.navigate(`${path}${router.state.location.search}`)
  })
  return { ...view, switchTo }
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

const reportGroup = (key: string, name: string, income: string, spending: string, color?: string, count = 1): ReportGroup => ({
  key, id: null, name, ...(color ? { color } : {}), income, spending,
  income_complete: true, spending_complete: true, count,
})

const monthBucket = (month: number, income: string, spending: string, complete = true): ReportTrendBucket => {
  const mm = String(month).padStart(2, '0')
  const to = month === 12 ? '2026-12-28' : `2026-${String(month + 1).padStart(2, '0')}-01`
  return {
    from: `2026-${mm}-01`, to, income, spending,
    net: String(Number(income) - Number(spending)),
    income_complete: complete, spending_complete: complete, parts: [],
  }
}

const yearTrend = (override?: (month: number) => [string, string]): ReportTrendBucket[] =>
  Array.from({ length: 12 }, (_, i) => {
    const [income, spending] = override?.(i + 1) ?? ['1000', '500']
    return monthBucket(i + 1, income, spending)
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
    expect(totals).toHaveTextContent('Savings rate40.0%')
    const income = screen.getByRole('region', { name: 'Income by category' })
    expect(within(income).getByRole('button', { name: 'Salary $5,000.00 in income' })).toBeVisible()
    const spending = screen.getByRole('region', { name: 'Spending by category' })
    expect(within(spending).getByRole('button', { name: 'Groceries $2,000.00 in spending' })).toBeVisible()
    expect(within(spending).getByRole('button', { name: 'Dining $1,000.00 in spending' })).toBeVisible()
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Net · +$2,000.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('4 transactions · Tap to inspect')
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
    expect(screen.getByRole('region', { name: 'Income by category' })).toBeInTheDocument()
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
          from, to, every: 'day', group_by: 'merchant', income: '0', spending: '3000', net: '-3000',
          groups: [{ key: 'merchant:Green Market', name: 'Green Market', income: '0', spending: '3000', income_complete: true, spending_complete: true, count: 3 }],
        })
      }
      if (groupBy === 'account') {
        return rangeSummary({
          from, to, every: 'day', group_by: 'account', income: '0', spending: '3000', net: '-3000',
          groups: [{ key: 'account:1', name: 'Checking', income: '0', spending: '3000', income_complete: true, spending_complete: true, count: 3 }],
        })
      }
      return undefined
    })
    renderPage(<ReportsPage />)
    expect(await screen.findByRole('region', { name: 'Spending by category' })).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'merchant' } })
    await waitFor(() => expect(queries.summary).toHaveLength(2))
    expect(queries.summary[1].get('group_by')).toBe('merchant')
    const merchantSide = await screen.findByRole('region', { name: 'Spending by merchant' })
    expect(within(merchantSide).getByRole('button', { name: /Green Market/ })).toBeVisible()

    fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'account' } })
    await waitFor(() => expect(queries.summary).toHaveLength(3))
    expect(queries.summary[2].get('group_by')).toBe('account')
    const accountSide = await screen.findByRole('region', { name: 'Spending by account' })
    expect(within(accountSide).getByRole('button', { name: /Checking/ })).toBeVisible()
  })

  it('keeps the same shared filters when switching tabs', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />, '/?category_id=1&merchant=Nori+House&tab=spending')
    const spendingReport = await screen.findByRole('region', { name: 'Spending report' })
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(within(spendingReport).getByRole('button', { name: 'Groceries $2,000.00 in spending' })).toBeVisible()
    expect(within(spendingReport).queryByText('Salary')).toBeNull()
    expect(queries.summary[0].get('category_id')).toBe('1')
    expect(queries.summary[0].get('merchant')).toBe('Nori House')

    fireEvent.click(screen.getByRole('tab', { name: 'Income' }))
    expect(screen.getByRole('tab', { name: 'Income' })).toHaveAttribute('aria-selected', 'true')
    const incomeReport = await screen.findByRole('region', { name: 'Income report' })
    expect(within(incomeReport).getByRole('button', { name: 'Salary $5,000.00 in income' })).toBeVisible()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()

    fireEvent.click(screen.getByRole('tab', { name: 'Cash Flow' }))
    expect(screen.getByRole('tab', { name: 'Cash Flow' })).toHaveAttribute('aria-selected', 'true')
    expect(await screen.findByRole('region', { name: 'Spending by category' })).toBeInTheDocument()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(queries.summary).toHaveLength(1)
    expect(queries.summary.every((query) => query.get('category_id') === '1' && query.get('merchant') === 'Nori House')).toBe(true)
  })

  it('restores the view and filters from the address', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />, '/?period=3y&tab=income&group_by=account&interval=quarter&category_id=1&uncategorized=true&account_id=2&merchant=Nori+House&tag=trip')
    const incomeReport = await screen.findByRole('region', { name: 'Income report' })
    expect(within(incomeReport).getByRole('button', { name: 'Salary $5,000.00 in income' })).toBeVisible()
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
  it('keeps time, view and shared filters on switch and drops only the other book’s account filter', async () => {
    const queries = reportServer((query) => {
      const from = query.get('from')!
      const to = query.get('to')!
      const group_by = (query.get('group_by') ?? 'category') as ReportGroupBy
      if (query.get('scope') === 'household') {
        return rangeSummary({
          from, to, every: 'day', group_by, count: undefined, missing: undefined,
          income: '0', spending: '865', net: '-865',
          history_from: '2026-12-01', flows_from: '2026-12-01',
          groups: [{ key: 'merchant:Shared Unique', id: null, name: 'Shared Unique', income: '0', spending: '865', income_complete: true, spending_complete: true, count: 1 }],
        })
      }
      return rangeSummary({
        from, to, every: 'week', group_by,
        groups: [{ key: 'merchant:Personal Unique', name: 'Personal Unique', income: '0', spending: '1500', income_complete: true, spending_complete: true, count: 2 }],
      })
    })
    const { switchTo } = renderBooks('?period=1y&tab=spending&group_by=merchant&interval=day&category_id=1&merchant=Nori+House&account_id=1&tag=trip')
    const personalReport = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(personalReport).getByRole('button', { name: 'Personal Unique $1,500.00 in spending' })).toBeVisible()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    expect(screen.getByText('Account · Checking')).toBeVisible()
    expect(queries.summary[0].get('account_id')).toBe('1')
    expect(queries.summary[0].get('merchant')).toBe('Nori House')

    await switchTo('household')

    // The old book's figures and account filter disappear immediately; time,
    // tab, grouping and filters both books have stay.
    expect(screen.queryByText('Personal Unique')).toBeNull()
    expect(screen.queryByText('Account · Checking')).toBeNull()
    const householdSide = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(householdSide).getAllByRole('button', { name: /Shared Unique/ }).length).toBeGreaterThan(0)
    expect(householdSide).toHaveTextContent('$865.00')
    expect(screen.queryByText('Personal Unique')).toBeNull()
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByLabelText('Group by')).toHaveValue('merchant')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    expect(screen.getByText('Shared accounts only · Every shared account counts. Other members’ transactions are listed only from fully visible accounts.')).toBeVisible()

    const householdRequests = queries.summary.filter((query) => query.get('scope') === 'household')
    expect(householdRequests).toHaveLength(1)
    const household = householdRequests[0]
    expect(household.get('from')).toBe('2026-01-01')
    expect(household.get('to')).toBe('2026-12-28')
    expect(household.get('interval')).toBe('day')
    expect(household.get('group_by')).toBe('merchant')
    expect(household.get('account_id')).toBeNull()
    expect(household.get('uncategorized')).toBeNull()
    expect(household.get('category_id')).toBe('1')
    expect(household.get('merchant')).toBe('Nori House')
    expect(household.get('tag')).toBe('trip')
    expect(queries.options.some((query) => query.get('scope') === 'household')).toBe(true)

    // Switching back does not bring the Personal account filter back.
    await switchTo('personal')
    await screen.findByRole('region', { name: 'Spending report' })
    const backPersonal = queries.summary.at(-1)!
    expect(backPersonal.get('scope')).toBeNull()
    expect(backPersonal.get('account_id')).toBeNull()
    expect(backPersonal.get('category_id')).toBe('1')
    expect(backPersonal.get('merchant')).toBe('Nori House')
    expect(backPersonal.get('tag')).toBe('trip')
    expect(backPersonal.get('group_by')).toBe('merchant')
    expect(backPersonal.get('from')).toBe('2026-01-01')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.queryByText('Account · Checking')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    const filters = await screen.findByRole('dialog', { name: 'Filters' })
    expect(within(filters).getByText('Account')).toBeVisible()
    expect(within(filters).getByLabelText('Merchant')).toBeVisible()
    expect(within(filters).getByLabelText('Tag')).toBeVisible()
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
    renderPage(<ReportsPage />, '/?tab=spending&category_id=1')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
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
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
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
    expect(screen.getByText('Shared accounts only · Every shared account counts. Other members’ transactions are listed only from fully visible accounts.')).toBeVisible()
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
    expect(await screen.findByRole('region', { name: 'Income by category' })).toBeInTheDocument()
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
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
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
    const completeReport = await screen.findByRole('region', { name: 'Spending report' })
    const ranking = within(completeReport).getByRole('list', { name: 'Spending ranking' })
    expect(within(ranking).getByRole('button', { name: 'Groceries $2,000.00 in spending' })).toHaveTextContent('67%')
    expect(within(ranking).getByRole('button', { name: 'Dining $1,000.00 in spending' })).toHaveTextContent('33%')
    unmount()

    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, complete: false, spending_complete: false,
      missing: [{ currency: 'EUR', income: '0', spending: '68', count: 1 }],
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const partialReport = await screen.findByRole('region', { name: 'Spending report' })
    expect(screen.getByTitle('Partial totals. Some transactions had no exchange rate on their date.')).toBeVisible()
    expect(screen.getByText('No exchange rate for 1 transaction.')).toBeVisible()
    const excluded = screen.getByLabelText('Excluded original amounts')
    expect(excluded).toHaveTextContent('EUR')
    expect(excluded).toHaveTextContent('€68.00')
    expect(within(partialReport).getByText('Shares need all exchange rates. Showing signed amounts instead.')).toBeVisible()
    expect(within(partialReport).queryByText(/%/)).toBeNull()
    expect(within(partialReport).getByRole('list', { name: 'Spending ranking' })).toBeVisible()
    expect(screen.queryByText(/%/)).toBeNull()
    expect(partialReport).toHaveTextContent('$3,000.00')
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
    emptyReadCache()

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

describe('ReportsPage Cash Flow', () => {
  it('shows the December sample figures, Savings rate, Sankey nodes and selection details before any drill-down', async () => {
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, income: '8600', spending: '5320', net: '3280', count: 17,
      groups: [
        reportGroup('category:1', 'Salary', '6800', '0', '#20b59b'),
        reportGroup('category:2', 'Freelance', '1500', '0'),
        reportGroup('category:3', 'Dividends', '300', '0'),
        reportGroup('category:4', 'Housing', '0', '2600', '#6856e8'),
        reportGroup('category:5', 'Groceries', '0', '960', '#6c9cf3', 3),
        reportGroup('category:6', 'Dining', '0', '560', '#ffac5b'),
        reportGroup('category:7', 'Transport', '0', '480'),
        reportGroup('category:8', 'Shopping', '0', '420'),
        reportGroup('category:9', 'Utilities', '0', '300'),
      ],
    }))
    renderPage(<ReportsPage />)
    const totals = await screen.findByLabelText('Report totals')
    expect(totals).toHaveTextContent('Income$8,600.00')
    expect(totals).toHaveTextContent('Spending$5,320.00')
    expect(totals).toHaveTextContent('Net+$3,280.00')
    expect(totals).toHaveTextContent('Savings rate38.1%')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Net · +$3,280.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('17 transactions · Tap to inspect')

    expect(screen.getByRole('button', { name: 'Salary $6,800.00, income' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Net left $3,280.00, net' })).toBeVisible()
    expect(screen.queryByRole('button', { name: /Shortfall/ })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Salary $6,800.00, income' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Salary · $6,800.00')
    expect(screen.getByLabelText('Selection details')).not.toHaveTextContent(/transaction/)
    fireEvent.click(screen.getByRole('button', { name: 'Clear selection' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Net · +$3,280.00')

    const spending = screen.getByRole('region', { name: 'Spending by category' })
    fireEvent.click(within(spending).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Groceries · $960.00')
    expect(screen.getByLabelText('Selection details')).not.toHaveTextContent(/transaction/)
    expect(screen.getByRole('button', { name: 'Groceries $960.00, spending' })).toHaveAttribute('aria-pressed', 'true')
    expect(queries.summary).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: 'Clear selection' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Net · +$3,280.00')
  })

  it('shows Shortfall and a negative Savings rate for an overspent month without adding income', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, income: '7788', spending: '9266', net: '-1478', count: 12,
      groups: [
        reportGroup('category:1', 'Salary', '7788', '0'),
        reportGroup('category:2', 'Travel', '0', '9000'),
        reportGroup('category:3', 'Dining', '0', '266'),
      ],
    }))
    renderPage(<ReportsPage />)
    const totals = await screen.findByLabelText('Report totals')
    expect(totals).toHaveTextContent('Income$7,788.00')
    expect(totals).toHaveTextContent('Spending$9,266.00')
    expect(totals).toHaveTextContent('Net−$1,478.00')
    expect(totals).toHaveTextContent('Savings rate−19.0%')
    expect(screen.getByRole('button', { name: 'Salary $7,788.00, income' })).toBeVisible()
    expect(screen.queryByRole('button', { name: /Net left/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Shortfall $1,478.00, net' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shortfall · −$1,478.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('12 transactions')
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Income$7,788.00')
  })

  it('warns when Cash Flow income includes uncategorized deposits', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!,
      income: '3404', spending: '0', net: '3404', count: 2,
      groups: [
        reportGroup('category:3', 'Salary', '2554', '0', '#20b59b'),
        reportGroup('category:none', 'Uncategorized', '850', '0', '#8395ac'),
      ],
    }))
    renderPage(<ReportsPage />, '/?period=custom&from=2026-07-01&to=2026-07-31')
    await screen.findByRole('region', { name: 'Cash flow report' })
    const note = await screen.findByText((_, element) =>
      element?.tagName === 'P' && (element.textContent ?? '').includes('uncategorized deposits'))
    expect(note).toHaveTextContent(
      'Income includes $850.00 in uncategorized deposits. A transfer could overstate your savings.',
    )
  })

  it('keeps a net refund on the left and lists its negative amount on Spending', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, income: '5000', spending: '4404', net: '596', count: 8,
      groups: [
        reportGroup('category:1', 'Salary', '5000', '0'),
        reportGroup('category:2', 'Groceries', '0', '4774', '#6c9cf3'),
        reportGroup('category:3', 'Shopping', '0', '-370', '#df79a1'),
      ],
    }))
    renderPage(<ReportsPage />)
    const totals = await screen.findByLabelText('Report totals')
    expect(totals).toHaveTextContent('Income$5,000.00')
    expect(totals).toHaveTextContent('Spending$4,404.00')
    expect(totals).toHaveTextContent('Net+$596.00')
    expect(totals).toHaveTextContent('Savings rate11.9%')
    expect(screen.getByRole('button', { name: 'Shopping refunds $370.00, spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Net left $596.00, net' })).toBeVisible()
    const spending = screen.getByRole('region', { name: 'Spending by category' })
    expect(within(spending).getByRole('button', { name: 'Groceries $4,774.00 in spending' })).toBeVisible()
    expect(within(spending).getByRole('button', { name: 'Shopping −$370.00 in spending' })).toBeVisible()
    fireEvent.click(within(spending).getByRole('button', { name: 'Shopping −$370.00 in spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shopping · −$370.00')
    expect(screen.getByLabelText('Selection details')).not.toHaveTextContent(/transaction/)
    fireEvent.click(screen.getByRole('button', { name: 'Shopping refunds $370.00, spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shopping refunds · −$370.00')
    expect(screen.getByLabelText('Selection details')).not.toHaveTextContent(/transaction/)
  })

  it('keeps Cash Flow selection, amount and Transactions in step for a mixed-direction account', async () => {
    const detailQueries: URLSearchParams[] = []
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'account',
      income: '8000', spending: '4404', net: '3596', count: 42,
      groups: [reportGroup('account:7', 'Checking', '8000', '4404', undefined, 42)],
    }))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      detailQueries.push(query)
      return HttpResponse.json({
        from: query.get('from')!, to: query.get('to')!, direction: query.get('direction')!,
        group_by: query.get('group_by')!, currency: 'USD', limit: 25, offset: 0,
        total: 2, amount_total: '8000',
        data: [
          { transaction_id: 101, date: '2026-12-21', merchant: 'Fresh Farm', account_id: 7, account_name: 'Checking', amount: '5000', categories: ['Salary'], refund: false, split: false },
          { transaction_id: 102, date: '2026-12-12', merchant: 'Fresh Farm', account_id: 7, account_name: 'Checking', amount: '3000', categories: ['Salary'], refund: false, split: false },
        ],
      })
    }))
    renderPage(<ReportsPage />, '/?tab=cash-flow&group_by=account&tag=trip')
    const totals = await screen.findByLabelText('Report totals')
    expect(totals).toHaveTextContent('Income$8,000.00')
    expect(totals).toHaveTextContent('Spending$4,404.00')
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Net · +$3,596.00')
    expect(details).toHaveTextContent('42 transactions')

    const income = screen.getByRole('region', { name: 'Income by account' })
    const incomeRow = within(income).getByRole('button', { name: 'Checking $8,000.00 in income' })
    fireEvent.click(incomeRow)
    expect(details).toHaveTextContent('Checking · $8,000.00')
    expect(details).not.toHaveTextContent(/transaction/)
    const incomeNode = screen.getByRole('button', { name: 'Checking $8,000.00, income' })
    expect(incomeNode).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Checking' })
    expect(dialog).toHaveTextContent('Personal · Dec 1 – Dec 27, 2026 · 2 transactions')
    expect(dialog).toHaveTextContent('$8,000.00')
    expect(within(dialog).getByText('Income amounts · Corrections subtract')).toBeVisible()
    const detailQuery = detailQueries.at(-1)!
    expect(detailQuery.get('direction')).toBe('income')
    expect(detailQuery.get('group_by')).toBe('account')
    expect(detailQuery.get('group_key')).toBe('account:7')
    expect(detailQuery.get('tag')).toBe('trip')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    const spending = screen.getByRole('region', { name: 'Spending by account' })
    fireEvent.click(within(spending).getByRole('button', { name: 'Checking $4,404.00 in spending' }))
    expect(details).toHaveTextContent('Checking · $4,404.00')
    expect(details).not.toHaveTextContent(/transaction/)
    expect(screen.getByRole('button', { name: 'Checking $4,404.00, spending' })).toHaveAttribute('aria-pressed', 'true')

    fireEvent.click(screen.getByRole('button', { name: 'Net left $3,596.00, net' }))
    expect(details).toHaveTextContent('Net left · +$3,596.00')
    expect(details).toHaveTextContent('42 transactions')
    fireEvent.click(screen.getByRole('button', { name: 'Clear selection' }))
    expect(details).toHaveTextContent('Net · +$3,596.00')
    expect(details).toHaveTextContent('42 transactions')
    expect(queries.summary.at(-1)?.get('tag')).toBe('trip')
  })

  it('shows only shared summary figures and Shared net for Household', async () => {
    setHouseholdScope(1)
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category', count: undefined, missing: undefined,
      income: '11500', spending: '4665', net: '6835', history_from: '2026-12-01', flows_from: '2026-12-01',
      groups: [
        reportGroup('category:1', 'Salary', '10000', '0', '#20b59b'),
        reportGroup('category:2', 'Freelance', '1500', '0'),
        reportGroup('category:3', 'Groceries', '0', '465', '#6c9cf3'),
        reportGroup('category:4', 'Childcare', '0', '1120', '#6856e8'),
        reportGroup('category:5', 'Housing', '0', '2600', '#6c9cf3'),
        reportGroup('category:6', 'Utilities', '0', '300'),
        reportGroup('category:7', 'Transport', '0', '180'),
      ],
    }))
    renderPage(<ReportsPage />)
    const totals = await screen.findByLabelText('Report totals')
    expect(totals).toHaveTextContent('Income$11,500.00')
    expect(totals).toHaveTextContent('Spending$4,665.00')
    expect(totals).toHaveTextContent('Shared net+$6,835.00')
    expect(screen.queryByText('Savings rate')).toBeNull()
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shared net · +$6,835.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shared accounts only · Summary')
    expect(screen.getByLabelText('Selection details')).not.toHaveTextContent(/transaction/)
    expect(screen.getByRole('button', { name: 'Transactions' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Groceries $465.00, spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Groceries · $465.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shared accounts only · Summary')
    expect(screen.getByLabelText('Selection details')).not.toHaveTextContent(/transaction/)
    expect(screen.getByRole('button', { name: 'Clear selection' })).toBeVisible()
  })

  it('does not calculate Savings rate when filtered, partial or without positive income', async () => {
    const queries = reportServer()
    const { unmount } = renderPage(<ReportsPage />, '/?category_id=1')
    expect(await screen.findByRole('region', { name: 'Income by category' })).toBeInTheDocument()
    expect(screen.queryByText('Savings rate')).toBeNull()
    expect(screen.getByText(/Filtered cash flow · Savings rate needs the full book/)).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => expect(queries.summary).toHaveLength(2))
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('Savings rate40.0%')
    unmount()

    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, complete: false, spending_complete: false,
      missing: [{ currency: 'EUR', income: '0', spending: '68', count: 1 }],
    }))
    const partial = renderPage(<ReportsPage />)
    const partialTotals = await screen.findByLabelText('Report totals')
    expect(partialTotals).toHaveTextContent('Spending *')
    expect(partialTotals).toHaveTextContent('Partial net')
    expect(screen.queryByText('Savings rate')).toBeNull()
    expect(screen.getByText('Partial')).toBeVisible()
    partial.unmount()

    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, income: '0', spending: '100', net: '-100', count: 1,
      complete: true, missing: [], groups: [reportGroup('category:1', 'Dining', '0', '100', '#ffac5b')],
    }))
    renderPage(<ReportsPage />)
    const zeroTotals = await screen.findByLabelText('Report totals')
    expect(zeroTotals).toHaveTextContent('Income$0.00')
    expect(zeroTotals).toHaveTextContent('Net−$100.00')
    expect(screen.queryByText('Savings rate')).toBeNull()
    expect(screen.getByRole('button', { name: 'Shortfall $100.00, net' })).toBeVisible()
  })

  it('switches to Trend, reads a bar and selects a small bar from the date list', async () => {
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month', income: '11005', spending: '5500', net: '5505',
      trend: yearTrend((month) => month === 2 ? ['5', '0'] : ['1000', '500']),
    }))
    renderPage(<ReportsPage />, '/?period=1y')
    expect(await screen.findByLabelText('Report totals')).toBeInTheDocument()
    expect(queries.summary).toHaveLength(1)
    const toggle = screen.getByRole('group', { name: 'Cash flow chart' })
    fireEvent.click(within(toggle).getByRole('button', { name: 'Trend' }))
    expect(within(toggle).getByRole('button', { name: 'Trend' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(toggle).getByRole('button', { name: 'Sankey' })).toHaveAttribute('aria-pressed', 'false')
    expect(screen.getByText('Income vs. spending')).toBeVisible()
    expect(screen.getByText('Monthly · Select a bar or date')).toBeVisible()
    expect(queries.summary).toHaveLength(1)

    const bars = screen.getByRole('group', { name: 'Income and spending over time' })
    expect(bars.children).toHaveLength(12)
    for (const month of ['January 2026', 'February 2026', 'November 2026', 'Dec 1 – Dec 27, 2026']) {
      expect(screen.getByRole('button', { name: month })).toBeVisible()
    }
    fireEvent.click(screen.getByRole('button', { name: 'Income January 2026 $1,000.00' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Income · January 2026 · $1,000.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Income for this period')
    fireEvent.click(screen.getByRole('button', { name: 'Clear selection' }))

    fireEvent.click(screen.getByRole('button', { name: 'Choose a period from the list' }))
    const dialog = await screen.findByRole('dialog', { name: 'Choose a period' })
    expect(within(dialog).getByText('Only periods with amounts · Cash Flow')).toBeVisible()
    fireEvent.click(within(dialog).getByRole('button', { name: /February 2026/ }))
    expect(screen.queryByRole('dialog', { name: 'Choose a period' })).toBeNull()
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('February 2026 · +$5.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Net for this period')
    expect(screen.getByRole('button', { name: 'February 2026' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('tab', { name: 'Cash Flow' }))
    expect(queries.summary).toHaveLength(1)
  })

  it('restores the Trend chart from the address and keeps all twelve months in one row at 390px', async () => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false, media: query, onchange: null,
      addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent() { return false },
    }) as unknown as MediaQueryList)
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month', income: '11005', spending: '5500', net: '5505',
      trend: yearTrend((month) => month === 2 ? ['5', '0'] : ['1000', '500']),
    }))
    renderPage(<ReportsPage />, '/?period=1y&chart=trend')
    const toggle = await screen.findByRole('group', { name: 'Cash flow chart' })
    expect(within(toggle).getByRole('button', { name: 'Trend' })).toHaveAttribute('aria-pressed', 'true')
    const bars = screen.getByRole('group', { name: 'Income and spending over time' })
    expect(bars.children).toHaveLength(12)
    expect(bars.className).toContain('flex')
    expect(bars.className).not.toContain('overflow-x')
    for (const month of ['January 2026', 'February 2026', 'March 2026', 'April 2026', 'May 2026', 'June 2026',
      'July 2026', 'August 2026', 'September 2026', 'October 2026', 'November 2026', 'Dec 1 – Dec 27, 2026']) {
      expect(screen.getByRole('button', { name: month })).toBeVisible()
    }
    for (const tick of ['Jan', 'Apr', 'Jul', 'Oct', 'Dec']) expect(screen.getByText(tick)).toBeVisible()
    expect(screen.queryByText('Feb')).toBeNull()
  })

  it('stacks income above and spending below zero when there are more than sixteen buckets', async () => {
    const days: ReportTrendBucket[] = Array.from({ length: 20 }, (_, i) => {
      const day = String(i + 1).padStart(2, '0')
      const next = String(i + 2).padStart(2, '0')
      const spending = i === 1 ? '-30' : '40'
      return {
        from: `2026-03-${day}`, to: `2026-03-${next}`, income: '100', spending, net: String(100 - Number(spending)),
        income_complete: true, spending_complete: true, parts: [],
      }
    })
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'day', trend: days,
    }))
    renderPage(<ReportsPage />, '/?period=custom&from=2026-03-01&to=2026-03-20&chart=trend')
    expect(await screen.findByText('Daily · Income ↑ / Spending ↓')).toBeVisible()
    const bars = screen.getByRole('group', { name: 'Income and spending over time' })
    expect(bars.children).toHaveLength(20)
    const income = screen.getByRole('button', { name: 'Income Mar 1, 2026 $100.00' })
    const spending = screen.getByRole('button', { name: 'Spending Mar 1, 2026 $40.00' })
    expect(parseFloat(income.style.top)).toBeLessThan(parseFloat(spending.style.top))
    fireEvent.click(spending)
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Spending · Mar 1, 2026 · $40.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Spending for this period')
    fireEvent.keyDown(screen.getByRole('region', { name: 'Cash flow report' }), { key: 'Escape' })
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Net · ')
  })

  it('explains how it adds up and explores Income while keeping shared filters', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />, '/?category_id=1')
    await screen.findByRole('region', { name: 'Income by category' })
    fireEvent.click(screen.getByRole('button', { name: 'How it adds up' }))
    const method = await screen.findByRole('dialog', { name: 'How it adds up' })
    expect(method).toHaveTextContent('Net is income minus spending, fixed assets and debt repayment.')
    expect(method).toHaveTextContent('Savings rate is income minus spending, divided by positive income.')
    expect(method).toHaveTextContent('A shortfall is the gap, not additional income.')
    fireEvent.click(within(method).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog', { name: 'How it adds up' })).toBeNull()

    const income = screen.getByRole('region', { name: 'Income by category' })
    fireEvent.click(within(income).getByRole('button', { name: /Explore/ }))
    expect(screen.getByRole('tab', { name: 'Income' })).toHaveAttribute('aria-selected', 'true')
    const incomeReport = await screen.findByRole('region', { name: 'Income report' })
    expect(within(incomeReport).getByRole('button', { name: 'Salary $5,000.00 in income' })).toBeVisible()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(queries.summary).toHaveLength(1)
  })
})

describe('ReportsPage Spending and Income charts', () => {
  it('shows the September net-refund sample with positive-group Donut shares and a separate refund row', async () => {
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!,
      income: '8000', spending: '4404', net: '3596', count: 8,
      groups: [
        reportGroup('category:1', 'Salary', '8000', '0', '#20b59b', 2),
        reportGroup('category:2', 'Groceries', '0', '4774', '#6c9cf3', 5),
        reportGroup('category:3', 'Shopping', '0', '-370', '#df79a1', 2),
      ],
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(report).getByText('Spending · Personal')).toBeVisible()
    expect(report).toHaveTextContent('$4,404.00')
    expect(await screen.findByText('Positive groups $4,774.00 · Net refunds −$370.00. Shares use positive groups only.')).toBeVisible()

    const toggle = within(report).getByRole('group', { name: 'Spending chart' })
    expect(within(toggle).getByRole('button', { name: 'Donut' })).toHaveAttribute('aria-pressed', 'true')
    const donut = within(report).getByRole('group', { name: 'Spending donut' })
    expect(within(donut).getByText('Positive groups')).toBeVisible()
    expect(within(donut).getByText('$4,774.00')).toBeVisible()
    const arc = within(donut).getByRole('button', { name: 'Groceries $4,774.00' })
    expect(arc).toHaveAttribute('aria-pressed', 'false')
    expect(arc).toHaveAttribute('stroke', '#6c9cf3')
    expect(arc).toHaveAttribute('tabindex', '0')
    expect(within(donut).queryByRole('button', { name: 'Shopping −$370.00' })).toBeNull()

    const ranking = within(report).getByRole('list', { name: 'Spending ranking' })
    const groceriesRow = within(ranking).getByRole('button', { name: 'Groceries $4,774.00 in spending' })
    const shoppingRow = within(ranking).getByRole('button', { name: 'Shopping −$370.00 in spending' })
    expect(groceriesRow).toHaveTextContent('100%')
    expect(shoppingRow).not.toHaveTextContent('%')
    const details = within(report).getByLabelText('Selection details')
    expect(details).toHaveTextContent('Spending · $4,404.00')
    expect(details).toHaveTextContent('Tap to inspect')
    expect(details).not.toHaveTextContent(/transaction/)
    expect(report).not.toHaveTextContent(/\d+\s+transactions?/i)

    fireEvent.click(arc)
    expect(details).toHaveTextContent('Groceries · $4,774.00')
    expect(details).not.toHaveTextContent(/transaction/)
    expect(arc).toHaveAttribute('aria-pressed', 'true')
    expect(groceriesRow).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(shoppingRow)
    expect(details).toHaveTextContent('Shopping · −$370.00')
    expect(details).not.toHaveTextContent(/transaction/)
    expect(shoppingRow).toHaveAttribute('aria-pressed', 'true')
    expect(arc).toHaveAttribute('aria-pressed', 'false')
    expect(queries.summary).toHaveLength(1)

    fireEvent.keyDown(report, { key: 'Escape' })
    expect(details).toHaveTextContent('Spending · $4,404.00')
    fireEvent.keyDown(arc, { key: 'Enter' })
    expect(details).toHaveTextContent('Groceries · $4,774.00')
  })

  it('uses a signed Rank when net spending is not positive', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!,
      income: '0', spending: '-370', net: '370', count: 2,
      groups: [reportGroup('category:3', 'Shopping', '0', '-370', '#df79a1', 2)],
    }))
    const first = renderPage(<ReportsPage />, '/?tab=spending&category_id=1')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(report).getByText('Refunds leave zero or negative amounts. Showing signed amounts instead.')).toBeVisible()
    expect(within(report).queryByRole('group', { name: 'Spending donut' })).toBeNull()
    const row = within(report).getByRole('button', { name: 'Shopping −$370.00 in spending' })
    expect(row).toBeVisible()
    expect(row).not.toHaveTextContent('%')
    expect(report).toHaveTextContent('−$370.00')
    first.unmount()

    renderPage(<ReportsPage />, '/?tab=spending&category_id=1&spending_chart=treemap')
    const treemapReport = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(treemapReport).getByRole('group', { name: 'Spending chart' }).querySelector('button[aria-pressed="true"]')).toHaveTextContent('Treemap')
    expect(within(treemapReport).getByText('Refunds leave zero or negative amounts. Showing signed amounts instead.')).toBeVisible()
    expect(within(treemapReport).queryByRole('group', { name: 'Spending treemap' })).toBeNull()
    expect(within(treemapReport).getByRole('button', { name: 'Shopping −$370.00 in spending' })).toBeVisible()
  })

  it('hides shares and falls back for missing exchange rates while showing original currency', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!,
      income: '7000', spending: '5018', net: '1982', count: 7,
      complete: false, spending_complete: false,
      groups: [
        reportGroup('category:1', 'Salary', '7000', '0', '#20b59b', 1),
        reportGroup('category:2', 'Groceries', '0', '3000', '#6c9cf3', 3),
        reportGroup('category:3', 'Dining', '0', '2018', '#ffac5b', 3),
      ],
      missing: [{ currency: 'EUR', income: '0', spending: '68', count: 1 }],
    }))
    const first = renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(screen.getByTitle('Partial totals. Some transactions had no exchange rate on their date.')).toBeVisible()
    expect(screen.getByText('No exchange rate for 1 transaction.')).toBeVisible()
    const excluded = screen.getByLabelText('Excluded original amounts')
    expect(excluded).toHaveTextContent('EUR')
    expect(excluded).toHaveTextContent('€68.00')
    expect(report).toHaveTextContent('$5,018.00')
    expect(within(report).getByText('Shares need all exchange rates. Showing signed amounts instead.')).toBeVisible()
    expect(within(report).queryByRole('group', { name: 'Spending donut' })).toBeNull()
    const details = within(report).getByLabelText('Selection details')
    expect(details).toHaveTextContent('Spending · $5,018.00')
    expect(details).toHaveTextContent('Partial')
    expect(details).not.toHaveTextContent(/transaction/)
    expect(details).not.toHaveTextContent('Tap to inspect')
    expect(within(report).queryByText(/%/)).toBeNull()
    expect(within(report).getByRole('button', { name: 'Groceries $3,000.00 in spending' })).toBeVisible()
    first.unmount()

    renderPage(<ReportsPage />, '/?tab=spending&spending_chart=treemap')
    const treemapReport = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(treemapReport).getByText('Shares need all exchange rates. Showing signed amounts instead.')).toBeVisible()
    expect(within(treemapReport).queryByRole('group', { name: 'Spending treemap' })).toBeNull()
    expect(within(treemapReport).queryByText(/%/)).toBeNull()
    expect(within(treemapReport).getByRole('button', { name: 'Groceries $3,000.00 in spending' })).toBeVisible()
  })

  it('remembers Donut, Rank, Trend and Treemap independently for Spending and Income', async () => {
    const queries = reportServer()
    renderPage(<ReportsPage />, '/?tab=spending')
    let report = await screen.findByRole('region', { name: 'Spending report' })
    let toggle = within(report).getByRole('group', { name: 'Spending chart' })
    expect(within(toggle).getByRole('button', { name: 'Donut' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(within(toggle).getByRole('button', { name: 'Rank' }))
    expect(within(toggle).getByRole('button', { name: 'Rank' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(report).getByRole('list', { name: 'Spending ranking' })).toBeVisible()
    fireEvent.click(within(toggle).getByRole('button', { name: 'Treemap' }))
    expect(within(report).getByRole('group', { name: 'Spending treemap' })).toBeVisible()

    fireEvent.click(screen.getByRole('tab', { name: 'Income' }))
    report = await screen.findByRole('region', { name: 'Income report' })
    toggle = within(report).getByRole('group', { name: 'Income chart' })
    expect(within(toggle).getByRole('button', { name: 'Donut' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(within(toggle).getByRole('button', { name: 'Trend' }))
    expect(within(toggle).getByRole('button', { name: 'Trend' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(report).getByRole('group', { name: 'Income over time' })).toBeVisible()

    fireEvent.click(screen.getByRole('tab', { name: 'Spending' }))
    report = await screen.findByRole('region', { name: 'Spending report' })
    toggle = within(report).getByRole('group', { name: 'Spending chart' })
    expect(within(toggle).getByRole('button', { name: 'Treemap' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(report).getByRole('group', { name: 'Spending treemap' })).toBeVisible()

    fireEvent.click(screen.getByRole('tab', { name: 'Income' }))
    report = await screen.findByRole('region', { name: 'Income report' })
    toggle = within(report).getByRole('group', { name: 'Income chart' })
    expect(within(toggle).getByRole('button', { name: 'Trend' })).toHaveAttribute('aria-pressed', 'true')

    fireEvent.click(screen.getByRole('tab', { name: 'Cash Flow' }))
    expect(await screen.findByRole('group', { name: 'Cash flow chart' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Sankey' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('tab', { name: 'Spending' }))
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(within(screen.getByRole('group', { name: 'Spending chart' })).getByRole('button', { name: 'Treemap' })).toHaveAttribute('aria-pressed', 'true')
    expect(queries.summary).toHaveLength(1)
  })

  it('switches Stacked and Grouped in Trend and selects groups, bars and periods', async () => {
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month', income: '0', spending: '3000', net: '-3000', count: 5,
      groups: [
        reportGroup('category:1', 'Groceries', '0', '2000', '#6c9cf3', 3),
        reportGroup('category:2', 'Dining', '0', '1000', '#ffac5b', 2),
      ],
      trend: [
        {
          from: '2026-01-01', to: '2026-02-01', income: '0', spending: '1800', net: '-1800',
          income_complete: true, spending_complete: true,
          parts: [
            { key: 'category:1', income: '0', spending: '1200', income_complete: true, spending_complete: true },
            { key: 'category:2', income: '0', spending: '600', income_complete: true, spending_complete: true },
          ],
        },
        {
          from: '2026-02-01', to: '2026-03-01', income: '0', spending: '1200', net: '-1200',
          income_complete: true, spending_complete: true,
          parts: [
            { key: 'category:1', income: '0', spending: '800', income_complete: true, spending_complete: true },
            { key: 'category:2', income: '0', spending: '400', income_complete: true, spending_complete: true },
          ],
        },
      ],
    }))
    renderPage(<ReportsPage />, '/?period=custom&from=2026-01-01&to=2026-02-28&tab=spending&spending_chart=trend')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const toggle = within(report).getByRole('group', { name: 'Spending chart' })
    expect(within(toggle).getByRole('button', { name: 'Trend' })).toHaveAttribute('aria-pressed', 'true')
    const chart = within(report).getByRole('group', { name: 'Spending over time' })
    expect(chart).toHaveAttribute('data-layout', 'stacked')
    expect(within(report).getByLabelText('Bar layout')).toHaveValue('Stacked')
    expect(within(report).getByText('Monthly · Select a bar or date')).toBeVisible()

    const legend = within(report).getByRole('group', { name: 'Spending legend' })
    const legendGroceries = within(legend).getByRole('button', { name: 'Groceries $2,000.00' })
    fireEvent.click(legendGroceries)
    expect(legendGroceries).toHaveAttribute('aria-pressed', 'true')
    const details = within(report).getByLabelText('Selection details')
    expect(details).toHaveTextContent('Groceries · $2,000.00')
    expect(details).not.toHaveTextContent(/transaction/)
    const below = screen.getByRole('region', { name: 'Spending by category' })
    expect(within(below).getByRole('button', { name: 'Groceries $2,000.00 in spending' })).toHaveAttribute('aria-pressed', 'true')
    const segment = within(chart).getByRole('button', { name: 'Groceries January 2026 $1,200.00' })
    expect(segment.className).toContain('outline-accent')
    expect(segment.className).not.toContain('opacity-35')
    expect(within(chart).getByRole('button', { name: 'Dining January 2026 $600.00' }).className).toContain('opacity-35')
    fireEvent.click(segment)
    expect(segment).toHaveAttribute('aria-pressed', 'true')
    expect(details).toHaveTextContent('Groceries · January 2026 · $1,200.00')
    expect(details).toHaveTextContent('Spending for this period')

    const january = within(report).getByRole('button', { name: 'January 2026' })
    fireEvent.click(january)
    expect(details).toHaveTextContent('January 2026 · $1,800.00')
    expect(details).toHaveTextContent('Spending for this period')

    fireEvent.click(within(report).getByRole('button', { name: 'Choose a period from the list' }))
    const dialog = await screen.findByRole('dialog', { name: 'Choose a period' })
    expect(within(dialog).getByText('Only periods with amounts · Spending')).toBeVisible()
    fireEvent.click(within(dialog).getByRole('button', { name: /February 2026/ }))
    expect(screen.queryByRole('dialog', { name: 'Choose a period' })).toBeNull()
    expect(details).toHaveTextContent('February 2026 · $1,200.00')
    expect(within(report).getByRole('button', { name: 'February 2026' })).toHaveAttribute('aria-pressed', 'true')

    fireEvent.change(within(report).getByLabelText('Bar layout'), { target: { value: 'Grouped' } })
    expect(chart).toHaveAttribute('data-layout', 'grouped')
    expect(within(report).getByLabelText('Bar layout')).toHaveValue('Grouped')
    expect(within(report).queryByText(/Too many groups/)).toBeNull()
    expect(queries.summary).toHaveLength(1)
  })

  it('stacks Grouped Trend with a notice when there are too many bars to fit', async () => {
    const categories = Array.from({ length: 14 }, (_, index) =>
      reportGroup(`category:${index + 1}`, `Category ${index + 1}`, '0', '10'))
    const months: ReportTrendBucket[] = Array.from({ length: 12 }, (_, index) => {
      const mm = String(index + 1).padStart(2, '0')
      const to = index === 11 ? '2026-12-28' : `2026-${String(index + 2).padStart(2, '0')}-01`
      return {
        from: `2026-${mm}-01`, to, income: '0', spending: '140', net: '-140',
        income_complete: true, spending_complete: true,
        parts: categories.map((category) => ({
          key: category.key, income: '0', spending: '10', income_complete: true, spending_complete: true,
        })),
      }
    })
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month',
      income: '0', spending: '1680', net: '-1680', count: 12, groups: categories, trend: months,
    }))
    renderPage(<ReportsPage />, '/?period=1y&tab=spending&spending_chart=trend')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const chart = within(report).getByRole('group', { name: 'Spending over time' })
    expect(chart).toHaveAttribute('data-layout', 'stacked')
    expect(within(report).queryByText(/Too many groups/)).toBeNull()
    fireEvent.change(within(report).getByLabelText('Bar layout'), { target: { value: 'Grouped' } })
    expect(within(report).getByLabelText('Bar layout')).toHaveValue('Grouped')
    expect(chart).toHaveAttribute('data-layout', 'stacked')
    expect(within(report).getByText('Too many groups to fit side by side. Showing stacks. Choose a longer interval or fewer categories.')).toBeVisible()
  })

  it('selects the same group from Treemap and its ranking, leaving net refunds out of the tiles', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!,
      income: '8000', spending: '2630', net: '5370', count: 9,
      groups: [
        reportGroup('category:1', 'Salary', '8000', '0', '#20b59b', 2),
        reportGroup('category:2', 'Groceries', '0', '2000', '#6c9cf3', 3),
        reportGroup('category:3', 'Dining', '0', '1000', '#ffac5b', 2),
        reportGroup('category:4', 'Shopping', '0', '-370', '#df79a1', 2),
      ],
    }))
    renderPage(<ReportsPage />, '/?tab=spending&spending_chart=treemap')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(screen.getByText('Positive groups $3,000.00 · Net refunds −$370.00. Shares use positive groups only.')).toBeVisible()
    const treemap = within(report).getByRole('group', { name: 'Spending treemap' })
    const groceriesTile = within(treemap).getByRole('button', { name: 'Groceries $2,000.00' })
    const diningTile = within(treemap).getByRole('button', { name: 'Dining $1,000.00' })
    expect(within(treemap).queryByRole('button', { name: /Shopping/ })).toBeNull()

    const below = screen.getByRole('region', { name: 'Spending by category' })
    const groceriesRow = within(below).getByRole('button', { name: 'Groceries $2,000.00 in spending' })
    const diningRow = within(below).getByRole('button', { name: 'Dining $1,000.00 in spending' })
    const shoppingRow = within(below).getByRole('button', { name: 'Shopping −$370.00 in spending' })
    expect(groceriesRow).toHaveTextContent('67%')
    expect(diningRow).toHaveTextContent('33%')
    expect(shoppingRow).not.toHaveTextContent('%')

    fireEvent.click(groceriesTile)
    expect(groceriesTile).toHaveAttribute('aria-pressed', 'true')
    expect(diningTile).toHaveAttribute('aria-pressed', 'false')
    expect(groceriesRow).toHaveAttribute('aria-pressed', 'true')
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Groceries · $2,000.00')
    expect(within(report).getByLabelText('Selection details')).not.toHaveTextContent(/transaction/)

    fireEvent.click(shoppingRow)
    expect(shoppingRow).toHaveAttribute('aria-pressed', 'true')
    expect(groceriesTile).toHaveAttribute('aria-pressed', 'false')
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Shopping · −$370.00')
    fireEvent.keyDown(below, { key: 'Escape' })
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Spending · $2,630.00')
  })

  it('shows a visible Donut focus ring when a keyboard user tabs to an arc', async () => {
    reportServer()
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const donut = within(report).getByRole('group', { name: 'Spending donut' })
    const groceries = within(donut).getByRole('button', { name: 'Groceries $2,000.00' })
    const dining = within(donut).getByRole('button', { name: 'Dining $1,000.00' })
    expect(donut.querySelector('[data-donut-focus-ring]')).toBeNull()

    fireEvent.click(dining)
    expect(groceries.style.opacity).toBe('0.35')
    fireEvent.focus(groceries)
    expect(groceries.style.opacity).toBe('1')
    expect(groceries).toHaveAttribute('data-focused', 'true')
    const ring = donut.querySelector('[data-donut-focus-ring]')
    expect(ring).not.toBeNull()
    expect(ring).toHaveAttribute('aria-hidden', 'true')
    expect(ring).toHaveAttribute('stroke', 'var(--color-ink)')
    expect(Number(groceries.getAttribute('stroke-width'))).toBeGreaterThan(39)

    fireEvent.blur(groceries)
    expect(groceries).not.toHaveAttribute('data-focused')
    expect(donut.querySelector('[data-donut-focus-ring]')).toBeNull()
    expect(groceries.style.opacity).toBe('0.35')

    fireEvent.focus(groceries)
    fireEvent.keyDown(groceries, { key: 'Enter' })
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Groceries · $2,000.00')
  })

  it('keeps Trend available when the only filtered category is fully refunded in a later month', async () => {
    const shopping = { id: 4, key: 'category:4', name: 'Shopping' }
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month',
      income: '0', spending: '0', net: '0', count: 2,
      groups: [{ ...reportGroup(shopping.key, shopping.name, '0', '0', undefined, 2), ...shopping }],
      trend: ['300', '-300'].map((spending, index) => ({
        ...monthBucket(index + 1, '0', spending),
        parts: [{ key: shopping.key, income: '0', spending, income_complete: true, spending_complete: true }],
      })),
    }))
    server.use(http.get('*/reports/options', () => item({ ...fx.reportOptions, categories: [shopping] })))
    renderPage(<ReportsPage />, '/?period=custom&from=2026-01-01&to=2026-02-28&tab=spending&category_id=4&spending_chart=trend')
    const chart = await screen.findByRole('group', { name: 'Spending over time' })
    expect(queries.summary[0].getAll('category_id')).toEqual(['4'])
    expect(within(chart).getByRole('button', { name: 'Shopping January 2026 $300.00' })).toBeVisible()
    fireEvent.click(within(chart).getByRole('button', { name: 'Shopping February 2026 −$300.00' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shopping · February 2026 · −$300.00')
    fireEvent.click(screen.getByRole('button', { name: 'Rank' }))
    expect(screen.getByRole('button', { name: 'Shopping $0.00 in spending' })).toBeVisible()
    fireEvent.click(screen.getByRole('tab', { name: 'Income' }))
    expect(await screen.findByRole('heading', { name: 'No matching income' })).toBeVisible()
  })

  it('shows Trend groups whose purchases and refunds cancel across periods and selects them from the legend', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month',
      income: '0', spending: '1800', net: '-1800', count: 4,
      groups: [
        reportGroup('category:1', 'Groceries', '0', '1800', '#6c9cf3', 2),
        reportGroup('category:2', 'Shopping', '0', '0', '#df79a1', 2),
      ],
      trend: [
        {
          from: '2026-01-01', to: '2026-02-01', income: '0', spending: '1300', net: '-1300',
          income_complete: true, spending_complete: true,
          parts: [
            { key: 'category:1', income: '0', spending: '1000', income_complete: true, spending_complete: true },
            { key: 'category:2', income: '0', spending: '300', income_complete: true, spending_complete: true },
          ],
        },
        {
          from: '2026-02-01', to: '2026-03-01', income: '0', spending: '500', net: '-500',
          income_complete: true, spending_complete: true,
          parts: [
            { key: 'category:1', income: '0', spending: '800', income_complete: true, spending_complete: true },
            { key: 'category:2', income: '0', spending: '-300', income_complete: true, spending_complete: true },
          ],
        },
      ],
    }))
    renderPage(<ReportsPage />, '/?period=custom&from=2026-01-01&to=2026-02-28&tab=spending&spending_chart=trend')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const chart = within(report).getByRole('group', { name: 'Spending over time' })
    expect(within(chart).getByRole('button', { name: 'Shopping January 2026 $300.00' })).toBeVisible()
    expect(within(chart).getByRole('button', { name: 'Shopping February 2026 −$300.00' })).toBeVisible()
    const legend = within(report).getByRole('group', { name: 'Spending legend' })
    const shoppingLegend = within(legend).getByRole('button', { name: 'Shopping $0.00' })
    fireEvent.click(shoppingLegend)
    expect(shoppingLegend).toHaveAttribute('aria-pressed', 'true')
    const details = within(report).getByLabelText('Selection details')
    expect(details).toHaveTextContent('Shopping · $0.00')
    expect(details).not.toHaveTextContent(/transaction/)
  })

  it('omits combined-direction transaction counts from a Personal Spending account selection', async () => {
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, group_by: 'account',
      income: '8000', spending: '500', net: '7500', count: 2,
      groups: [reportGroup('account:7', 'Checking', '8000', '500', undefined, 2)],
    }))
    renderPage(<ReportsPage />, '/?tab=spending&group_by=account')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(report).getByText('Spending · Personal')).toBeVisible()
    const details = within(report).getByLabelText('Selection details')
    expect(details).toHaveTextContent('Spending · $500.00')
    expect(details).not.toHaveTextContent(/transaction/)

    fireEvent.click(within(report).getByRole('button', { name: 'Checking $500.00 in spending' }))
    expect(details).toHaveTextContent('Checking · $500.00')
    expect(details).not.toHaveTextContent(/transaction/)
    expect(report).not.toHaveTextContent(/\d+\s+transactions?/i)

    fireEvent.click(screen.getByRole('tab', { name: 'Income' }))
    const income = await screen.findByRole('region', { name: 'Income report' })
    expect(within(income).getByText('Income · Personal')).toBeVisible()
    expect(within(income).getByLabelText('Selection details')).not.toHaveTextContent(/transaction/)
  })

  it('keeps Household Spending and Income to shared totals without transaction counts, with a read-only drill-in', async () => {
    setHouseholdScope(1)
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category', count: undefined, missing: undefined,
      income: '11500', spending: '4665', net: '6835', history_from: '2026-12-01', flows_from: '2026-12-01',
      groups: [
        reportGroup('category:1', 'Salary', '10000', '0', '#20b59b'),
        reportGroup('category:2', 'Groceries', '0', '465', '#6c9cf3'),
      ],
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const spendingReport = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(spendingReport).getByText('Spending · Shared accounts only')).toBeVisible()
    expect(spendingReport).toHaveTextContent('$4,665.00')
    const details = within(spendingReport).getByLabelText('Selection details')
    expect(details).toHaveTextContent('Spending · $4,665.00')
    expect(details).toHaveTextContent('Shared accounts only · Summary')
    expect(details).not.toHaveTextContent(/transaction/)
    expect(within(spendingReport).getByRole('button', { name: 'Transactions' })).toBeVisible()
    fireEvent.click(within(spendingReport).getByRole('button', { name: 'Groceries $465.00 in spending' }))
    expect(details).toHaveTextContent('Groceries · $465.00')
    expect(details).toHaveTextContent('Shared accounts only · Summary')
    expect(details).not.toHaveTextContent(/transaction/)

    fireEvent.click(screen.getByRole('tab', { name: 'Income' }))
    const incomeReport = await screen.findByRole('region', { name: 'Income report' })
    expect(within(incomeReport).getByText('Income · Shared accounts only')).toBeVisible()
    expect(incomeReport).toHaveTextContent('$11,500.00')
    expect(within(incomeReport).getByRole('button', { name: 'Salary $10,000.00 in income' })).toBeVisible()
    expect(within(incomeReport).getByLabelText('Selection details')).toHaveTextContent('Shared accounts only · Summary')
    expect(within(incomeReport).getByRole('button', { name: 'Transactions' })).toBeVisible()
  })
})

describe('ReportsPage transactions and corrections', () => {
  const reportCategories: Category[] = [
    { ...fx.categories[0], id: 1, name: 'Groceries', slug: 'groceries', color: '#6c9cf3' },
    { ...fx.categories[0], id: 2, name: 'Dining', slug: 'dining', color: '#ffac5b' },
    { ...fx.categories[0], id: 3, name: 'Salary', slug: 'salary', color: '#20b59b' },
    { ...fx.categories[0], id: 5, name: 'Shopping', slug: 'shopping', color: '#df79a1' },
  ]
  const tx = (over: Partial<Transaction> & Pick<Transaction, 'id' | 'transaction_date' | 'merchant_name' | 'amount'>): Transaction => ({
    user_id: 1, account_id: 1, asset_id: 1, category_id: 1, kind: 'flow', source: 'manual',
    created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z', ...over,
  })
  const row = (id: number, merchant: string, date: string, amount: string, extra: Record<string, unknown> = {}) => ({
    transaction_id: id, date, merchant, account_id: 1, account_name: 'Checking', amount,
    categories: ['Groceries'], refund: false, split: false, ...extra,
  })
  const detail = (query: URLSearchParams, over: Record<string, unknown> = {}) => ({
    from: query.get('from')!, to: query.get('to')!, direction: query.get('direction')!,
    group_by: query.get('group_by')!, currency: 'USD', data: [], total: 0,
    limit: Number(query.get('limit') ?? 50), offset: Number(query.get('offset') ?? 0), amount_total: '0', ...over,
  })
  const groceriesSummary = (query: URLSearchParams, over: Partial<ReportSummary> = {}) => rangeSummary({
    from: query.get('from')!, to: query.get('to')!, income: '8600', spending: '5320', net: '3280', count: 8,
    groups: [
      reportGroup('category:1', 'Groceries', '0', '960', '#6c9cf3', 3),
      reportGroup('category:2', 'Dining', '0', '560', '#ffac5b', 2),
    ],
    ...over,
  })

  it('opens matching Groceries transactions with the selected filters and returns to the same selection', async () => {
    const detailQueries: URLSearchParams[] = []
    reportServer((query) => groceriesSummary(query))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      detailQueries.push(query)
      return HttpResponse.json(detail(query, {
        total: 3, amount_total: '960',
        data: [
          row(101, 'Fresh Farm', '2026-12-21', '400'),
          row(102, 'Fresh Farm', '2026-12-12', '240'),
          row(103, 'Green Market', '2026-12-06', '320', { split: true }),
        ],
      }))
    }))
    renderPage(<ReportsPage />, '/?tab=spending&tag=trip')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    const details = within(report).getByLabelText('Selection details')
    expect(details).toHaveTextContent('Groceries · $960.00')
    expect(details.className).toContain('max-md:fixed')
    const transactions = within(details).getByRole('button', { name: 'Transactions' })
    expect(transactions.className).toContain('min-h-10')
    fireEvent.click(transactions)

    const dialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(dialog).toHaveTextContent('Personal · Dec 1 – Dec 27, 2026 · 3 transactions')
    expect(dialog).toHaveTextContent('Spending amounts · Refunds subtract')
    expect(within(dialog).getByText('Spending · USD')).toBeVisible()
    expect(within(dialog).getByText('$960.00')).toBeVisible()
    const green = await within(dialog).findByRole('button', { name: /Green Market.*\$320\.00/ })
    expect(green).toHaveTextContent('Dec 6')
    expect(green).toHaveTextContent('Checking')
    expect(green).toHaveTextContent('Groceries · Split')
    expect(within(dialog).getByRole('button', { name: /Fresh Farm.*\$400\.00/ })).toBeVisible()
    expect(within(dialog).getByRole('button', { name: /Fresh Farm.*\$240\.00/ })).toBeVisible()
    expect(detailQueries).toHaveLength(1)
    const query = detailQueries[0]
    expect(query.get('from')).toBe('2026-12-01')
    expect(query.get('to')).toBe('2026-12-28')
    expect(query.get('direction')).toBe('spending')
    expect(query.get('group_by')).toBe('category')
    expect(query.get('group_key')).toBe('category:1')
    expect(query.get('tag')).toBe('trip')
    expect(query.get('limit')).toBe('25')
    expect(query.get('offset')).toBe('0')

    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))
    expect(screen.queryByRole('dialog', { name: 'Groceries' })).toBeNull()
    expect(details).toHaveTextContent('Groceries · $960.00')
    expect(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByText('Tag · trip')).toBeVisible()
  })

  it('moves a split line from Groceries to Dining, recalculates and keeps filters, scroll and selection', async () => {
    let moved = false
    const queries = reportServer((query) => groceriesSummary(query, {
      count: moved ? 7 : 8,
      groups: [
        reportGroup('category:1', 'Groceries', '0', moved ? '640' : '960', '#6c9cf3', moved ? 2 : 3),
        reportGroup('category:2', 'Dining', '0', moved ? '880' : '560', '#ffac5b', moved ? 3 : 2),
      ],
    }))
    let savedSplits: { category_id: number | null; amount: string }[] = []
    const greenSplits: TransactionSplit[] = [
      { id: 1, transaction_id: 103, category_id: 1, amount: '-320' },
      { id: 2, transaction_id: 103, category_id: 5, amount: '-80' },
    ]
    const green = tx({
      id: 103, transaction_date: '2026-12-06', merchant_name: 'Green Market', amount: '-400',
      category_id: 1, splits: greenSplits,
    })
    const detailQueries: URLSearchParams[] = []
    server.use(
      http.get('*/categories', () => HttpResponse.json({ data: reportCategories, total: reportCategories.length })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        detailQueries.push(query)
        return HttpResponse.json(moved
          ? detail(query, {
              total: 2, amount_total: '640',
              data: [row(101, 'Fresh Farm', '2026-12-21', '400'), row(102, 'Fresh Farm', '2026-12-12', '240')],
            })
          : detail(query, {
              total: 3, amount_total: '960',
              data: [
                row(101, 'Fresh Farm', '2026-12-21', '400'),
                row(102, 'Fresh Farm', '2026-12-12', '240'),
                row(103, 'Green Market', '2026-12-06', '320', { split: true }),
              ],
            }))
      }),
      http.get('*/transactions', ({ request }) => {
        const id = new URL(request.url).searchParams.get('transaction_id')
        return HttpResponse.json({ data: id === '103' ? [{ ...green, splits: greenSplits }] : [], total: id === '103' ? 1 : 0 })
      }),
      http.put('*/transactions/103/splits', async ({ request }) => {
        const body = await request.json() as { splits: { category_id: number | null; amount: string }[] }
        savedSplits = body.splits
        for (const line of body.splits) {
          const target = greenSplits.find((part) => part.amount === line.amount)
          if (target) target.category_id = line.category_id
        }
        moved = true
        return item({ ...green, splits: greenSplits })
      }),
    )
    renderPage(<ReportsPage />, '/?tab=spending&tag=trip')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Groceries' })
    detailDialog.scrollTop = 96
    fireEvent.click(await within(detailDialog).findByRole('button', { name: /Green Market/ }))
    const drawer = await screen.findByRole('dialog', { name: 'Transaction Green Market' })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Edit split for Green Market' }))
    const splitDialog = await screen.findByRole('dialog', { name: 'Split Green Market' })
    fireEvent.click(within(splitDialog).getByRole('button', { name: 'Category for part 1' }))
    fireEvent.click(within(splitDialog).getByRole('option', { name: 'Dining' }))
    fireEvent.click(within(splitDialog).getByRole('button', { name: 'Save split' }))

    await waitFor(() => expect(savedSplits).toEqual([
      { category_id: 2, amount: '-320' },
      { category_id: 5, amount: '-80' },
    ]))
    await waitFor(() => expect(within(report).getByRole('button', { name: 'Groceries $640.00 in spending' })).toBeInTheDocument())
    expect(within(report).getByRole('button', { name: 'Dining $880.00 in spending' })).toBeVisible()
    expect(report).toHaveTextContent('$5,320.00')
    await waitFor(() => expect(within(detailDialog).queryByRole('button', { name: /Green Market/ })).toBeNull())
    expect(within(detailDialog).getByText('Personal · Dec 1 – Dec 27, 2026 · 2 transactions')).toBeVisible()
    expect(within(detailDialog).getByText('$640.00')).toBeVisible()
    expect(detailDialog.scrollTop).toBe(96)
    await waitFor(() => expect(within(drawer).getByText('Dining')).toBeVisible())
    expect(within(drawer).getByText('Shopping')).toBeVisible()

    fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Transaction Green Market' })).toBeNull())
    expect(detailDialog.scrollTop).toBe(96)
    expect(within(detailDialog).getByText('$640.00')).toBeVisible()

    fireEvent.click(within(detailDialog).getByRole('button', { name: 'Back to report' }))
    expect(screen.queryByRole('dialog', { name: 'Groceries' })).toBeNull()
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Groceries · $640.00')
    expect(within(report).getByRole('button', { name: 'Groceries $640.00 in spending' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByText('Tag · trip')).toBeVisible()
    expect(queries.summary.at(-1)?.get('tag')).toBe('trip')
    expect(detailQueries.at(-1)?.get('tag')).toBe('trip')
  })

  it('changes an unsplit row category in the drawer and recalculates the report', async () => {
    let moved = false
    reportServer((query) => groceriesSummary(query, {
      groups: [
        reportGroup('category:1', 'Groceries', '0', moved ? '720' : '960', '#6c9cf3', moved ? 2 : 3),
        reportGroup('category:2', 'Dining', '0', moved ? '800' : '560', '#ffac5b', moved ? 3 : 2),
      ],
    }))
    const fresh: Transaction = tx({ id: 102, transaction_date: '2026-12-12', merchant_name: 'Fresh Farm', amount: '-240', category_id: 1 })
    let patched: unknown = null
    server.use(
      http.get('*/categories', () => HttpResponse.json({ data: reportCategories, total: reportCategories.length })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        return HttpResponse.json(moved
          ? detail(query, {
              total: 2, amount_total: '720',
              data: [
                row(101, 'Fresh Farm', '2026-12-21', '400'),
                row(103, 'Green Market', '2026-12-06', '320', { split: true }),
              ],
            })
          : detail(query, {
              total: 3, amount_total: '960',
              data: [
                row(101, 'Fresh Farm', '2026-12-21', '400'),
                row(102, 'Fresh Farm', '2026-12-12', '240'),
                row(103, 'Green Market', '2026-12-06', '320', { split: true }),
              ],
            }))
      }),
      http.get('*/transactions', ({ request }) => {
        const id = new URL(request.url).searchParams.get('transaction_id')
        return HttpResponse.json({ data: id === '102' ? [{ ...fresh, category_id: moved ? 2 : 1 }] : [], total: id === '102' ? 1 : 0 })
      }),
      http.patch('*/transactions/102', async ({ request }) => {
        patched = await request.json()
        moved = true
        return item({ ...fresh, category_id: 2, categorization_method: 'manual' })
      }),
    )
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Groceries' })
    fireEvent.click(await within(detailDialog).findByRole('button', { name: /Fresh Farm.*\$240\.00/ }))
    const drawer = await screen.findByRole('dialog', { name: 'Transaction Fresh Farm' })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Fresh Farm' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Dining' }))

    await waitFor(() => expect(patched).toEqual({ category_id: 2 }))
    await waitFor(() => expect(within(report).getByRole('button', { name: 'Groceries $720.00 in spending' })).toBeInTheDocument())
    expect(within(report).getByRole('button', { name: 'Dining $800.00 in spending' })).toBeVisible()
    expect(report).toHaveTextContent('$5,320.00')
    await waitFor(() => expect(within(detailDialog).queryByRole('button', { name: /Fresh Farm.*\$240\.00/ })).toBeNull())
    expect(within(detailDialog).getByText('$720.00')).toBeVisible()
    fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))
    fireEvent.click(within(detailDialog).getByRole('button', { name: 'Back to report' }))
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Groceries · $720.00')
    expect(within(report).getByRole('button', { name: 'Groceries $720.00 in spending' })).toHaveAttribute('aria-pressed', 'true')
  })

  function editTagSetup() {
    const state = { moved: false, tagged: false }
    const patchCalls: { id: number; body: Record<string, unknown> }[] = []
    const detailQueries: URLSearchParams[] = []
    const optionsFor = (): ReportOptions => ({
      ...fx.reportOptions,
      categories: [
        { id: 1, key: 'category:1', name: 'Groceries', color: '#6c9cf3' },
        ...(state.moved ? [{ id: 2, key: 'category:2', name: 'Dining', color: '#ffac5b' }] : []),
      ],
      tags: state.tagged ? ['trip', 'newtag'] : ['trip'],
    })
    const queries = reportServer((query) => {
      const base = { from: query.get('from')!, to: query.get('to')! }
      if (query.get('tag') === 'newtag') {
        return rangeSummary({
          ...base, income: '0', spending: '240', net: '-240', count: 1,
          groups: [state.moved
            ? reportGroup('category:2', 'Dining', '0', '240', '#ffac5b', 1)
            : reportGroup('category:1', 'Groceries', '0', '240', '#6c9cf3', 1)],
        })
      }
      return rangeSummary({
        ...base, income: '0', spending: '560', net: '-560', count: 2,
        groups: state.moved
          ? [
              reportGroup('category:1', 'Groceries', '0', '320', '#6c9cf3', 1),
              reportGroup('category:2', 'Dining', '0', '240', '#ffac5b', 1),
            ]
          : [reportGroup('category:1', 'Groceries', '0', '560', '#6c9cf3', 2)],
      })
    })
    const fresh: Transaction = tx({
      id: 101, transaction_date: '2026-12-21', merchant_name: 'Fresh Farm', amount: '-240', category_id: 1,
    })
    const current = () => ({
      ...fresh,
      category_id: state.moved ? 2 : 1,
      tags: state.tagged ? ['newtag'] : [],
    })
    server.use(
      http.get('*/categories', () => HttpResponse.json({ data: reportCategories, total: reportCategories.length })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        detailQueries.push(query)
        if (query.get('tag') === 'newtag') {
          return HttpResponse.json(detail(query, {
            total: 1, amount_total: '240',
            data: [row(101, 'Fresh Farm', '2026-12-21', '240', { categories: [state.moved ? 'Dining' : 'Groceries'] })],
          }))
        }
        if (state.moved) {
          if (query.get('group_key') === 'category:2') {
            return HttpResponse.json(detail(query, {
              total: 1, amount_total: '240',
              data: [row(101, 'Fresh Farm', '2026-12-21', '240', { categories: ['Dining'] })],
            }))
          }
          return HttpResponse.json(detail(query, {
            total: 1, amount_total: '320',
            data: [row(102, 'Green Market', '2026-12-06', '320')],
          }))
        }
        return HttpResponse.json(detail(query, {
          total: 2, amount_total: '560',
          data: [row(101, 'Fresh Farm', '2026-12-21', '240'), row(102, 'Green Market', '2026-12-06', '320')],
        }))
      }),
      http.get('*/transactions', ({ request }) => {
        const id = new URL(request.url).searchParams.get('transaction_id')
        return HttpResponse.json({ data: id === '101' ? [current()] : [], total: id === '101' ? 1 : 0 })
      }),
      http.patch('*/transactions/101', async ({ request }) => {
        const body = await request.json() as { category_id?: number; tags?: string[] }
        patchCalls.push({ id: 101, body })
        if (body.category_id != null) state.moved = true
        if (body.tags) state.tagged = body.tags.includes('newtag')
        return item({ ...current(), categorization_method: 'manual' })
      }),
    )
    return { state, patchCalls, detailQueries, queries, optionsFor }
  }

  async function openEditTagDrawer(report: HTMLElement) {
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $560.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Groceries' })
    fireEvent.click(await within(detailDialog).findByRole('button', { name: /Fresh Farm.*\$240\.00/ }))
    return screen.findByRole('dialog', { name: 'Transaction Fresh Farm' })
  }

  async function saveNewTag(drawer: HTMLElement) {
    fireEvent.click(within(drawer).getByRole('button', { name: 'Edit details for Fresh Farm' }))
    const editDialog = await screen.findByRole('dialog', { name: 'Edit details' })
    fireEvent.change(within(editDialog).getByLabelText('New tag'), { target: { value: 'newtag' } })
    fireEvent.click(within(editDialog).getByRole('button', { name: 'Add' }))
    expect(within(editDialog).getByText('newtag')).toBeVisible()
    fireEvent.click(within(editDialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit details' })).toBeNull())
  }

  it.each([
    ['desktop', true],
    ['390px narrow', false],
  ])('refreshes filter options after editing a category and tag on %s, keeping a tag chosen before options return', async (_layout, wide) => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: wide, media: query, onchange: null,
      addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent() { return false },
    }) as unknown as MediaQueryList)
    const h = editTagSetup()
    let releaseOptions!: () => void
    const optionsGate = new Promise<void>((resolve) => { releaseOptions = resolve })
    let optionCalls = 0
    server.use(http.get('*/reports/options', async () => {
      optionCalls++
      if (optionCalls > 1) await optionsGate
      return item(h.optionsFor())
    }))
    const router = createMemoryRouter([
      { element: <ReportsLayout />, children: [{ path: '/reports', element: <ReportsPage /> }] },
    ], { initialEntries: ['/reports?tab=spending'] })
    render(<RouterProvider router={router} />)
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const drawer = await openEditTagDrawer(report)

    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Fresh Farm' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Dining' }))
    await waitFor(() => expect(h.patchCalls).toHaveLength(1))
    expect(h.patchCalls[0].body).toEqual({ category_id: 2 })
    await waitFor(() => expect(within(report).getByRole('button', { name: 'Groceries $320.00 in spending' })).toBeInTheDocument())
    expect(within(report).getByRole('button', { name: 'Dining $240.00 in spending' })).toBeVisible()
    await waitFor(() => expect(optionCalls).toBeGreaterThanOrEqual(2))

    await saveNewTag(drawer)
    await waitFor(() => expect(h.patchCalls).toHaveLength(2))
    expect(h.patchCalls[1].body).toEqual({ tags: ['newtag'] })
    const tagButton = await within(drawer).findByRole('button', { name: 'Show transactions tagged newtag' })
    fireEvent.click(tagButton)

    // The options refresh is still pending: the tag stays chosen in the address,
    // the chip, the summary request and the figures.
    expect(await screen.findByText('Tag · newtag')).toBeVisible()
    expect(router.state.location.search).toContain('tag=newtag')
    await waitFor(() => expect(h.queries.summary.at(-1)?.get('tag')).toBe('newtag'))
    const filtered = await screen.findByRole('region', { name: 'Spending report' })
    await waitFor(() => expect(within(filtered).getByRole('button', { name: 'Dining $240.00 in spending' })).toBeInTheDocument())
    expect(filtered).toHaveTextContent('$240.00')
    expect(filtered).not.toHaveTextContent('$560.00')

    fireEvent.click(within(filtered).getByRole('button', { name: 'Dining $240.00 in spending' }))
    fireEvent.click(within(within(filtered).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Dining' })
    expect(detailDialog).toHaveTextContent('1 transaction')
    expect(detailDialog).toHaveTextContent('$240.00')
    const detailQuery = h.detailQueries.at(-1)!
    expect(detailQuery.get('tag')).toBe('newtag')
    expect(detailQuery.get('group_key')).toBe('category:2')
    expect(detailQuery.get('direction')).toBe('spending')
    fireEvent.click(within(detailDialog).getByRole('button', { name: 'Back to report' }))

    await act(async () => { releaseOptions() })
    await waitFor(() => expect(optionCalls).toBeGreaterThanOrEqual(2))
    expect(screen.getByText('Tag · newtag')).toBeVisible()
    expect(router.state.location.search).toContain('tag=newtag')
    expect(h.queries.summary.at(-1)?.get('tag')).toBe('newtag')
    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    const filtersDialog = await screen.findByRole('dialog', { name: 'Filters' })
    expect(await within(filtersDialog).findByRole('checkbox', { name: 'Dining' })).toBeVisible()
    expect(within(filtersDialog).getByRole('option', { name: 'newtag' })).toBeVisible()
    fireEvent.click(within(filtersDialog).getByRole('button', { name: 'Cancel' }))
    expect(h.patchCalls).toHaveLength(2)

    fireEvent.click(screen.getByRole('button', { name: 'Remove Tag · newtag' }))
    await waitFor(() => expect(h.queries.summary.at(-1)?.get('tag')).toBeNull())
    const cleared = await screen.findByRole('region', { name: 'Spending report' })
    await waitFor(() => expect(within(cleared).getByRole('button', { name: 'Groceries $320.00 in spending' })).toBeInTheDocument())
    expect(within(cleared).getByRole('button', { name: 'Dining $240.00 in spending' })).toBeVisible()
    expect(cleared).toHaveTextContent('$560.00')
    expect(screen.queryByText('Tag · newtag')).toBeNull()
    expect(h.patchCalls).toHaveLength(2)
  })

  it('keeps a newly saved tag when the category options refresh returns during the tag save', async () => {
    const h = editTagSetup()
    let releaseCategoryOptions!: () => void
    const categoryOptionsGate = new Promise<void>((resolve) => { releaseCategoryOptions = resolve })
    let releaseTagOptions!: () => void
    const tagOptionsGate = new Promise<void>((resolve) => { releaseTagOptions = resolve })
    let releaseTagPatch!: () => void
    const tagPatchGate = new Promise<void>((resolve) => { releaseTagPatch = resolve })
    let tagPatchStarted = false
    let categoryOptionsResolved = false
    let optionCalls = 0
    server.use(
      http.patch('*/transactions/101', async ({ request }) => {
        const body = await request.json() as { category_id?: number; tags?: string[] }
        h.patchCalls.push({ id: 101, body })
        if (body.category_id != null) h.state.moved = true
        if (body.tags) {
          tagPatchStarted = true
          await tagPatchGate
          h.state.tagged = body.tags.includes('newtag')
        }
        return item({ id: 101 })
      }),
      http.get('*/reports/options', async () => {
        optionCalls++
        if (optionCalls === 1) return item(h.optionsFor())
        if (optionCalls === 2) {
          await categoryOptionsGate
          const options = h.optionsFor()
          categoryOptionsResolved = true
          return item(options)
        }
        if (optionCalls === 3) await tagOptionsGate
        return item(h.optionsFor())
      }),
    )
    const router = createMemoryRouter([
      { element: <ReportsLayout />, children: [{ path: '/reports', element: <ReportsPage /> }] },
    ], { initialEntries: ['/reports?tab=spending'] })
    render(<RouterProvider router={router} />)
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const drawer = await openEditTagDrawer(report)

    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Fresh Farm' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Dining' }))
    await waitFor(() => expect(h.patchCalls).toHaveLength(1))
    await waitFor(() => expect(optionCalls).toBe(2))

    fireEvent.click(within(drawer).getByRole('button', { name: 'Edit details for Fresh Farm' }))
    const editDialog = await screen.findByRole('dialog', { name: 'Edit details' })
    fireEvent.change(within(editDialog).getByLabelText('New tag'), { target: { value: 'newtag' } })
    fireEvent.click(within(editDialog).getByRole('button', { name: 'Add' }))
    fireEvent.click(within(editDialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(tagPatchStarted).toBe(true))

    // The category refresh answers while the tag PATCH is still in flight.
    await act(async () => { releaseCategoryOptions() })
    await waitFor(() => expect(categoryOptionsResolved).toBe(true))
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)) })
    expect(screen.getByRole('dialog', { name: 'Edit details' })).toBeVisible()

    // Now the tag save finishes and starts its own options refresh, which stays loading.
    await act(async () => { releaseTagPatch() })
    await waitFor(() => expect(h.patchCalls).toHaveLength(2))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit details' })).toBeNull())
    await waitFor(() => expect(optionCalls).toBe(3))
    const tagButton = await within(drawer).findByRole('button', { name: 'Show transactions tagged newtag' })
    fireEvent.click(tagButton)

    expect(await screen.findByText('Tag · newtag')).toBeVisible()
    expect(router.state.location.search).toContain('tag=newtag')
    await waitFor(() => expect(h.queries.summary.at(-1)?.get('tag')).toBe('newtag'))
    const filtered = await screen.findByRole('region', { name: 'Spending report' })
    await waitFor(() => expect(within(filtered).getByRole('button', { name: 'Dining $240.00 in spending' })).toBeInTheDocument())
    expect(filtered).not.toHaveTextContent('$560.00')
    fireEvent.click(within(filtered).getByRole('button', { name: 'Dining $240.00 in spending' }))
    fireEvent.click(within(within(filtered).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Dining' })
    expect(detailDialog).toHaveTextContent('1 transaction')
    expect(detailDialog).toHaveTextContent('$240.00')
    expect(h.detailQueries.at(-1)?.get('tag')).toBe('newtag')

    await act(async () => { releaseTagOptions() })
    expect(screen.getByText('Tag · newtag')).toBeVisible()
    expect(router.state.location.search).toContain('tag=newtag')
    expect(h.patchCalls).toHaveLength(2)
  })

  it('keeps a valid filter and new tag when the options refresh fails, retries, and clears to the full total', async () => {
    const h = editTagSetup()
    let optionCalls = 0
    server.use(http.get('*/reports/options', () => {
      optionCalls++
      if (optionCalls === 2) return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
      return item(h.optionsFor())
    }))
    renderPage(<ReportsPage />, '/?tab=spending&account_id=1')
    expect(await screen.findByText('Account · Checking')).toBeVisible()
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const drawer = await openEditTagDrawer(report)
    await saveNewTag(drawer)
    await waitFor(() => expect(h.patchCalls).toHaveLength(1))
    expect(h.patchCalls[0].body).toEqual({ tags: ['newtag'] })
    expect(await screen.findByText(/Couldn’t update this page/)).toBeVisible()
    expect(screen.getByText('Account · Checking')).toBeVisible()
    expect(h.queries.summary.at(-1)?.get('account_id')).toBe('1')
    expect(h.queries.summary.at(-1)?.get('tag')).toBeNull()

    fireEvent.click(await within(drawer).findByRole('button', { name: 'Show transactions tagged newtag' }))
    expect(await screen.findByText('Tag · newtag')).toBeVisible()
    expect(screen.getByText('Account · Checking')).toBeVisible()
    await waitFor(() => expect(h.queries.summary.at(-1)?.get('tag')).toBe('newtag'))
    expect(h.queries.summary.at(-1)?.get('account_id')).toBe('1')
    const filtered = await screen.findByRole('region', { name: 'Spending report' })
    await waitFor(() => expect(within(filtered).getByRole('button', { name: 'Groceries $240.00 in spending' })).toBeInTheDocument())
    expect(filtered).toHaveTextContent('$240.00')
    expect(filtered).not.toHaveTextContent('$560.00')

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(optionCalls).toBe(3))
    await waitFor(() => expect(screen.queryByText(/Couldn’t update this page/)).toBeNull())
    expect(screen.getByText('Tag · newtag')).toBeVisible()
    expect(screen.getByText('Account · Checking')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    const filtersDialog = await screen.findByRole('dialog', { name: 'Filters' })
    expect(await within(filtersDialog).findByRole('option', { name: 'newtag' })).toBeVisible()
    fireEvent.click(within(filtersDialog).getByRole('button', { name: 'Cancel' }))

    fireEvent.click(within(filtered).getByRole('button', { name: 'Groceries $240.00 in spending' }))
    fireEvent.click(within(within(filtered).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(detailDialog).toHaveTextContent('1 transaction')
    expect(detailDialog).toHaveTextContent('$240.00')
    const detailQuery = h.detailQueries.at(-1)!
    expect(detailQuery.get('tag')).toBe('newtag')
    expect(detailQuery.get('account_id')).toBe('1')
    fireEvent.click(within(detailDialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    await waitFor(() => expect(h.queries.summary.at(-1)?.get('tag')).toBeNull())
    expect(h.queries.summary.at(-1)?.get('account_id')).toBeNull()
    const cleared = await screen.findByRole('region', { name: 'Spending report' })
    await waitFor(() => expect(within(cleared).getByRole('button', { name: 'Groceries $560.00 in spending' })).toBeInTheDocument())
    expect(cleared).toHaveTextContent('$560.00')
    expect(screen.queryByText('Tag · newtag')).toBeNull()
    expect(h.patchCalls).toHaveLength(1)
  })

  it('still drops an edit-added tag when refreshed options no longer offer it', async () => {
    const h = editTagSetup()
    let releaseOptions!: () => void
    const optionsGate = new Promise<void>((resolve) => { releaseOptions = resolve })
    let optionCalls = 0
    server.use(http.get('*/reports/options', async () => {
      optionCalls++
      if (optionCalls === 1) return item(h.optionsFor())
      await optionsGate
      return item({ ...h.optionsFor(), tags: ['trip'] })
    }))
    const router = createMemoryRouter([
      { element: <ReportsLayout />, children: [{ path: '/reports', element: <ReportsPage /> }] },
    ], { initialEntries: ['/reports?tab=spending'] })
    render(<RouterProvider router={router} />)
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const drawer = await openEditTagDrawer(report)
    await saveNewTag(drawer)
    await waitFor(() => expect(h.patchCalls).toHaveLength(1))
    fireEvent.click(await within(drawer).findByRole('button', { name: 'Show transactions tagged newtag' }))
    expect(await screen.findByText('Tag · newtag')).toBeVisible()
    await waitFor(() => expect(h.queries.summary.at(-1)?.get('tag')).toBe('newtag'))

    await act(async () => { releaseOptions() })
    await waitFor(() => expect(optionCalls).toBe(2))
    await waitFor(() => expect(h.queries.summary.at(-1)?.get('tag')).toBeNull())
    await waitFor(() => expect(router.state.location.search).not.toContain('tag='))
    expect(screen.queryByText('Tag · newtag')).toBeNull()
    const unfiltered = await screen.findByRole('region', { name: 'Spending report' })
    await waitFor(() => expect(within(unfiltered).getByRole('button', { name: 'Groceries $560.00 in spending' })).toBeInTheDocument())
    expect(unfiltered).toHaveTextContent('$560.00')
    expect(h.patchCalls).toHaveLength(1)
  })

  it('ignores an older options refresh that returns after a newer one', async () => {
    const h = editTagSetup()
    const pending: ((options: ReportOptions) => void)[] = []
    server.use(http.get('*/reports/options', () => {
      const snapshot = h.optionsFor()
      if (pending.length === 0 && !h.state.moved && !h.state.tagged) return item(snapshot)
      return new Promise((resolve) => {
        pending.push((options) => resolve(item(options)))
      })
    }))
    const router = createMemoryRouter([
      { element: <ReportsLayout />, children: [{ path: '/reports', element: <ReportsPage /> }] },
    ], { initialEntries: ['/reports?tab=spending'] })
    render(<RouterProvider router={router} />)
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const drawer = await openEditTagDrawer(report)
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Fresh Farm' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Dining' }))
    await waitFor(() => expect(h.patchCalls).toHaveLength(1))
    await waitFor(() => expect(pending).toHaveLength(1))
    await saveNewTag(drawer)
    await waitFor(() => expect(h.patchCalls).toHaveLength(2))
    await waitFor(() => expect(pending).toHaveLength(2))
    fireEvent.click(await within(drawer).findByRole('button', { name: 'Show transactions tagged newtag' }))
    expect(await screen.findByText('Tag · newtag')).toBeVisible()
    await waitFor(() => expect(h.queries.summary.at(-1)?.get('tag')).toBe('newtag'))

    // The newer refresh answers first; the older one answers afterwards.
    await act(async () => { pending[1](h.optionsFor()) })
    await waitFor(() => expect(screen.queryByText('Tag · newtag')).toBeVisible())
    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    let dialog = await screen.findByRole('dialog', { name: 'Filters' })
    expect(await within(dialog).findByRole('option', { name: 'newtag' })).toBeVisible()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await act(async () => { pending[0]({ ...h.optionsFor(), tags: ['trip'] }) })
    expect(screen.getByText('Tag · newtag')).toBeVisible()
    expect(h.queries.summary.at(-1)?.get('tag')).toBe('newtag')
    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    dialog = await screen.findByRole('dialog', { name: 'Filters' })
    expect(await within(dialog).findByRole('option', { name: 'newtag' })).toBeVisible()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  })

  it('does not let an older summary response overwrite a newer tag selection', async () => {
    const queries = reportServer()
    let releaseTrip!: () => void
    const tripGate = new Promise<void>((resolve) => { releaseTrip = resolve })
    server.use(http.get('*/reports/summary', async ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.summary.push(query)
      const base = { from: query.get('from')!, to: query.get('to')! }
      if (query.get('tag') === 'trip') await tripGate
      const amount = query.get('tag') === 'trip' ? '111' : query.get('tag') === 'weekend' ? '222' : '560'
      return item(rangeSummary({
        ...base, income: '0', spending: amount, net: `-${amount}`,
        groups: [reportGroup('category:1', 'Groceries', '0', amount, '#6c9cf3', 1)],
      }))
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(screen.getByRole('button', { name: 'Filters' }))
    let dialog = await screen.findByRole('dialog', { name: 'Filters' })
    fireEvent.change(within(dialog).getByLabelText('Tag'), { target: { value: 'trip' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('tag')).toBe('trip'))
    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    dialog = await screen.findByRole('dialog', { name: 'Filters' })
    fireEvent.change(within(dialog).getByLabelText('Tag'), { target: { value: 'weekend' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('tag')).toBe('weekend'))
    const report = await screen.findByRole('region', { name: 'Spending report' })
    await waitFor(() => expect(within(report).getByRole('button', { name: 'Groceries $222.00 in spending' })).toBeInTheDocument())
    expect(screen.getByText('Tag · weekend')).toBeVisible()

    await act(async () => { releaseTrip() })
    expect(screen.getByText('Tag · weekend')).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Groceries $222.00 in spending' })).toBeVisible()
    expect(report).not.toHaveTextContent('$111.00')
    expect(queries.summary.at(-1)?.get('tag')).toBe('weekend')
  })

  it('keeps a Shopping refund selection amount equal to its signed spending detail total', async () => {
    const detailQueries: URLSearchParams[] = []
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, income: '5000', spending: '4404', net: '596', count: 8,
      groups: [
        reportGroup('category:1', 'Salary', '5000', '0'),
        reportGroup('category:2', 'Groceries', '0', '4774', '#6c9cf3'),
        reportGroup('category:3', 'Shopping', '0', '-370', '#df79a1'),
      ],
    }))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      detailQueries.push(query)
      return HttpResponse.json(detail(query, {
        total: 3, amount_total: '-370',
        data: [
          row(401, 'Stone Goods', '2026-09-20', '-750', { categories: ['Shopping'], refund: true }),
          row(402, 'Stone Goods', '2026-09-10', '300', { categories: ['Shopping'] }),
          row(403, 'Green Market', '2026-09-05', '80', { categories: ['Shopping'] }),
        ],
      }))
    }))
    renderPage(<ReportsPage />)
    const refundNode = await screen.findByRole('button', { name: 'Shopping refunds $370.00, spending' })
    fireEvent.click(refundNode)
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Shopping refunds · −$370.00')
    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))

    const dialog = await screen.findByRole('dialog', { name: 'Shopping refunds' })
    expect(within(dialog).getByRole('button', { name: /Stone Goods.*Refund.*−\$750\.00/ })).toBeVisible()
    expect(within(dialog).getByRole('button', { name: /Stone Goods.*\$300\.00/ })).toBeVisible()
    expect(within(dialog).getByRole('button', { name: /Green Market.*\$80\.00/ })).toBeVisible()
    expect(within(dialog).getByText('Spending · USD')).toBeVisible()
    // -750 + 300 + 80 = -370, the same signed amount shown in the selection bar.
    expect(within(dialog).getByText('−$370.00')).toBeVisible()
    expect(dialog).toHaveTextContent('3 transactions')
    expect(detailQueries).toHaveLength(1)
    expect(detailQueries[0].get('direction')).toBe('spending')
    expect(detailQueries[0].get('group_key')).toBe('category:3')

    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shopping refunds · −$370.00')
  })

  it('keeps expanded pages and scroll position after correcting a row from page two', async () => {
    let moved = false
    reportServer((query) => groceriesSummary(query, {
      groups: [
        reportGroup('category:1', 'Groceries', '0', moved ? '920' : '960', '#6c9cf3', moved ? 29 : 30),
        reportGroup('category:2', 'Dining', '0', moved ? '600' : '560', '#ffac5b'),
      ],
    }))
    const pageRows = (offset: number) => {
      const ids = Array.from({ length: 30 }, (_, index) => index + 1).filter((id) => !(moved && id === 26))
      return ids.slice(offset, offset + 25).map((id) => row(
        500 + id,
        `Synthetic Row ${String(id).padStart(2, '0')}`,
        `2026-12-${String(27 - id).padStart(2, '0')}`,
        '32',
        { ...(id === 26 && moved ? { categories: ['Dining'] } : {}) },
      ))
    }
    const detailQueries: URLSearchParams[] = []
    const fresh: Transaction = tx({ id: 526, transaction_date: '2026-12-01', merchant_name: 'Synthetic Row 26', amount: '-32', category_id: 1 })
    server.use(
      http.get('*/categories', () => HttpResponse.json({ data: reportCategories, total: reportCategories.length })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        detailQueries.push(query)
        const offset = Number(query.get('offset') ?? 0)
        return HttpResponse.json(detail(query, {
          total: moved ? 29 : 30, amount_total: moved ? '920' : '960', offset,
          data: pageRows(offset),
        }))
      }),
      http.get('*/transactions', ({ request }) => {
        const id = new URL(request.url).searchParams.get('transaction_id')
        return HttpResponse.json({ data: id === '526' ? [{ ...fresh, category_id: moved ? 2 : 1 }] : [], total: id === '526' ? 1 : 0 })
      }),
      http.patch('*/transactions/526', async ({ request }) => {
        expect(await request.json()).toEqual({ category_id: 2 })
        moved = true
        return item({ ...fresh, category_id: 2, categorization_method: 'manual' })
      }),
    )
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(await within(detailDialog).findByRole('button', { name: /Synthetic Row 01.*\$32\.00/ })).toBeVisible()
    expect(within(detailDialog).queryByRole('button', { name: /Synthetic Row 26/ })).toBeNull()
    fireEvent.click(within(detailDialog).getByRole('button', { name: 'Load more' }))
    const pageTwoRow = await within(detailDialog).findByRole('button', { name: /Synthetic Row 26.*\$32\.00/ })
    expect(detailDialog).toHaveTextContent('Personal · Dec 1 – Dec 27, 2026 · 30 transactions')
    expect(detailQueries.map((query) => query.get('offset'))).toEqual(['0', '25'])

    detailDialog.scrollTop = 240
    fireEvent.scroll(detailDialog)
    fireEvent.click(pageTwoRow)
    const drawer = await screen.findByRole('dialog', { name: 'Transaction Synthetic Row 26' })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Synthetic Row 26' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Dining' }))

    await waitFor(() => expect(moved).toBe(true))
    await waitFor(() => expect(within(report).getByRole('button', { name: 'Groceries $920.00 in spending' })).toBeInTheDocument())
    await waitFor(() => expect(detailDialog).toHaveTextContent('29 transactions'))
    // Refreshing kept both expanded pages instead of falling back to the first 25 rows.
    expect(detailQueries.slice(2).map((query) => query.get('offset'))).toEqual(['0', '25'])
    expect(within(detailDialog).queryByRole('button', { name: 'Load more' })).toBeNull()
    expect(within(detailDialog).queryByRole('button', { name: /Synthetic Row 26/ })).toBeNull()
    expect(within(detailDialog).getByRole('button', { name: /Synthetic Row 30.*\$32\.00/ })).toBeVisible()
    expect(within(detailDialog).getByText('$920.00')).toBeVisible()
    expect(detailDialog.scrollTop).toBe(240)

    fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Transaction Synthetic Row 26' })).toBeNull())
    expect(detailDialog.scrollTop).toBe(240)
    expect(detailDialog).toHaveTextContent('29 transactions')
  })

  it('clears a Cash Flow trend month and closes its detail when the month no longer has amounts', async () => {
    const transfer: Category = { ...fx.categories[0], id: 9, name: 'Transfer', slug: 'transfer', color: '#8395ac' }
    const detailQueries: URLSearchParams[] = []
    let moved = false
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month',
      income: '0', spending: moved ? '200' : '700', net: moved ? '-200' : '-700', count: moved ? 1 : 2,
      groups: moved
        ? [reportGroup('category:2', 'Dining', '0', '200', '#ffac5b')]
        : [reportGroup('category:1', 'Groceries', '0', '500', '#6c9cf3'), reportGroup('category:2', 'Dining', '0', '200', '#ffac5b')],
      trend: yearTrend((month) => month === 1 ? ['0', moved ? '0' : '500'] : month === 2 ? ['0', '200'] : ['0', '0']),
    }))
    const fresh: Transaction = tx({ id: 301, transaction_date: '2026-01-15', merchant_name: 'Fresh Farm', amount: '-500', category_id: 1 })
    server.use(
      http.get('*/categories', () => HttpResponse.json({ data: [...reportCategories, transfer], total: reportCategories.length + 1 })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        detailQueries.push(query)
        return HttpResponse.json(moved
          ? detail(query, { total: 0, amount_total: '0', data: [] })
          : detail(query, {
              total: 1, amount_total: '-500',
              data: [row(301, 'Fresh Farm', '2026-01-15', '-500', { categories: ['Groceries'] })],
            }))
      }),
      http.get('*/transactions', ({ request }) => {
        const id = new URL(request.url).searchParams.get('transaction_id')
        return HttpResponse.json({ data: id === '301' ? [{ ...fresh, category_id: moved ? 9 : 1 }] : [], total: id === '301' ? 1 : 0 })
      }),
      http.patch('*/transactions/301', async ({ request }) => {
        expect(await request.json()).toEqual({ category_id: 9 })
        moved = true
        return item({ ...fresh, category_id: 9, categorization_method: 'manual' })
      }),
    )
    renderPage(<ReportsPage />, '/?period=1y&tab=cash-flow&cashflow_chart=trend')
    await screen.findByLabelText('Report totals')
    const january = screen.getByRole('button', { name: 'January 2026' })
    fireEvent.click(january)
    fireEvent.click(within(screen.getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'January 2026' })
    fireEvent.click(await within(detailDialog).findByRole('button', { name: /Fresh Farm.*−\$500\.00/ }))
    const drawer = await screen.findByRole('dialog', { name: 'Transaction Fresh Farm' })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Fresh Farm' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Transfer' }))

    await waitFor(() => expect(moved).toBe(true))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'January 2026' })).toBeNull())
    expect(screen.queryByRole('dialog', { name: 'Transaction Fresh Farm' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'January 2026' })).toBeNull()
    expect(screen.getByRole('button', { name: 'February 2026' })).toBeVisible()
    const details = screen.getByLabelText('Selection details')
    expect(details).not.toHaveTextContent('January 2026')
    expect(details).toHaveTextContent('Net · −$200.00')
    expect(within(details).queryByRole('button', { name: 'Clear selection' })).toBeNull()
    expect(detailQueries.at(-1)?.get('from')).toBe('2026-01-01')
  })

  it('loads further pages of a selection and keeps the server amount total', async () => {
    const detailQueries: URLSearchParams[] = []
    reportServer((query) => groceriesSummary(query))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      detailQueries.push(query)
      const offset = Number(query.get('offset'))
      return HttpResponse.json(detail(query, {
        total: 3, amount_total: '960', offset,
        data: offset === 0
          ? [row(101, 'Fresh Farm', '2026-12-21', '400'), row(102, 'Fresh Farm', '2026-12-12', '240')]
          : [row(103, 'Green Market', '2026-12-06', '320', { split: true })],
      }))
    }))
    renderPage(<ReportsPage />, '/?tab=spending&merchant=Green+Market')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(await within(dialog).findByRole('button', { name: /Fresh Farm.*\$400\.00/ })).toBeVisible()
    expect(within(dialog).queryByRole('button', { name: /Green Market/ })).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Load more' }))
    expect(await within(dialog).findByRole('button', { name: /Green Market.*\$320\.00/ })).toBeVisible()
    expect(within(dialog).getByRole('button', { name: /Fresh Farm.*\$400\.00/ })).toBeVisible()
    expect(within(dialog).queryByRole('button', { name: 'Load more' })).toBeNull()
    expect(within(dialog).getByText('$960.00')).toBeVisible()
    expect(detailQueries.map((query) => query.get('offset'))).toEqual(['0', '2'])
    expect(detailQueries.every((query) => query.get('merchant') === 'Green Market' && query.get('group_key') === 'category:1')).toBe(true)
  })

  it('retries a failed detail load and never shows the previous selection while another loads', async () => {
    let groceryCalls = 0
    let releaseDining!: () => void
    const diningGate = new Promise<void>((resolve) => { releaseDining = resolve })
    reportServer((query) => groceriesSummary(query))
    server.use(http.get('*/reports/transactions', async ({ request }) => {
      const query = new URL(request.url).searchParams
      if (query.get('group_key') === 'category:1') {
        groceryCalls++
        if (groceryCalls === 1) return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
        return HttpResponse.json(detail(query, {
          total: 1, amount_total: '960', data: [row(101, 'Fresh Farm', '2026-12-21', '400')],
        }))
      }
      await diningGate
      return HttpResponse.json(detail(query, {
        total: 1, amount_total: '560', data: [row(201, 'Nori House', '2026-12-18', '560', { categories: ['Dining'] })],
      }))
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    let dialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('Couldn’t load these transactions.')
    expect(within(dialog).queryByRole('button', { name: /Fresh Farm/ })).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Retry' }))
    expect(await within(dialog).findByRole('button', { name: /Fresh Farm.*\$400\.00/ })).toBeVisible()
    expect(groceryCalls).toBe(2)
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(report).getByRole('button', { name: 'Dining $560.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    dialog = await screen.findByRole('dialog', { name: 'Dining' })
    expect(within(dialog).getByRole('status')).toHaveTextContent('Loading…')
    expect(within(dialog).queryByRole('button', { name: /Fresh Farm/ })).toBeNull()
    releaseDining()
    expect(await within(dialog).findByRole('button', { name: /Nori House.*\$560\.00/ })).toBeVisible()
  })

  it('drops a selection that leaves the report after an edit and closes its detail list', async () => {
    let moved = false
    reportServer((query) => groceriesSummary(query, {
      income: '0', spending: '240', net: '-240', count: 1,
      groups: [moved
        ? reportGroup('category:2', 'Dining', '0', '240', '#ffac5b', 1)
        : reportGroup('category:1', 'Groceries', '0', '240', '#6c9cf3', 1)],
    }))
    const fresh: Transaction = tx({ id: 102, transaction_date: '2026-12-12', merchant_name: 'Fresh Farm', amount: '-240', category_id: 1 })
    server.use(
      http.get('*/categories', () => HttpResponse.json({ data: reportCategories, total: reportCategories.length })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        return HttpResponse.json(moved
          ? detail(query, { total: 0, amount_total: '0', data: [] })
          : detail(query, { total: 1, amount_total: '240', data: [row(102, 'Fresh Farm', '2026-12-12', '240')] }))
      }),
      http.get('*/transactions', ({ request }) => {
        const id = new URL(request.url).searchParams.get('transaction_id')
        return HttpResponse.json({ data: id === '102' ? [{ ...fresh, category_id: moved ? 2 : 1 }] : [], total: id === '102' ? 1 : 0 })
      }),
      http.patch('*/transactions/102', () => {
        moved = true
        return item({ ...fresh, category_id: 2, categorization_method: 'manual' })
      }),
    )
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $240.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Groceries' })
    fireEvent.click(await within(detailDialog).findByRole('button', { name: /Fresh Farm.*\$240\.00/ }))
    const drawer = await screen.findByRole('dialog', { name: 'Transaction Fresh Farm' })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Fresh Farm' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Dining' }))

    await waitFor(() => expect(within(report).getByRole('button', { name: 'Dining $240.00 in spending' })).toBeInTheDocument())
    expect(screen.queryByRole('dialog', { name: 'Groceries' })).toBeNull()
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Spending · $240.00')
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Tap to inspect')
    expect(within(report).queryByRole('button', { name: /Groceries/ })).toBeNull()
  })

  it('closes an open drill-down on book switch without asking the Household for details', async () => {
    const detailQueries: URLSearchParams[] = []
    reportServer((query) => {
      if (query.get('scope') === 'household') {
        return rangeSummary({
          from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category',
          count: undefined, missing: undefined, income: '0', spending: '465', net: '-465',
          history_from: '2026-12-01', flows_from: '2026-12-01',
          groups: [reportGroup('category:1', 'Shared Unique', '0', '465', '#6c9cf3')],
        })
      }
      return groceriesSummary(query)
    })
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      detailQueries.push(query)
      return HttpResponse.json(detail(query, { total: 1, amount_total: '960', data: [row(101, 'Fresh Farm', '2026-12-21', '400')] }))
    }))
    const { switchTo } = renderBooks('?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(await within(dialog).findByRole('button', { name: /Fresh Farm.*\$400\.00/ })).toBeVisible()

    await switchTo('household')
    expect(screen.queryByRole('dialog', { name: 'Groceries' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Fresh Farm/ })).toBeNull()
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(detailQueries).toHaveLength(1)
    expect(detailQueries[0].get('scope')).toBeNull()
  })

  it('uses the selected Cash Flow period or side as the detail dates and direction', async () => {
    const detailQueries: URLSearchParams[] = []
    reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!, every: 'month',
      income: '12000', spending: '6000', net: '6000',
      groups: [reportGroup('category:1', 'Groceries', '0', '6000', '#6c9cf3', 6)],
      trend: yearTrend(),
    }))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      detailQueries.push(query)
      return HttpResponse.json(detail(query))
    }))
    renderPage(<ReportsPage />, '/?period=1y&tab=cash-flow&cashflow_chart=trend')
    await screen.findByLabelText('Report totals')
    fireEvent.click(screen.getByRole('button', { name: 'January 2026' }))
    fireEvent.click(within(screen.getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'January 2026' })
    await waitFor(() => expect(detailQueries).toHaveLength(1))
    expect(detailQueries[0].get('direction')).toBe('net')
    expect(detailQueries[0].get('from')).toBe('2026-01-01')
    expect(detailQueries[0].get('to')).toBe('2026-02-01')
    expect(detailQueries[0].get('group_key')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(screen.getByRole('button', { name: 'Spending January 2026 $500.00' }))
    fireEvent.click(within(screen.getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    await screen.findByRole('dialog', { name: 'Spending · January 2026' })
    await waitFor(() => expect(detailQueries).toHaveLength(2))
    expect(detailQueries[1].get('direction')).toBe('spending')
    expect(detailQueries[1].get('from')).toBe('2026-01-01')
    expect(detailQueries[1].get('to')).toBe('2026-02-01')
    expect(detailQueries[1].get('group_key')).toBeNull()
  })
})

function OtherRoute() {
  const navigate = useNavigate()
  return (
    <div>
      <h1>Other page</h1>
      <button type="button" onClick={() => navigate(-1)}>System back</button>
    </div>
  )
}

function ReportsLayout() {
  return (
    <>
      <nav>
        <Link to="/other">Other page link</Link>
        <Link to="/reports">Reports nav</Link>
      </nav>
      <Outlet />
    </>
  )
}

describe('ReportsPage saved views and restore', () => {
  it('saves, reopens and updates a named view without storing results', async () => {
    let summaryCalls = 0
    const queries = reportServer((query) => {
      summaryCalls++
      return rangeSummary({
        from: query.get('from')!, to: query.get('to')!,
        every: (query.get('interval') ?? 'day') as ReportSummary['every'],
        group_by: (query.get('group_by') ?? 'category') as ReportGroupBy,
        income: '5000', spending: summaryCalls === 1 ? '3000' : '3300', net: summaryCalls === 1 ? '2000' : '1700', count: 4,
      })
    })
    renderPage(<ReportsPage />, '/?tab=spending&spending_chart=rank&cashflow_chart=trend&period=1y&group_by=account&interval=month&category_id=1&tag=trip')
    await screen.findByRole('region', { name: 'Spending report' })
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    const dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(dialog).toHaveTextContent('Personal · Settings only · Saved to your account.')
    const nameInput = within(dialog).getByLabelText('Name this view')
    expect(nameInput).toHaveValue('Spending · 1Y')
    fireEvent.change(nameInput, { target: { value: 'Dining plan' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    expect(await within(dialog).findByRole('button', { name: /Dining plan/ })).toBeVisible()
    expect(dialog).toHaveTextContent('Personal · Saved to your account.')
    expect(dialog).toHaveTextContent('Spending · Rank · 1Y · Groceries · trip')

    // Only view settings and the name are stored, never amounts or results.
    const rows = backendReportsFor(1)
    expect(rows).toHaveLength(1)
    const stored = JSON.stringify(rows)
    expect(stored).toContain('Dining plan')
    expect(stored).toContain('category_id=1')
    expect(stored).toContain('tag=trip')
    expect(stored).not.toMatch(/amount|income|spending=|transactions/i)
    expect(stored).not.toContain('$3,000')
    expect(Object.keys(window.localStorage).filter((key) => key.startsWith('offbook.reports.saved'))).toEqual([])

    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull())

    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    fireEvent.click(screen.getByRole('tab', { name: 'Cash Flow' }))
    await choosePeriod('This month')
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    const list = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.click(within(list).getByRole('button', { name: /Dining plan/ }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull())

    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    expect(screen.getByLabelText('Group by')).toHaveValue('account')
    expect(screen.getByLabelText('Interval')).toHaveValue('month')
    expect(within(screen.getByRole('group', { name: 'Spending chart' })).getByRole('button', { name: 'Rank' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    expect(await screen.findByRole('region', { name: 'Spending report' })).toHaveTextContent('$3,300.00')
    const reopened = queries.summary.at(-1)!
    expect(reopened.get('from')).toBe('2026-01-01')
    expect(reopened.get('interval')).toBe('month')
    expect(reopened.get('group_by')).toBe('account')
    expect(reopened.get('category_id')).toBe('1')
    expect(reopened.get('tag')).toBe('trip')
    // The Cash Flow chart remembered on the other tab is saved too.
    fireEvent.click(screen.getByRole('tab', { name: 'Cash Flow' }))
    expect(within(screen.getByRole('group', { name: 'Cash flow chart' })).getByRole('button', { name: 'Trend' })).toHaveAttribute('aria-pressed', 'true')

    // Saving the same name asks before replacing it.
    await choosePeriod('3M')
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    const again = await screen.findByRole('dialog', { name: 'Saved reports' })
    const input = within(again).getByLabelText('Name this view')
    expect(input).toHaveValue('Cash Flow · 3M')
    fireEvent.change(input, { target: { value: 'Dining plan' } })
    fireEvent.click(within(again).getByRole('button', { name: 'Save current report' }))
    const confirm = await screen.findByRole('dialog', { name: 'Update saved report?' })
    expect(confirm).toHaveTextContent('Dining plan')
    expect(confirm).toHaveTextContent('Replace its settings with the current view?')
    fireEvent.click(within(confirm).getByRole('button', { name: 'Cancel' }))
    expect(await screen.findByRole('dialog', { name: 'Saved reports' })).toBeVisible()
    // The saved view still has its original period.
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Saved reports' })).getByRole('button', { name: /Dining plan/ }))
    expect(await screen.findByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull()

    // Update replaces the settings in place.
    await choosePeriod('6M')
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    const replaceList = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(replaceList).getByLabelText('Name this view'), { target: { value: 'Dining plan' } })
    fireEvent.click(within(replaceList).getByRole('button', { name: 'Save current report' }))
    const replaceAsk = await screen.findByRole('dialog', { name: 'Update saved report?' })
    fireEvent.click(within(replaceAsk).getByRole('button', { name: 'Update' }))
    const updated = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(updated).getAllByRole('button', { name: /Dining plan/ })).toHaveLength(1)
    expect(updated).toHaveTextContent('Spending · Rank · 6M')
    fireEvent.click(within(updated).getByRole('button', { name: 'Close' }))
    await choosePeriod('This month')
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    fireEvent.click(within(await screen.findByRole('dialog', { name: 'Saved reports' })).getByRole('button', { name: /Dining plan/ }))
    expect(await screen.findByRole('button', { name: 'Report period: 6M' })).toBeVisible()
    expect(queries.summary.at(-1)?.get('interval')).toBe('month')
  })

  it('renames with a unique name and removes a saved view only after confirmation', async () => {
    reportServer()
    renderPage(<ReportsPage />, '/?tab=spending')
    await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    let dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'First view' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    await within(dialog).findByRole('button', { name: /First view/ })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'Second view' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    expect(await within(dialog).findByRole('button', { name: /Second view/ })).toBeVisible()
    expect(within(dialog).getByText('Second view')).toBeVisible()
    const firstRow = within(dialog).getByRole('button', { name: /First view/ }).closest('li')!
    fireEvent.click(within(firstRow).getByRole('button', { name: 'Rename' }))
    const rename = await screen.findByRole('dialog', { name: 'Rename report' })
    const input = within(rename).getByLabelText('Name')
    expect(input).toHaveValue('First view')
    fireEvent.change(input, { target: { value: 'Second view' } })
    fireEvent.click(within(rename).getByRole('button', { name: 'Rename' }))
    expect(within(rename).getByText('Choose a unique name.')).toBeVisible()
    expect(screen.getByRole('dialog', { name: 'Rename report' })).toBeVisible()
    fireEvent.change(input, { target: { value: 'Renamed view' } })
    fireEvent.click(within(rename).getByRole('button', { name: 'Rename' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).getByRole('button', { name: /Renamed view/ })).toBeVisible()
    expect(within(dialog).queryByRole('button', { name: /First view/ })).toBeNull()
    expect(within(dialog).getByRole('button', { name: /Second view/ })).toBeVisible()

    const renamedRow = within(dialog).getByRole('button', { name: /Renamed view/ }).closest('li')!
    fireEvent.click(within(renamedRow).getByRole('button', { name: 'Remove saved view' }))
    const remove = await screen.findByRole('dialog', { name: 'Remove saved report?' })
    expect(remove).toHaveTextContent('Only these view settings will be removed.')
    fireEvent.click(within(remove).getByRole('button', { name: 'Cancel' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).getByRole('button', { name: /Renamed view/ })).toBeVisible()
    fireEvent.click(within(within(dialog).getByRole('button', { name: /Renamed view/ }).closest('li')!).getByRole('button', { name: 'Remove saved view' }))
    const removeAgain = await screen.findByRole('dialog', { name: 'Remove saved report?' })
    fireEvent.click(within(removeAgain).getByRole('button', { name: 'Remove' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).queryByRole('button', { name: /Renamed view/ })).toBeNull()
    expect(within(dialog).getByRole('button', { name: /Second view/ })).toBeVisible()
  })

  it('rolls a saved This month to the new month but keeps a saved Custom range', async () => {
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!,
      every: (query.get('interval') ?? 'day') as ReportSummary['every'],
      group_by: (query.get('group_by') ?? 'category') as ReportGroupBy,
    }))
    const first = renderPage(<ReportsPage />, '/?tab=spending')
    await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    let dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).getByLabelText('Name this view')).toHaveValue('Spending · This month')
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'Monthly review' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    await within(dialog).findByRole('button', { name: /Monthly review/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))

    await choosePeriod('Custom')
    const custom = await screen.findByRole('dialog', { name: 'Custom period' })
    fireEvent.change(within(custom).getByLabelText('From'), { target: { value: '2026-10-05' } })
    fireEvent.change(within(custom).getByLabelText('To'), { target: { value: '2026-10-15' } })
    fireEvent.click(within(custom).getByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('from')).toBe('2026-10-05'))
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'October window' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    await within(dialog).findByRole('button', { name: /October window/ })
    fireEvent.click(within(dialog).getByRole('button', { name: /Monthly review/ }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull())
    first.unmount()

    // A new month recalculates a preset saved report from the new today.
    vi.setSystemTime(new Date(2027, 0, 15, 12))
    const second = renderPage(<ReportsPage />, '/')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.click(within(dialog).getByRole('button', { name: /Monthly review/ }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull())
    expect(queries.summary.at(-1)?.get('from')).toBe('2027-01-01')
    expect(queries.summary.at(-1)?.get('to')).toBe('2027-01-16')
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()
    expect(screen.getByRole('heading', { name: 'Reports' }).closest('header')).toHaveTextContent('Jan 1 – Jan 15, 2027')

    // Custom keeps the exact days selected in December.
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.click(within(dialog).getByRole('button', { name: /October window/ }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('from')).toBe('2026-10-05'))
    expect(queries.summary.at(-1)?.get('to')).toBe('2026-10-16')
    expect(screen.getByRole('button', { name: 'Report period: Custom' })).toBeVisible()
    expect(screen.getByRole('heading', { name: 'Reports' }).closest('header')).toHaveTextContent('Oct 5 – Oct 15, 2026')

    // The recent view also follows the new month after another rollover.
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.click(within(dialog).getByRole('button', { name: /Monthly review/ }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull())

    // Unmount by rendering a fresh page at the next month with the bare address.
    second.unmount()
    vi.setSystemTime(new Date(2027, 1, 10, 12))
    renderPage(<ReportsPage />, '/')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    await waitFor(() => expect(queries.summary.at(-1)?.get('from')).toBe('2027-02-01'))
    expect(queries.summary.at(-1)?.get('to')).toBe('2027-02-11')
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()
  })

  it('restores the view after reload, system back and returning from navigation', async () => {
    const queries = reportServer()
    const router = createMemoryRouter([
      {
        element: <ReportsLayout />,
        children: [
          { path: '/reports', element: <ReportsPage /> },
          { path: '/other', element: <OtherRoute /> },
        ],
      },
    ], { initialEntries: ['/reports?period=1y&tab=spending&spending_chart=rank&category_id=1&tag=trip'] })
    const view = render(<RouterProvider router={router} />)
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'account' } })
    fireEvent.change(screen.getByLabelText('Interval'), { target: { value: 'quarter' } })
    await waitFor(() => expect(queries.summary.at(-1)?.get('group_by')).toBe('account'))
    expect(queries.summary.at(-1)?.get('interval')).toBe('quarter')
    const savedAddress = router.state.location.search
    expect(savedAddress).toContain('group_by=account')
    expect(savedAddress).toContain('interval=quarter')

    fireEvent.click(screen.getByRole('link', { name: 'Other page link' }))
    expect(await screen.findByRole('heading', { name: 'Other page' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'System back' }))
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByLabelText('Group by')).toHaveValue('account')
    expect(screen.getByLabelText('Interval')).toHaveValue('quarter')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()

    fireEvent.click(screen.getByRole('link', { name: 'Other page link' }))
    expect(await screen.findByRole('heading', { name: 'Other page' })).toBeVisible()
    // A plain navigation link loses the query; the recent view brings it back.
    fireEvent.click(screen.getByRole('link', { name: 'Reports nav' }))
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByLabelText('Group by')).toHaveValue('account')
    expect(screen.getByLabelText('Interval')).toHaveValue('quarter')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()
    await waitFor(() => expect(router.state.location.search).toContain('category_id=1'))
    const restoredAddress = router.state.location.pathname + router.state.location.search
    view.unmount()

    // A fresh mount at the restored address is a reload: the same conditions apply.
    const reloaded = reportServer()
    renderPage(<ReportsPage />, restoredAddress)
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByLabelText('Group by')).toHaveValue('account')
    expect(screen.getByLabelText('Interval')).toHaveValue('quarter')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()
    await waitFor(() => expect(reloaded.summary).toHaveLength(1))
    expect(reloaded.summary[0].get('from')).toBe('2026-12-01')
    expect(reloaded.summary[0].get('interval')).toBe('quarter')
    expect(reloaded.summary[0].get('group_by')).toBe('account')
    expect(reloaded.summary[0].get('category_id')).toBe('1')
    expect(reloaded.summary[0].get('tag')).toBe('trip')
  })

  it('isolates saved views and recent settings by user', async () => {
    reportServer()
    const first = renderPage(<ReportsPage />, '/?tab=spending&category_id=1&tag=trip')
    await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    let dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'User one view' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    await within(dialog).findByRole('button', { name: /User one view/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    first.unmount()

    act(() => {
      signInAs(2)
    })
    const queries = reportServer()
    const second = renderPage(<ReportsPage />, '/')
    expect(await screen.findByRole('region', { name: 'Cash flow report' })).toBeInTheDocument()
    expect(queries.summary[0].get('scope')).toBeNull()
    expect(queries.summary[0].get('category_id')).toBeNull()
    expect(queries.summary[0].get('tag')).toBeNull()
    expect(screen.queryByText('Category · Groceries')).toBeNull()
    expect(screen.queryByText('Tag · trip')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).queryByRole('button', { name: /User one view/ })).toBeNull()
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'User two view' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    await within(dialog).findByRole('button', { name: /User two view/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    second.unmount()

    act(() => {
      signInAs(1)
    })
    // How the page was left went with the sign-out; the saved views did not.
    const userOneAgain = reportServer()
    renderPage(<ReportsPage />, '/')
    expect(await screen.findByRole('region', { name: 'Cash flow report' })).toBeInTheDocument()
    expect(userOneAgain.summary.at(-1)?.get('category_id')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).getByRole('button', { name: /User one view/ })).toBeVisible()
    expect(within(dialog).queryByRole('button', { name: /User two view/ })).toBeNull()
  })

  it('keeps Household saved views separate from Personal', async () => {
    const queries = reportServer((query) => {
      if (query.get('scope') === 'household') {
        return rangeSummary({
          from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category',
          count: undefined, missing: undefined, income: '0', spending: '865', net: '-865',
          groups: [reportGroup('category:1', 'Shared groceries', '0', '465', '#6c9cf3')],
        })
      }
      return undefined
    })
    const view = renderBooks('?tab=spending&account_id=1&category_id=1&merchant=Nori+House&tag=trip')
    await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    let dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'Personal mix' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    await within(dialog).findByRole('button', { name: /Personal mix/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))

    await view.switchTo('household')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    // Only the other book's account filter goes; the shared filters stay.
    expect(screen.queryByText('Account · Checking')).toBeNull()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    const householdRequests = queries.summary.filter((query) => query.get('scope') === 'household')
    expect(householdRequests.at(-1)?.get('category_id')).toBe('1')
    expect(householdRequests.at(-1)?.get('merchant')).toBe('Nori House')
    expect(householdRequests.at(-1)?.get('account_id')).toBeNull()

    // Household keeps its own list.
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(dialog).toHaveTextContent('Household · Settings only · Saved to your account.')
    expect(within(dialog).queryByRole('button', { name: /Personal mix/ })).toBeNull()
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'Shared groceries' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    await within(dialog).findByRole('button', { name: /Shared groceries/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))

    // Back in Personal, the account filter is still cleared and its own list returns.
    await view.switchTo('personal')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(queries.summary.at(-1)?.get('scope')).toBeNull()
    expect(queries.summary.at(-1)?.get('category_id')).toBe('1')
    expect(queries.summary.at(-1)?.get('account_id')).toBeNull()
    expect(screen.getByText('Merchant · Nori House')).toBeVisible()
    expect(screen.getByText('Tag · trip')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).getByRole('button', { name: /Personal mix/ })).toBeVisible()
    expect(within(dialog).queryByRole('button', { name: /Shared groceries/ })).toBeNull()
    view.unmount()
  })

  it('drops revoked saved and recent filters without showing their old names', async () => {
    let revoked = false
    const queries = reportServer()
    server.use(http.get('*/reports/options', () => HttpResponse.json({
      data: revoked ? { ...fx.reportOptions, merchants: ['Green Market'] } : fx.reportOptions,
    })))
    const first = renderPage(<ReportsPage />, '/?tab=spending&category_id=1&merchant=Nori+House')
    await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    let dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'Nori House trips' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    await within(dialog).findByRole('button', { name: /Nori House trips/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    first.unmount()

    revoked = true
    const beforeRecent = queries.summary.length
    const second = renderPage(<ReportsPage />, '/')
    await waitFor(() => expect(queries.summary.length).toBeGreaterThan(beforeRecent))
    await waitFor(() => expect(queries.summary.at(-1)!.get('merchant')).toBeNull())
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(queries.summary.at(-1)!.get('category_id')).toBe('1')
    expect(screen.queryByText(/Nori House/)).toBeNull()
    expect(screen.queryByText('Merchant · Nori House')).toBeNull()
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).getByText('Unavailable')).toBeVisible()
    expect(within(dialog).queryByText('Nori House trips')).toBeNull()
    expect(within(dialog).queryByText(/Nori House/)).toBeNull()
    expect(within(dialog).queryByRole('button', { name: /Nori House trips/ })).toBeNull()
    expect(within(dialog).queryByRole('button', { name: 'Rename' })).toBeNull()
    expect(within(dialog).getByRole('button', { name: 'Remove saved view' })).toBeVisible()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove saved view' }))
    const remove = await screen.findByRole('dialog', { name: 'Remove saved report?' })
    fireEvent.click(within(remove).getByRole('button', { name: 'Remove' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).queryByText('Unavailable')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull())
    second.unmount()

    // A refreshed address is sanitized the same way: valid category stays, revoked merchant is dropped.
    const beforeAddress = queries.summary.length
    renderPage(<ReportsPage />, '/?tab=spending&category_id=1&merchant=Nori+House')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    await waitFor(() => expect(queries.summary.length).toBe(beforeAddress + 1))
    const cleaned = queries.summary.at(-1)!
    expect(cleaned.get('category_id')).toBe('1')
    expect(cleaned.get('merchant')).toBeNull()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.queryByText(/Nori House/)).toBeNull()
    expect(screen.queryByText(/Merchant ·/)).toBeNull()
  })

  it('keeps saved views in the account even when browser storage is blocked', async () => {
    const blocked = () => { throw new DOMException('Storage is disabled', 'SecurityError') }
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(blocked)
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(blocked)
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(blocked)
    reportServer()
    renderPage(<ReportsPage />, '/?period=1y&tab=spending&category_id=1')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    let dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'Offline view' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    expect(await within(dialog).findByRole('button', { name: /Offline view/ })).toBeVisible()
    expect(dialog).toHaveTextContent('Personal · Saved to your account.')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    await choosePeriod('This month')
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.click(within(dialog).getByRole('button', { name: /Offline view/ }))
    expect(await screen.findByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
  })

  it('checks the current Household options before showing or opening saved views without refreshing the page', async () => {
    let groceriesAvailable = true
    let householdOptionCalls = 0
    const queries = reportServer((query) => query.get('scope') === 'household'
      ? rangeSummary({
          from: query.get('from')!, to: query.get('to')!, every: 'day', group_by: 'category',
          count: undefined, missing: undefined, income: '0', spending: '865', net: '-865',
          groups: [reportGroup('category:1', 'Shared groceries', '0', '465', '#6c9cf3')],
        })
      : undefined)
    server.use(http.get('*/reports/options', ({ request }) => {
      const scope = new URL(request.url).searchParams.get('scope')
      if (scope === 'household') {
        householdOptionCalls++
        return item({
          ...fx.reportOptions,
          categories: fx.reportOptions.categories.filter((category) => groceriesAvailable || category.key !== 'category:1'),
        })
      }
      return item(fx.reportOptions)
    }))
    setHouseholdScope(1)
    renderPage(<ReportsPage />, '/h/reports?tab=spending&category_id=1')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(householdOptionCalls).toBe(1)

    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    let dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'Shared groceries' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    expect(await within(dialog).findByRole('button', { name: /Shared groceries/ })).toBeVisible()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))

    // Stop sharing the only account with groceries on the server. The open
    // page still holds the old options; opening Saved reports must fetch the
    // current ones before showing or applying anything.
    groceriesAvailable = false
    const summaryBefore = queries.summary.length
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(await within(dialog).findByText('Unavailable')).toBeVisible()
    expect(householdOptionCalls).toBe(3)
    expect(within(dialog).queryByText('Shared groceries')).toBeNull()
    expect(within(dialog).queryByText(/Groceries/)).toBeNull()
    expect(within(dialog).queryByRole('button', { name: /Shared groceries/ })).toBeNull()
    expect(within(dialog).getByRole('button', { name: 'Remove saved view' })).toBeVisible()
    await waitFor(() => expect(queries.summary.length).toBeGreaterThan(summaryBefore))
    expect(queries.summary.at(-1)?.get('category_id')).toBeNull()
  })

  it('asks before replacing a default name saved from another device and keeps it on cancel', async () => {
    reportServer()
    const original = { scope: 'personal' as const, name: 'Spending · This month', query: 'tab=spending&category_id=1' }
    createBackendReport(1, original)
    renderPage(<ReportsPage />, '/?tab=spending&category_id=2')
    await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    const dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(dialog).getByLabelText('Name this view')).toHaveValue(original.name)

    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    const confirm = screen.getByRole('dialog', { name: 'Update saved report?' })
    expect(backendReportsFor(1).map((row) => ({ name: row.name, query: row.query }))).toEqual([
      { name: original.name, query: original.query },
    ])
    fireEvent.click(within(confirm).getByRole('button', { name: 'Cancel' }))
    expect(backendReportsFor(1).map((row) => ({ name: row.name, query: row.query }))).toEqual([
      { name: original.name, query: original.query },
    ])
    const list = screen.getByRole('dialog', { name: 'Saved reports' })
    expect(await within(list).findByRole('button', { name: /Groceries/ })).toBeVisible()
  })

  it('shares the first options request with saved reports and lets either one try a failed one again', async () => {
    const queries = reportServer()
    let release!: () => void
    const pending = new Promise<void>((resolve) => { release = resolve })
    let calls = 0
    server.use(http.get('*/reports/options', async () => {
      if (++calls > 1) return item(fx.reportOptions)
      await pending
      return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
    }))
    renderPage(<ReportsPage />, '/?tab=spending&category_id=1')
    await waitFor(() => expect(calls).toBe(1))
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    const dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    release()
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('Couldn’t load report filters.')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Couldn’t load report filters.')
    expect(screen.queryByText('Loading…')).toBeNull()
    expect(queries.summary).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeVisible()
    expect(calls).toBe(2)
    expect(queries.summary.at(-1)?.get('category_id')).toBe('1')
  })

  it('shows the existing error style and keeps the report unsaved when saving fails', async () => {
    reportServer()
    server.use(http.post('*/me/saved-reports', () =>
      HttpResponse.json({ error: 'Could not save the report.', code: 'INTERNAL' }, { status: 500 })))
    renderPage(<ReportsPage />, '/?tab=spending&category_id=1')
    await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    const dialog = await screen.findByRole('dialog', { name: 'Saved reports' })
    const input = within(dialog).getByLabelText('Name this view')
    fireEvent.change(input, { target: { value: 'Will not save' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveClass('note', 'note-error')
    expect(alert).toHaveTextContent('Could not save the report.')
    expect(within(dialog).queryByRole('button', { name: /Will not save/ })).toBeNull()
    expect(input).toHaveValue('Will not save')
    expect(backendReportsFor(1)).toEqual([])
  })

  it('keeps views added on another device when saving, renaming and removing', async () => {
    reportServer()
    const names = () => backendReportsFor(1).map((report) => report.name).sort()
    renderPage(<ReportsPage />, '/?tab=spending')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    const dialog = await screen.findByRole('dialog', { name: 'Saved reports' })

    // Another device adds a view while this dialog is open with an empty list.
    createBackendReport(1, { scope: 'personal', name: 'From device A', query: 'tab=income&period=1y' })
    fireEvent.change(within(dialog).getByLabelText('Name this view'), { target: { value: 'From device B' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save current report' }))
    expect(await within(dialog).findByRole('button', { name: /From device B/ })).toBeVisible()
    expect(names()).toEqual(['From device A', 'From device B'])

    // Rename from this dialog after another device adds a third view.
    createBackendReport(1, { scope: 'personal', name: 'From device C', query: 'tab=cash-flow' })
    fireEvent.click(within(within(dialog).getByRole('button', { name: /From device B/ }).closest('li')!).getByRole('button', { name: 'Rename' }))
    const rename = await screen.findByRole('dialog', { name: 'Rename report' })
    fireEvent.change(within(rename).getByLabelText('Name'), { target: { value: 'Renamed device B' } })
    fireEvent.click(within(rename).getByRole('button', { name: 'Rename' }))
    const afterRename = await screen.findByRole('dialog', { name: 'Saved reports' })
    expect(within(afterRename).getByRole('button', { name: /Renamed device B/ })).toBeVisible()
    expect(names()).toEqual(['From device A', 'From device C', 'Renamed device B'])

    // Remove from this dialog after another device adds a fourth view.
    createBackendReport(1, { scope: 'personal', name: 'From device D', query: 'tab=spending' })
    fireEvent.click(within(within(afterRename).getByRole('button', { name: /Renamed device B/ }).closest('li')!).getByRole('button', { name: 'Remove saved view' }))
    const remove = await screen.findByRole('dialog', { name: 'Remove saved report?' })
    fireEvent.click(within(remove).getByRole('button', { name: 'Remove' }))
    expect(await screen.findByRole('dialog', { name: 'Saved reports' })).toBeVisible()
    expect(names()).toEqual(['From device A', 'From device C', 'From device D'])
  })

  it('applies a control change to the restoring view before options finish loading', async () => {
    const queries = reportServer((query) => rangeSummary({
      from: query.get('from')!, to: query.get('to')!,
      every: (query.get('interval') ?? 'day') as ReportSummary['every'],
      group_by: (query.get('group_by') ?? 'category') as ReportGroupBy,
    }))
    let releaseOptions!: () => void
    const optionsGate = new Promise<void>((resolve) => { releaseOptions = resolve })
    server.use(http.get('*/reports/options', async () => {
      await optionsGate
      return item(fx.reportOptions)
    }))
    keepSharedTime(1, { key: '1y' })
    keepView(1, 'reports', new URLSearchParams('tab=spending&category_id=1'))
    const router = createMemoryRouter([
      {
        element: <ReportsLayout />,
        children: [
          { path: '/reports', element: <ReportsPage /> },
          { path: '/other', element: <OtherRoute /> },
        ],
      },
    ], { initialEntries: ['/other'] })
    render(<RouterProvider router={router} />)
    expect(await screen.findByRole('heading', { name: 'Other page' })).toBeVisible()
    fireEvent.click(screen.getByRole('link', { name: 'Reports nav' }))
    expect(await screen.findByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()

    // Change only the date while the filters' options are still loading.
    await choosePeriod('3M')
    expect(screen.getByRole('button', { name: 'Report period: 3M' })).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    releaseOptions()

    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    await waitFor(() => expect(queries.summary.length).toBe(1))
    const restored = queries.summary[0]
    expect(restored.get('from')).toBe('2026-09-27')
    expect(restored.get('to')).toBe('2026-12-28')
    expect(restored.get('category_id')).toBe('1')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('button', { name: 'Report period: 3M' })).toBeVisible()
    expect(router.state.location.search).toContain('tab=spending')
    expect(router.state.location.search).toContain('category_id=1')
    expect(router.state.location.search).toContain('period=3m')
  })

  it('returns to an earlier view from history, at the time picked since', async () => {
    const queries = reportServer()
    const router = createMemoryRouter([
      {
        element: <ReportsLayout />,
        children: [
          { path: '/reports', element: <ReportsPage /> },
          { path: '/other', element: <OtherRoute /> },
        ],
      },
    ], { initialEntries: ['/reports'] })
    render(<RouterProvider router={router} />)
    expect(await screen.findByRole('region', { name: 'Cash flow report' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()

    fireEvent.click(screen.getByRole('link', { name: 'Other page link' }))
    expect(await screen.findByRole('heading', { name: 'Other page' })).toBeVisible()
    fireEvent.click(screen.getByRole('link', { name: 'Reports nav' }))
    expect(await screen.findByRole('region', { name: 'Cash flow report' })).toBeInTheDocument()
    await choosePeriod('1Y')
    await waitFor(() => expect(router.state.location.search).toContain('period=1y'))
    expect(await screen.findByRole('button', { name: 'Report period: 1Y' })).toBeVisible()

    // Back to Other, then Back to the first Reports entry, which was the
    // default view. It keeps the view; the time is the one picked since, which
    // Insights and Reports share.
    act(() => { router.navigate(-1) })
    expect(await screen.findByRole('heading', { name: 'Other page' })).toBeVisible()
    const beforeBack = queries.summary.length
    act(() => { router.navigate(-1) })
    expect(await screen.findByRole('region', { name: 'Cash flow report' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Cash Flow' })).toHaveAttribute('aria-selected', 'true')
    await waitFor(() => expect(queries.summary.length).toBe(beforeBack + 1))
    expect(queries.summary.at(-1)?.get('from')).toBe('2026-01-01')
    expect(queries.summary.at(-1)?.get('to')).toBe('2026-12-28')
    expect(router.state.location.search).toBe('?period=1y')
  })
})

describe('ReportsPage household transaction drawer', () => {
  const row = (id: number, merchant: string, date: string, amount: string, extra: Record<string, unknown> = {}) => ({
    transaction_id: id, date, merchant, account_id: 77, account_name: 'Shared Checking', amount,
    categories: ['Groceries'], refund: false, split: false, ...extra,
  })
  const detail = (query: URLSearchParams, over: Record<string, unknown> = {}) => ({
    from: query.get('from')!, to: query.get('to')!, direction: query.get('direction')!,
    group_by: query.get('group_by')!, currency: 'USD', data: [], total: 0,
    limit: Number(query.get('limit') ?? 50), offset: Number(query.get('offset') ?? 0), amount_total: '0', ...over,
  })
  const householdSummary = (query: URLSearchParams, over: Partial<ReportSummary> = {}) => rangeSummary({
    from: query.get('from')!, to: query.get('to')!, income: '11500', spending: '4665', net: '6835',
    history_from: '2026-12-01', flows_from: '2026-12-01', count: undefined, missing: undefined,
    groups: [
      reportGroup('category:3', 'Groceries', '0', '960', '#6c9cf3'),
      reportGroup('category:2', 'Dining', '0', '3705', '#ffac5b'),
    ],
    ...over,
  })

  it('opens a read-only drawer listing named rows and a reports-only total that equals the report figure', async () => {
    setHouseholdScope(1)
    const detailQueries: URLSearchParams[] = []
    reportServer((query) => householdSummary(query))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      detailQueries.push(query)
      return HttpResponse.json(detail(query, {
        total: 2, amount_total: '960', reports_only_amount: '240',
        data: [
          row(201, 'Green Market', '2026-12-21', '500'),
          row(202, 'Green Market', '2026-12-12', '220'),
        ],
      }))
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(report).getByRole('button', { name: 'Transactions' }))

    const dialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(dialog).toHaveTextContent('Household · Dec 1 – Dec 27, 2026 · 2 transactions')
    expect(dialog).toHaveTextContent('Spending amounts · Refunds subtract')
    const list = within(dialog).getByRole('list', { name: 'Groceries transactions' })
    expect(within(list).getAllByText('Green Market')).toHaveLength(2)
    // Another member's rows do not open an editor and there are no edit controls.
    expect(within(list).queryByRole('button')).toBeNull()
    expect(within(dialog).queryByText('Original records')).toBeNull()
    expect(within(dialog).queryByRole('button', { name: /Edit|Split|Delete|rule/i })).toBeNull()
    expect(within(dialog).getByText('From accounts shared for reports only')).toBeVisible()
    expect(within(dialog).getByText('$240.00')).toBeVisible()
    // The footer total is the report figure, named rows plus the reports-only amount.
    expect(within(dialog).getByText('$960.00')).toBeVisible()

    expect(detailQueries).toHaveLength(1)
    const query = detailQueries[0]
    expect(query.get('scope')).toBe('household')
    expect(query.get('direction')).toBe('spending')
    expect(query.get('group_by')).toBe('category')
    expect(query.get('group_key')).toBe('category:3')
    expect(query.get('from')).toBe('2026-12-01')
    expect(query.get('to')).toBe('2026-12-28')
    expect(query.get('limit')).toBe('25')
    expect(query.get('offset')).toBe('0')

    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))
    expect(screen.queryByRole('dialog', { name: 'Groceries' })).toBeNull()
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Groceries · $960.00')
  })

  it('opens the editor for the reader’s own row and leaves another member’s row as it is', async () => {
    setHouseholdScope(1)
    reportServer((query) => householdSummary(query))
    server.use(
      http.get('*/accounts', () => HttpResponse.json({ data: [fx.account1], total: 1 })),
      http.get('*/reports/transactions', ({ request }) => HttpResponse.json(detail(new URL(request.url).searchParams, {
        total: 2, amount_total: '960',
        data: [
          row(201, 'Green Market', '2026-12-21', '500', { account_id: fx.account1.id, account_name: 'Checking' }),
          row(202, 'Their Market', '2026-12-12', '460'),
        ],
      }))),
    )
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(report).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(await within(dialog).findByRole('button', { name: /Green Market/ })).toBeVisible()
    expect(within(dialog).getByText('Their Market')).toBeVisible()
    expect(within(dialog).queryByRole('button', { name: /Their Market/ })).toBeNull()
  })

  it('shows the reports-only row and no empty message when every matching amount is from reports-only accounts', async () => {
    setHouseholdScope(1)
    reportServer((query) => householdSummary(query, { groups: [reportGroup('category:2', 'Dining', '0', '3705', '#ffac5b')] }))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      return HttpResponse.json(detail(query, { total: 0, amount_total: '3705', reports_only_amount: '3705', data: [] }))
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Dining $3,705.00 in spending' }))
    fireEvent.click(within(report).getByRole('button', { name: 'Transactions' }))

    const dialog = await screen.findByRole('dialog', { name: 'Dining' })
    expect(dialog).not.toHaveTextContent('No matching transactions')
    expect(within(dialog).getByText('From accounts shared for reports only')).toBeVisible()
    expect(within(dialog).getAllByText('$3,705.00').length).toBeGreaterThanOrEqual(2)
    expect(within(dialog).queryByRole('button', { name: /Green Market|Dining/ })).toBeNull()
  })

  it('adds no reports-only row when all matching amounts come from fully visible accounts', async () => {
    setHouseholdScope(1)
    reportServer((query) => householdSummary(query))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      return HttpResponse.json(detail(query, {
        total: 1, amount_total: '960', data: [row(201, 'Green Market', '2026-12-21', '960')],
      }))
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $960.00 in spending' }))
    fireEvent.click(within(report).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(within(dialog).getByText('Green Market')).toBeVisible()
    expect(within(dialog).queryByText('From accounts shared for reports only')).toBeNull()
    expect(within(dialog).getAllByText('$960.00').length).toBeGreaterThanOrEqual(1)
  })

  it('opens the same read-only drawer from the Household Cash Flow selection', async () => {
    setHouseholdScope(1)
    const detailQueries: URLSearchParams[] = []
    reportServer((query) => householdSummary(query))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      detailQueries.push(query)
      return HttpResponse.json(detail(query, {
        total: 1, amount_total: '6835', reports_only_amount: '835', direction: 'net',
        data: [row(301, 'Tide Design', '2026-12-01', '6000', { categories: ['Salary'], refund: false })],
      }))
    }))
    renderPage(<ReportsPage />, '/?book=household')
    const report = await screen.findByRole('region', { name: 'Cash flow report' })
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Shared accounts only · Summary')
    fireEvent.click(within(report).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Shared net' })
    expect(dialog).toHaveTextContent('Household ·')
    expect(dialog).toHaveTextContent('Money in (+) and out (−)')
    expect(within(dialog).getByText('Tide Design')).toBeVisible()
    expect(within(dialog).getByText('From accounts shared for reports only')).toBeVisible()
    expect(within(dialog).queryByRole('button', { name: /Tide Design/ })).toBeNull()
    expect(detailQueries[0].get('scope')).toBe('household')
    expect(detailQueries[0].get('direction')).toBe('net')
    expect(detailQueries[0].get('group_by')).toBe('category')
  })
})
