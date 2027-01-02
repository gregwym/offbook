import { CartesianGrid, Line, LineChart, ReferenceDot, ReferenceLine, ResponsiveContainer, XAxis, YAxis } from 'recharts'
import { Link } from 'react-router-dom'
import { AccountBalance } from '../AccountBalance'
import { AmountDisplay } from '../AmountDisplay'
import { PartialBadge } from '../PartialBadge'
import { Stat, Stats } from '../Stats'
import { ChartBox, ChartTip } from '../charts/chart'
import { Reader } from '../charts/Reader'
import { AXIS, GRID } from '../charts/style'
import { useReading } from '../charts/useReading'
import { moneyScale, moneyText, num } from '../../lib/money'
import { fullDate } from '../loans/loanFormat'
import type { Account, FixedAssetSummary } from '../../types/account'

const TOP = 10
const RIGHT = 10
const AXIS_WIDTH = 52
const AXIS_HEIGHT = 28
const DAY = 86_400_000

function timeOf(date: string): number {
  const [y, m, d] = date.slice(0, 10).split('-').map(Number)
  return Date.UTC(y, m - 1, d)
}

// owed_percent arrives as a percentage string ("60.0000"); show "60%".
function percentLabel(value: string): string {
  const trimmed = value.trim()
  const negative = trimmed.startsWith('-')
  const [whole, frac = ''] = trimmed.replace(/^[-+]/, '').split('.')
  const digits = frac.replace(/0+$/, '')
  return `${negative ? '−' : ''}${whole}${digits ? `.${digits}` : ''}%`
}

function dateTicks(minT: number, maxT: number, single: boolean): number[] {
  if (single || maxT <= minT) return [minT]
  const first = new Date(minT).getUTCFullYear()
  const last = new Date(maxT).getUTCFullYear()
  if (last > first + 1) {
    const step = last - first > 8 ? 2 : 1
    const ticks: number[] = []
    for (let year = Math.ceil(first / step) * step; year <= last; year += step) {
      const t = Date.UTC(year, 0, 1)
      if (t >= minT && t <= maxT) ticks.push(t)
    }
    if (ticks.length > 0) return ticks
  }
  return [minT, minT + (maxT - minT) / 2, maxT]
}

type ValueRow = { t: number; date: string; value: number; raw: string }

function ValueChart({ rows, currency }: { rows: ValueRow[]; currency: string }) {
  const reading = useReading()
  const single = rows.length === 1
  const firstT = rows[0].t
  const lastT = rows[rows.length - 1].t
  const minT = single ? firstT - DAY : firstT
  const maxT = single ? lastT + DAY : lastT
  const span = Math.max(maxT - minT, 1)
  const positions = rows.map((row) => (row.t - minT) / span)
  const values = rows.map((row) => row.value)
  const bottom = Math.min(0, ...values)
  const top = Math.max(1, ...values)
  const { ticks, label } = moneyScale(bottom, top, currency, 3)
  const [low, high] = [ticks[0], ticks[ticks.length - 1]]
  const on = reading.at == null ? undefined : rows[reading.at]
  const tipBelow = on != null && (on.value - low) / (high - low || 1) > 0.55
  const xTicks = single ? [firstT] : dateTicks(minT, maxT, single)
  const closeYears = new Date(firstT).getUTCFullYear() === new Date(lastT).getUTCFullYear()
  const tickText = (value: number) => {
    const date = new Date(Number(value))
    return closeYears
      ? date.toLocaleDateString('en-US', { month: 'short', year: 'numeric', timeZone: 'UTC' })
      : String(date.getUTCFullYear())
  }
  const text = (row: ValueRow) => `${fullDate(row.date)}: value ${moneyText(row.raw, currency)}`

  return (
    <div className="relative mt-2">
      <ChartBox height={236}>
        <ResponsiveContainer width="100%" height="100%">
          <LineChart data={rows} margin={{ top: TOP, right: RIGHT, bottom: 0, left: 0 }}>
            <CartesianGrid {...GRID} />
            <XAxis
              dataKey="t"
              type="number"
              domain={[minT, maxT]}
              ticks={xTicks}
              tickFormatter={(value) => tickText(Number(value))}
              tick={AXIS}
              tickLine={false}
              axisLine={false}
              height={AXIS_HEIGHT}
              tickMargin={9}
            />
            <YAxis ticks={ticks} domain={[low, high]} tickFormatter={label} tick={AXIS} tickLine={false} axisLine={false} width={AXIS_WIDTH} />
            <Line isAnimationActive={false} type="linear" dataKey="value" stroke="var(--color-chart)" strokeWidth={2.5} dot={single} activeDot={false} />
            {on && <ReferenceLine x={on.t} stroke="var(--color-chart)" strokeOpacity={0.6} strokeDasharray="3 3" />}
            {on && <ReferenceDot x={on.t} y={on.value} r={5} fill="var(--color-chart)" stroke="var(--color-surface)" strokeWidth={2.5} />}
          </LineChart>
        </ResponsiveContainer>
      </ChartBox>
      <Reader
        reading={reading}
        count={rows.length}
        positions={positions}
        label="Value over time"
        valueText={(at) => text(rows[at])}
        inset={{ top: TOP, right: RIGHT, bottom: AXIS_HEIGHT, left: AXIS_WIDTH }}
      >
        {on && (
          <div
            className={`pointer-events-none absolute z-10 ${tipBelow ? 'bottom-1.5' : '-top-1.5'}`}
            style={{ left: `${(positions[reading.at ?? 0] ?? 0) * 100}%`, transform: `translateX(-${(positions[reading.at ?? 0] ?? 0) * 100}%)` }}
          >
            <ChartTip
              title={fullDate(on.date)}
              value={<AmountDisplay amount={on.raw} currency={currency} />}
            />
          </div>
        )}
      </Reader>
    </div>
  )
}

function ValueHistoryCard({ summary, currency }: { summary: FixedAssetSummary; currency: string }) {
  const rows: ValueRow[] = summary.value_history.map((point) => ({
    t: timeOf(point.date), date: point.date, value: num(point.value), raw: point.value,
  }))
  return (
    <section className="card card-pad" aria-labelledby="fixed-asset-history-title">
      <h2 id="fixed-asset-history-title" className="card-title">Value over time</h2>
      {rows.length === 0 ? (
        <p className="note mt-3">No value recorded yet.</p>
      ) : (
        <ValueChart rows={rows} currency={currency} />
      )}
    </section>
  )
}

// FixedAssetPanel is the Overview of a fixed asset account (#1243): its
// current value, the loans attached to it with what they owe, equity, the
// share of the value owed, and how its value changed over time.
export function FixedAssetPanel({ account }: { account: Account }) {
  const summary = account.fixed_asset
  if (!summary) {
    return (
      <section className="card card-pad" aria-label="Fixed asset">
        <p role="status" className="text-sub">Loading asset details…</p>
      </section>
    )
  }
  const currency = account.currency
  const hasLoans = summary.loans.length > 0
  return (
    <div className="space-y-4">
      <section className="card card-pad" aria-label="Fixed asset summary">
        <Stats label={hasLoans ? 'Asset value, loans and equity' : 'Asset value'}>
          <Stat label="Value">
            <AccountBalance accountType={account.account_type} balance={account.balance} currency={currency} />
            {!account.balance_complete && <PartialBadge />}
          </Stat>
          {hasLoans && (
            <>
              <Stat label="Owed on loans">
                <AmountDisplay amount={summary.owed} currency={currency} />
                {!summary.complete && <PartialBadge />}
              </Stat>
              <Stat label="Equity">
                <AmountDisplay amount={summary.equity} currency={currency} />
                {!summary.complete && <PartialBadge />}
              </Stat>
              <Stat label="Owed of value">
                {summary.owed_percent != null ? percentLabel(summary.owed_percent) : <span className="text-sub">Not available</span>}
              </Stat>
            </>
          )}
        </Stats>
        {hasLoans && !summary.complete && (
          <p role="status" className="note note-warn mt-3">
            Some loan balances cannot be converted into {currency}, so what is owed and the equity are incomplete.
          </p>
        )}
      </section>
      {hasLoans && (
        <section className="card card-pad" aria-labelledby="fixed-asset-loans-title">
          <h2 id="fixed-asset-loans-title" className="card-title">Loans on this asset</h2>
          <ul className="mt-2 divide-y divide-line">
            {summary.loans.map((loan) => (
              <li key={loan.id} className="flex items-center gap-3 py-2 text-sm">
                <Link to={`/accounts/${loan.id}`} className="link min-w-0 flex-1 truncate font-medium">{loan.name}</Link>
                <span className="shrink-0 text-ink">
                  {loan.balance_complete
                    ? <AmountDisplay amount={loan.balance} currency={loan.currency || currency} />
                    : <span className="text-sub">Amount unknown</span>}
                </span>
                {!loan.balance_complete && <PartialBadge />}
              </li>
            ))}
          </ul>
        </section>
      )}
      <ValueHistoryCard summary={summary} currency={currency} />
    </div>
  )
}
