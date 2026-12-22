import { Bar, BarChart, Cell, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { monthLabel, type MonthTickLabel, monthTicks } from '../../lib/month'
import { AmountDisplay } from '../AmountDisplay'
import { chartLabelFill, chartLabelStrongFill, chartTooltipContentStyle, chartTooltipItemStyle, chartTooltipLabelStyle } from '../chartTheme'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { num } from './number'

// Income vs. spending trend by month (#367), readable without hover (#658):
// a legend, short month names, and each month's net as text under the bars.
// The window ends at the month the stepper is on, which is emphasized. Bar
// heights are the only Number() use; every figure shown is the API's decimal
// string through AmountDisplay.
export function CashFlowTrend({
  months: allMonths,
  currency,
  selected,
  empty = 'Not enough history yet.',
}: {
  currency?: string
  months: InsightsData['cash_flow']
  // YYYY-MM the rest of the band is showing.
  selected: string
  empty?: string
}) {
  // The window starts at the book's first month with income or spending
  // (#692): earlier months are before the user had any data, not months of
  // zero, so they're neither drawn nor listed as 0.00 — like net worth (#618).
  const first = allMonths.findIndex((m) => m.complete === false || num(m.inflow) !== 0 || num(m.outflow) !== 0)
  const months = first < 0 ? [] : allMonths.slice(first)
  const hasHistory = months.length > 0
  const trimmed = hasHistory && months.length < allMonths.length
  const ticks = monthTicks(months.map((m) => m.month.slice(0, 7)))
  const data = months.map((m) => ({
    key: m.month.slice(0, 7),
    inflow: num(m.inflow),
    outflow: -num(m.outflow),
  }))
  const dim = (key: string) => (key === selected ? 1 : 0.45)
  return (
    <div role="group" aria-label="Income vs. spending by month">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 className="text-xs font-medium uppercase tracking-wider text-gray-400">
          Income vs. spending
        </h3>
        {hasHistory && (
          <ul aria-label="Legend" className="flex gap-3 text-xs text-gray-600">
            <li className="flex items-center gap-1">
              <span aria-hidden="true" className="inline-block h-2.5 w-2.5 rounded-sm bg-emerald-500" />
              Income
            </li>
            <li className="flex items-center gap-1">
              <span aria-hidden="true" className="inline-block h-2.5 w-2.5 rounded-sm bg-red-500" />
              Spending
            </li>
          </ul>
        )}
      </div>
      {!hasHistory ? (
        <div className="mt-2 py-4 text-center text-xs text-gray-400">{empty}</div>
      ) : (
        <>
          <div aria-hidden="true">
            <ResponsiveContainer width="100%" height={140}>
              <BarChart data={data} stackOffset="sign" margin={{ top: 4, right: 4, bottom: 0, left: 4 }}>
                <XAxis
                  dataKey="key"
                  interval={0}
                  tickLine={false}
                  height={30}
                  tick={(props) => (
                    <MonthTick x={Number(props.x)} y={Number(props.y)} label={ticks[props.index]} selected={props.payload.value === selected} />
                  )}
                />
                <YAxis hide />
                <Tooltip
                  contentStyle={chartTooltipContentStyle}
                  labelStyle={chartTooltipLabelStyle}
                  itemStyle={chartTooltipItemStyle}
                  labelFormatter={(key) => monthLabel(String(key))}
                  formatter={(v) => (typeof v === 'number' ? Math.abs(v).toFixed(2) : String(v))}
                />
                <Bar isAnimationActive={false} dataKey="inflow" stackId="0" fill="#10B981" name="Income">
                  {data.map((d) => <Cell key={d.key} fillOpacity={dim(d.key)} />)}
                </Bar>
                <Bar isAnimationActive={false} dataKey="outflow" stackId="0" fill="#EF4444" name="Spending">
                  {data.map((d) => <Cell key={d.key} fillOpacity={dim(d.key)} />)}
                </Bar>
              </BarChart>
            </ResponsiveContainer>
          </div>
          {trimmed && (
            <p className="mt-1 text-xs text-gray-500">
              History starts {monthLabel(months[0].month.slice(0, 7))}.
            </p>
          )}
          <div className="mt-1 text-[11px] font-medium uppercase tracking-wider text-gray-400">Net</div>
          <ul aria-label="Net by month" className="mt-0.5 grid grid-cols-2 gap-x-5 gap-y-0.5 text-xs sm:grid-cols-3 lg:grid-cols-2">
            {months.map((m, i) => {
              const key = m.month.slice(0, 7)
              const on = key === selected
              return (
                <li
                  key={key}
                  aria-current={on ? 'date' : undefined}
                  className={`flex items-baseline justify-between gap-1 ${on ? 'font-semibold text-gray-900' : 'text-gray-500'}`}
                >
                  <span>{ticks[i].month}{m.complete === false && " · partial"}</span>
                  <AmountDisplay amount={m.net} currency={currency} signed={on} />
                </li>
              )
            })}
          </ul>
          {/* A table ignores sr-only's 1px width, so the wrapper carries it. */}
          <div className="sr-only">
          <table>
            <caption>Income, spending and net by month</caption>
            <thead>
              <tr><th scope="col">Month</th><th scope="col">Income</th><th scope="col">Spending</th><th scope="col">Net</th></tr>
            </thead>
            <tbody>
              {months.map((m) => (
                <tr key={m.month}>
                  <th scope="row">{monthLabel(m.month.slice(0, 7))}{m.complete === false && " · partial"}</th>
                  <td><AmountDisplay amount={m.inflow} currency={currency} /></td>
                  <td><AmountDisplay amount={m.outflow} currency={currency} /></td>
                  <td><AmountDisplay amount={m.net} currency={currency} /></td>
                </tr>
              ))}
            </tbody>
          </table>
          </div>
        </>
      )}
    </div>
  )
}

// MonthTick draws a short month name, with the year beneath it on the first
// tick and wherever the year changes; the selected month is bold.
function MonthTick({ x, y, label, selected }: { x: number; y: number; label?: MonthTickLabel; selected: boolean }) {
  if (!label) return null
  return (
    <text x={x} y={y + 10} textAnchor="middle" fontSize={10} fill={selected ? chartLabelStrongFill : chartLabelFill} fontWeight={selected ? 600 : 400}>
      <tspan x={x}>{label.month}</tspan>
      {label.year && <tspan x={x} dy={11}>{label.year}</tspan>}
    </text>
  )
}
