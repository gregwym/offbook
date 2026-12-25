import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { chooseAccountAction, expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import { addDays } from '../lib/period'
import { todayISO } from '../lib/today'
import { AccountsPage } from './AccountsPage'

describe('AccountsPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('renders without a stuck loading state or error banner', async () => {
    renderPage(<AccountsPage />)
    await expectHealthySmoke()
  })

  it('keeps a card with no reports unverified', async () => {
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({
      data: [{ ...fx.account1, account_type: 'credit_card', statement_status: 'unverified', last_observed_balance: null, last_observed_at: null, card_balance: { posted: null, pending: '-3' }, balance: '9876', balance_complete: false }], total: 1,
    })))
    renderPage(<AccountsPage />)
    expect(await screen.findByText('Balance unknown')).toBeVisible()
    expect(screen.queryByText(/Difference of|differ|Review the reported/)).toBeNull()
    expect(screen.getByText('Bank balance unavailable')).toBeVisible()
    expect(screen.queryByText(/9,876/)).toBeNull()
    const summary = screen.getByLabelText('Accounts summary')
    expect(summary).toHaveTextContent(/^Assets\$0\.00Liabilities\$0\.00partialNet worth\$0\.00partial$/)
  })

  it('keeps stale holdings distinct from a fresh card report on the same connection', async () => {
    const linked = { ...fx.account1, plaid_item_id: 'mixed', last_observed_at: new Date().toISOString(), last_observed_source: 'plaid' }
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({
      data: [
        { ...linked, id: 1, name: 'Portfolio', account_type: 'investment', last_sync_status: 'ok_with_errors', holdings_notice: 'SYN: conflicting quantities.' },
        { ...linked, id: 2, name: 'Card', account_type: 'credit_card', last_sync_status: 'ok' },
      ], total: 2,
    })))
    renderPage(<AccountsPage />)
    const portfolio = (await screen.findByRole('link', { name: 'Portfolio' })).closest<HTMLElement>('[role=row]')!
    fireEvent.click(within(portfolio).getAllByRole('button', { name: 'Holdings not updated' })[0])
    expect(portfolio).toHaveTextContent('SYN: conflicting quantities.')
    const card = screen.getByRole('link', { name: 'Card' }).closest('[role=row]')!
    expect(card).not.toHaveTextContent(/Holdings not updated|errors|SYN/)
  })

  // ONB-01: a brand-new user sees a next step, not a dead-end table row.
  it('offers an add-account call to action when there are no accounts', async () => {
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<AccountsPage />)
    const cta = await screen.findByRole('link', { name: /add your first account/i })
    expect(cta).toHaveAttribute('href', '/accounts/add')
  })

  // #520: right after a manual account is created, confirm it and offer
  // importing its transactions as the next step.
  it('confirms a just-created account and opens import preset to it', async () => {
    render(
      <MemoryRouter initialEntries={[{ pathname: '/accounts', state: { created: { id: 1, name: 'Checking' } } }]}>
        <AccountsPage />
      </MemoryRouter>,
    )
    const status = await screen.findByRole('status')
    expect(status).toHaveTextContent('Checking added.')
    const importBtn = within(status).getByRole('button', { name: /^import transactions$/i })
    await waitFor(() => expect(importBtn).toBeEnabled())
    fireEvent.click(importBtn)
    expect(await screen.findByRole('dialog', { name: /Import transactions/ })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Close' })).toBeTruthy()

    // Dismissable.
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByText('Checking added.')).toBeNull()
  })

  it('offers the connection settings when the first brokerage holdings are missing', async () => {
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({
      data: [{ ...fx.account1, name: 'Brokerage', account_type: 'investment', balance: '0', balance_complete: false, holdings_pending: true }], total: 1,
    })))
    renderPage(<AccountsPage />)
    const row = (await screen.findByText('Holdings unavailable.')).closest<HTMLElement>('[role=row]')!
    expect(within(row).getByRole('link', { name: 'Brokerage' })).toHaveAttribute('href', '/accounts/1/holdings')
    expect(within(row).getByRole('link', { name: 'Check connection' })).toHaveAttribute('href', '/settings/institutions')
  })

  it('labels the subtotal when brokerage balances are unconfirmed', async () => {
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({
      data: [{ ...fx.account1, name: 'Brokerage', account_type: 'investment', balance: '280', balance_complete: false, unpriced_assets: [] }], total: 1,
    })))
    renderPage(<AccountsPage />)
    const row = (await screen.findByRole('link', { name: 'Brokerage' })).closest<HTMLElement>('[role=row]')!
    expect(within(row).getByText('balances unconfirmed')).toBeVisible()
    expect(row).toHaveTextContent('280.00')
    expect(screen.getByLabelText('Accounts summary')).toHaveTextContent(/^Assets\$280\.00partialLiabilities\$0\.00Net worth\$280\.00partial$/)
  })

  it('shows plain type labels instead of wire enums', async () => {
    renderPage(<AccountsPage />)
    expect((await screen.findAllByText('Checking')).length).toBeGreaterThan(0)
    expect(screen.queryByText('credit_card')).toBeNull()
  })

  // #530: a partial balance names the holding without a price.
  it('names the unpriced holding', async () => {
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({
      data: [{
        ...fx.account1, id: 2, name: 'Brokerage', account_type: 'investment', balance: '50', balance_complete: false,
        unpriced_assets: [{ asset_id: 7, symbol: 'VTI', kind: 'equity' }],
      }],
      total: 1,
    })))
    renderPage(<AccountsPage />)
    expect((await screen.findByRole('link', { name: 'Brokerage' })).closest('[role=row]')!).toHaveTextContent('No price yet: VTI')
  })

  // #655: grouped by kind with exact subtotals and a net-worth summary;
  // institution in words; inactive called out instead of an Active column.
  it('groups accounts with subtotals, a summary and readable labels', async () => {
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [
            { ...fx.account1, id: 1, name: 'Everyday', balance: '20372.30' },
            { ...fx.account1, id: 2, name: 'Rainy day', account_type: 'savings', balance: '2750.00', is_active: false },
            { ...fx.account1, id: 3, name: 'Visa', account_type: 'credit_card', balance: '-12341.70', institution_slug: 'ins_3', plaid_item_id: 'item-1' },
            { ...fx.account1, id: 4, name: 'Brokerage', account_type: 'investment', balance: '1200.00' },
            { ...fx.account1, id: 5, name: 'Loan', account_type: 'loan', balance: '-100.00' },
            { ...fx.account1, id: 6, name: 'Overpaid', account_type: 'credit_card', balance: '20.00' },
            { ...fx.account1, id: 7, name: 'Paid off', account_type: 'credit_card', balance: '0' },
            { ...fx.account1, id: 8, name: 'Overdraft', balance: '-30.00' },
          ],
          total: 8,
        })),
      http.get('/api/v1/plaid/items', () =>
        HttpResponse.json({ data: [{ id: 1, user_id: 1, plaid_item_id: 'item-1', institution_name: 'Chase', status: 'active', last_sync_status: 'ok', created_at: '', updated_at: '' }], total: 1 })),
    )
    renderPage(<AccountsPage />)
    const summary = await screen.findByLabelText('Accounts summary')
    expect(summary).toHaveTextContent('Assets$24,292.30')
    expect(summary).toHaveTextContent('Liabilities−$12,421.70')
    expect(summary).toHaveTextContent('Net worth$11,870.60')
    expect(screen.getByLabelText('Cash total')).toHaveTextContent(/^\$23,092\.30$/)
    expect(screen.getByLabelText('Credit cards total')).toHaveTextContent(/^−\$12,321\.70$/)
    expect(screen.getByLabelText('Loans total')).toHaveTextContent(/^−\$100\.00$/)
    const row = (name: string) => screen.getByRole('link', { name }).closest('[role=row]')
    expect(row('Visa')).toHaveTextContent('−$12,341.70')
    expect(row('Loan')).toHaveTextContent('−$100.00')
    expect(row('Overpaid')).toHaveTextContent('$20.00 credit')
    expect(row('Paid off')).toContainElement(screen.getByText('$0.00'))
    expect(row('Overdraft')).toHaveTextContent('−$30.00')
    expect(screen.getByLabelText('Investments total')).toHaveTextContent('$1,200.00')
    expect(within(screen.getByRole('rowgroup', { name: 'Cash' })).getByText('Rainy day')).toBeTruthy()
    expect(screen.getByText('Inactive')).toBeTruthy()
    await waitFor(() => expect(row('Visa')).toHaveTextContent('Chase'))
    expect(screen.queryByText('ins_3')).toBeNull()
    expect(screen.queryByText('manual')).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'Active' })).toBeNull()
  })

  it('points a mixed-currency book to Insights instead of adding currencies', async () => {
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [
            fx.account1,
            { ...fx.account1, id: 2, name: 'Euro', currency: 'EUR', balance: '5' },
            { ...fx.account1, id: 3, name: 'Dollar card', account_type: 'credit_card', balance: '-100' },
            { ...fx.account1, id: 4, name: 'Euro card', account_type: 'credit_card', currency: 'EUR', balance: '-20' },
          ],
          total: 4,
        })),
    )
    renderPage(<AccountsPage />)
    const link = await screen.findByRole('link', { name: /net worth in one currency on insights/i })
    expect(link).toHaveAttribute('href', '/insights')
    expect(screen.queryByLabelText('Accounts summary')).toBeNull()
    expect(screen.getByLabelText('Cash total')).toHaveTextContent('$1,234.56')
    expect(screen.getByLabelText('Cash total')).toHaveTextContent('€5.00')
    expect(screen.getByLabelText('Credit cards total')).toHaveTextContent('−$100.00')
    expect(screen.getByLabelText('Credit cards total')).toHaveTextContent('−€20.00')
  })

  it('opens portfolios on holdings and cash and cards on transactions, keeping Delete behind Edit', async () => {
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [
            { ...fx.account1, id: 1, name: 'Everyday', last_four: null },
            { ...fx.account1, id: 3, name: 'QAM Card', account_type: 'credit_card', balance: '-12341.70', last_four: null },
            { ...fx.account1, id: 4, name: 'Brokerage', account_type: 'investment', last_four: null },
            { ...fx.account1, id: 5, name: 'Wallet', account_type: 'crypto', last_four: null },
          ],
          total: 4,
        })),
    )
    renderPage(<AccountsPage />)
    const link = await screen.findByRole('link', { name: 'QAM Card' })
    expect(link).toHaveAttribute('href', '/accounts/3')
    expect(screen.getByRole('link', { name: 'Everyday' })).toHaveAttribute('href', '/accounts/1')
    expect(screen.getByRole('link', { name: 'Brokerage' })).toHaveAttribute('href', '/accounts/4/holdings')
    expect(screen.getByRole('link', { name: 'Wallet' })).toHaveAttribute('href', '/accounts/5/holdings')

    expect(screen.queryByRole('button', { name: /delete/i })).toBeNull()

    let deleted = false
    server.use(http.delete('/api/v1/accounts/:id', () => { deleted = true; return new HttpResponse(null, { status: 204 }) }))
    chooseAccountAction('QAM Card', 'Edit account')
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete account' }))
    const confirm = await screen.findByRole('dialog', { name: 'Delete this account?' })
    expect(deleted).toBe(false)
    fireEvent.click(within(confirm).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(deleted).toBe(true))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  // #1098: a working connection is not worth a word in the list; a broken one is.
  it('shows how far each balance moved, and only connections that need a look', async () => {
    let asked = ''
    const day = new Date().toISOString()
    server.use(
      http.get('/api/v1/dashboard/account-changes', ({ request }) => {
        asked = new URL(request.url).searchParams.get('from') ?? ''
        return HttpResponse.json({ data: [{ account_id: 1, change: '3957.6' }, { account_id: 2, change: '-1451.40' }, { account_id: 3, change: '0' }, { account_id: 5, change: '77' }], total: 4 })
      }),
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [
            { ...fx.account1, id: 1, name: 'Linked', last_four: '4821', plaid_item_id: 'item-1', last_sync_status: 'ok', last_synced_at: day },
            { ...fx.account1, id: 2, name: 'Expired', plaid_item_id: 'item-2', last_sync_status: 'reauth_required', last_synced_at: day },
            { ...fx.account1, id: 3, name: 'Quiet', last_sync_status: null },
            { ...fx.account1, id: 4, name: 'New', last_sync_status: null },
            { ...fx.account1, id: 5, name: 'Unconfirmed', last_sync_status: null, balance_complete: false },
          ],
          total: 5,
        })),
    )
    renderPage(<AccountsPage />)
    const row = async (name: string) => (await screen.findByRole('link', { name })).closest<HTMLElement>('[role=row]')!
    await waitFor(async () => expect(await row('Linked')).toHaveTextContent('+$3,957.60'))
    expect(await row('Linked')).toHaveTextContent('••4821')
    expect(await row('Linked')).not.toHaveTextContent(/Synced|Manual/)
    expect(await row('Expired')).toHaveTextContent('−$1,451.40')
    expect(await row('Unconfirmed')).not.toHaveTextContent('$77')
    expect(within(await row('Expired')).getByRole('link', { name: 'Needs reauthorization' })).toHaveAttribute('href', '/settings/institutions')
    expect(await row('Expired')).toHaveTextContent('Last sync')
    expect(await row('Quiet')).toHaveTextContent('$0.00')
    // Opened in these days, so how far it moved would be a guess.
    // Once in the column of a wide list, once under the balance in a narrow one.
    expect(within(await row('New')).getAllByText('—')).toHaveLength(2)
    expect(asked).toBe(addDays(todayISO(), -29))
  })

  it('keeps the balances when the changes cannot be read, and reads them again', async () => {
    let fail = true
    server.use(http.get('/api/v1/dashboard/account-changes', () => (fail ? HttpResponse.json({ error: 'boom' }, { status: 500 }) : undefined)))
    renderPage(<AccountsPage />)
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Couldn’t load the recent changes.')
    fail = false
    fireEvent.click(within(alert).getByRole('button'))
    expect((await screen.findAllByText('+$120.50')).length).toBeGreaterThan(0)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  // #697: the reason is visible text (no hover-only title), the link's name
  // carries the reason and destination, and it falls back to a fixed sentence.
  it('explains why an account needs attention without a hover tooltip', async () => {
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [
            { ...fx.account1, id: 1, name: 'One', needs_attention: true, attention_count: 1, attention_amount: '20.370000000000000000' },
            { ...fx.account1, id: 2, name: 'Many', needs_attention: true, attention_count: 3, attention_amount: null },
            { ...fx.account1, id: 3, name: 'Units', needs_attention: true, attention_count: 1, attention_amount: null },
            { ...fx.account1, id: 4, name: 'Fine', needs_attention: false, attention_count: 0, attention_amount: null },
          ],
          total: 4,
        }),
      ),
    )
    renderPage(<AccountsPage />)
    const one = await screen.findByRole('link', { name: 'Difference of $20.37' })
    expect(one).toHaveAttribute('href', '/accounts/1/reconciliation')
    expect(one).not.toHaveAttribute('title')
    expect(screen.getByRole('link', { name: '3 balances differ' })).toHaveAttribute('href', '/accounts/2/reconciliation')
    expect(screen.getByRole('link', { name: 'Review the reported balance' })).toHaveAttribute('href', '/accounts/3/reconciliation')
    expect(within(screen.getByRole('link', { name: 'Fine' }).closest<HTMLElement>('[role=row]')!).getAllByRole('link')).toHaveLength(1)
  })
})
