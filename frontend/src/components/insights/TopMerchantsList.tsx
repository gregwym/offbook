import { Link } from 'react-router-dom'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { AmountDisplay } from '../AmountDisplay'
import type { InsightsData } from '../../hooks/useScopedInsights'

// Top spending merchants, period-scoped (#367).
export function TopMerchantsList({
  rows,
  currency,
  hrefFor,
  title = 'Top merchants',
  empty = 'No merchant spend yet.',
}: {
  currency?: string
  rows: InsightsData['top_merchants']
  hrefFor?: (merchant: string) => string
  title?: string
  empty?: string
}) {
  const top = rows.slice(0, 5)
  return (
    <div>
      <h3 className="text-xs font-medium uppercase tracking-wider text-gray-400">
        {title}
      </h3>
      {rows.some((row) => row.complete === false) && <PartialSpendingNote />}
      {top.length === 0 ? (
        <div className="mt-2 py-4 text-center text-xs text-gray-400">
          {empty}
        </div>
      ) : (
        <ul className="mt-2 space-y-1.5 text-sm">
          {top.map((m) => (
            <li key={m.merchant} className="flex items-center justify-between gap-2">
              <span className="truncate text-gray-700">
                {hrefFor ? (
                  <Link
                    to={hrefFor(m.merchant)}
                    title={`See the transactions behind ${m.merchant}`}
                    className="text-indigo-700 hover:text-indigo-900 hover:underline"
                  >
                    {m.merchant}
                  </Link>
                ) : (
                  m.merchant
                )}{' '}
                <span className="text-xs text-gray-400">×{m.count}</span>
              </span>
              <span className="shrink-0 text-right text-gray-500">
                <AmountDisplay amount={m.amount} currency={currency} />
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
