import { Link } from 'react-router-dom'
import { type Account, accountTypeLabel } from '../../types/account'
import { PartialBadge } from '../PartialBadge'
import { LedgerBalance } from '../AccountBalance'
import { canUpdateBalance } from '../../lib/accountActions'

// AccountHeader sits over a list filtered to one account (#657): the
// account's balance as Accounts shows it, and the way into its
// reconciliation and (manual cash accounts) a fresh balance.
export function AccountHeader({ account, onUpdateBalance, onShowAll }: {
  account: Account
  onUpdateBalance: () => void
  onShowAll: () => void
}) {
  return (
    <section
      aria-label={`Account ${account.name}`}
      className="mt-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-2 rounded-lg border border-gray-200 bg-surface px-4 py-3"
    >
      <div className="min-w-0">
        <h2 className="break-words text-base font-semibold text-gray-900">{account.name}</h2>
        <div className="text-xs text-gray-500">{accountTypeLabel(account.account_type)}</div>
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <div className="text-right">
          <div className="text-xs font-medium uppercase tracking-wider text-gray-500">Balance</div>
          <div aria-label="Account balance" className="text-lg font-semibold text-gray-900">
            <LedgerBalance account={account} />
            {!account.balance_complete && <PartialBadge />}
          </div>
        </div>
        <nav aria-label={`${account.name} actions`} className="flex flex-wrap items-center gap-x-3 text-sm">
          <Link
            to={`/accounts/${account.id}/reconciliation`}
            className="inline-flex min-h-10 items-center font-medium text-indigo-600 hover:text-indigo-800"
          >
            Reconciliation
          </Link>
          {canUpdateBalance(account) && (
            <button
              type="button"
              onClick={onUpdateBalance}
              className="inline-flex min-h-10 items-center font-medium text-indigo-600 hover:text-indigo-800"
            >
              Update balance
            </button>
          )}
          <button
            type="button"
            onClick={onShowAll}
            className="inline-flex min-h-10 items-center text-gray-600 hover:text-gray-900"
          >
            All accounts
          </button>
        </nav>
      </div>
    </section>
  )
}
