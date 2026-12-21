import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { CategoryEditor } from './OrganizationPreview'
import type { PatternGroup, PatternOption } from '../types/categorizationRule'

const options: PatternOption[] = [
  { id: 1, name: 'Food & Dining', budget: 'No active budget', can_parent: true },
]

const group = (overrides: Partial<PatternGroup>): PatternGroup => ({
  key: 'cafe', merchant: 'Cafe', direction: 'debit', source: 'manual', account_id: 1,
  sample: '2026-05-01 · -5 USD', count: 1, unreviewed: 1, from: 'Uncategorized', from_id: 0,
  to: 'Coffee', create: true, review: true, changes_category: true, changes_tags: false,
  marks_reviewed: true, amount: '-5', symbol: 'USD', budget_from: 'No active budget',
  budget_to: 'No active budget', reason: 'First reason. Extra details repeat the same point.',
  ...overrides,
})

describe('OrganizationPreview new categories step', () => {
  it('shows only the first reason sentence and one line of names with counts', () => {
    const groups = [
      group({ key: 'one', merchant: 'Cafe One', count: 2, reason: 'First reason. Extra details repeat the same point.' }),
      group({ key: 'two', merchant: 'Cafe Two', count: 1, reason: 'Second different reason. More text.' }),
    ]
    render(<CategoryEditor proposal={{ key: 'new:coffee', groups, draft: { mode: 'create', name: 'Coffee', parent: 1 } }} options={options} onChange={() => {}} />)
    expect(screen.getByText('First reason')).toBeVisible()
    expect(screen.getByTitle('First reason. Extra details repeat the same point.')).toBeInTheDocument()
    expect(screen.queryByText(/Extra details repeat/)).toBeNull()
    expect(screen.queryByText(/Second different reason/)).toBeNull()
    expect(screen.getByText('Cafe One (2) · Cafe Two (1)')).toBeVisible()
    expect(screen.getByText('3 transactions')).toBeVisible()
  })
})
