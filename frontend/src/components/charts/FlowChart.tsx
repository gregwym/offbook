import { Bar, BarChart, CartesianGrid, Cell, ReferenceLine, ResponsiveContainer, XAxis, YAxis } from 'recharts'
import { moneyScale, moneyText, num } from '../../lib/money'
import { outflowColor, sumOutflows, type FlowPeriod } from '../../lib/cashFlow'
import { ChartBox, StepName } from './chart'
import { Reader } from './Reader'
import { AXIS, GRID } from './style'
import type { Reading } from './useReading'

const AXIS_WIDTH = 42

// Up to this many steps leave room for two bars side by side.
const ROOMY = 16

// FlowChart stands income next to spending for each step, with the other
// outflows stacked on the spending. Many short steps have no room for that:
// income then goes up from the line and the rest down.
// The card around it shows the numbers of the one being read.
export function FlowChart({ periods, currency, height, reading }: { periods: FlowPeriod[]; currency?: string; height?: number; reading: Reading }) {
  const dense = periods.length > ROOMY
  const out = dense ? -1 : 1
  const data = periods.map((p) => ({
    ...p,
    income: num(p.inflow),
    spending: num(p.outflow) * out,
    others: Object.fromEntries((p.other_outflows ?? []).map((item) => [item.key, num(item.amount) * out])),
  }))
  const kinds = sumOutflows(periods).map((item) => item.key).filter((key) => data.some((d) => d.others[key]))
  // Bars stack by direction, so an end is the sum of what runs that way.
  const ends = data.flatMap((d) => [1, -1].map((way) => [d.spending, ...Object.values(d.others)].filter((v) => v * way > 0).reduce((sum, v) => sum + v, 0)).concat(d.income))
  const { ticks, label } = moneyScale(Math.min(0, ...ends), Math.max(...ends, 1), currency)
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
              tick={(p) => <StepName {...p} steps={data} on={on} dense={dense} />}
            />
            <YAxis ticks={ticks} domain={[ticks[0], ticks[ticks.length - 1]]} tickFormatter={label} tick={AXIS} tickLine={false} axisLine={false} width={AXIS_WIDTH} />
            <Bar isAnimationActive={false} activeBar={false} dataKey="income" stackId={dense ? 'flow' : 'income'} radius={dense ? 1 : [4, 4, 0, 0]}>
              {data.map((d) => <Cell key={d.key} fill="var(--color-income)" fillOpacity={faded(d.key)} />)}
            </Bar>
            <Bar isAnimationActive={false} activeBar={false} dataKey="spending" stackId={dense ? 'flow' : 'spending'} radius={dense ? 1 : kinds.length > 0 ? 0 : [4, 4, 0, 0]}>
              {data.map((d) => <Cell key={d.key} fill="var(--color-chart)" fillOpacity={faded(d.key)} />)}
            </Bar>
            {kinds.map((kind, i) => (
              <Bar key={kind} isAnimationActive={false} activeBar={false} dataKey={(d: (typeof data)[number]) => d.others[kind] ?? 0} stackId={dense ? 'flow' : 'spending'} radius={dense ? 1 : i < kinds.length - 1 ? 0 : [4, 4, 0, 0]}>
                {data.map((d) => <Cell key={d.key} fill={outflowColor(kind)} fillOpacity={faded(d.key)} />)}
              </Bar>
            ))}
          </BarChart>
        </ResponsiveContainer>
      </ChartBox>
      <Reader
        reading={reading}
        count={data.length}
        bands
        label="Income and spending"
        valueText={(at) => `${data[at].label}: income ${moneyText(data[at].inflow, currency)}, spending ${moneyText(data[at].outflow, currency)}, ${(data[at].other_outflows ?? []).map((item) => `${item.name.toLowerCase()} ${moneyText(item.amount, currency)}, `).join('')}net ${moneyText(data[at].net, currency)}`}
        inset={{ bottom: 0, left: AXIS_WIDTH }}
      />
    </div>
  )
}
