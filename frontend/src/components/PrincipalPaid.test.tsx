import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { PrincipalPaid } from './PrincipalPaid'

describe('PrincipalPaid', () => {
  it('hides when there is no principal paid and shows the amount when present', () => {
    const { container, rerender } = render(<PrincipalPaid amount={undefined} currency="USD" />)
    expect(container.textContent).toBe('')
    rerender(<PrincipalPaid amount="750" complete currency="USD" />)
    expect(screen.getByText(/Principal paid/)).toBeTruthy()
    expect(container.textContent).toContain('$750.00')
  })

  it('opens its rows when clickable and marks a partial total', () => {
    const onOpen = vi.fn()
    const { container } = render(<PrincipalPaid amount="500" complete={false} currency="USD" onOpen={onOpen} />)
    fireEvent.click(screen.getByRole('button'))
    expect(onOpen).toHaveBeenCalled()
    expect(container.textContent).toContain('Principal paid *')
  })
})
