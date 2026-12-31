import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ImportResult } from '../../types/transaction'
import { PreviewSummary } from './PreviewSummary'

afterEach(cleanup)

const loanResult = (more: Partial<ImportResult>): ImportResult => ({
  committed: false, source: 'pdf', mapping: {}, headers: [], total_rows: 1, new_count: 1,
  duplicate_count: 0, error_count: 0, review_count: 0, inserted_count: 0, rows: [],
  statement: { account_type: 'loan', page_count: 1, processed_pages: 1, issues: [] },
  loan: {
    terms: { principal_and_interest: '2500.00', escrow: '600.00' },
    payments: [{ date: '2030-07-01', total: '3100.00', principal: '510.08', interest: '1989.92', escrow: '600.00' }],
  },
  ...more,
} as unknown as ImportResult)

const show = (result: ImportResult) => render(
  <PreviewSummary
    result={result}
    currency="USD"
    categories={[]}
    rowCategories={{}}
    disabled={false}
    onCardCategoryChange={vi.fn()}
  />,
)

describe('PreviewSummary loan reconciliation (#1258)', () => {
  it('says the principal matches the printed period principal without comparing it to whole payment totals', () => {
    const { container } = show(loanResult({
      reconciled: true, totals_prove_rows: true, row_sum: '760.08', doc_totals: ['3350.00'],
    }))
    expect(container).toHaveTextContent('Principal total matches the statement’s principal paid this period.')
    expect(container).not.toHaveTextContent('Row total')
    expect(container).not.toHaveTextContent('didn’t match the statement total')
    expect(container).not.toHaveTextContent('3350.00')
  })

  it('does not show the generic row-total mismatch when a payment check failed', () => {
    const { container } = show(loanResult({
      reconciled: false, totals_prove_rows: false, row_sum: '760.08', doc_totals: ['3350.00'],
      statement: {
        account_type: 'loan', page_count: 1, processed_pages: 1,
        issues: [{ code: 'loan_payment_mismatch', message: 'Payment on 2030-07-01: the parts add up to 3100.00 but the printed total is 3112.00: a difference of 12.00. The printed figures are kept.' }],
      },
    }))
    expect(container).not.toHaveTextContent('Row total')
    expect(container).not.toHaveTextContent('didn’t match the statement total')
  })

  it('uses the same no-proof wording as the list when no principal total can prove the rows', () => {
    const { container } = show(loanResult({ reconciled: true, totals_prove_rows: false }))
    expect(container).toHaveTextContent('The statement doesn’t print a total that proves every row.')
    expect(container).not.toHaveTextContent('Row total')
  })
})
