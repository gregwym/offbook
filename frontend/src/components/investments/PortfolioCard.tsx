import { useSearchParams } from 'react-router-dom'
import type { ReactNode } from 'react'
import { ChevronRight, Clock3, Info } from 'lucide-react'
import { addDecimal } from '../../lib/decimal'
import { moneyText, num, percentText } from '../../lib/money'
import { closingLabel, INTERVALS, isDay } from '../../lib/period'
import type { PortfolioPoint } from '../../types/portfolio'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { TrendChart } from '../charts/TrendChart'
import { useReading } from '../charts/useReading'
import { DateDisplay } from '../DateDisplay'
import { PartialBadge } from '../PartialBadge'
import { Segmented } from '../Segmented'
import { GainAmount, ReturnBadge, Whole } from './Change'
import { selected, type PortfolioView } from './view'

export type Metric = 'value' | 'return'
const METRICS = [{ value: 'value', label: 'Value' }, { value: 'return', label: 'Return' }] as const

// PortfolioCard is what the accounts were worth over the period next to the
// money that was put in, or how they performed. Its details open on the point
// being read.
export function PortfolioCard({ view, metric, onMetric }: { view: PortfolioView; metric: Metric; onMetric: (metric: Metric) => void }) {
  const { report, panels } = view
  const { currency, complete } = report
  const additions = num(report.net_deposits.other) !== 0
  const byReturn = metric === 'return'
  const [params] = useSearchParams()
  const asked = params.get('pin')
  // The first point is the close before the period. Where the records only start
  // with the period, it is what gain counts from and not a value of that day, so
  // the chart starts with the next one.
  const accounts = selected(report)
  const measured = accounts.some(a => a.records_from != null && a.records_from < report.from)
    && !accounts.some(a => a.starts_with_balance && a.records_from != null && a.records_from >= report.from)
  const points = report.points.filter((p, i) => (measured || i > 0) && (!byReturn || p.return != null))
  const pinned = points.findIndex(p => p.date === asked)
  const reading = useReading(pinned < 0 ? null : pinned)
  const picked = reading.pinned == null ? undefined : points[reading.pinned]
  return (
    <section aria-label="Portfolio value" className="card card-pad @container flex flex-col">
      <CardHeader
        title={byReturn ? 'Performance' : complete ? 'Portfolio value' : 'Priced value'}
        detail={{ label: 'Performance details', onOpen: () => panels.open({ panel: 'performance', day: picked && picked.date >= report.from ? picked.date : undefined }) }}
      >
        <Segmented label="Performance metric" value={metric} options={METRICS} onChange={onMetric} />
      </CardHeader>
      <div className="mt-1.5 text-[2rem] font-semibold leading-tight tracking-[-0.045em] text-ink md:text-[2.5rem]">
        {byReturn ? (report.return == null ? '—' : percentText(report.return, 2, true)) : <AmountDisplay amount={report.end} currency={currency} headline />}
        {!complete && <span className="tracking-normal"><PartialBadge title="Partial. Some prices or quantities are missing." /></span>}
      </div>
      <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[0.8125rem] text-sub">
        {byReturn ? <><GainAmount amount={report.gain.total} currency={currency} className="font-semibold" /> investment gain</> : <><ReturnBadge value={report.return} /> time-weighted return</>}
        <button type="button" onClick={() => panels.open({ panel: 'method' })} aria-label="How return is calculated" title="How return is calculated" className="-m-2 p-2 hover:text-accent"><Info size={14} /></button>
        {report.oldest_price && (
          <button type="button" onClick={() => panels.open({ panel: 'coverage' })} className="ml-auto flex min-h-7 items-center gap-1.5 text-xs hover:text-accent">
            <Clock3 size={13} aria-hidden="true" className="@max-md:hidden" /> Oldest price · <DateDisplay value={report.oldest_price} />
          </button>
        )}
      </div>
      {/* The day a link asked for stays named, so the latest value is not taken for it. */}
      {isDay(asked) && pinned < 0 && !picked && (
        <p role="status" className="note mt-3">
          No comparable {byReturn ? 'return' : 'value'} for {closingLabel(asked, report.interval)}.{asked < report.from && <> These accounts compare from <DateDisplay value={report.from} />.</>} Showing the latest instead.
        </p>
      )}
      <div className="mt-4 flex flex-1 flex-col justify-end">
        {points.length < 2
          ? <p className="empty">{byReturn && report.return == null ? 'The return of these days can’t be told.' : 'The trend appears once there is a second value.'}</p>
          : <TrendChart
              key={metric}
              label={byReturn ? 'Time-weighted return' : 'Portfolio value'}
              points={points.map((p) => ({
                date: p.date,
                total: byReturn ? p.return! : p.value,
                base: byReturn ? undefined : addDecimal(report.start, p.net_deposits),
                complete: p.complete,
                detail: p === report.points[0] ? undefined : gainText(p, currency),
              }))}
              percent={byReturn}
              step={report.interval}
              currency={currency}
              reading={reading}
            />}
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-sub">
        <span className="flex items-center gap-1.5"><span className="h-0.75 w-3.5 rounded-full bg-chart" />{byReturn ? 'Time-weighted return' : 'Portfolio'}</span>
        {!byReturn && <span className="flex items-center gap-1.5"><span className="w-3.5 border-t-2 border-dashed border-income" />Start + {additions ? 'net additions' : 'net deposits'}</span>}
        <span className="ml-auto">{INTERVALS[report.interval].name}</span>
      </div>
      <div className="mt-4 grid grid-cols-3 border-t border-line pt-4">
        <Cell label="Start value" onOpen={() => panels.open({ panel: 'start' })}><Whole amount={report.start} currency={currency} /></Cell>
        <Cell label={additions ? 'Net additions' : 'Net deposits'} onOpen={() => panels.open({ panel: 'deposits' })}><Whole amount={report.net_deposits.total} currency={currency} showPlus /></Cell>
        <Cell label={complete ? 'Investment gain' : 'Priced gain'} onOpen={() => panels.open({ panel: 'contributors' })}><Whole amount={report.gain.total} currency={currency} showPlus signed /></Cell>
      </div>
    </section>
  )
}

const gainText = (p: PortfolioPoint, currency: string) => `Gain ${num(p.gain) > 0 ? '+' : ''}${moneyText(p.gain, currency)}`

function Cell({ label, onOpen, children }: { label: string; onOpen: () => void; children: ReactNode }) {
  return (
    <button type="button" onClick={onOpen} className="group flex min-w-0 flex-col justify-between border-l border-line pl-2.5 text-left first:border-l-0 first:pl-0 @md:pl-6">
      <span className="flex items-center gap-0.5 text-[0.71875rem] text-sub group-hover:text-accent @md:gap-1 @md:text-xs">{label} <ChevronRight size={13} aria-hidden="true" className="shrink-0" /></span>
      <span className="mt-1 block max-w-full wrap-anywhere text-[0.9375rem] font-semibold tracking-[-0.035em] text-ink @md:text-xl">{children}</span>
    </button>
  )
}
