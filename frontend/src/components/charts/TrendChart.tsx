import { useId } from 'react'
import { Area, AreaChart, CartesianGrid, ReferenceDot, ReferenceLine, ResponsiveContainer, XAxis, YAxis } from 'recharts'
import { moneyScale, moneyText, num, percentScale, percentText } from '../../lib/money'
import { closingLabel, type Interval, stepTick } from '../../lib/period'
import { AmountDisplay } from '../AmountDisplay'
import { ChartBox, ChartTip } from './chart'
import { Reader } from './Reader'
import { AXIS, GRID } from './style'
import type { Reading } from './useReading'

type Point = {
  date: string
  total: string
  complete: boolean
  // The dashed line under it, such as the money that was put in.
  base?: string
  // Stands under the value while the point is read.
  detail?: string
}

const TOP = 10
const RIGHT = 10
const AXIS_WIDTH = 52
const AXIS_HEIGHT = 30

// TrendChart draws one value over time. The line is straight between points:
// a smooth curve would show values that never happened (#618).
export function TrendChart({ points, step, label: name, currency, percent = false, height, reading }: {
  points: Point[]
  step: Interval
  label: string
  currency?: string
  // The totals are fractions, shown as a change in percent.
  percent?: boolean
  height?: number
  reading: Reading
}) {
  const fill = useId()
  const data = points.map((p) => ({ ...p, value: num(p.total), under: p.base == null ? undefined : num(p.base) }))
  const values = data.flatMap((p) => p.under == null ? [p.value] : [p.value, p.under])
  const [min, max] = [Math.min(...values), Math.max(...values)]
  const { ticks, label } = percent ? percentScale(min, max) : moneyScale(min, max, currency)
  const text = (total: string) => percent ? percentText(total, 2, true) : moneyText(total, currency)
  const [low, high] = [ticks[0], ticks[ticks.length - 1]]
  const on = reading.at == null ? undefined : data[reading.at]
  const across = on ? (100 * reading.at!) / (data.length - 1) : 0
  // The box stands where the line isn't.
  const tipBelow = on != null && (on.value - low) / (high - low || 1) > 0.55
  return (
    <div className="relative flex flex-1 flex-col">
      {/* A phone keeps room for cash flow on its first screen (#1098). */}
      <ChartBox height={height} least="min-h-30 md:min-h-45">
        <ResponsiveContainer width="100%" height="100%">
          <AreaChart data={data} margin={{ top: TOP, right: RIGHT, bottom: 0, left: 0 }}>
            <defs>
              <linearGradient id={fill} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0" stopColor="var(--color-chart)" stopOpacity={0.24} />
                <stop offset="1" stopColor="var(--color-chart)" stopOpacity={0.02} />
              </linearGradient>
            </defs>
            <CartesianGrid {...GRID} />
            <XAxis dataKey="date" ticks={dateTicks(points.map((p) => p.date))} interval="preserveStartEnd" tickFormatter={(d) => stepTick(String(d), step === 'quarter' ? 'month' : step)} tick={AXIS} tickLine={false} axisLine={false} height={AXIS_HEIGHT} tickMargin={9} minTickGap={14} />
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
            {data.some((p) => p.under != null) && (
              <Area isAnimationActive={false} type="linear" dataKey="under" stroke="var(--color-income)" strokeWidth={1.75} strokeDasharray="4 4" fill="none" activeDot={false} dot={false} />
            )}
            {percent && low < 0 && <ReferenceLine y={0} stroke="var(--color-stroke)" />}
            {on && <ReferenceLine x={on.date} stroke="var(--color-chart)" strokeOpacity={0.6} strokeDasharray="3 3" />}
            {on && <ReferenceDot x={on.date} y={on.value} r={5} fill="var(--color-chart)" stroke="var(--color-surface)" strokeWidth={2.5} />}
          </AreaChart>
        </ResponsiveContainer>
      </ChartBox>
      <Reader
        reading={reading}
        count={data.length}
        label={name}
        valueText={(at) => `${closingLabel(points[at].date, step)}: ${text(points[at].total)}${points[at].detail ? `, ${points[at].detail}` : ''}${points[at].complete ? '' : ', partial'}`}
        inset={{ top: TOP, right: RIGHT, bottom: AXIS_HEIGHT, left: AXIS_WIDTH }}
      >
        {on && (
          <div
            className={`pointer-events-none absolute z-10 ${tipBelow ? 'bottom-1.5' : '-top-1.5'}`}
            // Shifted by its own share of the width, so it never leaves the chart.
            style={{ left: `${across}%`, transform: `translateX(-${across}%)` }}
          >
            <ChartTip title={closingLabel(on.date, step)} value={percent ? text(on.total) : <AmountDisplay amount={on.total} currency={currency} />} detail={on.detail} note={on.complete ? undefined : 'Partial value'} />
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
