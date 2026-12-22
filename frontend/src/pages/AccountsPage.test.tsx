import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import { AccountsPage } from './AccountsPage'

describe('AccountsPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('renders without a stuck loading state or error banner', async () => {
    renderPage(<AccountsPage />)
    await expectHealthySmoke()
  })

  it('shows the price date for an older price, not for one from today', async () => {
    const today = new Date().toISOString()
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({
      data: [
        { ...fx.account1, id: 1, name: 'Old brokerage', account_type: 'investment', balance: '550', prices_from: '2026-01-05T21:00:00Z' },
        { ...fx.account1, id: 2, name: 'New brokerage', account_type: 'investment', balance: '70', prices_from: today },
      ], total: 2,
    })))
    renderPage(<AccountsPage />)
    const old = (await screen.findByText('Old brokerage')).closest('tr')!
    expect(old).toHaveTextContent(/550\.00 USD\s*Oldest price Jan 5/)
    expect(within(old).queryByText('partial')).toBeNull()
    expect(screen.getByText('New brokerage').closest('tr')!).not.toHaveTextContent('Oldest price')
  })

  it('keeps a card with no reports unverified', async () => {
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({
      data: [{ ...fx.account1, account_type: 'credit_card', statement_status: 'unverified', last_observed_balance: null, last_observed_at: null, card_balance: { posted: null, pending: '-3' }, balance: '9876', balance_complete: false }], total: 1,
    })))
    renderPage(<AccountsPage />)
    expect(await screen.findByText('Statement not verified')).toBeVisible()
    expect(screen.queryByText(/Review differences/)).toBeNull()
    expect(screen.getByText('Balance unknown')).toBeVisible()
    expect(screen.getByText('Bank balance unavailable')).toBeVisible()
    expect(screen.queryByText(/9,876/)).toBeNull()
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
    const portfolio = (await screen.findByRole('link', { name: 'Portfolio' })).closest('tr')!
    expect(portfolio).toHaveTextContent('Partial report')
    fireEvent.click(within(portfolio).getAllByRole('button', { name: 'Holdings not updated' })[0])
    expect(portfolio).toHaveTextContent('SYN: conflicting quantities.')
    const card = screen.getByRole('link', { name: 'Card' }).closest('tr')!
    expect(card).toHaveTextContent(/Reported .+ by your bank/)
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
    expect(await screen.findByText('Import transactions', { selector: 'span' })).toBeTruthy()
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
    const row = (await screen.findByText('Holdings unavailable.')).closest('tr')!
    expect(within(row).getByRole('link', { name: 'Brokerage' })).toHaveAttribute('href', '/accounts/1/holdings')
    expect(within(row).getByRole('link', { name: 'Check connection' })).toHaveAttribute('href', '/settings#linked-institutions')
    expect(within(row).queryByRole('button', { name: 'Set price' })).toBeNull()
  })

  it('labels the subtotal when brokerage balances are unconfirmed', async () => {
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({
      data: [{ ...fx.account1, name: 'Brokerage', account_type: 'investment', balance: '280', balance_complete: false, unpriced_assets: [] }], total: 1,
    })))
    renderPage(<AccountsPage />)
    const row = (await screen.findByRole('link', { name: 'Brokerage' })).closest('tr')!
    expect(within(row).getByText('balances unconfirmed')).toBeVisible()
    expect(row).toHaveTextContent('280.00')
    expect(within(row).queryByRole('button', { name: 'Set price' })).toBeNull()
  })

  it('shows plain type labels instead of wire enums', async () => {
    renderPage(<AccountsPage />)
    expect((await screen.findAllByText('Checking')).length).toBeGreaterThan(0)
    expect(screen.queryByText('credit_card')).toBeNull()
  })

  // #665: who reported the balance reads in the user's words, not the enum.
  it('says who reported each balance without the source enum', async () => {
    const at = new Date().toISOString()
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [
            { ...fx.account1, id: 1, name: 'Mine', last_observed_at: at, last_observed_source: 'manual' },
            { ...fx.account1, id: 2, name: 'Linked', last_observed_at: at, last_observed_source: 'plaid' },
            { ...fx.account1, id: 3, name: 'Imported', last_observed_at: at, last_observed_source: 'pdf' },
          ],
          total: 3,
        }),
      ),
    )
    renderPage(<AccountsPage />)
    const row = async (name: string) => (await screen.findByRole('link', { name })).closest('tr') as HTMLElement
    expect(await row('Mine')).toHaveTextContent(/Reported .+ by you/)
    expect(await row('Linked')).toHaveTextContent(/Reported .+ by your bank/)
    expect(await row('Imported')).toHaveTextContent(/Reported .+ from your statement/)
    expect(screen.queryByText(/via (manual|plaid|pdf)/)).toBeNull()
  })

  // #673: a past-dated or since-moved report says what was reported, not a
  // date stamped on today's balance.
  it('says what was reported for a past day instead of dating today’s balance', async () => {
    const now = new Date().toISOString()
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [
            { ...fx.account1, id: 1, name: 'Today', balance: '900', last_observed_at: now, last_observed_source: 'manual', last_observed_balance: '900.000000000000000000' },
            { ...fx.account1, id: 2, name: 'Matched', balance: '900', last_observed_at: '2026-08-30T00:00:00Z', last_observed_source: 'manual', last_observed_balance: '1000' },
            { ...fx.account1, id: 3, name: 'Mismatch', balance: '1000', last_observed_at: '2026-08-30T00:00:00Z', last_observed_source: 'manual', last_observed_balance: '1100' },
            { ...fx.account1, id: 4, name: 'Moved', balance: '850', last_observed_at: now, last_observed_source: 'pdf', last_observed_balance: '900' },
            { ...fx.account1, id: 5, name: 'Card', account_type: 'credit_card', balance: '-100', last_observed_at: now, last_observed_source: 'manual', last_observed_balance: '-120' },
          ],
          total: 5,
        }),
      ),
    )
    renderPage(<AccountsPage />)
    const row = async (name: string) => (await screen.findByRole('link', { name })).closest('tr') as HTMLElement
    expect(await row('Today')).toHaveTextContent('Reported just now by you')
    expect(await row('Matched')).toHaveTextContent(/You reported 1,000\.00 USD for Aug 30/)
    expect(await row('Mismatch')).toHaveTextContent(/You reported 1,100\.00 USD for Aug 30/)
    expect(await row('Mismatch')).not.toHaveTextContent(/Reported Aug 30/)
    expect(await row('Moved')).toHaveTextContent(/Your statement showed 900\.00 USD just now/)
    expect(await row('Card')).toHaveTextContent(/You reported -120\.00 USD just now/)
  })

  // #530: a partial balance names the holding missing a price, and Set price
  // opens pre-filled with it so the user only types the price.
  it('names the unpriced holding and pre-fills Set price with it', async () => {
    const vti = { id: 7, symbol: 'VTI', kind: 'equity' as const, display_name: null, quote_currency_asset_id: 1 }
    let posted: { assetID: string; body: unknown } | null = null
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [{
            ...fx.account1, id: 2, name: 'Brokerage', account_type: 'investment',
            balance: '50.000000000000000000', balance_complete: false,
            unpriced_assets: [{ asset_id: 7, symbol: 'VTI', kind: 'equity' }],
          }],
          total: 1,
        })),
      http.get('/api/v1/assets', () => HttpResponse.json({ data: [fx.assetUSD, vti], total: 2 })),
      http.post('/api/v1/assets/:id/prices', async ({ params, request }) => {
        posted = { assetID: String(params.id), body: await request.json() }
        return HttpResponse.json({ data: { id: 1, asset_id: 7, quote_asset_id: 1, price: '250', as_of: '2026-10-20', source: 'manual' } }, { status: 201 })
      }),
    )
    renderPage(<AccountsPage />)
    expect(await screen.findByText('Needs a price:')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Set price for VTI' }))

    const dialog = await screen.findByRole('dialog', { name: 'Set price for VTI' })
    expect(within(dialog).getByPlaceholderText('e.g. MYFUND')).toHaveValue('VTI')
    const priceInput = within(dialog).getByPlaceholderText('100.00')
    expect(priceInput).toHaveFocus()
    fireEvent.change(priceInput, { target: { value: '250' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Set price' }))
    await waitFor(() => expect(posted?.assetID).toBe('7'))
    expect(posted!.body).toMatchObject({ price: '250' })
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
    expect(summary).toHaveTextContent('Assets24,292.30 USD')
    expect(summary).toHaveTextContent('Liabilities-12,421.70 USD')
    expect(summary).toHaveTextContent('Net worth11,870.60 USD')
    expect(screen.getByLabelText('Cash total')).toHaveTextContent(/^23,092\.30 USD$/)
    expect(screen.getByLabelText('Credit cards total')).toHaveTextContent(/^-12,321\.70 USD$/)
    expect(screen.getByLabelText('Loans total')).toHaveTextContent(/^-100\.00 USD$/)
    const row = (name: string) => screen.getByRole('link', { name }).closest('tr')
    expect(row('Visa')).toHaveTextContent('-12,341.70 USD')
    expect(row('Loan')).toHaveTextContent('-100.00 USD')
    expect(row('Overpaid')).toHaveTextContent('20.00 USD credit')
    expect(row('Paid off')).toContainElement(screen.getByText('0.00 USD'))
    expect(row('Overdraft')).toHaveTextContent('-30.00 USD')
    expect(screen.getByLabelText('Investments total')).toHaveTextContent('1,200.00 USD')
    expect(within(screen.getByRole('rowgroup', { name: 'Cash' })).getByText('Rainy day')).toBeTruthy()
    expect(screen.getByText('Inactive')).toBeTruthy()
    expect(await screen.findAllByText('Chase')).not.toHaveLength(0)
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
    expect(screen.getByLabelText('Cash total')).toHaveTextContent('1,234.56 USD')
    expect(screen.getByLabelText('Cash total')).toHaveTextContent('5.00 EUR')
    expect(screen.getByLabelText('Credit cards total')).toHaveTextContent('-100.00 USD')
    expect(screen.getByLabelText('Credit cards total')).toHaveTextContent('-20.00 EUR')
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
    expect(screen.queryByRole('columnheader', { name: 'Last 4' })).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'Sync' })).toBeNull()
    // Every row action names its account.
    expect(screen.getAllByRole('button', { name: 'Edit QAM Card' }).length).toBeGreaterThan(0)

    let deleted = false
    server.use(http.delete('/api/v1/accounts/:id', () => { deleted = true; return new HttpResponse(null, { status: 204 }) }))
    const confirm = window.confirm
    window.confirm = () => true
    try {
      fireEvent.click(screen.getAllByRole('button', { name: 'Edit QAM Card' })[0])
      const dialog = await screen.findByRole('dialog')
      fireEvent.click(within(dialog).getByRole('button', { name: 'Delete account' }))
      await waitFor(() => expect(deleted).toBe(true))
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    } finally {
      window.confirm = confirm
    }
  })

  it('keeps Last 4 and Sync when some account has them', async () => {
    server.use(
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({
          data: [{ ...fx.account1, plaid_item_id: 'item-1', last_sync_status: 'ok', last_synced_at: new Date().toISOString() }],
          total: 1,
        })),
    )
    renderPage(<AccountsPage />)
    expect(await screen.findByRole('columnheader', { name: 'Last 4' })).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: 'Sync' })).toBeTruthy()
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
    const one = await screen.findByRole('link', { name: /needs attention.*Difference of 20\.37 USD.*review in Reconciliation/ })
    expect(one).toHaveAttribute('href', '/accounts/1/reconciliation')
    expect(one).not.toHaveAttribute('title')
    expect(one.className).toContain('min-h-10')
    expect(screen.getByRole('link', { name: /3 balances differ/ })).toHaveAttribute('href', '/accounts/2/reconciliation')
    expect(screen.getByRole('link', { name: /Review the reported balance/ })).toHaveAttribute('href', '/accounts/3/reconciliation')
    expect(screen.getAllByRole('link', { name: /needs attention/ })).toHaveLength(3)
  })
})
