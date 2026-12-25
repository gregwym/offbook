import { useEffect, useState } from 'react'
import { getCashFlow } from '../../api/dashboard'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { activeMonths, byMonth, byQuarter } from '../../lib/cashFlow'
import { monthWindow } from '../../lib/month'
import { spendingHref } from '../../lib/spendingLink'
import type { CashFlowMonth } from '../../types/dashboard'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { FlowChart } from '../charts/FlowChart'
import { useReading } from '../charts/useReading'
import { ModalShell } from '../ModalShell'
import { MonthStepper, ThisMonth } from '../MonthStepper'
import { PartialBadge } from '../PartialBadge'
import { RowLink } from '../RowLink'
import { Segmented } from '../Segmented'
import { DetailTable } from './DetailTable'
import { FlowTotals } from './FlowTotals'
import { LoadFailed } from '../LoadFailed'
import { MonthFailed } from './MonthFailed'
import type { MonthView } from './useMonthView'

export function CashFlowCard({ data, view, onOpen }: { data: InsightsData; view: MonthView; onOpen: () => void }) {
  return (
    <section aria-label="Cash flow" className="card card-pad flex flex-col">
      <CardHeader
        title="Cash flow"
        pick={<MonthStepper month={view.month} onChange={view.setMonth} label="Cash flow month" back={false} />}
        detail={{ label: 'Cash flow details', onOpen }}
      />
      {/* Another month draws other bars, so nothing stays picked. */}
      <Flow key={view.shown} data={data} view={view} />
    </section>
  )
}

function Flow({ data, view }: { data: InsightsData; view: MonthView }) {
  const reading = useReading()
  const currency = data.net_worth_currency
  const periods = byMonth(activeMonths(view.flow))
  // The way back to this month stays in every state of the card.
  const back = (at: string) => view.month && <ThisMonth onChange={view.setMonth} className={at} />
  if (view.failed('cash_flow')) return <><MonthFailed view={view} what="cash flow" />{back('self-center')}</>
  if (view.waiting('cash_flow')) return <><p className="empty" role="status">Loading…</p>{back('self-center')}</>
  if (periods.length === 0) return <><p className="empty">Not enough history yet.</p>{back('self-center')}</>
  const on = reading.at == null ? undefined : periods[reading.at]
  const totals = on ?? view.totals
  return (
    <>
      {totals
        ? <FlowTotals totals={totals} label={on?.label ?? view.label} reading={on != null} currency={currency}>{back('ml-auto self-end')}</FlowTotals>
        : back('self-end')}
      <div className="mt-4 flex flex-1 flex-col">
        <FlowChart periods={periods} selected={view.shown} currency={currency} reading={reading} />
        {periods.length < view.flow.length && <p className="mt-1.5 text-xs text-sub">History starts {periods[0].label}.</p>}
      </div>
    </>
  )
}

const RANGES = [{ value: 6, label: '6M' }, { value: 12, label: '1Y' }, { value: 36, label: '3Y' }] as const

export function CashFlowDetail({ data, view, onClose }: { data: InsightsData; view: MonthView; onClose: () => void }) {
  const [range, setRange] = useState<number>(12)
  const [loaded, setLoaded] = useState<{ range: number; months: CashFlowMonth[] | null } | null>(null)
  const [attempt, setAttempt] = useState(0)
  const reading = useReading()
  const { scope } = data
  const { month } = view
  useEffect(() => {
    let cancelled = false
    getCashFlow(scope, range, month ?? undefined).catch(() => null).then((months) => {
      if (!cancelled) setLoaded({ range, months })
    })
    return () => { cancelled = true }
  }, [scope, range, month, attempt])
  const months = activeMonths(loaded?.months ?? [])
  const currency = data.net_worth_currency
  // Three years of months are too thin to read, so they stand in quarters.
  const periods = loaded && loaded.range > 12 ? byQuarter(months) : byMonth(months)
  const shown = (reading.at == null ? undefined : periods[reading.at]) ?? periods.at(-1)
  return (
    <ModalShell title="Cash flow" sub={`Through ${view.label}`} onClose={onClose} dismissable size="lg">
      <div className="sheet-body">
        <Segmented label="Cash flow range" value={range} options={RANGES} onChange={(months) => { reading.pin(null); setRange(months) }} className={loaded && loaded.range !== range ? 'opacity-60' : ''} />
        {!loaded ? (
          <p className="empty" role="status">Loading…</p>
        ) : loaded.months == null ? (
          <LoadFailed what="cash flow" retry={() => setAttempt((n) => n + 1)} />
        ) : months.length === 0 ? (
          <p className="empty">Not enough history yet.</p>
        ) : (
          <>
            <div className="mt-4">{shown && <FlowTotals totals={shown} label={shown.label} reading currency={currency} />}</div>
            <div className="mt-4"><FlowChart periods={periods} selected={periods.at(-1)?.key} currency={currency} height={230} reading={reading} /></div>
            <DetailTable caption="Month by month" head={['Month', 'Income', 'Spending', 'Net', ...(scope === 'personal' ? [<span key="open" className="sr-only">Open</span>] : [])]}>
              {byMonth(months).reverse().map((p) => {
                const { from, to } = monthWindow(p.key)
                return (
                  <tr key={p.key} className="border-t border-line">
                    <th scope="row" className="py-2 text-left font-normal text-body">{p.label}{!p.complete && <PartialBadge />}</th>
                    <td className="py-2 text-right"><AmountDisplay amount={p.inflow} currency={currency} /></td>
                    <td className="py-2 text-right"><AmountDisplay amount={p.outflow} currency={currency} /></td>
                    <td className="py-2 text-right text-ink"><AmountDisplay amount={p.net} currency={currency} showPlus /></td>
                    {scope === 'personal' && <td className="w-8.5 pl-1!"><RowLink to={spendingHref({ start: from, end: to })} label={`${p.label} spending transactions`} /></td>}
                  </tr>
                )
              })}
            </DetailTable>
          </>
        )}
      </div>
    </ModalShell>
  )
}
