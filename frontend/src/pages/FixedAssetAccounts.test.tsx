import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { account1 } from '../test/fixtures'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import type { Account, FixedAssetSummary } from '../types/account'
import { AccountActivityPage } from './AccountActivityPage'
import { AccountsAddPage } from './AccountsAddPage'
import { AccountsPage } from './AccountsPage'

const summary: FixedAssetSummary = {
  loans: [{ id: 2, name: 'Mortgage', balance: '300000', balance_complete: true, currency: 'USD' }],
  owed: '300000',
  equity: '200000',
  owed_percent: '60.0000',
  complete: true,
  as_of: '2026-01-15',
  value_history: [
    { date: '2025-01-15', value: '480000' },
    { date: '2026-01-15', value: '500000' },
  ],
}

const home: Account = {
  ...account1,
  id: 1,
  name: 'Home',
  account_type: 'fixed_asset',
  institution_slug: 'manual',
  balance: '500000',
  balance_complete: true,
  fixed_asset: summary,
  plaid_item_id: 'item-1',
  plaid_account_id: 'acc-1',
}

const mortgage: Account = {
  ...account1,
  id: 2,
  name: 'Mortgage',
  account_type: 'loan',
  unsecured: false,
  fixed_asset_account_id: 1,
  balance: '-300000',
}

function LocationMark() {
  const location = useLocation()
  return <output data-testid="location">{location.pathname + location.search}</output>
}

function openAccount(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <LocationMark />
      <Routes>
        <Route path="/accounts/:id" element={<AccountActivityPage view="overview" />} />
        <Route path="/accounts/:id/transactions" element={<AccountActivityPage view="transactions" />} />
        <Route path="/accounts/:id/reconciliation" element={<AccountActivityPage view="reconciliation" />} />
      </Routes>
    </MemoryRouter>,
  )
}

function useAccounts(accounts: Account[], hidden: Account[] = []) {
  server.use(
    http.get('/api/v1/accounts', ({ request }) => {
      const inactive = new URL(request.url).searchParams.get('is_active') === 'false'
      const rows = inactive ? hidden : accounts
      return HttpResponse.json({ data: rows, total: rows.length })
    }),
  )
}

beforeEach(() => { resetStores() })

describe('fixed assets in the account list and add flow (#1243)', () => {
  it('lists Fixed assets in its own group before Loans and hides unused actions', async () => {
    useAccounts([account1, home, mortgage])
    server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: home })))
    renderPage(<AccountsPage />)
    await screen.findByRole('link', { name: 'Home' })
    const list = screen.getByRole('table', { name: 'Accounts' })
    const groups = within(list).getAllByRole('rowgroup').map((g) => g.getAttribute('aria-label'))
    expect(groups).toEqual(['Cash', 'Fixed assets', 'Loans'])

    fireEvent.click(screen.getByRole('button', { name: 'Manage Home' }))
    const menu = screen.getByRole('menu')
    expect(within(menu).getByRole('menuitem', { name: 'Update value' })).toBeInTheDocument()
    for (const hidden of ['Update balance', 'Import transactions', 'Record trade', 'Reconciliation', 'Sources']) {
      expect(within(menu).queryByRole('menuitem', { name: hidden })).toBeNull()
    }
  })

  it('offers Fixed asset with optional institution, value and date when adding an account', async () => {
    let posted: Record<string, unknown> | null = null
    server.use(
      http.post('/api/v1/accounts', async ({ request }) => {
        posted = await request.json() as Record<string, unknown>
        return HttpResponse.json({ data: { ...account1, id: 9, name: 'Home', account_type: 'fixed_asset' } }, { status: 201 })
      }),
      http.get('/api/v1/accounts', () => HttpResponse.json({ data: [], total: 0 })),
    )
    renderPage(<AccountsAddPage />)
    fireEvent.click(await screen.findByRole('button', { name: /^Add manually$/i }))
    expect(screen.getByRole('option', { name: 'Fixed asset' })).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'fixed_asset' } })
    expect(screen.getByLabelText('Institution (optional)')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Account name'), { target: { value: 'Home' } })
    fireEvent.change(screen.getByLabelText('Current value (optional)'), { target: { value: '500000' } })
    fireEvent.change(screen.getByLabelText(/^As of/), { target: { value: '2025-01-15' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create account' }))
    await waitFor(() => expect(posted).not.toBeNull())
    expect(posted).toMatchObject({
      name: 'Home', institution_slug: '', account_type: 'fixed_asset', balance: '500000', balance_as_of: '2025-01-15',
    })
  })

  it('does not offer importing transactions after a fixed asset is added', async () => {
    const created = { ...home, id: 9, name: 'Home' }
    useAccounts([created])
    render(
      <MemoryRouter initialEntries={[{ pathname: '/accounts', state: { created: { id: 9, name: 'Home' } } }]}>
        <AccountsPage />
      </MemoryRouter>,
    )
    const status = await screen.findByRole('status')
    expect(status).toHaveTextContent('Home added.')
    expect(within(status).queryByRole('button', { name: /import transactions/i })).toBeNull()
  })
})

describe('fixed asset account page (#1243)', () => {
  it('shows value, loans, equity and owed share with a value curve and loan links', async () => {
    useAccounts([home, mortgage])
    server.use(
      http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: home })),
      http.get('/api/v1/imports', () => HttpResponse.json({ data: [], total: 0 })),
    )
    openAccount('/accounts/1')
    const summaryCard = await screen.findByLabelText('Fixed asset summary')
    expect(summaryCard).toHaveTextContent('Value')
    expect(summaryCard).toHaveTextContent('$500,000.00')
    expect(summaryCard).toHaveTextContent('Owed on loans')
    expect(summaryCard).toHaveTextContent('$300,000.00')
    expect(summaryCard).toHaveTextContent('Equity')
    expect(summaryCard).toHaveTextContent('$200,000.00')
    expect(summaryCard).toHaveTextContent('Owed of value')
    expect(summaryCard).toHaveTextContent('60%')

    const loans = screen.getByRole('heading', { name: 'Loans on this asset' }).closest('section') as HTMLElement
    const link = within(loans).getByRole('link', { name: 'Mortgage' })
    expect(link).toHaveAttribute('href', '/accounts/2')
    expect(within(loans).getByText('$300,000.00')).toBeInTheDocument()

    // The value curve reads a day and its amount like the loan curve.
    const reader = screen.getByRole('slider', { name: 'Value over time' })
    expect(reader.getAttribute('aria-valuetext')).toContain('value $500,000.00')
    expect(reader.getAttribute('aria-valuetext')).toMatch(/Jan 15, 2026/)
    fireEvent.keyDown(reader, { key: 'ArrowLeft' })
    await waitFor(() => expect(reader.getAttribute('aria-valuetext')).toContain('value $480,000.00'))
    expect(reader.getAttribute('aria-valuetext')).toMatch(/Jan 15, 2025/)
    fireEvent.keyDown(reader, { key: 'ArrowRight' })
    await waitFor(() => expect(reader.getAttribute('aria-valuetext')).toContain('value $500,000.00'))

    // No unused entries: no Import button, no Reconciliation tab, no Record trade.
    expect(screen.queryByRole('button', { name: 'Import' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Record trade/ })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Reconciliation' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Update value' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Transactions' })).toHaveAttribute('href', '/accounts/1/transactions')

    fireEvent.click(screen.getByRole('link', { name: 'Transactions' }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/accounts/1/transactions'))
  })

  it('shows only the value when no loan is attached', async () => {
    const alone: Account = {
      ...home,
      fixed_asset: { ...summary, loans: [], owed: '0', equity: '500000', owed_percent: null, complete: true,
        value_history: [{ date: '2026-01-15', value: '500000' }] },
    }
    useAccounts([alone])
    server.use(http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: alone })))
    openAccount('/accounts/1')
    const card = await screen.findByLabelText('Asset value')
    expect(card).toHaveTextContent('Value')
    expect(card).toHaveTextContent('$500,000.00')
    expect(card).not.toHaveTextContent(/Owed|Equity/)
    expect(screen.queryByRole('heading', { name: 'Loans on this asset' })).toBeNull()
    const reader = screen.getByRole('slider', { name: 'Value over time' })
    expect(reader.getAttribute('aria-valuetext')).toContain('value $500,000.00')
  })

  it('shows negative equity and more than 100% owed when loans exceed the value', async () => {
    const under: Account = {
      ...home,
      balance: '250000',
      fixed_asset: {
        ...summary,
        loans: [{ id: 2, name: 'Mortgage', balance: '300000', balance_complete: true, currency: 'USD' }],
        owed: '300000', equity: '-50000', owed_percent: '120.0000',
      },
    }
    useAccounts([under])
    server.use(http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: under })))
    openAccount('/accounts/1')
    const card = await screen.findByLabelText('Fixed asset summary')
    expect(card).toHaveTextContent('−$50,000.00')
    expect(card).toHaveTextContent('120%')
  })

  it('marks loans without a rate as unknown rather than zero and warns the total is incomplete', async () => {
    const partial: Account = {
      ...home,
      fixed_asset: {
        ...summary,
        loans: [
          { id: 2, name: 'Mortgage', balance: '300000', balance_complete: true, currency: 'USD' },
          { id: 3, name: 'Euro loan', balance: '0', balance_complete: false, currency: 'EUR' },
        ],
        complete: false,
      },
    }
    useAccounts([partial])
    server.use(http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: partial })))
    openAccount('/accounts/1')
    const loans = await screen.findByRole('region', { name: 'Loans on this asset' })
    const euro = within(loans).getByRole('link', { name: 'Euro loan' }).closest('li') as HTMLElement
    expect(euro).toHaveTextContent('Amount unknown')
    expect(euro).not.toHaveTextContent('$0.00')
    expect(within(screen.getByLabelText('Fixed asset summary')).getByRole('status')).toHaveTextContent(/cannot be converted into USD/)
  })
})
