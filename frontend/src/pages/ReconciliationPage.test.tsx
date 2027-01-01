import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { apiClient } from '../api/client'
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

const total = (fields: object = {}) => ({ asset_id: 1, posted: '110', pending: '0', entries: 2, ...fields })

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
        { ...evidence, id: 93, amount: undefined, outcome: 'report', original: { description: 'Closing balance' } },
      ] })),
      http.post(path, async ({ request }) => {
        posted.push(await request.json())
        return HttpResponse.json({ data: [] })
      }),
    )
    renderReconciliation()
    // Only what the owner can settle counts, and the closed card says so.
    fireEvent.click(await screen.findByText('1 to check'))
    const choice = await screen.findByLabelText('Match evidence #91')
    expect(screen.getByText(/^Cash/, { selector: 'p' })).toHaveTextContent('Cash −$30.00')
    expect(screen.queryByLabelText('Match evidence #92')).toBeNull()
    fireEvent.change(choice, { target: { value: '-1' } })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm choice' }))
    await screen.findByText(/No imported evidence/)
    expect(screen.queryByText(/to check/)).toBeNull()
    expect(posted).toEqual([{ id: 91, match: -1, version: 'visible' }])
  })

  it('counts the rest of a total as waiting once one of its lines is changed', async () => {
    stubWidth(false)
    const path = '/api/v1/accounts/1/transactions/evidence'
    const line = { source: 'csv', booked_date: '2026-03-10', asset_id: 1, version: 'v', outcome: 'linked', reason: 'day_total', transaction_id: 7,
      candidates: [{ id: 7, source: 'plaid', total: '16', day: '2026-03-11' }, { id: 8, source: 'plaid', total: '10', day: '2026-03-12' }] }
    const first = { ...line, id: 91, amount: '10', original: { description: 'Release 1' } }
    const second = { ...line, id: 92, amount: '6', original: { description: 'Release 2' } }
    server.use(
      http.get(path, () => HttpResponse.json({ data: [first, second] })),
      http.post(path, () => HttpResponse.json({ data: [
        { ...first, reason: undefined, transaction_id: 8 },
        { ...second, outcome: 'pending_review', reason: 'possible_overlap', transaction_id: undefined, candidates: [] },
      ] })),
    )
    renderReconciliation()
    fireEvent.click(await screen.findByText(/Transaction evidence/))
    fireEvent.change(await screen.findByLabelText('Match evidence #91'), { target: { value: '8' } })
    expect(screen.queryByText(/to check/)).toBeNull()
    fireEvent.click(screen.getAllByRole('button', { name: 'Confirm choice' })[0])
    expect(await screen.findByText('1 to check')).toBeInTheDocument()
    expect(screen.getByLabelText('Match evidence #92')).toHaveTextContent('A different transaction, add it')
  })

  it('updates reading statements in the import window opened from reconciliation', async () => {
    stubWidth(false)
    const reading = { id: 411, account_id: 1, status: 'processing', phase: 'extracting', source: 'pdf', file_name: 'plan.pdf', dispatch_state: 'received', rows_total: 0, created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:01Z', summary: { state: 'reading', new_count: 0 } }
    const ready = { ...reading, status: 'extracted', phase: 'preview', summary: { state: 'ready', statement_date: '2026-05-16', period_start: '2026-05-01', period_end: '2026-05-16', new_count: 2, closing_balance: '95.50', currency: 'USD' } }
    server.use(
      http.get('/api/v1/imports', () => HttpResponse.json({ data: [], total: 0, active: [reading], failed: [] })),
      http.get('/api/v1/imports/411', () => HttpResponse.json({ data: ready })),
    )
    renderReconciliation()
    fireEvent.click(await screen.findByRole('button', { name: 'Import statement' }))
    const dialog = within(screen.getByRole('dialog'))
    expect(await dialog.findByRole('region', { name: 'Pending statements' })).toHaveTextContent('Reading…')
    await waitFor(() => expect(dialog.getByRole('button', { name: 'plan.pdf · Ready' })).toBeVisible(), { timeout: 6000 })
    expect(dialog.getByRole('button', { name: 'Import 1 statement' })).toBeEnabled()
  }, 10000)

  it('reads an ordinary account in one line', async () => {
    stubWidth(false)
    const cp = { ...flagged.checkpoints[1], transaction_id: null, kind: undefined, needs_attention: false, latest: true }
    server.use(http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport,
      totals: [total({ posted: '125', pending: '-4' })],
      checkpoints: [{ ...cp, source: 'plaid', as_of: '2026-05-03T12:00:00Z', ledger: '121', observed_quantity: '121', difference: '0', delta: '0' }],
    } })))
    renderReconciliation()
    const figures = await screen.findByLabelText('USD ledger and report')
    expect(figures).toHaveTextContent('Reported$121.00Your ledger$121.00DifferenceMatched')
    expect(figures.parentElement).toHaveTextContent(/Your bank · May 3.* · Posted today \$125\.00 · Pending −\$4\.00/)
    expect(screen.queryByText(/balances match/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Import statement' }))
    expect(screen.getByRole('button', { name: 'Preview' })).toBeVisible()
  })

  it('shows the printed statement balance difference on the reconciliation page', async () => {
    server.use(http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport,
      totals: [total({ posted: '215', pending: '0' })],
      checkpoints: [{ ...flagged.checkpoints[1], transaction_id: null, kind: undefined, needs_attention: false, latest: true, source: 'statement', report_kind: 'closing', as_of: '2026-02-28T00:00:00Z', ledger: '220', observed_quantity: '220', difference: '0', delta: '5000' }],
      statement_differences: [{ day: '2026-02-28T00:00:00Z', kind: 'closing', reported: '220', ledger: '-4780', difference: '5000' }],
    } })))
    renderReconciliation()
    const note = await screen.findByRole('region', { name: 'Statement differences' })
    expect(note).toHaveTextContent(/On .*Feb 28.* the statement reports \$220\.00 while your ledger has .\$4,780\.00 \(difference \$5,000\.00\)\./)
  })

  it('sets a linked card’s live report beside its last statement', async () => {
    const cp = { ...flagged.checkpoints[1], transaction_id: null, kind: undefined, needs_attention: false }
    server.use(
      http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: { ...account1, account_type: 'credit_card', statement_status: 'unverified' } })),
      http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport, statement_status: 'unverified',
        totals: [total({ posted: '-125' })],
        checkpoints: [
          { ...cp, source: 'plaid', as_of: '2026-05-03T12:00:00Z', ledger: '-125', observed_quantity: '-125', difference: '0' },
          { ...cp, observation_id: 1, source: 'statement', report_kind: 'closing', as_of: '2026-04-30T00:00:00Z', ledger: '-100', observed_quantity: '-95', difference: '5' },
        ],
      } })),
    )
    renderReconciliation()
    expect(await screen.findByLabelText('USD ledger and report')).toHaveTextContent('Reported−$125.00Your ledger−$125.00DifferenceNone')
    expect(screen.getByText(/^Statement ·/).closest('dl')).toHaveTextContent('−$95.00Ledger at close−$100.00Difference+$5.00Posted after close−$25.00')
    expect(screen.queryByText('Matched')).toBeNull()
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
      totals: [total({ posted: '-205' })],
      checkpoints: [{ ...flagged.checkpoints[1], asset_id: card.primary_quote_asset_id, source: 'plaid', kind: undefined, transaction_id: null, needs_attention: false, difference: '100' }] }
    server.use(
      http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: card })),
      http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: report })),
    )
    renderReconciliation()
    expect(await screen.findByText(/Waiting for this period’s statement/)).toBeVisible()
    expect(screen.getByText('+$100.00').closest('.text-warn')).toBeNull()
    expect(screen.queryByRole('button', { name: /adjustment/i })).toBeNull()
  })

  it('lets the owner settle a balance they entered for a linked card', async () => {
    const card = { ...account1, account_type: 'credit_card', statement_status: 'unverified' }
    const report = { ...reconciliationReport, statement_status: 'unverified', needs_attention: true,
      totals: [total()],
      checkpoints: [
        { ...flagged.checkpoints[0], observation_id: 9, kind: undefined, transaction_id: null, ledger: '-60', observed_quantity: '-60', difference: '0' },
        { ...flagged.checkpoints[1], source: 'manual', kind: undefined, transaction_id: null, latest: true, can_confirm: true, ledger: '875', difference: '-25' },
      ] }
    server.use(
      http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: card })),
      http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: report })),
    )
    renderReconciliation()
    // The bank's newer figure is not what the owner entered.
    expect((await screen.findByText('−$25.00')).closest('dl')).toHaveTextContent(/^You · .*\$850\.00Ledger on report date\$875\.00/)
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
      totals: [total()],
      checkpoints: [{ ...flagged.checkpoints[1], ...preview, latest: true, ledger: '110', observed_quantity: '100', after: '100', can_confirm: true, kind: undefined, transaction_id: null }],
      related: { 1: [{ id: 3, date: '2026-01-02', amount: '10', description: 'Sample fee', source: 'plaid', late: true }] },
    }
    server.use(
      http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: posted.length
        ? { ...reconciliationReport, totals: [total({ posted: '100' })], checkpoints: [{ ...report.checkpoints[0], ledger: '100', difference: '0', can_confirm: false }] }
        : report })),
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
    expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Post −$10.00 on')
    expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('from $110.00 to $100.00')
    fireEvent.click(screen.getByText('Cancel'))
    expect(posted).toHaveLength(0)
    fireEvent.click(screen.getByText('Preview adjustment'))
    fireEvent.click(screen.getByText('Confirm adjustment'))
    expect(await screen.findByText(status === 201 ? /Adjustment recorded/ : /Could not confirm/)).toBeVisible()
    expect(await screen.findByText('Matched')).toBeVisible()
    expect(posted).toEqual([preview])
    expect(screen.queryByText('Confirm adjustment')).toBeNull()
  })

  it.each(['checking', 'credit_card'])('explains an unconfirmed %s opening', async (account_type) => {
    server.use(
      http.get('/api/v1/accounts/:id', () => HttpResponse.json({ data: { ...account1, account_type, balance_unconfirmed: true, balance_complete: false } })),
      http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport, totals: [total()], checkpoints: [] } })),
    )
    renderReconciliation()
    expect(await screen.findByText(/Opening balance unconfirmed/)).toBeVisible()
    expect(await screen.findByLabelText('USD ledger and report')).toHaveTextContent('ReportedNo report yetYour ledger$110.00DifferenceCan’t compare yet')
    expect(screen.queryByText(/Matched|Balance history|Preview adjustment|Some holdings/)).toBeNull()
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
      http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport,
        totals: [total({ posted: '0' }), total({ asset_id: 2, posted: '0' })], checkpoints: [at(7, '10'), { ...at(8, '25'), asset_id: 2 }] } })),
      http.post('/api/v1/accounts/:id/reconciliation/adjustment', async ({ request }) => {
        posted.push(((await request.json()) as { observation_id: number }).observation_id)
        return HttpResponse.json({}, { status: posted.length > accepted ? 409 : 201 })
      }),
    )
    renderReconciliation()
    fireEvent.click(await screen.findByRole('button', { name: 'Preview all adjustments' }))
    expect(screen.getByRole('region', { name: '2 adjustments' })).toHaveTextContent('+$10.00Today $0.00 → $10.00')
    expect(screen.queryByRole('button', { name: 'Preview adjustment' })).toBeNull()
    expect(posted).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: 'Confirm 2 adjustments' }))
    expect(await screen.findByText(notice)).toBeVisible()
    expect(posted).toEqual([7, 8])
  })

  describe('while a newer report is on its way', () => {
    const checkAt = (id: number, difference: string, extra: object = {}) => ({
      ...flagged.checkpoints[1], observation_id: id, latest: true, ledger: '110', observed_quantity: '100', difference,
      current: '110', after: '100', can_confirm: true, kind: undefined, transaction_id: null, ...extra,
    })
    const reportWith = (checkpoints: object[], totals = [total()]) => ({ ...reconciliationReport, totals, checkpoints })
    const later = <T,>() => {
      let answer!: (value: T) => void
      const promise = new Promise<T>((resolve) => { answer = resolve })
      return { promise, answer }
    }
    const comeBack = () => act(async () => {
      window.dispatchEvent(new Event('blur'))
      window.dispatchEvent(new Event('focus'))
    })
    const changeHere = async () => {
      server.use(http.post('/api/v1/accounts/1/reconciliation/statement', () => HttpResponse.json({ data: {} })))
      await act(async () => { await apiClient.post('/accounts/1/reconciliation/statement', {}) })
    }

    it('keeps an open preview when the new report has the same adjustment under a new observation', async () => {
      const next = later<object>()
      let reads = 0
      const posted: unknown[] = []
      server.use(
        http.get('/api/v1/accounts/:id/reconciliation', async () => HttpResponse.json({
          data: reads++ === 0 ? reportWith([checkAt(7, '-10')]) : await next.promise,
        })),
        http.post('/api/v1/accounts/:id/reconciliation/adjustment', async ({ request }) => {
          posted.push(await request.json())
          return HttpResponse.json({}, { status: 201 })
        }),
      )
      renderReconciliation()
      fireEvent.click(await screen.findByRole('button', { name: 'Preview adjustment' }))
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Post −$10.00')
      await comeBack()
      expect(reads).toBe(2)
      await act(async () => { next.answer(reportWith([checkAt(8, '-10')])) })
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Post −$10.00')
      expect(screen.queryByRole('button', { name: 'Preview adjustment' })).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Confirm adjustment' }))
      await waitFor(() => expect(posted).toHaveLength(1))
      expect(posted[0]).toMatchObject({ observation_id: 8, difference: '-10', current: '110' })
    })

    it('does not preview or confirm the earlier figures after a change here until the new report is in', async () => {
      const next = later<object>()
      let reads = 0
      server.use(http.get('/api/v1/accounts/:id/reconciliation', async () => HttpResponse.json({
        data: reads++ === 0 ? reportWith([checkAt(7, '-10')]) : await next.promise,
      })))
      renderReconciliation()
      fireEvent.click(await screen.findByRole('button', { name: 'Preview adjustment' }))
      expect(screen.getByRole('button', { name: 'Confirm adjustment' })).toBeVisible()
      await changeHere()
      expect(reads).toBe(2)
      expect(screen.queryByRole('button', { name: 'Confirm adjustment' })).toBeNull()
      const preview = screen.getByRole('button', { name: 'Preview adjustment' })
      expect(preview).toBeDisabled()
      fireEvent.click(preview)
      expect(screen.queryByText(/Today’s ledger will change/)).toBeNull()
      await act(async () => { next.answer(reportWith([checkAt(8, '-25', { observed_quantity: '85', after: '85' })])) })
      expect(screen.getByRole('button', { name: 'Preview adjustment' })).toBeEnabled()
      fireEvent.click(screen.getByRole('button', { name: 'Preview adjustment' }))
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Post −$25.00')
    })

    it('does not open a preview from an earlier report after a change here until the new report is in', async () => {
      const next = later<object>()
      let reads = 0
      server.use(http.get('/api/v1/accounts/:id/reconciliation', async () => HttpResponse.json({
        data: reads++ === 0 ? reportWith([checkAt(7, '-10')]) : await next.promise,
      })))
      renderReconciliation()
      await screen.findByRole('button', { name: 'Preview adjustment' })
      await changeHere()
      expect(reads).toBe(2)
      const preview = screen.getByRole('button', { name: 'Preview adjustment' })
      expect(preview).toBeDisabled()
      fireEvent.click(preview)
      expect(screen.queryByText(/Today’s ledger will change/)).toBeNull()
      await act(async () => { next.answer(reportWith([checkAt(8, '-25', { observed_quantity: '85', after: '85' })])) })
      fireEvent.click(screen.getByRole('button', { name: 'Preview adjustment' }))
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Post −$25.00')
    })

    it('keeps an open preview when coming back finds the same figures', async () => {
      const next = later<object>()
      let reads = 0
      server.use(http.get('/api/v1/accounts/:id/reconciliation', async () => HttpResponse.json({
        data: reads++ === 0 ? reportWith([checkAt(7, '-10')]) : await next.promise,
      })))
      renderReconciliation()
      fireEvent.click(await screen.findByRole('button', { name: 'Preview adjustment' }))
      await comeBack()
      await act(async () => { next.answer(reportWith([checkAt(7, '-10')])) })
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Post −$10.00')
      expect(screen.getByRole('button', { name: 'Confirm adjustment' })).toBeVisible()
    })

    it('stops an open preview from confirming when coming back finds a different difference', async () => {
      const next = later<object>()
      let reads = 0
      server.use(http.get('/api/v1/accounts/:id/reconciliation', async () => HttpResponse.json({
        data: reads++ === 0 ? reportWith([checkAt(7, '-10')]) : await next.promise,
      })))
      renderReconciliation()
      fireEvent.click(await screen.findByRole('button', { name: 'Preview adjustment' }))
      await comeBack()
      await act(async () => { next.answer(reportWith([checkAt(7, '-25', { observed_quantity: '85', after: '85' })])) })
      expect(screen.queryByRole('button', { name: 'Confirm adjustment' })).toBeNull()
      expect(screen.queryByText(/Today’s ledger will change/)).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Preview adjustment' }))
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Post −$25.00')
    })

    it('keeps and drops Preview all adjustments by the same rules', async () => {
      const at = (id: number, difference: string) => checkAt(id, difference, {
        ledger: '0', observed_quantity: difference, current: '0', after: difference, asset_id: id === 8 ? 2 : 1,
      })
      const totals = [total({ posted: '0' }), total({ asset_id: 2, posted: '0' })]
      const next = later<object>()
      let reads = 0
      let second = [at(7, '10'), at(8, '25')]
      server.use(http.get('/api/v1/accounts/:id/reconciliation', async () => HttpResponse.json({
        data: reads++ === 0
          ? reportWith([at(7, '10'), at(8, '25')], totals)
          : await next.promise,
      })))
      renderReconciliation()
      fireEvent.click(await screen.findByRole('button', { name: 'Preview all adjustments' }))
      expect(screen.getByRole('region', { name: '2 adjustments' })).toBeVisible()
      await comeBack()
      await act(async () => { next.answer(reportWith(second, totals)) })
      expect(screen.getByRole('region', { name: '2 adjustments' })).toBeVisible()
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
      expect(screen.getByRole('button', { name: 'Preview all adjustments' })).toBeVisible()

      second = [at(7, '10'), at(8, '30')]
      const changed = later<object>()
      server.use(http.get('/api/v1/accounts/:id/reconciliation', async () => HttpResponse.json({
        data: await changed.promise,
      })))
      await comeBack()
      fireEvent.click(screen.getByRole('button', { name: 'Preview all adjustments' }))
      expect(screen.getByRole('region', { name: '2 adjustments' })).toBeVisible()
      await act(async () => { changed.answer(reportWith(second, totals)) })
      expect(screen.queryByRole('button', { name: 'Confirm 2 adjustments' })).toBeNull()
      expect(screen.getByRole('button', { name: 'Preview all adjustments' })).toBeVisible()
    })

    it('does not preview or confirm all adjustments from figures outdated by a change here', async () => {
      const at = (id: number, difference: string) => checkAt(id, difference, {
        ledger: '0', observed_quantity: difference, current: '0', after: difference, asset_id: id === 8 ? 2 : 1,
      })
      const totals = [total({ posted: '0' }), total({ asset_id: 2, posted: '0' })]
      const next = later<object>()
      let reads = 0
      server.use(http.get('/api/v1/accounts/:id/reconciliation', async () => HttpResponse.json({
        data: reads++ === 0 ? reportWith([at(7, '10'), at(8, '25')], totals) : await next.promise,
      })))
      renderReconciliation()
      fireEvent.click(await screen.findByRole('button', { name: 'Preview all adjustments' }))
      expect(screen.getByRole('button', { name: 'Confirm 2 adjustments' })).toBeVisible()
      await changeHere()
      expect(reads).toBe(2)
      expect(screen.queryByRole('button', { name: 'Confirm 2 adjustments' })).toBeNull()
      const preview = screen.getByRole('button', { name: 'Preview all adjustments' })
      expect(preview).toBeDisabled()
      fireEvent.click(preview)
      expect(screen.queryByRole('region', { name: '2 adjustments' })).toBeNull()
    })
  })

  it('lists unmatched transfers under a mismatched checkpoint and links each row to the transaction', async () => {
    const report = {
      ...reconciliationReport,
      totals: [total()],
      checkpoints: [{
        ...flagged.checkpoints[1], latest: true, ledger: '110', observed_quantity: '100', difference: '-10',
        current: '110', after: '100', can_confirm: true, kind: undefined, transaction_id: null,
        unmatched_transfers: [{ id: 42, date: '2026-05-01', description: 'Move to external', amount: '-250.00' }],
      }],
    }
    server.use(http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: report })))
    renderReconciliation()
    const link = await screen.findByRole('link', { name: /Move to external/ })
    expect(link).toHaveAttribute('href', '/accounts/1?transaction=42')
    expect(link.closest('li')).toHaveTextContent(/^Unmatched transferMove to external · May 1(, 2026)?−\$250\.00$/)
  })

  it('shows no unmatched transfer section when the mismatched checkpoint has none', async () => {
    const report = {
      ...reconciliationReport,
      totals: [total()],
      checkpoints: [{
        ...flagged.checkpoints[1], latest: true, ledger: '110', observed_quantity: '100', difference: '-10',
        current: '110', after: '100', can_confirm: true, kind: undefined, transaction_id: null,
        unmatched_transfers: [],
      }],
    }
    server.use(http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: report })))
    renderReconciliation()
    expect(await screen.findByRole('button', { name: 'Preview adjustment' })).toBeVisible()
    expect(screen.queryByText('Unmatched transfer')).toBeNull()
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

  it('folds reports in a row that repeat a matched balance', async () => {
    const plain = (id: number, day: number, observed: string, fields: object = {}) => ({
      ...reconciliationReport.checkpoints[0], observation_id: id, as_of: `2026-05-${String(day).padStart(2, '0')}T20:00:00Z`,
      observed_quantity: observed, prior_fold: observed, ledger: observed, delta: '0', difference: '0', kind: undefined, transaction_id: null, ...fields,
    })
    server.use(http.get('/api/v1/accounts/:id/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport, checkpoints: [
      plain(9, 9, '40'),
      plain(8, 8, '0'),
      plain(20, 8, '3', { asset_id: 2 }),
      plain(7, 7, '0.00'),
      plain(6, 6, '0'),
      plain(5, 5, '0', { source: 'manual' }),
      plain(4, 4, '0', { prior_fold: '10', delta: '-10', kind: 'adjustment', transaction_id: 4, acknowledged_note: 'fee' }),
      plain(3, 3, '0'),
    ] } })))
    renderReconciliation()
    const title = await screen.findByText('Balance history (8)')
    expect(title.closest('details')).not.toHaveAttribute('open')
    fireEvent.click(title)
    const table = await screen.findByRole('table')
    const rows = () => within(table).getAllByRole('row').slice(1).map((row) => row.textContent)
    expect(rows()).toHaveLength(6)
    expect(rows()[1]).toMatch(/^USD cash · \$0\.00 unchangedYour bank · May 6–8(, 2026)? · 3 reportsView reports$/)
    fireEvent.click(within(table).getByRole('button', { name: 'View reports' }))
    expect(rows()).toHaveLength(9)
    expect(rows()[3]).toMatch(/^May 7.*Your bank\$0\.00/)
    fireEvent.click(within(table).getByRole('button', { name: 'Hide reports' }))
    expect(rows()).toHaveLength(6)
  })

  describe('brokerage', () => {
    const asset = (id: number, symbol: string, kind = 'equity') => ({ asset_id: id, symbol, kind, quantity: '1', value: '10' })
    const show = (report: object, account: object = {}) => {
      server.use(
        http.get('/api/v1/accounts/1', () => HttpResponse.json({ data: { ...account1, name: 'Stock plan', account_type: 'investment', last_observed_at: '2026-05-08T20:00:00Z',
          last_observed_source: 'plaid', last_observed_balance: '0', positions: [asset(1, 'USD', 'fiat'), { ...asset(2, 'ACME'), vesting_state: 'complete' }, asset(3, 'BRIO'), asset(4, 'LUMA')], ...account } })),
        http.get('/api/v1/accounts/1/reconciliation', () => HttpResponse.json({ data: { ...reconciliationReport, checkpoints: [], ...report } })),
      )
      renderReconciliation()
    }
    const reported = (fields: object = {}) => ({ quantity: '12', as_of: '2026-05-08T20:00:00Z', source: 'plaid', ledger: '12', difference: '0', observation_id: 30, ...fields })
    const vesting = { quantity: '50', vested_quantity: '35', unvested_quantity: '15', unknown_vesting_quantity: '0', vesting_state: 'complete', observation_id: undefined }
    const cash = total({ posted: '0', entries: 0, reported: reported({ quantity: '0', ledger: '0' }) })
    const row = (name: string) => screen.getByLabelText(`${name} ledger and report`)

    it('says what cannot be compared when only the bank lists the shares', async () => {
      show({ totals: [cash, total({ asset_id: 2, posted: '0', entries: 0, reported: reported({ ...vesting, ledger: '0', difference: undefined }) })] })
      const sections = (await screen.findAllByRole('heading', { level: 3 })).map((heading) => heading.textContent)
      expect(sections).toEqual(['Stocks', 'RSUs · Not in your balance', 'Cash'])
      expect(row('ACME')).toHaveTextContent('Reported35 vested shares50 total · 15 unvestedLedger on report dateNo transactionsDifferenceCan’t compare yet')
      expect(screen.getByText(/^Import a statement with ACME transactions/)).toHaveTextContent('to compare the 35 vested shares.')
      expect(screen.getByRole('region', { name: 'RSUs' })).toHaveTextContent('ACME15 unvested')
      expect(row('USD')).toHaveTextContent('Reported$0.00Ledger on report date$0.00DifferenceMatched')
      // Only the cash matches, and nothing on the page says more than that.
      expect(screen.getAllByText(/Matched|match/)).toHaveLength(1)
      const balance = screen.getByLabelText('Account balance').parentElement!
      expect(balance).toHaveTextContent('Vested shares and cash')
      expect(balance).not.toHaveTextContent('reported')
      expect(screen.queryByRole('button', { name: 'Import' })).toBeNull()
    })

    it('reviews a difference that has no report to adjust from', async () => {
      show({ related: { 2: [{ id: 3, date: '2026-05-02', amount: '37', description: 'Sample release', source: 'csv' }] }, totals: [
        cash,
        total({ asset_id: 3, posted: '12', reported: reported() }),
        total({ asset_id: 4, posted: '0', reported: reported({ quantity: '1', ledger: '0', difference: '1' }) }),
        total({ asset_id: 2, posted: '38', pending: '-1', reported: reported({ ...vesting, ledger: '37', difference: '-2' }) }),
      ] })
      expect(await screen.findByText('2 differences')).toBeVisible()
      const stocks = within(screen.getByRole('region', { name: 'Stocks' }))
      expect(stocks.getAllByRole('heading', { level: 4 }).map((h) => h.textContent)).toEqual(['LUMA', 'ACME', 'BRIO'])
      expect(row('ACME')).toHaveTextContent('37 sharesPosted today 38 shares · Pending −1 shareDifference−2 sharesMore in your ledger')
      expect(row('LUMA')).toHaveTextContent('Reported1 shareLedger on report date0 sharesDifference+1 shareFewer in your ledger')
      expect(row('BRIO')).toHaveTextContent('Matched')
      expect(screen.getByText(/^Review ACME transactions/)).toHaveTextContent('can’t be used to post an adjustment')
      expect(screen.queryByRole('button', { name: /adjustment/ })).toBeNull()
      fireEvent.click(screen.getByText('Related transactions (1)'))
      expect(screen.getByRole('link', { name: /Sample release/ })).toHaveAttribute('href', '/accounts/1?transaction=3')
    })

    const statement = { ...flagged.checkpoints[1], observation_id: 7, asset_id: 2, source: 'statement', report_kind: 'position', as_of: '2026-05-08T00:00:00Z',
      kind: undefined, transaction_id: null, needs_attention: false, latest: true, can_confirm: true, observed_quantity: '35', ledger: '32', difference: '3', current: '32', after: '35' }

    it('previews an adjustment in shares', async () => {
      show({ checkpoints: [statement], totals: [total({ asset_id: 2, posted: '32',
        reported: reported({ ...vesting, quantity: '35', as_of: statement.as_of, source: 'statement', ledger: '32', difference: '3', observation_id: 7 }) })] })
      fireEvent.click(await screen.findByRole('button', { name: 'Preview adjustment' }))
      expect(row('ACME')).toHaveTextContent('Reported35 vested shares50 total · 15 unvested')
      expect(screen.getByText(/Your statement · May 8/)).toBeVisible()
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent(/^Add 3 ACME shares on May 8(, 2026)?\. Today’s ledger will change from 32 to 35 shares\.$/)
    })

    it('names the split that a difference looks like and records that', async () => {
      const split = { after: '8', before: '1' }
      const preview = { observation_id: 8, asset_id: 2, difference: '147', current: '21' }
      const posted: unknown[] = []
      server.use(http.post('/api/v1/accounts/:id/reconciliation/adjustment', async ({ request }) => {
        posted.push(await request.json())
        return HttpResponse.json({}, { status: 201 })
      }))
      show({ checkpoints: [{ ...statement, ...preview, source: 'plaid', observed_quantity: '168', ledger: '21', after: '168', split }],
        totals: [total({ asset_id: 2, posted: '21', reported: reported({ quantity: '168', ledger: '21', difference: '147', observation_id: 8 }) })] })
      expect(await screen.findByText('Looks like a stock split, 8 for 1.')).toBeVisible()
      fireEvent.click(screen.getByRole('button', { name: 'Preview split' }))
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('Add 147 ACME shares. Today’s ledger will change from 21 to 168 shares.')
      expect(screen.getByText(/no deposit, income or gain/)).toBeVisible()
      fireEvent.click(screen.getByRole('button', { name: 'Confirm split' }))
      expect(await screen.findByText('Stock split recorded. The ledger has been updated.')).toBeVisible()
      expect(posted).toEqual([{ ...preview, split }])
    })

    it('keeps an older statement’s adjustment off a newer report in parts', async () => {
      show({ checkpoints: [statement], totals: [total({ asset_id: 2, posted: '32', reported: reported({ ...vesting, vested_quantity: '40', unvested_quantity: '10', ledger: '32', difference: '8' }) })] })
      await screen.findByText('1 difference')
      expect(row('ACME')).toHaveTextContent('40 vested shares')
      const button = screen.getByRole('button', { name: 'Preview adjustment' })
      const own = screen.getByText(/Your statement · May 8/).closest('dl')!
      expect(own).toHaveTextContent('35 sharesLedger on report date32 sharesDifference+3 shares')
      expect(own.compareDocumentPosition(button)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
      fireEvent.click(button)
      expect(screen.getByText(/Today’s ledger will change/)).toHaveTextContent('from 32 to 35 shares')
    })

    it('never guesses how much of a holding is owned', async () => {
      show({ totals: [
        total({ asset_id: 2, posted: '20', reported: reported({ ...vesting, vested_quantity: '10', unvested_quantity: '0', unknown_vesting_quantity: '40', vesting_state: 'partial', ledger: '20', difference: undefined }) }),
        total({ asset_id: 3, posted: '4', pending: '0' }),
        total({ asset_id: 4, posted: '0', pending: '0' }),
      ] })
      await screen.findByText(/does not say how many ACME shares have vested/)
      expect(row('ACME')).toHaveTextContent('50 shares10 vested · 40 vesting unknownLedger on report date20 sharesDifferenceCan’t compare yet')
      expect(row('BRIO')).toHaveTextContent('ReportedNo report yetLedger on report date4 sharesDifferenceCan’t compare yet')
      expect(screen.queryByText('LUMA')).toBeNull()
    })

    it.each([
      ['what has vested is recorded', { ledger: '35', difference: '0' }, 'Matched'],
      ['nothing can be compared', { ledger: '0', difference: undefined }, 'Can’t compare yet'],
    ])('does not ask for an adjustment when %s', async (_, fields, says) => {
      const cp = { ...flagged.checkpoints[1], asset_id: 2, observation_id: 30, transaction_id: null, kind: undefined, needs_attention: false,
        latest: true, observed_quantity: '50', ledger: fields.ledger, difference: '15', can_confirm: false }
      show({ checkpoints: [cp], totals: [total({ asset_id: 2, posted: fields.ledger, reported: reported({ ...vesting, observation_id: 30, ...fields }) })] })
      expect(await screen.findByText(says)).toBeVisible()
      expect(screen.queryByText(/before adjusting|1 difference/)).toBeNull()
    })

    it('asks for a review when entries reach the whole total but only part is owned', async () => {
      const cp = { ...flagged.checkpoints[1], asset_id: 2, observation_id: 30, transaction_id: null, kind: undefined, needs_attention: false,
        latest: true, observed_quantity: '50', ledger: '50', difference: '0', can_confirm: false }
      show({ checkpoints: [cp], totals: [total({ asset_id: 2, posted: '50', reported: reported({ ...vesting, observation_id: 30, ledger: '50', difference: '-15' }) })] })
      expect(await screen.findByText('1 difference')).toBeVisible()
      expect(row('ACME')).toHaveTextContent('Reported35 vested shares50 total · 15 unvestedLedger on report date50 sharesDifference−15 sharesMore in your ledger')
      expect(screen.getByText(/^Review ACME transactions/)).toBeVisible()
      expect(screen.queryByText('Matched')).toBeNull()
      expect(screen.queryByRole('button', { name: /adjustment/ })).toBeNull()
    })

    it('names the awards that the ledger holds', async () => {
      show({ totals: [total({ asset_id: 2, posted: '52', reported: reported({ ...vesting, ledger: '50', difference: '0' }) })] })
      await screen.findByText('Matched')
      expect(row('ACME')).toHaveTextContent('Reported35 vested shares50 total · 15 unvestedLedger on report date50 sharesIncludes 15 unvested · Posted today 52 shares')
    })
  })
})
