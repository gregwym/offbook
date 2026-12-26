import { Bar, BarChart, CartesianGrid, Cell, ResponsiveContainer, XAxis, YAxis } from 'recharts'
import { ChartBox, StepName } from './chart'
import { Reader } from './Reader'
import { GRID } from './style'
import type { Reading } from './useReading'

type Step = { key: string; tick: string; values: number[] }

// Up to this many steps leave room for wide bars.
const ROOMY = 16

// StackedBars shows what each step is made of. The card around it shows the
// numbers of the one being read.
export function StackedBars({ steps, colors, label, valueText, reading }: {
  steps: Step[]
  // One for each of the values.
  colors: string[]
  label: string
  valueText: (at: number) => string
  reading: Reading
}) {
  const dense = steps.length > ROOMY
  const data = steps.map((s) => ({ ...s, ...Object.fromEntries(s.values.map((v, i) => [`part${i}`, v])) }))
  const on = reading.at == null ? undefined : steps[reading.at]?.key
  return (
    <div className="relative flex flex-1 flex-col">
      <ChartBox least="min-h-42">
        <ResponsiveContainer width="100%" height="100%">
          <BarChart data={data} stackOffset="sign" barCategoryGap={dense ? '12%' : '20%'} maxBarSize={28} margin={{ top: 8, right: 0, bottom: 0, left: 0 }}>
            <CartesianGrid {...GRID} />
            <XAxis dataKey="key" interval={0} tickLine={false} axisLine={false} height={24} tick={(p) => <StepName {...p} steps={steps} on={on} dense={dense} />} />
            <YAxis hide />
            {colors.map((color, i) => (
              <Bar key={color} isAnimationActive={false} activeBar={false} dataKey={`part${i}`} stackId="all" radius={i === 0 ? [0, 0, 3, 3] : 0}>
                {steps.map((s) => <Cell key={s.key} fill={color} fillOpacity={on && on !== s.key ? 0.4 : 1} />)}
              </Bar>
            ))}
          </BarChart>
        </ResponsiveContainer>
      </ChartBox>
      <Reader reading={reading} count={steps.length} bands label={label} valueText={valueText} inset={{ bottom: 0 }} />
    </div>
  )
}
