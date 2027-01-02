import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useLocation, MemoryRouter, Route, Routes } from 'react-router-dom'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it } from 'vitest'
import { server } from '../test/server'
import { account1, transaction1 } from '../test/fixtures'
import { resetStores } from '../test/testUtils'
import { keepSharedTime, sharedChoice } from '../lib/keptViews'
import type { LoanView } from '../types/loan'
import { AccountActivityPage } from './AccountActivityPage'

beforeEach(resetStores)

function LocationMark() {
  const location = useLocation()
  return <output data-testid="location">{location.pathname + location.search}</output>
}

function openAccount(path: string) {
  render(
    <MemoryRouter initialEntries={[path]}>
      <LocationMark />
      <Routes>
        <Route path="/accounts/:id" element={<AccountActivityPage view="overview" />} />
        <Route path="/accounts/:id/transactions" element={<AccountActivityPage view="transactions" />} />
        <Route path="/accounts/:id/holdings" element={<AccountActivityPage view="holdings" />} />
        <Route path="/accounts/:id/holdings/:assetId" element={<AccountActivityPage view="asset" />} />
        <Route path="/accounts/:id/reconciliation" element={<AccountActivityPage view="reconciliation" />} />
      </Routes>
    </MemoryRouter>,
  )
}

const loanAccount = { ...account1, name: 'Mortgage', account_type: 'loan' as const }
const loanView: LoanView = {
  account_id: 1,
  currency: 'USD',
  as_of: '2026-12-20',
  balance: '-400000',
  principal: '400000',
  current_terms: { rate: '5.5', rate_type: 'variable', principal_and_interest: '2600', escrow: '640', matures_on: '2049-04-01' },
  next_payment_on: '2027-01-01',
  terms_history: [],
  term_rows: [],
  payments: [],
  projection: {
    payoff_date: '2049-04-01', remaining_interest: '294348', total_months: 267,
    schedule: [
      { date: '2027-01-01', rate: '5.5', payment: '2600', interest: '1833.33', principal: '766.67', balance: '399233.33' },
      { date: '2027-02-01', rate: '5.5', payment: '2600', interest: '1830', principal: '770', balance: '398463.33' },
    ],
  },
  balance_history: [{ date: '2026-11-01', principal: '402790' }, { date: '2026-12-01', principal: '400000' }],
}

function mockLoanPage() {
  server.use(
    http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: loanAccount })),
    http.get('/api/v1/accounts/1/loan', () => HttpResponse.json({ data: loanView })),
    http.get('/api/v1/transactions', () => HttpResponse.json({ data: [{ ...transaction1, account_id: 1, description: 'Loan payment', merchant_name: null, description_clean: null }], total: 1 })),
  )
}

it('shows the bank balance without declaring a linked card matched', async () => {
  const card = { ...account1, account_type: 'credit_card', statement_status: 'unverified',
    card_balance: { posted: '-105', pending: '0' }, last_observed_balance: '-105', last_observed_at: '2026-01-10T12:00:00Z', last_observed_source: 'plaid' }
  server.use(http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: card })))
  openAccount('/accounts/1')
  expect(await screen.findByText('Statement not verified')).toBeVisible()
  expect(screen.getByText(/bank reported/i)).toHaveTextContent('−$105.00')
  expect(screen.queryByText(/Matched|Review differences/)).toBeNull()
})

it('waits for the statement when the bank reports another balance', async () => {
  const card = { ...account1, account_type: 'credit_card', statement_status: 'unverified', needs_attention: false,
    card_balance: { posted: '-205', pending: '0', statement_day: '2026-01-05', open_difference: '100' }, last_observed_balance: '-105', last_observed_at: '2026-01-10T12:00:00Z', last_observed_source: 'plaid' }
  server.use(http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: card })))
  openAccount('/accounts/1')
  expect(await screen.findByText('Waiting for this period’s statement')).toBeVisible()
  expect(screen.queryByText(/Matched|Review differences|Statement confirmed/)).toBeNull()
})

it('labels the affected holding without presenting a previous report as a fresh match', async () => {
  const portfolio = {
    ...account1, account_type: 'investment', last_sync_status: 'ok_with_errors',
    last_observed_at: '2026-07-10T15:30:00Z', needs_attention: false,
    holdings_notice: 'SYN: Plaid reported different quantities. Last verified 2026-07-09 18:30 UTC.',
    positions: [{ asset_id: 22, symbol: 'SYN', kind: 'equity', quantity: '4', value: '100' }],
  }
  server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })))
  openAccount('/accounts/1/holdings')
  expect(await screen.findByText(portfolio.holdings_notice)).toBeVisible()
  expect(screen.getByRole('cell', { name: '4' })).toBeVisible()
  expect(screen.queryByText(/Matched|Retry sync|Check connection/)).toBeNull()
})

it('starts with account history and keeps the selected holding on every request', async () => {
  const portfolio = {
    ...account1, name: 'Sample brokerage', account_type: 'investment',
    positions: [
      { asset_id: 22, symbol: 'SYN', kind: 'equity', quantity: '4', value: '100' },
      { asset_id: 23, symbol: 'USDC', kind: 'crypto', allocation_kind: 'fiat', quantity: '25', value: '25' },
    ],
  }
  const requests: URLSearchParams[] = []
  server.use(
    http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })),
    http.get('/api/v1/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      requests.push(query)
      if (query.has('search') || query.get('limit') === '1') return HttpResponse.json({ data: [], total: 0 })
      const description = query.get('offset') === '50' ? 'Second page purchase' : 'First page purchase'
      return HttpResponse.json({
        data: [{ ...transaction1, account_id: portfolio.id, asset_id: 22, description, merchant_name: null, description_clean: null }],
        total: 51,
      })
    }),
  )
  openAccount('/accounts/1?account_id=777')
  await waitFor(() => expect(screen.getByRole('heading', { name: 'Sample brokerage' })).toHaveFocus())
  expect(await screen.findByText('First page purchase')).toBeInTheDocument()
  expect(screen.getByRole('link', { name: 'Back to Accounts' })).toHaveAttribute('href', '/accounts')
  expect(requests.every((request) => request.get('account_id') === '1' && !request.has('asset_id'))).toBe(true)

  fireEvent.click(screen.getByRole('link', { name: 'Holdings' }))
  const cash = await screen.findByRole('rowgroup', { name: 'Cash' })
  expect(within(cash).getByRole('link', { name: /USDC.*Crypto.*transactions/ }))
    .toHaveAttribute('href', '/accounts/1/holdings/23')
  requests.length = 0
  fireEvent.click(await screen.findByRole('link', { name: /SYN.*Stocks.*transactions/ }))
  expect(await screen.findByRole('heading', { name: 'SYN' })).toBeInTheDocument()
  expect(await screen.findByText('First page purchase')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Next' }))
  expect(await screen.findByText('Second page purchase')).toBeInTheDocument()

  fireEvent.change(screen.getByRole('searchbox', { name: 'Search' }), { target: { value: 'no match' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Clear filters' }))
  expect(await screen.findByText('First page purchase')).toBeInTheDocument()
  expect(requests.every((request) => request.get('account_id') === '1' && request.get('asset_id') === '22')).toBe(true)
  expect(requests.some((request) => request.get('offset') === '50')).toBe(true)

  fireEvent.click(screen.getByRole('link', { name: 'Back to Holdings' }))
  expect(await screen.findByRole('link', { name: /SYN.*Stocks.*transactions/ })).toBeInTheDocument()
})

it('shows an account error without querying transactions if account lookup fails', async () => {
  const requests: string[] = []
  server.use(
    http.get('/api/v1/accounts/:id', () => new HttpResponse(null, { status: 404 })),
    http.get('/api/v1/transactions', ({ request }) => {
      requests.push(request.url)
      return HttpResponse.json({ data: [], total: 0 })
    }),
  )
  openAccount('/accounts/99/holdings/22')
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not load this account.')
  await waitFor(() => expect(screen.getByRole('link', { name: 'Back to Accounts' })).toBeInTheDocument())
  expect(requests).toEqual([])
})

it('keeps the account on screen, marked as earlier figures, when reading it again after a change fails', async () => {
  let reads = 0
  let down = false
  server.use(
    http.get('/api/v1/accounts/:id', () => {
      reads++
      return down ? HttpResponse.json({ error: 'offline' }, { status: 502 }) : HttpResponse.json({ data: account1 })
    }),
    http.post('/api/v1/accounts/:id/balance', () => HttpResponse.json({ data: { account: account1, recorded: null } })),
  )
  openAccount('/accounts/1')
  fireEvent.click(await screen.findByRole('button', { name: 'Update balance' }))
  fireEvent.change(screen.getByLabelText('Balance (USD)'), { target: { value: '1300' } })
  down = true
  const before = reads
  fireEvent.click(screen.getByRole('button', { name: 'Save balance' }))
  expect(await screen.findByText(/Report saved/)).toBeVisible()
  await waitFor(() => expect(reads).toBeGreaterThan(before))
  expect(await screen.findByText('Couldn’t load the latest figures for this account.')).toBeInTheDocument()
  expect(screen.getByText(/Report saved/)).toBeVisible()
  expect(screen.getByText('Last known balance')).toBeInTheDocument()
  expect(screen.queryByText('Current balance')).toBeNull()
  expect(screen.queryByText(/Could not load this account/)).toBeNull()
  down = false
  fireEvent.click(screen.getByRole('button', { name: 'Retry', hidden: true }))
  expect(await screen.findByText('Current balance')).toBeInTheDocument()
  expect(screen.queryByText(/Couldn’t load/)).toBeNull()
})

it.each([true, false])('identifies each unverified holding and links its ledger (missing cash %s)', async (missingCash) => {
  const data = {
    ...account1, account_type: 'crypto', balance_unconfirmed: true, balance_complete: false,
    positions: [
      { asset_id: 1, symbol: 'USD', kind: 'fiat', quantity: '-25', value: '-25', balance_unconfirmed: missingCash },
      { asset_id: 24, symbol: 'SYN', kind: 'crypto', quantity: '-2', value: '-8', balance_unconfirmed: true },
      { asset_id: 25, symbol: 'OTHER', kind: 'crypto', quantity: '4', value: null },
      { asset_id: 26, symbol: 'SOLD', kind: 'equity', quantity: '-3', value: null, balance_unconfirmed: true },
    ],
  }
  server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data })))
  openAccount('/accounts/1/holdings')
  const linked = await screen.findByRole('link', { name: /SYN.*transactions/ })
  expect(linked).toHaveAttribute('href', '/accounts/1/holdings/24')
  expect(linked.closest('[role=row]')).toHaveTextContent('Unverified')
  expect(screen.getAllByText(/Unverified · no opening/)).toHaveLength(missingCash ? 3 : 2)
  expect(screen.getByText('SOLD').closest('[role=row]')).toHaveTextContent('Quantity unverified')
  expect(screen.getByRole('link', { name: /USD.*transactions/ })).toHaveAttribute('href', '/accounts/1/holdings/1')
  expect(screen.getByText('No price yet').closest('[role=row]')).not.toHaveTextContent('Unverified')
})

it('keeps reported zeros separate from missing quantities and from other assets', async () => {
  const zero = {
    id: 81, symbol: 'SYN', quantity: '0', ledger: '10', automatic_id: 23, target_id: 23,
    chosen_asset_id: 23, as_of: '2026-02-03T12:00:00Z', parts: [{ quantity: '0' }], target_difference: '-10',
  }
  server.use(http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: {
    ...account1, account_type: 'crypto', positions: [],
    holding_sources: [
      zero,
      { ...zero, id: 82, symbol: 'OTHER', ledger: '2', automatic_id: 24, target_id: 24, chosen_asset_id: 24, target_difference: '-2' },
      { ...zero, id: 83, symbol: 'UNKNOWN', ledger: null, automatic_id: null, target_id: null,
        chosen_asset_id: null, quantity: null, parts: [{ quantity: null }], target_difference: undefined },
    ],
  } })))
  openAccount('/accounts/1/holdings')
  const row = (name: string) => screen.getByRole('button', { name: `Reported ${name}` }).closest('li')
  fireEvent.click(await screen.findByRole('button', { name: 'Reported SYN' }))
  expect(screen.getByRole('dialog', { name: 'SYN' })).toHaveTextContent('Plaid0Ledger10Difference-10')
  expect(row('OTHER')).toHaveTextContent('Difference to review: -2')
  expect(row('Unconfirmed')).not.toHaveTextContent('Difference to review')
})

it('expands Plaid quantities, previews a cross-symbol match and restores automatic matching', async () => {
  const source = {
    id: 81, symbol: 'SYN2', quantity: '3.000000000000000001', ledger: '1', automatic_id: 23,
    as_of: '2026-02-03T12:00:00Z', target_difference: '2.000000000000000001',
    parts: [{ quantity: '1' }, { quantity: '2.000000000000000001' }, { quantity: '1', reason: 'duplicate' }],
  }
  const target = {
    ...source, id: 82, symbol: 'SYN', quantity: '7', ledger: '7', automatic_id: 22, target_id: 22,
    chosen_asset_id: null, parts: [{ quantity: '7' }], target_difference: '0',
  }
  let manual = false
  const writes: unknown[] = []
  server.use(
    http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: {
      ...account1, account_type: 'crypto',
      positions: [
        { asset_id: 22, symbol: 'SYN', kind: 'crypto', quantity: manual ? '10.000000000000000001' : '7', value: '70' },
        ...manual ? [] : [{ asset_id: 23, symbol: 'SYN2', kind: 'crypto', quantity: source.quantity, value: '30' }],
      ],
      holding_sources: [{ ...source, target_id: manual ? 22 : 23, chosen_asset_id: manual ? 22 : null }, target],
    } })),
    http.get('/api/v1/assets', () => HttpResponse.json({ data: [
      { id: 22, symbol: 'SYN', kind: 'crypto' }, { id: 23, symbol: 'SYN2', kind: 'crypto' },
    ] })),
    http.put('/api/v1/accounts/1/holding-choice', async ({ request }) => {
      writes.push(await request.json())
      manual = !manual
      return new HttpResponse(null, { status: 204 })
    }),
  )
  openAccount('/accounts/1/holdings')
  fireEvent.click(await screen.findByRole('button', { name: 'Reported SYN2' }))
  expect(screen.getByText(/Difference to review: 2.000000000000000001/)).toBeVisible()
  expect(screen.getByText(/Duplicate, excluded/)).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Change match for SYN2' }))
  await screen.findByRole('option', { name: /^SYN ·/ })
  fireEvent.change(screen.getByRole('combobox'), { target: { value: '22' } })
  expect(screen.getByText(/After saving: SYN · 10.000000000000000001/)).toBeVisible()
  expect(writes).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: 'Save match' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  await screen.findByRole('cell', { name: '10.000000000000000001' })
  expect(screen.queryByRole('link', { name: /SYN2.*transactions/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Reported SYN' }))
  fireEvent.click(screen.getByRole('button', { name: 'Change match for SYN2' }))
  fireEvent.change(screen.getByRole('combobox'), { target: { value: '0' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save match' }))
  await screen.findByRole('link', { name: /SYN2.*transactions/ })
  expect(writes).toEqual([
    { id: 81, as_of: source.as_of, previous: null, asset_id: 22 },
    { id: 81, as_of: source.as_of, previous: 22, asset_id: 0 },
  ])
})

it('previews the owned difference for a historical match and hides it when vesting is unknown', async () => {
  const historical = {
    id: -31, symbol: 'OLD', activity_only: true, activity_units: '5', ledger: '5', quantity: null,
    automatic_id: 31, chosen_asset_id: null, target_id: 31,
    as_of: '2026-02-03T12:00:00Z', parts: [],
    match_differences: { '22': '-5', '23': null } as Record<string, string | null>,
  }
  const complete = {
    id: 81, symbol: 'VEST', quantity: '100', ledger: '40', automatic_id: 22, chosen_asset_id: null, target_id: 22,
    as_of: '2026-02-03T12:00:00Z', parts: [{ quantity: '100' }], target_difference: '0',
    vested_quantity: '40', unvested_quantity: '60', unknown_vesting_quantity: '0', vesting_state: 'complete',
  }
  const unknown = {
    id: 82, symbol: 'UNK', quantity: '20', ledger: '10', automatic_id: 23, chosen_asset_id: null, target_id: 23,
    as_of: '2026-02-03T12:00:00Z', parts: [{ quantity: '20' }],
    unknown_vesting_quantity: '20', vesting_state: 'unknown', vesting_reason: 'Vesting details missing from this report',
  }
  server.use(
    http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: {
      ...account1, account_type: 'investment',
      positions: [
        { asset_id: 22, symbol: 'VEST', kind: 'equity', quantity: '40', value: '400' },
        { asset_id: 23, symbol: 'UNK', kind: 'equity', quantity: '10', value: '100' },
      ],
      holding_sources: [historical, complete, unknown],
    } })),
    http.get('/api/v1/assets', () => HttpResponse.json({ data: [
      { id: 31, symbol: 'OLD', kind: 'equity' },
      { id: 22, symbol: 'VEST', kind: 'equity' },
      { id: 23, symbol: 'UNK', kind: 'equity' },
    ] })),
  )
  openAccount('/accounts/1/holdings')
  fireEvent.click(await screen.findByRole('button', { name: 'Reported OLD' }))
  fireEvent.click(screen.getByRole('button', { name: 'Change match for OLD' }))
  await screen.findByRole('option', { name: /^VEST ·/ })
  fireEvent.change(screen.getByRole('combobox'), { target: { value: '22' } })
  expect(screen.getByText(/After saving: VEST · 100/)).toBeVisible()
  expect(screen.getByText(/Ledger 45 · Difference -5/)).toBeVisible()
  fireEvent.change(screen.getByRole('combobox'), { target: { value: '23' } })
  expect(screen.getByText(/After saving: UNK · 20/)).toBeVisible()
  expect(screen.getByText(/Ledger 15/)).toBeVisible()
  expect(screen.queryByText(/Ledger 15 · Difference/)).toBeNull()
})

it('shows what a holding cost and how far it has moved, only where the cost is known', async () => {
  const portfolio = {
    ...account1, account_type: 'investment',
    holdings_gain: { cost: '80', gain: '20', unknown: 1 },
    positions: [
      { asset_id: 22, symbol: 'SYN', kind: 'equity', quantity: '4', value: '100', cost: '80', gain: '20' },
      { asset_id: 24, symbol: 'GIFT', kind: 'equity', quantity: '1', value: '30' },
    ],
  }
  server.use(
    http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })),
    http.get('/api/v1/transactions', () => HttpResponse.json({ data: [], meta: { total: 0 } })),
  )
  openAccount('/accounts/1/holdings')
  expect(await screen.findByText(/since bought/)).toHaveTextContent('+$20.00 (25.0%) since bought · 1 without a known cost left out')
  expect(screen.getByRole('link', { name: /^SYN/ }).closest('[role=row]')).toHaveTextContent('+$20.00 (25.0%)')
  expect(screen.getByRole('link', { name: /^GIFT/ }).closest('[role=row]')).not.toHaveTextContent('%')

  fireEvent.click(screen.getByRole('link', { name: /^SYN/ }))
  expect(await screen.findByText('Gain since bought')).toBeVisible()
  expect(screen.getByLabelText('Holding')).toHaveTextContent('Cost$80.00')
})

it('shows how statements are being read, then counts the ones ready, and opens the list', async () => {
  const portfolio = { ...account1, account_type: 'investment', positions: [{ asset_id: 22, symbol: 'SYN', kind: 'equity', quantity: '4', value: '100' }] }
  const job = { id: 5, account_id: 1, status: 'processing', phase: 'extracting', source: 'pdf', file_name: 'plan.pdf', dispatch_state: 'may_have_sent', rows_total: 0, statement: { processed_pages: 2, page_count: 6 }, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z' }
  const preview = {
    committed: false, source: 'pdf', mapping: { date: '', amount: '', description: '' }, headers: [],
    total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0,
    rows: [{ line: 1, date: '2026-05-15', amount: '-4.50', description: 'Coffee', status: 'new', confidence: 0.95, needs_review: false }],
  }
  const longer = { ...job, id: 7, file_name: 'longer.csv', source: 'csv', statement: undefined }
  let current: Record<string, unknown> = job
  server.use(
    http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: portfolio })),
    http.get('/api/v1/imports', () => HttpResponse.json({ data: [], total: 0, active: [longer, current], failed: [] })),
    http.get('/api/v1/imports/5', () => HttpResponse.json({ data: current })),
    http.get('/api/v1/imports/7', () => HttpResponse.json({ data: longer })),
  )
  openAccount('/accounts/1/holdings/22')
  expect(await screen.findByText('2 statements to review')).toBeVisible()
  expect(screen.getByText('2 reading')).toBeVisible()
  current = { ...job, status: 'extracted', phase: 'preview', preview, summary: { state: 'ready', statement_date: '2026-05-31', period_start: '2026-05-01', period_end: '2026-05-31', new_count: 1, closing_balance: '95.50', currency: 'USD' } }
  expect(await screen.findByText('1 Ready · 1 reading', undefined, { timeout: 4000 })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Review statements' }))
  const dialog = within(await screen.findByRole('dialog'))
  const plan = await dialog.findByRole('button', { name: 'plan.pdf · Ready' })
  expect(dialog.getByRole('button', { name: 'longer.csv · Reading…' })).toBeVisible()
  fireEvent.click(plan)
  expect(await dialog.findByRole('button', { name: 'Import 1 new' })).toBeEnabled()
})

it('says why a statement failed until the owner dismisses it', async () => {
  const failed = { id: 6, account_id: 1, status: 'failed', phase: 'failed', source: 'pdf', file_name: 'plan.pdf', error_code: 'interrupted', error_message: 'Offbook restarted before this reading finished. Nothing was posted to your ledger.', dispatch_state: 'may_have_sent', rows_total: 0, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z' }
  let dismissed = 0
  server.use(
    http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: account1 })),
    http.get('/api/v1/imports', () => HttpResponse.json({ data: [], total: 0, active: [], failed: [failed] })),
    http.post('/api/v1/imports/6/discard', () => { dismissed++; return HttpResponse.json({ data: failed }) }),
  )
  openAccount('/accounts/1')
  const list = await screen.findByRole('list', { name: 'Statement imports' })
  expect(list).toHaveTextContent(/Could not read “plan.pdf”.*Nothing was posted to your ledger/)
  fireEvent.click(within(list).getByRole('button', { name: 'Try again' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByRole('alert')).toHaveTextContent(/Choose “plan.pdf” again.*Offbook restarted/)
  fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
  await waitFor(() => expect(screen.queryByRole('list', { name: 'Statement imports' })).toBeNull())
  expect(dismissed).toBe(1)
})

it('removes the account reminder when the failure is dismissed in the import window', async () => {
  const failed = { id: 6, account_id: 1, status: 'failed', phase: 'failed', source: 'pdf', file_name: 'plan.pdf', error_code: 'interrupted', error_message: 'Offbook restarted before this reading finished. Nothing was posted to your ledger.', dispatch_state: 'may_have_sent', rows_total: 0, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z' }
  let current = [failed]
  server.use(
    http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: account1 })),
    http.get('/api/v1/imports', () => HttpResponse.json({ data: [], total: 0, active: [], failed: current })),
    http.post('/api/v1/imports/6/discard', () => { current = []; return HttpResponse.json({ data: failed }) }),
  )
  openAccount('/accounts/1')
  expect(await screen.findByRole('list', { name: 'Statement imports' })).toHaveTextContent('plan.pdf')
  fireEvent.click(screen.getByRole('button', { name: 'Import' }))
  const dialog = within(await screen.findByRole('dialog'))
  const history = await dialog.findByRole('region', { name: 'Import history' })
  const row = within(history).getByText('plan.pdf').closest('li')!
  fireEvent.click(within(row).getByRole('button', { name: 'Dismiss' }))
  await waitFor(() => expect(screen.queryByRole('list', { name: 'Statement imports' })).toBeNull())
  expect(within(history).queryByText('plan.pdf')).toBeNull()
})

it('opens the list from the count when every statement failed', async () => {
  const failed = (id: number, name: string) => ({ id, account_id: 1, status: 'failed', phase: 'failed', source: 'pdf', file_name: name, error_code: 'interrupted', error_message: 'The reading stopped.', dispatch_state: 'may_have_sent', rows_total: 0, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z' })
  server.use(
    http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: account1 })),
    http.get('/api/v1/imports', () => HttpResponse.json({ data: [], total: 0, active: [], failed: [failed(6, 'may.pdf'), failed(7, 'june.pdf')] })),
  )
  openAccount('/accounts/1')
  fireEvent.click(await screen.findByRole('button', { name: 'Review statements' }))
  const dialog = within(await screen.findByRole('dialog'))
  const list = await dialog.findByRole('region', { name: 'Pending statements' })
  expect(list).toHaveTextContent('may.pdf')
  expect(list).toHaveTextContent('june.pdf')
})

it('opens a loan on Overview with its own Transactions tab and no ledger on Overview', async () => {
  mockLoanPage()
  openAccount('/accounts/1')
  expect(await screen.findByLabelText('Loan summary')).toBeInTheDocument()
  expect(screen.getByTestId('location')).toHaveTextContent('/accounts/1')
  expect(screen.getByRole('link', { name: 'Overview' })).toHaveAttribute('aria-current', 'page')
  expect(screen.getByRole('link', { name: 'Transactions' })).toHaveAttribute('href', '/accounts/1/transactions')
  expect(screen.queryByText('Loan payment')).toBeNull()

  fireEvent.click(screen.getByRole('link', { name: 'Transactions' }))
  expect(await screen.findByText('Loan payment')).toBeInTheDocument()
  expect(screen.getByTestId('location')).toHaveTextContent('/accounts/1/transactions')
  expect(screen.getByRole('link', { name: 'Transactions' })).toHaveAttribute('aria-current', 'page')
  expect(screen.queryByLabelText('Loan summary')).toBeNull()
  expect(screen.queryByText('Balance until payoff')).toBeNull()
})

it('opens a loan directly on its Transactions tab when the address says so or carries an old transaction link', async () => {
  mockLoanPage()
  const first = render(
    <MemoryRouter initialEntries={['/accounts/1/transactions']}>
      <LocationMark />
      <Routes>
        <Route path="/accounts/:id" element={<AccountActivityPage view="overview" />} />
        <Route path="/accounts/:id/transactions" element={<AccountActivityPage view="transactions" />} />
      </Routes>
    </MemoryRouter>,
  )
  expect(await screen.findByText('Loan payment')).toBeInTheDocument()
  expect(screen.getByRole('link', { name: 'Transactions' })).toHaveAttribute('aria-current', 'page')
  expect(screen.queryByLabelText('Loan summary')).toBeNull()
  first.unmount()

  openAccount('/accounts/1?transaction=42')
  await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/accounts/1/transactions?transaction=42'))
  expect(await screen.findByText('Showing transaction #42.')).toBeInTheDocument()
  expect(screen.getByRole('link', { name: 'Transactions' })).toHaveAttribute('aria-current', 'page')
  expect(screen.queryByLabelText('Loan summary')).toBeNull()
})

it('sends non-loan accounts from the new transactions address back to their own ledger page', async () => {
  server.use(
    http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: account1 })),
    http.get('/api/v1/transactions', () => HttpResponse.json({ data: [{ ...transaction1, account_id: 1, description: 'Checking purchase', merchant_name: null, description_clean: null }], total: 1 })),
  )
  openAccount('/accounts/1/transactions?transaction=42')
  await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/accounts/1?transaction=42'))
  expect(await screen.findByText('Checking purchase')).toBeInTheDocument()
  expect(screen.queryByRole('link', { name: 'Overview' })).toBeNull()
  expect(screen.getByRole('link', { name: 'Transactions' })).toHaveAttribute('href', '/accounts/1')
})

it('keeps a brokerage account tabs and old addresses unchanged', async () => {
  const portfolio = { ...account1, account_type: 'investment', name: 'Brokerage' }
  server.use(
    http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: portfolio })),
    http.get('/api/v1/transactions', () => HttpResponse.json({ data: [], total: 0 })),
  )
  openAccount('/accounts/1/transactions')
  await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/accounts/1'))
  expect(await screen.findByRole('heading', { name: 'Brokerage' })).toBeInTheDocument()
  expect(screen.getByRole('link', { name: 'Transactions' })).toHaveAttribute('aria-current', 'page')
  expect(screen.getByRole('link', { name: 'Holdings' })).toHaveAttribute('href', '/accounts/1/holdings')
  expect(screen.getByRole('link', { name: 'Reconciliation' })).toHaveAttribute('href', '/accounts/1/reconciliation')
  expect(screen.queryByRole('link', { name: 'Overview' })).toBeNull()
})

it('keeps the import banner on every loan tab and restores each tab after the dialog closes', async () => {
  mockLoanPage()
  const failed = {
    id: 6, account_id: 1, status: 'failed', phase: 'failed', source: 'pdf', file_name: 'plan.pdf',
    error_code: 'interrupted', error_message: 'The reading stopped.', dispatch_state: 'may_have_sent',
    rows_total: 0, attention: true, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z',
  }
  server.use(http.get('/api/v1/imports', () => HttpResponse.json({ data: [], total: 0, active: [], failed: [failed] })))
  openAccount('/accounts/1')
  expect(await screen.findByRole('list', { name: 'Statement imports' })).toBeInTheDocument()
  fireEvent.click(screen.getByRole('link', { name: 'Transactions' }))
  expect(await screen.findByText('Loan payment')).toBeInTheDocument()
  expect(screen.getByRole('list', { name: 'Statement imports' })).toBeInTheDocument()
  fireEvent.click(screen.getByRole('link', { name: 'Overview' }))
  expect(await screen.findByLabelText('Loan summary')).toBeInTheDocument()
  expect(screen.getByRole('list', { name: 'Statement imports' })).toBeInTheDocument()
  fireEvent.click(screen.getByRole('link', { name: 'Reconciliation' }))
  expect(await screen.findByRole('heading', { name: 'Ledger and reports' })).toBeInTheDocument()
  expect(screen.getByRole('list', { name: 'Statement imports' })).toBeInTheDocument()
})

it('keeps a single account’s ledger dates to itself and never reads or changes the shared time', async () => {
  keepSharedTime(1, { key: '1y' })
  const seen: URLSearchParams[] = []
  server.use(http.get('/api/v1/transactions', ({ request }) => {
    const query = new URL(request.url).searchParams
    if (!query.has('unsettled')) seen.push(query)
    return HttpResponse.json({
      data: [{ ...transaction1, account_id: 1, description: 'Checking purchase', merchant_name: null, description_clean: null }],
      total: 1,
    })
  }))
  openAccount('/accounts/1/transactions')
  expect(await screen.findByRole('button', { name: 'Transaction period: All time' })).toBeVisible()
  await waitFor(() => expect(seen.length).toBeGreaterThan(0))
  expect(seen.at(-1)?.get('from')).toBeNull()
  expect(seen.at(-1)?.get('to')).toBeNull()
  expect(sharedChoice(1)).toEqual({ key: '1y' })

  fireEvent.click(screen.getByRole('button', { name: 'Transaction period: All time' }))
  fireEvent.click(within(screen.getByRole('dialog', { name: 'Transaction period' })).getByRole('button', { name: 'Last month' }))
  expect(await screen.findByRole('button', { name: 'Transaction period: Last month' })).toBeVisible()
  await waitFor(() => expect(seen.at(-1)?.get('from')).toMatch(/^\d{4}-\d{2}-\d{2}$/))
  expect(seen.at(-1)?.get('to')).toMatch(/^\d{4}-\d{2}-\d{2}$/)
  expect(sharedChoice(1)).toEqual({ key: '1y' })
})

it('uses a date link on the account list for that visit without writing the shared time', async () => {
  keepSharedTime(1, { key: '1y' })
  const seen: URLSearchParams[] = []
  server.use(http.get('/api/v1/transactions', ({ request }) => {
    const query = new URL(request.url).searchParams
    if (!query.has('unsettled')) seen.push(query)
    return HttpResponse.json({
      data: [{ ...transaction1, account_id: 1, description: 'Checking purchase', merchant_name: null, description_clean: null }],
      total: 1,
    })
  }))
  openAccount('/accounts/1/transactions?from=2026-09-01&to=2026-09-30')
  expect(await screen.findByRole('button', { name: 'Transaction period: Custom' })).toBeVisible()
  await waitFor(() => expect(seen.some((query) => query.get('from') === '2026-09-01' && query.get('to') === '2026-09-30')).toBe(true))
  expect(sharedChoice(1)).toEqual({ key: '1y' })
})
