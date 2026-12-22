import { Link } from 'react-router-dom'
import { PiggyBank, Target } from 'lucide-react'
import { spendingHref } from '../../lib/spendingLink'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { AmountDisplay } from '../AmountDisplay'
import type { InsightsData } from '../../hooks/useScopedInsights'

// ───── Band 4: budgets + goals at a glance ─────
export function BudgetsGoalsBand({ data }: { data: InsightsData }) {
  const budgetsHref = data.scope === 'household' ? '/h/budgets' : '/budgets'
  const goalsHref = data.scope === 'household' ? '/h/goals' : '/savings-goals'
  return (
    <section className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <div className="rounded-lg border border-gray-200 bg-surface p-5">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Target size={16} className="text-gray-500" />
            <h2 className="text-sm font-medium uppercase tracking-wider text-gray-500">
              Budgets · this period
            </h2>
          </div>
          <Link to={budgetsHref} className="text-xs text-indigo-600 hover:text-indigo-800">
            full page →
          </Link>
        </div>
        {data.budgets.length === 0 ? (
          <div className="mt-3 py-6 text-center text-sm text-gray-400">
            No active budgets — create one to start tracking spend.
          </div>
        ) : (
          <ul className="mt-3 space-y-2 text-sm">
            {data.budgets.map((b) => {
              const pct = Math.min(Math.max(b.pct, 0), 1.2) * 100
              const over = b.pct > 1
              const warn = b.pct > 0.8 && !over
              const barColor = over ? 'bg-red-500' : warn ? 'bg-amber-500' : 'bg-indigo-400'
              // Same figures as the Budgets card (#613): spent of available
              // (limit + rollover), the measure pct and the bar use.
              const carried = Number(b.carryover) > 0
              return (
                <li key={b.budget_id}>
                  <div className="flex items-start justify-between gap-3">
                    <span className="min-w-0">
                      {data.scope === 'personal' ? (
                        <Link
                          to={spendingHref({ start: b.period_start, end: b.period_end, categoryID: b.category_id, subcategoryIDs: b.category_ids.filter((id) => id !== b.category_id) })}
                          title={`See the transactions behind the ${b.category_name} budget`}
                          className="text-indigo-700 hover:text-indigo-900 hover:underline"
                        >
                          {b.category_name}
                        </Link>
                      ) : (
                        <span className="text-gray-700">{b.category_name}</span>
                      )}
                      {b.period !== 'monthly' && (
                        <span className="ml-1.5 text-xs text-gray-500">{b.period}</span>
                      )}
                    </span>
                    <span className={['shrink-0 text-right', over ? 'text-red-700' : 'text-gray-700'].join(' ')}>
                      <AmountDisplay amount={b.spent} currency={b.currency} /> / <AmountDisplay amount={b.available} currency={b.currency} />
                    </span>
                  </div>
                  {b.spending_complete === false && <PartialSpendingNote />}
                  {carried && (
                    <div className="mt-0.5 text-right text-xs text-emerald-700">
                      includes <AmountDisplay amount={b.carryover} currency={b.currency} /> rolled over
                    </div>
                  )}
                  <div className="mt-1 h-2 rounded bg-gray-100">
                    <div className={`${barColor} h-full rounded`} style={{ width: `${pct}%` }} />
                  </div>
                </li>
              )
            })}
          </ul>
        )}
      </div>

      <div className="rounded-lg border border-gray-200 bg-surface p-5">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <PiggyBank size={16} className="text-gray-500" />
            <h2 className="text-sm font-medium uppercase tracking-wider text-gray-500">
              Savings goals
            </h2>
          </div>
          <Link to={goalsHref} className="text-xs text-indigo-600 hover:text-indigo-800">
            full page →
          </Link>
        </div>
        {data.goals.length === 0 ? (
          <div className="mt-3 py-6 text-center text-sm text-gray-400">
            No goals yet — set a target to start tracking progress.
          </div>
        ) : (
          <ul className="mt-3 space-y-2 text-sm">
            {data.goals.map((g) => {
              const pct = Math.min(Math.max(g.progress_pct, 0), 1) * 100
              return (
                <li key={g.id}>
                  <div className="flex items-center justify-between">
                    <span className="text-gray-700">{g.name}</span>
                    <span className="text-gray-500">
                      <AmountDisplay amount={g.current_amount} /> / <AmountDisplay amount={g.target_amount} />
                    </span>
                  </div>
                  <div className="mt-1 h-2 rounded bg-gray-100">
                    <div className="h-full rounded bg-emerald-500" style={{ width: `${pct}%` }} />
                  </div>
                  {g.target_date && (
                    <div className="mt-0.5 text-[11px] text-gray-400">target {g.target_date}</div>
                  )}
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </section>
  )
}
