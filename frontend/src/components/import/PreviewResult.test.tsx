import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ImportResult } from '../../types/transaction'
import { PreviewResult } from './PreviewResult'
import { openDecisions, sortLines } from './decisions'

const row = (line: number, more: object) => ({ line, date: '2026-05-01', amount: '1', description: `Row ${line}`, confidence: 1, needs_review: false, ...more })
const result = (more: object) => ({
  committed: false, source: 'csv', mapping: {}, headers: [], total_rows: 1, new_count: 1, duplicate_count: 0, error_count: 0,
  review_count: 0, inserted_count: 0, rows: [row(2, { status: 'new' })], ...more,
}) as unknown as ImportResult

const show = (r: ImportResult, portfolio = true) => {
  render(<PreviewResult result={r} currency="USD" portfolio={portfolio} open={openDecisions(r, {})} />)
  return screen.getByRole('region', { name: 'Import result' })
}

describe('PreviewResult (#1203)', () => {
  it('says that nothing is left to decide and that balances stay', () => {
    const region = show(result({ duplicate_count: 4 }))
    expect(region).toHaveTextContent('1 new4 in your ledger alreadyToday’s balances stay the same.Nothing to decide.')
    expect(region).not.toHaveTextContent('skipped')
  })

  it('names each balance that moves', () => {
    const region = show(result({ moved: [{ symbol: '', before: '100', after: '250.5' }, { symbol: 'SIM', before: '3', after: '4.25' }] }))
    expect(region).toHaveTextContent('Today’s balances change:Cash $100.00 → $250.50SIM 3 → 4.25')
  })

  it('counts each open question once', () => {
    const asked = { status: 'review', error: 'Check the matching entry', candidates: [{ id: 1, source: 'plaid' }] }
    const r = result({
      error_count: 1,
      asset_types: [{ symbol: 'NEW' }, { symbol: 'OLD', kind: 'fund' }],
      changes: [{ asset_id: 5, blocked: 'This starting balance was confirmed before', effects: [] }],
      rows: [
        row(2, { ...asked, together: [2, 3] }), row(3, { ...asked, together: [2, 3] }),
        row(4, { status: 'error', needs_activity: true }),
        // Waits for the starting balance above, so it is no question of its own.
        row(5, { status: 'review', error: 'This starting balance was confirmed before' }),
      ],
    })
    expect(show(r)).toHaveTextContent('4 things to decide below.')
    expect(sortLines(r, {}).held.map((l) => l.line)).toEqual([5])
  })

  it('does not call a file settled when every line is skipped', () => {
    const region = show(result({ new_count: 0, error_count: 1, rows: [row(2, { status: 'error', error: 'no date', match: 9 })] }), false)
    expect(region).toHaveTextContent('0 new1 skipped')
    expect(region).not.toHaveTextContent('Nothing to decide')
  })

  it('warns when past bank reports stop matching', () => {
    const effects = [{ before_difference: '0', difference: '-5' }, { before_difference: '5', difference: '0' }]
    expect(show(result({ changes: [{ asset_id: 5, effects }] }))).toHaveTextContent('1 balance that the bank reported will no longer match.')
  })
})
