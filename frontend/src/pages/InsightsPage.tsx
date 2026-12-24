import { type ReactNode, useState } from 'react'
import { Link } from 'react-router-dom'
import { Wallet } from 'lucide-react'
import { type InsightsData, useScopedInsights } from '../hooks/useScopedInsights'
import { PageHeader } from '../components/PageHeader'
import { AccountsCard } from '../components/insights/AccountsCard'
import { AllocationCard, AllocationDetail } from '../components/insights/AllocationCard'
import { CashFlowCard, CashFlowDetail } from '../components/insights/CashFlowCard'
import { NetWorthCard, NetWorthDetail, type TrendRangeProps } from '../components/insights/NetWorthCard'
import { BudgetsCard, GoalsCard } from '../components/insights/PlanCards'
import { RecurringCard, RecurringDetail } from '../components/insights/RecurringCard'
import { RefreshPricesButton } from '../components/insights/RefreshPricesButton'
import { SpendingCard, SpendingDetail, type SpendingView } from '../components/insights/SpendingCard'
import { useMonthView } from '../components/insights/useMonthView'

export function InsightsPage() {
  const result = useScopedInsights()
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
    !isFreshSignup(result.data) && (historyIncomplete || result.data.net_worth_trend.some((p) => !p.complete))

  return (
    <>
      <PageHeader title="Insights">
        {(needsPrices || needsHistory) && (
          <RefreshPricesButton onRefreshed={(incomplete) => {
            setHistoryIncomplete(incomplete)
            result.reload()
          }} />
        )}
      </PageHeader>

      {result.state === 'loading' && <div className="card empty">Loading…</div>}
      {result.state === 'error' && <div className="note note-error">{result.error}</div>}
      {result.state === 'ready' && (isFreshSignup(result.data) ? <FreshSignupEmpty /> : (
        <Cards
          data={result.data}
          trendMonths={result.trendMonths}
          trendLoading={result.trendLoading}
          trendError={result.trendError}
          onTrendMonths={result.setTrendMonths}
        />
      ))}
    </>
  )
}

type Detail = 'net-worth' | 'cash-flow' | 'spending' | 'allocation' | 'recurring'

function Cards({ data, ...range }: { data: InsightsData } & TrendRangeProps) {
  const view = useMonthView(data)
  const [tab, setTab] = useState<SpendingView>('categories')
  const [detail, setDetail] = useState<Detail | null>(null)
  const [day, setDay] = useState<string>()
  const close = () => setDetail(null)
  const spending = { data, view, tab, onTab: setTab }
  return (
    <>
      <div className="grid gap-4 md:grid-cols-6 lg:grid-cols-12 lg:gap-5">
        <Cell at="md:col-span-6 lg:col-span-7"><NetWorthCard data={data} {...range} onOpen={(date) => { setDay(date); setDetail('net-worth') }} /></Cell>
        <Cell at="md:col-span-6 lg:col-span-5"><CashFlowCard data={data} view={view} onOpen={() => setDetail('cash-flow')} /></Cell>
        <Cell at="md:col-span-6 lg:col-span-7"><SpendingCard {...spending} onOpen={() => setDetail('spending')} /></Cell>
        <Cell at="md:col-span-3 lg:col-span-5"><BudgetsCard data={data} /></Cell>
        <Cell at="md:col-span-3 lg:col-span-4"><AllocationCard data={data} onOpen={() => setDetail('allocation')} /></Cell>
        <Cell at="md:col-span-3 lg:col-span-4"><RecurringCard data={data} onOpen={() => setDetail('recurring')} /></Cell>
        <Cell at="md:col-span-3 lg:col-span-4"><GoalsCard data={data} /></Cell>
        <Cell at="md:col-span-6 lg:col-span-12"><AccountsCard data={data} /></Cell>
      </div>
      {detail === 'net-worth' && <NetWorthDetail data={data} at={day} {...range} onClose={close} />}
      {detail === 'cash-flow' && <CashFlowDetail data={data} view={view} onClose={close} />}
      {detail === 'spending' && <SpendingDetail {...spending} onClose={close} />}
      {detail === 'allocation' && <AllocationDetail data={data} onClose={close} />}
      {detail === 'recurring' && <RecurringDetail data={data} onClose={close} />}
    </>
  )
}

// Cell places a card; cards in a row are equally tall.
function Cell({ at, children }: { at: string; children: ReactNode }) {
  return <div className={`grid min-w-0 ${at}`}>{children}</div>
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
