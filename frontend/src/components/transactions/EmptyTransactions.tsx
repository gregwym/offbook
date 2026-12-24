import { Link } from 'react-router-dom'
import type { TransactionFilters } from '../../hooks/useTransactionFilters'

const button = 'btn mt-3'

// EmptyTransactions says why a loaded list shows no rows, and what to do next.
export function EmptyTransactions({ filters, total, scope, hasAccounts, onShowPage }: {
  filters: TransactionFilters
  total: number
  scope?: 'account' | 'asset'
  hasAccounts: boolean
  onShowPage: () => void
}) {
  if (total > 0) {
    return (
      <>
        <div className="text-body">
          {total} more transaction{total === 1 ? ' matches' : 's match'} these filters.
        </div>
        <button type="button" onClick={onShowPage} className={button}>Show them</button>
      </>
    )
  }
  if (filters.active) {
    return (
      <>
        <div className="text-body">No transactions match these filters.</div>
        <button type="button" onClick={filters.clear} className={button}>Clear filters</button>
      </>
    )
  }
  if (scope) return <div className="text-body">No transactions for this {scope} yet.</div>
  return (
    <>
      <div className="text-body">No transactions yet.</div>
      <div className="mt-1 text-sm">Import a statement CSV, add one by hand, or connect a bank to get started.</div>
      <Link
        to="/accounts/add"
        className="btn btn-primary mt-3"
      >
        {hasAccounts ? 'Add or import more' : 'Add your first account'}
      </Link>
    </>
  )
}
