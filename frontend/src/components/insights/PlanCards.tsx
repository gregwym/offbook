import { useState } from 'react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { goalPercent } from '../../lib/money'
import { currentMonth, shortMonth } from '../../lib/month'
import { dayBefore, spendingHref } from '../../lib/spendingLink'
import { AmountDisplay } from '../AmountDisplay'
import { CardFoot, CardHeader } from '../CardHeader'
import { CategoryIcon } from '../CategoryIcon'
import { DateDisplay } from '../DateDisplay'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { RowLink } from '../RowLink'
import { PeriodFailed } from './PeriodFailed'
import { type PeriodView, whileLoading } from './view'

const LIMIT = 5

// useFirst starts a long list at its first five and opens the rest in place.
function useFirst<T>(items: T[]) {
  const [all, setAll] = useState(false)
  const more = items.length > LIMIT && (
    <button type="button" aria-expanded={all} onClick={() => setAll(!all)} className="btn btn-sm btn-ghost">
      {all ? 'Show fewer' : `Show ${items.length - LIMIT} more`}
    </button>
  )
  return { shown: all ? items : items.slice(0, LIMIT), more }
}

// BudgetsCard shows the budgets of the month the period ends in.
export function BudgetsCard({ data, view }: { data: InsightsData; view: PeriodView }) {
  const budgets = view.report?.budgets ?? []
  const over = budgets.filter((b) => b.pct > 1).length
  const { shown, more } = useFirst(budgets)
  const ends = dayBefore(view.period.to).slice(0, 7)
  const month = shortMonth(ends)
  const all = data.scope === 'household' ? '/h/budgets' : '/budgets'
  return (
    <section aria-label="Budgets" aria-busy={view.loading} className={`card card-pad flex min-w-0 flex-col ${whileLoading(view)}`}>
      <CardHeader title="Budgets" pick={<span className="text-xs text-sub">{month}</span>} detail={{ label: 'All budgets', to: ends < currentMonth() ? `${all}?month=${ends}` : all }} />
      {!view.report || view.report.budgets === undefined ? (
        <p className="empty min-h-30" role="status">Loading…</p>
      ) : view.report.budgets === null ? (
        <PeriodFailed view={view} what="budgets" />
      ) : budgets.length === 0 ? (
        <p className="empty">{view.period.past ? `No budgets in ${month}.` : 'No active budgets — create one to start tracking spend.'}</p>
      ) : (
        <ul className="@container mt-3 space-y-3.5">
          {shown.map((b) => {
            const name = data.categories.get(b.category_id)?.name ?? '—'
            const carried = Number(b.carryover) > 0
            return (
              <li key={b.budget_id} className="flex items-center gap-2.5 text-[0.8125rem]">
                <span className="@max-[18rem]:hidden"><CategoryIcon category={data.categories.get(b.category_id)} /></span>
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-baseline justify-between gap-x-3">
                    <span className="min-w-0 truncate font-medium text-ink">
                      {name}
                      {b.period !== 'monthly' && <span className="ml-1.5 text-xs font-normal text-sub">{b.period}</span>}
                    </span>
                    {/* Spent of available, limit plus rollover, as on the Budgets page (#613). */}
                    <span className="text-sub">
                      <AmountDisplay amount={b.spent} currency={b.currency} className={`font-semibold ${b.pct > 1 ? 'text-loss' : 'text-ink'}`} /> / <AmountDisplay amount={b.available} currency={b.currency} />
                    </span>
                  </div>
                  <div className="meter mt-1.5"><span className={barColor(b.pct)} style={{ width: `${Math.min(Math.max(b.pct, 0), 1) * 100}%` }} /></div>
                  {b.spending_complete === false && <PartialSpendingNote />}
                  {carried && <p className="mt-1 text-xs text-sub">includes <AmountDisplay amount={b.carryover} currency={b.currency} /> rolled over</p>}
                </div>
                {data.scope === 'personal' && (
                  <RowLink
                    to={spendingHref({ start: b.period_start, end: b.period_end, categoryID: b.category_id, subcategoryIDs: b.category_ids.filter((id) => id !== b.category_id), currency: b.currency })}
                    label={`${name} budget transactions`}
                  />
                )}
              </li>
            )
          })}
        </ul>
      )}
      {budgets.length > 0 && (
        <CardFoot>
          {over > 0 ? <span className="badge badge-loss">{over} over budget</span> : <span className="badge badge-gain">On track</span>}
          {more || <span>{budgets.length} {budgets.length === 1 ? 'budget' : 'budgets'}</span>}
        </CardFoot>
      )}
    </section>
  )
}

// A budget bar turns orange close to its limit and red past it.
function barColor(pct: number): string {
  return pct > 1 ? 'bg-danger' : pct > 0.8 ? 'bg-series-3' : 'bg-chart'
}

export function GoalsCard({ data }: { data: InsightsData }) {
  const { shown, more } = useFirst(data.goals)
  return (
    <section aria-label="Goals" className="card card-pad min-w-0">
      <CardHeader title="Goals" detail={{ label: 'All goals', to: data.scope === 'household' ? '/h/goals' : '/savings-goals' }} />
      {data.goals.length === 0 ? (
        <p className="empty">No goals yet — set a target to start tracking progress.</p>
      ) : (
        <ul className="mt-3 space-y-4">
          {shown.map((g) => {
            const saved = Math.min(Math.max(g.progress_pct, 0), 1)
            return (
              <li key={g.id} className="text-[0.8125rem]">
                <div className="flex items-baseline justify-between gap-3">
                  <span className="min-w-0 truncate font-medium text-ink">{g.name}</span>
                  <span className="text-xs font-semibold text-gain">{goalPercent(saved)}%</span>
                </div>
                <div className="meter mt-1.5"><span className="bg-income" style={{ width: `${saved * 100}%` }} /></div>
                <div className="mt-1.5 flex flex-wrap justify-between gap-x-3 text-xs text-sub">
                  <span><AmountDisplay amount={g.current_amount} /> of <AmountDisplay amount={g.target_amount} /></span>
                  {g.target_date && <span>by <DateDisplay value={g.target_date} /></span>}
                </div>
              </li>
            )
          })}
        </ul>
      )}
      {more && <div className="mt-3">{more}</div>}
    </section>
  )
}
