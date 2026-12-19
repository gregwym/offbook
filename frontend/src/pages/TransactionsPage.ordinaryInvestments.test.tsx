import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { renderPage, resetStores } from '../test/testUtils'
import { server } from '../test/server'
import { useTransactionsStore } from '../store/transactionsStore'
import { TransactionsPage } from './TransactionsPage'

beforeEach(resetStores)

it('confirms reviewed investment trade groups once from the ordinary uncategorized preview', async () => {
  const base = {
    account_id: 1, source: 'plaid', sample: '2026-05-12 · 1 USD', count: 1, unreviewed: 0,
    from: 'Uncategorized', to: 'Uncategorized', review: true, no_suggestion: true, from_id: 0,
    changes_category: false, changes_tags: false, marks_reviewed: false, symbol: 'USD',
    budget_from: 'No active budget', budget_to: 'No active budget',
    reason: 'Reviewed investment activity · choose a category',
  }
  const groups = [
    { ...base, key: 'buy-group', merchant: 'DEBIT', direction: 'debit', evidence: 'buy buy',
      amount: '-768', count: 24 },
    { ...base, key: 'sell-group', merchant: 'CREDIT', direction: 'credit', evidence: 'sell sell',
      amount: '768', count: 24 },
    { ...base, key: 'flow-debit', merchant: 'DEBIT', direction: 'debit', evidence: 'transfer transfer',
      amount: '-4', count: 4, unreviewed: 4 },
    { ...base, key: 'flow-credit', merchant: 'CREDIT', direction: 'credit', evidence: 'transfer transfer',
      amount: '4', count: 4, unreviewed: 4 },
  ]
  const calls: Record<string, unknown>[] = []
  useTransactionsStore.setState({ filter: { category_id: null } })
  server.use(
    http.get('/api/v1/transactions', ({ request }) => {
      const q = new URL(request.url).searchParams
      if (q.get('reviewed') === 'false') return HttpResponse.json({ data: [], total: 0 })
      return HttpResponse.json({
        data: [{ ...fx.transaction1, description: 'DEBIT', merchant_name: null, category_id: null, reviewed_at: '2026-01-01T00:00:00Z' }],
        total: 104,
      })
    }),
    http.post('/api/v1/categorization-rules/apply', async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      calls.push(body)
      if (body.dry_run) {
        return HttpResponse.json({ data: {
          scanned: 104, updated: 0, skipped_manual: 0, dry_run: true, inbox: { total: 0 },
          pending_patterns: 0, groups, options: [
            { id: 11, name: 'Shopping', can_parent: true, budget: 'No active budget' },
          ],
        } })
      }
      return HttpResponse.json({ data: {
        scanned: 104, updated: 48, recategorized: 48, skipped_manual: 0, dry_run: false, run_id: 12,
      } })
    }),
  )
  renderPage(<TransactionsPage />)
  expect(await screen.findByText(/Category: Uncategorized/)).toBeVisible()
  fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
  expect(await screen.findByText('Needs your choice · 56 transactions')).toBeVisible()
  const modal = screen.getByRole('dialog', { name: 'Organize transactions' })
  expect(within(modal).getAllByText('Reviewed investment activity · choose a category')).toHaveLength(4)
  // One buy group and one sell group, plus the two ambiguous transfer groups;
  // count-descending sort puts the count-24 trade groups before the count-4 flows.
  expect(within(modal).getAllByRole('button', { name: 'Category for DEBIT' })).toHaveLength(2)
  expect(within(modal).getAllByRole('button', { name: 'Category for CREDIT' })).toHaveLength(2)
  const buyPicker = () => within(modal).getAllByRole('button', { name: 'Category for DEBIT' })[0]
  fireEvent.click(buyPicker())
  let listbox = within(modal).getByRole('listbox', { name: 'Category for DEBIT' })
  fireEvent.click(within(listbox).getByRole('option', { name: '+ New category' }))
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Buy' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  expect(buyPicker()).toHaveTextContent('Create Buy')

  // One buy selection covers all 24 buy pairs, and one sell selection adds the
  // other 24 pairs; the ambiguous flows stay unselected.
  fireEvent.click(within(modal).getByRole('button', { name: 'Continue' }))
  expect(within(modal).getByText('Uncategorized → Buy')).toBeVisible()
  expect(within(modal).getByRole('button', { name: 'Apply to 24 transactions' })).toBeVisible()
  fireEvent.click(within(modal).getByRole('button', { name: 'Back' }))

  fireEvent.click(within(modal).getAllByRole('button', { name: 'Category for CREDIT' })[0])
  listbox = within(modal).getByRole('listbox', { name: 'Category for CREDIT' })
  fireEvent.click(within(listbox).getByRole('option', { name: 'Shopping' }))
  fireEvent.click(within(modal).getByRole('button', { name: 'Continue' }))
  expect(within(modal).getByText('Uncategorized → Buy')).toBeVisible()
  expect(within(modal).getByText('Uncategorized → Shopping')).toBeVisible()
  expect(within(modal).getByText('New category · Buy')).toBeVisible()
  expect(within(modal).getByRole('button', { name: 'Apply to 48 transactions' })).toBeVisible()
  fireEvent.click(within(modal).getByRole('button', { name: 'Apply to 48 transactions' }))
  await waitFor(() => expect(calls).toHaveLength(2))
  expect(calls[0]).toEqual({ scope: 'organize', dry_run: true })
  expect(calls[1]).toEqual({
    scope: 'organize',
    selected: ['buy-group', 'sell-group'],
    choices: { 'sell-group': 11 },
    creates: { 'buy-group': { name: 'Buy' } },
  })
})

it('lets pending ordinary trade groups be chosen once without analyzing first', async () => {
  const base = {
    account_id: 1, source: 'plaid', sample: '2026-05-12 · 1 USD', count: 1, unreviewed: 0,
    from: 'Uncategorized', to: 'Uncategorized', review: true, no_suggestion: true, from_id: 0,
    changes_category: false, changes_tags: false, marks_reviewed: false, symbol: 'USD',
    budget_from: 'No active budget', budget_to: 'No active budget',
    reason: 'No reliable match',
  }
  const groups = [
    { ...base, key: 'buy-group', merchant: 'DEBIT', direction: 'debit', evidence: 'buy buy',
      amount: '-768', count: 24, unreviewed: 48, marks_reviewed: true },
    { ...base, key: 'sell-group', merchant: 'CREDIT', direction: 'credit', evidence: 'sell sell',
      amount: '768', count: 24, unreviewed: 48, marks_reviewed: true },
    { ...base, key: 'flow-debit', merchant: 'DEBIT', direction: 'debit', evidence: 'transfer transfer',
      amount: '-4', count: 4, unreviewed: 4 },
    { ...base, key: 'flow-credit', merchant: 'CREDIT', direction: 'credit', evidence: 'transfer transfer',
      amount: '4', count: 4, unreviewed: 4 },
  ]
  const calls: Record<string, unknown>[] = []
  useTransactionsStore.setState({ filter: { category_id: null } })
  server.use(
    http.get('/api/v1/transactions', ({ request }) => {
      const q = new URL(request.url).searchParams
      if (q.get('reviewed') === 'false') return HttpResponse.json({ data: [], total: 0 })
      return HttpResponse.json({
        data: [{ ...fx.transaction1, description: 'DEBIT', merchant_name: null, category_id: null, reviewed_at: null }],
        total: 104,
      })
    }),
    http.post('/api/v1/categorization-rules/apply', async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      calls.push(body)
      if (body.dry_run) {
        return HttpResponse.json({ data: {
          scanned: 104, updated: 0, skipped_manual: 0, dry_run: true, inbox: { total: 0 },
          model: 'openai / demo', analysis_key: 'k0', pending_patterns: 49, groups, options: [
            { id: 11, name: 'Shopping', can_parent: true, budget: 'No active budget' },
          ],
        } })
      }
      return HttpResponse.json({ data: {
        scanned: 104, updated: 48, recategorized: 48, skipped_manual: 0, dry_run: false, run_id: 12,
      } })
    }),
  )
  renderPage(<TransactionsPage />)
  expect(await screen.findByText(/Category: Uncategorized/)).toBeVisible()
  fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
  const modal = await screen.findByRole('dialog', { name: 'Organize transactions' })
  expect(await within(modal).findByText('Needs your choice · 56 transactions')).toBeVisible()
  expect(within(modal).getByText('49 groups not analyzed yet. Nothing is sent to demo until you choose.')).toBeVisible()
  expect(within(modal).getByRole('button', { name: 'Analyze new merchants' })).toBeVisible()
  expect(within(modal).getByRole('button', { name: 'Re-analyze all merchants' })).toBeVisible()
  expect(within(modal).getAllByText('No reliable match')).toHaveLength(4)
  expect(within(modal).getAllByRole('button', { name: 'Category for DEBIT' })).toHaveLength(2)
  expect(within(modal).getAllByRole('button', { name: 'Category for CREDIT' })).toHaveLength(2)
  const buyPicker = () => within(modal).getAllByRole('button', { name: 'Category for DEBIT' })[0]
  fireEvent.click(buyPicker())
  const listbox = within(modal).getByRole('listbox', { name: 'Category for DEBIT' })
  fireEvent.click(within(listbox).getByRole('option', { name: '+ New category' }))
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Buy' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  expect(buyPicker()).toHaveTextContent('Create Buy')
  fireEvent.click(within(modal).getByRole('button', { name: 'Continue' }))
  expect(within(modal).getByText('Uncategorized → Buy')).toBeVisible()
  expect(within(modal).getByRole('button', { name: 'Apply to 24 transactions' })).toBeVisible()
  fireEvent.click(within(modal).getByRole('button', { name: 'Apply to 24 transactions' }))
  await waitFor(() => expect(calls).toHaveLength(2))
  expect(calls[0]).toEqual({ scope: 'organize', dry_run: true })
  expect(calls[1]).toEqual({
    scope: 'organize',
    selected: ['buy-group'],
    choices: {},
    creates: { 'buy-group': { name: 'Buy' } },
  })
})
