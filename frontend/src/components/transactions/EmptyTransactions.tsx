import { Link } from 'react-router-dom'
import type { TransactionFilters } from '../../hooks/useTransactionFilters'

const button = 'mt-3 min-h-9 rounded-md border border-gray-300 px-3 py-1.5 text-sm text-gray-700 hover:bg-gray-50'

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
        <div className="text-gray-700">
          {total} more transaction{total === 1 ? ' matches' : 's match'} these filters.
        </div>
        <button type="button" onClick={onShowPage} className={button}>Show them</button>
      </>
    )
  }
  if (filters.active) {
    return (
      <>
        <div className="text-gray-700">No transactions match these filters.</div>
        <button type="button" onClick={filters.clear} className={button}>Clear filters</button>
      </>
    )
  }
  if (scope) return <div className="text-gray-700">No transactions for this {scope} yet.</div>
  return (
    <>
      <div className="text-gray-700">No transactions yet.</div>
      <div className="mt-1 text-sm">Import a statement CSV, add one by hand, or connect a bank to get started.</div>
      <Link
        to="/accounts/add"
        className="mt-3 inline-flex min-h-9 items-center rounded-md bg-indigo-600 px-3 py-2 text-sm font-medium text-white hover:bg-indigo-700"
      >
        {hasAccounts ? 'Add or import more' : 'Add your first account'}
      </Link>
    </>
  )
}
