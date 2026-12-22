import { Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { monthLabel } from '../../lib/month'
import { AmountDisplay } from '../AmountDisplay'
import { chartAxisTick, chartTooltipContentStyle, chartTooltipItemStyle, chartTooltipLabelStyle } from '../chartTheme'
import { PartialBadge } from '../PartialBadge'
import { PriceDate } from '../PriceDate'
import { DEFAULT_TREND_MONTHS, type InsightsData, TREND_RANGES } from '../../hooks/useScopedInsights'
import { num } from './number'
import type { SetPriceHandler } from './AllocationBand'
import { KindBreakdown } from './KindBreakdown'

// ───── Band 1: net worth headline + trend ─────
export type TrendRangeProps = {
  trendMonths: number
  trendLoading: boolean
  trendError: boolean
  onTrendMonths: (months: number) => void
}

export function NetWorthBand({
  data,
  onSetPrice,
  trendMonths,
  trendLoading,
  trendError,
  onTrendMonths,
}: { data: InsightsData; onSetPrice: SetPriceHandler } & TrendRangeProps) {
  const trend = data.net_worth_trend
  const unpriced = data.net_worth_complete ? [] : (data.net_worth_unpriced ?? [])
  const hasPartialMonths = trend.some((p) => !p.complete)
  return (
    <section className="rounded-lg border border-gray-200 bg-surface p-5">
      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        <div>
          <div className="text-xs font-medium uppercase tracking-wider text-gray-500">
            Net worth
          </div>
          <div className="mt-1 text-3xl font-semibold text-gray-900">
            <AmountDisplay amount={data.net_worth} currency={data.net_worth_currency} />
            {!data.net_worth_complete && (
              <PartialBadge label={data.scope === 'personal' && unpriced.length === 0 ? 'balances unconfirmed' : undefined} />
            )}
          </div>
          <PriceDate value={data.net_worth_prices_from} label="Oldest price" />
          {unpriced.length > 0 && (
            <ul className="mt-1 space-y-0.5 text-xs text-amber-700">
              {unpriced.map((u) => {
                const fiat = u.kind === 'fiat'
                const quote = u.quote ?? data.net_worth_currency
                return (
                  <li key={`${u.asset_id}-${quote ?? ''}`}>
                    <span className="whitespace-nowrap">
                      {fiat ? 'Needs an exchange rate: ' : 'Needs a price: '}
                      <span className="font-medium">
                        {fiat && quote ? `${u.symbol} → ${quote}` : u.symbol}
                      </span>
                    </span>
                    <button
                      type="button"
                      onClick={() => onSetPrice({ symbol: u.symbol, kind: u.kind, quote, quoteAssetId: u.quote_asset_id })}
                      aria-label={fiat ? `Set exchange rate for ${u.symbol}` : `Set price for ${u.symbol}`}
                      className="ml-1.5 min-h-9 font-medium text-indigo-600 underline hover:text-indigo-800 md:min-h-0"
                    >
                      {fiat ? 'Set rate' : 'Set price'}
                    </button>
                  </li>
                )
              })}
            </ul>
          )}
        </div>
        <div className="md:col-span-2">
          <div className="mb-1 flex flex-wrap items-center justify-end gap-x-2 gap-y-1">
            {trendLoading && <span className="text-[11px] text-gray-400">Loading…</span>}
            {trendError && (
              <span role="alert" className="text-[11px] text-red-600">
                Couldn’t load that range.
              </span>
            )}
            {/* A range can't change a single month-end (#629); keep it once
                the user has picked one, so they can always switch back. */}
            {(trend.length > 1 || trendMonths !== DEFAULT_TREND_MONTHS) && (
              <div role="group" aria-label="Net worth date range" className="inline-flex rounded-md border border-gray-200 p-0.5">
                {TREND_RANGES.map((r) => (
                  <button
                    key={r.months}
                    type="button"
                    aria-pressed={trendMonths === r.months}
                    onClick={() => onTrendMonths(r.months)}
                    className={`min-h-8 min-w-9 rounded px-2 text-xs font-medium ${
                      trendMonths === r.months
                        ? 'bg-indigo-600 text-white'
                        : 'text-gray-600 hover:bg-gray-100'
                    }`}
                  >
                    {r.label}
                  </button>
                ))}
              </div>
            )}
          </div>
          {trend.length === 0 ? (
            <div className="flex h-full items-center justify-center py-6 text-sm text-gray-400">
              No trend data yet.
            </div>
          ) : trend.length === 1 ? (
            // One known month-end is not a line (#618): the server omits the
            // months before any account data instead of plotting them as $0.
            <>
              <div className="flex items-center justify-center py-6 text-sm text-gray-500">
                History starts {monthLabel(trend[0].date.slice(0, 7))} — the trend appears after another month-end.
              </div>
              <KindBreakdown trend={trend} currency={data.net_worth_currency} />
            </>
          ) : (
            <>
              <ResponsiveContainer width="100%" height={hasPartialMonths ? 124 : 140}>
                <LineChart
                  data={trend.map((p) => ({
                    date: p.date.slice(0, 7),
                    total: num(p.total),
                    complete: p.complete,
                  }))}
                >
                  <XAxis dataKey="date" tick={{ ...chartAxisTick, fontSize: 10 }} />
                  <YAxis hide />
                  <Tooltip
                    contentStyle={chartTooltipContentStyle}
                    labelStyle={chartTooltipLabelStyle}
                    itemStyle={chartTooltipItemStyle}
                    formatter={(v, _name, item) => {
                      const text = typeof v === 'number' ? v.toFixed(2) : String(v)
                      const point = item?.payload as { complete?: boolean } | undefined
                      return point?.complete === false ? `${text} (partial)` : text
                    }}
                  />
                  {/* Months with an unpriced asset render a hollow amber dot —
                      the value plotted there is a partial sum (#339). */}
                  {/* Linear, not monotone: a smoothed curve invents a gradual
                      rise between month-ends that never happened (#618). */}
                  <Line
                    isAnimationActive={false}
                    type="linear"
                    dataKey="total"
                    stroke="#6366F1"
                    strokeWidth={2}
                    dot={(props: { cx?: number; cy?: number; payload?: { complete?: boolean } }) =>
                      props.payload?.complete === false && props.cx != null && props.cy != null ? (
                        <circle
                          key={`partial-${props.cx}-${props.cy}`}
                          cx={props.cx}
                          cy={props.cy}
                          r={3.5}
                          fill="var(--color-amber-50)"
                          stroke="var(--color-amber-600)"
                          strokeWidth={1.5}
                        />
                      ) : (
                        // recharts requires an element; render nothing visible.
                        <circle key={`dot-${props.cx}-${props.cy}`} r={0} />
                      )
                    }
                  />
                </LineChart>
              </ResponsiveContainer>
              {hasPartialMonths && (
                <div className="mt-1 text-[11px] text-amber-700">
                  ◌ Some balances or prices are unavailable for marked months, so those totals are partial.
                </div>
              )}
              <KindBreakdown trend={trend} currency={data.net_worth_currency} />
            </>
          )}
        </div>
      </div>
    </section>
  )
}
