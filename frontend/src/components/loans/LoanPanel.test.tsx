import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { emptyReadCache } from '../../lib/readCache'
import { account1 } from '../../test/fixtures'
import { server } from '../../test/server'
import type { LoanExtraSummary, LoanView } from '../../types/loan'
import { buildBalanceChartRows } from './loanChart'
import { LoanPanel } from './LoanPanel'

const loanAccount = { ...account1, id: 1, name: 'Mortgage', account_type: 'loan' as const }

const schedule = [
  { date: '2027-01-01', rate: '5.5', payment: '2600', interest: '1833.33', principal: '766.67', balance: '399233.33' },
  { date: '2027-02-01', rate: '5.5', payment: '2600', interest: '1830', principal: '770', balance: '398463.33' },
  { date: '2049-04-01', rate: '5.5', payment: '2600', interest: '11', principal: '2589', balance: '0' },
]

const payments = [
  { id: 11, date: '2026-12-01', total: '3240', principal: '763.17', interest: '1836.83', escrow: '640', fees: '0', unapplied: '0', source: 'statement' },
  { id: 10, date: '2026-11-02', total: '3240', principal: '759.69', interest: '1840.31', escrow: '640', fees: '0', unapplied: '0', source: 'statement' },
  { id: 9, date: '2026-10-15', total: '500', principal: '500', interest: '0', escrow: '0', fees: '0', unapplied: '0', source: 'manual' },
  { id: 8, date: '2026-09-01', total: '3240', principal: '750', interest: '1850', escrow: '640', fees: '0', unapplied: '0', source: 'statement' },
  { id: 7, date: '2026-08-01', total: '3240', principal: '740', interest: '1860', escrow: '640', fees: '0', unapplied: '0', source: 'statement' },
  { id: 6, date: '2025-05-01', total: '3240', principal: '600', interest: '2000', escrow: '640', fees: '0', unapplied: '0', source: 'statement' },
]

const view: LoanView = {
  account_id: 1,
  currency: 'USD',
  as_of: '2026-12-20',
  balance: '-400000',
  principal: '400000',
  current_terms: {
    rate: '5.5', rate_type: 'variable', rate_changes_on: '2031-10-01',
    principal_and_interest: '2600', escrow: '640', matures_on: '2049-04-01',
  },
  next_payment_on: '2027-01-01',
  terms_history: [{
    effective_on: '2026-12-01',
    terms: { rate: '5.5', rate_type: 'variable', rate_changes_on: '2031-10-01', principal_and_interest: '2600', escrow: '640', matures_on: '2049-04-01' },
    changed: ['rate', 'escrow'],
  }],
  term_rows: [{
    id: 4, effective_on: '2026-12-01', source: 'statement', rate: '5.5', rate_type: 'variable',
    principal_and_interest: '2600', escrow: '640', matures_on: '2049-04-01',
  }],
  payments,
  projection: {
    payoff_date: '2049-04-01',
    estimated: true,
    remaining_interest: '294348',
    total_months: 267,
    schedule,
  },
  balance_history: [
    { date: '2026-10-01', principal: '403553' },
    { date: '2026-11-01', principal: '402790' },
    { date: '2026-12-01', principal: '400000' },
  ],
}

function mockLoan(data: { current: LoanView }) {
  server.use(http.get('/api/v1/accounts/1/loan', () => HttpResponse.json({ data: data.current })))
}

function renderPanel(data: { current: LoanView } = { current: view }, version = 0) {
  mockLoan(data)
  return render(<MemoryRouter><LoanPanel account={loanAccount} version={version} /></MemoryRouter>)
}

// The expected dates keep the year only when it is not 2026, so every test runs on Dec 31, 2026.
beforeEach(() => { emptyReadCache(); vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 31, 12) }) })
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('loan overview', () => {
  it('shows the four figures with next payment parts adding up and variable/estimated notes', async () => {
    renderPanel()
    const summary = await screen.findByLabelText('Loan summary')
    expect(summary).toHaveTextContent('Next payment')
    expect(summary).toHaveTextContent('Jan 1, 2027')
    expect(summary).toHaveTextContent('$3,240.00')
    expect(summary.textContent).toContain('$766.67 principal')
    expect(summary.textContent).toContain('$1,833.33 interest')
    expect(summary.textContent).toContain('$640.00 escrow')
    expect(summary).toHaveTextContent('5.50%')
    expect(summary).toHaveTextContent('Variable')
    expect(summary.textContent).toMatch(/May change\s*Oct 1, 2031/)
    expect(summary).toHaveTextContent('Apr 2049')
    expect(summary).toHaveTextContent('Estimated')
    expect(summary).toHaveTextContent('Variable rate: estimate assumes the current rate')
    expect(summary).toHaveTextContent('$294,348.00')
    expect(summary).toHaveTextContent('Until payoff')
    expect(screen.queryByText('Remaining principal')).toBeNull()
    expect(screen.queryByText(/Balance today/)).toBeNull()
  })

  it('leaves escrow out when there is none', async () => {
    const noEscrow: LoanView = {
      ...view,
      current_terms: { ...view.current_terms, escrow: undefined },
      projection: {
        ...view.projection,
        schedule: [{ date: '2027-01-01', rate: '5.5', payment: '2600', interest: '1833.33', principal: '766.67', balance: '399233.33' }],
      },
    }
    renderPanel({ current: noEscrow })
    const summary = await screen.findByLabelText('Loan summary')
    expect(summary).toHaveTextContent('$2,600.00')
    expect(summary.textContent).toContain('$766.67 principal')
    expect(summary.textContent).toContain('$1,833.33 interest')
    expect(summary.textContent).not.toMatch(/escrow/i)
  })

  it('shows the year total and latest three payments, expands all with yearly totals, and hides empty fee columns', async () => {
    renderPanel()
    const card = await screen.findByRole('region', { name: 'Payments' })
    expect(within(card).getByText('2026 so far')).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: 'Payment on 2026-12-01' })).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: 'Payment on 2026-11-02' })).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: 'Payment on 2026-10-15' })).toBeInTheDocument()
    expect(within(card).queryByRole('button', { name: 'Payment on 2026-09-01' })).toBeNull()
    expect(within(card).queryByRole('columnheader', { name: 'Fees' })).toBeNull()
    expect(within(card).queryByRole('columnheader', { name: 'Unapplied' })).toBeNull()
    expect(within(card).getByText('$13,460.00')).toBeInTheDocument()

    const toggle = within(card).getByRole('button', { name: 'Show all 6 payments' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(toggle)
    const close = within(card).getByRole('button', { name: 'Show fewer of 6 payments' })
    expect(close).toHaveAttribute('aria-expanded', 'true')
    expect(within(card).getByRole('button', { name: 'Payment on 2026-09-01' })).toBeInTheDocument()
    expect(within(card).getByText('2025 total')).toBeInTheDocument()
    expect(within(card).getByRole('row', { name: /2025 total/ })).toHaveTextContent('$3,240.00')
    fireEvent.click(close)
    expect(within(card).queryByRole('button', { name: 'Payment on 2026-09-01' })).toBeNull()
  })

  it('shows fees and unapplied columns only when a payment has them', async () => {
    const withFees: LoanView = {
      ...view,
      payments: view.payments.map((p, i) => i === 0 ? { ...p, fees: '25', unapplied: '0' } : p),
    }
    renderPanel({ current: withFees })
    const card = await screen.findByRole('region', { name: 'Payments' })
    expect(within(card).getByRole('columnheader', { name: 'Fees' })).toBeInTheDocument()
    expect(within(card).queryByRole('columnheader', { name: 'Unapplied' })).toBeNull()
  })

  it('opens payment details before edit and delete, and updates this year total and next payment after edits', async () => {
    const data = { current: view }
    let sent: unknown
    server.use(http.patch('/api/v1/accounts/1/loan/payments/11', async ({ request }) => {
      sent = await request.json()
      data.current = {
        ...view,
        payments: view.payments.map((p) => p.id === 11 ? { ...p, total: '3300', principal: '700', interest: '1960', escrow: '640' } : p),
        projection: { ...view.projection, schedule: [{ ...schedule[0], payment: '2660', principal: '700', interest: '1960', balance: '399300' }, ...schedule.slice(1)] },
      }
      return HttpResponse.json({ data: data.current.payments[0] })
    }))
    renderPanel(data)
    const card = await screen.findByRole('region', { name: 'Payments' })
    expect(within(card).queryByRole('button', { name: 'Edit payment' })).toBeNull()
    expect(within(card).queryByRole('button', { name: 'Delete payment' })).toBeNull()
    fireEvent.click(within(card).getByRole('button', { name: 'Payment on 2026-12-01' }))
    expect(within(card).getByRole('button', { name: 'Edit payment' })).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: 'Delete payment' })).toBeInTheDocument()
    fireEvent.click(within(card).getByRole('button', { name: 'Edit payment' }))
    fireEvent.change(screen.getByLabelText('Principal'), { target: { value: '700' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save payment' }))
    await waitFor(() => expect(sent).toMatchObject({ principal: '700' }))
    await within(card).findByText('$3,300.00')
    expect(within(card).getByRole('row', { name: /2026 so far/ })).toHaveTextContent('$3,449.69')
    const summary = screen.getByLabelText('Loan summary')
    await waitFor(() => expect(summary).toHaveTextContent('$3,300.00'))
    expect(summary.textContent).toContain('$700.00 principal')
    expect(summary.textContent).toContain('$1,960.00 interest')
  })

  it('adds and deletes a payment, falling back to the latest year with payments', async () => {
    const oneYear: LoanView = { ...view, payments: [payments[0], payments[5]] }
    const data = { current: oneYear }
    let posted: unknown
    server.use(
      http.post('/api/v1/accounts/1/loan/payments', async ({ request }) => {
        posted = await request.json()
        return HttpResponse.json({ data: { id: 99, date: '2026-11-15', principal: '500', interest: '1500' } })
      }),
      http.delete('/api/v1/accounts/1/loan/payments/11', () => {
        data.current = { ...oneYear, payments: [payments[5]] }
        return new HttpResponse(null, { status: 204 })
      }),
    )
    renderPanel(data)
    fireEvent.click(await screen.findByRole('button', { name: 'Add payment' }))
    fireEvent.change(screen.getByLabelText('Payment date'), { target: { value: '2026-11-15' } })
    fireEvent.change(screen.getByLabelText('Principal'), { target: { value: '500' } })
    fireEvent.change(screen.getByLabelText('Interest'), { target: { value: '1500' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save payment' }))
    await waitFor(() => expect(posted).toEqual({
      date: '2026-11-15', total: null, principal: '500', interest: '1500', escrow: null, fees: null, unapplied: null,
    }))

    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const card = screen.getByRole('region', { name: 'Payments' })
    fireEvent.click(within(card).getByRole('button', { name: 'Payment on 2026-12-01' }))
    fireEvent.click(within(card).getByRole('button', { name: 'Delete payment' }))
    await within(card).findByText('2025 total')
    expect(within(card).queryByRole('button', { name: 'Payment on 2026-12-01' })).toBeNull()
  })

  it('uses the most recent year with payments when this year has none', async () => {
    renderPanel({ current: { ...view, payments: [payments[5]] } })
    const card = await screen.findByRole('region', { name: 'Payments' })
    expect(within(card).getByText('2025 total')).toBeInTheDocument()
    const summary = screen.getByLabelText('Loan summary')
    expect(summary).toBeInTheDocument()
  })

  it('keeps schedule and terms folded, then expands human-readable terms and the yearly schedule', async () => {
    const data = { current: view }
    let deleted = false
    let sentTerm: unknown
    server.use(
      http.post('/api/v1/accounts/1/loan/terms', async ({ request }) => {
        sentTerm = await request.json()
        return HttpResponse.json({ data: { id: 8, effective_on: '2026-12-10' } })
      }),
      http.delete('/api/v1/accounts/1/loan/terms/4', () => {
        deleted = true
        data.current = { ...view, term_rows: [], terms_history: [] }
        return new HttpResponse(null, { status: 204 })
      }),
    )
    renderPanel(data)
    const scheduleButton = await screen.findByRole('button', { name: /^Payment schedule/ })
    expect(scheduleButton).toHaveAttribute('aria-expanded', 'false')
    expect(scheduleButton).toHaveTextContent('2027–2049')
    expect(screen.queryByText(/Open a year to see each month/)).toBeNull()

    const termsButton = screen.getByRole('button', { name: /^Loan terms/ })
    expect(termsButton).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByRole('button', { name: 'Add term' })).toBeNull()
    fireEvent.click(termsButton)
    expect(termsButton).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByRole('heading', { name: 'Current terms' })).toBeInTheDocument()
    expect(screen.getAllByText('Interest rate').length).toBeGreaterThan(0)
    expect(screen.getAllByText('5.50%').length).toBeGreaterThan(0)
    expect(screen.queryByText(/rate_type/)).toBeNull()
    expect(screen.queryByText(/matures on/)).toBeNull()
    expect(screen.getByRole('heading', { name: 'What changed' })).toBeInTheDocument()
    expect(screen.getAllByText(/Interest rate:/).length).toBeGreaterThan(0)
    expect(screen.getByText('Term records')).toBeInTheDocument()
    expect(screen.getByText('Statement')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Add term' }))
    expect(screen.getByText('Add a term')).toBeInTheDocument()
    expect(screen.getByText('Principal and interest only — not taxes, insurance or escrow.')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Effective date'), { target: { value: '2026-12-10' } })
    fireEvent.change(screen.getByLabelText('Interest rate (%)'), { target: { value: '5' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save term' }))
    await waitFor(() => expect(sentTerm).toMatchObject({ effective_on: '2026-12-10', rate: '5' }))

    vi.spyOn(window, 'confirm').mockReturnValue(true)
    fireEvent.click(screen.getByRole('button', { name: 'Delete term' }))
    await waitFor(() => expect(deleted).toBe(true))
    await waitFor(() => expect(screen.queryByText('Term records')).toBeNull())

    fireEvent.click(scheduleButton)
    expect(scheduleButton).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText(/Open a year to see each month/)).toBeInTheDocument()
    fireEvent.click(screen.getByText('2027', { selector: 'span' }))
    expect(screen.getByText('Feb 1, 2027')).toBeInTheDocument()
  })

  it('keeps every saved term editable even when history lists only real changes', async () => {
    const termRows = Array.from({ length: 12 }, (_, i) => {
      const month = String(i + 1).padStart(2, '0')
      return {
        id: 100 + i,
        effective_on: `2050-${month}-01`,
        source: 'statement',
        rate: '6',
        principal_and_interest: '2400',
        escrow: i >= 5 ? '750' : '600',
        matures_on: '2080-01-01',
        escrow_balance: String(1000 + i * 40),
      }
    })
    const shorterHistory: LoanView = {
      ...view,
      current_terms: {
        ...view.current_terms,
        rate: '6',
        rate_type: undefined,
        rate_changes_on: undefined,
        principal_and_interest: '2400',
        escrow: '750',
        matures_on: '2080-01-01',
        escrow_balance: '1440',
      },
      terms_history: [
        { effective_on: '2050-01-01', terms: { rate: '6', principal_and_interest: '2400', escrow: '600', matures_on: '2080-01-01', escrow_balance: '1000' }, changed: ['rate', 'principal_and_interest', 'escrow', 'matures_on', 'escrow_balance'] },
        { effective_on: '2050-06-01', terms: { rate: '6', principal_and_interest: '2400', escrow: '750', matures_on: '2080-01-01', escrow_balance: '1400' }, changed: ['escrow'] },
      ],
      term_rows: termRows,
    }
    renderPanel({ current: shorterHistory })
    fireEvent.click(await screen.findByRole('button', { name: /^Loan terms/ }))
    expect(screen.getByRole('heading', { name: 'What changed' })).toBeInTheDocument()
    expect(screen.getByText('Term records')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Edit term' })).toHaveLength(12)
    expect(screen.getAllByRole('button', { name: 'Delete term' })).toHaveLength(12)
  })

  it('shows a rejected term deletion in Loan terms and clears it after a successful retry', async () => {
    const data = { current: view }
    let attempts = 0
    server.use(http.delete('/api/v1/accounts/1/loan/terms/4', () => {
      attempts += 1
      if (attempts === 1) {
        return HttpResponse.json({ error: 'Could not delete this term.', code: 'TERM_DELETE_FAILED' }, { status: 400 })
      }
      data.current = { ...view, term_rows: [], terms_history: [] }
      return new HttpResponse(null, { status: 204 })
    }))
    renderPanel(data)
    fireEvent.click(await screen.findByRole('button', { name: /^Loan terms/ }))
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    fireEvent.click(screen.getByRole('button', { name: 'Delete term' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not delete this term.')
    expect(screen.getByRole('button', { name: 'Delete term' })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Delete term' }))
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(attempts).toBe(2)
  })

  it('shows a term save error only once while the form is open', async () => {
    server.use(http.patch('/api/v1/accounts/1/loan/terms/4', () =>
      HttpResponse.json({ error: 'Could not save this term.', code: 'TERM_SAVE_FAILED' }, { status: 400 })))
    renderPanel()
    fireEvent.click(await screen.findByRole('button', { name: /^Loan terms/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Edit term' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save term' }))
    expect(await screen.findByText('Could not save this term.')).toBeInTheDocument()
    expect(screen.getAllByRole('alert').filter((el) => el.textContent?.includes('Could not save this term.'))).toHaveLength(1)
  })

  it('shows the balance chart readable by pointer and keyboard and toggles extra payments', async () => {
    const data = { current: view }
    let sent: unknown
    let writes = 0
    const extra: LoanExtraSummary = {
      projection: {
        payoff_date: '2043-04-01', remaining_interest: '206742', total_months: 195,
        schedule: [
          { date: '2027-01-01', rate: '5.5', payment: '3100', interest: '1833.33', principal: '766.67', extra: '500', balance: '398733.33' },
          { date: '2027-02-01', rate: '5.5', payment: '3100', interest: '1827.53', principal: '772.47', extra: '500', balance: '397460.86' },
          { date: '2043-04-01', rate: '5.5', payment: '3100', interest: '14', principal: '2586', extra: '500', balance: '0' },
        ],
      },
      interest_saved: '87606',
      months_earlier: 72,
    }
    server.use(
      http.post('/api/v1/accounts/1/loan/projection', async ({ request }) => {
        sent = await request.json()
        return HttpResponse.json({ data: extra })
      }),
      http.all('/api/v1/accounts/1/loan/*', () => {
        writes++
        return HttpResponse.json({})
      }),
    )
    renderPanel(data)
    const toggle = await screen.findByRole('button', { name: 'Try extra payments' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByLabelText('Extra each month')).toBeNull()
    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText(/Nothing is saved/)).toBeInTheDocument()

    const monthly = screen.getByLabelText('Extra each month')
    fireEvent.change(monthly, { target: { value: '500' } })
    fireEvent.click(screen.getByRole('button', { name: 'Calculate' }))
    await waitFor(() => expect(sent).toEqual({ extra_monthly: '500' }))
    const result = await screen.findByText(/Paid off Apr 2043/)
    expect(result.textContent).toContain('6 yr 0 mo sooner')
    expect(result.textContent).toContain('saves $87,606.00')
    expect(writes).toBe(0)

    const rows = buildBalanceChartRows(view, extra).rows
    expect(rows.some((r) => r.actual != null)).toBe(true)
    expect(rows.some((r) => r.future != null)).toBe(true)
    expect(rows.some((r) => r.extra != null)).toBe(true)
    const slider = screen.getByRole('slider', { name: 'Balance until payoff' })
    const before = slider.getAttribute('aria-valuetext')
    fireEvent.keyDown(slider, { key: 'Home' })
    expect(slider.getAttribute('aria-valuetext')).toMatch(/Oct 1, 2026: balance \$403,553.00/)
    fireEvent.keyDown(slider, { key: 'ArrowRight' })
    expect(slider.getAttribute('aria-valuetext')).not.toBe(before)
    for (let i = 0; i < 3; i++) fireEvent.keyDown(slider, { key: 'ArrowRight' })
    expect(slider.getAttribute('aria-valuetext')).toContain('Jan 1, 2027: balance $399,233.33, with extra payments $398,733.33')

    fireEvent.change(monthly, { target: { value: '' } })
    expect(screen.queryByText(/Paid off Apr 2043/)).toBeNull()
    expect(slider.getAttribute('aria-valuetext')).not.toContain('with extra payments')
    expect(writes).toBe(0)
  })

  it('reveals one-time extra inputs when asked', async () => {
    renderPanel()
    fireEvent.click(await screen.findByRole('button', { name: 'Try extra payments' }))
    const once = screen.getByRole('button', { name: 'One-time payment' })
    expect(once).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByLabelText('One-time amount')).toBeNull()
    fireEvent.click(once)
    expect(once).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByLabelText('One-time extra on')).toBeInTheDocument()
    expect(screen.getByLabelText('One-time amount')).toBeInTheDocument()
  })
})

describe('loan overview states', () => {
  it('explains a missing interest rate, offers a fill button and no dashes', async () => {
    const missingRate: LoanView = {
      ...view,
      current_terms: { principal_and_interest: '2600', escrow: '640' },
      next_payment_on: '2027-01-01',
      projection: { missing: ['interest rate'], remaining_interest: '0', total_months: 0 },
    }
    renderPanel({ current: missingRate })
    const summary = await screen.findByLabelText('Loan summary')
    expect(summary).toHaveTextContent('Missing interest rate')
    expect(summary).toHaveTextContent('$2,600.00')
    expect(summary.textContent).not.toContain('—')
    expect(screen.getByText(/missing interest rate/)).toBeInTheDocument()
    fireEvent.click(screen.getAllByRole('button', { name: 'Fill in terms' })[0])
    expect(screen.getByText('Add a term')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^Loan terms/ })).toHaveAttribute('aria-expanded', 'true')
  })

  it('explains missing monthly payment and fills it in from the reason', async () => {
    const missingPayment: LoanView = {
      ...view,
      current_terms: { rate: '6', rate_type: 'fixed' },
      projection: { missing: ['monthly payment'], remaining_interest: '0', total_months: 0 },
    }
    renderPanel({ current: missingPayment })
    const summary = await screen.findByLabelText('Loan summary')
    expect(summary).toHaveTextContent('Missing monthly payment')
    expect(summary).toBeInTheDocument()
    expect(summary.textContent).not.toContain('—')
    expect(screen.getAllByRole('button', { name: 'Fill in terms' }).length).toBeGreaterThan(0)
  })

  it('explains a line of credit without a fixed payment and shows its credit limit', async () => {
    const credit: LoanView = {
      ...view,
      current_terms: { rate: '7', rate_type: 'variable', credit_limit: '50000' },
      projection: { missing: ['monthly payment (a line of credit has no fixed monthly payment)'], remaining_interest: '0', total_months: 0 },
    }
    renderPanel({ current: credit })
    const summary = await screen.findByLabelText('Loan summary')
    expect(summary).toHaveTextContent('No fixed payment')
    expect(summary).toHaveTextContent('A line of credit has no fixed monthly payment')
    expect(summary).toHaveTextContent('Credit limit $50,000.00')
    expect(summary.textContent).not.toContain('—')
    expect(screen.getAllByText(/line of credit/).length).toBeGreaterThan(0)
  })

  it('shows an interest-only payment as its parts with a note', async () => {
    const interestOnly: LoanView = {
      ...view,
      current_terms: { rate: '6', rate_type: 'fixed', escrow: '300', interest_only_until: '2027-06-01', matures_on: '2050-01-01' },
      projection: {
        payoff_date: '2050-01-01', remaining_interest: '100000', total_months: 280,
        schedule: [{ date: '2027-01-01', rate: '6', payment: '1500', interest: '1500', principal: '0', balance: '400000' }],
      },
    }
    renderPanel({ current: interestOnly })
    const summary = await screen.findByLabelText('Loan summary')
    expect(summary).toHaveTextContent('$1,800.00')
    expect(summary.textContent).toContain('$0.00 principal')
    expect(summary.textContent).toContain('$1,500.00 interest')
    expect(summary.textContent).toContain('$300.00 escrow')
    expect(summary).toHaveTextContent('Interest-only through Jun 1, 2027')
    expect(summary.textContent).not.toContain('—')
  })

  it('says a loan is paid off and nothing left', async () => {
    const paid: LoanView = {
      ...view,
      balance: '0',
      principal: '0',
      payments: [],
      projection: { paid_off: true, remaining_interest: '0', total_months: 0 },
      balance_history: [{ date: '2026-01-01', principal: '1000' }, { date: '2026-02-01', principal: '0' }],
    }
    renderPanel({ current: paid })
    const summary = await screen.findByLabelText('Loan summary')
    expect(summary).toHaveTextContent('Paid off')
    expect(summary).toHaveTextContent('Nothing left')
    expect(summary.textContent).not.toContain('—')
    expect(screen.getByText(/no balance left to project/)).toBeInTheDocument()
    const card = screen.getByRole('region', { name: 'Payments' })
    expect(within(card).getByText(/No payments recorded yet/)).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: 'Add payment' })).toBeInTheDocument()
  })

  it('does not prompt a paid-off loan without a rate to add one', async () => {
    const paidNoRate: LoanView = {
      ...view,
      balance: '0',
      principal: '0',
      payments: [],
      current_terms: { principal_and_interest: '1000' },
      projection: { paid_off: true, remaining_interest: '0', total_months: 0 },
      balance_history: [{ date: '2026-01-01', principal: '1000' }, { date: '2026-02-01', principal: '0' }],
    }
    renderPanel({ current: paidNoRate })
    const summary = await screen.findByLabelText('Loan summary')
    expect(summary).toHaveTextContent('Paid off')
    expect(summary).toHaveTextContent('Not needed — loan is paid off')
    expect(summary.textContent).not.toMatch(/Add the interest rate/i)
    expect(summary.textContent).not.toMatch(/Fill in terms/i)
    expect(screen.queryByRole('button', { name: 'Fill in terms' })).toBeNull()
    expect(screen.getByText(/no balance left to project/)).toBeInTheDocument()
  })

  it('shows an empty payments note with an Add payment button and no dashes', async () => {
    const noPayments: LoanView = { ...view, payments: [] }
    renderPanel({ current: noPayments })
    const card = await screen.findByRole('region', { name: 'Payments' })
    expect(within(card).getByText(/No payments recorded yet/)).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: 'Add payment' })).toBeInTheDocument()
    expect(card.querySelector('table')).toBeNull()
  })

  it('refreshes every figure when the loan data changes after an import or undo', async () => {
    const data = { current: view }
    const { rerender } = renderPanel(data)
    await screen.findByText('Apr 2049')
    data.current = {
      ...view,
      payments: [],
      term_rows: [],
      terms_history: [],
      current_terms: { ...view.current_terms, rate: '4.5' },
      projection: { ...view.projection, payoff_date: '2046-01-01' },
    }
    rerender(<LoanPanel account={loanAccount} version={1} />)
    await screen.findByText('Jan 2046')
    expect(screen.getByText('4.50%')).toBeInTheDocument()
    const card = screen.getByRole('region', { name: 'Payments' })
    expect(within(card).getByText(/No payments recorded yet/)).toBeInTheDocument()
  })

  it('shows a retry when loading the loan fails', async () => {
    let down = true
    server.use(http.get('/api/v1/accounts/1/loan', () => down ? new HttpResponse(null, { status: 502 }) : HttpResponse.json({ data: view })))
    render(<LoanPanel account={loanAccount} version={0} />)
    expect(await screen.findByText(/Could not load loan details/)).toBeInTheDocument()
    down = false
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByLabelText('Loan summary')).toBeInTheDocument()
  })
})

describe('loan paid-for asset link (#1243)', () => {
  it('links back to the fixed asset it paid for', async () => {
    renderPanel({ current: { ...view, fixed_asset: { id: 8, name: 'Home', hidden: false } } })
    const card = await screen.findByRole('region', { name: 'Asset this loan paid for' })
    expect(within(card).getByText('Paid for')).toBeInTheDocument()
    expect(within(card).getByRole('link', { name: 'Home' })).toHaveAttribute('href', '/accounts/8')
  })

  it('shows a hidden asset by name with a badge and no link', async () => {
    renderPanel({ current: { ...view, fixed_asset: { id: 8, name: 'Home', hidden: true } } })
    const card = await screen.findByRole('region', { name: 'Asset this loan paid for' })
    expect(card).toHaveTextContent('Home Hidden')
    expect(within(card).queryByRole('link')).toBeNull()
  })

  it('shows no paid-for card when the loan points to no asset', async () => {
    renderPanel({ current: { ...view, fixed_asset: null } })
    await screen.findByLabelText('Loan summary')
    expect(screen.queryByRole('region', { name: 'Asset this loan paid for' })).toBeNull()
  })
})
