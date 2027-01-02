// Every page opens the way it was left, with what it showed last, and is then
// brought up to date. These cases go through the whole app, where more than one
// thing changes at a time.
import { beforeAll, beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import App from './App'
import { sharedChoice } from './lib/keptViews'
import { useScopeStore } from './store/scopeStore'
import { useAuthStore } from './store/authStore'
import * as fx from './test/fixtures'
import { server } from './test/server'
import { resetStores } from './test/testUtils'

const API = '/api/v1'
const json = (data: unknown) => HttpResponse.json({ data })
const list = (data: unknown[]) => HttpResponse.json({ data, total: data.length })
const query = (request: Request) => new URL(request.url).searchParams
const bookOf = (request: Request) => (query(request).get('scope') === 'household' ? 'household' : 'personal')

// The server's side: what the members spent and share, which other devices and
// people change.
const shared = (id: number, name: string) => ({ ...fx.accountBalances[0], account_id: id, name, owner_user_id: 2, visibility: 'full_read' })
let spent: Record<'personal' | 'household', string>
let accounts: ReturnType<typeof shared>[]
let asked: string[]

// gate holds the answers of a path back until it is opened.
function gate(path: string) {
  let open!: () => void
  const wait = new Promise<void>((resolve) => { open = resolve })
  server.use(http.get(`${API}${path}`, async () => { await wait }))
  return open
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 9, 30, 12) })
  vi.stubGlobal('scrollTo', vi.fn())
  resetStores()
  useAuthStore.setState({ hydrated: false, user: null })
  useScopeStore.setState({ active: 'personal', preferred: 'personal', available: ['personal'], householdId: null, hydrated: false, loading: false, error: null })
  spent = { personal: '121', household: '900' }
  accounts = [shared(7, 'Joint Checking'), shared(8, 'Holiday Savings')]
  asked = []
  const book = { active: 'personal', available: ['personal', 'household'], household_id: 10 }
  server.use(
    http.get(`${API}/me/scope`, () => json(book)),
    http.patch(`${API}/me/scope`, async ({ request }) => json({ ...book, active: ((await request.json()) as { scope: string }).scope })),
    http.get(`${API}/dashboard/accounts`, () => list(accounts)),
    http.get(`${API}/dashboard/spend-by-category`, ({ request }) => {
      asked.push(`${query(request).get('from')} ${query(request).get('to')}`)
      return json([{ category_id: 1, name: 'Groceries', amount: spent[bookOf(request)], complete: true }])
    }),
    http.get(`${API}/reports/summary`, ({ request }) => json({
      ...fx.reportSummary, from: query(request).get('from'), to: query(request).get('to'), spending: spent[bookOf(request)],
    })),
  )
})
afterEach(() => vi.useRealTimers())
afterEach(() => { vi.unstubAllGlobals() })

function Probe() {
  const { pathname, search } = useLocation()
  const navigate = useNavigate()
  return (
    <>
      <output data-testid="address">{pathname + search}</output>
      <button type="button" onClick={() => navigate(-1)}>History back</button>
    </>
  )
}
const openApp = (address: string) => render(<MemoryRouter initialEntries={[address]}><App /><Probe /></MemoryRouter>)
const address = () => screen.getByTestId('address').textContent
const rail = () => document.querySelector('aside') as HTMLElement
const tab = (name: string) => fireEvent.click(within(rail()).getByRole('link', { name }))
const switchTo = (name: string) => {
  fireEvent.click(within(screen.getByRole('group', { name: 'Book' })).getByRole('button', { name }))
}
const pick = (picker: string, period: string) => {
  fireEvent.click(screen.getByRole('button', { name: new RegExp(`^${picker}: `) }))
  fireEvent.click(within(screen.getByRole('dialog', { name: picker })).getByRole('button', { name: period }))
}
const time = (picker: string, period: string) => screen.findByRole('button', { name: `${picker}: ${period}` })
const spending = () => screen.findByRole('region', { name: 'Spending' })
const comeBack = () => act(async () => {
  window.dispatchEvent(new Event('blur'))
  window.dispatchEvent(new Event('focus'))
})

describe('the last view', () => {
  // The pages load lazily; a cold import can outlast findBy.
  beforeAll(() => Promise.all([
    import('./pages/BudgetsPage'), import('./pages/InsightsPage'), import('./pages/InvestmentsPage'),
    import('./pages/ReportsPage'), import('./pages/TransactionsPage'),
  ]), 30_000)

  it('shares one time across every page that shows time, and keeps it when switching', async () => {
    openApp('/insights')
    await spending()
    pick('Analysis period', '6M')
    tab('Reports')
    await time('Report period', '6M')
    pick('Report period', 'Last month')
    tab('Transactions')
    expect(await time('Transaction period', 'Last month')).toBeVisible()
    tab('Investments')
    await screen.findByRole('heading', { name: 'Investments', level: 1 })
    expect(await time('Investment period', 'Last month')).toBeVisible()
    pick('Investment period', '1Y')
    tab('Insights')
    expect(await time('Analysis period', '1Y')).toBeVisible()
    // Pages that do not show time have no picker.
    tab('Goals')
    await screen.findByRole('heading', { name: 'Goals', level: 1 })
    expect(screen.queryByRole('button', { name: /period:/ })).toBeNull()
    tab('Accounts')
    await screen.findByRole('heading', { name: 'Accounts', level: 1 })
    expect(screen.queryByRole('button', { name: /period:/ })).toBeNull()
  })

  it('opens old links without time on the shared time instead of the old per-page defaults', async () => {
    server.use(http.get(`${API}/dashboard/portfolio`, () => json({
      from: '2026-10-01', to: '2026-10-31', current: true, currency: 'USD', interval: 'month', joined: [],
      gain: { total: '0', market: '0', dividends: '0', interest: '0', rewards: '0', fees: '0' },
      accounts: [], complete: true, start: '0', end: '0', return: null,
      net_deposits: { total: '0', deposits: '0', withdrawals: '0', other: '0' },
      points: [], holdings: [], income: [], unpriced: [], oldest_price: null, activity: [], activity_count: 0,
    })))
    const first = openApp('/investments')
    expect(await time('Investment period', 'This month')).toBeVisible()
    pick('Investment period', 'Last month')
    first.unmount()
    const second = openApp('/transactions')
    expect(await time('Transaction period', 'Last month')).toBeVisible()
    pick('Transaction period', '1Y')
    second.unmount()
    openApp('/investments')
    expect(await time('Investment period', '1Y')).toBeVisible()
  })

  it('shows the current shared time on browser back instead of the old one in the entry', async () => {
    openApp('/insights')
    await spending()
    pick('Analysis period', '6M')
    tab('Reports')
    await time('Report period', '6M')
    pick('Report period', '1Y')
    fireEvent.click(screen.getByRole('button', { name: 'History back' }))
    await waitFor(() => expect(address()).toMatch(/^\/insights/))
    expect(await time('Analysis period', '1Y')).toBeVisible()
  })

  it('keeps a chart link’s days for that Transactions visit only and leaves the shared time alone', async () => {
    openApp('/insights')
    await spending()
    pick('Analysis period', '6M')
    expect(sharedChoice(1)).toEqual({ key: '6m' })
    const card = await spending()
    fireEvent.click(await within(card).findByRole('link', { name: 'Groceries transactions' }))
    await waitFor(() => expect(address()).toMatch(/^\/transactions\?spending=1/))
    expect(await time('Transaction period', 'Custom')).toBeVisible()
    expect(sharedChoice(1)).toEqual({ key: '6m' })

    tab('Insights')
    expect(await time('Analysis period', '6M')).toBeVisible()
    tab('Transactions')
    expect(await time('Transaction period', '6M')).toBeVisible()
    expect(sharedChoice(1)).toEqual({ key: '6m' })
  })

  it('moves “This month” on when the month changes', async () => {
    openApp('/insights?period=month')
    await spending()
    expect(asked).toContain('2026-10-01 2026-10-31')
    tab('Budgets')
    await screen.findByRole('heading', { name: 'Budgets', level: 1 })
    vi.setSystemTime(new Date(2026, 10, 3, 12))
    asked = []
    tab('Insights')
    await time('Analysis period', 'This month')
    await waitFor(() => expect(asked).toContain('2026-11-01 2026-11-04'))
    expect(asked).not.toContain('2026-10-01 2026-10-31')
  })

  it('keeps days the user picked on every page, and a link with its own days wins for one visit', async () => {
    const first = openApp('/insights')
    await spending()
    fireEvent.click(screen.getByRole('button', { name: /^Analysis period: / }))
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Analysis period' })).getByRole('button', { name: 'Custom' }))
    const custom = await screen.findByRole('dialog', { name: 'Custom period' })
    fireEvent.change(within(custom).getByLabelText('From'), { target: { value: '2026-09-05' } })
    fireEvent.change(within(custom).getByLabelText('To'), { target: { value: '2026-09-20' } })
    fireEvent.click(within(custom).getByRole('button', { name: 'Apply' }))
    tab('Reports')
    expect(await screen.findByText(/Sep.5.–.Sep.20,.2026/)).toBeVisible()
    first.unmount()
    openApp('/reports?period=1y&tab=spending')
    expect(await time('Report period', '1Y')).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    // The link's 1Y belonged to that visit only; the next page opens on the
    // shared custom days.
    tab('Insights')
    expect(await time('Analysis period', 'Custom')).toBeVisible()
  })

  it('opens a page with what it showed and replaces it in place, with a second device’s change', async () => {
    openApp('/insights')
    expect(await within(await spending()).findAllByText('$121.00')).not.toHaveLength(0)
    tab('Budgets')
    await screen.findByRole('heading', { name: 'Budgets', level: 1 })

    spent.personal = '175'
    const open = gate('/dashboard/spend-by-category')
    tab('Insights')
    const card = await spending()
    expect(within(card).getAllByText('$121.00')).not.toHaveLength(0)
    expect(screen.queryByText('Loading…')).toBeNull()
    open()
    expect(await within(card).findAllByText('$175.00')).not.toHaveLength(0)
    expect(within(card).queryByText('$121.00')).toBeNull()

    // The page stays open while the other device goes on.
    spent.personal = '200'
    await comeBack()
    expect(await within(card).findAllByText('$200.00')).not.toHaveLength(0)
  })

  it('never passes an old figure off as new after a category changed here', async () => {
    openApp('/insights')
    await within(await spending()).findAllByText('$121.00')
    tab('Transactions')
    fireEvent.click(await screen.findByRole('button', { name: /^Category for / }))
    server.use(http.patch(`${API}/transactions/1`, () => {
      spent.personal = '70'
      return json({ ...fx.transaction1, category_id: 2 })
    }))
    fireEvent.click(within(screen.getByRole('listbox')).getAllByRole('option').find((o) => !/Groceries|Uncategorized/.test(o.textContent!))!)
    await waitFor(() => expect(spent.personal).toBe('70'))
    const open = gate('/dashboard/spend-by-category')
    tab('Insights')
    const card = await spending()
    // The earlier figures are dimmed until the new ones are in.
    expect(card).toHaveAttribute('aria-busy', 'true')
    open()
    expect(await within(card).findAllByText('$70.00')).not.toHaveLength(0)
    await waitFor(() => expect(card).toHaveAttribute('aria-busy', 'false'))
    expect(within(card).queryByText('$121.00')).toBeNull()
  })

  it('keeps each book’s figures apart while the chosen time is shared', async () => {
    openApp('/insights')
    await within(await spending()).findAllByText('$121.00')
    pick('Analysis period', '6M')
    switchTo('Household')
    await waitFor(() => expect(address()).toMatch(/^\/h\/insights/))
    expect(await within(await spending()).findAllByText('$900.00')).not.toHaveLength(0)
    expect(screen.queryByText('$121.00')).toBeNull()
    expect(await time('Analysis period', '6M')).toBeVisible()
    pick('Analysis period', '1Y')
    switchTo('Personal')
    await waitFor(() => expect(address()).toMatch(/^\/insights/))
    expect(await time('Analysis period', '1Y')).toBeVisible()
    expect(await within(await spending()).findAllByText('$121.00')).not.toHaveLength(0)
    expect(screen.queryByText('$900.00')).toBeNull()
  })

  it('drops what the household showed once a member stops sharing an account', async () => {
    openApp('/h/insights')
    expect(await screen.findByText('Holiday Savings')).toBeVisible()
    tab('Budgets')
    await screen.findByRole('heading', { name: 'Shared budgets' })
    accounts = [accounts[0]]
    spent.household = '400'
    // Opening any household page looks at what is shared.
    await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
    tab('Goals')
    await screen.findByRole('heading', { name: 'Shared goals' })
    const open = gate('/dashboard/spend-by-category')
    tab('Insights')
    await waitFor(() => expect(address()).toMatch(/^\/h\/insights/))
    expect(screen.queryByText('Holiday Savings')).toBeNull()
    expect(screen.queryByText('$900.00')).toBeNull()
    open()
    expect(await screen.findByText('Joint Checking')).toBeVisible()
    expect(screen.queryByText('Holiday Savings')).toBeNull()
    expect(await within(await spending()).findAllByText('$400.00')).not.toHaveLength(0)
  })

  it('removes an account from the open page when sharing ended elsewhere', async () => {
    openApp('/h/insights')
    expect(await screen.findByText('Holiday Savings')).toBeVisible()
    accounts = [accounts[0]]
    await comeBack()
    await waitFor(() => expect(screen.queryByText('Holiday Savings')).toBeNull())
    expect(await screen.findByText('Joint Checking')).toBeVisible()
  })

  it('shows the next person nothing of the last one after the session ended', async () => {
    openApp('/insights?period=1y')
    await within(await spending()).findAllByText('$121.00')
    let signedIn = false
    const refuse = () => (signedIn ? undefined : HttpResponse.json({ error: 'unauthorized' }, { status: 401 }))
    server.use(
      http.get(`${API}/dashboard/*`, refuse),
      http.post(`${API}/auth/signout`, () => new HttpResponse(null, { status: 204 })),
      http.post(`${API}/auth/signin`, () => { signedIn = true; return json({ id: 2, email: 'second@example.com', is_admin: false }) }),
    )
    await comeBack()
    fireEvent.change(await screen.findByLabelText('Email'), { target: { value: 'second@example.com' } })
    expect(Object.keys(window.localStorage).filter((key) => key.includes('.views.'))).toEqual([])
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'synthetic' } })
    spent.personal = '33'
    const open = gate('/dashboard/spend-by-category')
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await screen.findByRole('heading', { name: 'Insights' })
    expect(screen.queryByText('$121.00')).toBeNull()
    open()
    expect(await within(await spending()).findAllByText('$33.00')).not.toHaveLength(0)
    expect(await time('Analysis period', 'This month')).toBeVisible()
  })

  it('keeps the last figures and says so when they cannot be brought up to date', async () => {
    openApp('/insights')
    await within(await spending()).findAllByText('$121.00')
    server.use(http.get(`${API}/dashboard/*`, () => HttpResponse.error()))
    await comeBack()
    expect(await screen.findByText(/Couldn’t update this page\. It shows what was here/)).toHaveTextContent('at 12:00 PM')
    expect(within(await spending()).getAllByText('$121.00')).not.toHaveLength(0)
  })

  it('goes from a card to the same view in Reports and back, and a second tap on a tab to the top', async () => {
    openApp('/insights?period=last-month')
    const card = await spending()
    fireEvent.click(within(card).getByRole('button', { name: 'Merchants' }))
    fireEvent.click(within(card).getByRole('link', { name: 'Spending report' }))
    expect(await time('Report period', 'Last month')).toBeVisible()
    expect(screen.getByLabelText('Group by')).toHaveValue('merchant')
    fireEvent.click(screen.getByRole('button', { name: 'History back' }))
    expect(within(await spending()).getByRole('button', { name: 'Merchants' })).toHaveAttribute('aria-pressed', 'true')

    const before = address()
    vi.mocked(window.scrollTo).mockClear()
    tab('Insights')
    expect(window.scrollTo).toHaveBeenCalledWith({ top: 0, behavior: 'smooth' })
    expect(address()).toBe(before)
  })
})
