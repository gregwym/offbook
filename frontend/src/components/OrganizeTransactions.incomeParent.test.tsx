import { fireEvent, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { OrganizeTransactions } from './OrganizeTransactions'

const API = '/api/v1'
const options = [
  { id: 1, name: 'Groceries', budget: 'No active budget', can_parent: true },
  { id: 2, name: 'Dining', budget: 'No active budget', can_parent: true },
  { id: 3, name: 'Income', budget: 'No active budget', can_parent: true },
  { id: 4, name: 'Transfer', budget: 'No active budget' },
]

const reviewGroup = {
  key: 'a', merchant: 'Corner Market', direction: 'debit', source: 'manual', account_id: 1,
  sample: '2026-05-02 · -5 USD', count: 1, unreviewed: 1, from: 'Uncategorized', from_id: 0,
  to: 'Uncategorized', reason: 'No reliable match', review: true, no_suggestion: true,
  changes_category: false, changes_tags: false, marks_reviewed: true, amount: '-5', symbol: 'USD',
  budget_from: 'No active budget', budget_to: 'No active budget',
}

describe('OrganizeTransactions new category parent choices', () => {
  beforeEach(() => {
    resetStores()
  })

  it('offers Income as a parent for a new category created from Organize', async () => {
    server.use(http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json({
      data: {
        dry_run: true, scanned: 1, updated: 0, skipped_manual: 0, pending_patterns: 0,
        inbox: { total: 1 }, groups: [reviewGroup], options,
      },
    })))
    renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Category for Corner Market' }))
    fireEvent.click(await screen.findByRole('option', { name: '+ New category' }))
    const dlg = await screen.findByRole('dialog', { name: 'New category' })
    const parent = within(dlg).getByLabelText('Group under (optional)')
    expect(within(parent).getByRole('option', { name: 'Income' })).toHaveValue('3')
    expect(within(parent).queryByRole('option', { name: 'Transfer' })).toBeNull()
    fireEvent.change(within(dlg).getByLabelText('Name'), { target: { value: 'Brokerage Rewards' } })
    fireEvent.change(parent, { target: { value: '3' } })
    fireEvent.click(within(dlg).getByRole('button', { name: 'Add' }))
    expect(screen.queryByRole('dialog', { name: 'New category' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Category for Corner Market' })).toHaveTextContent('Income › Brokerage Rewards')
  })
})
