import { transactionCount } from '../../lib/transactionRows'
import type { TransactionFilters } from '../../hooks/useTransactionFilters'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'

// SpendingBanner heads a list opened from a spending figure on Insights or
// Budgets.
export function SpendingBanner({ filters, total, spendTotal }: {
  filters: TransactionFilters
  total: number
  spendTotal: string | null
}) {
  const { from, to, spendingLabel, exitSpending } = filters
  return (
    <section
      aria-label="Spending drill-down"
      className="mt-4 flex flex-wrap items-start justify-between gap-x-3 gap-y-2 rounded-md border border-indigo-200 bg-indigo-50 px-3 py-2 text-sm text-indigo-900"
    >
      <div className="min-w-0">
        <div className="font-medium">
          Spending · <span className="break-words">{spendingLabel}</span>
        </div>
        <div className="text-indigo-800">
          {(from || to) && <><DateDisplay value={from || null} /> – <DateDisplay value={to || null} /> ·{' '}</>}
          {transactionCount(total)}
          {spendTotal !== null && (
            <>
              {' · '}
              <span data-testid="spend-total" className="font-medium"><AmountDisplay amount={spendTotal} /></span>
            </>
          )}
        </div>
        <div className="mt-0.5 text-xs text-indigo-700">
          Only what counts as spending: transfers and hidden rows are left out, refunds are subtracted, and a split
          row counts its part in this category.
        </div>
      </div>
      <button
        type="button"
        onClick={exitSpending}
        className="shrink-0 rounded-md border border-indigo-300 bg-surface px-2.5 py-1 text-xs font-medium text-indigo-700 hover:bg-indigo-100"
      >
        Show all transactions
      </button>
    </section>
  )
}
