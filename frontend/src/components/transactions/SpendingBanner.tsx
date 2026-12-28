import { transactionCount } from '../../lib/transactionRows'
import type { TransactionFilters } from '../../hooks/useTransactionFilters'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { PartialSpendingNote } from '../PartialSpendingNote'

// SpendingBanner heads a list opened from a spending figure on Insights or
// Budgets. The figure keeps the source's currency and completeness (#1187).
export function SpendingBanner({ filters, total, spendTotal, spendCurrency, spendComplete }: {
  filters: TransactionFilters
  total: number
  spendTotal: string | null
  spendCurrency: string | null
  spendComplete: boolean
}) {
  const { from, to, spendingLabel, exitSpending } = filters
  return (
    <section aria-label="Spending drill-down" className="mb-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-3 rounded-xl bg-tint px-4 py-3.5 md:px-5">
      <div className="min-w-0">
        <div className="text-xs text-body">
          Spending · <span className="wrap-anywhere">{spendingLabel}</span>
          {(from || to) && <> · <DateDisplay value={from || null} /> – <DateDisplay value={to || null} /></>}
        </div>
        {spendTotal !== null && (
          <div data-testid="spend-total" className="mt-0.5 text-2xl font-semibold leading-tight tracking-[-0.035em] text-ink"><AmountDisplay amount={spendTotal} currency={spendCurrency ?? undefined} /></div>
        )}
        {spendTotal !== null && !spendComplete && <PartialSpendingNote />}
        <p className="mt-1 text-xs text-sub">
          {transactionCount(total)}. Transfers and hidden rows are left out, refunds are subtracted, and a split row counts its part in this category.
        </p>
      </div>
      <button type="button" onClick={exitSpending} className="btn btn-sm shrink-0">Show all transactions</button>
    </section>
  )
}
