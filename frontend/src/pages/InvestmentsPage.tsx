import { useEffect, useState } from 'react'
import { useLocation, useSearchParams } from 'react-router-dom'
import type { PortfolioQuery } from '../api/portfolio'
import { BackLink } from '../components/BackLink'
import { AmountDisplay } from '../components/AmountDisplay'
import { PageHeader } from '../components/PageHeader'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { PortfolioCard, type Metric } from '../components/investments/PortfolioCard'
import { AllocationCard } from '../components/investments/AllocationCard'
import { HoldingsCard, IncomeCard, ActivityCard } from '../components/investments/Cards'
import { PortfolioDetails } from '../components/investments/PortfolioDetails'
import { type GroupBy, accountName, selected, spanLabel } from '../components/investments/view'
import { usePortfolio } from '../hooks/usePortfolio'
import { usePanels } from '../hooks/usePanels'
import { bookForPath } from '../lib/bookRoutes'
import { useOrigin } from '../lib/origin'
import { periodOf, readChoice, writeChoice } from '../lib/period'
import { todayISO } from '../lib/today'

export function InvestmentsPage() {
  const location = useLocation()
  const origin = useOrigin()
  const scope = bookForPath(location.pathname)
  const [params, setParams] = useSearchParams()
  const panels = usePanels()
  const choice = readChoice(params, '1y')
  const period = periodOf(choice, todayISO())
  const interval = params.get('interval')
  const query: PortfolioQuery = {
    interval: interval === 'day' || interval === 'week' || interval === 'month' || interval === 'quarter' ? interval : undefined,
    account_id: Number(params.get('account')) || undefined,
    from: choice.key === 'all' ? undefined : period.from, to: period.to,
  }
  const { report, loading, failed, retry } = usePortfolio(scope, query)
  const [by, setBy] = useState<GroupBy>('class')
  const [metric, setMetric] = useState<Metric>('value')
  const update = (next: URLSearchParams) => {
    next.delete('pin')
    next.delete('interval')
    setParams(next, { replace: true, state: location.state })
  }
  const first = report?.accounts.flatMap(a => a.records_from ? [a.records_from] : []).sort()[0]
  const view = report && { scope, report, query: { ...query, from: report.from }, panels }
  const detailed = report?.accounts.filter(a => a.visibility !== 'balance_only') ?? []
  // An account that is no longer listed, such as a hidden one, narrows nothing.
  const lapsed = !loading && !!report && query.account_id != null && !detailed.some(a => a.account_id === query.account_id)
  useEffect(() => {
    if (!lapsed) return
    const next = new URLSearchParams(params)
    next.delete('account')
    setParams(next, { replace: true, state: location.state })
  }, [lapsed, params, setParams, location.state])
  return <>
    {origin && <BackLink label={origin.label} to={origin.path} />}
    <PageHeader title="Investments" sub={report?.points.length ? spanLabel(report) : undefined}>
      {(!!detailed.length || query.account_id != null) && <select aria-label="Investment account" className="btn max-w-full truncate" value={query.account_id ?? ''} onChange={e => {
        const next = new URLSearchParams(params)
        if (e.target.value) next.set('account', e.target.value)
        else next.delete('account')
        update(next)
      }}>
        <option value="">All accounts</option>
        {detailed.map(a => <option key={a.account_id} value={a.account_id}>{a.name}</option>)}
      </select>}
      <PeriodPicker name="Investment period" choice={choice} period={periodOf(choice, todayISO(), first)} start={first}
        onChange={next => update(writeChoice(params, next, '1y'))} />
    </PageHeader>
    {failed ? <p role="alert" className="note note-warn">Couldn’t load investments. <button className="link" onClick={retry}>Retry</button></p>
      : !report || !view ? <p role="status">Loading investments…</p>
      : !report.accounts.length ? <p className="card card-pad">No investment or crypto accounts yet.</p>
      : <div aria-busy={loading} className="grid min-w-0 gap-4 aria-busy:pointer-events-none aria-busy:opacity-60">
        {report.shared && <section className="card card-pad">
          <h2 className="text-sm text-sub">Household investments today{!report.shared.complete && ' · Partial'}</h2>
          <p className="text-2xl font-semibold"><AmountDisplay amount={report.shared.value} currency={report.currency} /></p>
          <p className="text-sm text-sub">Balance only · {report.accounts.filter(a => a.visibility === 'balance_only').map(a => a.name).join(', ')}. Holdings and returns below cover only accounts sharing transactions.</p>
        </section>}
        {selected(report).length > 0 && (!report.points.length
          ? <>
            <p className="card card-pad">
              {report.from > report.to
                ? <>Investment history for this selection starts on {report.from}. Choose a later date. </>
                : 'No investment history for this selection. '}
              <button type="button" className="link" onClick={() => panels.open({ panel: 'coverage' })}>See coverage</button>
            </p>
            {panels.current?.panel === 'coverage' && <PortfolioDetails view={view} by={by} />}
          </>
          : <>
            {(report.limited_by.length > 0 || !report.complete) && <button className="note note-warn text-left" onClick={() => panels.open({ panel: 'coverage' })}>
              {report.limited_by.length > 0 && <>Comparing from {report.from}, when records overlap for {report.limited_by.map(id => accountName(report, id)).join(', ')}. </>}
              {!report.complete && 'Partial. Some holdings or prices are missing. '}<span className="link">See coverage</span>
            </button>}
            <div className="grid min-w-0 gap-4 lg:grid-cols-[minmax(0,1.65fr)_minmax(0,1fr)]">
              <PortfolioCard key={[report.from,report.to,report.interval,query.account_id,metric,params.get('pin')].join()} view={view} metric={metric} onMetric={setMetric} />
              <AllocationCard view={view} by={by} onBy={setBy} />
            </div>
            <HoldingsCard view={view} />
            <div className="grid min-w-0 gap-4 md:grid-cols-2">
              <IncomeCard view={view} />
              <ActivityCard view={view} />
            </div>
            {panels.current && <PortfolioDetails view={view} by={by} />}
          </>)}
      </div>}
  </>
}
