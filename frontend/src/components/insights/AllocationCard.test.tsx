import { describe, expect, it } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { AllocationCard } from './AllocationCard'
import type { InsightsData } from '../../hooks/useScopedInsights'
import type { AssetClassAllocation } from '../../types/dashboard'

function make(allocation: AssetClassAllocation[]): InsightsData {
  return {
    scope: 'personal',
    summaryReady: true,
    net_worth: '0',
    net_worth_complete: true,
    net_worth_currency: 'USD',
    history_from: null,
    flows_from: null,
    categories: new Map(),
    allocation,
    goals: [],
    accounts: [],
    unshared: [],
    recurring: [],
    bank_disconnected: false,
    recurring_failed: false,
  } as InsightsData
}

const card = (allocation: AssetClassAllocation[]) => render(<AllocationCard data={make(allocation)} onOpen={() => {}} />)

describe('AllocationCard (#1359 O/P)', () => {
  it('P: a single category with a zero or negative amount shows only its name and amount', () => {
    const { rerender } = card([{ kind: 'debt', value: '0', complete: true }])
    const section = screen.getByRole('region', { name: 'Asset allocation' })
    expect(section).toHaveTextContent('Debt · $0')
    expect(section).not.toHaveTextContent('0%')
    expect(section).not.toHaveTextContent('%')

    rerender(<AllocationCard data={make([{ kind: 'equity', value: '-250.5', complete: true }])} onOpen={() => {}} />)
    expect(section).toHaveTextContent('Stocks · −$250.50')
    expect(section).not.toHaveTextContent('0%')
    expect(section).not.toHaveTextContent('%')
  })

  it('P: a single positive category still shows 100%, and negative to positive restores it', () => {
    const { rerender } = card([{ kind: 'equity', value: '0', complete: true }])
    const section = screen.getByRole('region', { name: 'Asset allocation' })
    expect(section).not.toHaveTextContent('%')
    rerender(<AllocationCard data={make([{ kind: 'equity', value: '1200', complete: true }])} onOpen={() => {}} />)
    expect(section).toHaveTextContent('Stocks · $1,200.00 · 100%')
    rerender(<AllocationCard data={make([{ kind: 'equity', value: '-1200', complete: true }])} onOpen={() => {}} />)
    expect(section).toHaveTextContent('Stocks · −$1,200.00')
    expect(section).not.toHaveTextContent('%')
    rerender(<AllocationCard data={make([{ kind: 'equity', value: '1500', complete: true }])} onOpen={() => {}} />)
    expect(section).toHaveTextContent('Stocks · $1,500.00 · 100%')
  })

  it('P: a single positive debt still has no share', () => {
    card([{ kind: 'debt', value: '500', complete: true }])
    const section = screen.getByRole('region', { name: 'Asset allocation' })
    expect(section).toHaveTextContent('Debt · $500')
    expect(section).not.toHaveTextContent('%')
  })

  it('O: Debt has no share but keeps the amount aligned with shared rows', () => {
    card([
      { kind: 'equity', value: '1000', complete: true },
      { kind: 'debt', value: '250', complete: true },
      { kind: 'fiat', value: '500', complete: true },
    ])
    const section = screen.getByRole('region', { name: 'Asset allocation' })
    const rows = within(section).getAllByRole('listitem')
    expect(rows).toHaveLength(3)
    // Debt sorts last, like the other unshared rows.
    const stocks = within(rows[0]).getByRole('button')
    const cash = within(rows[1]).getByRole('button')
    const debt = within(rows[2]).getByRole('button')
    expect(stocks).toHaveTextContent('Stocks$1,000.0067%')
    expect(cash).toHaveTextContent('Cash$500.0033%')
    expect(debt).toHaveTextContent('Debt$250.00')
    expect(debt.textContent).not.toContain('%')
    // The trailing slot has the same width as the share slot on shared rows.
    const slots = [...debt.querySelectorAll('span.w-9')]
    const stockSlots = [...stocks.querySelectorAll('span.w-9')]
    const debtSlot = slots[slots.length - 1]
    const stockSlot = stockSlots[stockSlots.length - 1]
    expect(debtSlot).toHaveAttribute('aria-hidden', 'true')
    expect([...debtSlot!.classList].filter((c) => /^(?:md:)?w-/.test(c))).toEqual([...stockSlot!.classList].filter((c) => /^(?:md:)?w-/.test(c)))
    expect(debtSlot!.textContent).toBe('')
  })
})
