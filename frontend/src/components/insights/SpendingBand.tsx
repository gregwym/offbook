import { useState } from 'react'
import { Link } from 'react-router-dom'
import { TrendingUp } from 'lucide-react'
import { spendingHref } from '../../lib/spendingLink'
import { usePastMonthSpending } from '../../hooks/usePastMonthSpending'
import { MonthStepper } from '../MonthStepper'
import { currentMonth, monthLabel, monthWindow } from '../../lib/month'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { AmountDisplay } from '../AmountDisplay'
import type { DepthKey, InsightsData } from '../../hooks/useScopedInsights'
import { num } from './number'
import { RecurringList } from './RecurringList'
import { CashFlowTrend } from './CashFlowTrend'
import { CategoryTrendList } from './CategoryTrendList'
import { TopMerchantsList } from './TopMerchantsList'

// ───── Band 3: spending by category, plus depth (#367) ─────
// Depth sub-views (trend / merchants / cash flow) live inside this same
// wireframe band rather than as new top-level bands — the v6 IA locks 5
// bands; these three answer "where does my money go over time" within the
// spending band's existing scope.
export function SpendingBand({ data }: { data: InsightsData }) {
  // Drill-down to the rows behind a figure (#571) — personal scope only;
  // household figures are aggregates with no member transaction list.
  const drill = data.scope === 'personal'
  // Month stepper (#607; household since #619): step the category list, the
  // month's totals, the trend and top merchants back to an earlier month for
  // the month-end review. null is the current month, served from the page's
  // own load.
  const [month, setMonth] = useState<string | null>(null)
  const past = usePastMonthSpending(month, data.scope)
  const period = month ? monthWindow(month) : { from: data.period.from, to: data.period.to }
  const rows = month ? (past.state === 'ready' ? past.byCategory : []) : data.by_category
  const merchants = month ? (past.state === 'ready' ? past.topMerchants : []) : data.top_merchants
  // The month vs. the months before it (#611) follows the stepper too.
  const trend = month ? (past.state === 'ready' ? past.categoryTrend : []) : data.category_trend
  // The month's income / spending / net (#609): the current month comes
  // from the page's cash-flow series, an earlier one from its own load.
  const totals = month
    ? past.state === 'ready' ? past.cashFlow : null
    : data.cash_flow.find((m) => m.month.slice(0, 7) === currentMonth()) ?? null
  // A month with nothing in or out leaves the "No spending" line alone.
  const hasTotals = totals != null && (totals.complete === false || num(totals.inflow) !== 0 || num(totals.outflow) !== 0)
  const busy = month != null && past.state === 'loading'
  const failed = month != null && past.state === 'error'
  // The current month's bands arrive after the page shows (#814).
  const arriving = (key: DepthKey) => month == null && data.pending.has(key)
  const emptyText = (key: DepthKey) => (busy || arriving(key) ? 'Loading…' : failed ? 'Not loaded.' : undefined)
  const when = month ? `in ${monthLabel(month)}` : 'in this period yet'
  const max = rows.reduce((acc, r) => Math.max(acc, num(r.amount)), 0)
  return (
    <section className="rounded-lg border border-gray-200 bg-surface p-5">
      <div className="flex items-center gap-2">
        <TrendingUp size={16} className="text-gray-500" />
        <h2 className="text-sm font-medium uppercase tracking-wider text-gray-500">
          Spending by category · {monthLabel(month ?? currentMonth())}
        </h2>
      </div>
      <MonthStepper month={month} onChange={setMonth} label="Spending month" className="mt-3" />
      {busy || arriving('by_category') ? (
        <div className="mt-3 py-6 text-center text-sm text-gray-400" role="status">
          Loading {monthLabel(month ?? currentMonth())}…
        </div>
      ) : failed ? (
        <div className="mt-3 flex flex-wrap items-center gap-3 rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800" role="alert">
          <span>Couldn’t load spending for {monthLabel(month)}.</span>
          <button type="button" onClick={past.retry} className="font-medium text-amber-900 underline hover:no-underline">
            Retry
          </button>
        </div>
      ) : (
        <>
          {(totals?.complete === false || rows.some((r) => r.complete === false)) && <PartialSpendingNote />}
          {hasTotals && (
            <MonthTotals
              totals={totals}
              currency={data.net_worth_currency}
              label={monthLabel(month ?? currentMonth())}
              spendingHref={drill ? spendingHref({ start: period.from, end: period.to }) : undefined}
            />
          )}
          {rows.length === 0 ? (
            <div className="mt-3 py-6 text-center text-sm text-gray-400">
              No spending {when}.
            </div>
          ) : (
            <ul className="mt-3 space-y-1.5 text-sm">
              {rows.map((r) => {
                const v = num(r.amount)
                const isNetRefund = v < 0
                const pct = max > 0 && v > 0 ? (v / max) * 100 : 0
                return (
                  <li key={`${r.category_id ?? 'null'}-${r.name}`} className="flex items-center gap-3">
                    {drill ? (
                      <Link
                        to={spendingHref({ start: period.from, end: period.to, categoryID: r.category_id })}
                        title={`See the transactions behind ${r.name}`}
                        className="w-32 shrink-0 truncate text-indigo-700 hover:text-indigo-900 hover:underline"
                      >
                        {r.name}
                      </Link>
                    ) : (
                      <span className="w-32 shrink-0 truncate text-gray-700">{r.name}</span>
                    )}
                    <div className="relative h-2 flex-1 rounded bg-gray-100">
                      <div
                        className="absolute inset-y-0 left-0 rounded bg-indigo-400"
                        style={{ width: `${pct}%` }}
                      />
                    </div>
                    <span className="min-w-28 shrink-0 text-right text-gray-700">
                      <AmountDisplay amount={r.amount} currency={data.net_worth_currency} />
                      {isNetRefund && (
                        <span className="block text-xs text-gray-400">net refund</span>
                      )}
                    </span>
                  </li>
                )
              })}
            </ul>
          )}
        </>
      )}

      <div className="mt-5 grid grid-cols-1 gap-5 border-t border-gray-100 pt-4 lg:grid-cols-3">
        <CashFlowTrend
          currency={data.net_worth_currency}
          months={month ? (past.state === 'ready' ? past.cashFlowSeries : []) : data.cash_flow}
          selected={month ?? currentMonth()}
          empty={emptyText('cash_flow')}
        />
        <CategoryTrendList
          currency={data.net_worth_currency}
          items={trend}
          title={`${monthLabel(month ?? currentMonth())} vs. average`}
          empty={emptyText('category_trend')}
        />
        <TopMerchantsList
          currency={data.net_worth_currency}
          rows={merchants}
          title={month ? `Top merchants · ${monthLabel(month)}` : 'Top merchants'}
          empty={emptyText('top_merchants') ?? (month ? `No merchant spend in ${monthLabel(month)}.` : 'No merchant spend yet.')}
          hrefFor={drill ? (merchant) => spendingHref({ start: period.from, end: period.to, merchant }) : undefined}
        />
      </div>

      <RecurringList items={data.recurring} loading={data.pending.has('recurring')} />
    </section>
  )
}

// MonthTotals is the month-end answer in figures (#609): what came in, what
// went out, what was kept. Spending uses the category rows' predicate, so it
// equals their sum, and it drills into exactly those rows.
function MonthTotals({
  totals,
  currency,
  label,
  spendingHref,
}: {
  currency?: string
  totals: InsightsData['cash_flow'][number]
  label: string
  // Personal only: household spending is an aggregate with no row list.
  spendingHref?: string
}) {
  const overspent = totals.net.trim().startsWith('-')
  // Narrow screens: one label · amount line per figure; sm+: three tiles.
  const cell =
    'flex items-baseline justify-between gap-3 rounded-md bg-gray-50 px-3 py-2 sm:flex-col sm:items-start sm:justify-start sm:gap-0'
  const term = 'text-xs font-medium uppercase tracking-wider text-gray-500'
  return (
    <dl aria-label={`${label} totals`} className="mt-3 grid grid-cols-1 gap-1.5 text-sm sm:grid-cols-3 sm:gap-2">
      <div className={cell}>
        <dt className={term}>Income</dt>
        <dd className="text-base font-medium text-gray-900 sm:mt-0.5">
          <AmountDisplay amount={totals.inflow} currency={currency} />
        </dd>
      </div>
      <div className={cell}>
        <dt className={term}>Spending</dt>
        <dd className="text-base font-medium sm:mt-0.5">
          {spendingHref ? (
            <Link
              to={spendingHref}
              title={`See the transactions behind ${label} spending`}
              className="text-indigo-700 hover:text-indigo-900 hover:underline"
            >
              <AmountDisplay amount={totals.outflow} currency={currency} />
            </Link>
          ) : (
            <span className="text-gray-900">
              <AmountDisplay amount={totals.outflow} currency={currency} />
            </span>
          )}
        </dd>
      </div>
      <div className={cell}>
        <dt className={term}>Net</dt>
        <dd className="text-right text-base font-medium sm:mt-0.5 sm:text-left">
          <AmountDisplay amount={totals.net} currency={currency} signed />
          <span className="block text-xs font-normal text-gray-500">
            {overspent ? 'Spent more than came in' : 'Kept after spending'}
          </span>
        </dd>
      </div>
    </dl>
  )
}
