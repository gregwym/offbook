import { addDecimal } from '../../lib/decimal'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import type { InsightsData } from '../../hooks/useScopedInsights'

// Deterministic recurring-charge detection (#368). A read-only lens over real transactions, nothing invented. Active charges
// carry the monthly total; ones that stopped arriving (#653) are listed
// apart, without a cost, so a cancelled subscription neither inflates the
// total nor vanishes without a trace.
export function RecurringList({ items, loading }: { items: InsightsData['recurring']; loading: boolean }) {
  const active = items.filter((r) => r.status !== 'lapsed')
  const lapsed = items.filter((r) => r.status === 'lapsed')
  const total = active.reduce((sum, r) => addDecimal(sum, r.monthly_equivalent), '0')
  return (
    <div className="mt-5 border-t border-gray-100 pt-4">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 className="text-xs font-medium uppercase tracking-wider text-gray-400">
          Recurring charges
        </h3>
        {active.length > 0 && (
          <p className="text-xs text-gray-500" data-testid="recurring-total">
            ≈ <AmountDisplay amount={total} className="font-medium text-gray-700" />/mo across{' '}
            {active.length} {active.length === 1 ? 'charge' : 'charges'}
          </p>
        )}
      </div>
      {loading ? (
        <div className="mt-2 py-4 text-center text-xs text-gray-400" role="status">
          Loading…
        </div>
      ) : items.length === 0 ? (
        <div className="mt-2 py-4 text-center text-xs text-gray-400">
          No recurring charges detected yet.
        </div>
      ) : (
        <>
          {active.length === 0 ? (
            <div className="mt-2 py-3 text-center text-xs text-gray-400">
              No recurring charges are active right now.
            </div>
          ) : (
            <ul className="mt-2 divide-y divide-gray-50 text-sm" aria-label="Active recurring charges">
              {active.map((r) => (
                <li key={r.merchant} className="flex items-start justify-between gap-3 py-2">
                  <div className="min-w-0">
                    <div className="truncate font-medium text-gray-700">{r.merchant}</div>
                    <div className="text-xs text-gray-500">
                      {cadenceLabel(r.cadence)} ·{' '}
                      <span className="whitespace-nowrap">
                        last <AmountDisplay amount={r.last_amount} /> on <DateDisplay value={r.last_date} />
                      </span>{' '}
                      · <span className="whitespace-nowrap">next ~<DateDisplay value={r.next_expected_date} /></span>
                    </div>
                  </div>
                  <div className="shrink-0 text-right text-gray-700">
                    <AmountDisplay amount={r.monthly_equivalent} />
                    <span className="text-xs text-gray-400">/mo</span>
                  </div>
                </li>
              ))}
            </ul>
          )}
          {lapsed.length > 0 && (
            <div className="mt-3">
              <h4 className="text-xs font-medium text-gray-500">No longer charging</h4>
              <ul className="mt-1 text-xs text-gray-500" aria-label="Recurring charges that stopped">
                {lapsed.map((r) => (
                  <li key={r.merchant} className="flex flex-wrap justify-between gap-x-3 py-1">
                    <span className="truncate text-gray-600">{r.merchant}</span>
                    <span>
                      {cadenceLabel(r.cadence)} <AmountDisplay amount={r.last_amount} />, last on{' '}
                      <DateDisplay value={r.last_date} />
                    </span>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </>
      )}
    </div>
  )
}

function cadenceLabel(cadence: InsightsData['recurring'][number]['cadence']): string {
  return cadence === 'weekly' ? 'Weekly' : cadence === 'annual' ? 'Yearly' : 'Monthly'
}
