import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { NotOnStatement } from './NotOnStatement'

describe('NotOnStatement unproven deposit statement', () => {
  it('says why nothing is selected even without a repeated entry', () => {
    render(
      <NotOnStatement
        currency="USD"
        onChange={vi.fn()}
        review={{
          verified: false,
          entries: [{
            id: 11, date: '2026-02-15T00:00:00Z', amount: '-50', description: 'Coffee', leave_out: false,
          }],
        }}
      />,
    )
    expect(screen.getByText(/does not prove that every line was read/)).toBeVisible()
    expect(screen.getByRole('checkbox')).not.toBeChecked()
  })
})
