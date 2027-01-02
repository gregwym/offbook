import { Link } from 'react-router-dom'
import type { TransactionFilters } from '../../hooks/useTransactionFilters'

const button = 'btn mt-3'

// EmptyTransactions says why a loaded list shows no rows, and what to do next.
export function EmptyTransactions({ filters, total, scope, hasAccounts, household = false, onShowPage }: {
  filters: TransactionFilters
  total: number
  scope?: 'account' | 'asset'
  hasAccounts: boolean
  household?: boolean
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
  const timeEmpty = !scope && filters.choice.key !== 'all'
  if (filters.active) {
    return (
      <>
        <div className="text-body">No transactions match these filters.</div>
        {timeEmpty && <div className="mt-1 text-sm text-sub">No transactions in {filters.period.label}.</div>}
        <div className="mt-3 flex flex-wrap items-center gap-2">
          {timeEmpty && <button type="button" onClick={() => filters.setPeriod({ key: 'all' })} className="btn">Show all time</button>}
          <button type="button" onClick={filters.clear} className="btn">Clear filters</button>
        </div>
      </>
    )
  }
  if (timeEmpty) {
    return (
      <>
        <div className="text-body">No transactions in {filters.period.label}.</div>
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <button type="button" onClick={() => filters.setPeriod({ key: 'all' })} className="btn">Show all time</button>
        </div>
      </>
    )
  }
  if (scope) return <div className="text-body">No transactions for this {scope} yet.</div>
  if (household) {
    return <div className="text-body">{hasAccounts ? 'No transactions in your household yet.' : 'No shared accounts yet.'}</div>
  }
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
