import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import { useAuthStore } from '../store/authStore'
import type { Category } from '../types/category'
import type { ReportGroup, ReportGroupBy, ReportOptions, ReportSummary, ReportTrendBucket } from '../types/reports'
import { ReportsPage } from './ReportsPage'

// #1172 batch 2: Reports category grouping, expansion, selection and filters.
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
const list = <T,>(data: T[]) => HttpResponse.json({ data, total: data.length })
const cat = (id: number, name: string, parent_id: number | null = null, color: string | null = null): Category => ({
  id, name, parent_id, slug: `cat-${id}`, icon: null, color, is_system: true,
  created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
})

const catalog: Category[] = [
  cat(1, 'Food & Dining', null, '#3B82F6'),
  cat(2, 'Groceries', 1, '#10B981'),
  cat(3, 'Restaurants', 1, '#F59E0B'),
  cat(4, 'Shopping', null, '#EC4899'),
  cat(5, 'Utilities', null, '#8B5CF6'),
  cat(20, 'Income Sources', null, '#14B8A6'),
  cat(21, 'Salary', 20, '#10B981'),
  cat(22, 'Bonus', 20, '#F59E0B'),
  cat(11, 'Coffee', 1, '#06B6D4'),
  cat(12, 'Coffee', 4, '#F97316'),
]

const optionsCategories: ReportOptions['categories'] = [
  { id: 1, key: 'category:1', name: 'Food & Dining', color: '#3B82F6' },
  { id: 2, key: 'category:2', name: 'Groceries', color: '#10B981' },
  { id: 3, key: 'category:3', name: 'Restaurants', color: '#F59E0B' },
  { id: 4, key: 'category:4', name: 'Shopping', color: '#EC4899' },
  { id: 5, key: 'category:5', name: 'Utilities', color: '#8B5CF6' },
  { id: 20, key: 'category:20', name: 'Income Sources', color: '#14B8A6' },
  { id: 21, key: 'category:21', name: 'Salary', color: '#10B981' },
  { id: 22, key: 'category:22', name: 'Bonus', color: '#F59E0B' },
  { key: 'category:none', name: 'Uncategorized' },
]

const reportOptionsFor = (categories: ReportOptions['categories'] = optionsCategories): ReportOptions => ({
  ...fx.reportOptions,
  categories,
})

const group = (id: number, name: string, income: string, spending: string, color?: string, count = 1): ReportGroup => ({
  key: `category:${id}`, id, name, ...(color ? { color } : {}), income, spending,
  income_complete: true, spending_complete: true, count,
})

const baseGroups = (): ReportGroup[] => [
  group(1, 'Food & Dining', '0', '30', '#3B82F6'),
  group(2, 'Groceries', '0', '380', '#10B981', 2),
  group(3, 'Restaurants', '0', '210', '#F59E0B'),
  group(4, 'Shopping', '0', '250', '#EC4899'),
  group(5, 'Utilities', '0', '130', '#8B5CF6'),
  group(20, 'Income Sources', '1000', '0', '#14B8A6'),
  group(21, 'Salary', '1200', '0', '#10B981'),
  group(22, 'Bonus', '800', '0', '#F59E0B'),
]

const month = (from: string, to: string, parts: ReportTrendBucket['parts'], spending: string): ReportTrendBucket => ({
  from, to, income: '0', spending, net: String(-Number(spending)),
  income_complete: true, spending_complete: true, parts,
})
const part = (id: number, spending: string) => ({
  key: `category:${id}`, income: '0', spending, income_complete: true, spending_complete: true,
})

type Queries = { options: URLSearchParams[]; summary: URLSearchParams[]; detail: URLSearchParams[] }

// groupedServer answers Reports with the synthetic hierarchy. `custom` can
// replace fields of the summary for one test, including the server-filtered
// groups a filter would return.
function groupedServer(
  custom?: (query: URLSearchParams, base: ReportSummary) => Partial<ReportSummary> | undefined,
  categories: Category[] = catalog,
): Queries {
  const queries: Queries = { options: [], summary: [], detail: [] }
  const base = (query: URLSearchParams): ReportSummary => ({
    ...fx.reportSummary,
    from: query.get('from') ?? fx.reportSummary.from,
    to: query.get('to') ?? fx.reportSummary.to,
    every: (query.get('interval') ?? 'day') as ReportSummary['every'],
    group_by: (query.get('group_by') ?? 'category') as ReportGroupBy,
    income: '3000', spending: '1000', net: '2000', count: 8,
    groups: baseGroups(),
    trend: [],
  })
  server.use(
    http.get('*/categories', () => list(categories)),
    http.get('*/reports/options', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.options.push(query)
      return item(query.get('scope') === 'household'
        ? { ...reportOptionsFor(), accounts: undefined, merchants: undefined, tags: undefined }
        : reportOptionsFor())
    }),
    http.get('*/reports/summary', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.summary.push(query)
      const initial = base(query)
      const over = custom?.(query, initial)
      return item(over ? { ...initial, ...over } : initial)
    }),
    http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.detail.push(query)
      const amount = query.get('group_key') === 'category:2' ? '380'
        : query.get('group_key') === 'category:1' ? '30'
          : query.get('category_id') === '2' ? '380'
            : query.get('category_id')?.startsWith('1') ? '620'
              : '1000'
      return HttpResponse.json({
        from: query.get('from')!, to: query.get('to')!, direction: query.get('direction')!,
        group_by: query.get('group_by')!, currency: 'USD', limit: 25, offset: 0,
        total: 3, amount_total: amount,
        data: [{
          transaction_id: 101, date: '2026-12-21', merchant: 'Fresh Farm', account_id: 1, account_name: 'Checking',
          amount, categories: ['Groceries'], refund: false, split: false,
        }],
      })
    }),
  )
  return queries
}

const dialogButton = async () => {
  fireEvent.click(within(screen.getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
  return screen.findByRole('dialog')
}

describe('Reports category groups: Cash Flow', () => {
  it('collapses Cash Flow sides and Sankey by parent and replaces only the expanded group', async () => {
    groupedServer()
    renderPage(<ReportsPage />)
    expect(await screen.findByLabelText('Report totals')).toHaveTextContent('Income$3,000.00')
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Spending$1,000.00')
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Net+$2,000.00')
    const spendingSide = screen.getByRole('region', { name: 'Spending by category' })
    const incomeSide = screen.getByRole('region', { name: 'Income by category' })
    expect(await within(spendingSide).findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()

    // Collapsed: one node and one side row per parent; children are hidden.
    expect(screen.getByRole('button', { name: 'Income Sources $3,000.00, income' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Food & Dining $620.00, spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Shopping $250.00, spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Utilities $130.00, spending' })).toBeVisible()
    expect(screen.queryByRole('button', { name: /Groceries/ })).toBeNull()
    expect(within(spendingSide).getByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    expect(within(spendingSide).queryByRole('button', { name: /Groceries/ })).toBeNull()
    expect(within(incomeSide).getByRole('button', { name: 'Income Sources $3,000.00 in income' })).toBeVisible()

    const expand = within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' })
    expect(expand).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(expand)
    expect(within(spendingSide).getByRole('button', { name: 'Collapse Food & Dining' })).toHaveAttribute('aria-expanded', 'true')
    expect(within(spendingSide).getByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    expect(within(spendingSide).getByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    expect(within(spendingSide).getByRole('button', { name: 'Restaurants $210.00 in spending' })).toBeVisible()
    expect(within(spendingSide).getByRole('button', { name: 'Directly in Food & Dining $30.00 in spending' })).toBeVisible()
    // In the Sankey the parent node is replaced by its components; the other
    // groups stay in place with the same amounts.
    expect(screen.queryByRole('button', { name: 'Food & Dining $620.00, spending' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Groceries $380.00, spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Restaurants $210.00, spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Directly in Food & Dining $30.00, spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Shopping $250.00, spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Utilities $130.00, spending' })).toBeVisible()
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Spending$1,000.00')

    // Expanding another group is independent and splits the income side too.
    fireEvent.click(within(incomeSide).getByRole('button', { name: 'Expand Income Sources' }))
    expect(screen.queryByRole('button', { name: 'Income Sources $3,000.00, income' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Salary $1,200.00, income' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Bonus $800.00, income' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Directly in Income Sources $1,000.00, income' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Groceries $380.00, spending' })).toBeVisible()

    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Collapse Food & Dining' }))
    expect(screen.getByRole('button', { name: 'Food & Dining $620.00, spending' })).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Groceries $380.00, spending' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Salary $1,200.00, income' })).toBeVisible()
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Spending$1,000.00')
  })

  it('selects before opening detail, links a parent by merged categories, and moves a selected child to its parent on collapse', async () => {
    const queries = groupedServer()
    renderPage(<ReportsPage />)
    const spendingSide = await screen.findByRole('region', { name: 'Spending by category' })
    expect(await within(spendingSide).findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' }))

    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Groceries $380.00 in spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Groceries · $380.00')
    expect(screen.queryByRole('dialog', { name: 'Groceries' })).toBeNull()
    let dialog = await dialogButton()
    expect(dialog).toHaveTextContent('Groceries')
    expect(queries.detail.at(-1)!.get('group_key')).toBe('category:2')
    expect(queries.detail.at(-1)!.get('category_id')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    // Selecting the child was independent from expanding. Collapsing moves
    // the selection to the parent group while keeping spending direction.
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Collapse Food & Dining' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Food & Dining · $620.00')
    expect(screen.queryByText('Groceries · $380.00')).toBeNull()
    dialog = await dialogButton()
    expect(dialog).toHaveTextContent('Food & Dining')
    const parentQuery = queries.detail.at(-1)!
    expect(parentQuery.get('group_key')).toBeNull()
    expect(parentQuery.get('category_id')).toBe('1,2,3')
    expect(parentQuery.get('direction')).toBe('spending')
    expect(dialog).toHaveTextContent('$620.00')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    // A direct posting inside the parent is exact to the parent category alone.
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' }))
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Directly in Food & Dining $30.00 in spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Directly in Food & Dining · $30.00')
    dialog = await dialogButton()
    const directQuery = queries.detail.at(-1)!
    expect(directQuery.get('group_key')).toBe('category:1')
    expect(directQuery.get('category_id')).toBeNull()
    expect(dialog).toHaveTextContent('$30.00')
  })

  it('keeps Household shared summaries grouped and expandable without transaction details', async () => {
    setHouseholdScope(1)
    groupedServer((query) => query.get('scope') === 'household'
      ? { count: undefined, missing: undefined, history_from: '2026-12-01', flows_from: '2026-12-01' }
      : undefined)
    renderPage(<ReportsPage />, '/?book=household')
    const spendingSide = await screen.findByRole('region', { name: 'Spending by category' })
    expect(await within(spendingSide).findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(spendingSide).getByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    expect(within(spendingSide).getByRole('button', { name: 'Directly in Food & Dining $30.00 in spending' })).toBeVisible()
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Groceries $380.00 in spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Groceries · $380.00')
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Shared accounts only · Summary')
    expect(screen.queryByRole('button', { name: 'Transactions' })).toBeNull()
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Shared net+$2,000.00')
  })

  it('shows a refund parent collapsed and splits it on expand', async () => {
    groupedServer(() => ({
      income: '500', spending: '-50', net: '550',
      groups: [
        group(4, 'Shopping', '500', '0', '#EC4899'),
        group(1, 'Food & Dining', '0', '50', '#3B82F6'),
        group(2, 'Groceries', '0', '100', '#10B981'),
        group(3, 'Restaurants', '0', '-200', '#F59E0B'),
      ],
    }))
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    const spendingSide = await screen.findByRole('region', { name: 'Spending by category' })
    expect(await within(spendingSide).findByRole('button', { name: 'Food & Dining −$50.00 in spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Food & Dining refunds $50.00, spending' })).toBeVisible()
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(spendingSide).getByRole('button', { name: 'Groceries $100.00 in spending' })).toBeVisible()
    expect(within(spendingSide).getByRole('button', { name: 'Restaurants −$200.00 in spending' })).toBeVisible()
    expect(within(spendingSide).getByRole('button', { name: 'Directly in Food & Dining $50.00 in spending' })).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Food & Dining refunds $50.00, spending' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Restaurants refunds $200.00, spending' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Directly in Food & Dining $50.00, spending' })).toBeVisible()
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Spending−$50.00')
  })

  it('keeps a zero-net parent list-expandable even though it has no chart slice', async () => {
    groupedServer(() => ({
      income: '0', spending: '1000', net: '-1000',
      groups: [
        group(2, 'Groceries', '0', '100', '#10B981'),
        group(3, 'Restaurants', '0', '-100', '#F59E0B'),
        group(4, 'Shopping', '0', '1000', '#EC4899'),
      ],
    }))
    renderPage(<ReportsPage />, '/?tab=spending&spending_chart=rank')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(await within(report).findByRole('button', { name: 'Food & Dining $0.00 in spending' })).toBeVisible()
    const donut = within(report).queryByRole('group', { name: 'Spending donut' })
    expect(donut).toBeNull()
    fireEvent.click(within(report).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(report).getByRole('button', { name: 'Groceries $100.00 in spending' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Restaurants −$100.00 in spending' })).toBeVisible()
    expect(report).toHaveTextContent('$1,000.00')
  })
})

describe('Reports category groups: Spending and Income charts', () => {
  it('groups Donut by parent and replaces the parent share on expand', async () => {
    groupedServer()
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(await within(report).findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    const donut = within(report).getByRole('group', { name: 'Spending donut' })
    expect(within(donut).getByRole('button', { name: 'Food & Dining $620.00' })).toBeVisible()
    expect(within(donut).getByRole('button', { name: 'Shopping $250.00' })).toBeVisible()
    expect(within(donut).getByRole('button', { name: 'Utilities $130.00' })).toBeVisible()
    expect(within(donut).queryByRole('button', { name: /Groceries/ })).toBeNull()
    expect(within(report).getByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    expect(within(report).queryByRole('button', { name: /Groceries/ })).toBeNull()
    expect(within(report).queryByRole('button', { name: 'Groceries $380.00 in spending' })).toBeNull()

    fireEvent.click(within(report).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(donut).getByRole('button', { name: 'Groceries $380.00' })).toBeVisible()
    expect(within(donut).getByRole('button', { name: 'Restaurants $210.00' })).toBeVisible()
    expect(within(donut).getByRole('button', { name: 'Directly in Food & Dining $30.00' })).toBeVisible()
    expect(within(donut).queryByRole('button', { name: 'Food & Dining $620.00' })).toBeNull()
    expect(within(donut).getByRole('button', { name: 'Shopping $250.00' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Restaurants $210.00 in spending' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Directly in Food & Dining $30.00 in spending' })).toBeVisible()
    expect(report).not.toHaveTextContent('62%')
    expect(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' })).toHaveTextContent('38%')
  })

  it('replaces the parent tile in Treemap when its group expands', async () => {
    groupedServer()
    renderPage(<ReportsPage />, '/?tab=spending&spending_chart=treemap')
    const treemapReport = await screen.findByRole('region', { name: 'Spending report' })
    const below = screen.getByRole('region', { name: 'Spending by category' })
    expect(await within(below).findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    const treemap = within(treemapReport).getByRole('group', { name: 'Spending treemap' })
    expect(within(treemap).getByRole('button', { name: 'Food & Dining $620.00' })).toBeVisible()
    expect(within(treemap).queryByRole('button', { name: /Groceries/ })).toBeNull()
    const box = (name: string) => {
      const { left, top, width, height } = within(treemap).getByRole('button', { name }).style
      return [left, top, width, height]
    }
    const before = [box('Shopping $250.00'), box('Utilities $130.00')]
    fireEvent.click(within(below).getByRole('button', { name: 'Expand Food & Dining' }))
    expect([box('Shopping $250.00'), box('Utilities $130.00')]).toEqual(before)
    expect(within(treemap).getByRole('button', { name: 'Groceries $380.00' })).toBeVisible()
    expect(within(treemap).getByRole('button', { name: 'Restaurants $210.00' })).toBeVisible()
    expect(within(treemap).getByRole('button', { name: 'Directly in Food & Dining $30.00' })).toBeVisible()
    expect(within(treemap).queryByRole('button', { name: 'Food & Dining $620.00' })).toBeNull()
    expect(within(treemap).getByRole('button', { name: 'Shopping $250.00' })).toBeVisible()
    expect(treemapReport).toHaveTextContent('$1,000.00')
  })

  it('drills into a parent as the union of its children, a child exact and a direct row exact', async () => {
    const queries = groupedServer()
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(await within(report).findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    fireEvent.click(within(report).getByRole('button', { name: 'Expand Food & Dining' }))

    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Groceries · $380.00')
    let dialog = await dialogButton()
    expect(queries.detail.at(-1)!.get('group_key')).toBe('category:2')
    expect(queries.detail.at(-1)!.get('category_id')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(report).getByRole('button', { name: 'Directly in Food & Dining $30.00 in spending' }))
    dialog = await dialogButton()
    expect(queries.detail.at(-1)!.get('group_key')).toBe('category:1')
    expect(queries.detail.at(-1)!.get('category_id')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(report).getByRole('button', { name: 'Food & Dining $620.00 in spending' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Food & Dining · $620.00')
    dialog = await dialogButton()
    expect(queries.detail.at(-1)!.get('group_key')).toBeNull()
    expect(queries.detail.at(-1)!.get('category_id')).toBe('1,2,3')
    expect(dialog).toHaveTextContent('$620.00')
  })

  it('offers the parent direct postings as their own filter and keeps the choice exact', async () => {
    const queries = groupedServer()
    renderPage(<ReportsPage />, '/?tab=spending')
    await screen.findByRole('button', { name: 'Food & Dining $620.00 in spending' })
    const open = async () => {
      fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
      return screen.findByRole('dialog', { name: 'Filters' })
    }
    let dialog = await open()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Expand Food & Dining' }))
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Directly in Food & Dining' }))
    expect(within(dialog).getByRole('checkbox', { name: 'Food & Dining' })).toBePartiallyChecked()
    expect(within(dialog).getByRole('checkbox', { name: 'Groceries' })).not.toBeChecked()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary.at(-1)!.get('category_id')).toBe('1'))

    // Reopening shows the group open with only the direct choice checked.
    dialog = await open()
    expect(within(dialog).getByRole('checkbox', { name: 'Directly in Food & Dining' })).toBeChecked()
    expect(within(dialog).getByRole('checkbox', { name: 'Restaurants' })).not.toBeChecked()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Filters' })).toBeNull())
    expect(queries.summary.at(-1)!.get('category_id')).toBe('1')
  })

  it('intersects a merged parent with active filters and never brings excluded categories back', async () => {
    const queries = groupedServer((query) => {
      if (query.get('category_id') !== '2') return undefined
      return {
        income: '0', spending: '380', net: '-380', count: 2,
        groups: [group(2, 'Groceries', '0', '380', '#10B981', 2)],
      }
    })
    renderPage(<ReportsPage />, '/?tab=spending&category_id=2')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    const parentRow = await within(report).findByRole('button', { name: 'Food & Dining $380.00 in spending' })
    expect(parentRow).toBeVisible()
    fireEvent.click(within(report).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    expect(within(report).queryByRole('button', { name: /Restaurants/ })).toBeNull()
    expect(within(report).queryByRole('button', { name: /Directly in/ })).toBeNull()

    fireEvent.click(parentRow)
    const dialog = await dialogButton()
    let query = queries.detail.at(-1)!
    expect(query.get('group_key')).toBeNull()
    expect(query.get('category_id')).toBe('2')
    expect(query.get('category_id')).not.toContain('1')
    expect(query.get('category_id')).not.toContain('3')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' }))
    await dialogButton()
    query = queries.detail.at(-1)!
    expect(query.get('group_key')).toBe('category:2')
    expect(query.get('category_id')).toBe('2')
  })

  it('groups Income and keeps merchant/account groupings flat', async () => {
    groupedServer((query, base) => {
      const by = query.get('group_by')
      if (by === 'merchant') {
        return {
          group_by: 'merchant', income: '0', spending: '1000', net: '-1000',
          groups: [group(1, 'Food & Dining', '0', '620'), group(4, 'Shopping', '0', '380')],
        }
      }
      if (by === 'account') {
        return {
          group_by: 'account', income: '0', spending: '1000', net: '-1000',
          groups: [group(1, 'Food & Dining', '0', '1000')],
        }
      }
      return base.group_by === 'category' ? undefined : undefined
    })
    const first = renderPage(<ReportsPage />, '/?tab=income')
    const income = await screen.findByRole('region', { name: 'Income report' })
    expect(await within(income).findByRole('button', { name: 'Income Sources $3,000.00 in income' })).toBeVisible()
    expect(within(income).queryByRole('button', { name: /Salary/ })).toBeNull()
    fireEvent.click(within(income).getByRole('button', { name: 'Expand Income Sources' }))
    expect(within(income).getByRole('button', { name: 'Salary $1,200.00 in income' })).toBeVisible()
    expect(within(income).getByRole('button', { name: 'Bonus $800.00 in income' })).toBeVisible()
    expect(within(income).getByRole('button', { name: 'Directly in Income Sources $1,000.00 in income' })).toBeVisible()
    first.unmount()

    // Merchant and account groups with the same names must not be folded by
    // the category catalog.
    renderPage(<ReportsPage />, '/?tab=spending&group_by=merchant')
    const merchant = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(merchant).getByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    expect(within(merchant).getByRole('button', { name: 'Shopping $380.00 in spending' })).toBeVisible()
    expect(within(merchant).queryByRole('button', { name: /Expand/ })).toBeNull()
  })

  it('groups Trend per bucket, expands into children and moves or clears a selected part when collapsing', async () => {
    const trendGroups = (): ReportGroup[] => [
      group(1, 'Food & Dining', '0', '30', '#3B82F6'),
      group(2, 'Groceries', '0', '380', '#10B981'),
      group(3, 'Restaurants', '0', '0', '#F59E0B'),
      group(4, 'Shopping', '0', '250', '#EC4899'),
      group(5, 'Utilities', '0', '130', '#8B5CF6'),
    ]
    const trend = [
      month('2026-01-01', '2026-02-01', [
        part(1, '10'), part(2, '300'), part(3, '100'), part(4, '150'), part(5, '100'),
      ], '660'),
      month('2026-02-01', '2026-03-01', [
        part(1, '20'), part(2, '80'), part(3, '-100'), part(4, '100'), part(5, '30'),
      ], '130'),
    ]
    const queries = groupedServer(() => ({
      income: '0', spending: '790', net: '-790',
      groups: trendGroups(),
      trend,
    }))
    renderPage(<ReportsPage />, '/?period=custom&from=2026-01-01&to=2026-02-28&tab=spending&spending_chart=trend')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    const chart = within(report).getByRole('group', { name: 'Spending over time' })
    expect(within(report).getByRole('button', { name: 'Food & Dining January 2026 $410.00' })).toBeVisible()
    expect(within(report).queryByRole('button', { name: 'Food & Dining February 2026 $0.00' })).toBeNull()
    expect(within(report).getByRole('button', { name: 'Shopping January 2026 $150.00' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Shopping February 2026 $100.00' })).toBeVisible()
    expect(within(report).queryByRole('button', { name: /Groceries January/ })).toBeNull()
    const legend = within(report).getByRole('group', { name: 'Spending legend' })
    expect(within(legend).getByRole('button', { name: 'Food & Dining $410.00' })).toBeVisible()

    const below = screen.getByRole('region', { name: 'Spending by category' })
    fireEvent.click(within(below).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(report).queryByRole('button', { name: 'Food & Dining January 2026 $410.00' })).toBeNull()
    expect(within(report).getByRole('button', { name: 'Groceries January 2026 $300.00' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Restaurants January 2026 $100.00' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Directly in Food & Dining January 2026 $10.00' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Restaurants February 2026 −$100.00' })).toBeVisible()
    expect(within(legend).getByRole('button', { name: 'Groceries $380.00' })).toBeVisible()
    expect(within(legend).queryByRole('button', { name: 'Food & Dining $410.00' })).toBeNull()

    // A child part drills into the exact child category for that bucket.
    fireEvent.click(within(chart).getByRole('button', { name: 'Groceries February 2026 $80.00' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Groceries · February 2026 · $80.00')
    const dialog = await dialogButton()
    let query = queries.detail.at(-1)!
    expect(query.get('group_key')).toBe('category:2')
    expect(query.get('from')).toBe('2026-02-01')
    expect(query.get('to')).toBe('2026-03-01')
    expect(query.get('direction')).toBe('spending')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    // Collapsing while a part in a bucket where the parent has no drawn part
    // clears the selection.
    fireEvent.click(within(below).getByRole('button', { name: 'Collapse Food & Dining' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Spending · $790.00')
    expect(screen.getByLabelText('Selection details')).not.toHaveTextContent('Groceries')

    // In a bucket where the parent has a drawn part, collapsing moves the
    // selection to that parent part for the same period and direction.
    fireEvent.click(within(below).getByRole('button', { name: 'Expand Food & Dining' }))
    fireEvent.click(within(chart).getByRole('button', { name: 'Groceries January 2026 $300.00' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Groceries · January 2026 · $300.00')
    fireEvent.click(within(below).getByRole('button', { name: 'Collapse Food & Dining' }))
    expect(screen.getByLabelText('Selection details')).toHaveTextContent('Food & Dining · January 2026 · $410.00')
    await dialogButton()
    query = queries.detail.at(-1)!
    expect(query.get('group_key')).toBeNull()
    expect(query.get('category_id')).toBe('1,2,3')
    expect(query.get('from')).toBe('2026-01-01')
    expect(query.get('to')).toBe('2026-02-01')
    expect(query.get('direction')).toBe('spending')
  })

  it('shows a catalog parent without direct activity even when options omit it, and keeps unknown rows standalone', async () => {
    groupedServer(() => ({
      income: '0', spending: '620', net: '-620',
      groups: [
        group(2, 'Groceries', '0', '380', '#10B981'),
        group(3, 'Restaurants', '0', '210', '#F59E0B'),
        group(99, 'Mystery', '0', '30'),
      ],
    }))
    server.use(http.get('*/reports/options', () => item(reportOptionsFor([
      { id: 2, key: 'category:2', name: 'Groceries', color: '#10B981' },
      { id: 3, key: 'category:3', name: 'Restaurants', color: '#F59E0B' },
    ]))))
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(await within(report).findByRole('button', { name: 'Food & Dining $590.00 in spending' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Mystery $30.00 in spending' })).toBeVisible()
    fireEvent.click(within(report).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Restaurants $210.00 in spending' })).toBeVisible()
    expect(within(report).queryByRole('button', { name: /Directly in/ })).toBeNull()
    expect(within(report).queryByRole('button', { name: /Expand Mystery/ })).toBeNull()
  })

  it('keeps separate same-name children under their own parents', async () => {
    groupedServer(() => ({
      income: '0', spending: '130', net: '-130',
      groups: [group(11, 'Coffee', '0', '40', '#06B6D4'), group(12, 'Coffee', '0', '90', '#F97316')],
    }))
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(await within(report).findByRole('button', { name: 'Shopping $90.00 in spending' })).toBeVisible()
    expect(within(report).getByRole('button', { name: 'Food & Dining $40.00 in spending' })).toBeVisible()
    fireEvent.click(within(report).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(report).getByRole('button', { name: 'Coffee $40.00 in spending' })).toBeVisible()
    expect(within(report).queryByRole('button', { name: 'Coffee $90.00 in spending' })).toBeNull()
    fireEvent.click(within(report).getByRole('button', { name: 'Expand Shopping' }))
    expect(within(report).getByRole('button', { name: 'Coffee $90.00 in spending' })).toBeVisible()
  })

  it('keeps expanded groups across charts and remounts for the same user/book and isolates another book', async () => {
    groupedServer()
    const first = renderPage(<ReportsPage />, '/?tab=spending')
    let report = await screen.findByRole('region', { name: 'Spending report' })
    expect(await within(report).findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    fireEvent.click(within(report).getByRole('button', { name: 'Expand Food & Dining' }))
    fireEvent.click(within(report).getByRole('button', { name: 'Rank' }))
    expect(await within(report).findByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    fireEvent.click(within(report).getByRole('button', { name: 'Donut' }))
    expect(await within(report).findByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' }))
    fireEvent.click(within(screen.getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Groceries' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))
    expect(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    first.unmount()

    const second = renderPage(<ReportsPage />, '/?tab=spending')
    report = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    second.unmount()

    useAuthStore.setState({ user: { id: 2, email: 'other@example.com', is_admin: false } })
    const third = renderPage(<ReportsPage />, '/?tab=spending')
    report = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(report).getByRole('button', { name: 'Expand Food & Dining' })).toHaveAttribute('aria-expanded', 'false')
    expect(within(report).queryByRole('button', { name: 'Groceries $380.00 in spending' })).toBeNull()
    third.unmount()

    useAuthStore.setState({ user: { id: 1, is_admin: true } })
    setHouseholdScope(1)
    groupedServer((query) => query.get('scope') === 'household' ? { count: undefined, missing: undefined } : undefined)
    renderPage(<ReportsPage />, '/?book=household&tab=spending')
    report = await screen.findByRole('region', { name: 'Spending report' })
    expect(within(report).getByRole('button', { name: 'Expand Food & Dining' })).toHaveAttribute('aria-expanded', 'false')
    expect(within(report).queryByRole('button', { name: 'Groceries $380.00 in spending' })).toBeNull()
  })
})

  it('recalculates an expanded parent after a category correction and drops a vanished child selection', async () => {
    let moved = false
    let patched: unknown = null
    const detailQueries: URLSearchParams[] = []
    groupedServer(() => moved ? {
      groups: [
        group(1, 'Food & Dining', '0', '30', '#3B82F6'),
        group(3, 'Restaurants', '0', '590', '#F59E0B'),
        group(4, 'Shopping', '0', '250', '#EC4899'),
        group(5, 'Utilities', '0', '130', '#8B5CF6'),
        group(20, 'Income Sources', '1000', '0', '#14B8A6'),
        group(21, 'Salary', '1200', '0', '#10B981'),
        group(22, 'Bonus', '800', '0', '#F59E0B'),
      ],
    } : undefined)
    server.use(
      http.get('*/reports/transactions', ({ request }) => {
        const q = new URL(request.url).searchParams
        detailQueries.push(q)
        return HttpResponse.json({
          from: q.get('from')!, to: q.get('to')!, direction: q.get('direction')!,
          group_by: 'category', currency: 'USD', limit: 25, offset: 0, total: 1,
          amount_total: moved ? '590' : '380',
          data: [{
            transaction_id: 101, date: '2026-12-21', merchant: 'Fresh Farm', account_id: 1, account_name: 'Checking',
            amount: moved ? '590' : '380', categories: [moved ? 'Restaurants' : 'Groceries'], refund: false, split: false,
          }],
        })
      }),
      http.get('*/transactions', ({ request }) => {
        const id = new URL(request.url).searchParams.get('transaction_id')
        return HttpResponse.json({ data: id === '101' ? [{
          ...fx.transaction1, id: 101, account_id: 1, asset_id: 1, amount: '-380', category_id: moved ? 3 : 2,
          merchant_name: 'Fresh Farm', description: 'Fresh Farm', description_clean: 'Fresh Farm',
          transaction_date: '2026-12-21', splits: [],
        }] : [], total: id === '101' ? 1 : 0 })
      }),
      http.patch('*/transactions/101', async ({ request }) => {
        patched = await request.json()
        moved = true
        return item({ ...fx.transaction1, id: 101, category_id: 3 })
      }),
      http.get('*/reports/options', () => item(reportOptionsFor([
        ...optionsCategories,
        { id: 6, key: 'category:6', name: 'Rent', color: '#6366F1' },
      ]))),
    )
    renderPage(<ReportsPage />, '/?tab=spending')
    const report = await screen.findByRole('region', { name: 'Spending report' })
    expect(await within(report).findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    fireEvent.click(within(report).getByRole('button', { name: 'Expand Food & Dining' }))
    fireEvent.click(within(report).getByRole('button', { name: 'Groceries $380.00 in spending' }))
    fireEvent.click(within(within(report).getByLabelText('Selection details')).getByRole('button', { name: 'Transactions' }))
    const detailDialog = await screen.findByRole('dialog', { name: 'Groceries' })
    fireEvent.click(await within(detailDialog).findByRole('button', { name: /Fresh Farm/ }))
    const drawer = await screen.findByRole('dialog', { name: 'Transaction Fresh Farm' })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Fresh Farm' }))
    fireEvent.click(within(drawer).getByRole('option', { name: 'Restaurants' }))

    await waitFor(() => expect(patched).toEqual({ category_id: 3 }))
    await waitFor(() => expect(within(report).getByRole('button', { name: 'Restaurants $590.00 in spending' })).toBeVisible())
    expect(within(report).getByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    expect(within(report).queryByRole('button', { name: /Groceries/ })).toBeNull()
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Groceries' })).toBeNull())
    expect(within(report).getByLabelText('Selection details')).toHaveTextContent('Spending · $1,000.00')
    expect(report).toHaveTextContent('$1,000.00')
    expect(detailQueries.length).toBeGreaterThan(0)
  })

describe('Reports category groups: Sankey in-chart expand and collapse', () => {
  const sankeyButton = (name: string) => screen.getByRole('button', { name })
  const sankeyRibbon = (key: string) => {
    const ribbon = document.querySelector(`svg g[data-node-key="${key}"]`)
    expect(ribbon).not.toBeNull()
    return ribbon!
  }

  it('selects a parent and expands it from the chart, then collapses it from the selection bar while keeping the parent selected', async () => {
    const queries = groupedServer()
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    await screen.findByLabelText('Report totals')
    const parentNode = await screen.findByRole('button', { name: 'Food & Dining $620.00, spending' })
    expect(parentNode.querySelector('svg')).not.toBeNull()
    expect(sankeyButton('Shopping $250.00, spending').querySelector('svg')).toBeNull()
    expect(sankeyButton('Net left $2,000.00, net').querySelector('svg')).toBeNull()
    const spendingSide = screen.getByRole('region', { name: 'Spending by category' })

    parentNode.focus()
    fireEvent.click(parentNode)
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Food & Dining · $620.00')
    expect(within(details).getByRole('button', { name: 'Transactions' })).toBeVisible()
    const collapse = within(details).getByRole('button', { name: 'Collapse' })
    expect(collapse).toHaveFocus()

    // The parent block is replaced by its components; the other groups keep
    // their amounts and stay at normal visibility rather than dimming away.
    expect(screen.queryByRole('button', { name: 'Food & Dining $620.00, spending' })).toBeNull()
    const groceries = sankeyButton('Groceries $380.00, spending')
    const restaurants = sankeyButton('Restaurants $210.00, spending')
    const direct = sankeyButton('Directly in Food & Dining $30.00, spending')
    expect(groceries).toBeVisible()
    expect(restaurants).toBeVisible()
    expect(direct).toBeVisible()
    for (const member of [groceries, restaurants, direct]) {
      expect(member).toHaveAttribute('aria-pressed', 'true')
      expect(member).toHaveClass('bg-tint')
    }
    const shopping = sankeyButton('Shopping $250.00, spending')
    expect(shopping).toHaveAttribute('aria-pressed', 'false')
    expect(shopping).not.toHaveClass('bg-tint')
    expect(shopping).toHaveStyle({ opacity: '1' })
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Spending$1,000.00')
    expect(within(spendingSide).getByRole('button', { name: 'Collapse Food & Dining' })).toHaveAttribute('aria-expanded', 'true')
    expect(within(spendingSide).getByRole('button', { name: 'Groceries $380.00 in spending' })).toBeVisible()
    expect(within(spendingSide).getByRole('button', { name: 'Directly in Food & Dining $30.00 in spending' })).toBeVisible()

    // The retained parent subtotal still drills into the whole group.
    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Food & Dining' })
    expect(dialog).toHaveTextContent('$620.00')
    const query = queries.detail.at(-1)!
    expect(query.get('direction')).toBe('spending')
    expect(query.get('group_key')).toBeNull()
    expect(query.get('category_id')).toBe('1,2,3')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    const parentAgain = sankeyButton('Food & Dining $620.00, spending')
    expect(parentAgain).toHaveAttribute('aria-pressed', 'true')
    expect(parentAgain).toHaveFocus()
    expect(details).toHaveTextContent('Food & Dining · $620.00')
    expect(within(details).queryByRole('button', { name: 'Collapse' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Groceries $380.00, spending' })).toBeNull()
    expect(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Spending$1,000.00')

    // The SVG ribbon is the same target as the label.
    fireEvent.click(sankeyRibbon('income:category:20'))
    expect(details).toHaveTextContent('Income Sources · $3,000.00')
    expect(sankeyButton('Salary $1,200.00, income')).toBeVisible()
    expect(sankeyButton('Bonus $800.00, income')).toBeVisible()
    expect(sankeyButton('Directly in Income Sources $1,000.00, income')).toBeVisible()
    expect(within(details).getByRole('button', { name: 'Collapse' })).toBeInTheDocument()
  })

  it('clears only the selection and collapses a selected component to its same-direction parent', async () => {
    groupedServer()
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    const parentNode = await screen.findByRole('button', { name: 'Income Sources $3,000.00, income' })
    fireEvent.click(parentNode)
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Income Sources · $3,000.00')

    fireEvent.click(within(details).getByRole('button', { name: 'Clear selection' }))
    expect(details).not.toHaveTextContent('Income Sources')
    expect(within(details).queryByRole('button', { name: 'Collapse' })).toBeNull()
    expect(sankeyButton('Salary $1,200.00, income')).toBeVisible()
    expect(sankeyButton('Bonus $800.00, income')).toBeVisible()
    expect(within(screen.getByRole('region', { name: 'Income by category' })).getByRole('button', { name: 'Collapse Income Sources' }))
      .toHaveAttribute('aria-expanded', 'true')

    fireEvent.click(sankeyButton('Salary $1,200.00, income'))
    expect(details).toHaveTextContent('Salary · $1,200.00')
    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    const parentAgain = sankeyButton('Income Sources $3,000.00, income')
    expect(parentAgain).toHaveAttribute('aria-pressed', 'true')
    expect(parentAgain).toHaveFocus()
    expect(details).toHaveTextContent('Income Sources · $3,000.00')
    expect(screen.queryByRole('button', { name: 'Salary $1,200.00, income' })).toBeNull()
  })

  it('keeps chart and list expansion shared on both sides and collapses only the chosen group', async () => {
    groupedServer()
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    const spendingSide = await screen.findByRole('region', { name: 'Spending by category' })
    const incomeSide = screen.getByRole('region', { name: 'Income by category' })
    const details = screen.getByLabelText('Selection details')

    // List arrow only opens the group; it never selects or opens detail.
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(sankeyButton('Groceries $380.00, spending')).toBeVisible()
    expect(details).not.toHaveTextContent('Food & Dining')

    // Chart opens the income group independently while spending stays open.
    fireEvent.click(sankeyButton('Income Sources $3,000.00, income'))
    expect(details).toHaveTextContent('Income Sources · $3,000.00')
    expect(sankeyButton('Salary $1,200.00, income')).toBeVisible()
    expect(within(incomeSide).getByRole('button', { name: 'Collapse Income Sources' })).toHaveAttribute('aria-expanded', 'true')
    expect(within(incomeSide).getByRole('button', { name: 'Salary $1,200.00 in income' })).toBeVisible()
    expect(sankeyButton('Groceries $380.00, spending')).toBeVisible()

    // List collapse closes only that group and leaves the other side and selection alone.
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Collapse Food & Dining' }))
    expect(screen.queryByRole('button', { name: 'Groceries $380.00, spending' })).toBeNull()
    expect(sankeyButton('Food & Dining $620.00, spending')).toBeVisible()
    expect(sankeyButton('Salary $1,200.00, income')).toBeVisible()
    expect(details).toHaveTextContent('Income Sources · $3,000.00')

    // Selecting a chart component then collapsing returns to the parent.
    fireEvent.click(sankeyButton('Salary $1,200.00, income'))
    expect(details).toHaveTextContent('Salary · $1,200.00')
    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    expect(details).toHaveTextContent('Income Sources · $3,000.00')
    expect(sankeyButton('Income Sources $3,000.00, income')).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByRole('button', { name: 'Salary $1,200.00, income' })).toBeNull()

    // A group opened from the list can be collapsed from the chart's
    // selection bar after selecting one of its components.
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' }))
    fireEvent.click(sankeyButton('Groceries $380.00, spending'))
    expect(details).toHaveTextContent('Groceries · $380.00')
    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    const foodAgain = sankeyButton('Food & Dining $620.00, spending')
    expect(foodAgain).toHaveAttribute('aria-pressed', 'true')
    expect(foodAgain).toHaveFocus()
    expect(details).toHaveTextContent('Food & Dining · $620.00')
    expect(screen.queryByRole('button', { name: 'Groceries $380.00, spending' })).toBeNull()
  })

  it('highlights same-category components by direction when both sides have activity', async () => {
    const dualCatalog = [
      cat(30, 'Shared Home', null, '#3B82F6'),
      cat(31, 'Rent', 30, '#10B981'),
      cat(32, 'Boarder Income', 30, '#F59E0B'),
    ]
    const queries = groupedServer(() => ({
      income: '600', spending: '250', net: '350',
      groups: [
        group(30, 'Shared Home', '100', '50', '#3B82F6'),
        group(31, 'Rent', '0', '200', '#10B981'),
        group(32, 'Boarder Income', '500', '0', '#F59E0B'),
      ],
    }), dualCatalog)
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      const income = query.get('direction') === 'income'
      queries.detail.push(query)
      return HttpResponse.json({
        from: query.get('from')!, to: query.get('to')!, direction: query.get('direction')!,
        group_by: query.get('group_by')!, currency: 'USD', limit: 25, offset: 0,
        total: 2, amount_total: income ? '600' : '250',
        data: [{
          transaction_id: 301, date: '2026-12-21', merchant: 'Synthetic Home', account_id: 1, account_name: 'Checking',
          amount: income ? '500' : '200', categories: [income ? 'Boarder Income' : 'Rent'], refund: false, split: false,
        }],
      })
    }))
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    const incomeParent = await screen.findByRole('button', { name: 'Shared Home $600.00, income' })
    expect(sankeyButton('Shared Home $250.00, spending')).toBeVisible()
    const spendingSide = screen.getByRole('region', { name: 'Spending by category' })
    const incomeSide = screen.getByRole('region', { name: 'Income by category' })
    const details = screen.getByLabelText('Selection details')

    fireEvent.click(incomeParent)
    expect(details).toHaveTextContent('Shared Home · $600.00')
    // Both sides share the category expansion state...
    expect(sankeyButton('Boarder Income $500.00, income')).toBeVisible()
    expect(sankeyButton('Rent $200.00, spending')).toBeVisible()
    expect(within(incomeSide).getByRole('button', { name: 'Collapse Shared Home' })).toHaveAttribute('aria-expanded', 'true')
    expect(within(spendingSide).getByRole('button', { name: 'Collapse Shared Home' })).toHaveAttribute('aria-expanded', 'true')
    // ...but only the income direction is highlighted for the income parent.
    expect(sankeyButton('Boarder Income $500.00, income')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Directly in Shared Home $100.00, income')).toHaveAttribute('aria-pressed', 'true')
    const rent = sankeyButton('Rent $200.00, spending')
    const spendingDirect = sankeyButton('Directly in Shared Home $50.00, spending')
    expect(rent).toHaveAttribute('aria-pressed', 'false')
    expect(rent).not.toHaveClass('bg-tint')
    expect(spendingDirect).toHaveAttribute('aria-pressed', 'false')
    expect(spendingDirect).not.toHaveClass('bg-tint')

    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))
    let dialog = await screen.findByRole('dialog', { name: 'Shared Home' })
    expect(dialog).toHaveTextContent('$600.00')
    let query = queries.detail.at(-1)!
    expect(query.get('direction')).toBe('income')
    expect(query.get('category_id')).toBe('30,31,32')
    expect(query.get('group_key')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    const incomeAgain = sankeyButton('Shared Home $600.00, income')
    expect(incomeAgain).toHaveAttribute('aria-pressed', 'true')
    expect(incomeAgain).toHaveFocus()
    expect(sankeyButton('Shared Home $250.00, spending')).toHaveAttribute('aria-pressed', 'false')
    expect(details).toHaveTextContent('Shared Home · $600.00')
    expect(screen.queryByRole('button', { name: 'Rent $200.00, spending' })).toBeNull()

    // The spending parent opens both sides again and highlights the spending
    // direction only.
    fireEvent.click(sankeyButton('Shared Home $250.00, spending'))
    expect(details).toHaveTextContent('Shared Home · $250.00')
    expect(sankeyButton('Rent $200.00, spending')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Directly in Shared Home $50.00, spending')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Boarder Income $500.00, income')).toHaveAttribute('aria-pressed', 'false')
    expect(sankeyButton('Directly in Shared Home $100.00, income')).toHaveAttribute('aria-pressed', 'false')

    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))
    dialog = await screen.findByRole('dialog', { name: 'Shared Home' })
    expect(dialog).toHaveTextContent('$250.00')
    query = queries.detail.at(-1)!
    expect(query.get('direction')).toBe('spending')
    expect(query.get('category_id')).toBe('30,31,32')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    expect(sankeyButton('Shared Home $250.00, spending')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Shared Home $250.00, spending')).toHaveFocus()
    expect(details).toHaveTextContent('Shared Home · $250.00')
  })

  it('expands a positive spending parent with a refund component and highlights the refund on the left', async () => {
    groupedServer(() => ({
      income: '500', spending: '250', net: '250',
      groups: [
        group(4, 'Shopping', '500', '0', '#EC4899'),
        group(1, 'Food & Dining', '0', '100', '#3B82F6'),
        group(2, 'Groceries', '0', '200', '#10B981'),
        group(3, 'Restaurants', '0', '-50', '#F59E0B'),
      ],
    }))
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    fireEvent.click(await screen.findByRole('button', { name: 'Food & Dining $250.00, spending' }))
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Food & Dining · $250.00')

    const refund = sankeyButton('Restaurants refunds $50.00, spending')
    expect(refund).toHaveAttribute('aria-pressed', 'true')
    expect(refund).toHaveClass('bg-tint')
    expect(sankeyButton('Groceries $200.00, spending')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Directly in Food & Dining $100.00, spending')).toHaveAttribute('aria-pressed', 'true')
    const other = sankeyButton('Shopping $500.00, income')
    expect(other).toHaveAttribute('aria-pressed', 'false')
    expect(other).toHaveStyle({ opacity: '1' })
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Spending$250.00')

    fireEvent.click(refund)
    expect(details).toHaveTextContent('Restaurants refunds · −$50.00')
    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    expect(details).toHaveTextContent('Food & Dining · $250.00')
    expect(sankeyButton('Food & Dining $250.00, spending')).toHaveFocus()
    expect(screen.queryByRole('button', { name: 'Restaurants refunds $50.00, spending' })).toBeNull()
  })

  it('selects and expands a net-refund parent from the left, keeps the negative amount and returns to it on collapse', async () => {
    const queries = groupedServer(() => ({
      income: '500', spending: '-50', net: '550',
      groups: [
        group(4, 'Shopping', '500', '0', '#EC4899'),
        group(1, 'Food & Dining', '0', '50', '#3B82F6'),
        group(2, 'Groceries', '0', '100', '#10B981'),
        group(3, 'Restaurants', '0', '-200', '#F59E0B'),
      ],
    }))
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.detail.push(query)
      return HttpResponse.json({
        from: query.get('from')!, to: query.get('to')!, direction: query.get('direction')!,
        group_by: query.get('group_by')!, currency: 'USD', limit: 25, offset: 0,
        total: 3, amount_total: '-50',
        data: [{
          transaction_id: 401, date: '2026-12-21', merchant: 'Synthetic Refund', account_id: 1, account_name: 'Checking',
          amount: '-50', categories: ['Restaurants'], refund: true, split: false,
        }],
      })
    }))
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    const refundParent = await screen.findByRole('button', { name: 'Food & Dining refunds $50.00, spending' })
    expect(refundParent).toHaveAttribute('aria-pressed', 'false')
    fireEvent.click(refundParent)
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Food & Dining · −$50.00')
    expect(within(details).getByRole('button', { name: 'Transactions' })).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Food & Dining refunds $50.00, spending' })).toBeNull()

    // The refund component stays on the left, the direct posting on the
    // right; both belong to the selected spending parent and are highlighted.
    const refundChild = sankeyButton('Restaurants refunds $200.00, spending')
    expect(refundChild).toHaveAttribute('aria-pressed', 'true')
    expect(refundChild).toHaveClass('bg-tint')
    expect(sankeyButton('Groceries $100.00, spending')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Directly in Food & Dining $50.00, spending')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Shopping $500.00, income')).toHaveAttribute('aria-pressed', 'false')
    expect(screen.getByLabelText('Report totals')).toHaveTextContent('Spending−$50.00')

    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Food & Dining' })
    expect(dialog).toHaveTextContent('−$50.00')
    const query = queries.detail.at(-1)!
    expect(query.get('direction')).toBe('spending')
    expect(query.get('category_id')).toBe('1,2,3')
    expect(query.get('group_key')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    const back = sankeyButton('Food & Dining refunds $50.00, spending')
    expect(back).toHaveAttribute('aria-pressed', 'true')
    expect(back).toHaveFocus()
    expect(details).toHaveTextContent('Food & Dining · −$50.00')
    expect(screen.queryByRole('button', { name: 'Restaurants refunds $200.00, spending' })).toBeNull()
  })

  it('expands only matched children after a child filter and keeps the merged detail exact', async () => {
    const queries = groupedServer((query) => query.get('category_id') === '2' ? {
      income: '0', spending: '380', net: '-380', count: 2,
      groups: [group(2, 'Groceries', '0', '380', '#10B981', 2)],
    } : undefined)
    renderPage(<ReportsPage />, '/?tab=cash-flow&category_id=2')
    const parent = await screen.findByRole('button', { name: 'Food & Dining $380.00, spending' })
    fireEvent.click(parent)
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Food & Dining · $380.00')
    expect(sankeyButton('Groceries $380.00, spending')).toBeVisible()
    expect(screen.queryByRole('button', { name: /Restaurants/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /Directly in/ })).toBeNull()

    fireEvent.click(within(details).getByRole('button', { name: 'Transactions' }))
    const dialog = await screen.findByRole('dialog', { name: 'Food & Dining' })
    expect(dialog).toHaveTextContent('$380.00')
    const query = queries.detail.at(-1)!
    expect(query.get('direction')).toBe('spending')
    expect(query.get('category_id')).toBe('2')
    expect(query.get('group_key')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Back to report' }))

    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    expect(details).toHaveTextContent('Food & Dining · $380.00')
    expect(sankeyButton('Food & Dining $380.00, spending')).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByRole('button', { name: 'Groceries $380.00, spending' })).toBeNull()
  })

  it('expands and collapses from the chart in Household with summary-only details', async () => {
    setHouseholdScope(1)
    groupedServer((query) => query.get('scope') === 'household'
      ? { count: undefined, missing: undefined, history_from: '2026-12-01', flows_from: '2026-12-01' }
      : undefined)
    renderPage(<ReportsPage />, '/?book=household')
    const parent = await screen.findByRole('button', { name: 'Food & Dining $620.00, spending' })
    fireEvent.click(parent)
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Food & Dining · $620.00')
    expect(details).toHaveTextContent('Shared accounts only · Summary')
    expect(within(details).queryByRole('button', { name: 'Transactions' })).toBeNull()
    expect(sankeyButton('Groceries $380.00, spending')).toBeVisible()
    expect(sankeyButton('Directly in Food & Dining $30.00, spending')).toBeVisible()
    fireEvent.click(within(details).getByRole('button', { name: 'Collapse' }))
    expect(details).toHaveTextContent('Food & Dining · $620.00')
    expect(sankeyButton('Food & Dining $620.00, spending')).toHaveFocus()
    expect(screen.queryByRole('button', { name: 'Groceries $380.00, spending' })).toBeNull()
  })

  it('only selects standalone categories, Net left and Shortfall without offering Collapse', async () => {
    groupedServer(() => ({
      income: '100', spending: '200', net: '-100',
      groups: [group(4, 'Shopping', '100', '200', '#EC4899')],
    }))
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    const shopping = await screen.findByRole('button', { name: 'Shopping $100.00, income' })
    const shortfall = screen.getByRole('button', { name: 'Shortfall $100.00, net' })
    expect(shopping.querySelector('svg')).toBeNull()
    expect(shortfall.querySelector('svg')).toBeNull()
    fireEvent.click(shopping)
    const details = screen.getByLabelText('Selection details')
    expect(details).toHaveTextContent('Shopping · $100.00')
    expect(within(details).queryByRole('button', { name: 'Collapse' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Groceries/ })).toBeNull()
    fireEvent.click(shortfall)
    expect(details).toHaveTextContent('Shortfall · −$100.00')
    expect(within(details).queryByRole('button', { name: 'Collapse' })).toBeNull()
  })

  it('keeps chart-opened groups across chart switches and a month change, and isolates another book', async () => {
    groupedServer()
    const first = renderPage(<ReportsPage />, '/?tab=cash-flow')
    await screen.findByLabelText('Report totals')
    fireEvent.click(await screen.findByRole('button', { name: 'Food & Dining $620.00, spending' }))
    expect(sankeyButton('Groceries $380.00, spending')).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Trend' }))
    expect(screen.queryByRole('button', { name: 'Groceries $380.00, spending' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Sankey' }))
    expect(await screen.findByRole('button', { name: 'Groceries $380.00, spending' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: /^Report period: / }))
    const periodDialog = await screen.findByRole('dialog', { name: 'Report period' })
    fireEvent.click(within(periodDialog).getByRole('button', { name: 'Last month' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Report period: Last month' })).toBeVisible())
    expect(await screen.findByRole('button', { name: 'Groceries $380.00, spending' })).toBeVisible()
    expect(within(screen.getByRole('region', { name: 'Spending by category' })).getByRole('button', { name: 'Collapse Food & Dining' }))
      .toHaveAttribute('aria-expanded', 'true')
    first.unmount()

    const second = renderPage(<ReportsPage />, '/?tab=cash-flow')
    expect(await screen.findByRole('button', { name: 'Groceries $380.00, spending' })).toBeVisible()
    second.unmount()

    useAuthStore.setState({ user: { id: 2, email: 'other@example.com', is_admin: false } })
    const third = renderPage(<ReportsPage />, '/?tab=cash-flow')
    expect(await screen.findByRole('button', { name: 'Food & Dining $620.00, spending' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByRole('button', { name: 'Groceries $380.00, spending' })).toBeNull()
    third.unmount()
    useAuthStore.setState({ user: { id: 1, is_admin: true } })
  })

  it('names every chart control with its transaction direction, including equal parents and refunds', async () => {
    const dualCatalog = [
      cat(30, 'Shared Home', null, '#3B82F6'),
      cat(31, 'Rent', 30, '#10B981'),
      cat(32, 'Boarder Income', 30, '#F59E0B'),
      cat(33, 'Refund', 30, '#EF4444'),
    ]
    groupedServer(() => ({
      income: '500', spending: '500', net: '0',
      groups: [
        group(30, 'Shared Home', '100', '300', '#3B82F6'),
        group(31, 'Rent', '0', '400', '#10B981'),
        group(32, 'Boarder Income', '400', '0', '#F59E0B'),
        group(33, 'Refund', '0', '-200', '#EF4444'),
      ],
    }), dualCatalog)
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    const incomeParent = await screen.findByRole('button', { name: 'Shared Home $500.00, income' })
    const spendingParent = sankeyButton('Shared Home $500.00, spending')
    expect(incomeParent).toHaveAccessibleName('Shared Home $500.00, income')
    expect(spendingParent).toHaveAccessibleName('Shared Home $500.00, spending')
    expect(screen.getAllByRole('button', { name: 'Shared Home $500.00, income' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Shared Home $500.00, spending' })).toHaveLength(1)

    fireEvent.click(incomeParent)
    expect(sankeyButton('Boarder Income $400.00, income')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Directly in Shared Home $100.00, income')).toHaveAttribute('aria-pressed', 'true')
    expect(sankeyButton('Directly in Shared Home $300.00, spending')).toHaveAttribute('aria-pressed', 'false')
    expect(sankeyButton('Rent $400.00, spending')).toHaveAttribute('aria-pressed', 'false')
    // Refunds sit on the left of the diagram but keep the spending direction.
    const refund = sankeyButton('Refund refunds $200.00, spending')
    expect(refund).toHaveAttribute('aria-pressed', 'false')
    expect(screen.getAllByRole('button', { name: 'Refund refunds $200.00, spending' })).toHaveLength(1)
  })

  it('keeps Cash Flow Trend collapse on the side list without the Sankey selection-bar action', async () => {
    groupedServer(() => ({
      trend: [{ ...month('2026-12-01', '2026-12-02', [], '1000'), income: '3000', net: '2000' }],
    }))
    renderPage(<ReportsPage />, '/?tab=cash-flow')
    await screen.findByLabelText('Report totals')
    fireEvent.click(screen.getByRole('button', { name: 'Trend' }))
    expect(await screen.findByRole('group', { name: 'Income and spending over time' })).toBeVisible()
    const spendingSide = screen.getByRole('region', { name: 'Spending by category' })
    const details = screen.getByLabelText('Selection details')
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' }))
    fireEvent.click(within(spendingSide).getByRole('button', { name: 'Groceries $380.00 in spending' }))
    expect(details).toHaveTextContent('Groceries · $380.00')
    expect(within(details).getByRole('button', { name: 'Transactions' })).toBeVisible()
    expect(within(details).queryByRole('button', { name: 'Collapse' })).toBeNull()

    const listCollapse = within(spendingSide).getByRole('button', { name: 'Collapse Food & Dining' })
    listCollapse.focus()
    fireEvent.click(listCollapse)
    expect(details).toHaveTextContent('Food & Dining · $620.00')
    expect(within(details).queryByRole('button', { name: 'Collapse' })).toBeNull()
    expect(within(spendingSide).getByRole('button', { name: 'Expand Food & Dining' })).toHaveFocus()
  })
})

describe('Reports category groups: filters', () => {
  const openFilters = async () => {
    fireEvent.click(screen.getByRole('button', { name: /^Filters/ }))
    return screen.findByRole('dialog', { name: 'Filters' })
  }

  it('arranges categories by parent, keeps collapse separate from checking, and selects the whole group from the parent', async () => {
    const queries = groupedServer()
    renderPage(<ReportsPage />, '/?tab=spending')
    expect(await screen.findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    let dialog = within(await openFilters())
    expect(dialog.getByRole('checkbox', { name: 'Food & Dining' })).not.toBeChecked()
    expect(dialog.queryByRole('checkbox', { name: 'Groceries' })).toBeNull()
    fireEvent.click(dialog.getByRole('button', { name: 'Expand Food & Dining' }))
    expect(dialog.getByRole('checkbox', { name: 'Groceries' })).toBeVisible()
    expect(dialog.getByRole('checkbox', { name: 'Restaurants' })).toBeVisible()
    fireEvent.click(dialog.getByRole('button', { name: 'Collapse Food & Dining' }))
    expect(dialog.queryByRole('checkbox', { name: 'Groceries' })).toBeNull()

    // Parent selects every currently offered key in its group.
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Food & Dining' }))
    expect(dialog.getByRole('checkbox', { name: 'Food & Dining' })).toBeChecked()
    fireEvent.click(dialog.getByRole('button', { name: 'Expand Food & Dining' }))
    expect(dialog.getByRole('checkbox', { name: 'Groceries' })).toBeChecked()
    expect(dialog.getByRole('checkbox', { name: 'Restaurants' })).toBeChecked()
    fireEvent.click(dialog.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('category_id')).toBe('1,2,3'))
    expect(await screen.findByText('Category · Food & Dining, Groceries, Restaurants')).toBeVisible()
    expect(queries.summary.at(-1)?.get('category_id')).toBe('1,2,3')

    // Reopening expands the group so the selected children are visible; all
    // are checked and unchecking the parent clears the whole group.
    dialog = within(await openFilters())
    expect(dialog.getByRole('checkbox', { name: 'Groceries' })).toBeChecked()
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Food & Dining' }))
    expect(dialog.getByRole('checkbox', { name: 'Food & Dining' })).not.toBeChecked()
    expect(dialog.getByRole('checkbox', { name: 'Groceries' })).not.toBeChecked()
    expect(dialog.getByRole('checkbox', { name: 'Restaurants' })).not.toBeChecked()
    fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
  })

  it('shows partial parents as indeterminate and keeps a single child selection exact', async () => {
    const queries = groupedServer()
    renderPage(<ReportsPage />, '/?tab=spending')
    expect(await screen.findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    let dialog = within(await openFilters())
    fireEvent.click(dialog.getByRole('button', { name: 'Expand Food & Dining' }))
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Groceries' }))
    const parent = dialog.getByRole('checkbox', { name: 'Food & Dining' })
    expect(parent).toBePartiallyChecked()
    expect(parent).not.toBeChecked()
    // Collapsing keeps checks and still shows the partial state on the parent.
    fireEvent.click(dialog.getByRole('button', { name: 'Collapse Food & Dining' }))
    expect(dialog.queryByRole('checkbox', { name: 'Groceries' })).toBeNull()
    expect(parent).toBePartiallyChecked()
    fireEvent.click(dialog.getByRole('button', { name: 'Expand Food & Dining' }))
    expect(dialog.getByRole('checkbox', { name: 'Groceries' })).toBeChecked()
    fireEvent.click(dialog.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('category_id')).toBe('2'))
    expect(await screen.findByText('Category · Groceries')).toBeVisible()
    expect(queries.summary.at(-1)?.getAll('category_id')).toEqual(['2'])

    // A saved/address exact child selection opens visibly checked under its
    // parent, stays exact on apply, and does not add parent or siblings.
    dialog = within(await openFilters())
    expect(dialog.getByRole('checkbox', { name: 'Groceries' })).toBeChecked()
    expect(dialog.getByRole('checkbox', { name: 'Food & Dining' })).toBePartiallyChecked()
    fireEvent.click(dialog.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary.at(-1)?.getAll('category_id')).toEqual(['2']))
    expect(queries.summary.at(-1)?.get('category_id')).toBe('2')
  })

  it('reopens a saved exact child view with only that child checked and never widens it', async () => {
    const queries = groupedServer((query) => {
      if (query.get('category_id') !== '2') return undefined
      return {
        income: '0', spending: '380', net: '-380', count: 2,
        groups: [group(2, 'Groceries', '0', '380', '#10B981', 2)],
      }
    })
    renderPage(<ReportsPage />, '/?tab=spending&category_id=2')
    expect(await screen.findByRole('button', { name: 'Food & Dining $380.00 in spending' })).toBeVisible()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    // Save the exact child view, clear the filter, then apply the saved view.
    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    let saved = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.change(within(saved).getByLabelText('Name this view'), { target: { value: 'Child plan' } })
    fireEvent.click(within(saved).getByRole('button', { name: 'Save current report' }))
    await waitFor(() => expect(within(saved).getByRole('button', { name: /Child plan/ })).toBeVisible())
    fireEvent.click(within(saved).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull())
    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('category_id')).toBeNull())
    expect(await screen.findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Saved reports' }))
    saved = await screen.findByRole('dialog', { name: 'Saved reports' })
    fireEvent.click(within(saved).getByRole('button', { name: /Child plan/ }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Saved reports' })).toBeNull())
    await waitFor(() => expect(queries.summary.at(-1)?.get('category_id')).toBe('2'))
    expect(await screen.findByRole('button', { name: 'Food & Dining $380.00 in spending' })).toBeVisible()
    expect(screen.getByText('Category · Groceries')).toBeVisible()

    const dialog = within(await openFilters())
    expect(dialog.getByRole('checkbox', { name: 'Groceries' })).toBeChecked()
    expect(dialog.getByRole('checkbox', { name: 'Food & Dining' })).toBePartiallyChecked()
    fireEvent.click(dialog.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('category_id')).toBe('2'))
    expect(queries.summary.at(-1)?.getAll('category_id')).toEqual(['2'])
    expect(screen.queryByText(/Restaurants/)).toBeNull()
  })

  it('uses the catalog parent name for a group whose own option is not offered', async () => {
    const queries = groupedServer()
    server.use(http.get('*/reports/options', () => item(reportOptionsFor([
      { id: 2, key: 'category:2', name: 'Groceries', color: '#10B981' },
      { id: 3, key: 'category:3', name: 'Restaurants', color: '#F59E0B' },
    ]))))
    renderPage(<ReportsPage />, '/?tab=spending')
    expect(await screen.findByRole('button', { name: 'Food & Dining $620.00 in spending' })).toBeVisible()
    const dialog = within(await openFilters())
    const parent = dialog.getByRole('checkbox', { name: 'Food & Dining' })
    expect(parent).not.toBeChecked()
    fireEvent.click(parent)
    expect(parent).toBeChecked()
    fireEvent.click(dialog.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => expect(queries.summary.at(-1)?.get('category_id')).toBe('2,3'))
  })
})
