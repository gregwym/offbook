import type { InsightsData } from '../../hooks/useScopedInsights'
import { flowPeriods, totalFlow } from '../../lib/cashFlow'
import { INTERVALS } from '../../lib/period'
import { reportsHref } from '../../lib/reportLinks'
import { CardHeader } from '../CardHeader'
import { FlowChart } from '../charts/FlowChart'
import { useReading } from '../charts/useReading'
import { DateDisplay } from '../DateDisplay'
import { FlowTotals } from './FlowTotals'
import { PeriodFailed } from './PeriodFailed'
import { comparable, type PeriodView, whileLoading } from './view'

type Props = { data: InsightsData; view: PeriodView }

export function CashFlowCard(props: Props) {
  const { data, view } = props
  // Its height differs between periods. The browser holds on to another card
  // when that happens, so the one being read below stays where it is.
  return (
    <section aria-label="Cash flow" aria-busy={view.loading} className={`card card-pad flex min-w-0 flex-col [overflow-anchor:none] ${whileLoading(view)}`}>
      <CardHeader title="Cash flow" detail={{ label: 'Cash flow report', to: reportsHref({ scope: data.scope, choice: view.choice, tab: 'cash-flow' }) }} />
      {/* Other days draw other bars, so nothing stays picked. */}
      <Flow key={view.period.label} {...props} />
    </section>
  )
}

// The steps of the period that have data behind them.
const stepsOf = ({ data, view }: Props) => flowPeriods(view.report?.flow ?? [], view.period.interval, data.flows_from)

function Flow({ data, view }: Props) {
  const reading = useReading()
  const steps = stepsOf({ data, view })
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
        <FlowChart periods={steps} currency={data.net_worth_currency} reading={reading} />
        <p className="mt-1.5 flex flex-wrap justify-between gap-x-3 text-xs text-sub">
          <span>{INTERVALS[view.period.interval].name}</span>
          {data.flows_from! > view.period.from && <span>History starts <DateDisplay value={data.flows_from} /></span>}
        </p>
      </div>
    </>
  )
}
