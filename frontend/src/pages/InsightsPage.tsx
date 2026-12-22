import { useState } from 'react'
import { Link } from 'react-router-dom'
import { Wallet } from 'lucide-react'
import { rangeLabel } from '../lib/month'
import { SetPriceModal } from '../components/SetPriceModal'
import { type InsightsData, useScopedInsights } from '../hooks/useScopedInsights'
import { AllocationBand, type PriceTarget, type SetPriceHandler } from '../components/insights/AllocationBand'
import { RefreshPricesButton } from '../components/insights/RefreshPricesButton'
import { NetWorthBand, type TrendRangeProps } from '../components/insights/NetWorthBand'
import { SpendingBand } from '../components/insights/SpendingBand'
import { BudgetsGoalsBand } from '../components/insights/BudgetsGoalsBand'
import { AccountsBand } from '../components/insights/AccountsBand'

export function InsightsPage() {
  const result = useScopedInsights()
  const [historyIncomplete, setHistoryIncomplete] = useState(false)
  // true opens a blank Set price; an asset pre-fills it (#599).
  const [settingPrice, setSettingPrice] = useState<false | true | PriceTarget>(false)

  if (result.householdMissing) {
    return (
      <div className="rounded-lg border border-gray-200 bg-surface p-8 text-center">
        <Wallet size={28} className="mx-auto text-gray-300 mb-2" />
        <h1 className="text-base font-medium text-gray-900">No household yet</h1>
        <p className="text-sm text-gray-500 mt-1">
          Use the scope switcher in the sidebar to create or join a household.
        </p>
      </div>
    )
  }

  const showSetPrice = result.state === 'ready' && hasPriceableAssets(result.data)
  // Month-end totals can be complete while the refresh still reports missing days.
  const needsHistory = result.state === 'ready' && result.data.scope === 'personal' &&
    !isFreshSignup(result.data) && (historyIncomplete || result.data.net_worth_trend.some((p) => !p.complete))

  return (
    <div className="space-y-6">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between sm:gap-4">
        <div>
          <h1 className="text-2xl font-semibold text-gray-900">Insights</h1>
        </div>
        {(showSetPrice || needsHistory) && (
          <div className="flex shrink-0 flex-wrap items-start gap-2">
            {showSetPrice && (
              <button
                type="button"
                onClick={() => setSettingPrice(true)}
                title="Set a price yourself for an asset no provider covers — a private fund, obscure ticker, or collectible."
                className="inline-flex items-center gap-1.5 rounded-md border border-gray-300 bg-surface px-3 py-1.5 text-sm text-gray-700 hover:bg-gray-50"
              >
                Set price
              </button>
            )}
            <RefreshPricesButton onRefreshed={(incomplete) => {
              setHistoryIncomplete(incomplete)
              result.reload()
            }} />
          </div>
        )}
      </div>

      {result.state === 'loading' && (
        <div className="rounded-lg border border-gray-200 bg-surface px-5 py-8 text-center text-sm text-gray-400">
          Loading…
        </div>
      )}

      {result.state === 'error' && (
        <div className="rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          {result.error}
        </div>
      )}

      {result.state === 'ready' && (
        <InsightsBody
          data={result.data}
          onSetPrice={(target) => setSettingPrice(target ?? true)}
          trendMonths={result.trendMonths}
          trendLoading={result.trendLoading}
          trendError={result.trendError}
          onTrendMonths={result.setTrendMonths}
        />
      )}

      {settingPrice && (
        <SetPriceModal
          initial={settingPrice === true ? undefined : settingPrice}
          onClose={() => setSettingPrice(false)}
          onSet={result.reload}
        />
      )}
    </div>
  )
}

function InsightsBody({
  data,
  onSetPrice,
  ...range
}: { data: InsightsData; onSetPrice: SetPriceHandler } & TrendRangeProps) {
  // Personal fresh-signup state: no accounts at all → single primary CTA
  // per v6 §02 A2, instead of five empty bands. Household scope keeps its
  // existing "share an account" empty state on the AccountsBand.
  if (isFreshSignup(data)) {
    return <FreshSignupEmpty />
  }

  return (
    <>
      <NetWorthBand data={data} onSetPrice={onSetPrice} {...range} />
      <AllocationBand data={data} onSetPrice={onSetPrice} />
      <SpendingBand data={data} />
      <BudgetsGoalsBand data={data} />
      <AccountsBand data={data} />
      <p className="text-xs text-gray-400">
        This period: {rangeLabel(data.period.from, data.period.to)}
      </p>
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
    <div className="rounded-lg border border-dashed border-gray-300 bg-surface p-10 text-center">
      <Wallet size={32} className="mx-auto text-gray-300 mb-3" />
      <h2 className="text-lg font-medium text-gray-900">Add your first account</h2>
      <p className="mt-1 text-sm text-gray-500">
        Connect a bank or add one manually.
      </p>
      <Link
        to="/accounts/add"
        className="mt-6 inline-flex items-center gap-2 rounded-md bg-indigo-600 px-4 py-2 text-sm font-medium text-white hover:bg-indigo-700"
      >
        Add your first account →
      </Link>
    </div>
  )
}
