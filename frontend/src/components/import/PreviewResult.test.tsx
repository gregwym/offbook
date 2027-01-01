import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Account } from '../../types/account'
import type { ImportResult } from '../../types/transaction'
import { ImportDetails } from '../ImportDecisions'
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

// The expected dates omit the year only in 2026, so every test runs on Dec 31, 2026.
beforeEach(() => { vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 31, 12) }) })
afterEach(() => { vi.useRealTimers() })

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

  it('says that a file with nothing new leaves balances alone', () => {
    const region = show(result({ new_count: 0, duplicate_count: 9, rows: [row(2, { status: 'duplicate' })] }))
    expect(region).toHaveTextContent('0 new9 in your ledger alreadyToday’s balances stay the same.Nothing to decide.')
  })

  it('does not call balances unchanged when the statement opens a holding', () => {
    const position = (adjustment: string) => ({ line: 1, symbol: 'SIM', effect: { kind: 'opening_balance', adjustment } })
    const repeated = { new_count: 0, duplicate_count: 2, source: 'pdf', rows: [row(2, { status: 'duplicate' })] }
    expect(show(result({ ...repeated, positions: [position('4')] }))).not.toHaveTextContent('stay the same')
    cleanup()
    expect(show(result({ ...repeated, positions: [position('0')] }))).toHaveTextContent('Today’s balances stay the same.')
  })

  it('names rows that were hard to read next to an open question', () => {
    const region = show(result({ review_count: 2, asset_types: [{ symbol: 'NEW' }] }))
    expect(region).toHaveTextContent('1 thing to decide below. 2 rows were hard to read. Compare them with the original. The rest is ready.')
  })

  it('does not ask about a line that no answer can let in', () => {
    const r = result({ rows: [row(2, { status: 'new' }), row(3, { status: 'review', conflict: true, error: 'Conflicting transaction ID', candidates: [{ id: 1, source: 'plaid' }] })] })
    const region = show(r)
    expect(region).toHaveTextContent('1 new1 skipped')
    expect(region).toHaveTextContent('Nothing to decide.')
    render(<ImportDetails result={r} review={{}} busy={false} revise={() => {}} />)
    expect(screen.getByText('1 line cannot be imported')).toBeInTheDocument()
    expect(screen.getByText('Conflicting transaction ID')).toBeInTheDocument()
  })

  it('hides source-check hints only when the totals prove the rows', () => {
    const issue = (code: string, message: string) => ({ code, message, page: 1 })
    const proven = (issues: object[]) => result({ reconciled: true, totals_prove_rows: true, statement: { issues } })
    expect(show(proven([issue('source_mismatch', 'Line 1: amount was not found on a source line.')]))).toHaveTextContent('Nothing to decide.')
    cleanup()
    expect(show(proven([issue('source_date_mismatch', 'Line 1: the printed date is neither the transaction date nor the posting date.')]))).not.toHaveTextContent('Nothing to decide.')
    cleanup()
    expect(show(result({ reconciled: false, totals_prove_rows: false, statement: { issues: [issue('source_mismatch', 'Line 1: amount was not found.')] } }))).not.toHaveTextContent('Nothing to decide.')
  })

  it('warns when past bank reports stop matching', () => {
    const effect = (id: number, day: string, reported: string, before_difference: string, difference: string) => ({ id, day: `2026-05-${day}T1${id}:00:00Z`, reported, before_difference, difference })
    const change = { day: '2026-05-01', start: '2026-04-01', before: '7.50', after: '5' }
    const r = result({ changes: [
      { ...change, asset_id: 5, symbol: 'SIM', effects: [effect(1, '02', '9', '0', '-5'), effect(2, '03', '9', '0', '-5'), effect(3, '04', '9', '1', '1')] },
      { ...change, asset_id: 6, symbol: 'USD', effects: [effect(1, '02', '9.1', '-1', '-1.01'), effect(2, '02', '8', '-1', '-1.01')] },
      { ...change, asset_id: 7, symbol: 'OK', effects: [effect(1, '02', '9', '5', '0')] },
    ] })
    expect(show(r)).toHaveTextContent('The ledger will be further from what the bank reported for SIM and cash. See Past balances below.')
    render(<ImportDetails result={r} review={{}} busy={false} revise={() => {}} />)
    const past = screen.getByText('Past balances').parentElement
    // Reports in a row that change the same way share a line, in one format.
    expect(past).toHaveTextContent('Starting balance: 7.5 SIM on May 1 → 5 SIM on Apr 1May 2 to May 3 · bank reported 9 SIM · gap 0 SIM → −5 SIM1 past report is not affected.')
    expect(past).toHaveTextContent('Starting balance: $7.50 on May 1 → $5.00 on Apr 1May 2 · gap −$1.00 → −$1.01')
  })

  it('shows each line in one format, and says when the ledger has a part of it', () => {
    const r = result({ rows: [row(2, { status: 'new', early: true, symbol: 'SIM', amount: '45', cash: '-1369.759', listed: '54' })] })
    render(<ImportDetails result={r} account={{ currency: 'USD' } as Account} review={{}} busy={false} revise={() => {}} />)
    const line = screen.getByText('1 line fills in the past').parentElement
    expect(line).toHaveTextContent('Row 2 · 45 SIM · cash −$1,369.759 (line 2)The file has 54. Your ledger has 9 of them already, so this adds the rest.')
  })
})
