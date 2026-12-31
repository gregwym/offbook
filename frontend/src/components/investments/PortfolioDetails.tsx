import { useActivity, usePortfolio } from '../../hooks/usePortfolio'
import type { Panel, PanelTarget } from '../../hooks/usePanels'
import { addDays, isDay, stepLabel } from '../../lib/period'
import { num, priceDigits } from '../../lib/money'
import { splitVesting } from '../../lib/vesting'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { DetailLink } from '../DetailLink'
import { DetailSheet } from '../insights/DetailSheet'
import { GainAmount, ReturnBadge } from './Change'
import { EntryRow, EntryValue } from './EntryRow'
import { HoldingIcon } from './HoldingIcon'
import { PanelRow } from './PanelRow'
import { accountName, entryTitle, groupsOf, incomeOf, INCOME, reportsOnlyAccounts, selected, sinceBought, spanLabel, unitsText, type GroupBy, type PortfolioView } from './view'

const titles: Record<Panel, string> = {
  performance: 'Performance', start: 'Start value', deposits: 'Net deposits', contributors: 'Investment gain',
  method: 'How return is calculated', coverage: 'Coverage', allocation: 'Allocation', group: 'Allocation',
  holding: 'Holding', income: 'Income', activity: 'Activity', entry: 'Activity details',
}

type Props = { view: PortfolioView; by: GroupBy }

export function PortfolioDetails({ view, by }: Props) {
  const { panels, report, query, scope } = view
  const target = panels.current!
  const day = target.day && isDay(target.day) && target.day >= report.from && target.day < report.to ? target.day : null
  const through = day ? { ...query, to: addDays(day, 1) } : null
  const more = usePortfolio(scope, through)
  const data = through && more.report ? { ...view, report: more.report, query: through } : view
  const additions = target.panel === 'deposits' && num(report.net_deposits.other) !== 0
  const name = additions ? 'Net additions' : target.panel === 'holding' && report.holdings.find(h => h.asset_id === target.asset)?.symbol
  return <DetailSheet title={name || titles[target.panel]} onClose={panels.close} size="lg"
    sub={report.points.length ? spanLabel({ from: report.from, to: day ?? report.to }) : undefined}
    headerExtra={panels.back && <button className="link mt-2" onClick={panels.back}>← Back</button>}>
    <div className="sheet-body">
      {day && more.loading ? <p role="status">Loading…</p> : day && more.failed
        ? <button className="link" onClick={more.retry}>Couldn’t load these dates. Retry</button>
        : <Content key={JSON.stringify(target)} view={data} by={by} target={target} />}
    </div>
  </DetailSheet>
}

function Content({ view, by, target }: Props & { target: PanelTarget }) {
  const { report: r, panels, scope, query } = view
  const { currency, gain, net_deposits: flows } = r
  const amount = (value?: string | null) => value == null ? '—' : <AmountDisplay amount={value} currency={currency} />
  const signed = (value: string | null) => value == null ? '—' : <GainAmount amount={value} currency={currency} />
  const go = (panel: Panel, options?: Partial<PanelTarget>) => () => panels.open({ panel, day: target.day, ...options })
  const accounts = selected(r)
  const h = r.holdings.find(row => row.asset_id === target.asset)
  const breakdown = <ul>
    <PanelRow title="Market change" value={signed(gain.market)} />
    {INCOME.map(i => <PanelRow key={i.kind} title={i.label} value={amount(gain[i.part])} onOpen={go('income', { kind: i.kind })} />)}
    <PanelRow title="Fees" value={amount(gain.fees)} onOpen={go('activity', { kind: 'fee' })} />
  </ul>
  switch (target.panel) {
    case 'performance':
      return <>
        <ReturnBadge value={r.return} />
        <ul>
          <PanelRow title="Start value" value={amount(r.start)} onOpen={go('start')} />
          <PanelRow title={num(flows.other) ? 'Net additions' : 'Net deposits'} value={amount(flows.total)} onOpen={go('deposits')} />
          <PanelRow title="Investment gain" value={signed(gain.total)} onOpen={go('contributors')} />
          <PanelRow title={r.complete ? 'End value' : 'Priced end value'} value={amount(r.end)} />
        </ul>
        {breakdown}
        <button className="link" onClick={go('method')}>How return is calculated</button>
      </>
    case 'method':
      return <div className="space-y-4">
        <p>Investment gain is the change in value after allowing for deposits, withdrawals, corrections and changes in price coverage. Buying or selling moves value between cash and holdings. Dividends, interest and rewards count toward gain.</p>
        <p>Time-weighted return links the returns of the individual days. It measures performance independently of how much you added or withdrew. It is not annualized.</p>
        {r.return == null && <p className="note note-warn">No comparable return. A missing value or a day without a positive starting investment can prevent a comparison.</p>}
        <button className="link" onClick={go('coverage')}>See coverage</button>
      </div>
    case 'coverage': {
      const reportsOnly = reportsOnlyAccounts(r)
      return <>
        <p>Only the dates with overlapping records are compared. Holdings already in an account when its history starts are not gains. Accounts shared for reports only count in totals; their holdings are not listed.</p>
        <ul>{accounts.map(a => <PanelRow key={a.account_id} title={a.name} sub={a.records_from ? 'Records from ' + a.records_from : 'No history'} value={a.complete ? undefined : 'Partial'} />)}
          {reportsOnly.map(a => <PanelRow key={a.account_id} title={a.name} sub="Shared for reports only" value={a.complete ? undefined : 'Incomplete'} />)}
          {r.unpriced.map(u => <PanelRow key={u.asset_id} title={u.symbol} sub={u.priced_from ? 'First price on ' + u.priced_from : 'No price available'} />)}
        </ul>
      </>
    }
    case 'start':
      return <ul>{accounts.map(a => <PanelRow key={a.account_id} title={a.name} value={amount(a.start)} sub={a.records_from ? 'Records from ' + a.records_from : undefined} />)}
        <PanelRow title="Total" value={amount(r.start)} /></ul>
    case 'deposits':
      return <>
        <ul><PanelRow title="Deposits" value={amount(flows.deposits)} /><PanelRow title="Withdrawals" value={amount(flows.withdrawals)} />
          {num(flows.other) !== 0 && <PanelRow title="Coverage and adjustments" sub="Previously held assets, changes in price coverage and balance corrections" value={signed(flows.other)} />}
        </ul>
        {r.accounts.length > 1 && <p className="text-sm text-sub">Transfers between these accounts appear on both sides. Equal amounts cancel out in the total.</p>}
        <Activity view={view} kind="deposits" />
      </>
    case 'contributors':
      return <>{breakdown}<h3 className="mt-5 font-semibold">By holding</h3>
        <ul>{[...r.holdings].sort((a,b) => num(b.gain.total) - num(a.gain.total)).map(row => <PanelRow key={row.asset_id}
          title={row.symbol} icon={<HoldingIcon holding={row} />} value={row.value == null && num(row.quantity) ? 'No price' : signed(row.gain.total)}
          onOpen={go('holding', { asset: row.asset_id })} />)}</ul></>
    case 'allocation':
      return <ul>{groupsOf(r, by).map(g => <PanelRow key={g.id} title={g.name} value={amount(g.value)}
        onOpen={by === 'holding' ? go('holding', { asset: Number(g.id) }) : go('group', { group: by + ':' + g.id })} />)}</ul>
    case 'group': {
      const [axis, id] = (target.group ?? '').split(':')
      const account = axis === 'account' ? Number(id) : null
      return <>
        <h3 className="font-semibold">{account ? accountName(r, account) : groupsOf(r, 'class').find(g => g.id === id)?.name}</h3>
        <ul>{r.holdings.map(row => {
          const part = row.accounts.find(a => a.account_id === account)
          if (account ? !part : row.kind !== id) return null
          if (!num(part?.quantity ?? row.quantity)) return null
          return <PanelRow key={row.asset_id} title={row.symbol} value={amount(part ? part.value : row.value)}
            icon={<HoldingIcon holding={row} />} onOpen={go('holding', { asset: row.asset_id })} />
        })}</ul>
      </>
    }
    case 'holding':
      if (!h) return <>
        <p>No holding for this period.{r.limited_by.length > 0 && ` Accounts are compared from ${r.from}, when records overlap for ${r.limited_by.map(id => accountName(r, id)).join(', ')}.`}</p>
        <button className="link" onClick={go('coverage')}>See coverage</button>
      </>
      return <>
        <h3 className="font-semibold">{h.name} · {unitsText(h, splitVesting(h).owned)}</h3>
        <ul>
          <PanelRow title="Value" value={h.value == null ? 'Unavailable' : amount(h.value)} />
          <PanelRow title="Price" sub={h.price_as_of && <DateDisplay value={h.price_as_of} />} value={h.price != null ? <AmountDisplay amount={h.price} currency={currency} fractionDigits={priceDigits(h.price)} /> : 'No price'} />
          <PanelRow title="Period gain" value={signed(h.value == null && num(h.quantity) ? null : h.gain.total)} />
          <PanelRow title="Income" value={amount(incomeOf(h.gain))} onOpen={go('income', { asset: h.asset_id })} />
          {r.current && <><PanelRow title="Cost basis" value={amount(h.cost)} />
            <PanelRow title="Since bought" sub={h.cost == null ? 'Cost unavailable' : 'Value less cost basis'} value={signed(sinceBought(h))} /></>}
        </ul>
        {splitVesting(h).awards.length > 0 && <>
          <h3 className="mt-5 font-semibold">RSUs</h3>
          <p className="text-xs text-sub">Not in your portfolio value.</p>
          <ul>{splitVesting(h).awards.map(award => <PanelRow key={award.status} title={award.status} sub={unitsText(h, award.quantity)}
            value={award.value != null && <span className="text-sub">{amount(award.value)}</span>} />)}</ul>
          {h.vesting_reason && <p className="text-xs text-warn wrap-anywhere">{h.vesting_reason}</p>}
        </>}
        <h3 className="mt-5 font-semibold">Accounts</h3>
        <ul>{h.accounts.map(a => <PanelRow key={a.account_id} title={accountName(r, a.account_id)}
          sub={<>{unitsText(h, a.vested_quantity ?? a.quantity)} · Cost {amount(a.cost)}</>} value={amount(a.value)}
          to={scope === 'personal' ? '/accounts/' + a.account_id + '/holdings/' + h.asset_id : undefined} />)}</ul>
        {query.account_id && <DetailLink className="link" to={(scope === 'personal' ? '' : '/h') + '/investments?period=custom&from=' + r.from + '&to=' + r.to + '&panel=holding&asset=' + h.asset_id}>View {h.symbol} across accounts</DetailLink>}
        <h3 className="mt-5 font-semibold">Activity</h3>
        <Activity view={view} asset={h.asset_id} />
      </>
    case 'income': {
      const step = r.income.find(s => s.from === target.from)
      return <>
        {step && <p>{stepLabel(step)}</p>}
        {!h && <ul>{INCOME.map(i => <PanelRow key={i.part} title={i.label} value={amount((step ?? gain)[i.part])}
          current={target.kind === i.kind} onOpen={() => panels.change({ kind: target.kind === i.kind ? undefined : i.kind })} />)}</ul>}
        <Activity view={view} asset={h?.asset_id} kind={target.kind || 'income'} step={step} />
      </>
    }
    case 'activity':
      return <>
        <select aria-label="Activity type" className="btn mb-3" value={target.kind ?? ''} onChange={e => panels.change({ kind: e.target.value })}>
          <option value="">All activity</option>
          {['buy','sell','deposit','withdrawal','dividend','interest','reward','fee','split','adjustment','added','priced'].map(k => <option value={k} key={k}>{k[0].toUpperCase()+k.slice(1)}</option>)}
        </select>
        <Activity view={view} kind={target.kind} asset={target.asset} />
      </>
    case 'entry':
      return <Entry view={view} />
  }
}

function Entry({ view }: { view: PortfolioView }) {
  const { report: r, panels } = view
  const ref = panels.entry
  if (!ref || !selected(r).some(a => a.account_id === ref.account_id)) return <p>Open the entry again from Activity.</p>
  return <EntryOnDay view={view} date={ref.date} />
}

function EntryOnDay({ view, date }: { view: PortfolioView; date: string }) {
  const { scope, report: r, panels } = view
  const { currency } = r
  const ref = panels.entry!
  const { items, failed, retry, more } = useActivity(scope, { ...view.query, asset_id: ref.asset_id, kind: ref.kind, day: date })
  const e = items?.find(a => a.date === date && a.account_id === ref.account_id && a.asset_id === ref.asset_id && a.transaction_id === ref.transaction_id)
  if (!e && failed) return <button className="link" onClick={retry}>Couldn’t load this entry. Retry</button>
  if (!items) return <p role="status">Loading…</p>
  if (!e) return more ? <button className="link" onClick={more}>Show more from this day</button> : <p>This entry is no longer available.</p>
  return <>
    <h3 className="font-semibold">{entryTitle(e, currency)}</h3>
    <p className="my-2 wrap-anywhere">{e.label}</p>
    {e.value_estimated && e.value != null && <p className="note">No payment is recorded. This is the estimated value of the units on that date.</p>}
    <ul>
      <PanelRow title={accountName(r,e.account_id)} sub={e.date} value={<EntryValue entry={e} currency={currency} />} />
      <PanelRow title={e.symbol} value={e.quantity} onOpen={r.holdings.some(a => a.asset_id === e.asset_id) ? () => panels.open({ panel: 'holding', asset: e.asset_id, day: panels.current?.day }) : undefined} />
      {e.counter_symbol && <PanelRow title={e.counter_symbol} value={e.counter_quantity} />}
      {scope === 'personal' && e.transaction_id && <PanelRow title="Original transaction" to={'/transactions?transaction=' + e.transaction_id} />}
    </ul>
  </>
}

function Activity({ view, asset, kind, step }: { view: PortfolioView; asset?: number; kind?: string; step?: { from: string; to: string } }) {
  const { items, more, failed, retry } = useActivity(view.scope, { ...view.query, from: step?.from ?? view.query.from, to: step?.to ?? view.query.to, kind, asset_id: asset })
  return <>
    {items == null ? <p role="status">Loading…</p> : !failed && !items.length ? <p className="empty">No activity for this selection.</p>
      : <ul>{items.map((entry,i) => <EntryRow key={i} entry={entry} report={view.report} onOpen={() => view.panels.open({ panel: 'entry', day: view.panels.current?.day }, entry)} />)}</ul>}
    {failed && <button className="link" onClick={retry}>Couldn’t load activity. Retry</button>}
    {more && !failed && <button className="link" onClick={more}>Show more</button>}
  </>
}
