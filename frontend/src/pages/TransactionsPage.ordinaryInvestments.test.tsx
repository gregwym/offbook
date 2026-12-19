import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { renderPage, resetStores } from '../test/testUtils'
import { server } from '../test/server'
import { useTransactionsStore } from '../store/transactionsStore'
import { TransactionsPage } from './TransactionsPage'

beforeEach(resetStores)

it('confirms reviewed investment trade groups from the ordinary uncategorized preview', async () => {
  const base = {
    account_id: 1, source: 'plaid', sample: '2026-05-12 · 1 USD', count: 1, unreviewed: 0,
    from: 'Uncategorized', to: 'Uncategorized', review: true, no_suggestion: true, from_id: 0,
    changes_category: false, changes_tags: false, marks_reviewed: false, symbol: 'USD',
    budget_from: 'No active budget', budget_to: 'No active budget',
    reason: 'Reviewed investment activity · choose a category',
  }
  const buys = Array.from({ length: 24 }, (_, i) => ({
    ...base, key: 'buy-' + i, merchant: 'DEBIT', direction: 'debit', evidence: 'buy buy', amount: '-32',
  }))
  const sells = Array.from({ length: 24 }, (_, i) => ({
    ...base, key: 'sell-' + i, merchant: 'CREDIT', direction: 'credit', evidence: 'sell sell', amount: '32',
  }))
  const flows = [
    { ...base, key: 'flow-debit', merchant: 'DEBIT', direction: 'debit', evidence: 'transfer transfer',
      amount: '-4', count: 4, unreviewed: 4 },
    { ...base, key: 'flow-credit', merchant: 'CREDIT', direction: 'credit', evidence: 'transfer transfer',
      amount: '4', count: 4, unreviewed: 4 },
  ]
  const groups = [...buys, ...sells, ...flows]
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
        scanned: 104, updated: 6, recategorized: 6, skipped_manual: 0, dry_run: false, run_id: 12,
      } })
    }),
  )
  renderPage(<TransactionsPage />)
  expect(await screen.findByText(/Category: Uncategorized/)).toBeVisible()
  fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
  expect(await screen.findByText('Needs your choice · 56 transactions')).toBeVisible()
  const modal = screen.getByRole('dialog', { name: 'Organize transactions' })
  expect(within(modal).getAllByText('Reviewed investment activity · choose a category').length).toBeGreaterThan(0)

  // Count-descending sort puts the two count-4 transfer groups first, then the count-1 trade pairs.
  const buyPickers = () => within(modal).getAllByRole('button', { name: 'Category for DEBIT' })
  fireEvent.click(buyPickers()[1])
  let listbox = within(modal).getByRole('listbox', { name: 'Category for DEBIT' })
  fireEvent.click(within(listbox).getByRole('option', { name: '+ New category' }))
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Buy' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  expect(buyPickers()[1]).toHaveTextContent('Create Buy')

  // Another buy group reuses the staged category without re-entering its definition.
  fireEvent.click(buyPickers()[2])
  listbox = within(modal).getByRole('listbox', { name: 'Category for DEBIT' })
  fireEvent.click(within(listbox).getByRole('option', { name: 'Create Buy' }))
  expect(buyPickers()[2]).toHaveTextContent('Create Buy')

  fireEvent.click(within(modal).getAllByRole('button', { name: 'Category for CREDIT' })[1])
  listbox = within(modal).getByRole('listbox', { name: 'Category for CREDIT' })
  fireEvent.click(within(listbox).getByRole('option', { name: 'Shopping' }))
  fireEvent.click(within(modal).getByRole('button', { name: 'Continue' }))
  expect(within(modal).getByText('Uncategorized → Buy')).toBeVisible()
  expect(within(modal).getByText('Uncategorized → Shopping')).toBeVisible()
  expect(within(modal).getByText('New category · Buy')).toBeVisible()
  fireEvent.click(within(modal).getByRole('button', { name: 'Apply to 3 transactions' }))
  await waitFor(() => expect(calls).toHaveLength(2))
  expect(calls[0]).toEqual({ scope: 'organize', dry_run: true })
  expect(calls[1]).toEqual({
    scope: 'organize',
    selected: ['buy-0', 'buy-1', 'sell-0'],
    choices: { 'sell-0': 11 },
    creates: { 'buy-0': { name: 'Buy' }, 'buy-1': { name: 'Buy' } },
  })
})
