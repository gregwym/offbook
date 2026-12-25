import type { InsightsData } from '../../hooks/useScopedInsights'
import { addDecimal } from '../../lib/decimal'
import { currentMonth, shiftMonth } from '../../lib/month'
import { spendingHref } from '../../lib/spendingLink'
import type { RecurringItem } from '../../types/dashboard'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { DateDisplay } from '../DateDisplay'
import { LoadFailed } from '../LoadFailed'
import { ModalShell } from '../ModalShell'
import { RowLink } from '../RowLink'

const CADENCE = { weekly: 'Weekly', monthly: 'Monthly', annual: 'Yearly' }

// Recurring charges the server found in past transactions (#368). Only active
// ones count toward the monthly total; one that stopped arriving is listed
// apart, without a cost (#653).
export function RecurringCard({ data, onOpen, retry }: { data: InsightsData; onOpen: () => void; retry: () => void }) {
  const items = data.recurring
  const active = items?.filter((r) => r.status !== 'lapsed')
  return (
    <section aria-label="Recurring charges" className="card card-pad">
      <CardHeader title="Recurring charges" detail={items && items.length > 0 ? { label: 'Recurring charge details', onOpen } : undefined} />
      {!items || !active ? (
        <p className="empty" role="status">Loading…</p>
      ) : data.recurring_failed ? (
        <LoadFailed what="recurring charges" retry={retry} />
      ) : items.length === 0 ? (
        <p className="empty">No recurring charges detected yet.</p>
      ) : active.length === 0 ? (
        <p className="empty">No recurring charges are active right now.</p>
      ) : (
        <>
          <Monthly active={active} />
          <ul className="mt-2 divide-y divide-line" aria-label="Active recurring charges">
            {active.slice(0, 4).map((r) => <Charge key={r.merchant} item={r} to={behind(r, data)} />)}
          </ul>
          {active.length > 4 && <p className="mt-2 text-xs text-sub">{active.length - 4} more</p>}
        </>
      )}
    </section>
  )
}

function Monthly({ active }: { active: RecurringItem[] }) {
  const total = active.reduce((sum, r) => addDecimal(sum, r.monthly_equivalent), '0')
  return (
    <p className="mt-1.5 text-[0.8125rem] text-sub" data-testid="recurring-total">
      <span className="text-xl font-semibold tracking-tight text-ink">≈ <AmountDisplay amount={total} /></span> /mo across {active.length} {active.length === 1 ? 'charge' : 'charges'}
    </p>
  )
}

// behind links the transactions of a charge. A year back holds at least one of
// every charge that still arrives. A household has no list to show.
const behind = (r: RecurringItem, data: InsightsData) =>
  data.scope === 'personal'
    ? spendingHref({ start: `${shiftMonth(currentMonth(), -12)}-01`, end: `${shiftMonth(currentMonth(), 1)}-01`, merchant: r.merchant })
    : undefined

function Charge({ item: r, to, last }: { item: RecurringItem; to?: string; last?: boolean }) {
  return (
    <li className="flex items-center gap-2 py-2.5 text-[0.8125rem]">
      <div className="min-w-0 flex-1">
        <div className="truncate font-medium text-ink">{r.merchant}</div>
        <div className="mt-0.5 text-xs text-sub">
          {CADENCE[r.cadence]}
          {last && <> · last <AmountDisplay amount={r.last_amount} /> on <DateDisplay value={r.last_date} /></>}
          {' '}· next ~<DateDisplay value={r.next_expected_date} />
        </div>
      </div>
      <div className="shrink-0 text-ink"><AmountDisplay amount={r.monthly_equivalent} className="font-medium" /><span className="text-xs text-sub">/mo</span></div>
      {to && <RowLink to={to} label={`${r.merchant} transactions`} />}
    </li>
  )
}

export function RecurringDetail({ data, onClose }: { data: InsightsData; onClose: () => void }) {
  const items = data.recurring ?? []
  const active = items.filter((r) => r.status !== 'lapsed')
  const stopped = items.filter((r) => r.status === 'lapsed')
  return (
    <ModalShell title="Recurring charges" onClose={onClose} dismissable>
      <div className="sheet-body">
        {active.length === 0 ? <p className="empty">No recurring charges are active right now.</p> : (
          <>
            <Monthly active={active} />
            <ul className="mt-2 divide-y divide-line" aria-label="All active recurring charges">
              {active.map((r) => <Charge key={r.merchant} item={r} to={behind(r, data)} last />)}
            </ul>
          </>
        )}
        {stopped.length > 0 && (
          <>
            <h3 className="mt-6 text-sm font-semibold">No longer charging</h3>
            <ul className="mt-1 divide-y divide-line text-[0.8125rem]" aria-label="Recurring charges that stopped">
              {stopped.map((r) => (
                <li key={r.merchant} className="flex items-center gap-2 py-1.5">
                  <span className="min-w-0 flex-1 truncate">{r.merchant}</span>
                  <span className="text-right text-sub">{CADENCE[r.cadence]} <AmountDisplay amount={r.last_amount} />, last on <DateDisplay value={r.last_date} /></span>
                  {data.scope === 'personal' && <RowLink to={behind(r, data)!} label={`${r.merchant} transactions`} />}
                </li>
              ))}
            </ul>
          </>
        )}
      </div>
    </ModalShell>
  )
}
