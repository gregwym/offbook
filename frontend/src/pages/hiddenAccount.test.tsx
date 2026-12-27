// A hidden account is gone from the pages and one click brings it back
// (ADR 0059). The server leaves it out; the pages only offer both ways and say
// so where something still points at it.
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { beforeEach, expect, it } from 'vitest'
import { LinkedInstitutions } from '../components/LinkedInstitutions'
import { ReconnectBanner } from '../components/ReconnectBanner'
import { useAccountsStore } from '../store/accountsStore'
import { useAuthStore } from '../store/authStore'
import { useReconnectStore } from '../store/reconnectStore'
import { account1, goal1, rule1 } from '../test/fixtures'
import { server } from '../test/server'
import { chooseAccountAction, renderPage, resetStores } from '../test/testUtils'
import type { Account } from '../types/account'
import { AccountActivityPage } from './AccountActivityPage'
import { AccountsPage } from './AccountsPage'
import { RulesPage } from './RulesPage'
import { SavingsGoalsPage } from './SavingsGoalsPage'
import { TransactionsPage } from './TransactionsPage'

beforeEach(resetStores)

const item = {
  id: 1, user_id: 1, plaid_item_id: 'item-1', institution_name: 'Sample Bank', status: 'active', last_sync_status: 'ok',
  created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
}
const everyday: Account = { ...account1, id: 1, name: 'Everyday', balance: '100' }
const card: Account = { ...account1, id: 2, name: 'Joint card', account_type: 'credit_card', balance: '-40', last_four: '9876', plaid_item_id: 'item-1' }

// book answers as the server does: a hidden account is listed only for
// ?is_active=false, without amounts, and read as unknown.
function book(...accounts: Account[]) {
  const rows = new Map(accounts.map((a) => [a.id, { ...a }]))
  const listed = (active: boolean) => [...rows.values()].filter((a) => a.is_active === active)
  server.use(
    http.get('/api/v1/accounts', ({ request }) => {
      const data = new URL(request.url).searchParams.get('is_active') === 'false'
        ? listed(false).map(({ id, name, institution_slug, account_type, last_four, plaid_item_id }) =>
          ({ id, name, institution_slug, account_type, last_four, plaid_item_id, is_active: false, syncing: plaid_item_id !== null }))
        : listed(true)
      return HttpResponse.json({ data, total: data.length })
    }),
    http.get('/api/v1/accounts/:id', ({ params }) => {
      const account = listed(true).find((a) => a.id === Number(params.id))
      return account ? HttpResponse.json({ data: account }) : HttpResponse.json({ error: 'account not found', code: 'NOT_FOUND' }, { status: 404 })
    }),
    http.patch('/api/v1/accounts/:id', async ({ params, request }) => {
      const account = rows.get(Number(params.id))!
      Object.assign(account, await request.json())
      return HttpResponse.json({ data: account })
    }),
    http.get('/api/v1/plaid/items', () => HttpResponse.json({ data: [item], total: 1 })),
  )
}

const put = { ...card, is_active: false }

function Where() {
  const { pathname, search } = useLocation()
  return <p data-testid="where">{pathname + search}</p>
}

function open(path: string) {
  render(
    <MemoryRouter initialEntries={[path]}>
      <Where />
      <Routes>
        <Route path="/accounts" element={<AccountsPage />} />
        <Route path="/accounts/:id" element={<AccountActivityPage view="transactions" />} />
        <Route path="/transactions" element={<TransactionsPage />} />
      </Routes>
    </MemoryRouter>,
  )
}

it('hides an account from the list in one click and shows it again', async () => {
  book(everyday, card)
  open('/accounts')
  expect(await screen.findByLabelText('Accounts summary')).toHaveTextContent('Net worth$60.00')
  expect(screen.queryByText(/Hidden accounts/)).toBeNull()

  chooseAccountAction('Joint card', 'Hide account')
  const section = await screen.findByText('Hidden accounts (1)')
  expect(screen.queryByRole('link', { name: 'Joint card' })).toBeNull()
  expect(screen.getByLabelText('Accounts summary')).toHaveTextContent('Net worth$100.00')
  expect(screen.queryByRole('button', { name: 'Show Joint card' })?.closest('details')?.open).not.toBe(true)
  fireEvent.click(section)
  const row = (await screen.findByRole('button', { name: 'Show Joint card' })).closest('li')!
  await waitFor(() => expect(row).toHaveTextContent(/^Joint cardSample Bank · Still syncing Show$/))

  fireEvent.click(within(row).getByRole('button'))
  expect(await screen.findByRole('link', { name: 'Joint card' })).toBeVisible()
  expect(screen.getByLabelText('Accounts summary')).toHaveTextContent('Net worth$60.00')
  expect(screen.queryByText(/Hidden accounts/)).toBeNull()
})

it('does not say that a manual account syncs, and keeps the way back when all are hidden', async () => {
  book({ ...everyday, is_active: false })
  open('/accounts')
  expect(await screen.findByText('All your accounts are hidden.')).toBeVisible()
  fireEvent.click(await screen.findByText('Hidden accounts (1)'))
  expect((await screen.findByRole('button', { name: 'Show Everyday' })).closest('li')).not.toHaveTextContent('syncing')
})

it('says so and keeps the account when hiding fails', async () => {
  book(everyday, card)
  server.use(http.patch('/api/v1/accounts/2', () => HttpResponse.json({ error: 'could not save', code: 'INTERNAL' }, { status: 500 })))
  open('/accounts')
  await screen.findByRole('link', { name: 'Joint card' })
  chooseAccountAction('Joint card', 'Hide account')
  expect(await screen.findByRole('alert')).toHaveTextContent('could not save')
  expect(screen.getByRole('link', { name: 'Joint card' })).toBeVisible()
})

it('hides from the account’s own page, back to the list', async () => {
  book(everyday, card)
  open('/accounts/2')
  await screen.findByRole('button', { name: 'Manage Joint card' })
  chooseAccountAction('Joint card', 'Hide account')
  expect(await screen.findByText('Hidden accounts (1)')).toBeVisible()
  expect(screen.getByTestId('where')).toHaveTextContent(/^\/accounts$/)
})

it('tells on an old link that the account is hidden, without figures, and shows it from there', async () => {
  book(everyday, put)
  open('/accounts/2')
  expect(await screen.findByText('This account is hidden and still syncing.')).toBeVisible()
  expect(screen.getByRole('heading', { name: 'Joint card' })).toBeVisible()
  expect(document.body).not.toHaveTextContent(/\$|Whole Foods/)
  fireEvent.click(screen.getByRole('button', { name: 'Show account' }))
  expect(await screen.findByLabelText('Account balance')).toHaveTextContent('$40.00')
})

it('still says that an account is missing when it is not hidden', async () => {
  book(everyday)
  open('/accounts/7')
  expect(await screen.findByRole('button', { name: /try again|retry/i })).toBeVisible()
  expect(screen.queryByText(/is hidden/)).toBeNull()
})

it('drops the filter on an account that was hidden', async () => {
  book(everyday, put)
  const asked: string[] = []
  server.use(http.get('/api/v1/transactions', ({ request }) => {
    asked.push(new URL(request.url).search)
    return HttpResponse.json({ data: [], total: 0 })
  }))
  open('/transactions?account_id=2')
  await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/transactions$/))
  await waitFor(() => expect(asked.at(-1)).not.toContain('account_id'))
  expect(screen.queryByRole('alert')).toBeNull()
})

it('keeps a goal and a rule linked to a hidden account', async () => {
  book(everyday, put)
  const saved: unknown[] = []
  server.use(
    http.get('/api/v1/savings-goals', () => HttpResponse.json({ data: [{ ...goal1, account_id: 2 }], total: 1 })),
    http.patch('/api/v1/savings-goals/1', async ({ request }) => {
      saved.push(await request.json())
      return HttpResponse.json({ data: goal1 })
    }),
    http.get('/api/v1/categorization-rules', () => HttpResponse.json({ data: [{ ...rule1, account_id: 2 }], total: 1 })),
  )
  const rules = renderPage(<RulesPage />)
  expect(await screen.findByText('Only in a hidden account')).toBeVisible()
  rules.unmount()

  renderPage(<SavingsGoalsPage />)
  fireEvent.click(await screen.findByRole('button', { name: 'Open Emergency fund goal' }))
  expect(await screen.findByText('Linked account')).toBeVisible()
  expect(screen.getByText('Hidden account')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Edit Emergency fund goal' }))
  const linked = within(await screen.findByRole('dialog')).getByRole('option', { name: 'Hidden account' }).closest('select')!
  expect(linked).toHaveValue('2')
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: /save/i }))
  await waitFor(() => expect(saved).toHaveLength(1))
  expect(saved[0]).toMatchObject({ account_id: 2 })
})

it('speaks of a bank only in Settings when all its accounts are hidden', async () => {
  const stopped = { ...item, last_sync_status: 'reauth_required', hidden_accounts: ['Joint card', 'Old savings'], all_hidden: true }
  server.use(http.get('/api/v1/plaid/items', () => HttpResponse.json({ data: [stopped], total: 1 })))
  const banner = renderPage(<ReconnectBanner />, '/insights')
  await act(() => useReconnectStore.getState().load())
  expect(banner.container).toBeEmptyDOMElement()
  server.use(http.get('/api/v1/plaid/items', () => HttpResponse.json({ data: [{ ...stopped, all_hidden: false }], total: 1 })))
  await act(() => useReconnectStore.getState().load())
  expect(screen.getByRole('status')).toHaveTextContent('Sample Bank')
  banner.unmount()

  renderPage(<LinkedInstitutions />)
  expect(await screen.findByText('Hidden: Joint card, Old savings')).toBeVisible()
  expect(screen.getByText(/needs you to sign in again/)).toBeVisible()
})

it('keeps the accounts of the last user of the tab from the next one', async () => {
  book(everyday, put)
  const first = renderPage(<AccountsPage />)
  expect(await screen.findByText('Hidden accounts (1)')).toBeVisible()
  // One more read of the last user is under way when they sign out.
  let answer = () => {}
  const held = new Promise<void>((resolve) => { answer = resolve })
  let asked = 0
  server.use(http.get('/api/v1/accounts', async ({ request }) => {
    asked++
    await held
    const data = new URL(request.url).searchParams.get('is_active') === 'false' ? [put] : [everyday]
    return HttpResponse.json({ data, total: 1 })
  }))
  const late = [useAccountsStore.getState().fetch(), useAccountsStore.getState().fetchHidden()]
  await waitFor(() => expect(asked).toBe(2))
  first.unmount()
  useAuthStore.setState({ user: null })
  useAuthStore.setState({ user: { id: 2, is_admin: false } })
  answer()
  await Promise.all(late)

  server.use(http.get('/api/v1/accounts', () => new HttpResponse(null, { status: 500 })))
  renderPage(<AccountsPage />)
  expect(await screen.findByRole('button', { name: /try again|retry/i })).toBeVisible()
  expect(screen.queryByText(/Hidden accounts/)).toBeNull()
  expect(screen.queryByText('Joint card')).toBeNull()
  expect(screen.queryByText('Everyday')).toBeNull()
})
