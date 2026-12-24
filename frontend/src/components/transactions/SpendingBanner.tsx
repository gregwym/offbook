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
      className="note note-info mt-4 flex flex-wrap items-start justify-between gap-x-3 gap-y-2"
    >
      <div className="min-w-0">
        <div className="font-medium">
          Spending · <span className="break-words">{spendingLabel}</span>
        </div>
        <div className="text-accent">
          {(from || to) && <><DateDisplay value={from || null} /> – <DateDisplay value={to || null} /> ·{' '}</>}
          {transactionCount(total)}
          {spendTotal !== null && (
            <>
              {' · '}
              <span data-testid="spend-total" className="font-medium"><AmountDisplay amount={spendTotal} /></span>
            </>
          )}
        </div>
        <div className="mt-0.5 text-xs text-accent">
          Only what counts as spending: transfers and hidden rows are left out, refunds are subtracted, and a split
          row counts its part in this category.
        </div>
      </div>
      <button
        type="button"
        onClick={exitSpending}
        className="btn btn-sm btn-tint shrink-0"
      >
        Show all transactions
      </button>
    </section>
  )
}
