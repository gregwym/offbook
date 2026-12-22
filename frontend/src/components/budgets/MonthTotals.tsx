import type { ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { Link } from 'react-router-dom'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { AmountDisplay } from '../AmountDisplay'
import type { Category } from '../../types/category'
import type { BudgetMonthSummary, BudgetPeriod } from '../../types/budget'
import { spendingHref } from '../../lib/spendingLink'

// MonthTotals is the summary strip above the cards (#589): what was
// budgeted, spent against it, left, and spent outside any budget, with that
// last figure broken down by category. Every figure comes from the server
// as an exact decimal; nothing is summed here.
export function MonthTotals({ summary, label, categoriesById, otherPeriod, drill, busy }: {
  summary: BudgetMonthSummary
  label: string
  categoriesById: Map<number, Category>
  // Categories whose only active budget is weekly or annual, so they read
  // as "not in a budget" for the month; the breakdown says why.
  otherPeriod: Map<number, BudgetPeriod>
  drill: boolean
  busy: boolean
}) {
  const over = Number(summary.remaining) < 0
  const carry = Number(summary.carryover) > 0
  return (
    <section
      aria-label={`${label} totals`}
      aria-busy={busy}
      className={['mt-4 rounded-lg border border-gray-200 bg-surface p-4 shadow-sm', busy ? 'opacity-60' : ''].join(' ')}
    >
      {summary.spending_complete === false && <PartialSpendingNote />}
      <dl className="grid grid-cols-2 gap-x-4 gap-y-3 md:grid-cols-4">
        <Stat label="Budgeted" testID="total-budgeted">
          <AmountDisplay amount={summary.budgeted} currency={summary.currency} />
          {carry && (
            <span className="block text-xs font-normal text-emerald-700">
              + <AmountDisplay amount={summary.carryover} currency={summary.currency} /> rolled over
            </span>
          )}
        </Stat>
        <Stat label="Spent in budgets" testID="total-spent">
          <AmountDisplay amount={summary.spent_in_budgets} currency={summary.currency} />
        </Stat>
        <Stat label={over ? 'Over budget' : 'Remaining'} testID="total-remaining" tone={over ? 'text-red-700' : undefined}>
          <AmountDisplay amount={summary.remaining.replace(/^-/, '')} currency={summary.currency} />
        </Stat>
        <Stat label="Not in a budget" testID="total-unbudgeted">
          <AmountDisplay amount={summary.not_in_budget} currency={summary.currency} />
        </Stat>
      </dl>
      <p className="mt-3 text-xs text-gray-500">
        All spending in {label}: <AmountDisplay amount={summary.total_spending} currency={summary.currency} />
        {drill && (
          <>
            {' · '}
            <Link
              to={spendingHref({ start: summary.period_start, end: summary.period_end })}
              className="font-medium text-indigo-600 hover:text-indigo-800"
            >
              See transactions
            </Link>
          </>
        )}
      </p>
      {summary.unbudgeted.length > 0 && (
        <details className="group mt-3 border-t border-gray-100 pt-3">
          <summary className="flex min-h-10 cursor-pointer list-none items-center gap-1 text-sm font-medium text-gray-900 [&::-webkit-details-marker]:hidden">
            <ChevronRight size={16} aria-hidden="true" className="text-gray-400 group-open:rotate-90" />
            Where the spending outside budgets went
          </summary>
          <ul className="mt-1 divide-y divide-gray-100">
            {summary.unbudgeted.map((u) => {
              const name = u.category_id == null ? 'Uncategorized' : categoriesById.get(u.category_id)?.name ?? `#${u.category_id}`
              const refund = Number(u.spent) < 0
              const period = u.category_id == null ? undefined : otherPeriod.get(u.category_id)
              return (
                <li key={u.category_id ?? 'none'} className="flex items-center justify-between gap-3 py-2 text-sm">
                  <span className="min-w-0 text-gray-700">
                    <span className="block truncate">{name}</span>
                    {period && <span className="block text-xs text-gray-500">Has a {period} budget</span>}
                  </span>
                  <span className="flex shrink-0 items-center gap-3">
                    <span className="text-gray-900">
                      <AmountDisplay amount={u.spent.replace(/^-/, '')} currency={summary.currency} />
                      {refund && <span className="ml-1 text-xs text-gray-500">net refund</span>}
                    </span>
                    {drill && (
                      <Link
                        to={spendingHref({ start: summary.period_start, end: summary.period_end, categoryID: u.category_id })}
                        aria-label={`See ${name} transactions`}
                        className="inline-flex min-h-10 items-center text-xs font-medium text-indigo-600 hover:text-indigo-800"
                      >
                        See →
                      </Link>
                    )}
                  </span>
                </li>
              )
            })}
          </ul>
        </details>
      )}
    </section>
  )
}

function Stat({ label, testID, tone, children }: { label: string; testID: string; tone?: string; children: ReactNode }) {
  return (
    <div data-testid={testID} className="min-w-0">
      <dt className="text-xs text-gray-500">{label}</dt>
      <dd className={['mt-0.5 text-base font-semibold tabular-nums', tone ?? 'text-gray-900'].join(' ')}>{children}</dd>
    </div>
  )
}
