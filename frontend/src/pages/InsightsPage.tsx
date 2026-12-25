import { type ReactNode, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { Wallet } from 'lucide-react'
import { usePeriodReport } from '../hooks/usePeriodReport'
import { type InsightsData, useScopedInsights } from '../hooks/useScopedInsights'
import { type PeriodChoice, periodOf, readChoice, writeChoice } from '../lib/period'
import { todayISO } from '../lib/today'
import { DateDisplay } from '../components/DateDisplay'
import { PageHeader } from '../components/PageHeader'
import { AccountsCard } from '../components/insights/AccountsCard'
import { AllocationCard, AllocationDetail } from '../components/insights/AllocationCard'
import { CashFlowCard, CashFlowDetail } from '../components/insights/CashFlowCard'
import { NetWorthCard, NetWorthDetail } from '../components/insights/NetWorthCard'
import { PeriodPicker } from '../components/insights/PeriodPicker'
import { BudgetsCard, GoalsCard } from '../components/insights/PlanCards'
import { RecurringCard, RecurringDetail, UpcomingDetail } from '../components/insights/RecurringCard'
import { RefreshPricesButton } from '../components/insights/RefreshPricesButton'
import { SpendingCard, SpendingDetail } from '../components/insights/SpendingCard'
import { CompareDetail, Summary } from '../components/insights/Summary'
import { type PeriodView, SPENDING_VIEWS, type SpendingView } from '../components/insights/view'

export function InsightsPage() {
  const result = useScopedInsights()
  const [params, setParams] = useSearchParams()
  const choice = readChoice(params)
  const loaded = result.state === 'ready' ? result.data : null
  const chosen = periodOf(choice, todayISO(), loaded?.history_from)
  // Only all time needs to know where the history starts.
  const known = result.ready && (choice.key !== 'all' || loaded != null)
  const { report, loading, retry } = usePeriodReport(result.scope, known ? chosen : null, result.version)
  const [historyIncomplete, setHistoryIncomplete] = useState(false)

  if (result.householdMissing) {
    return (
      <div className="card empty">
        <Wallet size={28} className="mx-auto mb-2 text-soft" />
        <h1 className="card-title">No household yet</h1>
        <p className="mt-1">Use the book switcher to create or join a household.</p>
      </div>
    )
  }

  const needsPrices = result.state === 'ready' && hasPriceableAssets(result.data)
  // The trend can be complete while the refresh still reports missing days.
  const needsHistory = result.state === 'ready' && result.data.scope === 'personal' &&
    !isFreshSignup(result.data) && (historyIncomplete || (report?.net_worth ?? []).some((p) => !p.complete))

  const pick = (next: PeriodChoice) => setParams((now) => writeChoice(now, next), { replace: true })
  const picker = <PeriodPicker choice={choice} period={chosen} start={loaded?.history_from} onChange={pick} />
  const view = { period: report?.period ?? chosen, report, loading, retry }
  const started = loaded != null && !isFreshSignup(loaded)

  return (
    <>
      {/* A phone names these days in the picker only, except the ones picked by hand. */}
      <PageHeader title="Insights" sub={started && <span className={choice.key === 'custom' ? undefined : 'max-md:hidden'}>{chosen.label}</span>}>
        {started && picker}
        {(needsPrices || needsHistory) && (
          <RefreshPricesButton onRefreshed={(incomplete) => {
            setHistoryIncomplete(incomplete)
            result.reload()
          }} />
        )}
      </PageHeader>

      {result.state === 'loading' && <div className="card empty">Loading…</div>}
      {result.state === 'error' && <div className="note note-error">{result.error}</div>}
      {loaded && (started ? <Cards data={loaded} view={view} picker={picker} reload={result.reload} /> : <FreshSignupEmpty />)}
    </>
  )
}

const DETAILS = ['net-worth', 'cash-flow', 'spending', 'allocation', 'recurring', 'compare', 'upcoming'] as const
type Detail = (typeof DETAILS)[number]

function Cards({ data, view, picker, reload }: { data: InsightsData; view: PeriodView; picker: ReactNode; reload: () => void }) {
  // What is open is kept in the address, so the way back from a page behind it
  // finds it open.
  const [params, setParams] = useSearchParams()
  const write = (changes: Record<string, string | undefined>) => setParams((now) => {
    const next = new URLSearchParams(now)
    for (const [name, value] of Object.entries(changes)) {
      if (value) next.set(name, value)
      else next.delete(name)
    }
    return next
  }, { replace: true })
  const detail = DETAILS.find((d) => d === params.get('detail'))
  const open = (detail: Detail, day?: string) => write({ detail, day })
  const close = () => write({ detail: undefined, day: undefined, category: undefined })
  const tab = SPENDING_VIEWS.find((v) => v.value === params.get('spending'))?.value ?? 'categories'
  const spending = { data, view, tab, onTab: (next: SpendingView) => write({ spending: next === 'categories' ? undefined : next }) }
  return (
    <>
      <div className="grid gap-3 md:gap-4 lg:gap-5">
        <Summary data={data} view={view} onCompare={(id) => write({ detail: 'compare', category: String(id ?? 'none') })} onUpcoming={() => open('upcoming')} />
        {/* A short phone shows both figures first, then what stands out. */}
        <div className="grid gap-3 *:min-w-0 short:contents short:*:nth-[-n+2]:order-first md:gap-4 md:grid-cols-[minmax(0,11fr)_minmax(0,9fr)] lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)] lg:gap-5">
          <NetWorthCard data={data} view={view} onOpen={(day) => open('net-worth', day)} />
          <CashFlowCard data={data} view={view} onOpen={() => open('cash-flow')} />
          <SpendingCard {...spending} onOpen={() => open('spending')} />
          <BudgetsCard data={data} view={view} />
        </div>
        <div className="mt-2 flex items-baseline justify-between gap-3">
          <h2 className="text-xl font-semibold tracking-[-0.03em]">Today</h2>
          <span className="text-xs text-sub"><DateDisplay value={todayISO()} hideYearWhenCurrent={false} /></span>
        </div>
        <div className="grid gap-3 *:min-w-0 md:gap-4 md:grid-cols-2 md:max-lg:*:last:col-span-2 lg:grid-cols-3 lg:gap-5">
          <AllocationCard data={data} onOpen={() => open('allocation')} />
          <RecurringCard data={data} retry={reload} onOpen={() => open('recurring')} />
          <GoalsCard data={data} />
        </div>
        <AccountsCard data={data} />
      </div>
      {detail === 'net-worth' && <NetWorthDetail data={data} view={view} picker={picker} at={params.get('day') ?? undefined} onClose={close} />}
      {detail === 'cash-flow' && <CashFlowDetail data={data} view={view} picker={picker} onClose={close} />}
      {detail === 'spending' && <SpendingDetail {...spending} picker={picker} onClose={close} />}
      {detail === 'allocation' && <AllocationDetail data={data} view={view} onClose={close} />}
      {detail === 'compare' && <CompareDetail data={data} view={view} categoryID={Number(params.get('category')) || null} onClose={close} />}
      {detail === 'upcoming' && <UpcomingDetail data={data} onClose={close} />}
      {detail === 'recurring' && <RecurringDetail data={data} onClose={close} />}
    </>
  )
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
