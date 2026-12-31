import { useSearchParams } from 'react-router-dom'
import { investmentLink } from '../../lib/investmentLink'
import { DetailLink } from '../DetailLink'
import type { ReactNode } from 'react'
import { Clock3, TrendingDown, TrendingUp } from 'lucide-react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { addDecimal, isZero, subDecimal } from '../../lib/decimal'
import { num, percentText } from '../../lib/money'
import { groupBy } from '../../lib/organize'
import { closingLabel, INTERVALS } from '../../lib/period'
import { dayBefore } from '../../lib/spendingLink'
import { assetKindLabel } from '../../types/asset'
import type { NetWorthPoint } from '../../types/dashboard'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { TrendChart } from '../charts/TrendChart'
import { type Reading, useReading } from '../charts/useReading'
import { DateDisplay } from '../DateDisplay'
import { PartialBadge } from '../PartialBadge'
import { PriceDate } from '../PriceDate'
import { DetailSheet } from './DetailSheet'
import { DetailTable } from './DetailTable'
import { PeriodFailed } from './PeriodFailed'
import { type PeriodView, whileLoading } from './view'

type Props = { data: InsightsData; view: PeriodView }

// The points of the period. The last one of a period still going is the net
// worth of right now, so the line always ends on the headline.
function pointsOf({ data, view }: Props): NetWorthPoint[] {
  const points = view.report?.net_worth ?? []
  if (view.period.past || points.length === 0) return points
  const date = dayBefore(view.period.to)
  const past = points.filter((p) => p.date < date)
  const joined = past.length > 0 ? joinedIn(points.slice(past.length)) : []
  return [...past, { date, total: data.net_worth, complete: data.net_worth_complete, by_kind: data.allocation, joined }]
}

type Joined = NonNullable<NetWorthPoint['joined']>
const joinedIn = (points: NetWorthPoint[]): Joined => points.flatMap((p) => p.joined ?? [])

const sumOf = (joined: Joined) => joined.reduce((sum, j) => addDecimal(sum, j.value ?? '0'), '0')

// changeOver is how far the displayed value moved between the first and last
// of these points. What an account already held when its history started is
// inside the totals, so it is not subtracted.
function changeOver(points: NetWorthPoint[], kind?: string): string {
  const valueOf = (p: NetWorthPoint) => kind ? p.by_kind?.find((k) => k.kind === kind)?.value ?? '0' : p.total
  return subDecimal(valueOf(points[points.length - 1]), valueOf(points[0]))
}

// headline is net worth now, or at the end of a period that is over. Null when
// the book had nothing yet by then.
function headline(props: Props): { total: string; complete: boolean; on?: string } | null {
  const { data, view } = props
  if (!view.period.past) return { total: data.net_worth, complete: data.net_worth_complete }
  const last = pointsOf(props).at(-1)
  return last ? { total: last.total, complete: last.complete, on: last.date } : null
}

// The details open on the point being read, if any.
export function NetWorthCard({ onOpen, onOpenAfterTax, ...props }: Props & { onOpen: (date?: string) => void; onOpenAfterTax: () => void }) {
  const { data, view } = props
  const reading = useReading()
  const points = pointsOf(props)
  const worth = headline(props)
  const unpriced = view.period.past || data.net_worth_complete ? [] : (data.net_worth_unpriced ?? [])
  // The headline comes from the summary and the line from the period report.
  // Until both are here, only this card waits; the other cards stay usable.
  const waiting = !data.summaryReady || view.report === null || view.report.net_worth === undefined
  return (
    <section aria-label="Net worth" aria-busy={waiting || view.loading} className={`card card-pad flex min-w-0 flex-col [overflow-anchor:none] ${waiting ? '' : whileLoading(view)}`}>
      <CardHeader
        title="Net worth"
        beside={!waiting && worth?.on && <span className="text-xs text-sub">on <DateDisplay value={worth.on} /></span>}
        detail={waiting ? null : { label: 'Net worth details', onOpen: () => onOpen(reading.pinned == null ? undefined : points[reading.pinned]?.date) }}
      />
      {waiting ? <NetWorthLoading afterTax={data.scope === 'personal' && !view.period.past} /> : <>
      {worth && (
        <div className="mt-1.5 text-[2rem] font-semibold leading-tight tracking-[-0.045em] text-ink md:text-[2.5rem]">
          <AmountDisplay amount={worth.total} currency={data.net_worth_currency} headline />
          {!worth.complete && (
            <span className="tracking-normal"><PartialBadge label={data.scope === 'personal' && !worth.on && unpriced.length === 0 ? 'balances unconfirmed' : undefined} /></span>
          )}
        </div>
      )}
      {data.scope === 'personal' && !view.period.past && data.after_tax && (
        <button
          type="button"
          onClick={onOpenAfterTax}
          className="mt-1 flex max-w-full items-center gap-1.5 whitespace-nowrap text-left text-sm text-sub hover:text-ink"
        >
          <span>After tax</span>
          {data.after_tax.needs_rates ? (
            <span className="font-semibold text-ink underline decoration-dotted underline-offset-2">Set tax rates</span>
          ) : (
            <span className="font-semibold text-ink"><AmountDisplay amount={data.after_tax.after_tax} currency={data.net_worth_currency} /></span>
          )}
          {!data.after_tax.complete && <PartialBadge title="Some taxable holdings have no cost yet. Open after tax for details." />}
        </button>
      )}
      <Change {...props} />
      {unpriced.length > 0 && (
        <ul className="mt-2 flex flex-wrap gap-1.5">
          {unpriced.map((u) => {
            const quote = u.quote ?? data.net_worth_currency
            return (
              <li key={`${u.asset_id}-${quote ?? ''}`} className="badge badge-warn">
                {u.kind === 'fiat' ? 'No exchange rate yet: ' : 'No price yet: '}
                {u.kind === 'fiat' && quote ? `${u.symbol} → ${quote}` : u.symbol}
              </li>
            )
          })}
        </ul>
      )}
      <Trend key={view.period.label} {...props} reading={reading} />
      <div className="mt-3 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-xs text-sub">
        {points.length > 1 && <span className="flex items-center gap-1.5"><span className="h-0.75 w-4 rounded-full bg-chart" />{INTERVALS[view.period.interval].name}</span>}
        {!view.period.past && <OldestPrice data={data} />}
      </div>
      </>}
    </section>
  )
}

// NetWorthLoading keeps the headline, after-tax line, change and chart's room
// while the number and line are on their way, so other cards do not move when
// they arrive.
function NetWorthLoading({ afterTax }: { afterTax: boolean }) {
  const bar = 'inline-block max-w-full rounded-md bg-muted'
  return (
    <div role="status" className="contents">
      <span className="sr-only">Loading…</span>
      <div aria-hidden="true" className="contents">
        <div className="mt-1.5 text-[2rem] font-semibold leading-tight tracking-[-0.045em] text-ink md:text-[2.5rem]">
          <span className={`${bar} h-[0.72em] w-44`} />
        </div>
        {afterTax && (
          <div className="mt-1 text-sm">
            <span className={`${bar} h-[0.75em] w-32`} />
          </div>
        )}
        <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[0.8125rem]">
          <span className="badge h-[1.3125rem] w-14 bg-muted text-transparent" />
          <span className={`${bar} h-[0.75em] w-24`} />
        </div>
        <div className="mt-4 flex flex-1 flex-col justify-end">
          <div className="relative flex flex-1 flex-col">
            <span className="relative block min-h-30 w-full flex-1 rounded-md bg-muted md:min-h-45" />
          </div>
        </div>
        <div className="mt-3 text-xs">
          <span className={`${bar} h-[0.75em] w-24`} />
        </div>
      </div>
    </div>
  )
}

function OldestPrice({ data }: { data: InsightsData }) {
  return (
    <div className="flex items-center gap-1.5 text-xs text-sub [&:not(:has(time))]:hidden">
      <Clock3 size={13} className="shrink-0" />
      <PriceDate value={data.net_worth_prices_from} label="Oldest price" />
    </div>
  )
}

const INCOMPLETE_HISTORY = "History is incomplete. This change may include balances added when an account's history began."

// Change is the headline less the first point, the day before the period. It
// stays out when either end is a partial sum. An account whose history starts
// inside the period flags that the change may include newly counted balances.
function Change(props: Props) {
  const { data } = props
  const points = pointsOf(props)
  const [first, second] = points
  const worth = headline(props)
  const joined = joinedIn(points.slice(1))
  if (!first || !second || !worth) return null
  if (!first.complete || !worth.complete) {
    return joined.length > 0 ? <p className="mt-1.5 text-xs text-warn">{INCOMPLETE_HISTORY}</p> : null
  }
  const change = subDecimal(worth.total, first.total)
  const fraction = isZero(first.total) ? null : num(change) / Math.abs(num(first.total))
  const down = num(change) < 0
  const Icon = down ? TrendingDown : TrendingUp
  return (
    <p className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[0.8125rem] text-sub">
      {fraction != null && <span className={`badge ${down ? 'badge-loss' : 'badge-gain'}`}><Icon size={13} /> {percentText(fraction, 1, true)}</span>}
      <AmountDisplay amount={change} currency={data.net_worth_currency} signed showPlus className="font-semibold" />
      <span>since <DateDisplay value={first.date} /></span>
      {joined.length > 0 && (
        <span className="basis-full text-xs text-warn">{INCOMPLETE_HISTORY}</span>
      )}
    </p>
  )
}

function Trend({ height, reading, ...props }: Props & { height?: number; reading: Reading }) {
  const { data, view } = props
  const points = pointsOf(props)
  if (!view.report || view.report.net_worth === undefined) return <p className="empty min-h-30 md:min-h-45" role="status">Loading…</p>
  if (view.report.net_worth === null) return <PeriodFailed view={view} what="net worth" />
  return (
    <div className="mt-4 flex flex-1 flex-col justify-end">
      {points.length === 0 ? (
        <p className="empty">{data.history_from ? <>No net worth in these days. History starts <DateDisplay value={data.history_from} />.</> : 'No trend data yet.'}</p>
      ) : points.length === 1 ? (
        // One known point is not a line (#618): the server leaves out the days
        // before any account data instead of plotting them as $0.
        <p className="empty">History starts <DateDisplay value={points[0].date} />. The trend appears once there is a second reading.</p>
      ) : (
        <TrendChart label="Net worth" points={points} step={view.period.interval} currency={data.net_worth_currency} height={height} reading={reading} />
      )}
      {points.some((p) => !p.complete) && (
        <p className="mt-1.5 text-xs text-warn">Some balances or prices are missing on marked days, so those totals are partial.</p>
      )}
    </div>
  )
}

export function NetWorthDetail({ onClose, at, picker, ...props }: Props & { at?: string; picker: ReactNode; onClose: () => void }) {
  const { view } = props
  return (
    <DetailSheet title="Net worth" sub={<Change {...props} />} headerExtra={<div className="mt-3">{picker}</div>} onClose={onClose} size="lg">
      <div className={`sheet-body ${whileLoading(view)}`} aria-busy={view.loading}>
        {/* A new set of points starts on the day in the address, also when it
            arrives after the detail is open. */}
        <Points key={`${view.period.label} ${view.report?.net_worth != null}`} {...props} at={at} />
      </div>
    </DetailSheet>
  )
}

function Points({ at, ...props }: Props & { at?: string }) {
  const { data, view } = props
  const points = pointsOf(props)
  const from = points.findIndex((p) => p.date === at)
  const [params, setParams] = useSearchParams()
  const local = useReading(from < 0 ? null : from)
  const reading = { ...local, pin: (i: number | null) => {
    local.pin(i)
    const next = new URLSearchParams(params)
    if (i != null && points[i]) next.set('day', points[i].date)
    else next.delete('day')
    setParams(next, { replace: true })
  } }
  const pin = reading.pinned == null ? undefined : points[reading.pinned]?.date
  const currency = data.net_worth_currency
  const rows = [...points].reverse()
  return (
    <>
      <Trend {...props} height={240} reading={reading} />
      <DetailLink className="link my-3 inline-flex" to={investmentLink({ scope: data.scope, period: view.period, pin })}>View Investments</DetailLink>
      <KindTable data={data} view={view} at={pin} />
      <JoinedTable joined={joinedIn(points.slice(1))} currency={currency} />
      {points.length > 1 && (
        <DetailTable caption={INTERVALS[view.period.interval].caption} head={['Date', 'Net worth', 'Change']}>
          {rows.map((p, i) => (
            <tr key={p.date} className="border-t border-line">
              <th scope="row" className="py-2 text-left font-normal text-body">{closingLabel(p.date, view.period.interval)}{!p.complete && <PartialBadge />}</th>
              <td className="py-2 text-right text-ink"><AmountDisplay amount={p.total} currency={currency} /></td>
              <td className="py-2 text-right">
                {rows[i + 1] && <ChangeAmount value={changeOver([rows[i + 1], p])} currency={currency} />}
              </td>
            </tr>
          ))}
        </DetailTable>
      )}
    </>
  )
}

function ChangeAmount({ value, currency }: { value: string | null; currency?: string }) {
  return value == null ? <span className="text-sub">Unknown</span> : <AmountDisplay amount={value} currency={currency} showPlus />
}

// JoinedTable names the accounts whose history starts in the period.
function JoinedTable({ joined, currency }: { joined: Joined; currency?: string }) {
  if (joined.length === 0) return null
  const accounts = groupBy(joined, (j) => `${j.account_id ?? ''} ${j.date ?? ''}`)
  return (
    <DetailTable caption="Accounts whose history starts in these days" head={['Account', 'History starts', 'Value then']}>
      {accounts.map(([key, rows]) => (
        <tr key={key} className="border-t border-line">
          <th scope="row" className="py-2 text-left font-normal text-body">{rows[0].name ?? 'Shared accounts'}</th>
          <td className="py-2 text-right">{rows[0].date && <DateDisplay value={rows[0].date} />}</td>
          <td className="py-2 text-right text-ink">
            {rows.some((j) => j.value != null) && <AmountDisplay amount={sumOf(rows)} currency={currency} />}
            {rows.some((j) => j.value == null) && <span className="badge badge-warn ml-1.5">No price</span>}
          </td>
        </tr>
      ))}
    </DetailTable>
  )
}

// KindTable says what drove the change: each asset class at the start of the
// period and at its end, or on the picked date (#374).
export function KindTable({ at, caption, ...props }: Props & { at?: string; caption?: string | null }) {
  const { data, view } = props
  const points = pointsOf(props)
  const first = points[0]
  const picked = points.findIndex((p) => p.date === at)
  const upTo = picked < 0 ? points : points.slice(0, picked + 1)
  const last = upTo.at(-1)
  if (!last?.by_kind?.length) return null
  const on = (date: string) => closingLabel(date, view.period.interval)
  const before = new Map((first.by_kind ?? []).map((k) => [k.kind, k.value]))
  const amount = (value: string) => <AmountDisplay amount={value} currency={data.net_worth_currency} />
  return (
    <DetailTable caption={caption ?? 'By asset class'} head={['Class', on(first.date), on(last.date), 'Change']}>
      {last.by_kind.map((k) => (
        <tr key={k.kind} className="border-t border-line">
          <th scope="row" className="py-2 text-left font-normal text-body">{assetKindLabel(k.kind)}{!k.complete && <PartialBadge />}</th>
          <td className="py-2 text-right">{amount(before.get(k.kind) ?? '0')}</td>
          <td className="py-2 text-right text-ink">{amount(k.value)}</td>
          <td className="py-2 text-right"><ChangeAmount value={changeOver(upTo, k.kind)} currency={data.net_worth_currency} /></td>
        </tr>
      ))}
    </DetailTable>
  )
}
