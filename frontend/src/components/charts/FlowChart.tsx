import { Bar, BarChart, CartesianGrid, Cell, ResponsiveContainer, XAxis, YAxis } from 'recharts'
import { moneyScale, moneyText, num } from '../../lib/money'
import type { FlowPeriod } from '../../lib/cashFlow'
import { ChartBox } from './chart'
import { Reader } from './Reader'
import { AXIS, GRID } from './style'
import type { Reading } from './useReading'

const AXIS_WIDTH = 42

// FlowChart stands income next to spending for each month or quarter. The
// selected one is darker. The card around it shows the numbers of the one
// being read.
export function FlowChart({ periods, selected, currency, height, reading }: { periods: FlowPeriod[]; selected?: string; currency?: string; height?: number; reading: Reading }) {
  const data = periods.map((p) => ({ ...p, income: num(p.inflow), spending: num(p.outflow) }))
  const top = Math.max(...data.flatMap((d) => [d.income, d.spending]), 1)
  const { ticks, label } = moneyScale(Math.min(0, ...data.flatMap((d) => [d.income, d.spending])), top, currency)
  const on = reading.at == null ? undefined : data[reading.at]?.key
  const strong = on ?? selected
  const faded = (key: string) => (on && on !== key ? 0.4 : 1)
  return (
    <div className="relative flex flex-1 flex-col">
      <ChartBox height={height}>
        <ResponsiveContainer width="100%" height="100%">
          <BarChart data={data} barGap={3} barCategoryGap="22%" maxBarSize={20} margin={{ top: 8, right: 0, bottom: 0, left: 0 }}>
            <CartesianGrid {...GRID} />
            <XAxis
              dataKey="key"
              interval={0}
              tickLine={false}
              axisLine={false}
              height={24}
              tick={(p) => {
                const at = data.findIndex((d) => d.key === p.payload.value)
                const bold = data[at]?.key === strong
                // Up to six names, counted back from the latest so that one always shows.
                return (data.length - 1 - at) % Math.ceil(data.length / 6) !== 0 ? <g /> : (
                  <text x={Number(p.x)} y={Number(p.y) + 9} textAnchor="middle" fontSize={11} fontWeight={bold ? 650 : 400} fill={bold ? 'var(--color-ink)' : 'var(--color-sub)'}>
                    {data[at]?.tick}
                  </text>
                )
              }}
            />
            <YAxis ticks={ticks} domain={[ticks[0], ticks[ticks.length - 1]]} tickFormatter={label} tick={AXIS} tickLine={false} axisLine={false} width={AXIS_WIDTH} />
            <Bar isAnimationActive={false} activeBar={false} dataKey="income" radius={[4, 4, 0, 0]}>
              {data.map((d) => <Cell key={d.key} fill="var(--color-income)" fillOpacity={faded(d.key)} />)}
            </Bar>
            <Bar isAnimationActive={false} activeBar={false} dataKey="spending" radius={[4, 4, 0, 0]}>
              {data.map((d) => <Cell key={d.key} fill={d.key === strong ? 'var(--color-chart)' : 'var(--color-spending)'} fillOpacity={faded(d.key)} />)}
            </Bar>
          </BarChart>
        </ResponsiveContainer>
      </ChartBox>
      <Reader
        reading={reading}
        count={data.length}
        bands
        label="Income and spending"
        valueText={(at) => `${data[at].label}: income ${moneyText(data[at].inflow, currency)}, spending ${moneyText(data[at].outflow, currency)}, net ${moneyText(data[at].net, currency)}`}
        inset={{ bottom: 0, left: AXIS_WIDTH }}
      />
    </div>
  )
}
