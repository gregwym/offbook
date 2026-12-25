import { useId } from 'react'
import { Area, AreaChart, CartesianGrid, ReferenceDot, ReferenceLine, ResponsiveContainer, XAxis, YAxis } from 'recharts'
import { moneyScale, moneyText, num } from '../../lib/money'
import { monthLabel } from '../../lib/month'
import { AmountDisplay } from '../AmountDisplay'
import { ChartBox, ChartTip } from './chart'
import { Reader } from './Reader'
import { AXIS, GRID } from './style'
import type { Reading } from './useReading'

export type TrendStep = 'day' | 'week' | 'month' | 'quarter'
type Point = { date: string; total: string; complete: boolean }

const TOP = 10
const RIGHT = 10
const AXIS_WIDTH = 52
const AXIS_HEIGHT = 30

// TrendChart draws one value over time. The line is straight between points:
// a smooth curve would show values that never happened (#618).
export function TrendChart({ points, step, label: name, currency, height, reading }: {
  points: Point[]
  step: TrendStep
  label: string
  currency?: string
  height?: number
  reading: Reading
}) {
  const fill = useId()
  const data = points.map((p) => ({ ...p, value: num(p.total) }))
  const values = data.map((p) => p.value)
  const { ticks, label } = moneyScale(Math.min(...values), Math.max(...values), currency)
  const [low, high] = [ticks[0], ticks[ticks.length - 1]]
  const on = reading.at == null ? undefined : data[reading.at]
  const across = on ? (100 * reading.at!) / (data.length - 1) : 0
  // The box stands where the line isn't.
  const tipBelow = on != null && (on.value - low) / (high - low || 1) > 0.55
  return (
    <div className="relative flex flex-1 flex-col">
      <ChartBox height={height}>
        <ResponsiveContainer width="100%" height="100%">
          <AreaChart data={data} margin={{ top: TOP, right: RIGHT, bottom: 0, left: 0 }}>
            <defs>
              <linearGradient id={fill} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0" stopColor="var(--color-chart)" stopOpacity={0.24} />
                <stop offset="1" stopColor="var(--color-chart)" stopOpacity={0.02} />
              </linearGradient>
            </defs>
            <CartesianGrid {...GRID} />
            <XAxis dataKey="date" ticks={dateTicks(points.map((p) => p.date))} interval="preserveStartEnd" tickFormatter={(d) => tickLabel(String(d), step)} tick={AXIS} tickLine={false} axisLine={false} height={AXIS_HEIGHT} tickMargin={9} minTickGap={14} />
            <YAxis ticks={ticks} domain={[low, high]} tickFormatter={label} tick={AXIS} tickLine={false} axisLine={false} width={AXIS_WIDTH} />
            <Area
              isAnimationActive={false}
              type="linear"
              dataKey="value"
              stroke="var(--color-chart)"
              strokeWidth={2.25}
              fill={`url(#${fill})`}
              activeDot={false}
              // A point that misses a price is hollow: its value is a partial sum (#339).
              dot={(p: { cx?: number; cy?: number; index?: number; payload?: Point }) =>
                p.payload?.complete === false
                  ? <circle key={p.index} cx={p.cx} cy={p.cy} r={3} fill="var(--color-surface)" stroke="var(--color-warn)" strokeWidth={1.5} />
                  : <g key={p.index} />}
            />
            {on && <ReferenceLine x={on.date} stroke="var(--color-chart)" strokeOpacity={0.6} strokeDasharray="3 3" />}
            {on && <ReferenceDot x={on.date} y={on.value} r={5} fill="var(--color-chart)" stroke="var(--color-surface)" strokeWidth={2.5} />}
          </AreaChart>
        </ResponsiveContainer>
      </ChartBox>
      <Reader
        reading={reading}
        count={data.length}
        label={name}
        valueText={(at) => `${pointDate(points[at].date, step)}: ${moneyText(points[at].total, currency)}${points[at].complete ? '' : ', partial'}`}
        inset={{ top: TOP, right: RIGHT, bottom: AXIS_HEIGHT, left: AXIS_WIDTH }}
      >
        {on && (
          <div
            className={`pointer-events-none absolute z-10 ${tipBelow ? 'bottom-1.5' : '-top-1.5'}`}
            // Shifted by its own share of the width, so it never leaves the chart.
            style={{ left: `${across}%`, transform: `translateX(-${across}%)` }}
          >
            <ChartTip title={pointDate(on.date, step)} value={<AmountDisplay amount={on.total} currency={currency} />} note={on.complete ? undefined : 'Partial value'} />
          </div>
        )}
      </Reader>
    </div>
  )
}

// dateTicks spreads up to six labels evenly; the axis drops what doesn't fit.
function dateTicks(dates: string[]): string[] {
  const last = dates.length - 1
  const n = Math.min(5, last)
  return n < 1 ? dates : [...new Set(Array.from({ length: n + 1 }, (_, i) => dates[Math.round((i * last) / n)]))]
}

const format = (date: string, options: Intl.DateTimeFormatOptions) =>
  new Date(`${date.slice(0, 10)}T12:00:00Z`).toLocaleString('en-US', { ...options, timeZone: 'UTC' })

function tickLabel(date: string, step: TrendStep): string {
  return step === 'month' || step === 'quarter' ? format(date, { month: 'short', year: '2-digit' }).replace(' ', ' ’') : format(date, { month: 'short', day: 'numeric' })
}

// pointDate names a point: the day it was valued, or the month it closes,
// which for the month in progress has not ended yet.
const pointDate = (date: string, step: TrendStep) =>
  step === 'month' || step === 'quarter' ? monthLabel(date.slice(0, 7)) : format(date, { month: 'short', day: 'numeric', year: 'numeric' })
