import { PieChart as PieChartIcon } from 'lucide-react'
import { Cell, Pie, PieChart, ResponsiveContainer, Tooltip } from 'recharts'
import { AmountDisplay } from '../AmountDisplay'
import { FALLBACK_PIE_COLORS } from '../chartColors'
import { chartTooltipContentStyle, chartTooltipItemStyle, chartTooltipLabelStyle } from '../chartTheme'
import { assetKindLabel } from '../../types/asset'
import { PartialBadge } from '../PartialBadge'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { num } from './number'

// PriceTarget pre-fills Set price with the asset the headline names (#599);
// a fiat target opens it as an exchange-rate entry.
export type PriceTarget = { symbol: string; kind: string; quote?: string; quoteAssetId?: number }

export type SetPriceHandler = (target?: PriceTarget) => void

// ───── Band 2: allocation donut ─────
export function AllocationBand({ data, onSetPrice }: { data: InsightsData; onSetPrice: SetPriceHandler }) {
  const rows = data.allocation
  const total = rows.reduce((acc, r) => acc + num(r.value), 0)
  const hasPartial = rows.some((r) => !r.complete)
  // One asset class is a 100% donut that says nothing (#629): collapse the
  // card to a single line so the spending band moves up.
  if (rows.length === 1) {
    const only = rows[0]
    return (
      <section className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-gray-200 bg-surface px-5 py-3">
        <div className="flex items-center gap-2">
          <PieChartIcon size={16} className="text-gray-500" />
          <h2 className="text-sm font-medium uppercase tracking-wider text-gray-500">
            Asset allocation
          </h2>
        </div>
        <p className="text-sm text-gray-700">
          {assetKindLabel(only.kind)} · <AmountDisplay amount={only.value} currency={data.net_worth_currency} /> · 100%
          {!only.complete && (
            <>
              <PartialBadge />
              <button
                type="button"
                onClick={() => onSetPrice()}
                className="ml-1.5 text-[11px] font-medium text-indigo-600 hover:text-indigo-800"
              >
                Set price
              </button>
            </>
          )}
        </p>
      </section>
    )
  }
  return (
    <section className="rounded-lg border border-gray-200 bg-surface p-5">
      <div className="flex items-center gap-2">
        <PieChartIcon size={16} className="text-gray-500" />
        <h2 className="text-sm font-medium uppercase tracking-wider text-gray-500">
          Asset allocation
        </h2>
      </div>
      {rows.length === 0 ? (
        <div className="mt-3 py-6 text-center text-sm text-gray-400">
          No investments yet — add a brokerage or crypto account to see allocation.
        </div>
      ) : (
        <div className="mt-3 grid grid-cols-1 gap-4 md:grid-cols-2">
          {/* total === 0 with rows present means every position is unpriced —
              skip the empty donut but keep the list, so holdings aren't
              misreported as "no investments" (#339). */}
          {total > 0 && (
            <ResponsiveContainer width="100%" height={220}>
              <PieChart>
                {/* No entry animation (#524): a ~1.5s sweep left the card
                    looking empty on load and in screenshot evidence. */}
                <Pie
                  isAnimationActive={false}
                  data={rows.map((r, i) => ({
                    name: assetKindLabel(r.kind),
                    value: num(r.value),
                    color: FALLBACK_PIE_COLORS[i % FALLBACK_PIE_COLORS.length],
                  }))}
                  dataKey="value"
                  nameKey="name"
                  cx="50%"
                  cy="50%"
                  innerRadius={50}
                  outerRadius={85}
                  label={(p: { name?: string }) => p.name ?? ''}
                >
                  {rows.map((_, i) => (
                    <Cell key={i} fill={FALLBACK_PIE_COLORS[i % FALLBACK_PIE_COLORS.length]} />
                  ))}
                </Pie>
                <Tooltip
                  contentStyle={chartTooltipContentStyle}
                  labelStyle={chartTooltipLabelStyle}
                  itemStyle={chartTooltipItemStyle}
                  formatter={(v) => (typeof v === 'number' ? v.toFixed(2) : String(v))}
                />
              </PieChart>
            </ResponsiveContainer>
          )}
          <ul className="flex flex-col justify-center gap-1.5 text-sm">
            {rows.map((r, i) => {
              const pct = total > 0 ? (num(r.value) / total) * 100 : 0
              return (
                <li key={r.kind} className="flex items-center justify-between">
                  <span className="flex items-center gap-2 text-gray-700">
                    <span
                      className="inline-block h-2.5 w-2.5 rounded-full"
                      style={{ background: FALLBACK_PIE_COLORS[i % FALLBACK_PIE_COLORS.length] }}
                    />
                    {assetKindLabel(r.kind)}
                  </span>
                  <span className="text-gray-500">
                    <AmountDisplay amount={r.value} currency={data.net_worth_currency} /> · {pct.toFixed(1)}%
                    {!r.complete && (
                      <PartialBadge />
                    )}
                  </span>
                </li>
              )
            })}
          </ul>
        </div>
      )}
      {hasPartial && (
        <div className="mt-2 flex items-center gap-2 text-[11px] text-amber-700">
          <span>
            Buckets marked “partial” hold assets without prices; the donut and percentages are
            computed from the priced portion only.
          </span>
          <button
            type="button"
            onClick={() => onSetPrice()}
            className="shrink-0 font-medium text-indigo-600 hover:text-indigo-800"
          >
            Set price
          </button>
        </div>
      )}
    </section>
  )
}
