import { describe, expect, it } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { ShareBar } from './ShareBar'
import { SliceRows } from './SliceRows'

describe('SliceRows (#1359 O)', () => {
  it('keeps other charts using the list unchanged: every row shows its share', () => {
    render(
      <ShareBar
        totalLabel="Total"
        total="400"
        slices={[
          { key: 'a', name: 'Stocks', amount: '200', color: '#111' },
          { key: 'b', name: 'Bonds', amount: '100', color: '#222' },
          { key: 'c', name: 'Cash', amount: '100', color: '#333' },
        ]}
      />,
    )
    const list = screen.getByRole('list')
    const rows = within(list).getAllByRole('listitem')
    expect(rows).toHaveLength(3)
    expect(within(rows[0]).getByRole('button')).toHaveTextContent('Stocks$200.0050%')
    expect(within(rows[1]).getByRole('button')).toHaveTextContent('Bonds$100.0025%')
    expect(within(rows[2]).getByRole('button')).toHaveTextContent('Cash$100.0025%')
    for (const row of rows) {
      expect(row.querySelector('[aria-hidden="true"].w-9')).toBeNull()
    }
  })

  it('keeps a fixed empty slot after an unshared row so its amount lines up with shared rows', () => {
    render(
      <ShareBar
        totalLabel="Total"
        total="150"
        slices={[
          { key: 'equity', name: 'Stocks', amount: '100', color: '#111' },
          { key: 'debt', name: 'Debt', amount: '50', color: '#222', unshared: true },
          { key: 'fiat', name: 'Cash', amount: '50', color: '#333' },
        ]}
      />,
    )
    const rows = screen.getAllByRole('listitem')
    expect(rows).toHaveLength(3)
    const stocks = within(rows[0]).getByRole('button')
    const debt = within(rows[1]).getByRole('button')
    const cash = within(rows[2]).getByRole('button')
    // Shared rows still show their share of the shared total.
    expect(stocks).toHaveTextContent('Stocks$100.0067%')
    expect(cash).toHaveTextContent('Cash$50.0033%')
    // Debt has no share text, but keeps a slot of the same width as shared rows.
    expect(debt).toHaveTextContent('Debt$50.00')
    expect(debt.textContent).not.toContain('%')
    const shareSlot = (button: HTMLElement) => button.querySelector('span.w-9:last-child')
    const stocksSlot = shareSlot(stocks)
    const debtSlot = shareSlot(debt)
    expect(stocksSlot).not.toBeNull()
    expect(debtSlot).not.toBeNull()
    expect(debtSlot).toHaveAttribute('aria-hidden', 'true')
    expect([...debtSlot!.classList].filter((c) => /^(?:md:)?w-/.test(c))).toEqual([...stocksSlot!.classList].filter((c) => /^(?:md:)?w-/.test(c)))
  })

  it('renders a row list with no linked rows and no unshared rows the same way', () => {
    const pick = { pinned: null, hover: () => {}, toggle: () => {} }
    render(
      <SliceRows
        parts={[
          { key: 'a', name: 'A', amount: '1', value: 1, color: '#111' },
          { key: 'b', name: 'B', amount: '3', value: 3, color: '#222' },
        ]}
        sum={4}
        pick={pick}
      />,
    )
    const rows = screen.getAllByRole('listitem')
    expect(within(rows[0]).getByRole('button')).toHaveTextContent('A$1.0025%')
    expect(within(rows[1]).getByRole('button')).toHaveTextContent('B$3.0075%')
  })
})
