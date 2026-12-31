import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { LoanPreview } from './LoanPreview'

describe('LoanPreview', () => {
  it('shows printed terms, changes and payment breakdowns including PMI joined into escrow', () => {
    const { container } = render(
      <LoanPreview
        currency="USD"
        loan={{
          effective_on: '2032-09-01',
          terms: { rate: '6', principal_and_interest: '2500', escrow: '500', matures_on: '2057-08-01' },
          previous: { rate: '5.5', principal_and_interest: '2500', escrow: '450' },
          changed: ['rate', 'escrow'],
          payments: [{ date: '2032-08-15', total: '3000', principal: '1000', interest: '1500', escrow: '500' }],
        }}
      />,
    )
    expect(screen.getByText(/Loan terms read/)).toBeTruthy()
    expect(container.textContent).toContain('6%')
    expect(container.textContent).toContain('$2,500.00')
    expect(container.textContent).toContain('5.5%')
    expect(container.textContent).toContain('Interest rate:')
    expect(container.textContent).toContain('$3,000.00')
    expect(container.textContent).toContain('$500.00')
  })

  it('hides the changed block when there are no previous terms or no real change', () => {
    const loan = {
      effective_on: '2032-01-01',
      terms: { rate: '6', principal_and_interest: '2500', escrow: '500', escrow_balance: '1400' },
      payments: [],
    }
    const { rerender } = render(<LoanPreview currency="USD" loan={loan} />)
    expect(screen.queryByText('Changed from the previous terms')).toBeNull()
    rerender(<LoanPreview currency="USD" loan={{ ...loan, previous: { rate: '6', escrow: '500' }, changed: [] }} />)
    expect(screen.queryByText('Changed from the previous terms')).toBeNull()
  })
})
