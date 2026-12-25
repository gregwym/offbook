import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { account1, reconciliationReport, transaction1 } from '../test/fixtures'
import { server } from '../test/server'
import { expectHealthySmoke, resetStores } from '../test/testUtils'
import { AccountActivityPage } from './AccountActivityPage'

function renderReconciliation() {
  render(
    <MemoryRouter initialEntries={['/accounts/1/reconciliation']}>
      <Routes>
        <Route path="/accounts/:id/reconciliation" element={<AccountActivityPage view="reconciliation" />} />
      </Routes>
    </MemoryRouter>,
  )
}

const flagged = {
  ...reconciliationReport,
  needs_attention: true,
  checkpoints: [
    ...reconciliationReport.checkpoints,
    {
      observation_id: 2,
      asset_id: 1,
      as_of: new Date().toISOString(),
      source: 'manual',
      observed_quantity: '850.000000000000000000',
      prior_fold: '1000.000000000000000000',
      delta: '-150.000000000000000000',
      transaction_id: 2,
      kind: 'adjustment',
      acknowledged: false,
      acknowledged_at: null,
      acknowledged_note: null,
      needs_attention: true,
    },
  ],
}

function stubWidth(wide: boolean) {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: wide,
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
}

describe('ReconciliationPage', () => {
  beforeEach(() => {
    resetStores()
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('can confirm a second investment fill with cash while leaving a changed source ID unresolved', async () => {
    stubWidth(false)
    const path = '/api/v1/accounts/1/transactions/evidence'
    const posted: unknown[] = []
    const evidence = { source: 'plaid', booked_date: '2026-03-04', amount: '3', asset_id: 1, version: 'visible' }
    server.use(
      http.get(path, () => HttpResponse.json({ data: [
        { ...evidence, id: 91, outcome: 'pending_review', reason: 'possible_overlap', original: { description: 'Second fill', cash: '-30' } },
        { ...evidence, id: 92, outcome: 'pending_review', reason: 'conflict', original: { description: 'Revised amount' } },
      ] })),
      http.post(path, async ({ request }) => {
        posted.push(await request.json())
        return HttpResponse.json({ data: [] })
      }),
    )
    renderReconciliation()
    fireEvent.click(await screen.findByText(/Transaction evidence/))
    const choice = await screen.findByLabelText('Match evidence #91')
    expect(screen.getByText('Cash -30')).toBeInTheDocument()
    expect(screen.queryByLabelText('Match evidence #92')).toBeNull()
    fireEvent.change(choice, { target: { value: '-1' } })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm choice' }))
    await screen.findByText(/No imported evidence/)
    expect(posted).toEqual([{ id: 91, match: -1, version: 'visible' }])
  })

  it('separates posted, pending, later activity and independent reports on mobile', async () => {
    stubWidth(false)
    const cp = { ...flagged.checkpoints[1], asset_id: 1, transaction_id: null, kind: undefined, needs_attention: false }
    const report = { ...reconciliationReport,
      totals: [{asset_id: 1, posted: '125', pending: '-4'}],
      checkpoints: [
        { ...cp, source: 'plaid', as_of: '2026-05-03T12:00:00Z', ledger: '121', observed_quantity: '121', difference: '0', latest: true },
        { ...cp, observation_id: 1, source: 'statement', report_kind: 'closing', as_of: '2026-04-30T00:00:00Z', ledger: '100', observed_quantity: '95', difference: '-5' },
      ],
    }
    server.use(http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: report })))
    renderReconciliation()
    const figures = await screen.findByLabelText('USD ledger and report')
    expect(figures).toHaveTextContent('Posted ledger$125.00Pending−$4.00Latest report$121.00DifferenceNone')
    expect(screen.getByText(/^Statement ·/).closest('dl')).toHaveTextContent('$95.00Ledger at close$100.00Difference−$5.00Posted after close$25.00')
    expect(screen.queryByText(/Reported balances match/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Import statement' }))
    expect(screen.getByRole('button', { name: 'Preview' })).toBeVisible()
  })

  it.each([true, false])('keeps card reports informational without a verified statement (wide=%s)', async (wide) => {
    stubWidth(wide)
    const card = { ...account1, account_type: 'credit_card', statement_status: 'unverified', last_observed_balance: '-110' }
    const report = { ...reconciliationReport, statement_status: 'unverified',
      checkpoints: [{ ...flagged.checkpoints[1], source: 'plaid', kind: undefined, transaction_id: null, needs_attention: false, difference: '0' }] }
    server.use(
      http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: card })),
      http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: report })),
    )
    renderReconciliation()
    expect(await screen.findByLabelText(/Amount owed/)).toHaveValue('')
    expect(screen.getAllByText(/Statement not verified/)[0]).toBeVisible()
    expect(screen.getByLabelText('Closing date')).toHaveValue('')
    fireEvent.click(screen.getByText(/Balance history/))
    expect(screen.queryByText(/balances match|transactions matched|Preview adjustment|Confirm adjustment/i)).toBeNull()
  })

  it('waits for the statement of a linked card and offers no adjustment', async () => {
    const card = { ...account1, account_type: 'credit_card', statement_status: 'unverified' }
    const report = { ...reconciliationReport, statement_status: 'unverified', open_difference: '100', needs_attention: false,
      totals: [{ asset_id: card.primary_quote_asset_id, posted: '-205', pending: '0' }],
      checkpoints: [{ ...flagged.checkpoints[1], asset_id: card.primary_quote_asset_id, source: 'plaid', kind: undefined, transaction_id: null, needs_attention: false, difference: '100' }] }
    server.use(
      http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: card })),
      http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: report })),
    )
    renderReconciliation()
    expect(await screen.findByText(/Waiting for this period’s statement/)).toBeVisible()
    expect(screen.getAllByText('$100.00')[0].closest('.text-warn')).toBeNull()
    expect(screen.queryByRole('button', { name: /adjustment/i })).toBeNull()
  })

  it('lets the owner settle a balance they entered for a linked card', async () => {
    const card = { ...account1, account_type: 'credit_card', statement_status: 'unverified' }
    const report = { ...reconciliationReport, statement_status: 'unverified', needs_attention: true,
      checkpoints: [{ ...flagged.checkpoints[1], source: 'manual', kind: undefined, transaction_id: null, latest: true, can_confirm: true, difference: '-25' }] }
    server.use(
      http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: card })),
      http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: report })),
    )
    renderReconciliation()
    expect(await screen.findByText('−$25.00')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Preview adjustment' })).toBeVisible()
  })

  it('shows what a statement changes and saves it only after preview', async () => {
    const requests: unknown[] = []
    const card = { ...account1, account_type: 'credit_card', statement_status: 'unverified', balance: '-38',
      card_balance: { posted: '-30', pending: '-8' }, last_observed_balance: '-30' }
    server.use(
      http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: card })),
      http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport, statement_status: 'unverified', checkpoints: [] } })),
      http.post('/api/v1/accounts/1/reconciliation/statement', async ({ request }) => {
        requests.push(await request.json())
        return HttpResponse.json({ data: { ledger: '-30', difference: '-10', balance: { before: '-38', after: '-48', adjustments: [{ day: '2026-01-31T00:00:00Z', before: '0', after: '-10' }] }, closing_day: [], version: 'snapshot' } })
      }),
    )
    renderReconciliation()
    expect(await screen.findByLabelText('Account balance')).toHaveTextContent(/30.*Posted.*Pending.*8.*Including pending.*38/)
    fireEvent.change(await screen.findByLabelText('Closing date'), { target: { value: '2026-01-31' } })
    fireEvent.change(screen.getByLabelText(/Amount owed/), { target: { value: '40' } })
    fireEvent.click(screen.getByText('Preview statement'))
    const save = await screen.findByText('Confirm statement')
    expect(screen.getByText('Account balance').closest('dl')).toHaveTextContent(/\$38\.00 → \$48\.00Adjustment · .*\$10\.00/)
    expect(requests).toEqual([{ day: '2026-01-31', balance: '-40', excluded: [] }])
    fireEvent.click(save)
    await vi.waitFor(() => expect(requests[1]).toEqual({ day: '2026-01-31', balance: '-40', excluded: [], save: true, version: 'snapshot' }))
  })

  it.each([201, 409])('requires a preview and reloads after confirmation (%i)', async (status) => {
    const posted: unknown[] = []
    const preview = { observation_id: 7, asset_id: 1, difference: '-10', current: '110' }
    const report = {
      ...reconciliationReport,
      checkpoints: [{ ...flagged.checkpoints[1], ...preview, latest: true, ledger: '110', observed_quantity: '100', after: '100', can_confirm: true, kind: undefined, transaction_id: null }],
      related: { 1: [{ id: 3, date: '2026-01-02', amount: '10', description: 'Sample fee', source: 'plaid', late: true }] },
    }
    server.use(
      http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: posted.length ? reconciliationReport : report })),
      http.post('/api/v1/accounts/:id/reconciliation/adjustment', async ({ request }) => {
        posted.push(await request.json())
        return HttpResponse.json({}, { status })
      }),
    )
    renderReconciliation()
    fireEvent.click(await screen.findByText(/Related transactions/))
    expect(screen.getByText(/Sample fee/)).toBeVisible()
    expect(screen.queryByText('Confirm adjustment')).toBeNull()
    fireEvent.click(screen.getByText('Preview adjustment'))
    expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Post −$10.00')
    expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('from $110.00 to $100.00')
    fireEvent.click(screen.getByText('Cancel'))
    expect(posted).toHaveLength(0)
    fireEvent.click(screen.getByText('Preview adjustment'))
    fireEvent.click(screen.getByText('Confirm adjustment'))
    expect(await screen.findByText(status === 201 ? /Adjustment recorded/ : /Could not confirm/)).toBeVisible()
    expect(await screen.findByText(/Reported balances match/)).toBeVisible()
    expect(posted).toEqual([preview])
    expect(screen.queryByText('Confirm adjustment')).toBeNull()
  })

  it.each(['checking', 'credit_card'])('explains an unconfirmed %s opening', async (account_type) => {
    server.use(
      http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: { ...account1, account_type, balance_unconfirmed: true, balance_complete: false } })),
      http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport, checkpoints: [] } })),
    )
    renderReconciliation()
    expect(await screen.findByText(/Opening balance unconfirmed/)).toBeVisible()
    expect(await screen.findByText(/No balances reported yet/)).toBeVisible()
    expect(screen.queryByText(/Reported balances match|Preview adjustment|Some holdings/)).toBeNull()
  })

  it.each(['investment', 'crypto', 'checking', 'credit_card'])('keeps the %s account navigation on a direct link', async (account_type) => {
    server.use(http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: { ...account1, account_type } })))
    renderReconciliation()
    fireEvent.click(await screen.findByText(/Balance history/))
    await screen.findByRole('table')
    const views = within(screen.getByRole('navigation', { name: 'Account views' }))
    expect(views.getByRole('link', { name: 'Reconciliation' })).toHaveAttribute('aria-current', 'page')
    expect(views.getByRole('link', { name: 'Transactions' })).toHaveAttribute('href', '/accounts/1')
    const holdings = views.queryByRole('link', { name: 'Holdings' })
    if (account_type === 'investment' || account_type === 'crypto') {
      expect(holdings).toHaveAttribute('href', '/accounts/1/holdings')
    } else {
      expect(holdings).toBeNull()
    }
  })

  it.each([
    ['all', 2, '2 adjustments recorded. The ledger has been updated.'],
    ['the first only', 1, '1 of 2 adjustments recorded. Check the updated report before confirming the rest.'],
  ])('settles several differences in one step (%s)', async (_, accepted, notice) => {
    const posted: number[] = []
    const at = (id: number, difference: string) => ({
      ...flagged.checkpoints[1], observation_id: id, latest: true, ledger: '0', observed_quantity: difference, difference,
      current: '0', after: difference, can_confirm: true, kind: undefined, transaction_id: null,
    })
    server.use(
      http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport, checkpoints: [at(7, '10'), at(8, '25')] } })),
      http.post('/api/v1/accounts/:id/reconciliation/adjustment', async ({ request }) => {
        posted.push(((await request.json()) as { observation_id: number }).observation_id)
        return HttpResponse.json({}, { status: posted.length > accepted ? 409 : 201 })
      }),
    )
    renderReconciliation()
    fireEvent.click(await screen.findByRole('button', { name: 'Preview all adjustments' }))
    expect(screen.getByRole('region', { name: '2 differences' })).toHaveTextContent('Today $0.00 → $25.00')
    expect(posted).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: 'Confirm 2 adjustments' }))
    expect(await screen.findByText(notice)).toBeVisible()
    expect(posted).toEqual([7, 8])
  })

  it('lists unmatched transfers under a mismatched checkpoint and links each row to the transaction', async () => {
    const report = {
      ...reconciliationReport,
      checkpoints: [{
        ...flagged.checkpoints[1], latest: true, ledger: '110', observed_quantity: '100', difference: '-10',
        current: '110', after: '100', can_confirm: true, kind: undefined, transaction_id: null,
        unmatched_transfers: [{ id: 42, date: '2026-05-01', description: 'Move to external', amount: '-250.00' }],
      }],
    }
    server.use(http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: report })))
    renderReconciliation()
    expect(await screen.findByRole('heading', { name: 'Transfers with no matching entry on the other side' })).toBeVisible()
    expect(screen.getByText('These may explain the difference. Nothing is changed.')).toBeVisible()
    const link = screen.getByRole('link', { name: /Move to external/ })
    expect(link).toHaveAttribute('href', '/accounts/1?transaction=42')
    expect(link.closest('li')).toHaveTextContent(/May 1(, 2026)?−\$250\.00$/)
  })

  it('shows no unmatched transfer section when the mismatched checkpoint has none', async () => {
    const report = {
      ...reconciliationReport,
      checkpoints: [{
        ...flagged.checkpoints[1], latest: true, ledger: '110', observed_quantity: '100', difference: '-10',
        current: '110', after: '100', can_confirm: true, kind: undefined, transaction_id: null,
        unmatched_transfers: [],
      }],
    }
    server.use(http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: report })))
    renderReconciliation()
    expect(await screen.findByText(/USD difference/)).toBeVisible()
    expect(screen.queryByText('Transfers with no matching entry on the other side')).toBeNull()
    expect(screen.queryByText('These may explain the difference. Nothing is changed.')).toBeNull()
  })

  it('renders the checkpoint history without a stuck loading state or error banner', async () => {
    renderReconciliation()
    await expectHealthySmoke()
  })

  it('explains reconciliation in plain language, never raw enum names (#512)', async () => {
    server.use(http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: flagged })))
    renderReconciliation()
    fireEvent.click(await screen.findByText(/Balance history/))
    const table = await screen.findByRole('table')
    expect(document.body.textContent).not.toMatch(/opening_balance|Ledger before|\bplaid\b|\bmanual\b/)
    expect(screen.getByText(/compares it with what your transactions add up/)).toBeInTheDocument()
    expect(within(table).getByRole('columnheader', { name: 'Your transactions' })).toBeInTheDocument()
    expect(within(table).getByText('Your bank')).toBeInTheDocument()
    expect(within(table).getByText('You')).toBeInTheDocument()
    expect(within(table).getByText('Opening balance')).toBeInTheDocument()
  })

  it('stacks each observation as a card on narrow screens and acknowledges inline (#512)', async () => {
    stubWidth(false)
    let acked: unknown = null
    server.use(
      http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: flagged })),
      http.patch('/api/v1/transactions/:id/acknowledge', async ({ request }) => {
        acked = await request.json()
        return HttpResponse.json({ data: transaction1 })
      }),
    )
    renderReconciliation()
    fireEvent.click(await screen.findByText(/Balance history/))
    const list = await screen.findByRole('list', { name: 'Recorded balances' })
    expect(screen.queryByRole('table')).toBeNull()
    const cards = within(list).getAllByRole('listitem')
    expect(cards).toHaveLength(2)
    expect(cards[1]).toHaveTextContent('You reported')
    expect(cards[1]).toHaveTextContent('850.00')
    expect(cards[1]).toHaveTextContent('Your transactions added up to')
    expect(cards[1]).toHaveTextContent('1,000.00')
    expect(cards[1]).toHaveTextContent('The difference was recorded as an adjustment.')
    expect(cards[0]).toHaveTextContent('recorded as this account’s opening balance')

    fireEvent.click(within(cards[1]).getByRole('button', { name: /mark as reviewed/ }))
    fireEvent.change(within(cards[1]).getByLabelText('Note'), { target: { value: 'bank fee' } })
    fireEvent.click(within(cards[1]).getByRole('button', { name: 'Mark reviewed' }))
    await vi.waitFor(() => expect(acked).toEqual({ note: 'bank fee' }))
  })
})
