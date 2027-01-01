import { useState, type ReactNode } from 'react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { flowPeriods, totalFlow } from '../../lib/cashFlow'
import { num } from '../../lib/money'
import { INTERVALS, type PeriodChoice } from '../../lib/period'
import { spendingHref } from '../../lib/spendingLink'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { FlowChart } from '../charts/FlowChart'
import { useReading } from '../charts/useReading'
import { DateDisplay } from '../DateDisplay'
import { PartialBadge } from '../PartialBadge'
import { RowLink } from '../RowLink'
import { DetailSheet } from './DetailSheet'
import { DetailTable } from './DetailTable'
import { DrillDrawer, type Drill } from './DrillDrawer'
import { FlowTotals } from './FlowTotals'
import { PeriodFailed } from './PeriodFailed'
import { ReportsLink } from './ReportsLink'
import { comparable, type PeriodView, rangeDetailQuery, whileLoading } from './view'

type Props = { data: InsightsData; view: PeriodView }

export function CashFlowCard({ onOpen, ...props }: Props & { onOpen: () => void }) {
  // Its height differs between periods. The browser holds on to another card
  // when that happens, so the one being read below stays where it is.
  return (
    <section aria-label="Cash flow" aria-busy={props.view.loading} className={`card card-pad flex min-w-0 flex-col [overflow-anchor:none] ${whileLoading(props.view)}`}>
      <CardHeader title="Cash flow" detail={{ label: 'Cash flow details', onOpen }} />
      {/* Other days draw other bars, so nothing stays picked. */}
      <Flow key={props.view.period.label} {...props} />
    </section>
  )
}

// The steps of the period that have data behind them.
const stepsOf = ({ data, view }: Props) => flowPeriods(view.report?.flow ?? [], view.period.interval, data.flows_from)

function Flow({ height, ...props }: Props & { height?: number }) {
  const { data, view } = props
  const reading = useReading()
  const steps = stepsOf(props)
  if (view.report?.flow === null) return <PeriodFailed view={view} what="cash flow" />
  if (!view.report || view.report.flow === undefined) return <p className="empty min-h-30 md:min-h-45" role="status">Loading…</p>
  if (steps.length === 0) return <p className="empty">{data.flows_from ? 'No income or spending in these days.' : 'No income or spending yet.'}</p>
  const on = reading.at == null ? undefined : steps[reading.at]
  const before = comparable(view, data)
  return (
    <>
      <FlowTotals
        totals={on ?? totalFlow(steps)}
        label={on?.label ?? view.period.label}
        reading={on != null}
        currency={data.net_worth_currency}
        before={before && !on ? { flow: before.flow, label: view.period.previous!.label } : undefined}
      />
      <div className="mt-4 flex flex-1 flex-col">
        <FlowChart periods={steps} currency={data.net_worth_currency} height={height} reading={reading} />
        <p className="mt-1.5 flex flex-wrap justify-between gap-x-3 text-xs text-sub">
          <span>{INTERVALS[view.period.interval].name}</span>
          {data.flows_from! > view.period.from && <span>History starts <DateDisplay value={data.flows_from} /></span>}
        </p>
      </div>
    </>
  )
}

export function CashFlowDetail({ picker, choice, onClose, ...props }: Props & { picker: ReactNode; choice: PeriodChoice; onClose: () => void }) {
  const { data, view } = props
  const [drill, setDrill] = useState<Drill | null>(null)
  const currency = data.net_worth_currency
  const daily = view.period.interval === 'day'
  // Most days of a month have no income or spending, so only the others are listed.
  const rows = stepsOf(props).filter((p) => !daily || !p.complete || num(p.inflow) !== 0 || num(p.outflow) !== 0).reverse()
  return (
    <DetailSheet
      title="Cash flow"
      sub={view.period.label}
      headerExtra={
        <div className="mt-3 flex flex-wrap items-center justify-between gap-2">
          {picker}
          <ReportsLink scope={data.scope} choice={choice} tab="cash-flow" groupBy="category" />
        </div>
      }
      onClose={onClose}
      size="lg"
    >
      <div className={`sheet-body ${whileLoading(view)}`} aria-busy={view.loading}>
        <Flow key={view.period.label} {...props} height={230} />
        {rows.length > 0 && (
          <DetailTable
            caption={daily ? 'Days with income or spending' : INTERVALS[view.period.interval].caption}
            head={['Date', 'Income', 'Spending', 'Net', <span key="open" className="sr-only">Open</span>]}
          >
            {rows.map((p) => (
              <tr key={p.key} className="border-t border-line">
                <th scope="row" className="py-2 text-left font-normal text-body">{p.label}{!p.complete && <PartialBadge />}</th>
                <td className="py-2 text-right"><AmountDisplay amount={p.inflow} currency={currency} /></td>
                <td className="py-2 text-right"><AmountDisplay amount={p.outflow} currency={currency} /></td>
                <td className="py-2 text-right text-ink"><AmountDisplay amount={p.net} currency={currency} showPlus /></td>
                <td className="w-8.5 pl-1!">
                  {data.scope === 'personal'
                    ? <RowLink to={spendingHref({ start: p.key, end: p.to, currency })} label={`${p.label} spending transactions`} />
                    : <RowLink onOpen={() => setDrill({ name: p.label, amount: p.outflow, query: rangeDetailQuery({ from: p.key, to: p.to }, 'spending') })} label={`${p.label} spending transactions`} />}
                </td>
              </tr>
            ))}
          </DetailTable>
        )}
      </div>
      {drill && <DrillDrawer data={data} drill={drill} onClose={() => setDrill(null)} onChanged={view.reload} />}
    </DetailSheet>
  )
}
