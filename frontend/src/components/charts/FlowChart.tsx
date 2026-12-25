import { Bar, BarChart, CartesianGrid, Cell, ReferenceLine, ResponsiveContainer, XAxis, YAxis } from 'recharts'
import { moneyScale, moneyText, num } from '../../lib/money'
import type { FlowPeriod } from '../../lib/cashFlow'
import { ChartBox } from './chart'
import { Reader } from './Reader'
import { AXIS, GRID } from './style'
import type { Reading } from './useReading'

const AXIS_WIDTH = 42

// Up to this many steps leave room for two bars side by side.
const ROOMY = 16

// FlowChart stands income next to spending for each step. Many short steps
// have no room for that: income then goes up from the line and spending down.
// The card around it shows the numbers of the one being read.
export function FlowChart({ periods, currency, height, reading }: { periods: FlowPeriod[]; currency?: string; height?: number; reading: Reading }) {
  const dense = periods.length > ROOMY
  const data = periods.map((p) => ({ ...p, income: num(p.inflow), spending: num(p.outflow) * (dense ? -1 : 1) }))
  const top = Math.max(...data.flatMap((d) => [d.income, d.spending]), 1)
  const { ticks, label } = moneyScale(Math.min(0, ...data.flatMap((d) => [d.income, d.spending])), top, currency)
  const on = reading.at == null ? undefined : data[reading.at]?.key
  const faded = (key: string) => (on && on !== key ? 0.4 : 1)
  return (
    <div className="relative flex flex-1 flex-col">
      <ChartBox height={height}>
        <ResponsiveContainer width="100%" height="100%">
          <BarChart data={data} stackOffset="sign" barGap={3} barCategoryGap={dense ? '12%' : '22%'} maxBarSize={20} margin={{ top: 8, right: 0, bottom: 0, left: 0 }}>
            <CartesianGrid {...GRID} />
            {dense && <ReferenceLine y={0} stroke="var(--color-stroke)" />}
            <XAxis
              dataKey="key"
              interval={0}
              tickLine={false}
              axisLine={false}
              height={24}
              tick={(p) => {
                const at = data.findIndex((d) => d.key === p.payload.value)
                const bold = data[at]?.key === on
                // A few names, counted back from the latest so that one always shows.
                return (data.length - 1 - at) % Math.ceil(data.length / (dense ? 4 : 6)) !== 0 ? <g /> : (
                  <text x={Number(p.x)} y={Number(p.y) + 9} textAnchor={dense && at === data.length - 1 ? 'end' : 'middle'} fontSize={11} fontWeight={bold ? 650 : 400} fill={bold ? 'var(--color-ink)' : 'var(--color-sub)'}>
                    {data[at]?.tick}
                  </text>
                )
              }}
            />
            <YAxis ticks={ticks} domain={[ticks[0], ticks[ticks.length - 1]]} tickFormatter={label} tick={AXIS} tickLine={false} axisLine={false} width={AXIS_WIDTH} />
            <Bar isAnimationActive={false} activeBar={false} dataKey="income" stackId={dense ? 'flow' : 'income'} radius={dense ? 1 : [4, 4, 0, 0]}>
              {data.map((d) => <Cell key={d.key} fill="var(--color-income)" fillOpacity={faded(d.key)} />)}
            </Bar>
            <Bar isAnimationActive={false} activeBar={false} dataKey="spending" stackId={dense ? 'flow' : 'spending'} radius={dense ? 1 : [4, 4, 0, 0]}>
              {data.map((d) => <Cell key={d.key} fill="var(--color-chart)" fillOpacity={faded(d.key)} />)}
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
