import { beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import App from './App'
import { server } from './test/server'
import * as fx from './test/fixtures'
import { resetStores } from './test/testUtils'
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
  expect(within(nav).getByRole('link', { name: /Accounts/ })).toHaveAttribute('href', '/accounts')
  expect(within(nav).getByRole('link', { name: /Transactions/ })).toHaveAttribute('href', '/transactions')
  expect(within(nav).queryByRole('link', { name: /Members/ })).toBeNull()
  expect(navLink(activeLabel)).toHaveAttribute('href', activeHref)
  expect(navLink(activeLabel)).toHaveAttribute('aria-current', 'page')
}

function expectHouseholdNav(activeHref: string, activeLabel: string) {
  const nav = sidebarNav()
  expect(within(nav).getByRole('link', { name: /Members/ })).toHaveAttribute('href', '/h/members')
  expect(within(nav).queryByRole('link', { name: /Accounts/ })).toBeNull()
  expect(within(nav).queryByRole('link', { name: /Transactions/ })).toBeNull()
  expect(navLink(activeLabel)).toHaveAttribute('href', activeHref)
  expect(navLink(activeLabel)).toHaveAttribute('aria-current', 'page')
}

function openBooks() {
  const aside = document.querySelector('aside')
  if (!aside) throw new Error('sidebar not found')
  fireEvent.click(within(aside).getByRole('button', { name: /^Switch book/ }))
  return screen.getByRole('menu', { name: 'Books' })
}

function clickScope(label: 'Personal' | 'Household') {
  fireEvent.click(within(openBooks()).getByRole('menuitemradio', { name: label }))
}

function openCreateModal(): HTMLElement {
  fireEvent.click(within(openBooks()).getByRole('menuitem', { name: /Create a household/i }))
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
    import('./pages/AccountsPage'), import('./pages/BudgetsPage'), import('./pages/HouseholdMembersPage'), import('./pages/HouseholdSettingsPage'),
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

  it('Reports entries: desktop after Investments or Goals, phone under More with the four quick links kept', async () => {
    installBookHandlers({ active: 'personal' })
    const personal = renderAt('/reports')
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expect(path()).toBe('/reports')
    const personalLabels = within(sidebarNav()).getAllByRole('link').map((link) => link.getAttribute('title'))
    expect(personalLabels).toEqual(['Insights', 'Accounts', 'Transactions', 'Investments', 'Reports', 'Budgets', 'Goals', 'Settings'])
    expect(navLink('Reports')).toHaveAttribute('href', '/reports')
    expect(navLink('Reports')).toHaveAttribute('aria-current', 'page')
    expect(requested('GET', '/reports/options')).toBe(true)
    expect(requested('GET', '/reports/summary')).toBe(true)
    const personalDock = document.querySelector('nav.fixed[aria-label="Main"]') as HTMLElement
    expect(within(personalDock).getAllByRole('link').map((link) => link.textContent?.trim())).toEqual(['Insights', 'Accounts', 'Transactions', 'Investments'])
    expect(screen.getByRole('button', { name: 'More' })).toHaveClass('text-accent')
    fireEvent.click(screen.getByRole('button', { name: 'More' }))
    expect(within(screen.getByRole('menu', { name: 'More pages' })).getByRole('menuitem', { name: /Reports/ })).toBeInTheDocument()
    personal.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'personal' })
    const household = renderAt('/h/reports')
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expect(path()).toBe('/h/reports')
    const householdLabels = within(sidebarNav()).getAllByRole('link').map((link) => link.getAttribute('title'))
    expect(householdLabels).toEqual(['Insights', 'Investments', 'Budgets', 'Goals', 'Reports', 'Members', 'Settings'])
    expect(navLink('Reports')).toHaveAttribute('href', '/h/reports')
    expect(navLink('Reports')).toHaveAttribute('aria-current', 'page')
    expect(requested('GET', '/reports/options?scope=household')).toBe(true)
    expect(requested('GET', '/reports/summary?scope=household')).toBe(true)
    expect(requested('GET', '/reports/options')).toBe(false)
    const householdDock = document.querySelector('nav.fixed[aria-label="Main"]') as HTMLElement
    expect(within(householdDock).getAllByRole('link').map((link) => link.textContent?.trim())).toEqual(['Insights', 'Investments', 'Budgets', 'Goals'])
    expect(screen.getByRole('button', { name: 'More' })).toHaveClass('text-accent')
    fireEvent.click(screen.getByRole('button', { name: 'More' }))
    expect(within(screen.getByRole('menu', { name: 'More pages' })).getByRole('menuitem', { name: /Reports/ })).toBeInTheDocument()
    household.unmount()
  })

  it('Reports entries: navigation keeps the last filters and a book switch pairs the Reports page', async () => {
    installBookHandlers({ active: 'personal' })
    const first = renderAt('/reports?period=1y&tab=spending&category_id=1')
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    fireEvent.click(navLink('Insights'))
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    fireEvent.click(navLink('Reports'))
    await waitFor(() => expect(path()).toBe('/reports'))
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByText('Category · Groceries')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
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
    expect(search()).not.toContain('category_id=1')
    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/reports'))
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expectPersonalNav('/reports', 'Reports')
    second.unmount()
  })

  it('Reports entries: Insights Cash flow and Spending details open Reports with the same book, dates, grouping and view', async () => {
    installBookHandlers({ active: 'personal' })
    const first = renderAt('/insights?period=1y&detail=spending&spending=merchants')
    const detail = await screen.findByRole('dialog', { name: 'Spending' })
    expect(within(detail).getByRole('link', { name: 'Reports' })).toHaveAttribute(
      'href', '/reports?period=1y&tab=spending&group_by=merchant&spending_chart=rank',
    )
    fireEvent.click(within(detail).getByRole('link', { name: 'Reports' }))
    await waitFor(() => expect(path()).toBe('/reports'))
    expect(await screen.findByRole('heading', { name: 'Reports', level: 1 })).toBeInTheDocument()
    expect(await screen.findByRole('region', { name: 'Spending report' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Spending' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('button', { name: 'Report period: 1Y' })).toBeVisible()
    expect(screen.getByLabelText('Group by')).toHaveValue('merchant')
    expect(within(screen.getByRole('group', { name: 'Spending chart' })).getByRole('button', { name: 'Rank' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('button', { name: 'History back' }))
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(await screen.findByRole('dialog', { name: 'Spending' })).toBeInTheDocument()
    first.unmount()

    requests = []
    resetForRouteTest()
    installBookHandlers({ active: 'personal' })
    const second = renderAt('/h/insights?period=6m&detail=cash-flow')
    const householdDetail = await screen.findByRole('dialog', { name: 'Cash flow' })
    expect(within(householdDetail).getByRole('link', { name: 'Reports' })).toHaveAttribute(
      'href', '/h/reports?period=6m&tab=cash-flow&group_by=category&book=household',
    )
    fireEvent.click(within(householdDetail).getByRole('link', { name: 'Reports' }))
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

  it('PersonalDeepLinks: redirects both dashboard paths and shows both settings paths in their own books', async () => {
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
    expectPersonalNav('/settings', 'Settings')
    expect(path()).toBe('/settings')
    expect(requested('GET', '/household')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
    third.unmount()

    requests = []
    resetForRouteTest()
    renderAt('/h/settings')
    expect(await screen.findByRole('heading', { name: 'Household settings' })).toBeInTheDocument()
    expectHouseholdNav('/h/settings', 'Settings')
    expect(path()).toBe('/h/settings')
    expect(requested('GET', '/household')).toBe(true)
    expect(requested('GET', '/me/settings')).toBe(false)
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
  })

  it('SwitchAndBack: explicit switches move URL and page together and history back/forward never PATCH the preference', async () => {
    installBookHandlers({ active: 'personal' })
    renderAt('/budgets')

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
    await waitFor(() => expect(path()).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expectHouseholdNav('/h/budgets', 'Budgets')
    expect(countRequested('PATCH', '/me/scope')).toBe(0)

    fireEvent.click(screen.getByRole('button', { name: 'History forward' }))
    await waitFor(() => expect(path()).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    expectPersonalNav('/budgets', 'Budgets')
    expect(countRequested('PATCH', '/me/scope')).toBe(0)
  })

  it('SwitchAndBack: pairs budgets, goals, insights and settings, and falls back to Insights when the target has no matching page', async () => {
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
    const settings = renderAt('/settings')
    expect(await screen.findByRole('heading', { name: 'Settings', level: 1 })).toBeInTheDocument()
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/settings'))
    expect(await screen.findByRole('heading', { name: 'Household settings' })).toBeInTheDocument()
    expectHouseholdNav('/h/settings', 'Settings')
    settings.unmount()

    requests = []
    resetForRouteTest()
    const accounts = renderAt('/accounts')
    expect(await screen.findByRole('heading', { name: 'Accounts', level: 1 })).toBeInTheDocument()
    clickScope('Household')
    await waitFor(() => expect(path()).toBe('/h/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    expectHouseholdNav('/h/insights', 'Insights')
    expect(await screen.findAllByText('$20,000')).not.toHaveLength(0)
    accounts.unmount()

    requests = []
    resetForRouteTest()
    renderAt('/h/members')
    expect(await screen.findByRole('heading', { name: 'Members', level: 1 })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: /Invite member/ })).toBeInTheDocument()
    clickScope('Personal')
    await waitFor(() => expect(path()).toBe('/insights'))
    expect(await screen.findByRole('heading', { name: 'Insights' })).toBeInTheDocument()
    expectPersonalNav('/insights', 'Insights')
    expect(await screen.findAllByText('$10,000.00')).not.toHaveLength(0)
  })

  it('SwitchAndBack: a failed switch stays on the original book and shows its error', async () => {
    installBookHandlers({ active: 'personal' })
    server.use(
      http.patch(`${API}/me/scope`, () =>
        HttpResponse.json({ error: 'invalid scope', code: 'BAD_REQUEST' }, { status: 400 }),
      ),
    )
    renderAt('/budgets')

    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    clickScope('Household')
    await waitFor(() => expect(useScopeStore.getState().error).toBeTruthy())
    expect(path()).toBe('/budgets')
    expect(screen.getByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    expectPersonalNav('/budgets', 'Budgets')
    expect(useScopeStore.getState().active).toBe('personal')
    expect(screen.queryByRole('heading', { name: 'Shared budgets' })).toBeNull()
    expect(requested('GET', '/budgets?scope=household')).toBe(false)
    expect(requested('GET', '/budgets')).toBe(true)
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

    renderAt('/budgets')
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
    const createDialog = openCreateModal()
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
    renderAt('/budgets')
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()

    const failedDialog = openCreateModal()
    fireEvent.change(within(failedDialog).getByRole('textbox'), { target: { value: 'Test House' } })
    fireEvent.click(within(failedDialog).getByRole('button', { name: 'Create household' }))

    expect(await within(failedDialog).findByRole('alert')).toHaveTextContent(/could not create household/i)
    expect(path()).toBe('/budgets')
    expect(screen.getByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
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
    expect(path()).toBe('/budgets')
    expect(screen.getByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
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
    renderAt('/budgets')
    expect(await screen.findByRole('heading', { name: 'Budgets' })).toBeInTheDocument()

    const dialog = openCreateModal()
    fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Test House' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create household' }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(/couldn't refresh your books/i)
    expect(within(dialog).getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: 'Create household' })).toBeNull()
    expect(within(dialog).getByRole('textbox')).toBeDisabled()
    expect(path()).toBe('/budgets')
    expect(screen.getByRole('heading', { name: 'Budgets' })).toBeInTheDocument()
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
})

function requestedAnyHouseholdData(): boolean {
  return requests.some((r) => {
    const [method, pathPart = ''] = r.split(' ')
    return (method === 'GET' && /\/household(\/|$)/.test(pathPart)) || pathPart.startsWith(`${API}/h/`)
  })
}
