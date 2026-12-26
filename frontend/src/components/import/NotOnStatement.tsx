import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { addDecimal } from '../../lib/decimal'
import type { StatementReview, UnlistedEntry } from '../../types/transaction'

// repeats: a statement lists the same purchase and no later one can still
// list this entry.
const repeats = (e: UnlistedEntry) => !!e.like && !e.open

// NotOnStatement lists what the ledger has and a card statement does not. The
// choice is made for the whole group; a single entry can still go its own way.
export function NotOnStatement({ review, currency, onChange }: {
  review: StatementReview
  currency?: string
  onChange: (leaveOut: number[]) => void
}) {
  const { entries, verified } = review
  const chosen = entries.filter((e) => e.leave_out).map((e) => e.id)
  const group = entries.filter(repeats)
  const inGroup = group.filter((e) => e.leave_out).length
  const set = (ids: number[], out: boolean) => onChange(out ? [...new Set([...chosen, ...ids])] : chosen.filter((id) => !ids.includes(id)))
  return (
    <section aria-label="Not on this statement" className="space-y-2 rounded-lg border border-line p-3 text-body">
      <h3 className="font-medium text-ink">Not on this statement ({entries.length})</h3>
      <p>Your ledger has {entries.length === 1 ? 'an entry' : 'entries'} the statement does not list. Leave one out and it no longer counts in your balance and spending. The bank’s record stays, and undoing this import brings the entry back.</p>
      {!verified && group.length > 0 && <p className="text-xs text-warn">The file does not prove that every line was read, so nothing is selected.</p>}
      {group.length > 0 && (
        <label className="flex items-start gap-2 font-medium text-ink">
          <input
            type="checkbox"
            className="mt-0.5 shrink-0"
            checked={inGroup === group.length}
            ref={(el) => { if (el) el.indeterminate = inGroup > 0 && inGroup < group.length }}
            onChange={(e) => set(group.map((g) => g.id), e.target.checked)}
          />
          <span>Leave out {group.length === 1 ? 'the repeated entry' : `all ${group.length} repeated entries`} · <AmountDisplay amount={group.map((e) => e.amount).reduce(addDecimal, '0')} currency={currency} inflow /></span>
        </label>
      )}
      <ul className="max-h-72 divide-y divide-line overflow-auto border-t border-line">
        {entries.map((e) => (
          <li key={e.id}>
            <label className="flex items-start gap-2 py-2">
              <input type="checkbox" className="mt-0.5 shrink-0" checked={e.leave_out} onChange={(ev) => set([e.id], ev.target.checked)} />
              <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                <span className="text-ink">{e.description || 'No description'}</span> · <span className="whitespace-nowrap"><DateDisplay value={e.date} /></span>
                <span className="block text-xs text-sub">
                  {e.like ? <>Same amount as {e.like.description} on <DateDisplay value={e.like.date} />, which is on a statement.</> : 'No similar line on the statement.'}
                  {e.open && ' It can still be on another statement.'}
                </span>
              </span>
              <span className="whitespace-nowrap"><AmountDisplay amount={e.amount} currency={currency} inflow /></span>
            </label>
          </li>
        ))}
      </ul>
    </section>
  )
}
