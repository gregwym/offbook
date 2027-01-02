import { Fragment, useEffect } from 'react'
import type { PortfolioQuery } from '../api/portfolio'
import { BackLink } from '../components/BackLink'
import { DateDisplay } from '../components/DateDisplay'
import { PageHeader } from '../components/PageHeader'
import { ScopeSwitch } from '../components/ScopeSwitch'
import { StaleNote } from '../components/StaleNote'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { PortfolioCard, type Metric } from '../components/investments/PortfolioCard'
import { AllocationCard } from '../components/investments/AllocationCard'
import { HoldingsCard, IncomeCard, ActivityCard } from '../components/investments/Cards'
import { PortfolioDetails } from '../components/investments/PortfolioDetails'
import { type GroupBy, GROUPS, accountName, spanLabel } from '../components/investments/view'
import { usePortfolio } from '../hooks/usePortfolio'
import { useBook } from '../hooks/useBook'
import { useKeptView } from '../hooks/useKeptView'
import { usePanels } from '../hooks/usePanels'
import { useOrigin } from '../lib/origin'
import { periodOf, readChoice, writeChoice } from '../lib/period'
import { todayISO } from '../lib/today'

export function InvestmentsPage() {
  const origin = useOrigin()
  const { scope } = useBook()
  const [params, setParams] = useKeptView('investments')
  const panels = usePanels()
  const choice = readChoice(params, 'month')
  const period = periodOf(choice, todayISO())
  // A scope switch drops the other book's account filter and open panel in the
  // address before the new book is read (ScopeSwitch, AppShell).
  const interval = params.get('interval')
  const query: PortfolioQuery = {
    interval: interval === 'day' || interval === 'week' || interval === 'month' || interval === 'quarter' ? interval : undefined,
    account_id: Number(params.get('account')) || undefined,
    from: choice.key === 'all' ? undefined : period.from, to: period.to,
  }
  const { report, loading, failed, answer, retry } = usePortfolio(scope, query)
  const by: GroupBy = GROUPS.find((g) => g.value === params.get('by'))?.value ?? 'class'
  const metric: Metric = params.get('metric') === 'return' ? 'return' : 'value'
  const choose = (name: 'by' | 'metric', value: string, usual: string) => setParams((now) => {
    const next = new URLSearchParams(now)
    if (value === usual) next.delete(name)
    else next.set(name, value)
    return next
  })
  const update = (next: URLSearchParams) => {
    next.delete('pin')
    next.delete('interval')
    setParams(() => next)
  }
  const first = report?.from ?? report?.accounts.flatMap(a => a.records_from ? [a.records_from] : []).sort()[0]
  const view = report && { scope, report, query: { ...query, from: report.from }, panels }
  const accounts = report?.accounts ?? []
  // An account that is no longer listed, such as a hidden one, narrows nothing.
  const lapsed = !loading && !!report && query.account_id != null && !accounts.some(a => a.account_id === query.account_id)
  useEffect(() => {
    if (!lapsed) return
    setParams((now) => {
      const next = new URLSearchParams(now)
      next.delete('account')
      return next
    })
  }, [lapsed, setParams])
  return <>
    {origin && <BackLink label={origin.label} to={origin.path} />}
    <PageHeader
      title="Investments"
      sub={report?.points.length ? spanLabel(report) : undefined}
      time={<PeriodPicker name="Investment period" choice={choice} period={periodOf(choice, todayISO(), first)} start={first}
        onChange={next => update(writeChoice(params, next, 'month'))} />}
      scope={<ScopeSwitch />}
    >
      {(!!accounts.length || query.account_id != null) && <select aria-label="Investment account" className="btn max-w-full truncate" value={query.account_id ?? ''} onChange={e => {
        const next = new URLSearchParams(params)
        if (e.target.value) next.set('account', e.target.value)
        else next.delete('account')
        update(next)
      }}>
        <option value="">All accounts</option>
        {accounts.map(a => <option key={a.account_id} value={a.account_id}>{a.name}</option>)}
      </select>}
    </PageHeader>
    <StaleNote answers={[answer]} retry={retry} />
    {failed ? <p role="alert" className="note note-warn">Couldn’t load investments. <button className="link" onClick={retry}>Retry</button></p>
      : !report || !view ? <p role="status">Loading investments…</p>
      : !report.accounts.length ? <p className="card card-pad">No investment or crypto accounts yet.</p>
      : <div aria-busy={loading} className="grid min-w-0 gap-4 aria-busy:pointer-events-none aria-busy:opacity-60">
        {!report.points.length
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
            {(report.joined.length > 0 || !report.complete) && <button className={'note text-left' + (report.complete ? '' : ' note-warn')} onClick={() => panels.open({ panel: 'coverage' })}>
              {report.joined.map(j => <Fragment key={j.account_id}>{accountName(report, j.account_id)} counts from <DateDisplay value={j.from} />, when its records start. </Fragment>)}
              {!report.complete && 'Partial. Some holdings or prices are missing. '}<span className="link">See coverage</span>
            </button>}
            <div className="grid min-w-0 gap-4 lg:grid-cols-[minmax(0,1.65fr)_minmax(0,1fr)]">
              <PortfolioCard key={[scope, report.from,report.to,report.interval,query.account_id,metric,params.get('pin')].join()} view={view} metric={metric} onMetric={(next) => choose('metric', next, 'value')} />
              <AllocationCard view={view} by={by} onBy={(next) => choose('by', next, 'class')} />
            </div>
            <HoldingsCard view={view} />
            <div className="grid min-w-0 gap-4 md:grid-cols-2">
              <IncomeCard view={view} />
              <ActivityCard view={view} />
            </div>
            {panels.current && <PortfolioDetails view={view} by={by} />}
          </>}
      </div>}
  </>
}
