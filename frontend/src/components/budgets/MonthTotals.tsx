import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { CategoryIcon } from '../CategoryIcon'
import { Summary } from '../Disclosure'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { RowLink } from '../RowLink'
import { Stat, Stats } from '../Stats'
import type { BudgetRow } from '../../hooks/useScopedBudgets'
import type { Category } from '../../types/category'
import type { BudgetMonthSummary, BudgetPeriod } from '../../types/budget'
import { spendingHref } from '../../lib/spendingLink'

// MonthTotals is the summary above the budgets (#589): what was
// budgeted, spent against it, left, and spent outside any budget, with that
// last figure broken down by category. Every figure comes from the server
// as an exact decimal; nothing is summed here.
export function MonthTotals({ summary, label, categoriesById, budgets, otherPeriod, drill, busy }: {
  summary: BudgetMonthSummary
  label: string
  categoriesById: Map<number, Category>
  // The month's budgets, which divide the bar.
  budgets: BudgetRow[]
  // Categories whose only active budget is weekly or annual, so they read
  // as "not in a budget" for the month; the breakdown says why.
  otherPeriod: Map<number, BudgetPeriod>
  drill: boolean
  busy: boolean
}) {
  const over = summary.remaining.startsWith('-')
  const used = Number(summary.available) > 0 ? Number(summary.spent_in_budgets) / Number(summary.available) : null
  const amount = (value: string) => <AmountDisplay amount={value} currency={summary.currency} />
  return (
    <section aria-label={`${label} totals`} aria-busy={busy} className={`card overflow-clip ${busy ? 'opacity-60' : ''}`}>
      <div className="card-pad">
        <CardHeader
          title={label}
          beside={used !== null && <span className={`badge ${over ? 'badge-loss' : ''}`}>{Math.round(used * 100)}% used</span>}
          detail={drill ? { label: `${label} spending transactions`, to: spendingHref({ start: summary.period_start, end: summary.period_end, currency: summary.currency }) } : undefined}
        />
        {summary.spending_complete === false && <PartialSpendingNote />}
        <div className="mt-3">
          <Stats label={`${label} figures`}>
            <Stat label="Budgeted">
              {amount(summary.budgeted)}
              {Number(summary.carryover) > 0 && (
                <span className="block text-xs font-normal tracking-normal text-gain">+ {amount(summary.carryover)} rolled over</span>
              )}
            </Stat>
            <Stat label="Spent in budgets">{amount(summary.spent_in_budgets)}</Stat>
            <Stat label={over ? 'Over budget' : 'Remaining'}><span className={over ? 'text-loss' : ''}>{amount(summary.remaining.replace(/^-/, ''))}</span></Stat>
            <Stat label="Not in a budget">{amount(summary.not_in_budget)}</Stat>
          </Stats>
        </div>
        {used !== null && (
          <div aria-hidden="true" className="mt-4 h-2.5 rounded-[3px] bg-muted">
            <div className="flex h-full gap-0.5" style={{ width: `${Math.min(Math.max(used, 0), 1) * 100}%` }}>
              {budgets.filter((b) => Number(b.spend?.spent) > 0).map((b) => (
                <span
                  key={b.id}
                  className="min-w-1 rounded-[3px]"
                  style={{ flexGrow: Number(b.spend?.spent), flexBasis: 0, background: categoriesById.get(b.category_id)?.color || 'var(--color-soft)' }}
                />
              ))}
            </div>
          </div>
        )}
        <p className="mt-2.5 text-xs text-sub">All spending in {label}: {amount(summary.total_spending)}</p>
      </div>
      {summary.unbudgeted.length > 0 && (
        <details className="group border-t border-line">
          <Summary>Where the spending outside budgets went</Summary>
          <ul>
            {summary.unbudgeted.map((u) => {
              const category = u.category_id == null ? undefined : categoriesById.get(u.category_id)
              const name = u.category_id == null ? 'Uncategorized' : category?.name ?? `#${u.category_id}`
              const period = u.category_id == null ? undefined : otherPeriod.get(u.category_id)
              return (
                <li key={u.category_id ?? 'none'} className="flex min-h-14 items-center gap-3 border-t border-line px-3.5 py-2 md:px-5">
                  <CategoryIcon category={category} />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium text-ink">{name}</span>
                    {period && <span className="block text-xs text-sub">Has a {period} budget</span>}
                  </span>
                  <span className="text-right font-medium text-ink">
                    {amount(u.spent.replace(/^-/, ''))}
                    {u.spent.startsWith('-') && <span className="block text-xs font-normal text-sub">net refund</span>}
                  </span>
                  {drill && <RowLink to={spendingHref({ start: summary.period_start, end: summary.period_end, categoryID: u.category_id, currency: summary.currency })} label={`See ${name} transactions`} />}
                </li>
              )
            })}
          </ul>
        </details>
      )}
    </section>
  )
}
