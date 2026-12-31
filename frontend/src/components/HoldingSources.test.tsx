import { fireEvent, render, screen, within } from '@testing-library/react'
import { beforeEach, expect, it } from 'vitest'
import type { Account, AccountPosition, HoldingSource } from '../types/account'
import { account1 } from '../test/fixtures'
import { renderPage, resetStores } from '../test/testUtils'
import { AccountHoldings } from './AccountHoldings'
import { ReportedHoldings } from './HoldingSources'

beforeEach(resetStores)

const portfolio: Account = { ...account1, account_type: 'investment', name: 'Equity plan', balance: '400', balance_complete: false }

function source(overrides: Partial<HoldingSource> = {}): HoldingSource {
  return {
    id: 81, symbol: 'VEST', as_of: '2026-05-02T12:00:00Z', automatic_id: 22, chosen_asset_id: null, target_id: 22,
    quantity: '100', ledger: '100', parts: [{ quantity: '100' }],
    vested_quantity: '40', unvested_quantity: '60', unknown_vesting_quantity: '0',
    vesting_state: 'complete', ...overrides,
  }
}

function seeSource(text: string, overrides: Partial<HoldingSource> = {}) {
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [source({ symbol: text, ...overrides })] }} refreshAccount={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: `Reported ${text}` }))
  return within(screen.getByRole('dialog', { name: text }))
}

it('shows vested and unvested units in an existing reported holding', () => {
  const dialog = seeSource('VEST')
  expect(screen.getByRole('dialog', { name: 'VEST' }).textContent).toContain('100')
  expect(dialog.getByText(/Vested 40/)).toBeVisible()
  expect(dialog.getByText(/Vested 40/)).toHaveTextContent('Vested 40 · Unvested 60')
  expect(dialog.queryByText(/immediately|cash out|sell now/i)).toBeNull()
})

it('keeps an all-unvested source visible with zero counted and explicit unvested units', () => {
  const dialog = seeSource('ALL0', { vested_quantity: '0', unvested_quantity: '100' })
  expect(dialog.getByText(/Vested 0 · Unvested 100/)).toBeVisible()
  expect(dialog.queryByText(/Partial|Vesting unknown/)).toBeNull()
})

it('distinguishes partial or missing vesting from explicit zero and shows last confirmed evidence', () => {
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [source({
    vesting_state: 'partial', vested_quantity: '40', unvested_quantity: undefined, unknown_vesting_quantity: '60',
    vesting_reason: 'Vesting details missing from this report',
    last_vested_quantity: '40', last_vesting_as_of: '2026-05-01T12:00:00Z',
  })] }} refreshAccount={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: 'Reported VEST' }))
  const dialog = within(screen.getByRole('dialog', { name: 'VEST' }))
  expect(dialog.getByText('Partial')).toBeVisible()
  expect(dialog.getByText(/Vested 40 · Vesting unknown 60/)).toBeVisible()
  expect(dialog.getByText('Vesting details missing from this report')).toBeVisible()
  expect(dialog.getByText(/Last confirmed vesting: 40/)).toBeVisible()
})

it('shows a statement split once for two reported sources of the same asset', () => {
  const missing = { vesting_state: 'unknown', vested_quantity: undefined, unvested_quantity: undefined, vesting_reason: 'Vesting details missing from this report' }
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [
    source({ id: 81, symbol: 'VESTA', quantity: '20', unknown_vesting_quantity: '20', parts: [{ quantity: '20', vesting_state: 'unknown', vesting_reason: 'Vesting details missing from this report' }], ...missing }),
    source({ id: 82, symbol: 'VESTB', quantity: '30', unknown_vesting_quantity: '30', parts: [{ quantity: '30', vesting_state: 'unknown', vesting_reason: 'Vesting details missing from this report' }], target_vesting: { vested_quantity: '35', unvested_quantity: '15', unknown_vesting_quantity: '0', vesting_state: 'complete' }, ...missing }),
  ] }} refreshAccount={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: 'Reported VESTA + VESTB' }))
  const dialog = within(screen.getByRole('dialog', { name: 'VESTA + VESTB' }))
  expect(dialog.getAllByText(/Vested 35 · Unvested 15/)).toHaveLength(1)
  expect(dialog.queryByText(/Vesting unknown/)).toBeNull()
  expect(dialog.queryByText(/Vesting details missing/)).toBeNull()
})

it('shows missing vesting as unknown rather than zero or fully unvested', () => {
  const dialog = seeSource('UNK', {
    vesting_state: 'unknown', vested_quantity: undefined, unvested_quantity: undefined,
    unknown_vesting_quantity: '100', vesting_reason: 'Vesting details missing from this report',
  })
  expect(dialog.getByText('Vesting unknown')).toBeVisible()
  expect(dialog.getByText(/Vesting unknown 100/)).toBeVisible()
  expect(dialog.queryByText(/Vested 0/)).toBeNull()
})

it('renders explicit zero and missing state per part', () => {
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [source({
    symbol: 'PARTS2', parts: [
      { quantity: '40', vested_quantity: '0', vesting_state: 'complete' },
      { quantity: '60', vesting_state: 'unknown', vesting_reason: 'Vesting details missing from this report' },
    ],
  })] }} refreshAccount={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: 'Reported PARTS2' }))
  const dialog = within(screen.getByRole('dialog', { name: 'PARTS2' }))
  expect(dialog.getByText(/40 · vested 0/)).toBeVisible()
  expect(dialog.getByText(/60 · vesting unknown · Vesting details missing/)).toBeVisible()
})

function position(overrides: Partial<AccountPosition> = {}): AccountPosition {
  return {
    asset_id: 22, symbol: 'VEST', kind: 'equity', quantity: '100', value: '400', price: '10',
    vested_quantity: '40', unvested_quantity: '60', unknown_vesting_quantity: '0', vesting_state: 'complete',
    ...overrides,
  }
}

it('keeps owned stocks and RSUs in separate sections of the account holdings', () => {
  renderPage(<AccountHoldings account={{
    ...portfolio,
    positions: [
      position(),
      position({ asset_id: 23, symbol: 'ALL0', quantity: '100', value: '0', vested_quantity: '0', unvested_quantity: '100' }),
      position({
        asset_id: 24, symbol: 'UNKNOWN', value: '0', vesting_state: 'unknown', vested_quantity: undefined,
        unvested_quantity: undefined, unknown_vesting_quantity: '100', vesting_reason: 'Vesting details missing from this report',
      }),
      position({ asset_id: 25, symbol: 'PLAIN', quantity: '7', value: '70', vested_quantity: undefined, unvested_quantity: undefined, unknown_vesting_quantity: undefined, vesting_state: undefined }),
      position({ asset_id: 26, symbol: 'DONE', quantity: '9', value: '90', vested_quantity: '9', unvested_quantity: '0' }),
    ],
  }} refreshAccount={() => {}} />)

  // The quantity of a stock times its price is its value.
  const stocks = within(screen.getByRole('rowgroup', { name: 'Stocks' }))
  expect(stocks.getAllByRole('row').slice(1).map((row) => row.textContent)).toEqual([
    expect.stringMatching(/VEST40 units40\$10\.00\$400\.00/),
    expect.stringMatching(/PLAIN7 units7\$10\.00\$70\.00/),
    expect.stringMatching(/DONE9 units9\$10\.00\$90\.00/),
  ])
  const rsus = within(screen.getByRole('rowgroup', { name: 'RSUs' }))
  expect(rsus.getByText('RSUs').closest('[role=row]')).toHaveTextContent('RSUs · Not in your balance')
  expect(rsus.getAllByRole('row').slice(1).map((row) => row.textContent)).toEqual([
    expect.stringMatching(/VEST60 units60\$10\.00\$600\.00Unvested/),
    expect.stringMatching(/ALL0100 units100\$10\.00\$1,000\.00Unvested/),
    expect.stringMatching(/UNKNOWN100 unitsVesting details missing from this report100\$10\.00Vesting unknown/),
  ])
})

it('has no RSU section in an ordinary brokerage account', () => {
  renderPage(<AccountHoldings account={{ ...portfolio, positions: [
    position({ vested_quantity: undefined, unvested_quantity: undefined, unknown_vesting_quantity: undefined, vesting_state: undefined }),
  ] }} refreshAccount={() => {}} />)
  expect(screen.getByRole('rowgroup', { name: 'Stocks' })).toHaveTextContent('100 units')
  expect(screen.queryByRole('rowgroup', { name: 'RSUs' })).toBeNull()
})

it('does not flag unvested units as a difference when the ledger matches the vested ones', () => {
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [source({ ledger: '40', target_difference: '0' })] }} refreshAccount={() => {}} />)
  expect(screen.queryByText(/Difference to review/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Reported VEST' }))
  const dialog = within(screen.getByRole('dialog', { name: 'VEST' }))
  expect(dialog.queryByText('Difference')).toBeNull()
  expect(dialog.getByText('Plaid').closest('div')).toHaveTextContent('100')
  expect(dialog.getByText('Ledger').closest('div')).toHaveTextContent('40')
  expect(dialog.getByText(/Vested 40 · Unvested 60/)).toBeVisible()
})

it('shows the backend owned difference in the row and dialog', () => {
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [source({ ledger: '35', target_difference: '5' })] }} refreshAccount={() => {}} />)
  expect(screen.getByText('Difference to review: 5')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Reported VEST' }))
  const dialog = within(screen.getByRole('dialog', { name: 'VEST' }))
  expect(dialog.getByText('Difference').closest('div')).toHaveTextContent('5')
  expect(dialog.getByText('Plaid').closest('div')).toHaveTextContent('100')
  expect(dialog.getByText('Ledger').closest('div')).toHaveTextContent('35')
  expect(dialog.getByText(/Vested 40 · Unvested 60/)).toBeVisible()
})

it('hides the difference when vesting is unknown', () => {
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [source({
    ledger: '40', vested_quantity: undefined, unvested_quantity: undefined, unknown_vesting_quantity: '100',
    vesting_state: 'unknown', vesting_reason: 'Vesting details missing from this report',
  })] }} refreshAccount={() => {}} />)
  expect(screen.queryByText(/Difference to review/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Reported VEST' }))
  const dialog = within(screen.getByRole('dialog', { name: 'VEST' }))
  expect(dialog.queryByText('Difference')).toBeNull()
  expect(dialog.getByText('Plaid').closest('div')).toHaveTextContent('100')
  expect(dialog.getByText('Ledger').closest('div')).toHaveTextContent('40')
})

it('keeps the difference for a holding without vesting info', () => {
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [source({
    quantity: '4', ledger: '6', target_difference: '-2',
    vested_quantity: undefined, unvested_quantity: undefined, unknown_vesting_quantity: undefined, vesting_state: undefined,
  })] }} refreshAccount={() => {}} />)
  expect(screen.getByText('Difference to review: -2')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Reported VEST' }))
  const dialog = within(screen.getByRole('dialog', { name: 'VEST' }))
  expect(dialog.getByText('Difference').closest('div')).toHaveTextContent('-2')
})

it('adds two sources into one asset difference shown once', () => {
  render(<ReportedHoldings account={{ ...portfolio, holding_sources: [
    source({ id: 81, symbol: 'VESTA', quantity: '60', ledger: '35', target_difference: '5' }),
    source({ id: 82, symbol: 'VESTB', quantity: '40', ledger: '35' }),
  ] }} refreshAccount={() => {}} />)
  expect(screen.getAllByRole('button', { name: /^Reported / })).toHaveLength(1)
  expect(screen.getAllByText('Difference to review: 5')).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Reported VESTA + VESTB' }))
  const dialog = within(screen.getByRole('dialog', { name: 'VESTA + VESTB' }))
  expect(dialog.getAllByText('Difference')).toHaveLength(1)
  expect(dialog.getByText('Difference').closest('div')).toHaveTextContent('5')
})

it('uses the same owned difference on one holding page', () => {
  render(<ReportedHoldings assetId={22} account={{ ...portfolio, holding_sources: [
    source({ id: 81, symbol: 'VEST', ledger: '35', target_difference: '5' }),
    source({ id: 82, symbol: 'OTHER', automatic_id: 23, target_id: 23, quantity: '10', ledger: '10', target_difference: '0' }),
  ] }} refreshAccount={() => {}} />)
  expect(screen.queryByRole('button', { name: 'Reported OTHER' })).toBeNull()
  expect(screen.getByText('Difference to review: 5')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Reported VEST' }))
  expect(within(screen.getByRole('dialog', { name: 'VEST' })).getByText('Difference').closest('div')).toHaveTextContent('5')
})

it('restores the owned difference when a source is matched to another asset and back', () => {
  const original = source({ ledger: '35', target_difference: '5' })
  const account = { ...portfolio, holding_sources: [original] }
  const { rerender } = render(<ReportedHoldings account={account} refreshAccount={() => {}} />)
  expect(screen.getByText('Difference to review: 5')).toBeVisible()
  rerender(<ReportedHoldings account={{ ...portfolio, holding_sources: [source({ chosen_asset_id: 23, target_id: 23, ledger: '35', target_difference: '0' })] }} refreshAccount={() => {}} />)
  expect(screen.queryByText(/Difference to review/)).toBeNull()
  rerender(<ReportedHoldings account={account} refreshAccount={() => {}} />)
  expect(screen.getByText('Difference to review: 5')).toBeVisible()
})
