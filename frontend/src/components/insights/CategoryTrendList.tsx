import { PartialSpendingNote } from '../PartialSpendingNote'
import { AmountDisplay } from '../AmountDisplay'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { num } from './number'

// Month-over-month category trend: this-month vs. trailing average, top 5
// by this-month spend (#367).
// title names the month when the band is stepped back (#607): this list
// always compares the current month with its trailing average.
// The average spans only months since the book's first activity (#692):
// with none, there is nothing to compare and the list says so instead of
// repeating the amounts above; a category with history but no earlier
// spend reads "new"; a footnote says how many months were averaged.
export function CategoryTrendList({
  items,
  currency,
  title = 'Trending vs. average',
  empty = 'Not enough history yet.',
}: {
  currency?: string
  items: InsightsData['category_trend']
  title?: string
  empty?: string
}) {
  const top = items.slice(0, 5)
  const averaged = top.reduce((acc, c) => Math.max(acc, c.trailing_months ?? 0), 0)
  // The month in progress is month-to-date (#695); every row shares it.
  const partial = top.find((c) => c.partial_month && c.elapsed_days && c.days_in_month)
  return (
    <div>
      <h3 className="text-xs font-medium uppercase tracking-wider text-gray-400">
        {title}
      </h3>
      {items.some((row) => row.complete === false) && <PartialSpendingNote />}
      {top.length === 0 ? (
        <div className="mt-2 py-4 text-center text-xs text-gray-400">{empty}</div>
      ) : averaged === 0 ? (
        <div className="mt-2 py-4 text-center text-xs text-gray-500">
          No earlier month to compare with yet — this is the first month with activity.
        </div>
      ) : (
        <>
          <ul className="mt-2 space-y-1.5 text-sm">
            {top.map((c) => {
              const thisMonth = num(c.this_month)
              const avg = num(c.trailing_average)
              // Month in progress (#695): compare month-to-date with the
              // average pro-rated to today, not with a full month.
              const base = c.partial_month && c.expected_by_now != null ? num(c.expected_by_now) : avg
              const priced = c.complete !== false
              const nothingYet = priced && c.partial_month === true && thisMonth === 0 && avg > 0
              const delta = priced && base > 0 && !nothingYet ? ((thisMonth - base) / base) * 100 : null
              const onPace = delta != null && Math.abs(delta) < 1
              const isNew = priced && avg === 0 && thisMonth > 0
              return (
                <li
                  key={`${c.category_id ?? 'null'}-${c.name}`}
                  className="flex items-center justify-between gap-2"
                >
                  <span className="truncate text-gray-700">{c.name}</span>
                  <span className="shrink-0 text-right text-gray-500">
                    <AmountDisplay amount={c.this_month} currency={currency} />
                    {delta != null && !onPace && (
                      <span className={delta > 0 ? 'ml-1 text-red-600' : 'ml-1 text-emerald-600'}>
                        {delta > 0 ? '▲' : '▼'} {Math.abs(delta).toFixed(0)}%
                      </span>
                    )}
                    {onPace && <span className="ml-1 text-gray-400">on pace</span>}
                    {nothingYet && (
                      <span className="ml-1 text-gray-400" title="No spending here yet this month">
                        nothing yet
                      </span>
                    )}
                    {isNew && (
                      <span className="ml-1 text-gray-400" title={`No spending here in the previous ${monthCount(averaged)}`}>
                        new
                      </span>
                    )}
                  </span>
                </li>
              )
            })}
          </ul>
          <p className="mt-2 text-xs text-gray-400">
            {partial
              ? <>So far vs. typical by this date: the average of the previous {monthCount(averaged)}, scaled to {partial.elapsed_days} of {partial.days_in_month} days.</>
              : <>Compared with the average of the previous {monthCount(averaged)}.</>}
          </p>
        </>
      )}
    </div>
  )
}

function monthCount(n: number): string {
  return n === 1 ? 'month' : `${n} months`
}
