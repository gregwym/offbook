import { type ReactNode, useState } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router-dom'
import { Wallet } from 'lucide-react'
import { useCategoryViewKey } from '../hooks/useCategoryGroups'
import { useKeptView } from '../hooks/useKeptView'
import { usePeriodReport } from '../hooks/usePeriodReport'
import { type InsightsData, useScopedInsights } from '../hooks/useScopedInsights'
import { periodOf, readChoice, writeChoice } from '../lib/period'
import { todayISO } from '../lib/today'
import { DateDisplay } from '../components/DateDisplay'
import { PageHeader } from '../components/PageHeader'
import { StaleNote } from '../components/StaleNote'
import { AccountsCard } from '../components/insights/AccountsCard'
import { AllocationCard, AllocationDetail } from '../components/insights/AllocationCard'
import { CashFlowCard } from '../components/insights/CashFlowCard'
import { NetWorthCard, NetWorthDetail } from '../components/insights/NetWorthCard'
import { AfterTaxDetail } from '../components/insights/AfterTaxDetail'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { BudgetsCard, GoalsCard } from '../components/insights/PlanCards'
import { RecurringCard, RecurringDetail, UpcomingDetail } from '../components/insights/RecurringCard'
import { RefreshPricesButton } from '../components/insights/RefreshPricesButton'
import { SpendingCard } from '../components/insights/SpendingCard'
import { CompareDetail, Summary } from '../components/insights/Summary'
import { type PeriodView, SPENDING_VIEWS, whileLoading } from '../components/insights/view'

export function InsightsPage() {
  const result = useScopedInsights()
  const [params, setParams] = useKeptView(result.scope, 'insights')
  const choice = readChoice(params)
  const loaded = result.state === 'ready' ? result.data : null
  const chosen = periodOf(choice, todayISO(), loaded?.history_from)
  // The light history read brings where the ledger and flows start, so even
  // all time knows its days before the slow summary arrives.
  const known = result.ready && loaded != null
  const period = usePeriodReport(result.scope, known ? chosen : null)
  const { report, loading, complete: periodComplete } = period
  const [historyIncomplete, setHistoryIncomplete] = useState(false)
  const viewKey = useCategoryViewKey(result.scope)
  // What stands out needs the fixed charges, this and the compared period's
  // spending and budgets. Wait for those fast parts before the first cards
  // show, never for the slow summary or net-worth trend (#1294).
  const factsInputs = report != null && report.flow !== undefined && report.categories !== undefined &&
    report.before !== undefined && report.budgets !== undefined
  const showCards = loaded != null && !isFreshSignup(loaded) && loaded.recurring !== null && factsInputs

  if (result.householdMissing) {
    return (
      <div className="card empty">
        <Wallet size={28} className="mx-auto mb-2 text-soft" />
        <h1 className="card-title">No household yet</h1>
        <p className="mt-1">Use the book switcher to create or join a household.</p>
      </div>
    )
  }

  const needsPrices = result.state === 'ready' && result.data.summaryReady && hasPriceableAssets(result.data)
  // The trend can be complete while the refresh still reports missing days.
  const needsHistory = result.state === 'ready' && result.data.summaryReady && result.data.scope === 'personal' &&
    !isFreshSignup(result.data) && (historyIncomplete || (report?.net_worth ?? []).some((p) => !p.complete))

  const picker = <PeriodPicker choice={choice} period={chosen} start={loaded?.history_from} onChange={(next) => setParams((now) => writeChoice(now, next))} />
  const reload = () => {
    result.reload()
    period.reload()
  }
  const view: PeriodView = { period: report?.period ?? chosen, choice, report, loading, retry: period.reload, reload }
  const started = loaded != null && !isFreshSignup(loaded)
  // The days on screen. Where they do not fit on one line, each date stays whole.
  const days = view.period.label.replace(/(?<!–) /g, '\u00a0')

  // Cards arrive one by one and their heights change as they do; keepScroll
  // holds a restored place until the last one is in.
  const filling = result.state === 'loading' ||
    (result.state === 'ready' && !(result.data.summaryReady && result.data.recurring !== null && periodComplete))
  return (
    <div data-filling={filling || undefined}>
      {/* The header stays in view while the cards it sets the days of do. */}
      <div>
        <PageHeader title="Insights" pinned={started} sub={started && <span className={whileLoading(view)}>{days}</span>}>
          {started && picker}
          {(needsPrices || needsHistory) && (
            <RefreshPricesButton onRefreshed={(incomplete) => {
              setHistoryIncomplete(incomplete)
              reload()
            }} />
          )}
        </PageHeader>
        {!loading && <StaleNote answers={[...result.answers, ...period.answers]} retry={reload} />}
        {(result.state === 'loading' || (started && !showCards)) && <div className="card empty">Loading…</div>}
        {result.state === 'error' && <div className="note note-error">{result.error}</div>}
        {loaded && (started ? (showCards ? <PeriodCards data={loaded} view={view} viewKey={viewKey} params={params} setParams={setParams} /> : null) : <FreshSignupEmpty />)}
      </div>
      {showCards && <TodayCards data={loaded} reload={reload} />}
      {showCards && <Details data={loaded} view={view} picker={picker} reload={reload} />}
    </div>
  )
}

const DETAILS = ['net-worth', 'after-tax', 'allocation', 'recurring', 'compare', 'upcoming'] as const
type Detail = (typeof DETAILS)[number]

// What is open is kept in the address, so the way back from a page behind it
// finds it open.
function useOpened() {
  const [params, setParams] = useSearchParams()
  const { state } = useLocation()
  const write = (changes: Record<string, string | undefined>) => setParams((now) => {
    const next = new URLSearchParams(now)
    for (const [name, value] of Object.entries(changes)) {
      if (value) next.set(name, value)
      else next.delete(name)
    }
    return next
  }, { replace: true, state })
  return {
    params,
    write,
    open: (detail: Detail, day?: string) => write({ detail, day }),
  }
}

function PeriodCards({ data, view, viewKey, params, setParams }: {
  data: InsightsData
  view: PeriodView
  viewKey: string
  params: URLSearchParams
  setParams: ReturnType<typeof useKeptView>[1]
}) {
  const { write, open } = useOpened()
  const tab = SPENDING_VIEWS.find((v) => v.value === params.get('spending'))?.value ?? 'categories'
  const set = (name: string, value: string | null) => setParams((now) => {
    const to = new URLSearchParams(now)
    if (value) to.set(name, value)
    else to.delete(name)
    return to
  })
  return (
    <div className="grid gap-3 md:gap-4 lg:gap-5">
      <Summary data={data} view={view} onCompare={(id) => write({ detail: 'compare', category: String(id ?? 'none') })} onUpcoming={() => open('upcoming')} />
      {/* A short phone shows both figures first, then what stands out. */}
      <div className="grid gap-3 *:min-w-0 short:contents short:*:nth-[-n+2]:order-first md:gap-4 md:grid-cols-[minmax(0,11fr)_minmax(0,9fr)] lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)] lg:gap-5">
        <NetWorthCard data={data} view={view} onOpen={(day) => open('net-worth', day)} onOpenAfterTax={() => open('after-tax')} />
        <CashFlowCard data={data} view={view} />
        <SpendingCard
          data={data} view={view} viewKey={viewKey}
          tab={tab} onTab={(next) => set('spending', next === 'categories' ? null : next)}
          every={params.get('changes') === 'all'} onEvery={(every) => set('changes', every ? 'all' : null)}
        />
        <BudgetsCard data={data} view={view} />
      </div>
    </div>
  )
}

function TodayCards({ data, reload }: { data: InsightsData; reload: () => void }) {
  const { open } = useOpened()
  return (
    <div className="mt-5 grid gap-3 md:mt-6 md:gap-4 lg:mt-7 lg:gap-5">
      <div className="flex items-center gap-4">
        <h2 className="text-xl font-semibold tracking-[-0.03em]">Today</h2>
        <span className="h-px flex-1 bg-line" />
        <span className="text-xs text-sub"><DateDisplay value={todayISO()} hideYearWhenCurrent={false} /></span>
      </div>
      <div className="grid gap-3 *:min-w-0 md:gap-4 md:grid-cols-2 md:max-lg:*:last:col-span-2 lg:grid-cols-3 lg:gap-5">
        <AllocationCard data={data} onOpen={() => open('allocation')} />
        <RecurringCard data={data} reload={reload} onOpen={() => open('recurring')} />
        <GoalsCard data={data} />
      </div>
      <AccountsCard data={data} />
    </div>
  )
}

function Details({ data, view, picker, reload }: { data: InsightsData; view: PeriodView; picker: ReactNode; reload: () => void }) {
  const { params, write } = useOpened()
  const close = () => write({ detail: undefined, day: undefined, category: undefined })
  switch (DETAILS.find((d) => d === params.get('detail'))) {
    case 'net-worth': return <NetWorthDetail data={data} view={view} picker={picker} at={params.get('day') ?? undefined} onClose={close} />
    case 'after-tax': return <AfterTaxDetail data={data} view={view} onClose={close} onSaved={reload} />
    case 'allocation': return <AllocationDetail data={data} view={view} onClose={close} />
    case 'compare': return <CompareDetail data={data} view={view} categoryID={Number(params.get('category')) || null} onClose={close} />
    case 'upcoming': return <UpcomingDetail data={data} reload={reload} onClose={close} />
    case 'recurring': return <RecurringDetail data={data} reload={reload} onClose={close} />
  }
}

// hasPriceableAssets is true when the scope holds something a price or an
// exchange rate values: a non-cash asset class, an account in another
// currency than the headline, or a headline already flagged partial.
function hasPriceableAssets(data: InsightsData): boolean {
  if (isFreshSignup(data)) return false
  if (!data.net_worth_complete) return true
  if (data.allocation.some((r) => r.kind !== 'fiat')) return true
  const currencies = new Set(data.accounts.map((a) => a.currency.toUpperCase()))
  const base = data.net_worth_currency?.toUpperCase()
  return base ? [...currencies].some((c) => c !== base) : currencies.size > 1
}

function isFreshSignup(data: InsightsData): boolean {
  return data.scope === 'personal' && data.accounts.length === 0
}

function FreshSignupEmpty() {
  return (
    <div className="card empty">
      <Wallet size={32} className="mx-auto text-soft mb-3" />
      <h2 className="card-title">Add your first account</h2>
      <p className="mt-1">
        Connect a bank or add one manually.
      </p>
      <Link
        to="/accounts/add"
        className="btn btn-primary mt-6"
      >
        Add your first account →
      </Link>
    </div>
  )
}
