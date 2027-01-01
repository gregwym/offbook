import { useRef, useState } from 'react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { addDecimal } from '../../lib/decimal'
import { currentMonth, rangeLabel, shiftMonth } from '../../lib/month'
import { spendingHref } from '../../lib/spendingLink'
import { todayISO } from '../../lib/today'
import type { RecurringItem } from '../../types/dashboard'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { DateDisplay } from '../DateDisplay'
import { DetailLine } from '../DetailLine'
import { LoadFailed } from '../LoadFailed'
import { RowLink } from '../RowLink'
import { DetailSheet } from './DetailSheet'
import { DrillDrawer, type Drill } from './DrillDrawer'
import { merchantDetailQuery } from './view'
import { upcoming, upcomingCharges, upcomingTotal } from './notable'

const CADENCE = { weekly: 'Weekly', monthly: 'Monthly', annual: 'Yearly' }

// Recurring charges the server found in past transactions (#368). Only active
// ones count toward the monthly total; one that stopped arriving is listed
// apart, without a cost (#653).
export function RecurringCard({ data, onOpen, reload }: { data: InsightsData; onOpen: () => void; reload: () => void }) {
  const items = data.recurring
  const active = items?.filter((r) => r.status !== 'lapsed')
  return (
    <section aria-label="Recurring charges" className="card card-pad min-w-0">
      <CardHeader title="Recurring charges" detail={items && items.length > 0 ? { label: 'Recurring charge details', onOpen } : undefined} />
      {!items || !active ? (
        <p className="empty" role="status">Loading…</p>
      ) : data.recurring_failed ? (
        <LoadFailed what="recurring charges" retry={reload} />
      ) : items.length === 0 ? (
        <p className="empty">No recurring charges detected yet.</p>
      ) : active.length === 0 ? (
        <p className="empty">No recurring charges are active right now.</p>
      ) : (
        <>
          <Monthly active={active} currency={data.net_worth_currency} />
          <ul className="mt-2 divide-y divide-line" aria-label="Active recurring charges">
            {active.slice(0, 4).map((r) => <Charge key={r.merchant + r.currency} item={r} data={data} reload={reload} />)}
          </ul>
          {active.length > 4 && <p className="mt-2 text-xs text-sub">{active.length - 4} more</p>}
        </>
      )}
    </section>
  )
}

// Monthly adds up what has an exchange rate and says what it leaves out.
function Monthly({ active, currency }: { active: RecurringItem[]; currency?: string }) {
  const known = active.filter((r) => r.reported_monthly != null)
  const total = known.length > 0 ? known.reduce((sum, r) => addDecimal(sum, r.reported_monthly!), '0') : null
  return (
    <>
      <p className="mt-1.5 text-[0.8125rem] text-sub" data-testid="recurring-total">
        <span className="text-xl font-semibold tracking-tight text-ink">≈ <AmountDisplay amount={total} currency={currency} /></span> /mo across {active.length} {active.length === 1 ? 'charge' : 'charges'}
      </p>
      {known.length < active.length && <p className="mt-1 text-xs text-warn">Partial total. Charges without an exchange rate are excluded.</p>}
    </>
  )
}

// BehindCharge opens the transactions of a charge. A year back holds at least
// one of every charge that still arrives. An edit can end the charge and remove
// this row, so the page is read again once the transactions are closed.
function BehindCharge({ item: { merchant }, data, reload }: { item: RecurringItem; data: InsightsData; reload: () => void }) {
  const edited = useRef(false)
  const [drill, setDrill] = useState<Drill | null>(null)
  const days = { from: `${shiftMonth(currentMonth(), -12)}-01`, to: `${shiftMonth(currentMonth(), 1)}-01` }
  const label = `${merchant} transactions`
  if (data.scope === 'personal') {
    return <RowLink to={spendingHref({ start: days.from, end: days.to, merchant, currency: data.net_worth_currency })} label={label} />
  }
  return (
    <>
      <RowLink onOpen={() => setDrill({ name: merchant, amount: null, query: merchantDetailQuery(days, merchant) })} label={label} />
      {drill && <DrillDrawer data={data} drill={drill} onChanged={() => { edited.current = true }} onClose={() => {
        setDrill(null)
        if (edited.current) reload()
        edited.current = false
      }} />}
    </>
  )
}

// `expected` shows the next charge itself, not what it comes to each month.
function Charge({ item: r, data, reload, last, expected }: { item: RecurringItem; data: InsightsData; reload: () => void; last?: boolean; expected?: boolean }) {
  return (
    <li className="flex items-center gap-2 py-2.5 text-[0.8125rem]">
      <div className="min-w-0 flex-1">
        <div className="truncate font-medium text-ink">{r.merchant}</div>
        <div className="mt-0.5 text-xs text-sub">
          {CADENCE[r.cadence]}
          {last && <> · last <AmountDisplay amount={r.last_amount} currency={r.currency} /> on <DateDisplay value={r.last_date} /></>}
          {' '}· next ~<DateDisplay value={r.next_expected_date} />
        </div>
      </div>
      <div className="shrink-0 text-ink">{expected ? <AmountDisplay amount={r.last_amount} currency={r.currency} className="font-medium" /> : <><AmountDisplay amount={r.monthly_equivalent} currency={r.currency} className="font-medium" /><span className="text-xs text-sub">/mo</span></>}</div>
      <BehindCharge item={r} data={data} reload={reload} />
    </li>
  )
}

export function RecurringDetail({ data, reload, onClose }: { data: InsightsData; reload: () => void; onClose: () => void }) {
  const items = data.recurring ?? []
  const active = items.filter((r) => r.status !== 'lapsed')
  const stopped = items.filter((r) => r.status === 'lapsed')
  return (
    <DetailSheet title="Recurring charges" onClose={onClose}>
      <div className="sheet-body">
        {active.length === 0 ? <p className="empty">No recurring charges are active right now.</p> : (
          <>
            <Monthly active={active} currency={data.net_worth_currency} />
            <ul className="mt-2 divide-y divide-line" aria-label="All active recurring charges">
              {active.map((r) => <Charge key={r.merchant + r.currency} item={r} data={data} reload={reload} last />)}
            </ul>
          </>
        )}
        {stopped.length > 0 && (
          <>
            <h3 className="mt-6 text-sm font-semibold">No longer charging</h3>
            <ul className="mt-1 divide-y divide-line text-[0.8125rem]" aria-label="Recurring charges that stopped">
              {stopped.map((r) => (
                <li key={r.merchant + r.currency} className="flex items-center gap-2 py-1.5">
                  <span className="min-w-0 flex-1 truncate">{r.merchant}</span>
                  <span className="text-right text-sub">{CADENCE[r.cadence]} <AmountDisplay amount={r.last_amount} currency={r.currency} />, last on <DateDisplay value={r.last_date} /></span>
                  <BehindCharge item={r} data={data} reload={reload} />
                </li>
              ))}
            </ul>
          </>
        )}
      </div>
    </DetailSheet>
  )
}

// UpcomingDetail lists the charges the summary counts.
export function UpcomingDetail({ data, reload, onClose }: { data: InsightsData; reload: () => void; onClose: () => void }) {
  const today = todayISO()
  const charges = upcomingCharges(data, today)
  const { from, to } = upcoming(today)
  if (charges.length === 0) return null
  const total = upcomingTotal(charges)
  return (
    <DetailSheet title="Expected charges" sub={rangeLabel(from, to)} onClose={onClose}>
      <div className="sheet-body">
        <ul className="divide-y divide-line" aria-label="Expected charges">
          {charges.map((r) => <Charge key={r.merchant + r.currency} item={r} data={data} reload={reload} expected />)}
        </ul>
        {charges.length > 1 && total != null && (
          <dl className="border-t border-line pt-2 text-[0.8125rem]"><DetailLine label="Total"><AmountDisplay amount={total} currency={data.net_worth_currency} /></DetailLine></dl>
        )}
        <p className="mt-3 text-xs text-sub">
          Estimated from each charge’s last amount and date.{total == null && ' There is no total, because a charge has no exchange rate.'}
        </p>
      </div>
    </DetailSheet>
  )
}
