import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { account1 } from '../../test/fixtures'
import { server } from '../../test/server'
import type { LoanView } from '../../types/loan'
import { LoanPanel } from './LoanPanel'

const view: LoanView = {
  account_id: 1,
  currency: 'USD',
  as_of: '2026-12-29',
  balance: '-300000',
  principal: '300000',
  current_terms: { rate: '6', rate_type: 'fixed', principal_and_interest: '2398.20', escrow: '500', matures_on: '2057-01-01' },
  next_payment_on: '2027-01-01',
  terms_history: [{ effective_on: '2026-12-01', terms: { rate: '6', escrow: '500' }, changed: ['rate', 'escrow'] }],
  term_rows: [{ id: 4, effective_on: '2026-12-01', source: 'statement', rate: '6', escrow: '500' }],
  payments: [
    { id: 11, date: '2026-12-15', total: '2898.20', principal: '498.20', interest: '2000', escrow: '400', fees: '0', unapplied: '0', source: 'statement' },
    { id: 12, date: '2026-12-20', total: '600', principal: '0', interest: '0', escrow: '100', fees: '500', unapplied: '0', source: 'statement' },
  ],
  projection: {
    payoff_date: '2057-01-01',
    estimated: true,
    remaining_interest: '123456.78',
    total_months: 360,
    schedule: [
      { date: '2027-01-01', rate: '6', payment: '2398.20', interest: '1500', principal: '898.20', balance: '299101.80' },
      { date: '2027-02-01', rate: '6', payment: '2398.20', interest: '1495.51', principal: '902.69', balance: '298199.11' },
    ],
  },
  balance_history: [{ date: '2026-12-01', principal: '300500' }],
}

describe('LoanPanel', () => {
  it('shows terms, payoff, payment history with yearly totals and the manual payment hint', async () => {
    server.use(http.get('/api/v1/accounts/1/loan', () => HttpResponse.json({ data: view })))
    const { container } = render(<LoanPanel account={{ ...account1, id: 1, account_type: 'loan' }} version={0} />)
    expect(await screen.findByLabelText('Loan summary')).toBeTruthy()
    expect(screen.getAllByText('6% fixed').length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Estimated/).length).toBeGreaterThan(0)
    expect(screen.getByText('Payment history')).toBeTruthy()
    expect(screen.getByText('2026 total')).toBeTruthy()
    expect(container.textContent).toContain('$2,898.20')
    expect(container.textContent).toContain('$500.00')
    fireEvent.click(screen.getByText('Add term'))
    expect(screen.getByText('Principal and interest only — not taxes, insurance or escrow.')).toBeTruthy()
    fireEvent.click(screen.getByText('Add payment'))
    expect(screen.getByText('Save payment')).toBeTruthy()
  })

  it('shows dashes for an empty loan account and Paid off only for a loan that had debt', async () => {
    const empty: LoanView = {
      ...view, balance: '0', principal: '0', current_terms: {}, payments: [], balance_history: [],
      projection: { remaining_interest: '0', total_months: 0 },
    }
    server.use(http.get('/api/v1/accounts/1/loan', () => HttpResponse.json({ data: empty })))
    const { unmount } = render(<LoanPanel account={{ ...account1, id: 1, account_type: 'loan' }} version={0} />)
    expect(await screen.findByLabelText('Loan summary')).toBeTruthy()
    expect(screen.queryByText('Paid off')).not.toBeInTheDocument()
    for (const label of ['Payoff date', 'Remaining interest']) {
      const value = screen.getByText(label).parentElement?.textContent ?? ''
      expect(value).toContain('—')
    }
    unmount()

    const paid: LoanView = {
      ...empty, balance: '0', principal: '0', balance_history: [{ date: '2026-01-01', principal: '1000' }, { date: '2026-02-01', principal: '0' }],
      projection: { paid_off: true, remaining_interest: '0', total_months: 0 },
    }
    server.use(http.get('/api/v1/accounts/1/loan', () => HttpResponse.json({ data: paid })))
    render(<LoanPanel account={{ ...account1, id: 1, account_type: 'loan' }} version={0} />)
    expect(await screen.findByText('Paid off')).toBeInTheDocument()
  })

  it('posts a hand-entered payment with its principal', async () => {
    let sent: unknown
    server.use(http.get('/api/v1/accounts/1/loan', () => HttpResponse.json({ data: view })))
    server.use(http.post('/api/v1/accounts/1/loan/payments', async ({ request }) => {
      sent = await request.json()
      return HttpResponse.json({ data: { id: 99, date: '2026-11-15', principal: '500', interest: '1500' } })
    }))
    render(<LoanPanel account={{ ...account1, id: 1, account_type: 'loan' }} version={0} />)
    fireEvent.click(await screen.findByText('Add payment'))
    fireEvent.change(screen.getByLabelText('Payment date'), { target: { value: '2026-11-15' } })
    fireEvent.change(screen.getByLabelText('Principal'), { target: { value: '500' } })
    fireEvent.change(screen.getByLabelText('Interest'), { target: { value: '1500' } })
    fireEvent.click(screen.getByText('Save payment'))
    await waitFor(() => expect(sent).toEqual({
      date: '2026-11-15', total: null, principal: '500', interest: '1500', escrow: null, fees: null, unapplied: null,
    }))
  })
})
