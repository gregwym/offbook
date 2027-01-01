// Offbook opens with what this device kept of the last visit, for the same user
// only. Each visit loads the app anew, as a reload does.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { deviceRows } from './test/deviceMemory'
import * as fx from './test/fixtures'
import { server } from './test/server'

vi.mock('./lib/deviceDatabase', () => import('./test/deviceMemory'))

const API = '/api/v1'
const json = (data: unknown) => HttpResponse.json({ data })
const list = (data: unknown[]) => HttpResponse.json({ data, total: data.length })
const shared = (id: number, name: string) => ({ ...fx.accountBalances[0], account_id: id, name, owner_user_id: 2, visibility: 'full_read' })

let spent: string
let accounts: ReturnType<typeof shared>[]

beforeEach(() => {
  vi.stubGlobal('scrollTo', vi.fn())
  deviceRows.clear()
  spent = '121'
  accounts = [shared(7, 'Joint Checking'), shared(8, 'Holiday Savings')]
  server.use(
    http.get(`${API}/me/scope`, () => json({ active: 'personal', available: ['personal', 'household'], household_id: 10 })),
    http.get(`${API}/dashboard/accounts`, () => list(accounts)),
    http.get(`${API}/dashboard/spend-by-category`, () => json([{ category_id: 1, name: 'Groceries', amount: spent, complete: true }])),
  )
})
afterEach(() => { vi.unstubAllGlobals() })

// visit opens the app at an address the way a new page load does.
async function visit(address: string) {
  cleanup()
  vi.resetModules()
  const { default: App } = await import('./App')
  await Promise.all([import('./pages/InsightsPage'), import('./pages/AccountsPage'), import('./pages/TransactionsPage')])
  render(<MemoryRouter initialEntries={[address]}><App /></MemoryRouter>)
}
// leave ends a visit: the page goes to the background and is closed.
async function leave() {
  await waitFor(() => expect(document.querySelector('[data-filling]')).toBeNull())
  window.dispatchEvent(new Event('pagehide'))
  await new Promise((resolve) => { setTimeout(resolve) })
}
const offline = () => server.use(http.all(`${API}/*`, () => HttpResponse.error()))
const tab = async (name: string) => {
  fireEvent.click(within(document.querySelector('aside')!).getByRole('link', { name }))
  await screen.findByRole('heading', { name, level: 1 })
}
const spending = () => screen.findByRole('region', { name: 'Spending' })
const figure = async (amount: string) => expect(await within(await spending()).findAllByText(amount)).not.toHaveLength(0)
// held holds the answers of a path back until it is opened.
const held = (path: string) => {
  let open!: () => void
  const wait = new Promise<void>((resolve) => { open = resolve })
  server.use(http.get(`${API}${path}`, async () => { await wait }))
  return open
}

describe('opening Offbook again', () => {
  it('shows the last figures with their time, and replaces them in place', async () => {
    await visit('/insights')
    await figure('$121.00')
    await leave()
    spent = '45'
    const open = held('/dashboard/*')
    await visit('/insights')
    await figure('$121.00')
    expect(screen.getByText(/^Updating… Last updated at /)).toBeVisible()
    open()
    await figure('$45.00')
    expect(screen.queryByText('$121.00')).toBeNull()
    await waitFor(() => expect(screen.queryByText(/Last updated/)).toBeNull())
  })

  it('shows them without a connection, page after page, and says from when they are', async () => {
    await visit('/insights')
    await figure('$121.00')
    await leave()
    await tab('Accounts')
    await screen.findByText(fx.accounts[0].name)
    await leave()
    await tab('Transactions')
    await screen.findAllByText(fx.transactions[0].merchant_name!)
    await leave()
    offline()
    await visit('/insights')
    await figure('$121.00')
    expect(await screen.findByText(/It shows what was here/)).toHaveTextContent(/ at \d+:\d+ [AP]M/)
    await tab('Accounts')
    expect(await screen.findByText(fx.accounts[0].name)).toBeVisible()
    expect(await screen.findByText(/It shows what was here/)).toBeVisible()
    await tab('Transactions')
    expect(await screen.findAllByText(fx.transactions[0].merchant_name!)).not.toHaveLength(0)
    expect(await screen.findByText(/It shows what was here/)).toBeVisible()
  })

  it('shows the lists without a connection also after a change made elsewhere', async () => {
    await visit('/accounts')
    await screen.findByText(fx.accounts[0].name)
    await tab('Transactions')
    await screen.findAllByText(fx.transactions[0].merchant_name!)
    await tab('Insights')
    await figure('$121.00')
    const { updateTransaction } = await import('./api/transactions')
    server.use(http.patch(`${API}/transactions/:id`, () => json(fx.transactions[0])))
    await updateTransaction(fx.transactions[0].id, { notes: 'tea' })
    await leave()
    offline()
    await visit('/accounts')
    expect(await screen.findByText(fx.accounts[0].name)).toBeVisible()
    expect(await screen.findByText(/It shows what was here/)).toBeVisible()
    await tab('Transactions')
    expect(await screen.findAllByText(fx.transactions[0].merchant_name!)).not.toHaveLength(0)
    expect(await screen.findByText(/It shows what was here/)).toBeVisible()
  })

  it('shows the lists also when the connection goes after a change in this visit', async () => {
    await visit('/transactions')
    await screen.findAllByText(fx.transactions[0].merchant_name!)
    await tab('Insights')
    await figure('$121.00')
    const { updateTransaction } = await import('./api/transactions')
    server.use(http.patch(`${API}/transactions/:id`, () => json(fx.transactions[0])))
    await updateTransaction(fx.transactions[0].id, { notes: 'tea' })
    offline()
    await tab('Transactions')
    expect(await screen.findByText(/It shows what was here/)).toBeVisible()
    expect(screen.queryAllByText(fx.transactions[0].merchant_name!)).not.toHaveLength(0)
  })

  it('opens the household for a reader who joined it since', async () => {
    const books = (available: string[], id: number | null) =>
      server.use(http.get(`${API}/me/scope`, () => json({ active: 'personal', available, household_id: id })))
    books(['personal'], null)
    await visit('/insights')
    await figure('$121.00')
    await leave()
    books(['personal', 'household'], 10)
    await visit('/h/insights')
    expect(await screen.findByText('Holiday Savings')).toBeVisible()
  })

  it('keeps nothing after a sign-out, also when the server does not answer it', async () => {
    await visit('/insights')
    await figure('$121.00')
    await leave()
    expect(deviceRows.size).toBeGreaterThan(1)
    offline()
    fireEvent.click(within(document.querySelector('aside')!).getByRole('button', { name: 'Account menu' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Sign out' }))
    await screen.findByRole('button', { name: 'Sign in' })
    await leave()
    expect(deviceRows.size).toBe(0)
    await visit('/insights')
    expect(await screen.findByRole('heading', { name: 'Can’t reach Offbook' })).toBeVisible()
  })

  it('ends a session it left without a connection before it opens again', async () => {
    let session = true
    const answers = () => server.use(
      http.get(`${API}/setup/status`, () => json({ bootstrapped: true, signup_mode: 'closed' })),
      http.get(`${API}/me`, () => (session ? json({ id: 1, email: 'first@example.com', is_admin: false }) : HttpResponse.json({ error: 'unauthorized' }, { status: 401 }))),
      http.post(`${API}/auth/signout`, () => { session = false; return new HttpResponse(null, { status: 204 }) }),
    )
    answers()
    await visit('/insights')
    await figure('$121.00')
    offline()
    fireEvent.click(within(document.querySelector('aside')!).getByRole('button', { name: 'Account menu' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Sign out' }))
    await screen.findByRole('button', { name: 'Sign in' })
    expect(session).toBe(true)
    answers()
    await visit('/insights')
    expect(await screen.findByRole('button', { name: 'Sign in' })).toBeVisible()
    expect(session).toBe(false)
    expect(screen.queryByText('$121.00')).toBeNull()
    expect(window.localStorage.getItem('offbook.signingOut')).toBeNull()
  })

  it('shows nothing once the session has ended', async () => {
    await visit('/insights')
    await figure('$121.00')
    await leave()
    server.use(http.get(`${API}/me`, () => HttpResponse.json({ error: 'unauthorized' }, { status: 401 })))
    await visit('/insights')
    expect(await screen.findByRole('button', { name: 'Sign in' })).toBeVisible()
    expect(screen.queryByText('$121.00')).toBeNull()
    await waitFor(() => expect(deviceRows.size).toBe(0))
  })

  it('shows another user nothing of the last one', async () => {
    await visit('/insights')
    await figure('$121.00')
    await leave()
    server.use(http.get(`${API}/me`, () => json({ id: 99, email: 'second@example.com', is_admin: false })))
    spent = '33'
    const open = held('/dashboard/*')
    await visit('/insights')
    await screen.findAllByRole('navigation', { name: 'Main' })
    expect(screen.queryByText('$121.00')).toBeNull()
    expect([...deviceRows.keys()].filter((name) => name.includes('/insights/'))).toEqual([])
    open()
    await figure('$33.00')
    expect(screen.queryByText('$121.00')).toBeNull()
  })

  it('shows the household only what is still shared with the reader', async () => {
    await visit('/h/insights')
    expect(await screen.findByText('Holiday Savings')).toBeVisible()
    await leave()
    // Sharing ended while Offbook was closed.
    accounts = [accounts[0]]
    spent = '45'
    let shown = false
    const watcher = new MutationObserver(() => { shown ||= /Holiday Savings|\$121\.00/.test(document.body.textContent ?? '') })
    await visit('/h/insights')
    watcher.observe(document.body, { childList: true, subtree: true, characterData: true })
    await figure('$45.00')
    watcher.disconnect()
    expect(shown).toBe(false)
    await leave()
    expect(JSON.stringify([...deviceRows])).not.toContain('Holiday Savings')
    // The same accounts as last time: what was there shows at once.
    const open = held('/dashboard/spend-by-category')
    await visit('/h/insights')
    await figure('$45.00')
    open()
  })

  it('shows the household as it was while nobody can say what is shared now', async () => {
    await visit('/h/insights')
    expect(await screen.findByText('Holiday Savings')).toBeVisible()
    await leave()
    offline()
    await visit('/h/insights')
    expect(await screen.findByText('Holiday Savings')).toBeVisible()
    expect(await screen.findByText(/It shows what was here/)).toBeVisible()
  })
})
