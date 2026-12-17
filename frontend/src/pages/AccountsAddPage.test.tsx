import { beforeEach, describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import { server } from '../test/server'
import { loadPendingLink } from '../lib/plaidOAuth'
import { AccountsAddPage } from './AccountsAddPage'

const link = vi.hoisted(() => ({
  result: 'success' as 'success' | 'cancel' | 'error' | 'load failure',
  opened: [] as string[],
}))
vi.mock('react-plaid-link', () => ({
  usePlaidLink: ({ token, onSuccess, onExit }: {
    token: string
    onSuccess: (t: string) => void
    onExit: (error: unknown) => void
  }) => ({
    ready: link.result !== 'load failure',
    error: link.result === 'load failure' ? new Error('load') : null,
    open: () => {
      link.opened.push(token)
      if (link.result === 'success') onSuccess('public-sandbox-token')
      else onExit(link.result === 'cancel' ? null : { error_code: 'INSTITUTION_DOWN', display_message: 'Bank offline' })
    },
  }),
}))

const API = '/api/v1'
function connect() {
  fireEvent.click(screen.getByRole('button', { name: 'Connect an institution' }))
}

describe('AccountsAddPage smoke', () => {
  beforeEach(() => {
    resetStores()
    window.sessionStorage.clear()
    link.result = 'success'
    link.opened = []
  })

  it('offers one Plaid entry and a manual option', async () => {
    renderPage(<AccountsAddPage />)
    await expectHealthySmoke()
    expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual([
      'Connect an institution',
      'Add manually',
    ])
  })

  it('opens Link on a successful token without a holder-name warning and keeps cancellation recovery', async () => {
    server.use(http.post(API + '/plaid/link/token', () =>
      HttpResponse.json({ data: { link_token: 'link-1', expiration: '2099-12-01T00:00:00Z' } })))
    link.result = 'cancel'
    renderPage(<AccountsAddPage />)
    connect()
    expect(await screen.findByLabelText('Account name')).toBeVisible()
    expect(link.opened).toEqual(['link-1'])
    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.queryByText(/holder names/i)).toBeNull()
  })

  it('opens Link directly and only starts investment-only Link on request after cancellation', async () => {
    const requests: unknown[] = []
    const writes = vi.fn()
    server.use(
      http.post(API + '/plaid/link/token', async ({ request }) => {
        requests.push(await request.json())
        return HttpResponse.json({ data: { link_token: 'link-' + requests.length, expiration: '2099-12-01T00:00:00Z', notice: 'Canadian banks aren’t available on this Plaid account yet.' } })
      }),
      http.post(API + '/accounts', writes),
      http.post(API + '/plaid/link/exchange', writes),
    )
    link.result = 'cancel'
    renderPage(<AccountsAddPage />)
    connect()
    expect(screen.queryByRole('searchbox')).toBeNull()
    expect(await screen.findByLabelText('Account name')).toBeVisible()
    // Link opens at once, so the scope notice must survive closing it.
    expect(screen.getByRole('status')).toHaveTextContent('Canadian banks aren’t available on this Plaid account yet.')
    expect(requests).toEqual([{ product: 'transactions' }])
    expect(link.opened).toEqual(['link-1'])
    expect(loadPendingLink()).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Retry with investments only' }))
    expect(await screen.findByLabelText('Account name')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    expect(screen.getByRole('button', { name: 'Connect an institution' })).toBeVisible()
    expect(link.opened).toEqual(['link-1', 'link-2'])
    expect(requests).toEqual([{ product: 'transactions' }, { product: 'investments' }])
    expect(writes).not.toHaveBeenCalled()
  })

  it.each(['error', 'load failure'] as const)('distinguishes Link %s from cancellation and can retry', async (result) => {
    link.result = result
    server.use(http.post(API + '/plaid/link/token', () =>
      HttpResponse.json({ data: { link_token: 'link-1', notice: 'Only transactions requested.' } })))
    renderPage(<AccountsAddPage />)
    connect()
    expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t connect through Plaid')
    expect(screen.getByText(result === 'error' ? 'Bank offline' : 'Plaid couldn’t load. Try again.')).toBeVisible()
    expect(screen.getByText('Only transactions requested.')).toBeVisible()
    expect(screen.queryByLabelText('Account name')).toBeNull()
    expect(loadPendingLink()).toBeNull()
    link.result = 'cancel'
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByLabelText('Account name')).toBeVisible()
  })

  it('allows investment-only retry after a token error', async () => {
    const requests: unknown[] = []
    server.use(http.post(API + '/plaid/link/token', async ({ request }) => {
      requests.push(await request.json())
      return HttpResponse.json({ error: 'Plaid error: INVALID_PRODUCT\nPlaid request ID: LastRequest' }, { status: 502 })
    }))
    renderPage(<AccountsAddPage />)
    connect()
    expect(await screen.findByText(/Plaid error: INVALID_PRODUCT/)).toHaveTextContent('Plaid request ID: LastRequest')
    fireEvent.click(screen.getByRole('button', { name: 'Retry with investments only' }))
    await screen.findByRole('alert')
    expect(requests).toEqual([{ product: 'transactions' }, { product: 'investments' }])
    expect(link.opened).toEqual([])
  })

  it('resumes the sync for the linked item instead of re-linking when sync fails', async () => {
    let tokenCalls = 0
    let exchangeCalls = 0
    let syncAttempts = 0
    server.use(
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
    connect()
    expect(await screen.findByRole('button', { name: 'Retry import' })).toBeVisible()
    expect(screen.queryByRole('button', { name: /investments only/ })).toBeNull()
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
