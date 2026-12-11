import { beforeEach, describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import { server } from '../test/server'
import { AccountsAddPage } from './AccountsAddPage'

// Simulate Plaid Link completing instantly: open() reports success.
vi.mock('react-plaid-link', () => ({
  usePlaidLink: ({ onSuccess }: { onSuccess: (t: string) => void }) => ({
    ready: true,
    open: () => onSuccess('public-sandbox-token'),
  }),
}))

const API = '/api/v1'
const bank = { id: 'ins_bank', name: 'Platypus Bank', products: ['transactions'] }

describe('AccountsAddPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('offers one Plaid entry and a manual option', async () => {
    renderPage(<AccountsAddPage />)
    await expectHealthySmoke()
    expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual([
      'Connect an institution',
      'Add manually',
    ])
  })

  it('distinguishes Coinbase One Card and same-name results by institution ID', async () => {
    let selection: unknown
    server.use(
      http.post(`${API}/plaid/institutions/search`, async ({ request }) => {
        expect(await request.json()).toEqual({ query: 'Coinbase' })
        return HttpResponse.json({ data: [
          { id: 'ins_crypto', name: 'Coinbase Crypto', products: ['transactions', 'investments'] },
          { id: 'ins_card', name: 'Coinbase One Card', products: ['transactions'] },
          { id: 'ins_other', name: 'Coinbase One Card', products: ['investments'] },
        ] })
      }),
      http.post(`${API}/plaid/link/token`, async ({ request }) => {
        selection = await request.json()
        return HttpResponse.json({ error: 'Plaid error: INVALID_PRODUCT\nPlaid request ID: LastRequest' }, { status: 502 })
      }),
    )
    renderPage(<AccountsAddPage />)
    searchFor('Coinbase')
    const card = await screen.findByRole('button', { name: 'Coinbase One Card Bank and card transactions' })
    expect(screen.getByRole('button', { name: 'Coinbase One Card Investment holdings' })).toBeVisible()
    fireEvent.click(card)
    expect(await screen.findByText(/Plaid error: INVALID_PRODUCT/)).toHaveTextContent('Plaid request ID: LastRequest')
    expect(selection).toEqual({ institution_id: 'ins_card' })
  })

  it('lets the user search again after a directory error or empty result', async () => {
    server.use(
      http.post(`${API}/plaid/institutions/search`, async ({ request }) => {
        const { query } = await request.json() as { query: string }
        if (query === 'unknown') return HttpResponse.json({ data: [] })
        if (query === 'error') return HttpResponse.json({ error: 'Plaid couldn’t search for institutions.' }, { status: 502 })
        return HttpResponse.json({ data: [bank] })
      }),
    )
    renderPage(<AccountsAddPage />)
    searchFor('error')
    expect(await screen.findByRole('alert')).toHaveTextContent('Plaid couldn’t search for institutions.')
    const input = screen.getByLabelText('Institution name')
    fireEvent.change(input, { target: { value: 'unknown' } })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    expect(await screen.findByRole('status')).toHaveTextContent('No matches.')
    fireEvent.change(input, { target: { value: 'Platypus' } })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    expect(await screen.findByRole('button', { name: /platypus bank/i })).toBeVisible()
  })

  it('resumes the sync for the linked item instead of re-linking when sync fails', async () => {
    let tokenCalls = 0
    let exchangeCalls = 0
    let syncAttempts = 0
    server.use(
      http.post(`${API}/plaid/institutions/search`, () => HttpResponse.json({ data: [bank] })),
      http.post(`${API}/plaid/link/token`, () => {
        tokenCalls++
        return HttpResponse.json({ data: { link_token: 'link-sandbox-1' } })
      }),
      http.post(`${API}/plaid/link/exchange`, () => {
        exchangeCalls++
        return HttpResponse.json({ data: { item_id: 'item-1' } })
      }),
      http.post(`${API}/plaid/items/item-1/sync`, () => {
        syncAttempts++
        return syncAttempts === 1
          ? HttpResponse.json({ error: 'Plaid is slow', code: 'PLAID_ERROR' }, { status: 502 })
          : HttpResponse.json({ data: {} })
      }),
    )
    renderPage(<AccountsAddPage />)
    searchFor('Platypus')
    fireEvent.click(await screen.findByRole('button', { name: /platypus bank/i }))

    expect(await screen.findByText(/connected, but the import didn’t finish/i)).toBeTruthy()
    expect(screen.getByRole('link', { name: /go to accounts/i })).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: /retry import/i }))
    await waitFor(() => expect(syncAttempts).toBe(2))
    expect(tokenCalls).toBe(1)
    expect(exchangeCalls).toBe(1)
  })

  // #520: the manual form speaks plain language and Enter submits it.
  it('manual form uses plain labels, takes a card balance as the amount owed, and submits on Enter', async () => {
    let body: Record<string, unknown> | null = null
    server.use(
      http.post(`${API}/accounts`, async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>
        return HttpResponse.json({ data: { id: 9, name: body.name } }, { status: 201 })
      }),
    )
    renderPage(<AccountsAddPage />)
    fireEvent.click(screen.getByRole('button', { name: /^add manually$/i }))

    expect(screen.queryByText(/slug/i)).toBeNull()
    expect(screen.getByRole('option', { name: 'Credit card' })).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'credit_card' } })
    // #667: a card's balance is entered as the statement shows it, the
    // amount owed, and stored negative.
    expect(screen.queryByText(/negative number/i)).toBeNull()
    const owed = screen.getByLabelText('Amount owed (optional)')

    fireEvent.change(screen.getByLabelText('Account name'), { target: { value: 'Visa' } })
    fireEvent.change(screen.getByLabelText('Institution'), { target: { value: 'Chase' } })
    fireEvent.change(owed, { target: { value: '-20' } })
    expect(screen.getByText(/In credit by/)).toHaveTextContent('20.00 USD')
    fireEvent.change(owed, { target: { value: '1,250.50' } })
    expect(screen.getByText(/You owe/)).toHaveTextContent('You owe 1,250.50 USD.')
    fireEvent.submit(screen.getByLabelText('Account name').closest('form')!)

    await waitFor(() => expect(body).not.toBeNull())
    expect(body).toMatchObject({ name: 'Visa', institution_slug: 'Chase', account_type: 'credit_card', balance: '-1250.5' })
  })

  it('rejects a non-numeric balance with a clear message', async () => {
    renderPage(<AccountsAddPage />)
    fireEvent.click(screen.getByRole('button', { name: /^add manually$/i }))
    fireEvent.change(screen.getByLabelText('Account name'), { target: { value: 'Cash' } })
    fireEvent.change(screen.getByLabelText('Institution'), { target: { value: 'Wallet' } })
    fireEvent.change(screen.getByLabelText('Current balance (optional)'), { target: { value: 'abc' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create account' }))
    expect((await screen.findByRole('alert')).textContent).toMatch(/as a number/i)
  })
})

function searchFor(name: string) {
  fireEvent.click(screen.getByRole('button', { name: 'Connect an institution' }))
  fireEvent.change(screen.getByLabelText('Institution name'), { target: { value: name } })
  fireEvent.click(screen.getByRole('button', { name: 'Search' }))
}
