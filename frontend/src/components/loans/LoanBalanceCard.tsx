import { type FormEvent, useState } from 'react'
import { CartesianGrid, Line, LineChart, ReferenceDot, ReferenceLine, ResponsiveContainer, XAxis, YAxis } from 'recharts'
import { projectLoan } from '../../api/loans'
import { AmountDisplay } from '../AmountDisplay'
import { Field } from '../Field'
import { ChartBox, ChartTip } from '../charts/chart'
import { Reader } from '../charts/Reader'
import { AXIS, GRID } from '../charts/style'
import { useReading } from '../charts/useReading'
import { moneyScale, moneyText } from '../../lib/money'
import { errMsg } from '../../lib/errors'
import { cleanNumber, durationText, fullDate, monthYear } from './loanFormat'
import { buildBalanceChartRows, type BalanceChartRow } from './loanChart'
import type { LoanExtraSummary, LoanView } from '../../types/loan'

const TOP = 10
const RIGHT = 10
const AXIS_WIDTH = 52
const AXIS_HEIGHT = 28

function yearTicks(minT: number, maxT: number): number[] {
  const first = new Date(minT).getUTCFullYear()
  const last = new Date(maxT).getUTCFullYear()
  if (last <= first) return maxT > minT ? [minT + (maxT - minT) / 2] : [minT]
  const span = last - first
  const step = span > 20 ? 5 : span > 8 ? 2 : 1
  const ticks: number[] = []
  for (let year = Math.ceil(first / step) * step; year <= last; year += step) {
    const t = Date.UTC(year, 0, 1)
    if (t >= minT && t <= maxT) ticks.push(t)
  }
  return ticks.length > 0 ? ticks : [minT, maxT]
}

function BalanceChart({ view, currency, extra }: { view: LoanView; currency: string; extra: LoanExtraSummary | null }) {
  const reading = useReading()
  const { rows, minT, maxT, positions, top } = buildBalanceChartRows(view, extra)
  const { ticks, label } = moneyScale(0, Math.max(top, 1), currency, 3)
  const [low, high] = [ticks[0], ticks[ticks.length - 1]]
  const on = reading.at == null ? undefined : rows[reading.at]
  const onValue = on ? (on.actual ?? on.future ?? on.extra) : undefined
  const tipBelow = onValue != null && (onValue - low) / (high - low || 1) > 0.55
  const showExtra = Boolean(extra && extra.projection.schedule && extra.projection.schedule.length > 0)
  const text = (row: BalanceChartRow) => {
    const base = row.actual ?? row.future ?? row.extra ?? 0
    const parts = [`${fullDate(row.date)}: balance ${moneyText(String(base), currency)}`]
    if (showExtra && row.extra != null) parts.push(`with extra payments ${moneyText(String(row.extra), currency)}`)
    return parts.join(', ')
  }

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
              ticks={yearTicks(minT, maxT)}
              tickFormatter={(value) => String(new Date(Number(value)).getUTCFullYear())}
              tick={AXIS}
              tickLine={false}
              axisLine={false}
              height={AXIS_HEIGHT}
              tickMargin={9}
            />
            <YAxis ticks={ticks} domain={[low, high]} tickFormatter={label} tick={AXIS} tickLine={false} axisLine={false} width={AXIS_WIDTH} />
            <Line isAnimationActive={false} type="linear" dataKey="actual" stroke="var(--color-chart)" strokeWidth={2.5} dot={false} activeDot={false} connectNulls={false} />
            <Line isAnimationActive={false} type="linear" dataKey="future" stroke="var(--color-chart)" strokeWidth={2} strokeDasharray="5 4" dot={false} activeDot={false} connectNulls={false} />
            {showExtra && (
              <Line isAnimationActive={false} type="linear" dataKey="extra" stroke="var(--color-income)" strokeWidth={2} strokeDasharray="4 4" dot={false} activeDot={false} connectNulls={false} />
            )}
            {on && onValue != null && <ReferenceLine x={on.t} stroke="var(--color-chart)" strokeOpacity={0.6} strokeDasharray="3 3" />}
            {on && onValue != null && <ReferenceDot x={on.t} y={onValue} r={5} fill="var(--color-chart)" stroke="var(--color-surface)" strokeWidth={2.5} />}
          </LineChart>
        </ResponsiveContainer>
      </ChartBox>
      <Reader
        reading={reading}
        count={rows.length}
        positions={positions}
        label="Balance until payoff"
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
              value={<AmountDisplay amount={String(on.actual ?? on.future ?? on.extra ?? 0)} currency={currency} />}
              detail={showExtra && on.extra != null ? `With extra payments ${moneyText(String(on.extra), currency)}` : undefined}
            />
          </div>
        )}
      </Reader>
    </div>
  )
}

export function LoanBalanceCard({ accountId, view, currency, onFillTerms }: {
  accountId: number
  view: LoanView
  currency: string
  onFillTerms: () => void
}) {
  const [open, setOpen] = useState(false)
  const [extraMonthly, setExtraMonthly] = useState('')
  const [onceOpen, setOnceOpen] = useState(false)
  const [extraOnceOn, setExtraOnceOn] = useState('')
  const [extraOnce, setExtraOnce] = useState('')
  const [extraBusy, setExtraBusy] = useState(false)
  const [extraError, setExtraError] = useState<string | null>(null)
  const [extraState, setExtraState] = useState<{ view: LoanView; signature: string; extra: LoanExtraSummary } | null>(null)

  const signature = JSON.stringify([cleanNumber(extraMonthly), extraOnceOn, cleanNumber(extraOnce)])
  const hasInput = Boolean(cleanNumber(extraMonthly) || cleanNumber(extraOnce))
  const extra = extraState && extraState.view === view && extraState.signature === signature && hasInput ? extraState.extra : null
  const proj = view.projection
  const kinds = proj.missing ?? []
  const { rows } = buildBalanceChartRows(view, extra)
  const showChart = rows.length >= 2

  async function calculateExtra(e: FormEvent) {
    e.preventDefault()
    if (!hasInput) {
      setExtraState(null)
      return
    }
    setExtraBusy(true)
    setExtraError(null)
    const sentSignature = signature
    try {
      const res = await projectLoan(accountId, {
        extra_monthly: cleanNumber(extraMonthly) ?? undefined,
        extra_once_on: extraOnceOn || undefined,
        extra_once: cleanNumber(extraOnce) ?? undefined,
      })
      setExtraState({ view, signature: sentSignature, extra: res })
    } catch (err) {
      setExtraError(errMsg(err))
    } finally {
      setExtraBusy(false)
    }
  }

  const toggleOnce = () => {
    if (onceOpen) {
      setOnceOpen(false)
      setExtraOnceOn('')
      setExtraOnce('')
    } else {
      setOnceOpen(true)
    }
  }

  const extraResult = extra && (
    <p role="status" className="text-sm font-medium text-gain">
      {extra.projection.payoff_date ? (
        <>Paid off {monthYear(extra.projection.payoff_date)}, {durationText(extra.months_earlier)} · saves <AmountDisplay amount={extra.interest_saved} currency={currency} /></>
      ) : (
        <>Still not paid off with these extra payments{Number(extra.interest_saved) > 0 && <> · saves <AmountDisplay amount={extra.interest_saved} currency={currency} /></>}</>
      )}
    </p>
  )

  return (
    <section className="card card-pad" aria-labelledby="loan-balance-title">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="loan-balance-title" className="card-title">Balance until payoff</h2>
        <button type="button" className="link text-sm" aria-expanded={open} aria-controls="loan-extra-payments" onClick={() => setOpen((value) => !value)}>
          Try extra payments
        </button>
      </div>

      {proj.paid_off ? (
        <p className="note mt-3">Paid off — no balance left to project.</p>
      ) : kinds.length > 0 ? (
        <div className="note note-warn mt-3 flex flex-wrap items-center gap-2">
          <span>Payoff date cannot be worked out yet: missing {kinds.join(', ')}.</span>
          <button type="button" className="btn btn-sm" onClick={onFillTerms}>Fill in terms</button>
        </div>
      ) : !showChart ? (
        <div className="note mt-3 flex flex-wrap items-center gap-2">
          <span>No payoff estimate yet. Add the loan terms to see the balance until payoff.</span>
          <button type="button" className="btn btn-sm" onClick={onFillTerms}>Fill in terms</button>
        </div>
      ) : null}

      {showChart && <BalanceChart view={view} currency={currency} extra={extra} />}

      {open && (
        <form id="loan-extra-payments" onSubmit={(e) => void calculateExtra(e)} className="mt-3 space-y-3 border-t border-line pt-3">
          <div className="flex flex-wrap items-end gap-3">
            <Field label="Extra each month">
              <input inputMode="decimal" value={extraMonthly} onChange={(e) => setExtraMonthly(e.target.value)} className="input w-32" placeholder="0" />
            </Field>
            <button type="button" className="link min-h-10 text-sm" aria-expanded={onceOpen} onClick={toggleOnce}>One-time payment</button>
          </div>
          {onceOpen && (
            <div className="flex flex-wrap items-end gap-3">
              <Field label="One-time extra on">
                <input type="date" value={extraOnceOn} onChange={(e) => setExtraOnceOn(e.target.value)} className="input" />
              </Field>
              <Field label="One-time amount">
                <input inputMode="decimal" value={extraOnce} onChange={(e) => setExtraOnce(e.target.value)} className="input w-32" placeholder="0" />
              </Field>
            </div>
          )}
          <div className="flex flex-wrap items-center gap-3">
            <button type="submit" className="btn btn-sm" disabled={extraBusy || !hasInput}>{extraBusy ? 'Calculating…' : 'Calculate'}</button>
            {extraResult}
          </div>
          {extraError && <p role="alert" className="note note-error">{extraError}</p>}
          {extra?.projection.note && <p className="text-xs text-warn">{extra.projection.note}</p>}
          <p className="text-xs text-sub">Only an estimate. Nothing is saved or changes your ledger.</p>
        </form>
      )}
    </section>
  )
}
