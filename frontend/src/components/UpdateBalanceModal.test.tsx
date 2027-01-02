import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { AccountsPage } from '../pages/AccountsPage'
import { account1 } from '../test/fixtures'
import { server } from '../test/server'
import { chooseAccountAction, renderPage, resetStores } from '../test/testUtils'

describe('Update balance (#504)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('validates and records the report without changing the ledger', async () => {
    let posted: unknown = null
    server.use(
      http.post('/api/v1/accounts/:id/balance', async ({ request }) => {
        posted = await request.json()
        return HttpResponse.json({
          data: {
            account: account1,
            recorded: null,
          },
        })
      }),
    )
    renderPage(<AccountsPage />)
    await screen.findByRole('link', { name: 'Checking' })
    chooseAccountAction('Checking', 'Update balance')

    const input = screen.getByLabelText('Balance (USD)')
    expect(input).toHaveValue('1234.56')
    fireEvent.change(input, { target: { value: 'abc' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save balance' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Enter the balance as a number')
    expect(posted).toBeNull()

    fireEvent.change(input, { target: { value: '1,300.00' } })
    // #512: the error clears as soon as the field holds a valid number.
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Save balance' }))
    const status = await screen.findByRole('status')
    expect(status).toHaveTextContent('1,234.56')
    expect(status).toHaveTextContent('Report saved. Review any difference')
    expect(posted).toEqual({ balance: '1300.00' })
    expect(screen.getByRole('link', { name: 'View reconciliation' })).toHaveAttribute('href', '/accounts/1/reconciliation')
  })

  // #669: a past balance is that day's; later transactions still count.
  it('saves a past-dated balance and shows today\'s balance separately', async () => {
    let posted: unknown = null
    server.use(
      http.post('/api/v1/accounts/:id/balance', async ({ request }) => {
        posted = await request.json()
        return HttpResponse.json({
          data: { account: { ...account1, balance: '900.000000000000000000' }, recorded: null },
        })
      }),
    )
    renderPage(<AccountsPage />)
    await screen.findByRole('link', { name: 'Checking' })
    chooseAccountAction('Checking', 'Update balance')
    fireEvent.change(screen.getByLabelText('Balance (USD)'), { target: { value: '1000' } })
    fireEvent.change(screen.getByLabelText('As of'), { target: { value: '2026-05-31' } })
    expect(screen.getByLabelText('As of')).toHaveAccessibleDescription(/Transactions after that date stay as they are/)
    fireEvent.click(screen.getByRole('button', { name: 'Save balance' }))
    const status = await screen.findByRole('status')
    expect(posted).toEqual({ balance: '1000', as_of: '2026-05-31' })
    expect(status).toHaveTextContent(/Saved \$1,000\.00.*as your balance on May 31, 2026/)
    expect(status).toHaveTextContent(/Balance today is \$900\.00/)
    expect(status).toHaveTextContent('Report saved. Review any difference')
  })

  // #673: a past-day correction is described as what Offbook added that
  // day, under one name, never "an opening balance of <delta>".
  it('describes a past-day opening-balance correction in plain words', async () => {
    server.use(
      http.post('/api/v1/accounts/:id/balance', () =>
        HttpResponse.json({
          data: {
            account: { ...account1, balance: '1000.000000000000000000' },
            recorded: { id: 9, kind: 'opening_balance', amount: '100.000000000000000000' },
          },
        })),
    )
    renderPage(<AccountsPage />)
    await screen.findByRole('link', { name: 'Checking' })
    chooseAccountAction('Checking', 'Update balance')
    fireEvent.change(screen.getByLabelText('Balance (USD)'), { target: { value: '1100' } })
    fireEvent.change(screen.getByLabelText('As of'), { target: { value: '2026-05-31' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save balance' }))
    const status = await screen.findByRole('status')
    expect(status).toHaveTextContent('Offbook added $100.00 on May 31, 2026 so your transactions add up to it.')
    expect(status).toHaveTextContent('recorded as this account’s opening balance')
    expect(status).not.toHaveTextContent(/an opening balance of/)
    expect(status).not.toHaveTextContent(/adjustment/i)
  })

  // #667: a card's balance is the amount owed as the statement shows it.
  it('takes a credit card balance as the amount owed and stores it negative', async () => {
    let posted: unknown = null
    const card = { ...account1, id: 3, name: 'Visa', account_type: 'credit_card', balance: '-450.000000000000000000' }
    server.use(
      http.get('/api/v1/accounts', () => HttpResponse.json({ data: [card], total: 1 })),
      http.post('/api/v1/accounts/:id/balance', async ({ request }) => {
        posted = await request.json()
        return HttpResponse.json({
          data: {
            account: card,
            recorded: null,
          },
        })
      }),
    )
    renderPage(<AccountsPage />)
    await screen.findByRole('link', { name: 'Visa' })
    chooseAccountAction('Visa', 'Update balance')

    const input = screen.getByLabelText('Amount owed (USD)')
    expect(input).toHaveValue('450')
    expect(screen.getByText(/You owe/)).toHaveTextContent('You owe $450.00.')
    fireEvent.change(input, { target: { value: '512.30' } })
    expect(screen.getByText(/You owe/)).toHaveTextContent('You owe $512.30.')
    fireEvent.click(screen.getByRole('button', { name: 'Save balance' }))
    const status = await screen.findByRole('status')
    expect(status).toHaveTextContent('Balance is now −$450.00.')
    expect(posted).toEqual({ balance: '-512.3' })
  })

  it('shows the server error and keeps the form open', async () => {
    server.use(
      http.post('/api/v1/accounts/:id/balance', () =>
        HttpResponse.json({ error: 'the date must not be in the future', code: 'BALANCE_AS_OF_IN_FUTURE' }, { status: 400 }),
      ),
    )
    renderPage(<AccountsPage />)
    await screen.findByRole('link', { name: 'Checking' })
    chooseAccountAction('Checking', 'Update balance')
    fireEvent.click(screen.getByRole('button', { name: 'Save balance' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('must not be in the future'))
    expect(screen.getByRole('button', { name: 'Save balance' })).toBeEnabled()
  })

  it('is offered on linked cash accounts', async () => {
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({ data: [{ ...account1, plaid_item_id: 'item-1', plaid_account_id: 'acc-1' }], total: 1 }),
      ),
    )
    renderPage(<AccountsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Manage Checking' }))
    expect(screen.getByRole('menuitem', { name: 'Update balance' })).toBeEnabled()
  })
})

describe('Update value for a fixed asset (#1243)', () => {
  beforeEach(() => {
    resetStores()
  })

  const home = {
    ...account1, id: 7, name: 'Home', account_type: 'fixed_asset' as const,
    institution_slug: 'manual', balance: '500000', balance_complete: true,
  }

  it('says Update value, takes a past date, and records the change as a value update only', async () => {
    let posted: unknown = null
    const updated = { ...home, balance: '520000' }
    server.use(
      http.get('/api/v1/accounts', () => HttpResponse.json({ data: [home], total: 1 })),
      http.post('/api/v1/accounts/:id/balance', async ({ request }) => {
        posted = await request.json()
        return HttpResponse.json({ data: { account: updated, recorded: { id: 31, kind: 'adjustment', amount: '40000' } } })
      }),
    )
    renderPage(<AccountsPage />)
    await screen.findByRole('link', { name: 'Home' })
    chooseAccountAction('Home', 'Update value')
    const dialog = await screen.findByRole('dialog', { name: 'Update value: Home' })
    const input = within(dialog).getByLabelText('Value (USD)')
    expect(input).toHaveValue('500000')
    fireEvent.change(input, { target: { value: '520000' } })
    fireEvent.change(within(dialog).getByLabelText('As of'), { target: { value: '2025-06-01' } })
    expect(within(dialog).getByText(/changes on the curve/)).toHaveTextContent('Income, spending and cash flow stay the same.')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save value' }))

    const status = await within(dialog).findByRole('status')
    expect(posted).toEqual({ balance: '520000', as_of: '2025-06-01' })
    expect(status).toHaveTextContent('Saved $520,000.00 as your value on Jun 1, 2025.')
    expect(status).toHaveTextContent('Value today is $520,000.00.')
    expect(status).toHaveTextContent(/raised the value by \$40,000\.00/)
    expect(status).toHaveTextContent(/doesn’t count as spending or income/)
    expect(within(dialog).queryByRole('link', { name: 'View reconciliation' })).toBeNull()
  })

  it('says Value saved when there is no recorded difference', async () => {
    server.use(
      http.get('/api/v1/accounts', () => HttpResponse.json({ data: [home], total: 1 })),
      http.post('/api/v1/accounts/:id/balance', () =>
        HttpResponse.json({ data: { account: { ...home, balance: '510000' }, recorded: null } }),
      ),
    )
    renderPage(<AccountsPage />)
    await screen.findByRole('link', { name: 'Home' })
    chooseAccountAction('Home', 'Update value')
    const dialog = await screen.findByRole('dialog', { name: 'Update value: Home' })
    fireEvent.change(within(dialog).getByLabelText('Value (USD)'), { target: { value: '510000' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save value' }))
    expect(await within(dialog).findByRole('status')).toHaveTextContent('Value saved.')
  })
})
