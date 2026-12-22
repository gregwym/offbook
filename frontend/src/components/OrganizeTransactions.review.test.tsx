import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { delay, http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { useAuthStore } from '../store/authStore'
import type { CategorySuggestion } from '../types/categorizationRule'
import { OrganizeTransactions } from './OrganizeTransactions'

const API = '/api/v1'

const options = [
  { id: 1, name: 'Shopping', budget: 'No active budget', can_parent: true },
  { id: 2, name: 'Online Marketplaces', parent_id: 1, budget: 'No active budget' },
  { id: 3, name: 'Groceries', budget: 'No active budget', can_parent: true },
  { id: 4, name: 'Housing', budget: 'No active budget', can_parent: true },
  { id: 5, name: 'Home Improvement', parent_id: 1, budget: 'No active budget' },
  { id: 6, name: 'Dining', budget: 'No active budget', can_parent: true },
]

const base = {
  direction: 'debit', source: 'manual', account_id: 1, sample: '2026-05-02 · -5 USD',
  count: 1, unreviewed: 1, from: 'Shopping', from_id: 1, to: 'Groceries',
  review: false, changes_category: true, changes_tags: false, marks_reviewed: true,
  amount: '-5', symbol: 'USD', budget_from: 'No active budget', budget_to: 'No active budget',
  reason: 'Bank mapping',
}

function preview(groups: Record<string, unknown>[], suggestions?: CategorySuggestion[], rest: Record<string, unknown> = {}) {
  return {
    data: {
      dry_run: true, scanned: 1, updated: 0, skipped_manual: 0, pending_patterns: 0,
      inbox: { total: 1 }, groups, options, ...(suggestions ? { category_suggestions: suggestions } : {}), ...rest,
    },
  }
}

describe('OrganizeTransactions merchant review redesign', () => {
  beforeEach(() => {
    resetStores()
  })

  function renderOrganizer(accountName: (id: number) => string | undefined = () => 'Prime Visa') {
    renderPage(<OrganizeTransactions onChange={() => {}} accountName={accountName} />)
  }

  async function openReview() {
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
  }

  it('shows the merchant table with full paths, account labels, confidence and one-sentence reasons', async () => {
    const groups = [
      {
        ...base, key: 'bazaar', merchant: 'Synthetic Bazaar', count: 2, unreviewed: 2, confidence: .92,
        from: 'Home Improvement', from_id: 5, to: 'Online Marketplaces', amount: '33.75',
        reason: 'Refunds for marketplace purchases. Extra detail should only live in the title.',
        transactions: [
          { id: 101, date: '2026-04-05', name: 'Synthetic Bazaar', bank_description: 'SYNTH MARKET 101', amount: '11.25', currency: 'USD', account_id: 1, category_id: 5 },
          { id: 102, date: '2026-03-04', name: 'Synthetic Bazaar', bank_description: 'SYNTH ONLINE 202', amount: '22.50', currency: 'USD', account_id: 1, category_id: 5 },
        ],
      },
      {
        ...base, key: 'three', merchant: 'Three Account Shop', count: 3, unreviewed: 3, to: 'Groceries',
        amount: '-30', evidence: 'FOOD_AND_DRINK_GROCERIES HIGH', reason: 'Bank mapping',
        transactions: [
          { id: 201, date: '2026-05-01', name: 'Three Account Shop', bank_description: 'THREE 1', amount: '-10', currency: 'USD', account_id: 1, category_id: 1 },
          { id: 202, date: '2026-05-02', name: 'Three Account Shop', bank_description: 'THREE 2', amount: '-10', currency: 'USD', account_id: 2, category_id: 1 },
          { id: 203, date: '2026-05-03', name: 'Three Account Shop', bank_description: 'THREE 3', amount: '-10', currency: 'USD', account_id: 3, category_id: 1 },
        ],
      },
      {
        ...base, key: 'two', merchant: 'Two Account Shop', count: 2, unreviewed: 2, to: 'Groceries',
        amount: '-20', reason: 'Matches history',
        transactions: [
          { id: 301, date: '2026-04-01', name: 'Two Account Shop', bank_description: 'TWO 1', amount: '-10', currency: 'USD', account_id: 1, category_id: 1 },
          { id: 302, date: '2026-04-02', name: 'Two Account Shop', bank_description: 'TWO 2', amount: '-10', currency: 'USD', account_id: 2, category_id: 1 },
        ],
      },
      {
        ...base, key: 'corner', merchant: 'Corner Market', count: 1, unreviewed: 1, review: true,
        from: 'Shopping', from_id: 1, to: 'Online Marketplaces', changes_category: true,
        reason: 'Suggested from past trips',
      },
      {
        ...base, key: 'pending', merchant: 'Pending Shop', count: 1, unreviewed: 1, review: true,
        from: 'Uncategorized', from_id: 0, to: 'Uncategorized', changes_category: false, no_suggestion: true,
        pending: true, limitation: 'This merchant is waiting for the bank.', reason: 'No reliable match',
      },
    ]
    server.use(http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json(preview(groups))))
    renderOrganizer(id => id === 1 ? 'Prime Visa' : id === 2 ? 'Coinbase One Card' : 'Checking')

    await openReview()
    expect(screen.getByRole('columnheader', { name: 'Merchant' })).toBeVisible()
    expect(screen.getByRole('columnheader', { name: 'AI' })).toBeVisible()
    expect(screen.queryByText('one decision per merchant · same columns as Transactions')).toBeNull()

    const bazaar = screen.getByRole('checkbox', { name: 'Select Synthetic Bazaar' }).closest('tr')!
    expect(bazaar).toHaveTextContent('Mar 4')
    expect(bazaar).toHaveTextContent('Apr 5')
    expect(bazaar).toHaveTextContent('Shopping › Home Improvement')
    expect(bazaar).toHaveTextContent('Online Marketplaces')
    expect(bazaar).toHaveTextContent('AI 92%')
    expect(bazaar).toHaveTextContent('Refunds for marketplace purchases')
    expect(bazaar).not.toHaveTextContent('Extra detail should only live')
    expect(within(bazaar).getByTitle('Refunds for marketplace purchases. Extra detail should only live in the title.')).toBeInTheDocument()

    const three = screen.getByRole('checkbox', { name: 'Select Three Account Shop' }).closest('tr')!
    expect(three).toHaveTextContent('3 accounts')
    expect(three).toHaveTextContent('Bank')
    const two = screen.getByRole('checkbox', { name: 'Select Two Account Shop' }).closest('tr')!
    expect(two).toHaveTextContent('Prime Visa, Coinbase One Card')

    const cornerPicker = screen.getByRole('button', { name: 'Category for Corner Market' })
    expect(cornerPicker).toHaveTextContent('Shopping › Online Marketplaces')
    expect(cornerPicker).not.toHaveTextContent('Suggested ·')
    const pending = screen.getByRole('button', { name: 'Category for Pending Shop' }).closest('tr')!
    expect(pending).toHaveTextContent('Pending · posts later')
    expect(pending).toHaveTextContent('This merchant is waiting for the bank')
    expect(pending).toHaveTextContent('No reliable match')
  })

  it('expands transaction details, excludes unchecked rows and updates counts and totals', async () => {
    const calls: Record<string, unknown>[] = []
    const transactions = Array.from({ length: 13 }, (_, i) => ({
      id: i + 1,
      date: `2026-05-${String(i + 1).padStart(2, '0')}`,
      name: 'Big Box',
      bank_description: `BIG BOX ${i + 1}`,
      amount: '-10',
      currency: 'USD',
      account_id: 1,
      category_id: 3,
    }))
    const groups = [{
      ...base, key: 'big', merchant: 'Big Box', count: 13, unreviewed: 13,
      from: 'Uncategorized', from_id: 0, to: 'Groceries', amount: '-130',
      reason: 'Groceries', transactions,
    }]
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        calls.push(body)
        if (body.dry_run) return HttpResponse.json(preview(groups))
        return HttpResponse.json({ data: { dry_run: false, scanned: 12, updated: 12, recategorized: 12, skipped_manual: 0, run_id: 1 } })
      }),
      http.post(`${API}/categorization-rules/apply-runs/:id/undo`, () => HttpResponse.json({ data: { id: 1, scope: 'organize', rows_changed: 11, rows_restored: 11, created_at: '2026-12-20T00:00:00Z' } })),
    )
    renderOrganizer()
    await openReview()
    expect(screen.getByText('1 merchant · 13 transactions selected')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Show transactions for Big Box' }))
    expect(screen.getAllByRole('checkbox', { name: /^Select Big Box \d+$/ })).toHaveLength(10)
    expect(screen.getByRole('columnheader', { name: 'Bank description' })).toBeVisible()
    expect(screen.getAllByRole('columnheader', { name: 'Category' }).length).toBeGreaterThanOrEqual(2)
    fireEvent.click(screen.getByRole('button', { name: 'Show all 13' }))
    const detailBoxes = screen.getAllByRole('checkbox', { name: /^Select Big Box \d+$/ })
    expect(detailBoxes).toHaveLength(13)
    expect(screen.getByText('BIG BOX 1')).toBeVisible()
    expect(screen.getAllByText('-10.00 USD').length).toBeGreaterThan(0)

    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Big Box 1' }))
    expect(screen.getByRole('checkbox', { name: 'Select Big Box 1' })).not.toBeChecked()
    const row = screen.getByRole('checkbox', { name: 'Select Big Box' }).closest('tr')!
    expect(row).toHaveTextContent('12')
    expect(row).toHaveTextContent('-120.00 USD')
    expect(screen.getByText('1 merchant · 12 transactions selected')).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply to 12 transactions' }))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({ scope: 'organize', selected: ['big'], choices: {}, excluded: [1] })
  })

  it('keeps row checkboxes in step with their merchant', async () => {
    const transactions = [1, 2, 3].map(id => ({
      id, date: '2026-12-01', name: 'Big Box', bank_description: 'BIG BOX ' + id,
      amount: '-10', currency: 'USD', account_id: 1, category_id: 3,
    }))
    const groups = [{
      ...base, key: 'big', merchant: 'Big Box', count: 3, unreviewed: 3, review: true,
      from: 'Shopping', from_id: 1, to: 'Groceries', amount: '-30', reason: 'Groceries', transactions,
    }]
    server.use(http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json(preview(groups))))
    renderOrganizer()
    await openReview()
    fireEvent.click(screen.getByRole('button', { name: 'Show transactions for Big Box' }))
    const merchant = () => screen.getByRole('checkbox', { name: 'Select Big Box' })
    const row = (id: number) => screen.getByRole('checkbox', { name: 'Select Big Box ' + id })
    expect(merchant()).not.toBeChecked()
    for (const id of [1, 2, 3]) expect(row(id)).not.toBeChecked()

    // One row of an unchecked merchant selects only that row.
    fireEvent.click(row(2))
    expect(merchant()).toBeChecked()
    expect(row(1)).not.toBeChecked()
    expect(row(2)).toBeChecked()
    expect(screen.getByText('1 merchant · 1 transaction selected')).toBeVisible()

    // Unchecking the last row unchecks the merchant and forgets the row picks.
    fireEvent.click(row(2))
    expect(merchant()).not.toBeChecked()
    fireEvent.click(merchant())
    for (const id of [1, 2, 3]) expect(row(id)).toBeChecked()
    expect(screen.getByText('1 merchant · 3 transactions selected')).toBeVisible()
  })

  it('leaves conflicting and cross-merchant reason rows unchecked and labels why', async () => {
    const groups = [
      {
        ...base, key: 'mixed-choice', merchant: 'Synthetic Mixed Shop', count: 2, unreviewed: 2, review: true,
        conflict: true, from: 'Shopping', from_id: 1, to: 'Groceries', changes_category: true,
        reason: 'AI split: Coffee 1 · Restaurant 1',
      },
      {
        ...base, key: 'hardware', merchant: 'Synthetic Hardware Store', count: 2, unreviewed: 2,
        review: true, from: 'Shopping', from_id: 1, to: 'Groceries', changes_category: true,
        reason: 'Matched with synthetic dessert kiosk purchases only',
      },
      {
        ...base, key: 'dessert', merchant: 'Synthetic Dessert Kiosk', count: 3, unreviewed: 3,
        review: false, reason: 'Ice cream shop',
      },
      {
        ...base, key: 'corner', merchant: 'Corner Market', count: 1, unreviewed: 1,
        review: false, reason: 'Corner Market matched Market Basket',
      },
      {
        ...base, key: 'basket', merchant: 'Market Basket', count: 1, unreviewed: 1,
        review: false, reason: 'Weekly shop',
      },
      {
        ...base, key: 'interest', merchant: 'Interest Payment', count: 1, unreviewed: 1,
        review: false, reason: 'Bank mapping',
      },
      {
        ...base, key: 'debit', merchant: 'Debit', count: 1, unreviewed: 1,
        review: false, reason: 'Bank mapping',
      },
      {
        ...base, key: 'generic-mention', merchant: 'Generic Mention Shop', count: 1, unreviewed: 1,
        review: false, reason: 'Matched Interest Payment and Debit Card Purchase only',
      },
    ]
    server.use(http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json(preview(groups))))
    renderOrganizer()
    await openReview()

    const mixed = screen.getByRole('checkbox', { name: 'Select Synthetic Mixed Shop' })
    expect(mixed).not.toBeChecked()
    expect(mixed.closest('tr')).toHaveTextContent('AI suggested different categories')
    const hardware = screen.getByRole('checkbox', { name: 'Select Synthetic Hardware Store' })
    expect(hardware).not.toBeChecked()
    expect(hardware.closest('tr')).toHaveTextContent('Reason mentions another merchant')
    // A reason naming its own merchant is not flagged, even if it names another.
    expect(screen.getByRole('checkbox', { name: 'Select Corner Market' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Select Corner Market' }).closest('tr')).not.toHaveTextContent('Reason mentions another merchant')
    expect(screen.getByRole('checkbox', { name: 'Select Synthetic Dessert Kiosk' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Select Synthetic Dessert Kiosk' }).closest('tr')).not.toHaveTextContent('Reason mentions another merchant')
    // Generic bank words such as Interest Payment or Debit never trigger the warning.
    expect(screen.getByRole('checkbox', { name: 'Select Generic Mention Shop' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Select Generic Mention Shop' }).closest('tr')).not.toHaveTextContent('Reason mentions another merchant')
  })

  it('totals each currency separately and updates the totals after excluding a row', async () => {
    const calls: Record<string, unknown>[] = []
    const groups = [{
      ...base, key: 'multi', merchant: 'Multi Currency Shop', count: 2, unreviewed: 2,
      from: 'Uncategorized', from_id: 0, to: 'Groceries', amount: '-75', symbol: 'USD',
      reason: 'Groceries',
      transactions: [
        { id: 501, date: '2026-05-02', name: 'Multi Currency Shop', bank_description: 'MULTI USD', amount: '-40', currency: 'USD', account_id: 1, category_id: 3 },
        { id: 502, date: '2026-05-01', name: 'Multi Currency Shop', bank_description: 'MULTI CAD', amount: '-35', currency: 'CAD', account_id: 2, category_id: 3 },
      ],
    }]
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        calls.push(body)
        if (body.dry_run) return HttpResponse.json(preview(groups, undefined, {
          options: [...options, { id: 7, name: 'Sample CAD Account', budget: 'No active budget' }],
        }))
        return HttpResponse.json({ data: { dry_run: false, scanned: 1, updated: 1, recategorized: 1, skipped_manual: 0, run_id: 1 } })
      }),
    )
    renderOrganizer(id => id === 1 ? 'Sample Visa' : 'Sample CAD Account')
    await openReview()
    const row = screen.getByRole('checkbox', { name: 'Select Multi Currency Shop' }).closest('tr')!
    expect(row).toHaveTextContent('-40.00 USD')
    expect(row).toHaveTextContent('-35.00 CAD')
    expect(row).not.toHaveTextContent('-75.00')

    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(screen.getByText('-40.00 USD')).toBeVisible()
    expect(screen.getByText('-35.00 CAD')).toBeVisible()
    expect(screen.queryByText('-75.00 USD')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))

    fireEvent.click(screen.getByRole('button', { name: 'Show transactions for Multi Currency Shop' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Multi Currency Shop 501' }))
    const updatedRow = screen.getByRole('checkbox', { name: 'Select Multi Currency Shop' }).closest('tr')!
    expect(updatedRow).not.toHaveTextContent('-40.00 USD')
    expect(updatedRow).toHaveTextContent('-35.00 CAD')
    expect(screen.getByText('1 merchant · 1 transaction selected')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(screen.getByText('-35.00 CAD')).toBeVisible()
    expect(screen.queryByText('-40.00 USD')).toBeNull()
    expect(screen.getByText('1 transaction')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Apply to 1 transaction' })).toBeVisible()
    await waitFor(() => expect(calls.length).toBeGreaterThan(0))
  })

  it('shows the mobile card count and total message', async () => {
    const groups = [{
      ...base, key: 'card', merchant: 'Card Shop', count: 3, unreviewed: 3,
      from: 'Uncategorized', from_id: 0, to: 'Groceries', amount: '-30', symbol: 'USD', reason: 'Groceries',
      transactions: [
        { id: 601, date: '2026-05-03', name: 'Card Shop', bank_description: 'CARD 1', amount: '-10', currency: 'USD', account_id: 1, category_id: 3 },
        { id: 602, date: '2026-05-02', name: 'Card Shop', bank_description: 'CARD 2', amount: '-10', currency: 'USD', account_id: 1, category_id: 3 },
        { id: 603, date: '2026-05-01', name: 'Card Shop', bank_description: 'CARD 3', amount: '-10', currency: 'USD', account_id: 1, category_id: 3 },
      ],
    }]
    server.use(http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json(preview(groups))))
    const original = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: false, media: query, onchange: null,
      addListener: () => {}, removeListener: () => {},
      addEventListener: () => {}, removeEventListener: () => {},
      dispatchEvent: () => false,
    })) as unknown as typeof window.matchMedia
    try {
      renderOrganizer()
      await openReview()
      expect(screen.getByRole('dialog', { name: 'Organize transactions' })).toHaveTextContent('3 transactions · -30.00 USD')
    } finally {
      window.matchMedia = original
    }
  })

  it('orders risky and choice rows before existing-category changes before ready rows and selects all', async () => {
    const groups = [
      { ...base, key: 'ready', merchant: 'Ready Shop', count: 1, unreviewed: 1 },
      {
        ...base, key: 'change', merchant: 'Store', count: 2, unreviewed: 2, review: true,
        from: 'Shopping', from_id: 1, to: 'Groceries', changes_category: true,
        reason: 'AI suggests Groceries',
      },
      {
        ...base, key: 'choice', merchant: 'Kiosk', count: 3, unreviewed: 3, review: true,
        from: 'Uncategorized', from_id: 0, to: 'Uncategorized', changes_category: false,
        no_suggestion: true, reason: 'No reliable match',
      },
      {
        ...base, key: 'risk', merchant: 'Risky Shop', count: 4, unreviewed: 4, review: true,
        conflict: true, from: 'Shopping', from_id: 1, to: 'Groceries', changes_category: true,
        reason: 'AI suggested two categories',
      },
    ]
    server.use(http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json(preview(groups))))
    renderOrganizer()
    await openReview()
    const risk = screen.getByRole('checkbox', { name: 'Select Risky Shop' }).closest('tr')!
    const choice = screen.getByRole('button', { name: 'Category for Kiosk' }).closest('tr')!
    const change = screen.getByRole('checkbox', { name: 'Select Store' }).closest('tr')!
    const ready = screen.getByRole('checkbox', { name: 'Select Ready Shop' }).closest('tr')!
    expect(risk.compareDocumentPosition(choice) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(choice.compareDocumentPosition(change) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(change.compareDocumentPosition(ready) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    const all = screen.getByRole('checkbox', { name: 'Select all' })
    expect(all).not.toBeChecked()
    fireEvent.click(all)
    expect(screen.getByRole('checkbox', { name: 'Select Risky Shop' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Select Store' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Select Ready Shop' })).toBeChecked()
  })
})

describe('OrganizeTransactions category suggestions', () => {
  beforeEach(() => {
    resetStores()
  })

  function renderOrganizer() {
    renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
  }

  const baseGroup = {
    ...base, key: 'hearth', merchant: 'Hearth Shop', count: 1, unreviewed: 1,
    from: 'Home Improvement', from_id: 5, to: 'Groceries', review: true, changes_category: true,
    reason: 'Synthetic suggestion target',
  }

  it('applies a move with PATCH parent_id, refreshes the preview, keeps picks and updates the full path', async () => {
    const calls: Record<string, unknown>[] = []
    const patches: Record<string, unknown>[] = []
    let previews = 0
    const suggestion: CategorySuggestion = {
      action: 'move', category_id: 5, category_slug: 'home-improvement', category: 'Home Improvement',
      parent_id: 1, parent: 'Shopping', proposed_parent_id: 4, proposed_parent: 'Housing',
      before: 'Shopping › Home Improvement', after: 'Housing › Home Improvement',
      reason: 'Home repair stores are housing. Another sentence.', usage: { transactions: 7, splits: 0, rules: 0, budgets: 0, subcategories: 0 }, confidence: .92,
      examples: ['Hearth Shop'],
    }
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        calls.push(await request.json() as Record<string, unknown>)
        previews++
        const opts = previews === 1 ? options : options.map(o => o.id === 5 ? { ...o, parent_id: 4 } : o)
        return HttpResponse.json(preview([baseGroup], previews === 1 ? [suggestion] : undefined, { options: opts }))
      }),
      http.patch(`${API}/categories/5`, async ({ request }) => {
        patches.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: { id: 5, name: 'Home Improvement', parent_id: 4, slug: 'home-improvement', is_system: false } })
      }),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    const suggestions = await screen.findByRole('region', { name: 'Suggested category changes' })
    expect(suggestions).toHaveTextContent('Move Home Improvement from Shopping to Housing · 7 transactions')
    expect(within(suggestions).getByTitle('Home repair stores are housing')).toBeInTheDocument()
    const box = screen.getByRole('checkbox', { name: 'Select Hearth Shop' })
    fireEvent.click(box)
    expect(box).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Select Hearth Shop' }).closest('tr')).toHaveTextContent('Shopping › Home Improvement')

    fireEvent.click(within(suggestions).getByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(patches).toEqual([{ parent_id: 4 }]))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({ scope: 'organize', dry_run: true })
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'Select Hearth Shop' })).toBeChecked())
    expect(screen.getByRole('checkbox', { name: 'Select Hearth Shop' }).closest('tr')).toHaveTextContent('Housing › Home Improvement')
    expect(screen.queryByText(/Move Home Improvement/)).toBeNull()
  })

  it('applies a rename with PATCH name and a merge with DELETE replace_with', async () => {
    const patches: Record<string, unknown>[] = []
    const deletes: string[] = []
    let previews = 0
    const rename: CategorySuggestion = {
      action: 'rename', category_id: 6, category_slug: 'dining', category: 'Dining',
      proposed_name: 'Restaurants', before: 'Dining', after: 'Restaurants',
      reason: 'Most visits are restaurants.', usage: { transactions: 4, splits: 0, rules: 0, budgets: 0, subcategories: 0 }, confidence: .9,
    }
    const merge: CategorySuggestion = {
      action: 'merge', category_id: 2, category_slug: 'online', category: 'Online Marketplaces',
      target_id: 3, target: 'Groceries', before: 'Online Marketplaces', after: 'Groceries',
      reason: 'Same use as groceries.', usage: { transactions: 2, splits: 0, rules: 0, budgets: 0, subcategories: 0 }, confidence: .88,
    }
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        await request.json()
        previews++
        const suggestions = previews === 1 ? [rename] : previews === 2 ? [merge] : undefined
        return HttpResponse.json(preview([baseGroup], suggestions))
      }),
      http.patch(`${API}/categories/6`, async ({ request }) => {
        patches.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: { id: 6, name: 'Restaurants', slug: 'restaurants', is_system: false } })
      }),
      http.delete(`${API}/categories/2`, ({ request }) => {
        deletes.push(new URL(request.url).search)
        return HttpResponse.json({ data: { transactions: 2, splits: 0, rules: 0, budgets: 0, subcategories: 0 } })
      }),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    let region = await screen.findByRole('region', { name: 'Suggested category changes' })
    const renameRow = within(region).getByText(/Rename Dining to Restaurants/).closest('article')!
    fireEvent.click(within(renameRow).getByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(patches).toEqual([{ name: 'Restaurants' }]))
    await waitFor(() => expect(previews).toBe(2))

    region = await screen.findByRole('region', { name: 'Suggested category changes' })
    const mergeRow = within(region).getByText(/Merge Online Marketplaces into Groceries/).closest('article')!
    fireEvent.click(within(mergeRow).getByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(deletes).toEqual(['?replace_with=3']))
    await waitFor(() => expect(previews).toBe(3))
    expect(screen.queryByRole('region', { name: 'Suggested category changes' })).toBeNull()
  })

  it('stays on Review after applying a suggestion, keeps picks and choices, and shows the refresh message', async () => {
    const calls: Record<string, unknown>[] = []
    const patches: Record<string, unknown>[] = []
    let previews = 0
    const createGroup = {
      ...base, key: 'new-store', merchant: 'New Store', count: 1, unreviewed: 1,
      from: 'Uncategorized', from_id: 0, to: 'Coffee', parent: 'Dining', create: true, reliable: true,
      review: true, changes_category: true, reason: 'New category',
    }
    const suggestion: CategorySuggestion = {
      action: 'move', category_id: 5, category_slug: 'home-improvement', category: 'Home Improvement',
      parent_id: 1, parent: 'Shopping', proposed_parent_id: 4, proposed_parent: 'Housing',
      before: 'Shopping › Home Improvement', after: 'Housing › Home Improvement',
      reason: 'Home repair stores are housing.', usage: { transactions: 7, splits: 0, rules: 0, budgets: 0, subcategories: 0 }, confidence: .92,
    }
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        calls.push(await request.json() as Record<string, unknown>)
        previews++
        if (previews > 1) await delay(40)
        const opts = previews === 1 ? options : options.map(o => o.id === 5 ? { ...o, parent_id: 4 } : o)
        return HttpResponse.json(preview([createGroup, baseGroup], previews === 1 ? [suggestion] : undefined, { options: opts }))
      }),
      http.patch(`${API}/categories/5`, async ({ request }) => {
        patches.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: { id: 5, name: 'Home Improvement', parent_id: 4, slug: 'home-improvement', is_system: false } })
      }),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByRole('heading', { name: 'Confirm new categories' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByRole('heading', { name: 'Review transactions' })).toBeVisible()
    const box = screen.getByRole('checkbox', { name: 'Select Hearth Shop' })
    fireEvent.click(box)
    expect(box).toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Category for Hearth Shop' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Dining' }))
    expect(screen.getByRole('button', { name: 'Category for Hearth Shop' })).toHaveTextContent('Dining')

    const region = await screen.findByRole('region', { name: 'Suggested category changes' })
    fireEvent.click(within(region).getByRole('button', { name: 'Apply' }))
    expect(await screen.findByText('Category updated. Refreshing suggestions…')).toBeVisible()
    await waitFor(() => expect(patches).toEqual([{ parent_id: 4 }]))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(await screen.findByText('Category updated.')).toBeVisible()
    expect(screen.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
    expect(screen.queryByRole('heading', { name: 'Confirm new categories' })).toBeNull()
    expect(screen.queryByText('Transactions changed since the preview. Refreshing…')).toBeNull()
    expect(screen.getByRole('checkbox', { name: 'Select Hearth Shop' })).toBeChecked()
    expect(screen.getByRole('button', { name: 'Category for Hearth Shop' })).toHaveTextContent('Dining')
  })

  it('keeps picks and manual choices when a rename changes the row keys', async () => {
    let previews = 0
    const tx = (id: number, name: string) => ({ id, date: '2026-05-02', name, bank_description: '', amount: '-5', currency: 'USD', account_id: 1, category_id: 1 })
    const row = (key: string, id: number, merchant: string, to: string) => ({
      ...base, key, merchant, review: true, to, to_id: 6, transactions: [tx(id, merchant)],
    })
    const rename: CategorySuggestion = {
      action: 'rename', category_id: 6, category_slug: 'dining', category: 'Dining',
      proposed_name: 'Restaurants', before: 'Dining', after: 'Restaurants',
      reason: 'Most visits are restaurants.', usage: { transactions: 4, splits: 0, rules: 0, budgets: 0, subcategories: 0 }, confidence: .9,
    }
    server.use(
      http.post(`${API}/categorization-rules/apply`, () => {
        previews++
        const [tag, to] = previews === 1 ? ['old', 'Dining'] : ['new', 'Restaurants']
        const opts = options.map(o => o.id === 6 ? { ...o, name: to } : o)
        return HttpResponse.json(preview([
          row(`${tag}-picked`, 1, 'Picked Shop', to), row(`${tag}-chosen`, 2, 'Chosen Shop', to), row(`${tag}-idle`, 3, 'Idle Shop', to),
        ], previews === 1 ? [rename] : undefined, { options: opts }))
      }),
      http.patch(`${API}/categories/6`, () => HttpResponse.json({ data: { id: 6, name: 'Restaurants', slug: 'dining', is_system: false } })),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByRole('heading', { name: 'Review transactions' })).toBeVisible()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Picked Shop' }))
    fireEvent.click(screen.getByRole('button', { name: 'Category for Chosen Shop' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Housing' }))
    fireEvent.click(within(await screen.findByRole('region', { name: 'Suggested category changes' })).getByRole('button', { name: 'Apply' }))
    expect(await screen.findByText('Category updated.')).toBeVisible()
    expect(screen.getByRole('checkbox', { name: 'Select Picked Shop' })).toBeChecked()
    expect(screen.getByRole('button', { name: 'Category for Picked Shop' })).toHaveTextContent('Restaurants')
    expect(screen.getByRole('checkbox', { name: 'Select Chosen Shop' })).toBeChecked()
    expect(screen.getByRole('button', { name: 'Category for Chosen Shop' })).toHaveTextContent('Housing')
    expect(screen.getByRole('checkbox', { name: 'Select Idle Shop' })).not.toBeChecked()
  })

  it('shows the path of the suggested category when two share a name', async () => {
    const twins = [...options, { id: 7, name: 'Supplies', parent_id: 1, budget: 'No active budget' }, { id: 8, name: 'Supplies', parent_id: 4, budget: 'No active budget' }]
    server.use(http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json(preview([
      { ...base, key: 'twin', merchant: 'Twin Shop', review: true, from: 'Groceries', from_id: 3, to: 'Supplies', to_id: 8 },
    ], undefined, { options: twins }))))
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByRole('heading', { name: 'Review transactions' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Category for Twin Shop' })).toHaveTextContent('Housing › Supplies')
  })

  it('dismisses a suggestion until the panel closes', async () => {
    const suggestion: CategorySuggestion = {
      action: 'move', category_id: 5, category_slug: 'home-improvement', category: 'Home Improvement',
      parent_id: 1, parent: 'Shopping', proposed_parent_id: 4, proposed_parent: 'Housing',
      before: 'Shopping › Home Improvement', after: 'Housing › Home Improvement',
      reason: 'Home repair stores are housing.', usage: { transactions: 7, splits: 0, rules: 0, budgets: 0, subcategories: 0 }, confidence: .92,
    }
    const other: CategorySuggestion = {
      ...suggestion, action: 'rename', category_id: 6, category: 'Dining', proposed_name: 'Restaurants',
      before: 'Dining', after: 'Restaurants', reason: 'Most visits are restaurants.',
    }
    let calls = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, () => {
        calls++
        return HttpResponse.json(preview([baseGroup], [suggestion, other]))
      }),
      http.patch(`${API}/categories/5`, () => HttpResponse.json({ error: 'Category is in use' }, { status: 409 })),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    let region = await screen.findByRole('region', { name: 'Suggested category changes' })
    const moveRow = within(region).getByText(/Move Home Improvement/).closest('article')!
    fireEvent.click(within(moveRow).getByRole('button', { name: 'Dismiss' }))
    expect(within(region).queryByText(/Move Home Improvement/)).toBeNull()
    expect(within(region).getByText(/Rename Dining/)).toBeVisible()

    region = screen.getByRole('region', { name: 'Suggested category changes' })
    const renameRow = within(region).getByText(/Rename Dining/).closest('article')!
    // Both rows had Apply; the still-visible row keeps its own Apply button.
    expect(within(renameRow).getByRole('button', { name: 'Apply' })).toBeEnabled()
    expect(calls).toBe(1)
  })

  it('shows an apply failure on that row without refreshing or breaking the other row', async () => {
    const move: CategorySuggestion = {
      action: 'move', category_id: 5, category_slug: 'home-improvement', category: 'Home Improvement',
      parent_id: 1, parent: 'Shopping', proposed_parent_id: 4, proposed_parent: 'Housing',
      before: 'Shopping › Home Improvement', after: 'Housing › Home Improvement',
      reason: 'Home repair stores are housing.', usage: { transactions: 7, splits: 0, rules: 0, budgets: 0, subcategories: 0 }, confidence: .92,
    }
    const rename: CategorySuggestion = {
      ...move, action: 'rename', category_id: 6, category: 'Dining', proposed_name: 'Restaurants',
      before: 'Dining', after: 'Restaurants', reason: 'Most visits are restaurants.',
    }
    let calls = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, () => {
        calls++
        return HttpResponse.json(preview([baseGroup], [move, rename]))
      }),
      http.patch(`${API}/categories/5`, () => HttpResponse.json({ error: 'Category is in use' }, { status: 409 })),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    const region = await screen.findByRole('region', { name: 'Suggested category changes' })
    const moveRow = within(region).getByText(/Move Home Improvement/).closest('article')!
    fireEvent.click(within(moveRow).getByRole('button', { name: 'Apply' }))
    expect(await within(moveRow).findByRole('alert')).toHaveTextContent('Category is in use')
    expect(calls).toBe(1)
    const renameRow = within(region).getByText(/Rename Dining/).closest('article')!
    expect(within(renameRow).getByRole('button', { name: 'Apply' })).toBeEnabled()
  })

  it('hides Apply for users who cannot manage categories', async () => {
    useAuthStore.setState({ user: { id: 1, is_admin: false }, hydrated: true })
    const suggestion: CategorySuggestion = {
      action: 'move', category_id: 5, category_slug: 'home-improvement', category: 'Home Improvement',
      parent_id: 1, parent: 'Shopping', proposed_parent_id: 4, proposed_parent: 'Housing',
      before: 'Shopping › Home Improvement', after: 'Housing › Home Improvement',
      reason: 'Home repair stores are housing.', usage: { transactions: 7, splits: 0, rules: 0, budgets: 0, subcategories: 0 }, confidence: .92,
    }
    server.use(http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json(preview([baseGroup], [suggestion]))))
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    const region = await screen.findByRole('region', { name: 'Suggested category changes' })
    expect(within(region).getByRole('button', { name: 'Dismiss' })).toBeVisible()
    expect(within(region).queryByRole('button', { name: 'Apply' })).toBeNull()
  })
})
