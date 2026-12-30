import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { addDecimal } from '../../lib/decimal'
import { yearGroups } from './loanFormat'
import type { LoanProjection } from '../../types/loan'

export function LoanScheduleSection({ projection, currency, onFillTerms }: {
  projection: LoanProjection
  currency: string
  onFillTerms: () => void
}) {
  const groups = yearGroups(projection.schedule)
  const missing = projection.missing ?? []
  if (missing.length > 0) {
    return (
      <div className="note note-warn flex flex-wrap items-center gap-2">
        <span>Payoff date cannot be worked out yet: missing {missing.join(', ')}.</span>
        <button type="button" className="btn btn-sm" onClick={onFillTerms}>Fill in terms</button>
      </div>
    )
  }
  if (projection.paid_off) return <p className="text-sm text-sub">Paid off — no payments left.</p>
  if (groups.length === 0) return <p className="text-sm text-sub">No payment schedule yet. Add the loan terms to see each month.</p>
  return (
    <div>
      <p className="text-xs text-sub">Grouped by year. Open a year to see each month.</p>
      <div className="mt-2 space-y-1.5">
        {groups.map(([year, rows]) => {
          const interest = rows.reduce((sum, r) => addDecimal(sum, r.interest), '0')
          const principal = rows.reduce((sum, r) => addDecimal(addDecimal(sum, r.principal), r.extra ?? '0'), '0')
          return (
            <details key={year} className="rounded-lg border border-line px-3 py-2">
              <summary className="flex min-h-9 cursor-pointer flex-wrap items-center justify-between gap-2 text-sm">
                <span className="font-medium">{year}</span>
                <span className="text-xs text-sub">Interest <AmountDisplay amount={interest} currency={currency} /> · Principal <AmountDisplay amount={principal} currency={currency} /></span>
              </summary>
              <div className="mt-2 overflow-x-auto">
                <table className="w-full min-w-[32rem] text-left text-xs">
                  <thead className="table-head">
                    <tr>
                      <th className="px-2 py-1 font-medium">Date</th>
                      <th className="px-2 py-1 text-right font-medium">Payment</th>
                      <th className="px-2 py-1 text-right font-medium">Interest</th>
                      <th className="px-2 py-1 text-right font-medium">Principal</th>
                      <th className="px-2 py-1 text-right font-medium">Extra</th>
                      <th className="px-2 py-1 text-right font-medium">Balance</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {rows.map((r) => (
                      <tr key={r.date}>
                        <td className="whitespace-nowrap px-2 py-1"><DateDisplay value={r.date} hideYearWhenCurrent={false} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={r.payment} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={r.interest} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={r.principal} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={r.extra} currency={currency} /></td>
                        <td className="px-2 py-1 text-right"><AmountDisplay amount={r.balance} currency={currency} /></td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </details>
          )
        })}
      </div>
    </div>
  )
}
