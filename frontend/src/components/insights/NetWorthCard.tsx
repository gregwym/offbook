import { Clock3, TrendingDown, TrendingUp } from 'lucide-react'
import { DEFAULT_TREND_MONTHS, type InsightsData, TREND_RANGES } from '../../hooks/useScopedInsights'
import { subDecimal } from '../../lib/decimal'
import { num } from '../../lib/money'
import { monthLabel, shortMonth } from '../../lib/month'
import { assetKindLabel } from '../../types/asset'
import type { NetWorthPoint } from '../../types/dashboard'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { TrendChart, type TrendStep } from '../charts/TrendChart'
import { type Reading, useReading } from '../charts/useReading'
import { DateDisplay } from '../DateDisplay'
import { ModalShell } from '../ModalShell'
import { PartialBadge } from '../PartialBadge'
import { PriceDate } from '../PriceDate'
import { Segmented } from '../Segmented'
import { DetailTable } from './DetailTable'

export type TrendRangeProps = {
  trendMonths: number
  trendLoading: boolean
  trendError: boolean
  onTrendMonths: (months: number) => void
}

type Props = { data: InsightsData } & TrendRangeProps

// plotted is the line for the range: a point per day, week or month, and over
// three years one per quarter. A first point inside a quarter stays, since
// history starts there.
function plotted(data: InsightsData): { points: NetWorthPoint[]; step: TrendStep } {
  const points = data.net_worth_trend
  if (data.trend_interval !== 'month' || points.length <= 13) return { points, step: data.trend_interval }
  return { points: points.filter((p, i) => i === 0 || i === points.length - 1 || Number(p.date.slice(5, 7)) % 3 === 0), step: 'quarter' }
}
const STEP = { day: 'Daily', week: 'Weekly', month: 'Monthly', quarter: 'Quarterly' }

// The details open on the point being read, if any.
export function NetWorthCard({ onOpen, ...props }: Props & { onOpen: (date?: string) => void }) {
  const { data } = props
  const reading = useReading()
  const { points, step } = plotted(data)
  const unpriced = data.net_worth_complete ? [] : (data.net_worth_unpriced ?? [])
  return (
    <section aria-label="Net worth" className="card card-pad flex flex-col">
      <CardHeader title="Net worth" detail={{ label: 'Net worth details', onOpen: () => onOpen(reading.pinned == null ? undefined : points[reading.pinned]?.date) }}>
        <RangePicker {...props} reading={reading} />
      </CardHeader>
      <div className="mt-1.5 text-[2rem] font-semibold leading-tight tracking-[-0.045em] text-ink md:text-[2.5rem]">
        <AmountDisplay amount={data.net_worth} currency={data.net_worth_currency} headline />
        {!data.net_worth_complete && (
          <span className="tracking-normal"><PartialBadge label={data.scope === 'personal' && unpriced.length === 0 ? 'balances unconfirmed' : undefined} /></span>
        )}
      </div>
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
      <Trend {...props} height={196} reading={reading} />
      {points.length > 1 && (
        <div className="mt-3 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-xs text-sub">
          <span className="flex items-center gap-1.5"><span className="h-0.75 w-4 rounded-full bg-chart" />{STEP[step]}</span>
          <OldestPrice data={data} />
        </div>
      )}
      {points.length <= 1 && <OldestPrice data={data} />}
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

function RangePicker({ data, trendMonths, trendLoading, onTrendMonths, reading }: Props & { reading: Reading }) {
  // One month-end can still be many days, so a single point keeps the choice.
  if (data.net_worth_trend.length === 0 && trendMonths === DEFAULT_TREND_MONTHS) return null
  return (
    <Segmented
      label="Net worth date range"
      value={trendMonths}
      options={TREND_RANGES.map((r) => ({ value: r.months, label: r.label }))}
      onChange={(months) => { reading.pin(null); onTrendMonths(months) }}
      className={trendLoading ? 'opacity-60' : ''}
    />
  )
}

// Change is how far net worth moved since the first point of the range. It
// stays out when either end is a partial sum.
function Change({ data }: Props) {
  const first = data.net_worth_trend[0]
  if (data.net_worth_trend.length < 2 || !first.complete || !data.net_worth_complete) return null
  const change = subDecimal(data.net_worth, first.total)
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

function Trend({ data, trendError, height, reading }: Props & { height: number; reading: Reading }) {
  const trend = data.net_worth_trend
  const { points, step } = plotted(data)
  return (
    <div className="mt-4 flex flex-1 flex-col justify-end">
      {trendError && <p role="alert" className="mb-2 text-xs text-loss">Couldn’t load that range.</p>}
      {trend.length === 0 ? (
        <p className="empty">No trend data yet.</p>
      ) : trend.length === 1 ? (
        // One known point is not a line (#618): the server leaves out the days
        // before any account data instead of plotting them as $0.
        <p className="empty">History starts {monthLabel(trend[0].date.slice(0, 7))}{data.trend_interval === 'day' ? ' — the trend appears once there is a second reading.' : '. Choose 3M to read it day by day.'}</p>
      ) : (
        <TrendChart label="Net worth" points={points} step={step} currency={data.net_worth_currency} height={height} reading={reading} />
      )}
      {trend.some((p) => !p.complete) && (
        <p className="mt-1.5 text-xs text-warn">Some balances or prices are missing on marked days, so those totals are partial.</p>
      )}
    </div>
  )
}

export function NetWorthDetail({ onClose, at, ...props }: Props & { at?: string; onClose: () => void }) {
  const { data } = props
  const { points } = plotted(data)
  const from = points.findIndex((p) => p.date === at)
  const reading = useReading(from < 0 ? null : from)
  const trend = data.net_worth_trend
  const currency = data.net_worth_currency
  const rows = [...trend].reverse()
  return (
    <ModalShell title="Net worth" sub={<Change {...props} />} onClose={onClose} dismissable size="lg">
      <div className="sheet-body">
        <RangePicker {...props} reading={reading} />
        <Trend {...props} height={240} reading={reading} />
        <KindTable data={data} at={reading.pinned == null ? undefined : points[reading.pinned]?.date} />
        {trend.length > 1 && (
          <DetailTable caption={{ day: 'Day by day', week: 'Week by week', month: 'Month by month' }[data.trend_interval]} head={['Date', 'Net worth', 'Change']}>
            {rows.map((p, i) => (
              <tr key={p.date} className="border-t border-line">
                <th scope="row" className="py-2 text-left font-normal text-body"><PointDate data={data} date={p.date} />{!p.complete && <PartialBadge />}</th>
                <td className="py-2 text-right text-ink"><AmountDisplay amount={p.total} currency={currency} /></td>
                <td className="py-2 text-right">
                  {rows[i + 1] && <AmountDisplay amount={subDecimal(p.total, rows[i + 1].total)} currency={currency} showPlus />}
                </td>
              </tr>
            ))}
          </DetailTable>
        )}
      </div>
    </ModalShell>
  )
}

// A monthly point closes its month, which may still be in progress.
const PointDate = ({ data, date }: { data: InsightsData; date: string }) =>
  data.trend_interval === 'month' ? shortMonth(date.slice(0, 7)) : <DateDisplay value={date} />

// KindTable says what drove the change: each asset class at the start of the
// range and now, or on the picked date (#374).
export function KindTable({ data, at }: { data: InsightsData; at?: string }) {
  const first = data.net_worth_trend[0]
  const last = data.net_worth_trend.find((p) => p.date === at) ?? data.net_worth_trend.at(-1)
  if (!last?.by_kind?.length) return null
  const before = new Map((first.by_kind ?? []).map((k) => [k.kind, k.value]))
  const amount = (value: string, showPlus = false) => <AmountDisplay amount={value} currency={data.net_worth_currency} showPlus={showPlus} />
  return (
    <DetailTable caption="By asset class" head={['Class', <PointDate key="from" data={data} date={first.date} />, <PointDate key="to" data={data} date={last.date} />, 'Change']}>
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
