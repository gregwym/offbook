import type { ReactNode } from 'react'
import { Clock3, TrendingDown, TrendingUp } from 'lucide-react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { subDecimal } from '../../lib/decimal'
import { num } from '../../lib/money'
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
  const now = { date: dayBefore(view.period.to), total: data.net_worth, complete: data.net_worth_complete, by_kind: data.allocation }
  return [...points.filter((p) => p.date < now.date), now]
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
export function NetWorthCard({ onOpen, ...props }: Props & { onOpen: (date?: string) => void }) {
  const { data, view } = props
  const reading = useReading()
  const points = pointsOf(props)
  const worth = headline(props)
  const unpriced = view.period.past || data.net_worth_complete ? [] : (data.net_worth_unpriced ?? [])
  return (
    <section aria-label="Net worth" aria-busy={view.loading} className={`card card-pad flex flex-col ${whileLoading(view)}`}>
      <CardHeader
        title="Net worth"
        beside={worth?.on && <span className="text-xs text-sub">on <DateDisplay value={worth.on} /></span>}
        detail={{ label: 'Net worth details', onOpen: () => onOpen(reading.pinned == null ? undefined : points[reading.pinned]?.date) }}
      />
      {worth && (
        <div className="mt-1.5 text-[2rem] font-semibold leading-tight tracking-[-0.045em] text-ink md:text-[2.5rem]">
          <AmountDisplay amount={worth.total} currency={data.net_worth_currency} headline />
          {!worth.complete && (
            <span className="tracking-normal"><PartialBadge label={data.scope === 'personal' && !worth.on && unpriced.length === 0 ? 'balances unconfirmed' : undefined} /></span>
          )}
        </div>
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
    </section>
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

// Change is how far net worth moved from the first point, the day before the
// period, to the headline. It stays out when either end is a partial sum.
function Change(props: Props) {
  const { data } = props
  const [first, second] = pointsOf(props)
  const worth = headline(props)
  if (!first || !second || !worth || !first.complete || !worth.complete) return null
  const change = subDecimal(worth.total, first.total)
  const from = num(first.total)
  const pct = from > 0 ? (num(change) / from) * 100 : null
  const up = !change.startsWith('-')
  const Icon = up ? TrendingUp : TrendingDown
  return (
    <p className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[0.8125rem] text-sub">
      {pct != null && <span className={`badge ${up ? 'badge-gain' : 'badge-loss'}`}><Icon size={13} /> {Math.abs(pct).toFixed(1)}%</span>}
      <AmountDisplay amount={change} currency={data.net_worth_currency} signed showPlus className="font-semibold" />
      <span>since <DateDisplay value={first.date} /></span>
    </p>
  )
}

function Trend({ height, reading, ...props }: Props & { height?: number; reading: Reading }) {
  const { data, view } = props
  const points = pointsOf(props)
  if (!view.report) return <p className="empty" role="status">Loading…</p>
  if (!view.report.net_worth) return <PeriodFailed view={view} what="net worth" />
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
  const reading = useReading(from < 0 ? null : from)
  const currency = data.net_worth_currency
  const rows = [...points].reverse()
  return (
    <>
      <Trend {...props} height={240} reading={reading} />
      <KindTable data={data} view={view} at={reading.pinned == null ? undefined : points[reading.pinned]?.date} />
      {points.length > 1 && (
        <DetailTable caption={INTERVALS[view.period.interval].caption} head={['Date', 'Net worth', 'Change']}>
          {rows.map((p, i) => (
            <tr key={p.date} className="border-t border-line">
              <th scope="row" className="py-2 text-left font-normal text-body">{closingLabel(p.date, view.period.interval)}{!p.complete && <PartialBadge />}</th>
              <td className="py-2 text-right text-ink"><AmountDisplay amount={p.total} currency={currency} /></td>
              <td className="py-2 text-right">
                {rows[i + 1] && <AmountDisplay amount={subDecimal(p.total, rows[i + 1].total)} currency={currency} showPlus />}
              </td>
            </tr>
          ))}
        </DetailTable>
      )}
    </>
  )
}

// KindTable says what drove the change: each asset class at the start of the
// period and at its end, or on the picked date (#374).
export function KindTable({ at, caption, ...props }: Props & { at?: string; caption?: string | null }) {
  const { data, view } = props
  const points = pointsOf(props)
  const first = points[0]
  const last = points.find((p) => p.date === at) ?? points.at(-1)
  if (!last?.by_kind?.length) return null
  const on = (date: string) => closingLabel(date, view.period.interval)
  const before = new Map((first.by_kind ?? []).map((k) => [k.kind, k.value]))
  const amount = (value: string, showPlus = false) => <AmountDisplay amount={value} currency={data.net_worth_currency} showPlus={showPlus} />
  return (
    <DetailTable caption={caption ?? 'By asset class'} head={['Class', on(first.date), on(last.date), 'Change']}>
      {last.by_kind.map((k) => (
        <tr key={k.kind} className="border-t border-line">
          <th scope="row" className="py-2 text-left font-normal text-body">{assetKindLabel(k.kind)}{!k.complete && <PartialBadge />}</th>
          <td className="py-2 text-right">{amount(before.get(k.kind) ?? '0')}</td>
          <td className="py-2 text-right text-ink">{amount(k.value)}</td>
          <td className="py-2 text-right">{amount(subDecimal(k.value, before.get(k.kind) ?? '0'), true)}</td>
        </tr>
      ))}
    </DetailTable>
  )
}
