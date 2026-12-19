import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { delay, http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import { useTransactionsStore } from '../store/transactionsStore'
import { TransactionsPage } from './TransactionsPage'

const API = '/api/v1'

function analysisJob(overrides: Record<string, unknown> = {}) {
  return {
    id: 1, state: 'running', reanalyze: false,
    total_groups: 1, completed_groups: 0, remaining_groups: 1, failed_groups: 0,
    batches: 0, created_at: '2026-12-15T20:00:00Z', updated_at: '2026-12-15T20:00:00Z',
    ...overrides,
  }
}

// A row the bank named and nobody renamed: the raw string is its name.
const bankRow = { ...fx.transaction1, merchant_name: null, description_clean: null }

describe('TransactionsPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('renders the transaction list without a stuck loading state or error banner', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
  })

  // #371: a proposed transfer-match pair surfaces as a banner; opening the
  // review modal and confirming it calls the confirm endpoint with both
  // transaction ids, and nothing links until that click happens.
  it('surfaces a proposed transfer match and confirms it on demand', async () => {
    const leg2 = { ...fx.transaction1, id: 2, amount: '50.000000000000000000' }
    server.use(
      http.get(`${API}/transfers/candidates`, () =>
        HttpResponse.json({
          data: [{ transaction_a: fx.transaction1, transaction_b: leg2, counts_in_reports: true }],
          total: 1,
        }),
      ),
    )

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()

    expect(
      await screen.findByText(
        /1 possible transfer between your own accounts is not filed under Transfer, so it still counts in income and spending/i,
      ),
    ).toBeInTheDocument()
    fireEvent.click(await screen.findByRole('button', { name: /review it/i }))

    expect(await screen.findByRole('button', { name: /confirm match/i })).toBeInTheDocument()

    let confirmedBody: unknown = null
    server.use(
      http.post(`${API}/transfers/confirm`, async ({ request }) => {
        confirmedBody = await request.json()
        return HttpResponse.json({
          data: {
            transaction_a: { ...fx.transaction1, is_transfer: true },
            transaction_b: { ...leg2, is_transfer: true },
            counts_in_reports: false,
          },
        })
      }),
    )

    fireEvent.click(screen.getByRole('button', { name: /confirm match/i }))

    await waitFor(() => {
      expect(confirmedBody).toEqual({ transaction_id_a: fx.transaction1.id, transaction_id_b: leg2.id })
    })
    expect(await screen.findByText(/matched as a transfer/i)).toBeInTheDocument()
  })

  // #510: a wrong proposal can be rejected. The dismiss endpoint gets both
  // ids, a failed save shows an error and can be retried, and once the
  // server stops proposing the pair the banner goes away.
  it('dismisses a wrong transfer proposal with error and retry', async () => {
    const leg2 = { ...fx.transaction1, id: 2, amount: '50.000000000000000000' }
    let proposed = true
    let attempts = 0
    let dismissedBody: unknown = null
    server.use(
      http.get(`${API}/transfers/candidates`, () =>
        HttpResponse.json({
          data: proposed ? [{ transaction_a: fx.transaction1, transaction_b: leg2, counts_in_reports: true }] : [],
          total: proposed ? 1 : 0,
        }),
      ),
      http.post(`${API}/transfers/dismiss`, async ({ request }) => {
        attempts += 1
        if (attempts === 1) {
          return HttpResponse.json({ error: 'database unavailable', code: 'INTERNAL' }, { status: 500 })
        }
        dismissedBody = await request.json()
        proposed = false
        return new HttpResponse(null, { status: 204 })
      }),
    )

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    fireEvent.click(await screen.findByRole('button', { name: /review it/i }))

    fireEvent.click(await screen.findByRole('button', { name: /not a transfer/i }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/couldn't save that decision: database unavailable\. try again/i)
    expect(proposed).toBe(true)

    fireEvent.click(screen.getByRole('button', { name: /not a transfer/i }))
    await waitFor(() => {
      expect(dismissedBody).toEqual({ transaction_id_a: fx.transaction1.id, transaction_id_b: leg2.id })
    })
    expect(await screen.findByText(/both transactions keep their categories/i)).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /done/i }))
    await waitFor(() => {
      expect(screen.queryByText(/not filed under Transfer/i)).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /possible transfers/i })).not.toBeInTheDocument()
    })
  })

  it('counts only candidates that still affect reports in the banner and chip', async () => {
    const leg2 = { ...fx.transaction1, id: 2, amount: '50.000000000000000000' }
    const leg3 = { ...fx.transaction1, id: 3, amount: '25.000000000000000000' }
    const leg4 = { ...fx.transaction1, id: 4, amount: '10.000000000000000000' }
    server.use(
      http.get(`${API}/transfers/candidates`, () =>
        HttpResponse.json({
          data: [
            { transaction_a: fx.transaction1, transaction_b: leg2, counts_in_reports: true },
            { transaction_a: fx.transaction1, transaction_b: leg3, counts_in_reports: true },
            { transaction_a: fx.transaction1, transaction_b: leg4, counts_in_reports: false },
          ],
          total: 3,
        }),
      ),
    )

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()

    expect(
      await screen.findByText(
        /2 possible transfers between your own accounts are not filed under Transfer, so they still count in income and spending/i,
      ),
    ).toBeInTheDocument()
    const chip = screen.getByRole('button', { name: /possible transfers/i })
    expect(chip).toHaveTextContent('Possible transfers· 2')
  })

  it('shows no banner when all candidates have counts_in_reports=false but keeps the chip and modal', async () => {
    const leg2 = { ...fx.transaction1, id: 2, amount: '50.000000000000000000' }
    server.use(
      http.get(`${API}/transfers/candidates`, () =>
        HttpResponse.json({
          data: [{ transaction_a: fx.transaction1, transaction_b: leg2, counts_in_reports: false }],
          total: 1,
        }),
      ),
    )

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()

    const chip = await screen.findByRole('button', { name: /possible transfers/i })
    expect(chip).toHaveTextContent(/^Possible transfers$/)
    expect(screen.queryByText(/not filed under Transfer/i)).not.toBeInTheDocument()

    fireEvent.click(chip)
    expect(await screen.findByRole('dialog', { name: 'Possible transfers' })).toBeInTheDocument()
    expect(screen.getByText(/pairs already filed under Transfer are left out of income and spending/i)).toBeInTheDocument()
    expect(screen.queryByText('Still counts')).not.toBeInTheDocument()
  })

  // #953: filing the last counting side under Transfer from the list clears
  // the banner without a reload; the chip stays without a number.
  it('re-reads candidates after a row category change', async () => {
    const row = { ...bankRow, id: 61, description: 'XFER OUT', category_id: null }
    const leg2 = { ...bankRow, id: 62, amount: '50.000000000000000000' }
    let filed = false
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })),
      http.get(`${API}/transfers/candidates`, () =>
        HttpResponse.json({ data: [{ transaction_a: row, transaction_b: leg2, counts_in_reports: !filed }], total: 1 }),
      ),
      http.patch(`${API}/transactions/61`, () => {
        filed = true
        return HttpResponse.json({ data: { ...row, category_id: fx.categoryIncome.id } })
      }),
    )

    renderPage(<TransactionsPage />)
    expect(await screen.findByText(/1 possible transfer between your own accounts is not filed under Transfer/i)).toBeInTheDocument()

    fireEvent.click(screen.getAllByRole('button', { name: 'Category for XFER OUT' })[0])
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Category for XFER OUT' })).getByRole('option', { name: 'Income' }))

    await waitFor(() => expect(screen.queryByText(/not filed under Transfer/i)).not.toBeInTheDocument())
    expect(screen.getByRole('button', { name: /possible transfers/i })).toHaveTextContent(/^Possible transfers$/)
  })
})

// #424: the daily review journey against a stateful fake of the review API.
describe('TransactionsPage review inbox (#424)', () => {
  beforeEach(() => {
    resetStores()
  })

  const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
  const open = async () => fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
  const pick = async (label: string, option: string) => {
    fireEvent.click(await screen.findByRole('button', { name: label }))
    fireEvent.click(screen.getByRole('option', { name: option }))
  }

  it('applies rule-only changes once and offers undo', async () => {
    const calls: unknown[] = []
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as { dry_run?: boolean }
        calls.push(body)
        return HttpResponse.json({ data: { scanned: 5, updated: 2, recategorized: 2, tagged: 1, skipped_manual: 1, dry_run: !!body.dry_run, run_id: body.dry_run ? undefined : 8 } })
      }),
      http.post(`${API}/categorization-rules/apply-runs/8/undo`, () => HttpResponse.json({ data: { rows_restored: 2 } })),
    )
    renderPage(<TransactionsPage />)
    await open()
    await screen.findByText('2 would change category, 1 with tag changes')
    expect(screen.queryByText(/scanned|Nothing has been changed/)).toBeNull()
    press('Apply')
    await screen.findByText('2 changed category, 1 with tag changes.')
    press('Undo')
    await screen.findByText(/2 transactions are back/)
    expect(calls).toEqual([{ scope: 'organize', dry_run: true }, { scope: 'organize' }])
  })

  it('offers Analyze new merchants on open and resumes after a provider stop on Try again', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const actions: string[] = []
    let previews = 0
    let retried = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        expect(body.dry_run).toBe(true)
        previews++
        const base = { dry_run: true, scanned: 21, updated: 0, skipped_manual: 0, model: 'openai / demo' }
        if (previews === 1) return HttpResponse.json({ data: { ...base, analysis_key: 'k0', pending_patterns: 21 } })
        if (previews === 2) return HttpResponse.json({ data: { ...base, pending_patterns: 1 } })
        return HttpResponse.json({ data: { ...base, pending_patterns: 0 } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: analysisJob({ id: 1, total_groups: 21, completed_groups: 20, remaining_groups: 1 }) })
        }
        actions.push(String(body.action))
        if (body.action === 'retry') {
          retried = true
          return HttpResponse.json({ data: analysisJob({ id: 1, total_groups: 21, completed_groups: 20, remaining_groups: 1 }) })
        }
        return HttpResponse.json({ data: analysisJob({ id: 1, state: 'failed', error_code: 'ANALYSIS_TRUNCATED' }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: analysisJob(retried
        ? { id: 1, state: 'completed', total_groups: 21, completed_groups: 21, remaining_groups: 0, failed_groups: 0 }
        : { id: 1, state: 'failed', error_code: 'ANALYSIS_TRUNCATED', total_groups: 21, completed_groups: 20, remaining_groups: 1, failed_groups: 1 }) })),
    )
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
    expect(screen.getByText(/21 groups not analyzed yet/)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Re-analyze all merchants' })).toBeVisible()
    expect(screen.queryByText('Nothing to organize.')).toBeNull()
    expect(bodies).toEqual([{ scope: 'organize', dry_run: true }])
    fireEvent.click(screen.getByRole('button', { name: 'Analyze new merchants' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The model hit its output limit. Try another model in Settings. 1 group not analyzed.')
    expect(alert).not.toHaveTextContent(/private/)
    expect(starts).toEqual([{ action: 'start', analysis_key: 'k0' }])
    expect(bodies.some(b => b.analyze)).toBe(false)
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('Nothing to organize.')).toBeVisible()
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(actions).toEqual(['retry'])
    expect(starts).toEqual([{ action: 'start', analysis_key: 'k0' }])
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('sends nothing on open when no model is confirmed in Settings', async () => {
    const bodies: { analyze?: boolean }[] = []
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      bodies.push(await request.json() as { analyze?: boolean })
      return HttpResponse.json({ data: { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, analysis_key: 'k0', pending_patterns: 2,
        options: [{ id: 1, name: 'Dining', can_parent: true, budget: 'Dining' }],
        groups: [{ key: 'cafe', merchant: 'Cafe', count: 2, unreviewed: 2, account_id: 1, source: 'plaid', direction: 'debit',
          amount: '-8', symbol: 'USD', from: 'Uncategorized', to: 'Uncategorized', review: true, blocked: true, no_suggestion: true,
          budget_from: 'Dining', budget_to: 'Dining', sample: 'sample', reason: 'No reliable match' }] } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(bodies).toEqual([{ scope: 'organize', dry_run: true }])
  })

  it('keeps saved suggestions when the model returns unusable ones', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const preview = { dry_run: true, scanned: 23, updated: 0, skipped_manual: 0, model: 'openai / demo' }
    let previews = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        previews++
        if (previews === 1) return HttpResponse.json({ data: { ...preview, analysis_key: 'start', pending_patterns: 3 } })
        return HttpResponse.json({ data: { ...preview, pending_patterns: 1,
          groups: [{ key: 'saved', merchant: 'Shop', from: 'Dining', to: 'Shopping', count: 2, unreviewed: 2,
            review: false, changes_category: true, marks_reviewed: true }] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        starts.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: analysisJob({ id: 1, total_groups: 2, completed_groups: 1, remaining_groups: 1 }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: analysisJob({
        id: 1, state: 'failed', error_code: 'ANALYSIS_INVALID', total_groups: 2, completed_groups: 1, remaining_groups: 1, failed_groups: 1,
      }) })),
    )
    renderPage(<TransactionsPage />)
    await open()
    fireEvent.click(await screen.findByRole('button', { name: 'Analyze new merchants' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('The model returned unusable suggestions. 1 group not analyzed.')
    expect(await screen.findByText('Ready · 2 transactions')).toBeVisible()
    expect(starts).toEqual([{ action: 'start', analysis_key: 'start' }])
    expect(bodies.some(b => b.analyze)).toBe(false)
    press('Continue')
    expect(screen.getByText('Dining → Shopping')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Apply to 2 transactions' })).toBeEnabled()
  })

  it('skips an unusable batch, analyzes the rest and retries only the skipped groups', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const actions: string[] = []
    let previews = 0
    let current = analysisJob({ id: 1, total_groups: 5, completed_groups: 4, remaining_groups: 1 })
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        previews++
        const base = { dry_run: true, scanned: 5, updated: 0, skipped_manual: 0, model: 'openai / demo' }
        if (previews === 1) return HttpResponse.json({ data: { ...base, analysis_key: 'k0', pending_patterns: 5 } })
        if (previews === 2) return HttpResponse.json({ data: { ...base, pending_patterns: 1 } })
        return HttpResponse.json({ data: { ...base, pending_patterns: 0 } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.action === 'start') {
          starts.push(body)
          return HttpResponse.json({ data: current })
        }
        actions.push(String(body.action))
        if (body.action === 'retry') {
          current = analysisJob({ id: 1, total_groups: 5, completed_groups: 4, remaining_groups: 1, failed_groups: 0 })
          return HttpResponse.json({ data: current })
        }
        return HttpResponse.json({ data: analysisJob({ id: 1, state: 'failed', error_code: 'ANALYSIS_INVALID', total_groups: 5, completed_groups: 4, remaining_groups: 1, failed_groups: 1 }) })
      }),
      http.get(`${API}/categorization-rules/analysis`, () => HttpResponse.json({ data: actions.includes('retry')
        ? analysisJob({ id: 1, state: 'completed', total_groups: 5, completed_groups: 5, remaining_groups: 0, failed_groups: 0 })
        : analysisJob({ id: 1, state: 'failed', error_code: 'ANALYSIS_INVALID', total_groups: 5, completed_groups: 4, remaining_groups: 1, failed_groups: 1 }) })),
    )
    renderPage(<TransactionsPage />)
    await open()
    fireEvent.click(await screen.findByRole('button', { name: 'Analyze new merchants' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The model returned unusable suggestions. 1 group not analyzed.')
    expect(starts).toEqual([{ action: 'start', analysis_key: 'k0' }])
    expect(bodies.some(b => b.analyze)).toBe(false)
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('Nothing to organize.')).toBeVisible()
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(actions).toEqual(['retry'])
    expect(starts).toEqual([{ action: 'start', analysis_key: 'k0' }])
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('confirms a proposed category, then applies only the groups chosen', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    let previews = 0
    const group = { key: 'cafe', merchant: 'Cafe', count: 3, unreviewed: 3, account_id: 1, source: 'plaid',
      direction: 'debit', amount: '-108', symbol: 'USD', from: 'Dining', to: 'Coffee', create: true,
      parent: 'Dining', review: true, changes_category: true, budget_from: 'Dining', budget_to: 'Dining', sample: 'sample', reason: 'Recurring' }
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        if (!body.dry_run) {
          return HttpResponse.json({ data: { scanned: 4, skipped_manual: 0, updated: 3, recategorized: 3, dry_run: false, run_id: 9 } })
        }
        previews++
        if (previews === 1) {
          return HttpResponse.json({ data: { scanned: 4, skipped_manual: 0, updated: 0, recategorized: 0, dry_run: true,
            model: 'openai / demo', analysis_key: 'consent', pending_patterns: 2 } })
        }
        return HttpResponse.json({ data: { scanned: 4, skipped_manual: 0, updated: 0, recategorized: 0, dry_run: true,
          model: 'openai / demo', pending_patterns: 0,
          options: [{ id: 1, name: 'Dining', can_parent: true, budget: 'Dining' }],
          groups: [group, { ...group, key: 'store', merchant: 'Store', count: 1, unreviewed: 1, create: false }] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        starts.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: analysisJob({ id: 1, state: 'completed', total_groups: 2, completed_groups: 2, remaining_groups: 0 }) })
      }),
    )
    renderPage(<TransactionsPage />)
    await open()
    const analyzeNew = await screen.findByRole('button', { name: 'Analyze new merchants' })
    expect(bodies).toEqual([{ scope: 'organize', dry_run: true }])
    fireEvent.click(analyzeNew)
    expect(await screen.findByText('Confirm new categories')).toBeVisible()
    expect(screen.queryByText(/API charges|without sending|Optional AI/)).toBeNull()
    press('Continue')
    expect(screen.getByText('Needs your choice · 4 transactions')).toBeVisible()
    const cafe = screen.getByRole('checkbox', { name: 'Cafe · 3 out' })
    expect(cafe).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Category for Cafe' })).toHaveTextContent('Create Dining / Coffee')
    expect(screen.getByRole('button', { name: 'Nothing selected' })).toBeDisabled()
    fireEvent.click(cafe)
    press('Continue')
    expect(screen.getByText('Dining → Dining / Coffee')).toBeVisible()
    expect(screen.getByText('New category · Dining / Coffee')).toBeVisible()
    press('Apply to 3 transactions')
    await screen.findByText('3 changed category.')
    expect(starts).toEqual([{ action: 'start', analysis_key: 'consent' }])
    expect(bodies.slice(-1)).toEqual([
      { scope: 'organize', selected: ['cafe'], choices: {}, creates: { cafe: { name: 'Coffee', parent_id: 1 } } },
    ])
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('shows review-only pending and split rows unchecked without a category picker and submits only review', async () => {
    const calls: Record<string, unknown>[] = []
    const base = { account_id: 1, source: 'plaid', direction: 'debit', amount: '-12', symbol: 'USD',
      from: 'Uncategorized', from_id: 0, to: 'Uncategorized', budget_from: 'No active budget', budget_to: 'No active budget',
      marks_reviewed: true, changes_category: false, changes_tags: false, review: true, sample: 'sample' }
    const ready = { ...base, key: 'ready', merchant: 'Shop', count: 2, unreviewed: 2,
      from: 'Groceries', from_id: 1, to: 'Groceries', review: false, reason: 'Matches the current category' }
    const pending = { ...base, key: 'pending', merchant: 'Late Pending', count: 1, unreviewed: 1,
      review_only: true, status: 'Pending', no_suggestion: true, reason: 'Pending · marks reviewed only' }
    const split = { ...base, key: 'split', merchant: 'Split Cafe', count: 1, unreviewed: 1,
      review_only: true, status: 'Split', no_suggestion: true, reason: 'Split · marks reviewed only' }
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      calls.push(body)
      return HttpResponse.json({ data: { scanned: 4, updated: body.dry_run ? 0 : 4, marked_reviewed: body.dry_run ? 0 : 4,
        dry_run: !!body.dry_run, inbox: { total: 4 }, groups: [ready, pending, split],
        options: [{ id: 1, name: 'Groceries', budget: 'No active budget' }] } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(screen.getByText('Needs your choice · 2 transactions')).toBeVisible()
    expect(screen.getByText('Ready · 2 transactions')).toBeVisible()
    const pendingBox = screen.getByRole('checkbox', { name: 'Late Pending · 1 out' })
    const splitBox = screen.getByRole('checkbox', { name: 'Split Cafe · 1 out' })
    expect(pendingBox).not.toBeChecked()
    expect(splitBox).not.toBeChecked()
    expect(screen.queryByRole('button', { name: 'Category for Late Pending' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Category for Split Cafe' })).toBeNull()
    expect(screen.getByText('Pending · waiting for the bank to post.')).toBeVisible()
    expect(screen.getByText(/This is not an analysis failure\. Pending purchases are not sent for category suggestions until they post\./)).toBeVisible()
    expect(screen.getByText(/Leave it unchecked and keep organizing other transactions; you do not need to mark it reviewed\. To set a category now, close this and choose one on the transaction; it carries over when it posts\./)).toBeVisible()
    expect(screen.getByText('Split · Marks reviewed only. Keeps the current category and splits.')).toBeVisible()
    press('Continue')
    expect(screen.getByText('2 transactions still need review')).toBeVisible()
    press('Back')
    const pendingAgain = screen.getByRole('checkbox', { name: 'Late Pending · 1 out' })
    const splitAgain = screen.getByRole('checkbox', { name: 'Split Cafe · 1 out' })
    fireEvent.click(pendingAgain)
    fireEvent.click(splitAgain)
    expect(pendingAgain).toBeChecked()
    expect(splitAgain).toBeChecked()
    press('Continue')
    expect(screen.getByText('Nothing left to review')).toBeVisible()
    press('Apply to 4 transactions')
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[0]).toEqual({ scope: 'organize', dry_run: true })
    expect(calls[1]).toEqual({ scope: 'organize', selected: ['ready', 'pending', 'split'], choices: {} })
    expect(calls[1]).not.toHaveProperty('creates')
  })

  it('explains a pending uncategorized purchase, continues without ticking it, and submits only other groups', async () => {
    const calls: Record<string, unknown>[] = []
    const base = { account_id: 1, source: 'plaid', direction: 'debit', amount: '-12', symbol: 'USD',
      from: 'Uncategorized', from_id: 0, to: 'Uncategorized', budget_from: 'No active budget', budget_to: 'No active budget',
      marks_reviewed: true, changes_category: false, changes_tags: false, review: true, sample: 'sample' }
    const ready = { ...base, key: 'ready', merchant: 'Corner Market', count: 1, unreviewed: 1,
      to: 'Groceries', changes_category: true, review: false, no_suggestion: false, reason: 'Bank mapping' }
    const pending = { ...base, key: 'waiting', merchant: 'Alder Ferry', count: 1, unreviewed: 1,
      review_only: true, status: 'Pending', no_suggestion: true, reason: 'Pending · waiting for the bank to post; not sent for analysis while pending; marks reviewed only' }
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean, selected?: string[] }
      calls.push(body)
      if (body.dry_run) {
        return HttpResponse.json({ data: { scanned: 2, updated: 1, recategorized: 1, marked_reviewed: 1, skipped_manual: 0,
          dry_run: true, inbox: { total: 2 }, pending_patterns: 0, groups: [ready, pending],
          options: [{ id: 1, name: 'Groceries', budget: 'No active budget' }] } })
      }
      return HttpResponse.json({ data: { scanned: 2, updated: 1, recategorized: 1, marked_reviewed: 1, skipped_manual: 0, dry_run: false, run_id: 12 } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(screen.getByText('Pending · waiting for the bank to post.')).toBeVisible()
    expect(screen.getByText(/This is not an analysis failure\./)).toBeVisible()
    expect(screen.getByText(/you do not need to mark it reviewed\. To set a category now, close this and choose one on the transaction; it carries over when it posts\./)).toBeVisible()
    const waiting = screen.getByRole('checkbox', { name: 'Alder Ferry · 1 out' })
    expect(waiting).not.toBeChecked()
    expect(screen.queryByRole('button', { name: 'Category for Alder Ferry' })).toBeNull()
    expect(screen.getByText('Needs your choice · 1 transaction')).toBeVisible()
    expect(screen.getByText('Ready · 1 transaction')).toBeVisible()
    press('Continue')
    expect(screen.getByText('Uncategorized → Groceries')).toBeVisible()
    expect(screen.getByText('1 transaction still needs review')).toBeVisible()
    press('Apply to 1 transaction')
    await screen.findByText(/1 changed category/)
    expect(calls).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', selected: ['ready'], choices: {} },
    ])
  })

  it('keeps the existing transaction row editor as the manual category path while pending', async () => {
    const row = { ...fx.transaction1, id: 71, description: 'ALDER FERRY', description_clean: 'ALDER FERRY',
      merchant_name: 'Alder Ferry', source: 'plaid', pending: true, category_id: null, categorization_method: null,
      amount: '-23.000000000000000000' }
    let body: unknown = null
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })),
      http.patch(`${API}/transactions/71`, async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ data: { ...row, category_id: fx.categoryGroceries.id, categorization_method: 'manual' } })
      }),
    )
    renderPage(<TransactionsPage />)
    await screen.findByText('Alder Ferry')
    const picker = screen.getAllByRole('button', { name: 'Category for ALDER FERRY' })[0]
    fireEvent.click(picker)
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Category for ALDER FERRY' })).getByRole('option', { name: 'Groceries' }))
    await waitFor(() => expect(body).toEqual({ category_id: fx.categoryGroceries.id }))
    expect(screen.getAllByText('pending', { exact: true }).length).toBeGreaterThan(0)
  })

  it('shows a posted acknowledgement as a category choice or suggestion in Organize', async () => {
    const calls: Record<string, unknown>[] = []
    const base = { account_id: 1, source: 'plaid', direction: 'debit', amount: '-23', symbol: 'USD',
      from: 'Uncategorized', from_id: 0, to: 'Uncategorized', budget_from: 'No active budget', budget_to: 'No active budget',
      marks_reviewed: false, changes_category: false, changes_tags: false, review: true, sample: '2026-05-04 · -23 USD' }
    const suggested = { ...base, key: 'suggested', merchant: 'Cinder Books', count: 1, unreviewed: 0,
      to: 'Dining', changes_category: true, review: false, no_suggestion: false, reason: 'Bank mapping' }
    const reopened = { ...base, key: 'reopened', merchant: 'Alder Ferry', count: 1, unreviewed: 0,
      no_suggestion: true, reason: 'Posted · choose a category' }
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean, selected?: string[] }
      calls.push(body)
      if (body.dry_run) {
        return HttpResponse.json({ data: { scanned: 2, updated: 1, recategorized: 1, skipped_manual: 0,
          dry_run: true, inbox: { total: 0 }, pending_patterns: 0, groups: [suggested, reopened],
          options: [{ id: 1, name: 'Dining', budget: 'No active budget' }] } })
      }
      return HttpResponse.json({ data: { scanned: 2, updated: 2, recategorized: 2, skipped_manual: 0, dry_run: false, run_id: 13 } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(screen.getByText('Needs your choice · 1 transaction')).toBeVisible()
    expect(screen.getByText('Ready · 1 transaction')).toBeVisible()
    expect(screen.getByText('Posted · choose a category')).toBeVisible()
    expect(screen.getByText('Dining · 1 transaction')).toBeVisible()
    expect(screen.queryByRole('checkbox', { name: 'Alder Ferry · 1 out' })).toBeNull()
    await pick('Category for Alder Ferry', 'Dining')
    const chosen = screen.getByRole('checkbox', { name: 'Alder Ferry · 1 out' })
    expect(chosen).toBeChecked()
    press('Continue')
    expect(screen.getByText('Uncategorized → Dining')).toBeVisible()
    expect(screen.getByText('Nothing left to review')).toBeVisible()
    press('Apply to 2 transactions')
    await screen.findByText(/2 changed category/)
    expect(calls[1]).toEqual({ scope: 'organize', selected: ['suggested', 'reopened'], choices: { reopened: 1 } })
  })

  it('lists every group that needs a choice and selects one when its category is picked', async () => {
    const calls: unknown[] = []
    const group = { account_id: 1, source: 'plaid', direction: 'debit', amount: '-12', symbol: 'USD',
      from: 'Dining', from_id: 1, to: 'Dining', budget_from: 'Dining', budget_to: 'Dining', marks_reviewed: true,
      changes_category: false, review: true, reason: 'Bank mapping', sample: 'sample' }
    const groups = [
      { ...group, key: 'transfer', merchant: 'Zelle', count: 4, unreviewed: 4, from: 'Transfer', to: 'Transfer', from_id: 9,
        review: false, reason: 'Filed as Transfer' },
      { ...group, key: 'hold', merchant: 'Market', count: 2, unreviewed: 2, can_keep: true, no_suggestion: true,
        evidence: 'FOOD_AND_DRINK_GROCERIES MEDIUM' },
      { ...group, key: 'blank', merchant: 'Kiosk', count: 1, unreviewed: 1, no_suggestion: true,
        from_id: 0, from: 'Uncategorized', to: 'Uncategorized' },
      { ...group, key: 'conflict', merchant: 'Corner', count: 1, unreviewed: 1, can_keep: true,
        reason: 'Your previous categories for this purchase type differ' },
    ]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      calls.push(body)
      return HttpResponse.json({ data: { scanned: 19, updated: 7, marked_reviewed: 7, recategorized: 1, dry_run: !!body.dry_run,
        inbox: { total: 9 }, pending_patterns: 2, groups, options: [{ id: 1, name: 'Dining', budget: 'Dining' }] } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(calls).toHaveLength(1)
    expect(screen.getByText('Needs your choice · 4 transactions')).toBeVisible()
    expect(screen.getByText('Ready · 4 transactions')).toBeVisible()
    expect(screen.getByText('Your previous categories for this purchase type differ')).toBeVisible()
    expect(screen.queryByRole('checkbox', { name: /Corner/ })).toBeNull()
    const market = screen.getByRole('checkbox', { name: 'Market · 2 out' })
    expect(market).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Category for Market' })).toHaveTextContent('Keep Dining')
    fireEvent.click(market)
    await pick('Category for Kiosk', 'Dining')
    expect(screen.getByRole('checkbox', { name: 'Kiosk · 1 out' })).toBeChecked()
    press('Continue')
    expect(screen.getByText('Uncategorized → Dining')).toBeVisible()
    expect(screen.getByText('6 transactions keep their category')).toBeVisible()
    expect(screen.getByText('2 transactions still need review')).toBeVisible()
    press('Apply to 7 transactions')
    await screen.findByText('1 changed category, 7 marked reviewed. 2 transactions still need review.')
    expect(calls[1]).toEqual({ scope: 'organize', selected: ['transfer', 'hold', 'blank'], choices: { hold: 1, blank: 1 } })
  })

  it('confirms a shared category once, revises linked groups on Back and cancels without writes', async () => {
    const calls: unknown[] = []
    const base = { merchant: 'Oak', count: 3, unreviewed: 3, direction: 'debit', from: 'Dining', from_id: 1,
      to: 'Coffee', amount: '-2.15', symbol: 'USD', create: true, reliable: true, review: true, changes_category: true,
      reason: 'Regular visits', budget_from: 'Dining', budget_to: 'Dining', parent: 'Dining' }
    const groups = [
      { ...base, key: 'a' }, { ...base, key: 'b', merchant: 'Elm', to: 'coffee', amount: '-1.10' },
      { ...base, key: 'c', merchant: 'Fir', symbol: 'EUR' },
    ]
    const options = [{ id: 1, name: 'Dining', can_parent: true, budget: 'Dining' },
      { id: 2, name: 'Travel', can_parent: true, budget: 'Travel' }]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      calls.push(body)
      return HttpResponse.json({ data: { scanned: 9, updated: 0, dry_run: !!body.dry_run, groups, options } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Oak · Elm · Fir')).toBeVisible()
    expect(screen.getByText('-3.25 USD')).toBeVisible()
    expect(screen.getByText('-2.15 EUR')).toBeVisible()
    const input = screen.getByLabelText('Category name')
    fireEvent.change(input, { target: { value: 'Dining' } })
    expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()
    fireEvent.change(input, { target: { value: 'Stops' } })
    fireEvent.change(screen.getByLabelText('Parent category'), { target: { value: '2' } })
    press('Continue')
    fireEvent.click(screen.getByText('Travel / Stops · 9 transactions'))
    const all = await screen.findByRole('checkbox', { name: 'Select all for Travel / Stops' })
    fireEvent.click(all)
    expect(screen.getByRole('button', { name: 'Nothing selected' })).toBeDisabled()
    fireEvent.click(all)
    press('Continue')
    expect(screen.getByText('New category · Travel / Stops')).toBeVisible()
    expect(screen.getByText('Dining → Travel / Stops')).toBeVisible()
    expect(screen.getByText('Budget · Dining → Travel')).toBeVisible()
    press('Back')
    press('Back')
    press('Use existing')
    await pick('Existing category', 'Travel')
    press('Continue')
    press('Continue')
    expect(screen.queryByText(/^New category ·/)).toBeNull()
    expect(screen.getByText('Dining → Travel')).toBeVisible()
    press('Back')
    press('Back')
    press('Decline')
    press('Continue')
    expect(screen.getByText('Needs your choice · 9 transactions')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Nothing selected' })).toBeDisabled()
    press('Close')
    expect(screen.queryByText('Review transactions')).toBeNull()
    expect(calls).toEqual([{ scope: 'organize', dry_run: true }])
  })

  it('proposes a missing parent with its child and keeps report-limited suggestions visible', async () => {
    const calls: Record<string, unknown>[] = []
    const limit = 'Applying this category would change how this investment activity appears in reports; kept as a proposal with reports unchanged'
    const base = { count: 2, unreviewed: 2, direction: 'debit', from: 'Uncategorized', from_id: 0,
      amount: '-20', symbol: 'USD', create: true, reliable: true, review: true, changes_category: true,
      parent: 'Investments', parent_new: true, budget_from: 'No active budget', budget_to: 'No active budget' }
    const groups = [
      { ...base, key: 'rewards', merchant: 'Rewards Activity', to: 'Rewards', reason: 'Regular rewards' },
      { ...base, key: 'dividends', merchant: 'Dividend Activity', to: 'Dividends', reliable: false,
        reason: 'AI 90% · dividend · ' + limit, limitation: limit },
    ]
    const options = [{ id: 1, name: 'Dining', can_parent: true, budget: 'Dining' }]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      calls.push(body)
      return HttpResponse.json({ data: { scanned: 4, updated: body.dry_run ? 0 : 2, recategorized: body.dry_run ? 0 : 2,
        dry_run: !!body.dry_run, run_id: body.dry_run ? undefined : 9, groups, options } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Confirm new categories')).toBeVisible()
    expect(screen.getAllByLabelText('New parent category').map(el => (el as HTMLInputElement).value)).toEqual(['Investments', 'Investments'])
    expect(screen.getByText(/Applying this category would change how this investment activity appears in reports/)).toBeVisible()
    press('Continue')
    expect(screen.getByText(/Needs your choice · 2 transactions/)).toBeVisible()
    press('Continue')
    expect(screen.getByText('New category · Investments / Rewards')).toBeVisible()
    press('Apply to 2 transactions')
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({
      scope: 'organize', selected: ['rewards'], choices: {},
      creates: { rewards: { name: 'Rewards', parent_name: 'Investments' } },
    })
  })

  it('applies only the redirected merchant when the rest of a shared proposal is unchecked', async () => {
    const calls: unknown[] = []
    const base = { count: 3, unreviewed: 3, direction: 'debit', from: 'Dining', from_id: 1, to: 'Coffee', parent: 'Dining',
      amount: '-10', symbol: 'USD', create: true, reliable: true, review: true, changes_category: true,
      reason: 'Regular visits', budget_from: 'Dining', budget_to: 'Dining' }
    const groups = [{ ...base, key: 'oak', merchant: 'Oak' }, { ...base, key: 'elm', merchant: 'Elm' }]
    const options = [{ id: 1, name: 'Dining', can_parent: true, budget: 'Dining' },
      { id: 2, name: 'Travel', can_parent: true, budget: 'Travel' }]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      calls.push(body)
      return HttpResponse.json({ data: { scanned: 6, updated: 3, dry_run: !!body.dry_run, groups, options } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    await screen.findByText('Confirm new categories')
    press('Continue')
    fireEvent.click(screen.getByText('Dining / Coffee · 6 transactions'))
    await pick('Category for Oak', 'Travel')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all for Dining / Coffee' }))
    expect(screen.getByRole('button', { name: 'Continue' })).toBeEnabled()
    press('Continue')
    expect(screen.getByText('Dining → Travel')).toBeVisible()
    expect(screen.queryByText(/^New category ·/)).toBeNull()
    press('Apply to 3 transactions')
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({ scope: 'organize', selected: ['oak'], choices: { oak: 2 } })
  })

  it('nests and searches categories, and creates a category added in a row only on Apply (#954)', async () => {
    const calls: unknown[] = []
    const group = { account_id: 1, source: 'plaid', direction: 'debit', amount: '-12', symbol: 'USD', count: 1, unreviewed: 1,
      from: 'Uncategorized', from_id: 0, to: 'Uncategorized', budget_from: 'No active budget', budget_to: 'No active budget',
      changes_category: false, review: true, no_suggestion: true, reason: 'No match', sample: 'sample' }
    const groups = [{ ...group, key: 'kiosk', merchant: 'Kiosk' }, { ...group, key: 'stand', merchant: 'Stand' }]
    const options = [{ id: 1, name: 'Dining', can_parent: true, budget: 'Dining' },
      { id: 3, name: 'Coffee', parent_id: 1, budget: 'Dining' }, { id: 2, name: 'Travel', can_parent: true, budget: 'Travel' }]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      calls.push(body)
      return HttpResponse.json({ data: { scanned: 2, updated: body.dry_run ? 0 : 1, recategorized: body.dry_run ? 0 : 1,
        dry_run: !!body.dry_run, groups, options } })
    }))
    const stage = async (name: string) => {
      fireEvent.click(await screen.findByRole('button', { name: 'Category for Kiosk' }))
      fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: name } })
      fireEvent.click(screen.getByRole('option', { name: '+ New category' }))
      expect(screen.getByLabelText('Name')).toHaveValue(name)
    }
    renderPage(<TransactionsPage />)
    await open()
    fireEvent.click(await screen.findByRole('button', { name: 'Category for Kiosk' }))
    const listed = () => within(screen.getByRole('listbox', { name: 'Category for Kiosk' })).getAllByRole('option').map(o => o.textContent)
    expect(listed()).toEqual(['Choose a category…', 'Dining', 'Coffee', 'Travel', '+ New category'])
    fireEvent.change(screen.getByRole('combobox', { name: 'Search categories' }), { target: { value: 'cof' } })
    expect(listed()).toEqual(['Dining / Coffee', '+ New category'])
    fireEvent.click(screen.getByRole('option', { name: 'Dining / Coffee' }))
    expect(screen.getByRole('button', { name: 'Category for Kiosk' })).toHaveTextContent('Dining / Coffee')

    await stage('Pets')
    press('Add')
    expect(screen.getByRole('button', { name: 'Category for Kiosk' })).toHaveTextContent('Create Pets')
    press('Close')
    expect(calls).toEqual([{ scope: 'organize', dry_run: true }])

    await open()
    fireEvent.click(await screen.findByRole('button', { name: 'Category for Kiosk' }))
    expect(listed()).not.toContain('Create Pets')
    fireEvent.click(screen.getByRole('button', { name: 'Category for Kiosk' }))
    await stage('dining')
    press('Add')
    expect(screen.getByRole('alert')).toHaveTextContent('dining is already in use. Rename it or choose an existing category.')
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Pets' } })
    fireEvent.change(screen.getByLabelText('Group under (optional)'), { target: { value: '2' } })
    press('Add')
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Category for Kiosk' })).toHaveTextContent('Create Travel / Pets')
    expect(screen.getByRole('checkbox', { name: 'Kiosk · 1 out' })).toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Category for Stand' }))
    expect(screen.getByRole('option', { name: 'Create Travel / Pets' })).toBeVisible()
    press('Continue')
    expect(screen.getByText('New category · Travel / Pets')).toBeVisible()
    expect(screen.getByText('Uncategorized → Travel / Pets')).toBeVisible()
    press('Apply to 1 transaction')
    await waitFor(() => expect(calls).toHaveLength(3))
    expect(calls[1]).toEqual({ scope: 'organize', dry_run: true })
    expect(calls[2]).toEqual({ scope: 'organize', selected: ['kiosk'], choices: {}, creates: { kiosk: { name: 'Pets', parent_id: 2 } } })
  })

  it('selects unresolved same-account merchant flows without trades, splits, manual picks or credits', async () => {
    const same = { ...fx.transaction1, merchant_name: 'Tulip', categorization_method: null, reviewed_at: null }
    const data = [{}, { merchant_name: null, description_clean: 'TULIP' }, { kind: 'trade_leg' },
      { splits: [{ id: 8 }] }, { account_id: 4 }, { asset_id: 3 }, { amount: '5' }, { is_transfer: true },
      { categorization_method: 'manual' }, { restored_after_user_delete_at: '2026-07-02' }]
      .map((item, i) => ({ ...same, id: i + 1, ...item }))
    const bodies: unknown[] = []
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data, total: data.length })),
      http.post(`${API}/transactions/review`, async ({ request }) => {
        bodies.push(await request.json())
        return HttpResponse.json({ data: { updated: 2 } })
      }),
    )
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Needs review/ }))
    fireEvent.click(await screen.findByRole('button', { name: /Tulip .*out · 2/ }))
    const region = await screen.findByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(region).getByRole('button', { name: 'Mark reviewed' }))
    await waitFor(() => expect(bodies).toEqual([{ ids: [1, 2], reviewed: true }]))
  })

  function installReviewApi() {
    const rows = [1, 2, 3, 4].map((id) => ({
      ...fx.transaction1,
      id,
      description: `MERCHANT ${id}`,
      merchant_name: `Merchant ${id}`,
      // Row 4 starts reviewed; 1-3 are the inbox. Row 1 is already
      // categorized 'manual' — categorization must not imply reviewed.
      reviewed_at: id === 4 ? '2026-07-01T00:00:00Z' : null,
    }))
    const reviewBodies: unknown[] = []
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const r = new URL(request.url).searchParams.get('reviewed')
        const data = rows.filter((t) => r == null || (r === 'false') === (t.reviewed_at == null))
        return HttpResponse.json({ data, total: data.length })
      }),
      http.post(`${API}/transactions/review`, async ({ request }) => {
        const body = (await request.json()) as { ids: number[]; reviewed: boolean }
        reviewBodies.push(body)
        for (const t of rows) {
          if (body.ids.includes(t.id)) t.reviewed_at = body.reviewed ? '2026-07-02T00:00:00Z' : (null as unknown as string)
        }
        return HttpResponse.json({ data: { updated: body.ids.length } })
      }),
    )
    return { rows, reviewBodies }
  }

  it('shows the inbox count, bulk-reviews to inbox zero, and undoes', async () => {
    const { reviewBodies } = installReviewApi()
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()

    const chip = await screen.findByRole('button', { name: /needs review/i })
    await waitFor(() => expect(chip).toHaveTextContent('3'))

    fireEvent.click(chip)
    await screen.findByText('3 to review')
    expect(screen.queryByText('Merchant 4')).not.toBeInTheDocument()

    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    expect(screen.getByText('3 selected')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^mark reviewed$/i }))

    expect(await screen.findByText(/you.re all caught up/i)).toBeInTheDocument()
    expect(reviewBodies).toEqual([{ ids: [1, 2, 3], reviewed: true }])
    await waitFor(() => expect(screen.getByRole('button', { name: /needs review/i })).not.toHaveTextContent('3'))

    // Accidental click? One-click undo brings all three back.
    fireEvent.click(screen.getByRole('button', { name: /undo/i }))
    expect(await screen.findByText('Merchant 1')).toBeInTheDocument()
    expect(screen.getByText('3 to review')).toBeInTheDocument()
    expect(reviewBodies[1]).toEqual({ ids: [1, 2, 3], reviewed: false })
  })

  // #633: inbox zero is only claimed once the server has saved it, so a
  // reload (or leaving the page) right after the click can't lose the write.
  it('says saving, not all caught up, until the review is saved', async () => {
    const { rows } = installReviewApi()
    let release: () => void = () => {}
    const gate = new Promise<void>((r) => { release = r })
    server.use(
      http.post(`${API}/transactions/review`, async ({ request }) => {
        const body = (await request.json()) as { ids: number[]; reviewed: boolean }
        await gate
        for (const t of rows) {
          if (body.ids.includes(t.id)) t.reviewed_at = body.reviewed ? '2026-07-02T00:00:00Z' : (null as unknown as string)
        }
        return HttpResponse.json({ data: { updated: body.ids.length } })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?review=1')
    await screen.findByText('3 to review')
    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    fireEvent.click(screen.getByRole('button', { name: /^mark reviewed$/i }))

    expect(await screen.findByText(/saving your review/i)).toBeInTheDocument()
    expect(screen.queryByText(/you.re all caught up/i)).not.toBeInTheDocument()

    release()
    expect(await screen.findByText(/you.re all caught up/i)).toBeInTheDocument()
    expect(screen.queryByText(/saving your review/i)).not.toBeInTheDocument()
    expect(rows.filter((t) => t.reviewed_at == null)).toHaveLength(0)
  })

  it('restores the Needs review inbox from the URL after a reload', async () => {
    installReviewApi()
    renderPage(<TransactionsPage />, '/transactions?review=1')
    await screen.findByText('3 to review')
    expect(screen.getByRole('button', { name: /needs review/i })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByText('Merchant 4')).not.toBeInTheDocument()
  })

  it('reviews a single row without touching its category', async () => {
    const { reviewBodies } = installReviewApi()
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /needs review/i }))
    await screen.findByText('3 to review')

    // Phone and desktop render the same toggle; only one shows at a time.
    fireEvent.click((await screen.findAllByRole('button', { name: /mark merchant 2 reviewed/i }))[0])
    await screen.findByText('2 to review')
    expect(reviewBodies).toEqual([{ ids: [2], reviewed: true }])
  })

  it('shows a repeat-history suggestion and blank reasons in the main review row', async () => {
    const calls: unknown[] = []
    const base = { account_id: 1, source: 'plaid', direction: 'debit', amount: '-17', symbol: 'USD',
      from: 'Uncategorized', from_id: 0, to: 'Uncategorized', budget_from: 'No active budget', budget_to: 'No active budget',
      marks_reviewed: true, changes_category: false, changes_tags: false, review: true, no_suggestion: true, sample: 'sample' }
    const history = { ...base, key: 'vault', merchant: 'Vault Ledger', count: 1, unreviewed: 1,
      to: 'Subscriptions', changes_category: true, no_suggestion: false, reason: 'Based on 1 earlier reviewed purchase' }
    const blank = { ...base, key: 'kiosk', merchant: 'Kiosk', count: 1, unreviewed: 1, reason: 'No reliable match' }
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      calls.push(body)
      return HttpResponse.json({ data: { scanned: 2, updated: body.dry_run ? 0 : 1, recategorized: body.dry_run ? 0 : 1,
        marked_reviewed: body.dry_run ? 0 : 1, dry_run: !!body.dry_run, inbox: { total: 2 }, groups: [history, blank],
        options: [{ id: 1, name: 'Dining', budget: 'No active budget' }, { id: 17, name: 'Subscriptions', budget: 'No active budget' }] } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(calls).toEqual([{ scope: 'organize', dry_run: true }])
    const box = screen.getByRole('checkbox', { name: 'Vault Ledger · 1 out' })
    expect(box).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Category for Vault Ledger' })).toHaveTextContent('Suggested · Subscriptions')
    const source = screen.getByText('Based on 1 earlier reviewed purchase')
    expect(source).toBeVisible()
    expect(source.closest('details')).toBeNull()
    expect(screen.getAllByText('Based on 1 earlier reviewed purchase')).toHaveLength(1)
    const blankReason = screen.getByText('No reliable match')
    expect(blankReason).toBeVisible()
    expect(blankReason.closest('details')).toBeNull()
    expect(screen.getAllByText('No reliable match')).toHaveLength(1)
    expect(screen.queryByText(/sent to|omitted|low score|low confidence/i)).toBeNull()
    expect(screen.getByRole('button', { name: 'Nothing selected' })).toBeDisabled()
    fireEvent.click(box)
    expect(box).toBeChecked()
    press('Continue')
    expect(screen.getByText('Uncategorized → Subscriptions')).toBeVisible()
    press('Apply to 1 transaction')
    await screen.findByText(/1 changed category, 1 marked reviewed/)
    expect(calls[1]).toEqual({ scope: 'organize', selected: ['vault'], choices: {} })
  })

  it('lets the owner replace a repeat-history suggestion before applying', async () => {
    const calls: unknown[] = []
    const history = { key: 'vault', merchant: 'Vault Ledger', count: 1, unreviewed: 1, account_id: 1, source: 'plaid',
      direction: 'debit', amount: '-17', symbol: 'USD', from: 'Uncategorized', from_id: 0, to: 'Subscriptions',
      budget_from: 'No active budget', budget_to: 'No active budget', marks_reviewed: true, changes_category: true,
      changes_tags: false, review: true, no_suggestion: false, reason: 'Based on 1 earlier reviewed purchase', sample: 'sample' }
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      calls.push(body)
      return HttpResponse.json({ data: { scanned: 1, updated: body.dry_run ? 0 : 1, recategorized: body.dry_run ? 0 : 1,
        marked_reviewed: body.dry_run ? 0 : 1, dry_run: !!body.dry_run, inbox: { total: 1 }, groups: [history],
        options: [{ id: 1, name: 'Dining', budget: 'No active budget' }, { id: 17, name: 'Subscriptions', budget: 'No active budget' }] } })
    }))
    renderPage(<TransactionsPage />)
    await open()
    expect(await screen.findByText('Review transactions')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Category for Vault Ledger' }))
    fireEvent.click(screen.getByRole('option', { name: 'Dining' }))
    expect(screen.getByRole('button', { name: 'Category for Vault Ledger' })).toHaveTextContent('Dining')
    expect(screen.getByRole('checkbox', { name: 'Vault Ledger · 1 out' })).toBeChecked()
    press('Continue')
    expect(screen.getByText('Uncategorized → Dining')).toBeVisible()
    press('Apply to 1 transaction')
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({ scope: 'organize', selected: ['vault'], choices: { vault: 1 } })
  })

  it('reverts and surfaces an error when the review call fails', async () => {
    installReviewApi()
    server.use(http.post(`${API}/transactions/review`, () => HttpResponse.json({ error: 'boom' }, { status: 500 })))
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /needs review/i }))
    await screen.findByText('3 to review')

    // Phone and desktop render the same toggle; only one shows at a time.
    fireEvent.click((await screen.findAllByRole('button', { name: /mark merchant 1 reviewed/i }))[0])
    expect(await screen.findByText('boom')).toBeInTheDocument()
    expect(screen.getByText('3 to review')).toBeInTheDocument()
    expect(screen.getByText('Merchant 1')).toBeInTheDocument()
  })
})

// #463: an unpaired Transfer-category row is excluded from spending (#461) and
// the list must say so; confirmed pairs and other categories get no such chip.
describe('TransactionsPage unpaired transfer chip (#463)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('flags only unpaired Transfer-category flow rows as not in spending', async () => {
    const transferCat = { ...fx.categoryGroceries, id: 9, name: 'Transfer', slug: 'transfer' }
    const rows = [
      { ...bankRow, id: 11, description: 'CARD PAYMENT', category_id: 9, is_transfer: false },
      { ...bankRow, id: 12, description: 'PAIRED LEG', category_id: 9, is_transfer: true },
      { ...bankRow, id: 13, description: 'GROCER', category_id: 1, is_transfer: false },
    ]
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...fx.categories, transferCat], total: 3 })),
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
    )

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findByText('CARD PAYMENT')

    expect(screen.getAllByText('not in spending')).toHaveLength(1)
    expect(screen.getByText('CARD PAYMENT').parentElement).toHaveTextContent('not in spending')
  })

  // #513: a pending row is marked, and says its edits carry over on posting.
  it('marks only pending rows and explains that edits carry over', async () => {
    const rows = [
      { ...bankRow, id: 31, description: 'CORNER CAFE', source: 'plaid', pending: true },
      { ...bankRow, id: 32, description: 'POSTED GROCER', source: 'plaid', pending: false },
    ]
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })))

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findByText('CORNER CAFE')

    const chips = screen.getAllByText('pending', { exact: true })
    expect(chips).toHaveLength(1)
    expect(screen.getByText('CORNER CAFE').parentElement).toContainElement(chips[0])
    expect(chips[0]).toHaveAttribute('title', 'Your bank hasn’t posted this yet. Your edits will carry over when it posts.')
    expect(screen.getByText('POSTED GROCER').parentElement).not.toHaveTextContent(/pending/i)
  })

  it('hides and unhides a flow row via PATCH and shows a hidden chip', async () => {
    const rows = [{ ...bankRow, id: 21, description: 'ONE OFF', is_transfer: false, hidden_at: null }]
    let body: unknown = null
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: 1 })),
      http.patch(`${API}/transactions/21`, async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ data: { ...rows[0], hidden_at: '2026-05-05T00:00:00Z' } })
      }),
    )

    renderPage(<TransactionsPage />)
    await screen.findByText('ONE OFF')
    expect(screen.queryByText('hidden')).toBeNull()

    chooseRowAction('ONE OFF', 'Hide ONE OFF')
    await screen.findByText('hidden')
    expect(body).toEqual({ hidden: true })
    fireEvent.click(screen.getAllByRole('button', { name: 'More actions for ONE OFF' })[0])
    expect(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Unhide ONE OFF' })).toBeInTheDocument()
  })

  // #643: a transfer leg is already out of spending, so it offers no Hide;
  // a leg hidden before it paired can still be unhidden.
  it('offers no Hide on transfer legs, but keeps Unhide on a hidden one', async () => {
    const transferCat = { ...fx.categoryGroceries, id: 9, name: 'Transfer', slug: 'transfer' }
    const rows = [
      { ...bankRow, id: 41, description: 'PAIRED LEG', is_transfer: true, hidden_at: null },
      { ...bankRow, id: 42, description: 'CARD PAYMENT', category_id: 9, is_transfer: false, hidden_at: null },
      { ...bankRow, id: 43, description: 'OLD HIDDEN LEG', is_transfer: true, hidden_at: '2026-05-05T00:00:00Z' },
      { ...bankRow, id: 44, description: 'GROCER', category_id: 1, is_transfer: false, hidden_at: null },
    ]
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...fx.categories, transferCat], total: 3 })),
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
    )

    renderPage(<TransactionsPage />)
    await screen.findByText('PAIRED LEG')
    await screen.findByText('not in spending')
    const menuLabels = (label: string) => {
      fireEvent.click(screen.getAllByRole('button', { name: `More actions for ${label}` })[0])
      const names = within(screen.getByRole('menu')).getAllByRole('menuitem').map((i) => i.getAttribute('aria-label'))
      fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
      return names
    }
    expect(menuLabels('PAIRED LEG')).not.toContain('Hide PAIRED LEG')
    expect(menuLabels('CARD PAYMENT')).not.toContain('Hide CARD PAYMENT')
    expect(menuLabels('OLD HIDDEN LEG')).toContain('Unhide OLD HIDDEN LEG')
    expect(menuLabels('GROCER')).toContain('Hide GROCER')
  })

  // ONB-01: an empty ledger with no filters is a first-run state with a next
  // step; with filters it offers a one-click way back to the full list.
  it('distinguishes an empty ledger from filters hiding everything', async () => {
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<TransactionsPage />)
    expect(await screen.findByText('No transactions yet.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /add or import more|add your first account/i })).toHaveAttribute(
      'href',
      '/accounts/add',
    )

    fireEvent.change(screen.getByPlaceholderText(/description or merchant/i), { target: { value: 'zzz' } })
    expect(await screen.findByText('No transactions match these filters.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /clear filters/i }))
    expect(await screen.findByText('No transactions yet.')).toBeInTheDocument()
  })
})

// #518: on mobile only Search shows up front; Account/Category/From/To sit
// behind a Filters toggle (md:hidden) so the list stays above the fold.
describe('TransactionsPage mobile filter toggle (#518)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('keeps secondary filters collapsed below md until the toggle opens them', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    const toggle = screen.getByRole('button', { name: /^filters/i })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveClass('md:hidden')
    const fromField = screen.getByText('From', { selector: 'span' }).closest('label')!
    expect(fromField).toHaveClass('hidden', 'md:block')
    expect(screen.getByPlaceholderText(/description or merchant/i).closest('label')).toHaveClass('block')

    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(fromField).toHaveClass('block')
    expect(fromField).not.toHaveClass('hidden')

    fireEvent.change(fromField.querySelector('input')!, { target: { value: '2026-01-01' } })
    expect(toggle).toHaveTextContent('· 1')
  })

  // #554: an active filter no longer re-opens the stack; a removable chip
  // says what is applied instead.
  it('stays collapsed with a filter set and shows a removable chip', async () => {
    useTransactionsStore.setState({ filter: { tag: 'reimbursable' } })
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    const toggle = screen.getByRole('button', { name: /^filters/i })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveTextContent('· 1')
    const chips = screen.getByRole('list', { name: 'Active filters' })
    expect(chips).toHaveClass('md:hidden')
    fireEvent.click(within(chips).getByRole('button', { name: 'Remove filter Tag: reimbursable' }))
    expect(screen.queryByRole('list', { name: 'Active filters' })).not.toBeInTheDocument()
    expect(toggle).not.toHaveTextContent('· 1')
  })
})

// #544: tags show as chips; a chip filters the list by ?tag=, and the row's
// Tags action opens the editor and refreshes the list after saving.
describe('TransactionsPage tags (#544)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('filters by a tag chip and edits a row’s tags', async () => {
    const rows = [
      { ...bankRow, id: 41, description: 'HOTEL ROMA', tags: ['vacation'] },
      { ...bankRow, id: 42, description: 'GROCER', tags: [] },
    ]
    const seenTags: (string | null)[] = []
    let patched: unknown = null
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const tag = new URL(request.url).searchParams.get('tag')
        seenTags.push(tag)
        const data = tag ? rows.filter((r) => r.tags.includes(tag)) : rows
        return HttpResponse.json({ data, total: data.length })
      }),
      http.patch(`${API}/transactions/42`, async ({ request }) => {
        patched = await request.json()
        return HttpResponse.json({ data: { ...rows[1], tags: ['Work trip'] } })
      }),
    )

    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findByText('GROCER')

    fireEvent.click(screen.getByRole('button', { name: 'Show transactions tagged vacation' }))
    await waitFor(() => expect(screen.queryByText('GROCER')).toBeNull())
    expect(seenTags).toContain('vacation')
    const tagSelect = screen.getByText('Tag', { selector: 'span' }).closest('label')!.querySelector('select')!
    expect(tagSelect).toHaveValue('vacation')
    expect(screen.getByRole('button', { name: /^filters/i })).toHaveTextContent('· 1')

    fireEvent.change(tagSelect, { target: { value: '' } })
    await screen.findByText('GROCER')

    chooseRowAction('GROCER', 'Tags for GROCER')
    const dialog = await screen.findByRole('dialog', { name: 'Tags for GROCER' })
    expect(dialog).toHaveTextContent('No tags yet.')
    fireEvent.click(screen.getByRole('button', { name: 'Add tag Work trip' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save tags' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(patched).toEqual({ tags: ['Work trip'] })
  })
})

// #569: a row with a note shows a "note" chip (tooltip on desktop, written
// out on a phone) that opens Edit details.
describe('TransactionsPage notes (#569)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows the note and opens Edit details from the chip', async () => {
    const row = { ...fx.transaction1, id: 52, description: 'NOTE CAFE', notes: 'Coffee with Sam', tags: [] }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    const chip = await screen.findByRole('button', { name: 'Note: Coffee with Sam. Edit details for NOTE CAFE' })
    expect(chip).toHaveAttribute('title', 'Coffee with Sam')
    // Phone layout: the note itself is the tap target.
    expect(screen.getByRole('button', { name: 'Coffee with Sam' })).toBeInTheDocument()
    fireEvent.click(chip)
    expect(await screen.findByRole('dialog', { name: 'Edit details' })).toBeInTheDocument()
    expect(screen.getByLabelText('Notes')).toHaveValue('Coffee with Sam')
  })
})

// #554: on a phone the row keeps category + reviewed inline and folds the
// rest into one "More actions" menu with keyboard support.
describe('TransactionsPage row actions menu (#554)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('opens a menu of secondary actions, moves focus in and back out', async () => {
    const row = { ...fx.transaction1, id: 51, description: 'CORNER CAFE', tags: [] }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findAllByText('CORNER CAFE')

    // One trigger per layout (phone block + desktop cell); jsdom renders both.
    const triggers = screen.getAllByRole('button', { name: 'More actions for CORNER CAFE' })
    expect(triggers).toHaveLength(2)
    const more = triggers[0]
    expect(more).toHaveAttribute('aria-haspopup', 'menu')
    expect(more).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(more)
    const menu = screen.getByRole('menu', { name: 'Actions for CORNER CAFE' })
    // Portalled out of the table so a dimmed (hidden) row can't cover it.
    expect(menu.closest('table')).toBeNull()
    // A scroll queued while bringing the trigger into view can arrive after opening.
    fireEvent.scroll(window)
    expect(menu).toBeInTheDocument()
    const items = within(menu).getAllByRole('menuitem')
    expect(items.map((i) => i.getAttribute('aria-label'))).toEqual([
      'Edit details for CORNER CAFE',
      'Create rule from CORNER CAFE',
      'Split CORNER CAFE',
      'Tags for CORNER CAFE',
      'Hide CORNER CAFE',
      'Delete CORNER CAFE',
    ])
    expect(items[0]).toHaveFocus()
    fireEvent.keyDown(menu, { key: 'ArrowUp' })
    expect(items[5]).toHaveFocus()
    fireEvent.keyDown(menu, { key: 'Escape' })
    expect(screen.queryByRole('menu')).toBeNull()
    expect(more).toHaveFocus()

    fireEvent.click(more)
    const rect = more.getBoundingClientRect()
    more.getBoundingClientRect = () => ({ ...rect, top: rect.top - 43 })
    fireEvent.scroll(window)
    expect(screen.queryByRole('menu')).toBeNull()

    // Edit details (#569) opens the merchant/notes dialog.
    fireEvent.click(more)
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Edit details for CORNER CAFE' }))
    expect(await screen.findByRole('dialog', { name: 'Edit details' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'Edit details' })).toBeNull()

    // Choosing an item closes the menu and runs the action.
    fireEvent.click(more)
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Tags for CORNER CAFE' }))
    expect(screen.queryByRole('menu')).toBeNull()
    expect(await screen.findByRole('dialog', { name: 'Tags for CORNER CAFE' })).toBeInTheDocument()
  })
})

// #563: desktop keeps only Reviewed inline; every other row action sits in
// the same menu as on a phone, so the actions cell is one line of controls.
describe('TransactionsPage desktop row actions (#563)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows Reviewed and More actions inline, nothing else', async () => {
    const row = { ...fx.transaction1, id: 52, description: 'DESK CAFE', tags: [], reviewed_at: null }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await screen.findAllByText('DESK CAFE')

    const desktopCell = screen.getAllByRole('button', { name: 'More actions for DESK CAFE' })[1].closest('td')!
    expect(within(desktopCell).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual([
      'Mark DESK CAFE reviewed',
      'More actions for DESK CAFE',
    ])
    fireEvent.click(within(desktopCell).getByRole('button', { name: 'More actions for DESK CAFE' }))
    expect(within(screen.getByRole('menu')).getAllByRole('menuitem').map((i) => i.getAttribute('aria-label'))).toEqual([
      'Edit details for DESK CAFE',
      'Create rule from DESK CAFE',
      'Split DESK CAFE',
      'Tags for DESK CAFE',
      'Hide DESK CAFE',
      'Delete DESK CAFE',
    ])
  })
})

function chooseRowAction(label: string, name: string) {
  fireEvent.click(screen.getAllByRole('button', { name: `More actions for ${label}` })[0])
  fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name }))
}

describe('TransactionsPage bulk edit (#567)', () => {
  beforeEach(() => {
    resetStores()
  })

  function installBulkApi() {
    const rows = [1, 2, 3].map((id) => ({
      ...fx.transaction1,
      id,
      description: `SHOP ${id}`,
      merchant_name: `Shop ${id}`,
      category_id: null as number | null,
      hidden_at: null as string | null,
    }))
    const bodies: unknown[] = []
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: rows, total: rows.length })),
      http.post(`${API}/transactions/bulk-edit`, async ({ request }) => {
        const body = (await request.json()) as { ids: number[]; category_id?: number; hidden?: boolean }
        bodies.push(body)
        const undo = rows.filter((t) => body.ids.includes(t.id)).map((t) => ({
          id: t.id, category_id: t.category_id, categorization_method: null, categorization_rule_id: null,
          hidden_at: t.hidden_at, updated_at: '2026-10-21T00:00:00Z',
        }))
        for (const t of rows) {
          if (!body.ids.includes(t.id)) continue
          if (body.category_id !== undefined) t.category_id = body.category_id
          if (body.hidden !== undefined) t.hidden_at = body.hidden ? '2026-10-21T00:00:00Z' : null
        }
        return HttpResponse.json({ data: { updated: undo.length, skipped_split: 0, undo } })
      }),
      http.post(`${API}/transactions/bulk-edit/undo`, async ({ request }) => {
        const body = (await request.json()) as { undo: { id: number; category_id: number | null; hidden_at: string | null }[] }
        bodies.push(body)
        for (const p of body.undo) {
          const t = rows.find((r) => r.id === p.id)!
          t.category_id = p.category_id
          t.hidden_at = p.hidden_at
        }
        return HttpResponse.json({ data: { restored: body.undo.length, kept: 0 } })
      }),
    )
    return { rows, bodies }
  }

  it('sets one category on the selected rows and undoes it', async () => {
    const { rows, bodies } = installBulkApi()
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')

    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    const bar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(bar).getByRole('button', { name: 'Set category for selected' }))
    fireEvent.click(within(screen.getByRole('listbox', { name: 'Set category for selected' })).getByRole('option', { name: 'Groceries' }))

    expect(await screen.findByText('3 transactions moved to Groceries.')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ ids: [1, 2, 3], category_id: fx.categoryGroceries.id })
    expect(rows.every((t) => t.category_id === fx.categoryGroceries.id)).toBe(true)
    expect(screen.queryByRole('region', { name: 'Bulk actions' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(await screen.findByText('Undone: 3 transactions restored.')).toBeInTheDocument()
    expect(rows.every((t) => t.category_id === null)).toBe(true)
    await expectHealthySmoke()
  })

  it('hides the selection, then offers Unhide for hidden rows', async () => {
    const { bodies } = installBulkApi()
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')

    fireEvent.click(screen.getAllByRole('checkbox', { name: /select shop 2/i })[0])
    let bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(within(bar).queryByRole('button', { name: /unhide/i })).not.toBeInTheDocument()
    fireEvent.click(within(bar).getByRole('button', { name: /^hide$/i }))
    expect(await screen.findByText('1 transaction hidden from spending and budgets.')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ ids: [2], hidden: true })

    fireEvent.click(screen.getAllByRole('checkbox', { name: /select shop 2/i })[0])
    bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(within(bar).queryByRole('button', { name: /^hide$/i })).not.toBeInTheDocument()
    fireEvent.click(within(bar).getByRole('button', { name: /unhide/i }))
    expect(await screen.findByText('1 transaction back in spending and budgets.')).toBeInTheDocument()
  })

  // #643: bulk Hide leaves transfer legs out of the request and the count,
  // and doesn't appear when only transfers are selected.
  it('bulk Hide skips transfer legs', async () => {
    const { rows, bodies } = installBulkApi()
    Object.assign(rows[0], { is_transfer: true })
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')

    fireEvent.click(screen.getAllByRole('checkbox', { name: /select shop 1/i })[0])
    let bar = screen.getByRole('region', { name: 'Bulk actions' })
    expect(within(bar).queryByRole('button', { name: /^hide$/i })).not.toBeInTheDocument()

    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    bar = screen.getByRole('region', { name: 'Bulk actions' })
    fireEvent.click(within(bar).getByRole('button', { name: /^hide$/i }))
    expect(await screen.findByText('2 transactions hidden from spending and budgets.')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ ids: [2, 3], hidden: true })
    expect(rows[0].hidden_at).toBeNull()
  })

  it('shows the failure banner and keeps the selection when the edit fails', async () => {
    installBulkApi()
    server.use(http.post(`${API}/transactions/bulk-edit`, () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })))
    renderPage(<TransactionsPage />)
    await screen.findAllByText('Shop 1')
    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    fireEvent.click(within(screen.getByRole('region', { name: 'Bulk actions' })).getByRole('button', { name: /^hide$/i }))
    await waitFor(() => expect(document.querySelector('.border-red-200.bg-red-50')).not.toBeNull())
    expect(screen.getByText('3 selected')).toBeInTheDocument()
  })
})

// Spending drill-down (#571): a link from Insights/Budgets lands on the rows
// behind the figure, with their total, and the view survives a reload.
describe('TransactionsPage spending drill-down', () => {
  beforeEach(() => {
    resetStores()
  })

  it('seeds the spending lens from the URL and shows the figure it explains', async () => {
    const seen: URLSearchParams[] = []
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        // The review-count probe (reviewed=false&limit=1) is a separate query.
        if (q.get('reviewed') !== 'false') seen.push(q)
        return HttpResponse.json({
          data: fx.transactions,
          total: fx.transactions.length,
          ...(q.get('spending') === 'true' ? { spend_total: '123.45' } : {}),
        })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?spending=1&category_id=1&from=2026-10-01&to=2026-10-31')

    const banner = await screen.findByRole('region', { name: /spending drill-down/i })
    await waitFor(() => expect(within(banner).getByText(/Groceries/)).toBeInTheDocument())
    expect(within(banner).getByTestId('spend-total')).toHaveTextContent('123.45')
    const last = seen[seen.length - 1]
    expect(last.get('spending')).toBe('true')
    expect(last.get('category_id')).toBe('1')
    expect(last.get('from')).toBe('2026-10-01')
    expect(last.get('to')).toBe('2026-10-31')

    fireEvent.click(within(banner).getByRole('button', { name: /show all transactions/i }))
    await waitFor(() => expect(screen.queryByRole('region', { name: /spending drill-down/i })).not.toBeInTheDocument())
    await waitFor(() => {
      const q = seen[seen.length - 1]
      expect(q.get('spending')).toBeNull()
      expect(q.get('category_id')).toBeNull()
      expect(q.get('from')).toBeNull()
    })
  })

  it('passes a group budget drill-down subcategories through and names them (#596)', async () => {
    const produce = { ...fx.categoryGroceries, id: 7, parent_id: 1, name: 'Produce', slug: 'produce', is_system: false }
    const subcats: (string | null)[] = []
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: [...fx.categories, produce], total: 3 })),
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        if (q.get('spending')) subcats.push(q.get('subcategory_ids'))
        return HttpResponse.json({ data: fx.transactions, total: 1, spend_total: '20' })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?spending=1&category_id=1&subcategory_ids=7&from=2026-10-01&to=2026-10-31')
    const banner = await screen.findByRole('region', { name: /spending drill-down/i })
    await waitFor(() => expect(within(banner).getByText('Groceries (incl. Produce)')).toBeInTheDocument())
    await waitFor(() => expect(subcats.length).toBeGreaterThan(0))
    expect(subcats.every((v) => v === '7')).toBe(true)
  })

  it('passes a merchant drill-down through and labels the banner with it', async () => {
    let merchant: string | null = null
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        if (q.get('reviewed') !== 'false') merchant = q.get('merchant')
        return HttpResponse.json({ data: fx.transactions, total: 1, spend_total: '9.99' })
      }),
    )
    renderPage(<TransactionsPage />, '/transactions?spending=1&merchant=Blue+Bottle&from=2026-10-01&to=2026-10-31')
    const banner = await screen.findByRole('region', { name: /spending drill-down/i })
    expect(within(banner).getByText('Blue Bottle')).toBeInTheDocument()
    await waitFor(() => expect(merchant).toBe('Blue Bottle'))
  })
})

// #579: rows lead with the name the user recognises; the bank string stays visible.
describe('TransactionsPage row name (#579)', () => {
  beforeEach(() => {
    resetStores()
  })

  function rowFor(text: string) {
    return screen.getAllByText(text)[0].closest('tr')!
  }

  it('leads with the merchant, then the cleaned name, then the bank string', async () => {
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({
        data: [
          { ...fx.transaction1, id: 61, description: 'QAEDIT SQ *BLUE BTL 0415', description_clean: 'Sq Blue Btl', merchant_name: 'Blue Bottle' },
          { ...fx.transaction1, id: 62, description: 'TST* CORNER 22', description_clean: 'Corner Bakery', merchant_name: null },
          { ...fx.transaction1, id: 63, description: 'ACH DEPOSIT 991', description_clean: null, merchant_name: '' },
        ],
        total: 3,
      })),
    )
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    await screen.findAllByText('Blue Bottle')

    const first = rowFor('Blue Bottle')
    // Primary label is the first cell after the checkbox/date; it carries the merchant.
    const primary = first.querySelector('td:nth-child(3) span.font-medium')!
    expect(primary).toHaveTextContent('Blue Bottle')
    // The raw bank string is still in the row (desktop column + phone meta line).
    expect(within(first).getAllByText('QAEDIT SQ *BLUE BTL 0415').length).toBeGreaterThan(0)
    // Accessible names keep the bank string so existing journeys still address the row.
    expect(within(first).getAllByRole('button', { name: 'Category for QAEDIT SQ *BLUE BTL 0415' }).length).toBeGreaterThan(0)

    const second = rowFor('Corner Bakery')
    expect(second.querySelector('td:nth-child(3) span.font-medium')).toHaveTextContent('Corner Bakery')
    expect(within(second).getAllByText('TST* CORNER 22').length).toBeGreaterThan(0)

    const third = rowFor('ACH DEPOSIT 991')
    expect(third.querySelector('td:nth-child(3) span.font-medium')).toHaveTextContent('ACH DEPOSIT 991')
    // No secondary repeat in the phone meta line when the name is the bank string.
    // The bank string is the name, so it isn't repeated in the column or meta line.
    expect(within(third).getAllByText('ACH DEPOSIT 991')).toHaveLength(1)
  })
})

describe('TransactionsPage account filter (#657)', () => {
  beforeEach(() => {
    resetStores()
  })

  function LocationProbe() {
    const loc = useLocation()
    return <div data-testid="location">{loc.pathname + loc.search}</div>
  }

  it('reads account_id from the URL over the stored filter and shows the account header', async () => {
    const card = { ...fx.account1, id: 3, name: 'QAM Card', account_type: 'credit_card' as const, balance: '-12341.700000000000000000' }
    const seen: (string | null)[] = []
    server.use(
      http.get(`${API}/accounts`, () => HttpResponse.json({ data: [fx.account1, card], total: 2 })),
      http.get(`${API}/transactions`, ({ request }) => {
        const id = new URL(request.url).searchParams.get('account_id')
        seen.push(id)
        const rows = id === '3' ? [{ ...fx.transaction1, account_id: 3 }] : fx.transactions
        return HttpResponse.json({ data: rows, total: rows.length })
      }),
    )
    // The store remembers another account; the URL must win.
    useTransactionsStore.setState({ filter: { account_id: 1 } })
    render(
      <MemoryRouter initialEntries={['/transactions?account_id=3']}>
        <TransactionsPage />
        <LocationProbe />
      </MemoryRouter>,
    )
    const header = await screen.findByRole('region', { name: 'Account QAM Card' })
    expect(within(header).getByLabelText('Account balance')).toHaveTextContent(/^-12,341\.70 USD$/)
    expect(within(header).getByRole('link', { name: 'Reconciliation' })).toHaveAttribute('href', '/accounts/3/reconciliation')
    // A credit card is a manual cash-style account: its balance can be updated.
    expect(within(header).getByRole('button', { name: 'Update balance' })).toBeTruthy()
    expect(screen.getByLabelText('Account')).toHaveValue('3')
    await waitFor(() => expect(useTransactionsStore.getState().filter.account_id).toBe(3))
    expect(seen).toContain('3')
    await waitFor(() => expect(useTransactionsStore.getState().transactions.every((t) => t.account_id === 3)).toBe(true))

    // Clearing the account drops the parameter and the header.
    fireEvent.click(within(header).getByRole('button', { name: 'All accounts' }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/transactions$/))
    expect(screen.queryByRole('region', { name: 'Account QAM Card' })).toBeNull()
    await waitFor(() => expect(useTransactionsStore.getState().filter.account_id).toBeUndefined())
  })

  it('restores the stored account into the URL when none is given', async () => {
    useTransactionsStore.setState({ filter: { account_id: 1 } })
    render(
      <MemoryRouter initialEntries={['/transactions']}>
        <TransactionsPage />
        <LocationProbe />
      </MemoryRouter>,
    )
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/transactions?account_id=1'))
    expect(await screen.findByRole('region', { name: 'Account Checking' })).toBeTruthy()
  })
})


// #675: on one account's list, the Needs review count is that account's,
// and the Account column / phone suffix that would repeat its name go away.
describe('TransactionsPage review count and account column under a filter (#675)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('counts only the filtered account and hides the Account column until the filter clears', async () => {
    const card = { ...fx.account1, id: 3, name: 'QAM Card', account_type: 'credit_card' as const }
    const countQueries: URLSearchParams[] = []
    server.use(
      http.get(`${API}/accounts`, () => HttpResponse.json({ data: [fx.account1, card], total: 2 })),
      http.get(`${API}/transactions`, async ({ request }) => {
        const q = new URL(request.url).searchParams
        if (q.get('reviewed') === 'false') {
          countQueries.push(q)
          // 207 across every account, 4 on the card. The unfiltered count
          // answers late, so a stale response must not overwrite the card's.
          if (q.get('account_id') === '3') return HttpResponse.json({ data: [], total: 4 })
          await delay(150)
          return HttpResponse.json({ data: [], total: 207 })
        }
        const rows = q.get('account_id') === '3' ? [{ ...fx.transaction1, account_id: 3 }] : fx.transactions
        return HttpResponse.json({ data: rows, total: rows.length })
      }),
    )
    render(
      <MemoryRouter initialEntries={['/transactions?account_id=3']}>
        <TransactionsPage />
      </MemoryRouter>,
    )
    const chip = await screen.findByRole('button', { name: /needs review/i })
    await waitFor(() => expect(chip).toHaveTextContent('Needs review· 4'))
    // Let the late unfiltered response land; the count must stay the card's.
    await new Promise((r) => setTimeout(r, 250))
    expect(chip).toHaveTextContent('Needs review· 4')
    expect(countQueries.at(-1)?.get('account_id')).toBe('3')
    expect(countQueries.at(-1)?.get('limit')).toBe('1')
    expect(screen.queryByRole('columnheader', { name: 'Account' })).toBeNull()
    await screen.findByRole('region', { name: 'Account QAM Card' })
    // The phone meta line no longer repeats the account name.
    const table = screen.getByRole('table')
    expect(within(table).queryByText(/· QAM Card/)).toBeNull()

    // Clearing the filter brings both back.
    fireEvent.click(screen.getByRole('button', { name: 'All accounts' }))
    await waitFor(() => expect(screen.getByRole('button', { name: /needs review/i })).toHaveTextContent('Needs review· 207'))
    expect(countQueries.at(-1)?.get('account_id')).toBeNull()
    expect(screen.getByRole('columnheader', { name: 'Account' })).toBeTruthy()
  })
})

// #688: an action that resolves after the filter changed must refresh the
// Needs review count for the filter now on screen, not the one it started on.
describe('TransactionsPage review count after a delayed action (#688)', () => {
  beforeEach(() => {
    resetStores()
  })

  // Account A (id 1) has 4 unreviewed rows (3 once one is reviewed), account
  // B (id 3) has 9, and all accounts together have 13. The review POST is
  // held until the test releases it.
  const setup = () => {
    const b = { ...fx.account1, id: 3, name: 'Second Card', account_type: 'credit_card' as const }
    const rowA = { ...fx.transaction1, id: 41, account_id: 1, merchant_name: 'Alpha Store', description_clean: 'Alpha Store', description: 'ALPHA STORE', reviewed_at: null }
    const rowB = { ...fx.transaction1, id: 42, account_id: 3, merchant_name: 'Beta Store', description_clean: 'Beta Store', description: 'BETA STORE', reviewed_at: null }
    let reviewedA = false
    let release: () => void = () => {}
    const held = new Promise<void>((r) => { release = r })
    server.use(
      http.get(`${API}/accounts`, () => HttpResponse.json({ data: [fx.account1, b], total: 2 })),
      http.post(`${API}/transactions/review`, async () => {
        await held
        reviewedA = true
        return HttpResponse.json({ data: { updated: 1 } })
      }),
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        const acct = q.get('account_id')
        if (q.get('reviewed') === 'false' && q.get('limit') === '1') {
          const a = reviewedA ? 3 : 4
          const total = acct === '1' ? a : acct === '3' ? 9 : a + 9
          return HttpResponse.json({ data: [], total })
        }
        let rows = acct === '1' ? [rowA] : acct === '3' ? [rowB] : [rowA, rowB]
        if (q.get('reviewed') === 'false' && reviewedA) rows = rows.filter((t) => t !== rowA)
        return HttpResponse.json({ data: rows, total: rows.length })
      }),
    )
    render(
      <MemoryRouter initialEntries={['/transactions?account_id=1']}>
        <TransactionsPage />
      </MemoryRouter>,
    )
    return { release: () => release() }
  }
  const chip = () => screen.getByRole('button', { name: /needs review/i })

  it('keeps the new account\'s count when a review on the old account resolves late', async () => {
    const { release } = setup()
    await waitFor(() => expect(chip()).toHaveTextContent('Needs review· 4'))
    fireEvent.click(chip())
    fireEvent.click((await screen.findAllByRole('button', { name: /mark alpha store reviewed/i }))[0])

    // While A's review is in flight, switch to account B.
    fireEvent.change(screen.getByLabelText('Account'), { target: { value: '3' } })
    await waitFor(() => expect(chip()).toHaveTextContent('Needs review· 9'))

    release()
    await waitFor(() => expect(screen.queryByText(/saving your review/i)).toBeNull())
    await new Promise((r) => setTimeout(r, 100))
    expect(chip()).toHaveTextContent('Needs review· 9')
  })

  it('counts every account when the filter is cleared while a review is pending', async () => {
    const { release } = setup()
    await waitFor(() => expect(chip()).toHaveTextContent('Needs review· 4'))
    fireEvent.click(chip())
    fireEvent.click((await screen.findAllByRole('button', { name: /mark alpha store reviewed/i }))[0])

    fireEvent.click(screen.getByRole('button', { name: 'All accounts' }))
    await waitFor(() => expect(chip()).toHaveTextContent('Needs review· 13'))

    release()
    // A's review landed, so the all-accounts count drops to 12, never A's 3.
    await waitFor(() => expect(chip()).toHaveTextContent('Needs review· 12'))
    await new Promise((r) => setTimeout(r, 100))
    expect(chip()).toHaveTextContent('Needs review· 12')
    // The inbox list was fetched for all accounts before A's write landed;
    // it reloads, so the reviewed row is gone from it too.
    await waitFor(() => expect(screen.queryByText('Alpha Store')).toBeNull())
    expect(screen.getByText('1 to review')).toBeInTheDocument()
  })
})

// #696: deleting a bank-synced row opens the shared dialog (not a native
// confirm) and a row the bank sent back after a delete says so.
describe('TransactionsPage bank-synced delete (#696)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('confirms a synced delete in the dialog and sends the DELETE', async () => {
    const row = { ...fx.transaction1, id: 61, description: 'SYNCED CAFE', merchant_name: null, description_clean: null, source: 'plaid' as const, plaid_transaction_id: 'ptx-61', tags: [] }
    let deleted: string | undefined
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: deleted ? [] : [row], total: deleted ? 0 : 1 })),
      http.delete(`${API}/transactions/:id`, ({ params }) => {
        deleted = String(params.id)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    fireEvent.click(screen.getAllByRole('button', { name: 'More actions for SYNCED CAFE' })[0])
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Delete SYNCED CAFE' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete this bank transaction?' })
    expect(within(dialog).getByRole('button', { name: 'Hide instead' })).toBeInTheDocument()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(deleted).toBe('61'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('explains a row the bank sent again after the user deleted it, until reviewed', async () => {
    const row = { ...fx.transaction1, id: 62, description: 'BACK CAFE', source: 'plaid' as const, plaid_transaction_id: 'ptx-62', reviewed_at: null, restored_after_user_delete_at: '2026-10-11T00:00:00Z', tags: [] }
    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [row], total: 1 })))
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(await screen.findByText(/You deleted this, then your bank sent it again/)).toBeInTheDocument()
  })
})

// #702: the pager is noise when everything fits on one page (or nothing
// matches); it only appears once there is a second page to go to.
describe('TransactionsPage pagination (#702)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('hides Prev/Next on a single page and on an empty list', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(screen.queryByRole('navigation', { name: 'Pagination' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Next' })).not.toBeInTheDocument()

    server.use(http.get(`${API}/transactions`, () => HttpResponse.json({ data: [], total: 0 })))
    fireEvent.change(screen.getByPlaceholderText(/description or merchant/i), { target: { value: 'zzz' } })
    expect(await screen.findByText('No transactions match these filters.')).toBeInTheDocument()
    expect(screen.queryByRole('navigation', { name: 'Pagination' })).not.toBeInTheDocument()
  })

  it('shows Prev/Next once there is more than one page', async () => {
    const pageSize = useTransactionsStore.getState().pageSize
    server.use(
      http.get(`${API}/transactions`, () => HttpResponse.json({ data: [fx.transaction1], total: pageSize + 1 })),
    )
    renderPage(<TransactionsPage />)
    const pager = await screen.findByRole('navigation', { name: 'Pagination' })
    expect(within(pager).getByText('Page 1 / 2')).toBeInTheDocument()
    expect(within(pager).getByRole('button', { name: 'Prev' })).toBeDisabled()
    expect(within(pager).getByRole('button', { name: 'Next' })).toBeEnabled()
  })

  it('pages global activities without dropping filters and rejects invalid page numbers', async () => {
    const queries: URLSearchParams[] = []
    server.use(http.get(`${API}/transactions`, ({ request }) => {
      const q = new URL(request.url).searchParams
      if (!q.has('reviewed')) queries.push(q)
      return HttpResponse.json({ data: [{ ...bankRow, description: `Fixture ${q.get('offset')}` }], total: 551 })
    }))
    useTransactionsStore.setState({ filter: { from: '2026-01-01', to: '2026-02-01', search: 'Fixture' } })
    renderPage(<TransactionsPage />)
    const pager = within(await screen.findByRole('navigation', { name: 'Pagination' }))
    const click = (name: string) => fireEvent.click(pager.getByRole('button', { name }))
    const input = pager.getByRole('spinbutton', { name: 'Go to page' })
    for (const value of ['', '0', '2.5', '13']) {
      fireEvent.change(input, { target: { value } })
      click('Go')
      expect(input).toBeInvalid()
    }
    input.focus()
    fireEvent.change(input, { target: { value: '4' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    await screen.findByText('Fixture 150')
    expect(input).toHaveFocus()
    click('Forward 5 pages')
    await screen.findByText('Fixture 400')
    click('Back 5 pages')
    await screen.findByText('Fixture 150')
    click('Last page')
    await screen.findByText('Fixture 550')
    expect(pager.getByRole('button', { name: 'Next' })).toBeDisabled()
    click('First page')
    await screen.findByText('Fixture 0')
    expect(queries.map(q => q.get('offset'))).toEqual(['0', '150', '400', '150', '550', '0'])
    for (const q of queries) {
      expect(Object.fromEntries(q)).toMatchObject({
        group_trades: 'true', from: '2026-01-01', to: '2026-02-01', search: 'Fixture', limit: '50',
      })
    }
  })

  it('gives Search two columns of the desktop filter row', async () => {
    renderPage(<TransactionsPage />)
    await expectHealthySmoke()
    expect(screen.getByPlaceholderText(/description or merchant/i).closest('label')).toHaveClass('md:col-span-2')
  })
})

// #708: a write that empties the current page (the sole row on page 2 of
// 51) must land the user on a real page of what still matches, not on an
// empty page that claims inbox zero and has no Prev.
describe('TransactionsPage stale page after a shrinking write (#708)', () => {
  beforeEach(() => {
    resetStores()
  })

  function installPagedInbox(n: number) {
    const rows = Array.from({ length: n }, (_, i) => ({
      ...fx.transaction1,
      id: i + 1,
      description: `PAGED ${i + 1}`,
      merchant_name: null,
      description_clean: null,
      reviewed_at: null as string | null,
      hidden_at: null as string | null,
    }))
    const listCalls: URLSearchParams[] = []
    let failReview = false
    server.use(
      http.get(`${API}/transactions`, ({ request }) => {
        const q = new URL(request.url).searchParams
        listCalls.push(q)
        const r = q.get('reviewed')
        const search = q.get('search')
        const data = rows.filter((t) =>
          (r == null || (r === 'false') === (t.reviewed_at == null)) &&
          (!search || t.description.includes(search)) &&
          (r == null || t.hidden_at == null))
        const offset = Number(q.get('offset') ?? 0)
        const limit = Number(q.get('limit') ?? 50)
        return HttpResponse.json({ data: data.slice(offset, offset + limit), total: data.length })
      }),
      http.post(`${API}/transactions/review`, async ({ request }) => {
        const body = (await request.json()) as { ids: number[]; reviewed: boolean }
        if (failReview) return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
        for (const t of rows) if (body.ids.includes(t.id)) t.reviewed_at = body.reviewed ? '2026-07-02T00:00:00Z' : null
        return HttpResponse.json({ data: { updated: body.ids.length } })
      }),
      http.post(`${API}/transactions/bulk-edit`, async ({ request }) => {
        const body = (await request.json()) as { ids: number[]; hidden?: boolean }
        for (const t of rows) if (body.ids.includes(t.id)) t.hidden_at = '2026-07-02T00:00:00Z'
        return HttpResponse.json({ data: { updated: body.ids.length, skipped_split: 0, undo: [] } })
      }),
    )
    return { rows, listCalls, setFailReview: (v: boolean) => { failReview = v } }
  }

  async function openPage2() {
    renderPage(<TransactionsPage />, '/transactions?review=1')
    await screen.findByText('51 to review')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Pagination' })).getByRole('button', { name: 'Next' }))
    await screen.findByText('PAGED 51')
    await waitFor(() => expect(screen.queryByText('PAGED 1')).not.toBeInTheDocument())
  }

  it('returns to the previous page after deleting its only successor', async () => {
    const { rows } = installPagedInbox(51)
    rows[50].source = 'plaid'
    server.use(http.delete(`${API}/transactions/51`, () => {
      rows.pop()
      return new HttpResponse(null, { status: 204 })
    }))
    await openPage2()
    fireEvent.click(screen.getAllByRole('button', { name: 'More actions for PAGED 51' })[0])
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Delete PAGED 51' }))
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByText('PAGED 1')).toBeVisible()
    expect(screen.queryByRole('navigation', { name: 'Pagination' })).not.toBeInTheDocument()
  })

  it('reviewing the sole row on page 2 shows the remaining 50, not inbox zero', async () => {
    installPagedInbox(51)
    await openPage2()

    fireEvent.click(screen.getAllByRole('button', { name: 'Mark PAGED 51 reviewed' })[0])

    expect(await screen.findByText('PAGED 1')).toBeInTheDocument()
    expect(screen.getByText('50 to review')).toBeInTheDocument()
    expect(screen.queryByText(/you.re all caught up/i)).not.toBeInTheDocument()
    // 50 fit on one page now: #702's no-pager presentation at a valid page.
    expect(screen.queryByRole('navigation', { name: 'Pagination' })).not.toBeInTheDocument()

    // Undo brings the row back into the inbox.
    fireEvent.click(screen.getByRole('button', { name: /undo/i }))
    expect(await screen.findByText('51 to review')).toBeInTheDocument()
  })

  it('keeps the search filter when stepping back a page', async () => {
    const { listCalls } = installPagedInbox(51)
    renderPage(<TransactionsPage />, '/transactions?review=1')
    await screen.findByText('51 to review')
    fireEvent.change(screen.getByPlaceholderText(/description or merchant/i), { target: { value: 'PAGED' } })
    await waitFor(() => expect(listCalls.some((q) => q.get('search') === 'PAGED')).toBe(true))
    await screen.findByText('51 to review')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Pagination' })).getByRole('button', { name: 'Next' }))
    await screen.findByText('PAGED 51')
    fireEvent.click(screen.getAllByRole('button', { name: 'Mark PAGED 51 reviewed' })[0])

    expect(await screen.findByText('PAGED 1')).toBeInTheDocument()
    const last = listCalls[listCalls.length - 1]
    expect(last.get('search')).toBe('PAGED')
    expect(last.get('reviewed')).toBe('false')
    expect(last.get('offset')).toBe('0')
  })

  it('a failed review keeps the row on page 2 with Prev available', async () => {
    const { setFailReview } = installPagedInbox(51)
    await openPage2()
    setFailReview(true)

    fireEvent.click(screen.getAllByRole('button', { name: 'Mark PAGED 51 reviewed' })[0])

    expect(await screen.findByText('boom')).toBeInTheDocument()
    expect(screen.getByText('PAGED 51')).toBeInTheDocument()
    expect(screen.getByText('51 to review')).toBeInTheDocument()
    expect(within(screen.getByRole('navigation', { name: 'Pagination' })).getByRole('button', { name: 'Prev' })).toBeEnabled()
  })

  it('a bulk edit that empties page 2 steps back to a real page', async () => {
    installPagedInbox(51)
    await openPage2()

    fireEvent.click(screen.getByLabelText(/select all transactions on this page/i))
    fireEvent.click(screen.getByRole('button', { name: /^hide$/i }))

    expect(await screen.findByText('PAGED 1')).toBeInTheDocument()
    expect(screen.getByText('50 to review')).toBeInTheDocument()
    expect(screen.queryByText(/you.re all caught up/i)).not.toBeInTheDocument()
  })
})

// #954: re-analysis shows its size and estimate first, then keeps the pass
// start on every call so owner categories only change when picked.
describe('TransactionsPage re-analysis (#954)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('confirms the estimate, re-analyzes, and leaves an owner category unselected', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const since = '2026-12-15T20:00:00Z'
    const base = { scanned: 3, updated: 0, skipped_manual: 1, model: 'openai / gpt-6-luna',
      options: [{ id: 1, name: 'Dining', budget: 'Dining' }, { id: 2, name: 'Groceries', budget: 'No active budget' }] }
    const store = { key: 'store', merchant: 'STORE', count: 4, unreviewed: 0, account_id: 1, source: 'manual', direction: 'debit',
      amount: '-40', symbol: 'USD', from: 'Dining', from_id: 1, to: 'Groceries', review: true, changes_category: true,
      budget_from: 'Dining', budget_to: 'No active budget', sample: 'sample', reason: 'AI suggests Groceries instead of Dining · 91% · weekly food' }
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, dry_run: true } })
        if (!body.dry_run) return HttpResponse.json({ data: { ...base, dry_run: false, updated: 4, recategorized: 4, run_id: 9 } })
        if (!body.since) {
          return HttpResponse.json({ data: { ...base, dry_run: true, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 2,
            estimate: { patterns: 2, calls: 1, input_tokens: 900, output_tokens: 90, effort: 'none', usd: 0.0002 } } })
        }
        return HttpResponse.json({ data: { ...base, dry_run: true, reanalyze_since: since, pending_patterns: 0, groups: [store] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        starts.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: analysisJob({ id: 1, state: 'completed', reanalyze: true, since, total_groups: 2, completed_groups: 2, remaining_groups: 0 }) })
      }),
    )
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    await screen.findByText('Nothing to organize.')
    expect(screen.queryByRole('button', { name: 'Analyze new merchants' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Re-analyze all merchants' }))

    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Asks gpt-6-luna again about every merchant, including ones you categorized yourself')
    expect(panel).toHaveTextContent('Estimate: 2 merchants · 1 AI call · about 990 tokens · under $0.01 (estimate)')
    expect(bodies).toEqual([{ scope: 'organize', dry_run: true }, { scope: 'organize', dry_run: true, reanalyze: true }])

    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    expect(await screen.findByText('Needs your choice · 4 transactions')).toBeVisible()
    expect(screen.getByText(/AI suggests Groceries instead of Dining/)).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Re-analyze all merchants' })).toBeNull()
    const row = screen.getByRole('checkbox', { name: 'STORE · 4 out' })
    expect(row).not.toBeChecked()
    fireEvent.click(row)
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(screen.getByRole('button', { name: 'Apply to 4 transactions' }))
    await screen.findByText('4 changed category.')
    expect(starts).toEqual([{ action: 'start', reanalyze: true, since, analysis_key: 'r0' }])
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
      { scope: 'organize', reanalyze: true, since, selected: ['store'], choices: {} },
    ])
  })

  it('cancels the offer without sending anything to the model', async () => {
    const bodies: Record<string, unknown>[] = []
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      return HttpResponse.json({ data: { scanned: 1, updated: 0, skipped_manual: 0, dry_run: true, model: 'claude / demo',
        ...(body.reanalyze ? { reanalyze_since: '2026-12-15T20:00:00Z', pending_patterns: 5, analysis_key: 'r0',
          estimate: { patterns: 5, calls: 1, input_tokens: 1500, output_tokens: 225, effort: 'none' } } : {}) } })
    }))
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('about 2k tokens · price unknown for this model (estimate)')
    fireEvent.click(within(panel).getByRole('button', { name: 'Cancel' }))
    expect(await screen.findByText('Nothing to organize.')).toBeVisible()
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('shows both choices with the pending count on open and cancels back without analyzing', async () => {
    const bodies: Record<string, unknown>[] = []
    const group = { key: 'ready', merchant: 'Shop', count: 2, unreviewed: 2, account_id: 1, source: 'plaid', direction: 'debit',
      amount: '-12', symbol: 'USD', from: 'Dining', from_id: 1, to: 'Dining', review: false, changes_category: false,
      marks_reviewed: true, budget_from: 'Dining', budget_to: 'Dining', sample: 'sample', reason: 'Matches the current category' }
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      if (!body.reanalyze) return HttpResponse.json({ data: { scanned: 5, updated: 2, dry_run: true, model: 'openai / gpt-6-luna',
        analysis_key: 'k0', pending_patterns: 3, options: [{ id: 1, name: 'Dining', budget: 'Dining' }], groups: [group] } })
      return HttpResponse.json({ data: { scanned: 5, updated: 0, dry_run: true, model: 'openai / gpt-6-luna',
        analysis_key: 'r0', pending_patterns: 3, reanalyze_since: '2026-12-15T20:00:00.123456Z',
        estimate: { patterns: 3, calls: 1, input_tokens: 600, output_tokens: 135, effort: 'low', usd: 0.0001 } } })
    }))
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
    expect(screen.getByText('3 groups not analyzed yet. Nothing is sent to gpt-6-luna until you choose.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Re-analyze all merchants' })).toBeVisible()
    expect(screen.queryByText('Nothing to organize.')).toBeNull()
    // Existing ordinary groups stay visible and selectable while analysis is pending.
    expect(screen.getByText('Review transactions')).toBeVisible()
    expect(bodies).toEqual([{ scope: 'organize', dry_run: true }])

    fireEvent.click(screen.getByRole('button', { name: 'Re-analyze all merchants' }))
    const panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Thinking depth: Low')
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
    ])
    fireEvent.click(within(panel).getByRole('button', { name: 'Cancel' }))
    expect(await screen.findByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Re-analyze all merchants' })).toBeVisible()
    expect(screen.queryByRole('region', { name: 'Re-analyze all merchants' })).toBeNull()
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
    ])

    fireEvent.click(screen.getByRole('button', { name: 'Re-analyze all merchants' }))
    await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog', { name: 'Organize transactions' })).toBeNull()
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
    ])
  })

  it('refreshes the estimate after a stale re-analysis key and needs a fresh Start', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const since = '2026-12-15T20:00:00.123456Z'
    const group = { key: 'cafe', merchant: 'CAFE', count: 1, unreviewed: 1, account_id: 1, source: 'manual', direction: 'debit',
      amount: '-5', symbol: 'USD', from: 'Uncategorized', from_id: 0, to: 'Groceries', review: false,
      changes_category: true, budget_from: 'No active budget', budget_to: 'No active budget', sample: 'sample', reason: 'AI 91% · cafe' }
    let offerCalls = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        const base = { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 2 } })
        offerCalls++
        if (!body.since) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 2,
            estimate: { patterns: 2, calls: 1, input_tokens: 900, output_tokens: 90, effort: 'high', usd: 0.0003 } } })
        }
        if (offerCalls === 2) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r1', pending_patterns: 2,
            estimate: { patterns: 2, calls: 1, input_tokens: 900, output_tokens: 345, effort: 'medium', usd: 0.0003 } } })
        }
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 0, groups: [group],
          options: [{ id: 1, name: 'Groceries', budget: 'No active budget' }] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        starts.push(body)
        if (body.analysis_key === 'r0' && starts.filter(b => b.analysis_key === 'r0').length === 1) {
          return HttpResponse.json({ code: 'PATTERN_CHANGED', error: 'patterns changed; preview again', pending_patterns: 2 }, { status: 409 })
        }
        return HttpResponse.json({ data: analysisJob({ id: 2, state: 'completed', reanalyze: true, since, total_groups: 2, completed_groups: 2, remaining_groups: 0 }) })
      }),
    )
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    let panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Thinking depth: High')
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Transactions changed during the analysis. 2 groups not analyzed.')
    expect(starts).toEqual([{ action: 'start', reanalyze: true, since, analysis_key: 'r0' }])
    expect(bodies.some(b => b.analyze)).toBe(false)

    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Thinking depth: Medium')
    expect(panel).toHaveTextContent('about 1k tokens')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
    ])

    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(starts).toEqual([
      { action: 'start', reanalyze: true, since, analysis_key: 'r0' },
      { action: 'start', reanalyze: true, since, analysis_key: 'r1' },
    ])
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
    ])
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('refreshes the remaining estimate after a stopped re-analysis without resuming directly', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const since = '2026-12-15T20:00:00.123456Z'
    let sinceCalls = 0
    const saved = { key: 'saved', merchant: 'CAFE', count: 1, unreviewed: 1, account_id: 1, source: 'manual', direction: 'debit',
      amount: '-5', symbol: 'USD', from: 'Uncategorized', from_id: 0, to: 'Groceries', review: false,
      changes_category: true, budget_from: 'No active budget', budget_to: 'No active budget', sample: 'sample', reason: 'AI 91% · cafe' }
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        const base = { dry_run: true, scanned: 3, updated: 0, skipped_manual: 0, model: 'claude / claude-haiku-5-5' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 3 } })
        if (!body.since) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r0', pending_patterns: 3,
            estimate: { patterns: 3, calls: 1, input_tokens: 500, output_tokens: 345, effort: 'medium' } } })
        }
        sinceCalls++
        if (sinceCalls === 1) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 1 } })
        }
        if (sinceCalls === 2) {
          return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'fresh', pending_patterns: 1,
            estimate: { patterns: 1, calls: 1, input_tokens: 500, output_tokens: 115, effort: 'none' } } })
        }
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, pending_patterns: 0, groups: [saved] } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        starts.push(body)
        if (starts.length === 1) {
          return HttpResponse.json({ data: analysisJob({ id: 1, state: 'failed', reanalyze: true, since, error_code: 'ANALYSIS_TIMEOUT',
            total_groups: 3, completed_groups: 2, remaining_groups: 1, failed_groups: 1 }) })
        }
        return HttpResponse.json({ data: analysisJob({ id: 2, state: 'completed', reanalyze: true, since, total_groups: 1, completed_groups: 1, remaining_groups: 0 }) })
      }),
    )
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    let panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 3 merchants · 1 AI call · about 845 tokens')
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The AI provider timed out. 1 group not analyzed.')
    expect(alert).not.toHaveTextContent(/private/)
    expect(starts).toEqual([{ action: 'start', reanalyze: true, since, analysis_key: 'r0' }])
    expect(bodies.some(b => b.analyze)).toBe(false)

    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    expect(panel).toHaveTextContent('Estimate: 1 merchant · 1 AI call')
    expect(panel).toHaveTextContent('Thinking depth: None')
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
    ])
    expect(starts).toHaveLength(1)

    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(starts).toEqual([
      { action: 'start', reanalyze: true, since, analysis_key: 'r0' },
      { action: 'start', reanalyze: true, since, analysis_key: 'fresh' },
    ])
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
    ])
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

  it('cancels a refreshed estimate back to the first-screen choice without paid analysis', async () => {
    const bodies: Record<string, unknown>[] = []
    const starts: Record<string, unknown>[] = []
    const since = '2026-12-15T20:00:00.123456Z'
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        bodies.push(body)
        const base = { dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, model: 'openai / gpt-6-luna' }
        if (!body.reanalyze) return HttpResponse.json({ data: { ...base, analysis_key: 'base', pending_patterns: 1 } })
        return HttpResponse.json({ data: { ...base, reanalyze_since: since, analysis_key: 'r1', pending_patterns: 1,
          estimate: { patterns: 1, calls: 1, input_tokens: 300, output_tokens: 145, effort: 'low' } } })
      }),
      http.post(`${API}/categorization-rules/analysis`, async ({ request }) => {
        starts.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ code: 'PATTERN_CHANGED', error: 'patterns changed; preview again', pending_patterns: 1 }, { status: 409 })
      }),
    )
    renderPage(<TransactionsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Re-analyze all merchants' }))
    let panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    fireEvent.click(within(panel).getByRole('button', { name: 'Start' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Transactions changed during the analysis. 1 group not analyzed.')
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    panel = await screen.findByRole('region', { name: 'Re-analyze all merchants' })
    fireEvent.click(within(panel).getByRole('button', { name: 'Cancel' }))
    expect(await screen.findByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Re-analyze all merchants' })).toBeVisible()
    expect(screen.queryByRole('region', { name: 'Re-analyze all merchants' })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(starts).toEqual([{ action: 'start', reanalyze: true, since, analysis_key: 'r1' }])
    expect(bodies).toEqual([
      { scope: 'organize', dry_run: true },
      { scope: 'organize', dry_run: true, reanalyze: true },
      { scope: 'organize', dry_run: true, reanalyze: true, since },
      { scope: 'organize', dry_run: true },
    ])
    expect(bodies.some(b => b.analyze)).toBe(false)
  })

})
