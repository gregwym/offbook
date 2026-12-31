import { useState } from 'react'
import { moneyText, num } from '../../lib/money'
import { stepLabel, stepTick } from '../../lib/period'
import { ASSET_KINDS, assetKindLabel } from '../../types/asset'
import type { PortfolioHolding } from '../../types/portfolio'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { StackedBars } from '../charts/StackedBars'
import { useReading } from '../charts/useReading'
import { EntryRow } from './EntryRow'
import { GainAmount } from './Change'
import { HoldingIcon } from './HoldingIcon'
import { PanelRow } from './PanelRow'
import { Sparkline } from './Sparkline'
import { splitVesting } from '../../lib/vesting'
import { awards, held, INCOME, incomeOf, isMoney, reportsOnlyAccounts, sold, unitsText, type PortfolioView } from './view'

type Props = { view: PortfolioView }

export function ActivityCard({ view: { report, panels } }: Props) {
  const reportsOnly = reportsOnlyAccounts(report)
  return <section aria-label="Activity" className="card card-pad">
    <CardHeader title="Activity" detail={{ label: 'All activity', onOpen: () => panels.open({ panel: 'activity' }) }} />
    {reportsOnly.length > 0 && <p className="mt-2 text-xs text-sub">Accounts shared for reports only count in totals; their activity isn’t listed.</p>}
    {!report.activity.length && <p className="empty">No activity in this period.</p>}
    <ul>{report.activity.slice(0, 5).map((entry, i) => <EntryRow key={i} report={report} entry={entry}
      onOpen={() => panels.open({ panel: 'entry' }, entry)} />)}</ul>
  </section>
}

export function IncomeCard({ view: { report, panels } }: Props) {
  const reading = useReading()
  const { income, currency, interval } = report
  const point = reading.at == null ? undefined : income[reading.at]
  const pinned = reading.pinned == null ? undefined : income[reading.pinned]
  const showing = point ?? report.gain
  return <section aria-label="Income" className="card card-pad flex flex-col">
    <CardHeader title="Income" detail={{ label: 'Income details', onOpen: () => panels.open({ panel: 'income', from: pinned?.from }) }} />
    <p className="my-2 text-2xl font-semibold text-ink"><AmountDisplay amount={incomeOf(showing)} currency={currency} />
      {point && <span className="ml-2 text-xs text-sub">{stepLabel(point)}</span>}</p>
    {income.length > 0 && income.some(s => num(incomeOf(s)) !== 0)
      ? <StackedBars steps={income.map(s => ({ key: s.from, tick: stepTick(s.from, interval), values: INCOME.map(i => num(s[i.part])) }))}
        colors={INCOME.map(i => i.color)} label="Investment income" reading={reading}
        valueText={i => stepLabel(income[i]) + ' · ' + moneyText(incomeOf(income[i]), currency)} />
      : <p className="empty">No income recorded for these dates.</p>}
    <ul className="mt-2">{INCOME.map(i => <PanelRow key={i.part} icon={<span className="dot" style={{ background: i.color }} />}
      title={i.label} value={<AmountDisplay amount={showing[i.part]} currency={currency} />}
      onOpen={() => panels.open({ panel: 'income', kind: i.kind, from: pinned?.from })} />)}</ul>
  </section>
}

export function HoldingsCard({ view: { report, panels } }: Props) {
  const reportsOnly = reportsOnlyAccounts(report)
  const [search, setSearch] = useState('')
  const [showSold, setShowSold] = useState(false)
  const [sort, setSort] = useState('value')
  const [asc, setAsc] = useState(false)
  const sales = sold(report)
  const showingSold = showSold && sales.length > 0
  const found = (h: PortfolioHolding) => (h.symbol + ' ' + h.name).toLowerCase().includes(search.trim().toLowerCase())
  const unowned = showingSold ? [] : awards(report).filter(a => found(a.holding))
  const rows = (showingSold ? sales : held(report)).filter(found)
    .sort((a, b) => {
      if (sort === 'value' && (a.value == null || b.value == null)) return Number(a.value == null) - Number(b.value == null)
      const delta = sort === 'name' ? a.symbol.localeCompare(b.symbol) : sort === 'gain' ? num(a.gain.total) - num(b.gain.total)
        : sort === 'quantity' ? num(splitVesting(a).owned) - num(splitVesting(b).owned) : num(a.value ?? '0') - num(b.value ?? '0')
      return asc ? delta : -delta
    })
  const order = (key: string, title: string) => <button type="button" className="min-h-10" onClick={() => {
    setAsc(sort === key ? !asc : key === 'name')
    setSort(key)
  }}>{title}{sort === key && (asc ? ' ↑' : ' ↓')}</button>
  const grid = 'grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 text-right md:grid-cols-[minmax(0,2fr)_1fr_1fr_1fr_1fr]'
  // Once a stock plan has awards apart from the owned units, every part has a name.
  const grouped = !showingSold && awards(report).length > 0
  const row = (h: PortfolioHolding) => {
    const gain = h.value == null && !showingSold ? '—' : <GainAmount amount={h.gain.total} currency={report.currency} />
    const units = unitsText(h, splitVesting(h).owned)
    return <button key={h.asset_id} type="button" className={grid + ' w-full border-t border-line py-3 text-sm hover:bg-tint'}
      onClick={() => panels.open({ panel: 'holding', asset: h.asset_id })}>
      <span className="flex min-w-0 items-center gap-2 text-left"><HoldingIcon holding={h} />
        <span className="min-w-0"><b className="block truncate text-ink">{h.symbol}</b><span className="block truncate text-xs text-sub">{h.name}</span>
          {!showingSold && !isMoney(h, report) && <span className="block text-xs text-sub md:hidden">{units}</span>}</span>
      </span>
      <span className="wrap-anywhere max-md:hidden">{units}</span>
      <span className="flex justify-end max-md:hidden"><Sparkline trend={h.trend} name={h.symbol} currency={report.currency} /></span>
      <span className="font-medium">{h.value == null ? <span className="badge badge-warn">{h.unconfirmed ? 'Unconfirmed' : 'No price'}</span>
        : <AmountDisplay amount={h.value} currency={report.currency} />}<span className="block text-xs md:hidden">{gain}</span></span>
      <span className="max-md:hidden">{gain}</span>
    </button>
  }
  return <section aria-label="Holdings" className="card card-pad">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <CardHeader title="Holdings" />
      <div className="flex flex-wrap items-center gap-3">
        {sales.length > 0 && <button type="button" className="link" onClick={() => setShowSold(!showingSold)}>{showingSold ? 'Show holdings' : 'Show sold'}</button>}
        <input type="search" aria-label="Search holdings" placeholder="Search holdings" className="input input-sm w-48 max-w-full" value={search} onChange={e => setSearch(e.target.value)} />
      </div>
    </div>
    {reportsOnly.length > 0 && <p className="mt-2 text-xs text-sub">Accounts shared for reports only count in totals; their holdings aren’t listed.</p>}
    <div className={grid + ' mt-2 text-xs text-sub'}>
      <div className="text-left">{order('name', 'Holding')}</div>
      <div className="max-md:hidden">{order('quantity', 'Quantity')}</div><span className="max-md:hidden">Price trend</span>
      <div>{order('value', 'Value')} <span className="md:hidden"> · {order('gain', 'Gain')}</span></div>
      <div className="max-md:hidden">{order('gain', 'Period gain')}</div>
    </div>
    {!rows.length && !unowned.length && <p className="empty">{search ? 'No matching holdings.' : 'No holdings on this date.'}</p>}
    {grouped ? ASSET_KINDS.map(kind => {
      const group = rows.filter(h => h.kind === kind)
      return group.length > 0 && <section key={kind} aria-label={assetKindLabel(kind)}>
        <h3 className="border-t border-line pt-4 pb-2 text-xs font-semibold text-sub">{assetKindLabel(kind)}</h3>
        {group.map(row)}
      </section>
    }) : rows.map(row)}
    {unowned.length > 0 && <section aria-label="RSUs">
      <h3 className="border-t border-line pt-4 pb-2 text-xs text-sub"><b className="font-semibold">RSUs</b> · Not in your portfolio value</h3>
      {unowned.map(({ holding: h, award }) => <button key={h.asset_id + award.status} type="button" className={grid + ' w-full border-t border-line py-3 text-sm hover:bg-tint'}
        onClick={() => panels.open({ panel: 'holding', asset: h.asset_id })}>
        <span className="flex min-w-0 items-center gap-2 text-left"><HoldingIcon holding={h} />
          <span className="min-w-0"><b className="block truncate text-ink">{h.symbol}</b><span className="block truncate text-xs text-sub">{h.name}</span>
            <span className="block text-xs text-sub md:hidden">{unitsText(h, award.quantity)}</span></span>
        </span>
        <span className="wrap-anywhere max-md:hidden">{unitsText(h, award.quantity)}</span>
        <span className="max-md:hidden" />
        <span className="text-sub">{award.value != null && <AmountDisplay amount={award.value} currency={report.currency} />}
          <span className={'block text-xs ' + (award.status === 'Unvested' ? '' : 'text-warn')}>{award.status}</span></span>
        <span className="text-sub max-md:hidden">—</span>
      </button>)}
    </section>}
  </section>
}
