import { Link } from 'react-router-dom'
import { type Account, accountTypeLabel } from '../../types/account'
import { PartialBadge } from '../PartialBadge'
import { LedgerBalance } from '../AccountBalance'
import { canUpdateBalance, isFixedAsset } from '../../lib/accountActions'

// AccountHeader sits over a list filtered to one account (#657): the
// account's balance as Accounts shows it, and the way into its
// reconciliation and (manual cash accounts) a fresh balance.
export function AccountHeader({ account, onUpdateBalance, onShowAll, readOnly = false }: {
  account: Account
  onUpdateBalance: () => void
  onShowAll: () => void
  // The household view opens no owner-only reconciliation or balance edit.
  readOnly?: boolean
}) {
  return (
    <section
      aria-label={`Account ${account.name}`}
      className="card mb-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-2 card-pad"
    >
      <div className="min-w-0">
        <h2 className="break-words text-base font-semibold text-ink">{account.name}</h2>
        <div className="text-xs text-sub">{accountTypeLabel(account.account_type)}</div>
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <div className="text-right">
          <div className="eyebrow">Balance</div>
          <div aria-label="Account balance" className="text-lg font-semibold text-ink">
            <LedgerBalance account={account} />
            {!account.balance_complete && <PartialBadge />}
          </div>
        </div>
        <nav aria-label={`${account.name} actions`} className="flex flex-wrap items-center gap-x-3 text-sm">
          {!readOnly && (
            <Link
              to={`/accounts/${account.id}/reconciliation`}
              className="link inline-flex min-h-10 items-center"
            >
              Reconciliation
            </Link>
          )}
          {!readOnly && canUpdateBalance(account) && (
            <button
              type="button"
              onClick={onUpdateBalance}
              className="link inline-flex min-h-10 items-center"
            >
              {isFixedAsset(account) ? 'Update value' : 'Update balance'}
            </button>
          )}
          <button
            type="button"
            onClick={onShowAll}
            className="btn btn-sm"
          >
            All accounts
          </button>
        </nav>
      </div>
    </section>
  )
}
