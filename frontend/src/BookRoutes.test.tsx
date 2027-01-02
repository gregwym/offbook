import { beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import App from './App'
import { server } from './test/server'
import * as fx from './test/fixtures'
import { leftAt, resetStores } from './test/testUtils'
import { useHouseholdStore } from './store/householdStore'
import { useScopeStore } from './store/scopeStore'
import type { Scope } from './types/scope'

const API = '/api/v1'
const list = <T,>(data: T[]) => HttpResponse.json({ data, total: data.length })
const item = <T,>(data: T) => HttpResponse.json({ data })

let requests: string[] = []

server.events.on('request:start', ({ request }) => {
  const { pathname, searchParams } = new URL(request.url)
  const scope = searchParams.get('scope')
  requests.push(`${request.method} ${pathname}${scope ? `?scope=${scope}` : ''}`)
})

function requested(method: string, path: string): boolean {
  return requests.includes(`${method} ${API}${path}`)
}

function countRequested(method: string, path: string): number {
  return requests.filter((r) => r === `${method} ${API}${path}`).length
}

// Two synthetic books with deliberately different rows so a page shows which
// book it actually loaded.
const personalBudget = { ...fx.budget1, id: 1, user_id: 1, household_id: null }
const householdBudget = {
  ...fx.budget1,
  id: 2,
  user_id: null,
  household_id: 10,
  amount: '900.000000000000000000',
}
const householdSpend = {
  ...fx.budgetSpend1,
  budget_id: 2,
  limit: '900',
  available: '900',
  spent: '300',
  remaining: '600',
  pct: 0.3333,
}
const householdSummary = {
  ...fx.budgetSummary1,
  budget_count: 1,
  budgeted: '900',
  available: '900',
  spent_in_budgets: '300',
  remaining: '600',
  total_spending: '300',
  not_in_budget: '0',
  unbudgeted: [],
}
const householdGoal = { ...fx.goal1, id: 2, user_id: null, household_id: 10, name: 'Kitchen renovation' }
const emptyPortfolio = {
  from: '2026-10-01', to: '2026-10-31', current: true, currency: 'USD', interval: 'day', joined: [],
  gain: { total: '0', market: '0', dividends: '0', interest: '0', rewards: '0', fees: '0' },
  accounts: [], complete: true, start: '0', end: '0', return: null,
  net_deposits: { total: '0', deposits: '0', withdrawals: '0', other: '0' },
  points: [], holdings: [], income: [], unpriced: [], oldest_price: null, activity: [], activity_count: 0,
}

// A report, budget or goal request answers for the book it asks about.
const inBook = (request: Request) => (new URL(request.url).searchParams.get('scope') === 'household' ? 'household' : 'personal')

function installBookHandlers({
  active = 'personal' as Scope,
  available = ['personal', 'household'] as Scope[],
  householdId = 10 as number | null,
} = {}) {
  server.use(
    http.get(`${API}/me/scope`, () => item({ active, available, household_id: householdId })),
    http.patch(`${API}/me/scope`, async ({ request }) => {
      const body = (await request.json()) as { scope: Scope }
      const next = body.scope
      const nextAvailable = next === 'household' && !available.includes('household')
        ? [...available, 'household']
        : available
      return item({ active: next, available: nextAvailable, household_id: householdId })
    }),
    http.get(`${API}/dashboard/summary`, ({ request }) => item({ ...fx.dashboardSummary, net_worth: { personal: '10000', household: '20000' }[inBook(request)] })),
    http.get(`${API}/budgets`, ({ request }) => list([{ personal: personalBudget, household: householdBudget }[inBook(request)]])),
    http.get(`${API}/budgets/summary`, ({ request }) => item({ personal: fx.budgetSummary1, household: householdSummary }[inBook(request)])),
    http.get(`${API}/budgets/spend`, ({ request }) => list([{ personal: fx.budgetSpend1, household: householdSpend }[inBook(request)]])),
    http.get(`${API}/savings-goals`, ({ request }) => list([{ personal: fx.goal1, household: householdGoal }[inBook(request)]])),
  )
}

function Probe() {
  const location = useLocation()
  const navigate = useNavigate()
  return (
    <>
      <div data-testid="path">{location.pathname}</div>
      <div data-testid="search">{location.search}</div>
      <button type="button" onClick={() => navigate(-1)}>History back</button>
      <button type="button" onClick={() => navigate(1)}>History forward</button>
    </>
  )
}

function renderAt(entry: string) {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <App />
      <Probe />
    </MemoryRouter>,
  )
}

function resetForRouteTest() {
  resetStores()
  useScopeStore.setState({
    active: 'personal',
    preferred: 'personal',
    available: ['personal'],
    householdId: null,
    hydrated: false,
    loading: false,
    error: null,
  })
}

function path() {
  return screen.getByTestId('path').textContent
}

function search() {
  return screen.getByTestId('search').textContent
}

function sidebarNav(): HTMLElement {
  const aside = document.querySelector('aside')
  if (!aside) throw new Error('sidebar not found')
  return within(aside).getByRole('navigation')
}

function navLink(label: string | RegExp) {
  return within(sidebarNav()).getByRole('link', { name: label })
}

function expectPersonalNav(activeHref: string, activeLabel: string) {
  const nav = sidebarNav()
  expect(within(nav).getAllByRole('link').map((link) => link.getAttribute('title'))).toEqual([
    'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings',
  ])
  expect(within(nav).getByRole('link', { name: /Insights/ })).toHaveAttribute('href', '/insights')
  expect(within(nav).getByRole('link', { name: /Accounts/ })).toHaveAttribute('href', '/accounts')
  expect(within(nav).getByRole('link', { name: /Transactions/ })).toHaveAttribute('href', '/transactions')
  expect(navLink(activeLabel)).toHaveAttribute('href', activeHref)
  expect(navLink(activeLabel)).toHaveAttribute('aria-current', 'page')
}

function expectHouseholdNav(activeHref: string, activeLabel: string) {
  const nav = sidebarNav()
  expect(within(nav).getAllByRole('link').map((link) => link.getAttribute('title'))).toEqual([
    'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings',
  ])
  expect(within(nav).getByRole('link', { name: /Insights/ })).toHaveAttribute('href', '/h/insights')
  expect(within(nav).getByRole('link', { name: /Accounts/ })).toHaveAttribute('href', '/h/accounts')
  expect(within(nav).getByRole('link', { name: /Transactions/ })).toHaveAttribute('href', '/h/transactions')
  expect(navLink(activeLabel)).toHaveAttribute('href', activeHref)
  expect(navLink(activeLabel)).toHaveAttribute('aria-current', 'page')
}

function scopeSwitch() {
  return screen.getByRole('group', { name: 'Book' })
}

function clickScope(label: 'Personal' | 'Household') {
  fireEvent.click(within(scopeSwitch()).getByRole('button', { name: label }))
}

function openCreateFromSettings(): HTMLElement {
  fireEvent.click(screen.getByRole('button', { name: /Create a household/i }))
  return screen.getByRole('dialog')
}

function patchedPaths(): string[] {
  return requests.filter((r) => r.startsWith('PATCH '))
}

beforeEach(() => {
  requests = []
  resetForRouteTest()
})

describe('book routes', () => {
  // The routes load their pages lazily; a cold import can outlast findBy.
  beforeAll(() => Promise.all([
    import('./pages/AccountsPage'), import('./pages/BudgetsPage'),
    import('./pages/InsightsPage'), import('./pages/ReportsPage'), import('./pages/RulesPage'), import('./pages/SavingsGoalsPage'), import('./pages/SettingsPage'),
  ]), 30_000)

  it('HouseholdDeepLinks: opens and refreshes /h/budgets in the household book without personal requests', async () => {
    installBookHandlers({ active: 'personal' })
    const first = renderAt('/h/budgets')

    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'New shared budget' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^New budget$/ })).toBeNull()
    expect(screen.getAllByText('$900.00').length).toBeGreaterThan(0)
    expectHouseholdNav('/h/budgets', 'Budgets')
    expect(path()).toBe('/h/budgets')
    expect(requested('GET', '/budgets?scope=household')).toBe(true)
    expect(requested('GET', '/budgets/spend?scope=household')).toBe(true)
    expect(requested('GET', '/budgets')).toBe(false)
    expect(requested('GET', '/budgets/summary')).toBe(false)
    expect(requested('GET', '/budgets/spend')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)

    // Refresh: a fresh mount hits /me/scope again (still preferring personal)
    // and must land on the same household page without writing the preference.
    first.unmount()
    requests = []
    resetForRouteTest()
    renderAt('/h/budgets')

    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^New budget$/ })).toBeNull()
    expectHouseholdNav('/h/budgets', 'Budgets')
    expect(requested('GET', '/budgets')).toBe(false)
    expect(requested('GET', '/budgets/summary')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
  })

  it('HouseholdDeepLinks: opens /h/goals in the household book without personal goal requests', async () => {
    installBookHandlers({ active: 'personal' })
    renderAt('/h/goals')

    expect(await screen.findByRole('heading', { name: 'Shared goals' })).toBeInTheDocument()
    expect(await screen.findByText('Kitchen renovation')).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'New shared goal' })).toBeInTheDocument()
    expect(screen.queryByText('Emergency fund')).toBeNull()
    expect(screen.queryByRole('button', { name: /^New goal$/ })).toBeNull()
    expectHouseholdNav('/h/goals', 'Goals')
    expect(path()).toBe('/h/goals')
    expect(requested('GET', '/savings-goals?scope=household')).toBe(true)
    expect(requested('GET', '/savings-goals')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
  })

  it('HouseholdDeepLinks: waits for the delayed scope response without flashing or querying the wrong book', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    let scopeAsked = false
    installBookHandlers({ active: 'personal' })
    server.use(
      http.get(`${API}/me/scope`, async () => {
        scopeAsked = true
        await gate
        return item({ active: 'personal', available: ['personal', 'household'], household_id: 10 })
      }),
    )

    renderAt('/h/budgets')
    await waitFor(() => expect(scopeAsked).toBe(true))
    expect(screen.queryByRole('heading', { name: 'Budgets' })).toBeNull()
    expect(screen.queryByRole('heading', { name: 'Shared budgets' })).toBeNull()
    expect(screen.queryByRole('button', { name: /New budget|New shared budget/ })).toBeNull()
    expect(requested('GET', '/budgets')).toBe(false)
    expect(requested('GET', '/budgets?scope=household')).toBe(false)
    expect(requested('GET', '/budgets/spend?scope=household')).toBe(false)

    release()
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^New budget$/ })).toBeNull()
    expectHouseholdNav('/h/budgets', 'Budgets')
    expect(requested('GET', '/budgets')).toBe(false)
    expect(requested('GET', '/budgets/summary')).toBe(false)
    expect(screen.queryByText('New budget')).toBeNull()
  })

  it('PersonalDeepLinks: opens /accounts, /budgets and /savings-goals in the personal book when the preference is household', async () => {
    installBookHandlers({ active: 'household' })
    const first = renderAt('/accounts')

    expect(await screen.findByRole('heading', { name: 'Accounts', level: 1 })).toBeInTheDocument()
    // Personal /accounts opens the personal book and its header switch.
    expectPersonalNav('/accounts', 'Accounts')
    expect(path()).toBe('/accounts')
    expect(requested('GET', '/dashboard/summary?scope=household')).toBe(false)
    expect(requested('GET', '/budgets?scope=household')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    first.unmount()

    requests = []
    resetForRouteTest()
    const second = renderAt('/budgets')
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'New budget' })).toBeInTheDocument()
    expect(screen.getAllByText('$500.00').length).toBeGreaterThan(0)
    expect(screen.queryByRole('heading', { name: 'Shared budgets' })).toBeNull()
    expectPersonalNav('/budgets', 'Budgets')
    expect(path()).toBe('/budgets')
    expect(requested('GET', '/budgets?scope=household')).toBe(false)
    expect(requested('GET', '/budgets/spend?scope=household')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    second.unmount()

    requests = []
    resetForRouteTest()
    renderAt('/savings-goals')
    expect(await screen.findByRole('heading', { name: 'Goals' })).toBeInTheDocument()
    expect(await screen.findByText('Emergency fund')).toBeInTheDocument()
    expect(screen.queryByText('Kitchen renovation')).toBeNull()
    expect(await screen.findByRole('button', { name: 'New goal' })).toBeInTheDocument()
    expectPersonalNav('/savings-goals', 'Goals')
    expect(path()).toBe('/savings-goals')
    expect(requested('GET', '/savings-goals?scope=household')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
  })

  it('PersonalDeepLinks: /rules stands under Transactions and /savings-goals under More', async () => {
    installBookHandlers({ active: 'personal' })
    const rules = renderAt('/rules')
    await screen.findByRole('heading', { name: 'Rules' })
    expect(navLink('Transactions')).toHaveAttribute('aria-current', 'page')
    rules.unmount()

    renderAt('/savings-goals')
    await screen.findByRole('heading', { name: 'Goals' })
    expect(navLink('Goals')).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('button', { name: 'More' })).toHaveClass('text-accent')
    expect(screen.getByRole('button', { name: 'More' })).not.toHaveClass('text-sub')
  })

  it('Reports entries: both books list Reports after Investments and keep it in the four quick links', async () => {
    installBookHandlers({ active: 'personal' })
    const personal = renderAt('/reports')
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expect(path()).toBe('/reports')
    const personalLabels = within(sidebarNav()).getAllByRole('link').map((link) => link.getAttribute('title'))
    expect(personalLabels).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
    expect(navLink('Reports')).toHaveAttribute('href', '/reports')
    expect(navLink('Reports')).toHaveAttribute('aria-current', 'page')
    expect(requested('GET', '/reports/options')).toBe(true)
    expect(requested('GET', '/reports/summary')).toBe(true)
    const personalDock = document.querySelector('nav.fixed[aria-label="Main"]') as HTMLElement
    expect(within(personalDock).getAllByRole('link').map((link) => link.textContent?.trim())).toEqual(['Insights', 'Accounts', 'Investments', 'Reports'])
    expect(navLink('Reports')).toHaveAttribute('aria-current', 'page')
    fireEvent.click(screen.getByRole('button', { name: 'More' }))
    expect(within(screen.getByRole('menu', { name: 'More pages' })).getByRole('menuitem', { name: /Transactions/ })).toBeInTheDocument()
    personal.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'personal' })
    const household = renderAt('/h/reports')
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expect(path()).toBe('/h/reports')
    const householdLabels = within(sidebarNav()).getAllByRole('link').map((link) => link.getAttribute('title'))
    expect(householdLabels).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
    expect(navLink('Reports')).toHaveAttribute('href', '/h/reports')
    expect(navLink('Reports')).toHaveAttribute('aria-current', 'page')
    expect(requested('GET', '/reports/options?scope=household')).toBe(true)
    expect(requested('GET', '/reports/summary?scope=household')).toBe(true)
    expect(requested('GET', '/reports/options')).toBe(false)
    const householdDock = document.querySelector('nav.fixed[aria-label="Main"]') as HTMLElement
    expect(within(householdDock).getAllByRole('link').map((link) => link.textContent?.trim())).toEqual(['Insights', 'Accounts', 'Investments', 'Reports'])
    fireEvent.click(screen.getByRole('button', { name: 'More' }))
    expect(within(screen.getByRole('menu', { name: 'More pages' })).getByRole('menuitem', { name: /Goals/ })).toBeInTheDocument()
    household.unmount()
  })

  it('Reports entries: navigation keeps the last filters and a book switch pairs the Reports page', async () => {
    installBookHandlers({ active: 'personal' })
    const first = renderAt('/reports?period=1y&tab=spending&category_id=1')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    fireEvent.click(navLink('Insights'))
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    fireEvent.click(navLink('Reports'))
    await waitFor(() => expect(path()).toBe('/reports'))
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    // The link-supplied 1Y lasted one visit; returning from the menu uses
    // the shared time, which is still This month.
    expect(screen.getByRole('button', { name: 'Report period: This month' })).toBeVisible()
    await waitFor(() => expect(search()).toContain('category_id=1'))
    first.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'personal' })
    const second = renderAt('/reports?period=1y&tab=spending&category_id=1')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    const personalOptionsBefore = requests.filter((r) => r === `GET ${API}/reports/options`).length
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/reports'))
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expectHouseholdNav('/h/reports', 'Reports')
    expect(requested('GET', '/reports/options?scope=household')).toBe(true)
    expect(requests.filter((r) => r === `GET ${API}/reports/options`).length).toBe(personalOptionsBefore)
    // The category filter is shared between books and stays; the account
    // filter, when one is set, is the one that clears.
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/reports'))
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expectPersonalNav('/reports', 'Reports')
    second.unmount()
  })

  it('Reports entries: the Insights cards open Reports with the same book, dates, grouping and view, and the way back leads to them', async () => {
    installBookHandlers({ active: 'personal' })
    const first = renderAt('/insights?period=1y&spending=merchants')
    fireEvent.click(await screen.findByRole('link', { name: 'Spending report' }))
    await waitFor(() => expect(path()).toBe('/reports'))
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    expect(screen.getByLabelText('Group by')).toHaveValue('merchant')
    expect(within(screen.getByRole('group', { name: 'Spending chart' })).getByRole('button', { name: 'Rank' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('button', { name: 'History back' }))
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(screen.getByRole('button', { name: 'Merchants' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByRole('button', { name: 'Analysis period: 1Y' })).toBeVisible()
    first.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'personal' })
    const second = renderAt('/h/insights?period=6m')
    fireEvent.click(await screen.findByRole('link', { name: 'Cash flow report' }))
    await waitFor(() => expect(path()).toBe('/h/reports'))
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expect(await screen.findByRole('region', { name: 'Cash flow report' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Cash Flow' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('button', { name: 'Report period: 6M' })).toBeVisible()
    await waitFor(() => expect(requested('GET', '/reports/options?scope=household')).toBe(true))
    expect(requested('GET', '/reports/options')).toBe(false)
    expect(requested('GET', '/dashboard/summary')).toBe(false)
    second.unmount()
  })

  it('PersonalDeepLinks: an address nothing answers to opens Insights', async () => {
    installBookHandlers({ active: 'personal' })
    renderAt('/accounts/1/no-such-page')
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    expect(path()).toBe('/insights')
  })

  it('PersonalDeepLinks: redirects both dashboard paths and opens Settings with the last chosen book around it', async () => {
    installBookHandlers({ active: 'household' })
    const first = renderAt('/dashboard')

    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(await screen.findAllByText('$10,000.00')).not.toHaveLength(0)
    expectPersonalNav('/insights', 'Insights')
    expect(requested('GET', '/dashboard/summary')).toBe(true)
    expect(requested('GET', '/dashboard/summary?scope=household')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    first.unmount()

    requests = []
    resetForRouteTest()
    const second = renderAt('/h/dashboard')
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    await waitFor(() => expect(path()).toBe('/h/insights'))
    expect(await screen.findAllByText('$20,000')).not.toHaveLength(0)
    expectHouseholdNav('/h/insights', 'Insights')
    expect(requested('GET', '/dashboard/summary?scope=household')).toBe(true)
    expect(requested('GET', '/dashboard/summary')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    second.unmount()

    requests = []
    resetForRouteTest()
    const third = renderAt('/settings')
    expect(await screen.findByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()
    expectHouseholdNav('/settings', 'Settings')
    expect(path()).toBe('/settings')
    expect(requested('GET', '/household')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    third.unmount()

    requests = []
    resetForRouteTest()
    renderAt('/h/settings')
    expect(await screen.findByRole('region', { name: 'Profile' })).toBeInTheDocument()
    expectHouseholdNav('/settings', 'Settings')
    expect(path()).toBe('/settings/household')
    expect(requested('GET', '/household')).toBe(true)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
  })

  it('SwitchAndBack: explicit switches replace the URL and add no history step, and history navigation never PATCHes the preference', async () => {
    installBookHandlers({ active: 'personal' })
    renderAt('/insights')
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    fireEvent.click(navLink('Budgets'))
    await waitFor(() => expect(path()).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()

    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expectHouseholdNav('/h/budgets', 'Budgets')
    expect(screen.queryByRole('heading', { name: 'Budgets' })).toBeNull()
    expect(countRequested('PATCH', '/me/scope')).toBe(1)

    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    expectPersonalNav('/budgets', 'Budgets')
    expect(countRequested('PATCH', '/me/scope')).toBe(2)

    requests = []
    fireEvent.click(screen.getByRole('button', { name: 'History back' }))
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    expectPersonalNav('/insights', 'Insights')
    expect(countRequested('PATCH', '/me/scope')).toBe(0)

    fireEvent.click(screen.getByRole('button', { name: 'History forward' }))
    await waitFor(() => expect(path()).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    expectPersonalNav('/budgets', 'Budgets')
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
  })

  it('SwitchAndBack: pairs goals with household goals, lets Accounts and Settings pass through, and hides the switch there', async () => {
    installBookHandlers({ active: 'personal' })
    const goals = renderAt('/savings-goals')
    expect(await screen.findByRole('heading', { name: 'Goals' })).toBeInTheDocument()
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/goals'))
    expect(await screen.findByRole('heading', { name: 'Shared goals' })).toBeInTheDocument()
    expectHouseholdNav('/h/goals', 'Goals')
    goals.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'personal' })
    const household = renderAt('/h/insights')
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    // Accounts has a household view of its own, with the shared switch.
    fireEvent.click(navLink('Accounts'))
    await waitFor(() => expect(path()).toBe('/h/accounts'))
    expect(await screen.findByRole('heading', { name: 'Accounts', level: 1 })).toBeInTheDocument()
    expect(scopeSwitch()).toBeVisible()
    expectHouseholdNav('/h/accounts', 'Accounts')
    fireEvent.click(navLink('Insights'))
    await waitFor(() => expect(path()).toBe('/h/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    expectHouseholdNav('/h/insights', 'Insights')

    // Settings is one page for both books and has neither time nor switch.
    fireEvent.click(navLink('Settings'))
    await waitFor(() => expect(path()).toBe('/settings'))
    expect(await screen.findByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()
    expect(screen.queryByRole('group', { name: 'Book' })).toBeNull()
    expectHouseholdNav('/settings', 'Settings')
    household.unmount()

    requests = []
    resetForRouteTest()
    renderAt('/h/members')
    expect(await screen.findByRole('button', { name: /Invite member/ })).toBeInTheDocument()
    expect(path()).toBe('/settings/members')
    expect(screen.queryByRole('group', { name: 'Book' })).toBeNull()
  })

  it('SwitchAndBack: a failed save stays on the chosen book without an error, and the next switch tries to save again', async () => {
    installBookHandlers({ active: 'personal' })
    let calls = 0
    server.use(
      http.patch(`${API}/me/scope`, async ({ request }) => {
        calls += 1
        const body = (await request.json()) as { scope: Scope }
        if (calls === 1) {
          return HttpResponse.json({ error: 'invalid scope', code: 'BAD_REQUEST' }, { status: 400 })
        }
        return item({ active: body.scope, available: ['personal', 'household'], household_id: 10 })
      }),
    )
    renderAt('/budgets')

    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expectHouseholdNav('/h/budgets', 'Budgets')
    expect(scopeSwitch()).toBeInTheDocument()
    expect(useScopeStore.getState().active).toBe('household')
    expect(useScopeStore.getState().error).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(requested('GET', '/budgets?scope=household')).toBe(true)

    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    expectPersonalNav('/budgets', 'Budgets')
    expect(countRequested('PATCH', '/me/scope')).toBe(2)
    expect(useScopeStore.getState().active).toBe('personal')
  })

  it('SwitchAndBack: does not carry a personal form or late personal data into the household book', async () => {
    let releaseBudgets!: () => void
    const budgetGate = new Promise<void>((resolve) => { releaseBudgets = resolve })
    installBookHandlers({ active: 'personal' })
    server.use(
      http.get(`${API}/budgets`, async ({ request }) => {
        if (inBook(request) === 'household') return list([householdBudget])
        await budgetGate
        return list([personalBudget])
      }),
    )
    renderAt('/budgets')

    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    fireEvent.click(await screen.findByRole('button', { name: 'New budget' }))
    expect(await screen.findByRole('dialog')).toBeInTheDocument()

    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByText('New budget')).toBeNull()

    releaseBudgets()
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(screen.getAllByText('$900.00').length).toBeGreaterThan(0)
    expect(screen.queryByText('$500.00')).toBeNull()
  })

  it('NoHousehold: opening a household link redirects to the personal safe entry without household requests or PATCH', async () => {
    installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    const first = renderAt('/h/budgets')

    await waitFor(() => expect(path()).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'New budget' })).toBeInTheDocument()
    expectPersonalNav('/budgets', 'Budgets')
    expect(requested('GET', '/budgets?scope=household')).toBe(false)
    expect(requested('GET', '/household')).toBe(false)
    expect(requested('GET', '/budgets/spend?scope=household')).toBe(false)
    expect(requestedAnyHouseholdData()).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    first.unmount()

    requests = []
    resetForRouteTest()
    renderAt('/h/goals')
    await waitFor(() => expect(path()).toBe('/savings-goals'))
    expect(await screen.findByRole('heading', { name: 'Goals' })).toBeInTheDocument()
    expect(await screen.findByText('Emergency fund')).toBeInTheDocument()
    expectPersonalNav('/savings-goals', 'Goals')
    expect(requestedAnyHouseholdData()).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
  })

  it('InitialScopeRetry: /accounts recovers after failed scope loading without ledger requests or PATCH', async () => {
    let scopeCalls = 0
    let releasePending!: () => void
    const pendingGate = new Promise<void>((resolve) => { releasePending = resolve })
    installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    server.use(
      http.get(`${API}/me/scope`, async () => {
        scopeCalls += 1
        if (scopeCalls === 1) {
          return HttpResponse.json({ error: 'temporarily unavailable' }, { status: 503 })
        }
        if (scopeCalls === 2) {
          await pendingGate
          return HttpResponse.json({ error: 'temporarily unavailable' }, { status: 503 })
        }
        return item({ active: 'personal', available: ['personal'], household_id: null })
      }),
    )
    renderAt('/accounts')

    expect(await screen.findByRole('alert')).toHaveTextContent(/couldn't load/i)
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(path()).toBe('/accounts')
    expect(document.querySelector('aside')).toBeNull()
    expect(screen.queryByRole('heading')).toBeNull()
    expect(requested('GET', '/accounts')).toBe(false)
    expect(requestedAnyHouseholdData()).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(scopeCalls).toBe(2))
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(countRequested('GET', '/me/scope')).toBe(2)
    expect(requested('GET', '/accounts')).toBe(false)
    expect(requestedAnyHouseholdData()).toBe(false)

    releasePending()
    expect(await screen.findByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(screen.getByRole('alert')).toBeInTheDocument()
    expect(path()).toBe('/accounts')
    expect(requested('GET', '/accounts')).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('heading', { name: 'Accounts', level: 1 })).toBeInTheDocument()
    expect(path()).toBe('/accounts')
    expectPersonalNav('/accounts', 'Accounts')
    expect(requested('GET', '/accounts')).toBe(true)
    expect(requestedAnyHouseholdData()).toBe(false)
    expect(patchedPaths()).toEqual([])
  })

  it('InitialScopeRetry: /h/budgets recovers after a 503 and keeps the household deep link', async () => {
    let scopeCalls = 0
    installBookHandlers({ active: 'personal', available: ['personal', 'household'], householdId: 10 })
    server.use(
      http.get(`${API}/me/scope`, () => {
        scopeCalls += 1
        if (scopeCalls === 1) {
          return HttpResponse.json({ error: 'temporarily unavailable' }, { status: 503 })
        }
        return item({ active: 'personal', available: ['personal', 'household'], household_id: 10 })
      }),
    )
    renderAt('/h/budgets')

    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(path()).toBe('/h/budgets')
    expect(screen.queryByRole('heading')).toBeNull()
    expect(screen.queryByRole('button', { name: /New budget|New shared budget/ })).toBeNull()
    expect(requested('GET', '/budgets')).toBe(false)
    expect(requestedAnyHouseholdData()).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'New shared budget' })).toBeInTheDocument()
    expect(screen.getAllByText('$900.00').length).toBeGreaterThan(0)
    expectHouseholdNav('/h/budgets', 'Budgets')
    expect(path()).toBe('/h/budgets')
    expect(requested('GET', '/budgets?scope=household')).toBe(true)
    expect(requested('GET', '/budgets')).toBe(false)
    expect(patchedPaths()).toEqual([])
  })

  it('CreateRoute: creates from a personal page and enters /h/insights after confirmation', async () => {
    let scopeView: { active: Scope; available: Scope[]; household_id: number | null } = {
      active: 'personal',
      available: ['personal'],
      household_id: null,
    }
    installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    server.use(
      http.get(`${API}/me/scope`, () => item(scopeView)),
      http.post(`${API}/household`, () => {
        scopeView = { active: 'household', available: ['personal', 'household'], household_id: 10 }
        return item(fx.householdDetail.household)
      }),
    )

    renderAt('/settings/household')
    expect(await screen.findByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()
    const createDialog = openCreateFromSettings()
    fireEvent.change(within(createDialog).getByRole('textbox'), { target: { value: 'Test House' } })
    fireEvent.click(within(createDialog).getByRole('button', { name: 'Create household' }))

    await waitFor(() => expect(path()).toBe('/h/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    expectHouseholdNav('/h/insights', 'Insights')
    expect(await screen.findAllByText('$20,000')).not.toHaveLength(0)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(countRequested('POST', '/household')).toBe(1)
    expect(countRequested('GET', '/me/scope')).toBe(2)
    expect(requested('GET', '/dashboard/summary?scope=household')).toBe(true)
    expect(patchedPaths()).toEqual([])
  })

  it('CreateRoute: failed write keeps the form and unconfirmed membership never mounts the household page', async () => {
    let mode: 'fail' | 'unconfirmed' | 'confirmed' = 'fail'
    let scopeView: { active: Scope; available: Scope[]; household_id: number | null } = {
      active: 'personal',
      available: ['personal'],
      household_id: null,
    }
    installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    server.use(
      http.get(`${API}/me/scope`, () => item(scopeView)),
      http.post(`${API}/household`, () => {
        if (mode === 'fail') {
          return HttpResponse.json({ error: 'could not create household' }, { status: 400 })
        }
        if (mode === 'unconfirmed') {
          scopeView = { active: 'personal', available: ['personal'], household_id: null }
        } else {
          scopeView = { active: 'household', available: ['personal', 'household'], household_id: 10 }
        }
        return item(fx.householdDetail.household)
      }),
    )
    renderAt('/settings/household')
    expect(await screen.findByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()

    const failedDialog = openCreateFromSettings()
    fireEvent.change(within(failedDialog).getByRole('textbox'), { target: { value: 'Test House' } })
    fireEvent.click(within(failedDialog).getByRole('button', { name: 'Create household' }))

    expect(await within(failedDialog).findByRole('alert')).toHaveTextContent(/could not create household/i)
    expect(path()).toBe('/settings/household')
    expect(screen.getByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()
    expect(within(failedDialog).getByRole('textbox')).toHaveValue('Test House')
    expect(screen.queryByRole('navigation', { name: /Members/i })).toBeNull()
    expect(requestedAnyHouseholdData()).toBe(false)
    expect(countRequested('POST', '/household')).toBe(1)
    expect(countRequested('GET', '/me/scope')).toBe(1)

    mode = 'unconfirmed'
    fireEvent.click(within(failedDialog).getByRole('button', { name: 'Create household' }))
    await waitFor(() => expect(countRequested('POST', '/household')).toBe(2))
    expect(await within(failedDialog).findByRole('alert')).toHaveTextContent(/couldn't refresh your books/i)
    expect(within(failedDialog).getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(within(failedDialog).queryByRole('button', { name: 'Create household' })).toBeNull()
    expect(path()).toBe('/settings/household')
    expect(screen.getByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Insights' })).toBeNull()
    expect(requestedAnyHouseholdData()).toBe(false)
    expect(countRequested('GET', '/me/scope')).toBe(2)

    mode = 'confirmed'
    scopeView = { active: 'household', available: ['personal', 'household'], household_id: 10 }
    fireEvent.click(within(failedDialog).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(path()).toBe('/h/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    expectHouseholdNav('/h/insights', 'Insights')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(countRequested('POST', '/household')).toBe(2)
    expect(patchedPaths()).toEqual([])
  })

  it('MembershipRefreshRetry: a failed refresh after creating a household retries only the read and then enters the household', async () => {
    let hasHousehold = false
    let scopeCalls = 0
    installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    server.use(
      http.get(`${API}/me/scope`, () => {
        scopeCalls += 1
        if (!hasHousehold) {
          return item({ active: 'personal', available: ['personal'], household_id: null })
        }
        if (scopeCalls === 2) {
          return HttpResponse.json({ error: 'temporarily unavailable' }, { status: 503 })
        }
        return item({ active: 'household', available: ['personal', 'household'], household_id: 10 })
      }),
      http.post(`${API}/household`, () => {
        hasHousehold = true
        return item(fx.householdDetail.household)
      }),
    )
    renderAt('/settings/household')
    expect(await screen.findByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()

    const dialog = openCreateFromSettings()
    fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Test House' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create household' }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(/couldn't refresh your books/i)
    expect(within(dialog).getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: 'Create household' })).toBeNull()
    expect(within(dialog).getByRole('textbox')).toBeDisabled()
    expect(path()).toBe('/settings/household')
    expect(screen.getByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()
    expect(requestedAnyHouseholdData()).toBe(false)
    expect(countRequested('POST', '/household')).toBe(1)
    expect(countRequested('GET', '/me/scope')).toBe(2)

    fireEvent.click(within(dialog).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(path()).toBe('/h/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    expectHouseholdNav('/h/insights', 'Insights')
    expect(await screen.findAllByText('$20,000')).not.toHaveLength(0)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(countRequested('POST', '/household')).toBe(1)
    expect(countRequested('GET', '/me/scope')).toBe(3)
    expect(patchedPaths()).toEqual([])
  })

  it('HeaderAndSwitch: all five pages show the switch beside time, Goals only the switch, and no household hides it', async () => {
    server.use(http.get(`${API}/dashboard/portfolio`, () => item(emptyPortfolio)))
    installBookHandlers({ active: 'personal' })
    const pages = [
      ['/insights', 'Insights', 'Analysis period'],
      ['/reports', 'Reports', 'Report period'],
      ['/investments', 'Investments', 'Investment period'],
      ['/budgets', 'Budgets', 'Budget month'],
      ['/savings-goals', 'Goals', null],
    ] as const
    for (const [to, heading, picker] of pages) {
      const view = renderAt(to)
      expect(await screen.findByRole('heading', { name: heading, level: 1 })).toBeInTheDocument()
      expect(scopeSwitch()).toBeInTheDocument()
      if (picker) expect(screen.getByRole('button', { name: new RegExp(`^${picker}: `) })).toBeInTheDocument()
      else expect(screen.queryByRole('button', { name: /^(Analysis period|Report period|Investment period|Transaction period|Budget month): / })).toBeNull()
      view.unmount()
      resetForRouteTest()
      installBookHandlers({ active: 'personal' })
    }
    installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    for (const [to, heading] of pages) {
      const view = renderAt(to)
      expect(await screen.findByRole('heading', { name: heading, level: 1 })).toBeInTheDocument()
      expect(screen.queryByRole('group', { name: 'Book' })).toBeNull()
      view.unmount()
      resetForRouteTest()
      installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    }
  })

  it('HomeReopen: / enters the last chosen book and does not overwrite it', async () => {
    installBookHandlers({ active: 'household' })
    const first = renderAt('/')

    expect(await screen.findByRole('heading', { name: 'Insights', level: 1 })).toBeInTheDocument()
    await waitFor(() => expect(path()).toBe('/h/insights'))
    expectHouseholdNav('/h/insights', 'Insights')
    expect(requested('GET', '/dashboard/summary?scope=household')).toBe(true)
    expect(requested('GET', '/dashboard/summary')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    expect(useScopeStore.getState().active).toBe('household')
    expect(useScopeStore.getState().preferred).toBe('household')
    first.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'household' })
    // The device kept the last choice across the app being closed.
    useScopeStore.setState({
      active: 'household', preferred: 'household', available: ['personal', 'household'], householdId: 10,
      hydrated: true, earlier: true, loading: false, error: null,
    })
    renderAt('/')

    expect(await screen.findByRole('heading', { name: 'Insights', level: 1 })).toBeInTheDocument()
    await waitFor(() => expect(path()).toBe('/h/insights'))
    expectHouseholdNav('/h/insights', 'Insights')
    expect(requested('GET', '/dashboard/summary?scope=household')).toBe(true)
    expect(requested('GET', '/dashboard/summary')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    expect(useScopeStore.getState().active).toBe('household')
    expect(useScopeStore.getState().preferred).toBe('household')
  })

  it('BookSwitchFilters: a remembered Investments account filter does not return after switching book', async () => {
    const portfolioQueries: URLSearchParams[] = []
    const investment = (account_id: number, name: string) => ({
      account_id, name, account_type: 'investment', owner_user_id: 1, visibility: 'full_read', selected: true,
      value: '100', complete: true, records_from: '2025-04-01', starts_with_balance: true, start: '100', end: '100',
    })
    installBookHandlers({ active: 'personal' })
    server.use(http.get(`${API}/dashboard/portfolio`, ({ request }) => {
      const query = new URL(request.url).searchParams
      portfolioQueries.push(query)
      const household = query.get('scope') === 'household'
      return item({ ...emptyPortfolio, accounts: [household ? investment(9, 'Shared Broker') : investment(7, 'Personal Broker')] })
    }))
    renderAt('/investments')

    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    fireEvent.change(await screen.findByLabelText('Investment account'), { target: { value: '7' } })
    await waitFor(() => expect(search()).toContain('account=7'))
    await waitFor(() => expect(portfolioQueries.some((query) => query.get('account_id') === '7')).toBe(true))

    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/investments'))
    expect(search()).not.toContain('account=')
    await waitFor(() => expect(portfolioQueries.some((query) => query.get('scope') === 'household')).toBe(true))
    const householdBefore = portfolioQueries.filter((query) => query.get('scope') === 'household').length
    expect(portfolioQueries.filter((query) => query.get('scope') === 'household').every((query) => !query.has('account_id'))).toBe(true)

    // Leave and come back from the menu: the old account filter must not return.
    fireEvent.click(navLink('Insights'))
    await waitFor(() => expect(path()).toBe('/h/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights', level: 1 })).toBeInTheDocument()
    fireEvent.click(navLink('Investments'))
    await waitFor(() => expect(path()).toBe('/h/investments'))
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    expect(search()).not.toContain('account=')
    await waitFor(() => expect(portfolioQueries.filter((query) => query.get('scope') === 'household').length).toBeGreaterThan(householdBefore))
    expect(portfolioQueries.filter((query) => query.get('scope') === 'household').every((query) => !query.has('account_id'))).toBe(true)

    const beforePersonal = portfolioQueries.length
    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/investments'))
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    fireEvent.click(navLink('Insights'))
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights', level: 1 })).toBeInTheDocument()
    fireEvent.click(navLink('Investments'))
    await waitFor(() => expect(path()).toBe('/investments'))
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    expect(search()).not.toContain('account=')
    await waitFor(() => expect(portfolioQueries.slice(beforePersonal).some((query) => query.get('scope') !== 'household')).toBe(true))
    expect(portfolioQueries.slice(beforePersonal).filter((query) => query.get('scope') !== 'household').every((query) => !query.has('account_id'))).toBe(true)
  })

  it('BookSwitchFilters: a remembered Reports account filter clears when switching on another page', async () => {
    installBookHandlers({ active: 'personal' })
    // The account is visible in both books, so only the switch clearing it
    // keeps Household from carrying the old personal filter.
    server.use(http.get(`${API}/reports/options`, () => item(fx.reportOptions)))
    renderAt('/reports?tab=spending&account_id=1&category_id=1')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    await waitFor(() => expect(search()).toContain('account_id=1'))

    fireEvent.click(navLink('Insights'))
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights', level: 1 })).toBeInTheDocument()
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/insights'))
    fireEvent.click(navLink('Reports'))
    await waitFor(() => expect(path()).toBe('/h/reports'))
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(search()).not.toContain('account_id=')
    expect(search()).toContain('category_id=1')

    fireEvent.click(navLink('Insights'))
    await waitFor(() => expect(path()).toBe('/h/insights'))
    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/insights'))
    fireEvent.click(navLink('Reports'))
    await waitFor(() => expect(path()).toBe('/reports'))
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(search()).not.toContain('account_id=')
    expect(search()).toContain('category_id=1')
  })

  it('ReconnectOnPersonalPages: Accounts and Transactions still show the bank notice while Household is chosen', async () => {
    const stopped = {
      id: 1, user_id: 1, plaid_item_id: 'item-1', institution_name: 'Chase', status: 'active',
      last_sync_status: 'reauth_required', last_synced_at: '2026-12-20T09:00:00Z', last_sync_error: null,
      unresolved_sync_errors: 0, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    }
    installBookHandlers({ active: 'household' })
    server.use(http.get(`${API}/plaid/items`, () => item([stopped])))
    const accounts = renderAt('/accounts')
    expect(await screen.findByRole('heading', { name: 'Accounts', level: 1 })).toBeInTheDocument()
    expect(await screen.findByRole('link', { name: 'Reconnect' })).toBeVisible()
    expectPersonalNav('/accounts', 'Accounts')
    accounts.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'household' })
    server.use(http.get(`${API}/plaid/items`, () => item([stopped])))
    renderAt('/transactions')
    expect(await screen.findByRole('heading', { name: 'Transactions', level: 1 })).toBeInTheDocument()
    expect(await screen.findByRole('link', { name: 'Reconnect' })).toBeVisible()
  })

  it('HouseholdPagesSwitch: Accounts and Transactions switch books in their own header and keep search and time', async () => {
    installBookHandlers({ active: 'personal' })
    const accounts = renderAt('/accounts')
    expect(await screen.findByRole('heading', { name: 'Accounts', level: 1 })).toBeInTheDocument()
    expect(scopeSwitch()).toBeVisible()
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/accounts'))
    expect(await screen.findByRole('heading', { name: 'Accounts', level: 1 })).toBeInTheDocument()
    expect(scopeSwitch()).toBeVisible()
    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/accounts'))
    accounts.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'personal' })
    renderAt('/transactions?search=tea&period=1y')
    expect(await screen.findByRole('heading', { name: 'Transactions', level: 1 })).toBeInTheDocument()
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/transactions'))
    expect(await screen.findByRole('heading', { name: 'Transactions', level: 1 })).toBeInTheDocument()
    expect(scopeSwitch()).toBeVisible()
    expect(search()).toContain('period=1y')
    expect(search()).toContain('search=tea')
    expect(requests).toContain(`GET ${API}/transactions?scope=household`)
    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/transactions'))
    expect(await screen.findByRole('heading', { name: 'Transactions', level: 1 })).toBeInTheDocument()
    expect(search()).toContain('period=1y')
    expect(search()).toContain('search=tea')
  })

  it('ScopeAccountFilters: first open on a device with no stored book keeps the personal account filter when the saved preference is Household', async () => {
    const queries: URLSearchParams[] = []
    const investment = (account_id: number, name: string) => ({
      account_id, name, account_type: 'investment', owner_user_id: 1, visibility: 'full_read', selected: true,
      value: '100', complete: true, records_from: '2025-04-01', starts_with_balance: true, start: '100', end: '100',
    })
    installBookHandlers({ active: 'household' })
    server.use(http.get(`${API}/dashboard/portfolio`, ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return item({ ...emptyPortfolio, accounts: [investment(7, 'Personal Broker')] })
    }))
    leftAt('investments', 'account=7&by=account')
    renderAt('/investments')
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    expect(search()).toContain('account=7')
    expect(screen.getByLabelText('Investment account')).toHaveValue('7')
    await waitFor(() => expect(queries.some((q) => q.get('account_id') === '7')).toBe(true))
    expect(queries.some((q) => q.get('scope') === 'household')).toBe(false)
  })

  it('ScopeAccountFilters: remembered account filters stay when the book does not change', async () => {
    const queries: URLSearchParams[] = []
    const investment = (account_id: number, name: string) => ({
      account_id, name, account_type: 'investment', owner_user_id: 1, visibility: 'full_read', selected: true,
      value: '100', complete: true, records_from: '2025-04-01', starts_with_balance: true, start: '100', end: '100',
    })
    installBookHandlers({ active: 'personal' })
    server.use(http.get(`${API}/dashboard/portfolio`, ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return item({ ...emptyPortfolio, accounts: [investment(7, 'Personal Broker')] })
    }))
    leftAt('investments', 'account=7&by=account')
    renderAt('/investments')
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    await waitFor(() => expect(queries.some((q) => q.get('account_id') === '7')).toBe(true))
    expect(screen.getByLabelText('Investment account')).toHaveValue('7')
    expect(search()).toContain('account=7')
  })

  it('ScopeAccountFilters: opening a household link clears remembered account filters on all pages once', async () => {
    installBookHandlers({ active: 'personal' })
    const queries: URLSearchParams[] = []
    server.use(http.get(`${API}/dashboard/portfolio`, ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return item(emptyPortfolio)
    }))
    leftAt('investments', 'account=7&by=account&metric=return')
    leftAt('reports', 'account_id=1&tab=spending&category_id=2')
    leftAt('transactions', 'account_id=3&search=tea&tag=trip&category_id=4')
    renderAt('/h/reports')
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expect(search()).not.toContain('account_id=')

    fireEvent.click(navLink('Investments'))
    await waitFor(() => expect(path()).toBe('/h/investments'))
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    expect(search()).not.toContain('account=')
    expect(search()).toContain('by=account')
    expect(search()).toContain('metric=return')
    await waitFor(() => expect(queries.some((q) => q.get('scope') === 'household')).toBe(true))
    expect(queries.filter((q) => q.get('scope') === 'household').every((q) => !q.has('account_id'))).toBe(true)

    fireEvent.click(navLink('Transactions'))
    await waitFor(() => expect(path()).toBe('/h/transactions'))
    expect(await screen.findByRole('heading', { name: 'Transactions', level: 1 })).toBeInTheDocument()
    expect(search()).not.toContain('account_id=')
    expect(search()).toContain('search=tea')
    expect(search()).toContain('tag=trip')
    expect(search()).toContain('category_id=4')
  })

  it('ScopeAccountFilters: a link with its own account still works for that visit', async () => {
    const queries: URLSearchParams[] = []
    server.use(http.get(`${API}/dashboard/portfolio`, ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return item({
        ...emptyPortfolio,
        accounts: [{
          account_id: 7, name: 'Personal Broker', account_type: 'investment', owner_user_id: 1, visibility: 'full_read', selected: true,
          value: '100', complete: true, records_from: '2025-04-01', starts_with_balance: true, start: '100', end: '100',
        }],
      })
    }))
    installBookHandlers({ active: 'personal' })
    renderAt('/investments?account=7')
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    await waitFor(() => expect(queries.some((q) => q.get('account_id') === '7')).toBe(true))
    expect(search()).toContain('account=7')
    fireEvent.click(navLink('Insights'))
    await waitFor(() => expect(path()).toBe('/insights'))
    fireEvent.click(navLink('Investments'))
    await waitFor(() => expect(path()).toBe('/investments'))
    expect(search()).toContain('account=7')
  })

  it('ScopeAccountFilters: a link into the other book that names an account still applies that account for the visit', async () => {
    const queries: URLSearchParams[] = []
    server.use(http.get(`${API}/dashboard/portfolio`, ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return item({
        ...emptyPortfolio,
        accounts: [{
          account_id: 9, name: 'Shared Broker', account_type: 'investment', owner_user_id: 2, visibility: 'full_read', selected: true,
          value: '100', complete: true, records_from: '2025-04-01', starts_with_balance: true, start: '100', end: '100',
        }],
      })
    }))
    installBookHandlers({ active: 'personal' })
    leftAt('investments', 'account=7&by=account')
    renderAt('/h/investments?account=9&by=account')
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    expect(search()).toContain('account=9')
    await waitFor(() => expect(queries.some((q) => q.get('scope') === 'household' && q.get('account_id') === '9')).toBe(true))
    expect(queries.some((q) => q.get('account_id') === '7')).toBe(false)
  })

  it('ScopeAccountFilters: history back into the personal book drops the household account filter', async () => {
    const queries: URLSearchParams[] = []
    server.use(http.get(`${API}/dashboard/portfolio`, ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return item(emptyPortfolio)
    }))
    installBookHandlers({ active: 'household' })
    useScopeStore.setState({
      active: 'household', preferred: 'household', available: ['personal', 'household'], householdId: 10,
      hydrated: true, earlier: true, loading: false, error: null,
    })
    leftAt('investments', 'account=9&by=account')
    render(
      <MemoryRouter initialEntries={['/investments', '/h/investments']} initialIndex={1}>
        <App />
        <Probe />
      </MemoryRouter>,
    )
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'History back' }))
    await waitFor(() => expect(path()).toBe('/investments'))
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    expect(search()).not.toContain('account=')
    expect(search()).toContain('by=account')
    await waitFor(() => expect(queries.some((q) => q.get('scope') !== 'household')).toBe(true))
    expect(queries.filter((q) => q.get('scope') !== 'household').every((q) => !q.has('account_id'))).toBe(true)
  })

  it('ScopeAccountFilters: being removed from a household lands on personal without the remembered account filter', async () => {
    const queries: URLSearchParams[] = []
    server.use(http.get(`${API}/dashboard/portfolio`, ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return item(emptyPortfolio)
    }))
    installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    useScopeStore.setState({
      active: 'household', preferred: 'household', available: ['personal', 'household'], householdId: 10,
      hydrated: true, earlier: true, loading: false, error: null,
    })
    leftAt('investments', 'account=9&by=account')
    renderAt('/h/investments')
    await waitFor(() => expect(path()).toBe('/investments'))
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    expect(search()).not.toContain('account=')
    expect(search()).toContain('by=account')
    await waitFor(() => expect(queries.some((q) => q.get('scope') !== 'household')).toBe(true))
    expect(queries.filter((q) => q.get('scope') !== 'household').every((q) => !q.has('account_id'))).toBe(true)
    expect(requested('GET', '/dashboard/portfolio?scope=household')).toBe(false)
  })

  it('RemovedFromHousehold: next open lands on the same page personal and the switch is gone', async () => {
    server.use(http.get(`${API}/dashboard/portfolio`, () => item(emptyPortfolio)))
    installBookHandlers({ active: 'personal', available: ['personal'], householdId: null })
    // The app was last used in the household, and the server no longer lists it.
    useScopeStore.setState({
      active: 'household',
      preferred: 'household',
      available: ['personal', 'household'],
      householdId: 10,
      hydrated: true,
      earlier: true,
      loading: false,
      error: null,
    })
    renderAt('/h/investments')
    await waitFor(() => expect(path()).toBe('/investments'))
    expect(await screen.findByRole('heading', { name: 'Investments', level: 1 })).toBeInTheDocument()
    expect(screen.queryByRole('group', { name: 'Book' })).toBeNull()
    expectPersonalNav('/investments', 'Investments')
    expect(requested('GET', '/dashboard/portfolio?scope=household')).toBe(false)
    expect(requested('GET', '/dashboard/portfolio')).toBe(true)
    expect(useScopeStore.getState().active).toBe('personal')
  })

  it('RapidSwitch: rapid clicks settle on the last choice and late answers cannot override it', async () => {
    installBookHandlers({ active: 'personal' })
    let releasePatch!: () => void
    const patchGate = new Promise<void>((resolve) => { releasePatch = resolve })
    let releaseHousehold!: () => void
    const householdGate = new Promise<void>((resolve) => { releaseHousehold = resolve })
    let patches = 0
    server.use(
      http.patch(`${API}/me/scope`, async ({ request }) => {
        patches += 1
        const body = (await request.json()) as { scope: Scope }
        if (patches === 1) {
          await patchGate
          return item({ active: 'household', available: ['personal', 'household'], household_id: 10 })
        }
        return item({ active: body.scope, available: ['personal', 'household'], household_id: 10 })
      }),
      http.get(`${API}/budgets`, async ({ request }) => {
        if (inBook(request) === 'household') {
          await householdGate
          return list([householdBudget])
        }
        return list([personalBudget])
      }),
    )
    renderAt('/budgets')
    expect(await screen.findByRole('heading', { name: 'Budgets', level: 1 })).toBeInTheDocument()
    expect(await screen.findAllByText('$500.00')).not.toHaveLength(0)
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets', level: 1 })).toBeInTheDocument()

    releasePatch()
    releaseHousehold()
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(useScopeStore.getState().active).toBe('personal')
    expect(path()).toBe('/budgets')
    expect(screen.getByRole('heading', { name: 'Budgets', level: 1 })).toBeInTheDocument()
    expect(screen.getAllByText('$500.00').length).toBeGreaterThan(0)
    expect(screen.queryByText('$900.00')).toBeNull()
    expect(countRequested('PATCH', '/me/scope')).toBe(2)
  })

  it('SwitchFailure: a failed read keeps the header and switch and offers a retry', async () => {
    installBookHandlers({ active: 'personal' })
    let broken = true
    server.use(http.get(`${API}/budgets`, ({ request }) => {
      if (inBook(request) === 'household' && broken) {
        return HttpResponse.json({ error: 'boom' }, { status: 500 })
      }
      return list([{ personal: personalBudget, household: householdBudget }[inBook(request)]])
    }))
    renderAt('/budgets')
    expect(await screen.findByRole('heading', { name: 'Budgets', level: 1 })).toBeInTheDocument()
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(scopeSwitch()).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^Budget month:/ })).toBeInTheDocument()
    expect(await screen.findByText(/Couldn’t load your budgets/)).toBeInTheDocument()
    broken = false
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findAllByText('$900.00')).not.toHaveLength(0)
    expect(scopeSwitch()).toBeInTheDocument()
    expect(path()).toBe('/h/budgets')
  })

  it('SwitchAndBack: a view-only member can switch and still sees no write buttons in the household', async () => {
    installBookHandlers({ active: 'personal' })
    server.use(http.get(`${API}/household`, () => item({ ...fx.householdDetail, role: 'member' })))
    renderAt('/h/goals')
    expect(await screen.findByRole('heading', { name: 'Shared goals' })).toBeInTheDocument()
    expect(await screen.findByText('Kitchen renovation')).toBeInTheDocument()
    await waitFor(() => expect(useHouseholdStore.getState().detail?.role).toBe('member'))
    expect(scopeSwitch()).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /New shared goal|Create the first shared goal|Contribute to/ })).toBeNull()

    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/savings-goals'))
    expect(await screen.findByRole('heading', { name: 'Goals', level: 1 })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'New goal' })).toBeInTheDocument()

    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/goals'))
    await screen.findByRole('heading', { name: 'Shared goals' })
    fireEvent.click(navLink('Budgets'))
    await waitFor(() => expect(path()).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    await waitFor(() => expect(useHouseholdStore.getState().detail?.role).toBe('member'))
    expect(screen.queryByRole('button', { name: /New shared budget|Create the first shared budget/ })).toBeNull()
    fireEvent.click(await screen.findByRole('button', { name: 'Open Groceries budget' }))
    expect(await screen.findByRole('dialog', { name: 'Groceries budget' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Edit Groceries budget|Delete Groceries budget/ })).toBeNull()
  })

  it('OverlayClosure: switching closes a goal drawer, an unsaved goal form and a contribution modal', async () => {
    installBookHandlers({ active: 'personal' })
    renderAt('/savings-goals')
    const clickBook = (label: 'Personal' | 'Household') => {
      const group = document.querySelector('[role="group"][aria-label="Book"]')!
      fireEvent.click(within(group as HTMLElement).getByText(label))
    }
    expect(await screen.findByRole('heading', { name: 'Goals', level: 1 })).toBeInTheDocument()

    fireEvent.click(await screen.findByRole('button', { name: 'Open Emergency fund goal' }))
    expect(await screen.findByRole('dialog', { name: 'Emergency fund goal' })).toBeInTheDocument()
    clickBook('Household')
    await waitFor(() => expect(path()).toBe('/h/goals'))
    expect(await screen.findByRole('heading', { name: 'Shared goals' })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
    clickBook('Personal')
    await waitFor(() => expect(path()).toBe('/savings-goals'))
    expect(await screen.findByRole('heading', { name: 'Goals', level: 1 })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()

    fireEvent.click(await screen.findByRole('button', { name: 'New goal' }))
    expect(await screen.findByRole('dialog', { name: 'New goal' })).toBeInTheDocument()
    clickBook('Household')
    await waitFor(() => expect(path()).toBe('/h/goals'))
    expect(await screen.findByRole('heading', { name: 'Shared goals' })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
    clickBook('Personal')
    await waitFor(() => expect(path()).toBe('/savings-goals'))
    expect(await screen.findByRole('heading', { name: 'Goals', level: 1 })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()

    fireEvent.click(await screen.findByRole('button', { name: 'Contribute to Emergency fund' }))
    expect(await screen.findByRole('dialog', { name: 'Contribute to Emergency fund' })).toBeInTheDocument()
    clickBook('Household')
    await waitFor(() => expect(path()).toBe('/h/goals'))
    expect(await screen.findByRole('heading', { name: 'Shared goals' })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(requests.filter((request) => request.startsWith('POST '))).toEqual([])
  })
})

function requestedAnyHouseholdData(): boolean {
  return requests.some((r) => {
    const [method, pathPart = ''] = r.split(' ')
    return (method === 'GET' && /\/household(\/|$)/.test(pathPart)) || pathPart.startsWith(`${API}/h/`)
  })
}
