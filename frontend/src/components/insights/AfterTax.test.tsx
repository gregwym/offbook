import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { server } from '../../test/server'
import { renderPage, resetStores, setHouseholdScope } from '../../test/testUtils'
import * as fx from '../../test/fixtures'
import type { AfterTaxSummary } from '../../types/dashboard'
import type { Account } from '../../types/account'
import { InsightsPage } from '../../pages/InsightsPage'
import { AccountFormModal } from '../accounts/AccountFormModal'

beforeEach(() => { vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 9, 30, 12) }) })
afterEach(() => { vi.useRealTimers() })

const rateSummary: AfterTaxSummary = {
  currency: 'USD',
  net_worth: '11600',
  estimated_tax: '610',
  after_tax: '10990',
  needs_rates: false,
  complete: true,
  long_term_rate: '20',
  short_term_rate: '35',
  long_term_gain: '2000',
  short_term_gain: '600',
  unused_loss: '0',
  taxed_long_term_gain: '2000',
  taxed_short_term_gain: '600',
  taxed_withdrawal_value: '0',
  holdings: [
    { account_id: 1, account_name: 'Broker', asset_id: 2, symbol: 'PLONG', account_type: 'investment', tax_treatment: 'taxable', quantity: '1', value: '8000', cost: '5000', gain: '3000', term: 'long' },
    { account_id: 1, account_name: 'Broker', asset_id: 3, symbol: 'PLOSS', account_type: 'investment', tax_treatment: 'taxable', quantity: '1', value: '500', cost: '1500', gain: '-1000', term: 'long' },
    { account_id: 1, account_name: 'Broker', asset_id: 4, symbol: 'PSHORT', account_type: 'investment', tax_treatment: 'taxable', quantity: '1', value: '1600', cost: '1000', gain: '600', term: 'short' },
  ],
  unknown_cost: [],
}

function summaryWith(after: AfterTaxSummary) {
  return http.get('*/dashboard/summary', () => HttpResponse.json({ data: { ...fx.dashboardSummary, after_tax: after } }))
}

const pick = (period: string) => {
  fireEvent.click(screen.getByRole('button', { name: /^Analysis period: / }))
  fireEvent.click(within(screen.getByRole('dialog', { name: 'Analysis period' })).getByRole('button', { name: period }))
}

describe('After tax (#1261)', () => {
  beforeEach(() => resetStores())

  it('shows After tax under the headline and a separate detail sheet', async () => {
    server.use(summaryWith(rateSummary))
    renderPage(<InsightsPage />)
    const row = await screen.findByRole('button', { name: /After tax/ })
    expect(row).toHaveTextContent('$10,990')
    fireEvent.click(row)
    const sheet = await screen.findByRole('dialog', { name: 'After tax' })
    expect(sheet).toHaveTextContent('Estimate, as if you sold everything today.')
    expect(sheet).toHaveTextContent('$10,990')
    expect(sheet).toHaveTextContent('Long-term net gain')
    expect(sheet).toHaveTextContent('PSHORT')
    expect(within(sheet).getByLabelText('Long-term gains')).toHaveValue('20')
    expect(within(sheet).getByLabelText('Short-term gains and income')).toHaveValue('35')
  })

  it('shows Set tax rates when missing and updates the line after saving', async () => {
    let saved = false
    const bodies: unknown[] = []
    server.use(
      http.get('*/dashboard/summary', () => HttpResponse.json({
        data: { ...fx.dashboardSummary, after_tax: saved ? rateSummary : { ...rateSummary, needs_rates: true, estimated_tax: undefined, after_tax: undefined, long_term_rate: undefined, short_term_rate: undefined } },
      })),
      http.patch('*/me/settings', async ({ request }) => {
        bodies.push(await request.json())
        saved = true
        return HttpResponse.json({ data: { user_id: 1, auto_price_refresh: false, classification_preferences: '', long_term_tax_rate: '20', short_term_tax_rate: '35' } })
      }),
    )
    renderPage(<InsightsPage />)
    const row = await screen.findByRole('button', { name: /After tax/ })
    expect(row).toHaveTextContent('Set tax rates')
    fireEvent.click(row)
    const sheet = await screen.findByRole('dialog', { name: 'After tax' })
    fireEvent.change(within(sheet).getByLabelText('Long-term gains'), { target: { value: '20' } })
    fireEvent.change(within(sheet).getByLabelText('Short-term gains and income'), { target: { value: '35' } })
    fireEvent.click(within(sheet).getByRole('button', { name: 'Save tax rates' }))
    await waitFor(() => expect(bodies).toEqual([{ long_term_tax_rate: '20', short_term_tax_rate: '35' }]))
    await waitFor(() => expect(screen.getByRole('button', { name: /After tax/ })).toHaveTextContent('$10,990'))
  })

  it('rejects a rate outside 0–100 and clears both rates back to Set tax rates', async () => {
    let cleared = false
    const bodies: unknown[] = []
    server.use(
      http.get('*/dashboard/summary', () => HttpResponse.json({
        data: {
          ...fx.dashboardSummary,
          after_tax: cleared ? { ...rateSummary, needs_rates: true, estimated_tax: undefined, after_tax: undefined, long_term_rate: undefined, short_term_rate: undefined } : rateSummary,
        },
      })),
      http.patch('*/me/settings', async ({ request }) => {
        bodies.push(await request.json())
        cleared = true
        return HttpResponse.json({ data: { user_id: 1, auto_price_refresh: false, classification_preferences: '' } })
      }),
    )
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /After tax/ }))
    const sheet = await screen.findByRole('dialog', { name: 'After tax' })
    fireEvent.change(within(sheet).getByLabelText('Long-term gains'), { target: { value: '150' } })
    fireEvent.click(within(sheet).getByRole('button', { name: 'Save tax rates' }))
    expect(within(sheet).getByRole('alert')).toHaveTextContent('Tax rates must be numbers between 0 and 100.')
    expect(bodies).toEqual([])
    fireEvent.change(within(sheet).getByLabelText('Long-term gains'), { target: { value: '' } })
    fireEvent.change(within(sheet).getByLabelText('Short-term gains and income'), { target: { value: '' } })
    fireEvent.click(within(sheet).getByRole('button', { name: 'Save tax rates' }))
    await waitFor(() => expect(bodies).toEqual([{ clear_long_term_tax_rate: true, clear_short_term_tax_rate: true }]))
    await waitFor(() => expect(screen.getByRole('button', { name: /After tax/ })).toHaveTextContent('Set tax rates'))
  })

  it('hides the line in a past period and in the household book', async () => {
    server.use(summaryWith(rateSummary))
    renderPage(<InsightsPage />)
    await screen.findByRole('button', { name: /After tax/ })
    pick('Last month')
    await waitFor(() => expect(screen.queryByRole('button', { name: /After tax/ })).not.toBeInTheDocument())
  })

  it('does not show a household after-tax line even if the payload has one', async () => {
    setHouseholdScope(1)
    server.use(summaryWith(rateSummary))
    renderPage(<InsightsPage />)
    await screen.findByRole('heading', { name: 'Net worth' })
    expect(screen.queryByRole('button', { name: /After tax/ })).not.toBeInTheDocument()
  })

  it('marks an unknown cost partial and opens the row to fill its total cost', async () => {
    let filled = false
    const patches: unknown[] = []
    server.use(
      http.get('*/dashboard/summary', () => HttpResponse.json({
        data: {
          ...fx.dashboardSummary,
          after_tax: filled ? rateSummary : {
            ...rateSummary, complete: false, estimated_tax: '0', after_tax: '1000', holdings: [],
            unknown_cost: [{ account_id: 1, account_name: 'Broker', asset_id: 2, symbol: 'PUNKNOWN', value: '1000', rows: [{ id: 9, date: '2026-02-02', description: 'Transfer in', amount: '5' }] }],
          },
        },
      })),
      http.get('*/transactions', () => HttpResponse.json({ data: [{ ...fx.transaction1, id: 9, account_id: 1, asset_id: 2, amount: '5', transaction_date: '2026-02-02', total_cost: null }], total: 1 })),
      http.patch('*/transactions/:id', async ({ request }) => {
        patches.push(await request.json())
        filled = true
        return HttpResponse.json({ data: { ...fx.transaction1, id: 9, total_cost: '400' } })
      }),
    )
    renderPage(<InsightsPage />)
    const row = await screen.findByRole('button', { name: /After tax/ })
    expect(row).toHaveTextContent('partial')
    fireEvent.click(row)
    const sheet = await screen.findByRole('dialog', { name: 'After tax' })
    fireEvent.click(within(sheet).getByRole('button', { name: /PUNKNOWN/ }))
    const edit = await screen.findByRole('dialog', { name: 'Edit details' })
    // The batch is a number of units, never that many dollars.
    expect(edit).toHaveTextContent('5.00 PUNKNOWN')
    expect(edit).not.toHaveTextContent('$5')
    fireEvent.change(within(edit).getByLabelText('Total cost'), { target: { value: '400' } })
    fireEvent.click(within(edit).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(patches).toEqual([{ total_cost: '400' }]))
  })

  it('lists several unpriced batches in units of the holding', async () => {
    server.use(summaryWith({
      ...rateSummary, complete: false, holdings: [],
      unknown_cost: [{
        account_id: 1, account_name: 'Wallet', asset_id: 2, symbol: 'BTC', value: '1000',
        rows: [
          { id: 9, date: '2026-02-02', description: 'Transfer in', amount: '0.5' },
          { id: 10, date: '2026-03-02', description: 'Transfer in', amount: '0.00012' },
        ],
      }],
    }))
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /After tax/ }))
    const sheet = await screen.findByRole('dialog', { name: 'After tax' })
    fireEvent.click(within(sheet).getByRole('button', { name: /BTC/ }))
    expect(within(sheet).getByRole('button', { name: /2026-02-02/ })).toHaveTextContent('0.5 BTC')
    expect(within(sheet).getByRole('button', { name: /2026-03-02/ })).toHaveTextContent('0.00012 BTC')
  })

  it('offers Tax only for investment accounts and saves the chosen treatment', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined)
    const account = { id: 1, name: 'Broker', institution_slug: 'fixture', account_type: 'investment', currency: 'USD', tax_treatment: 'taxed_on_withdrawal' } as Account
    renderPage(<AccountFormModal mode="edit" account={account} onClose={vi.fn()} onSubmit={onSubmit} />)
    const select = screen.getByLabelText(/^Tax/) as HTMLSelectElement
    expect(select.value).toBe('taxed_on_withdrawal')
    fireEvent.change(select, { target: { value: 'tax_free' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ tax_treatment: 'tax_free' })))

    cleanup()
    renderPage(<AccountFormModal mode="edit" account={{ ...account, account_type: 'checking' }} onClose={vi.fn()} onSubmit={vi.fn()} />)
    expect(screen.queryByLabelText('Tax')).not.toBeInTheDocument()
  })

  it('announces a failed account save as an alert', async () => {
    const onSubmit = vi.fn().mockRejectedValue(new Error('That did not finish. Please try again.'))
    const account = { id: 1, name: 'Broker', institution_slug: 'fixture', account_type: 'checking', currency: 'USD' } as Account
    renderPage(<AccountFormModal mode="edit" account={account} onClose={vi.fn()} onSubmit={onSubmit} />)
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('That did not finish. Please try again.')
  })
})
