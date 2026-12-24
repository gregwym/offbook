import { Cell, Pie, PieChart, ResponsiveContainer } from 'recharts'
import { share } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'
import { ChartBox } from './chart'
import { type Slice, SliceRows } from './SliceRows'
import { useParts } from './useParts'

// Donut shows parts of a whole next to their list. Pointing at or tapping a
// part, in the ring or in the list, reads it in the middle.
export function Donut({ slices, total, totalLabel, currency }: { slices: Slice[]; total: string; totalLabel: string; currency?: string }) {
  const { parts, sum, on, pick } = useParts(slices)
  const drawn = parts.filter((p) => p.value > 0)
  return (
    <div className="@container mt-4">
      <div className="grid items-center gap-x-2 gap-y-4 md:@min-[20rem]:@max-md:grid-cols-[8rem_minmax(0,1fr)] @md:gap-x-8 @md:grid-cols-[minmax(0,13rem)_minmax(0,1fr)]">
        {sum > 0 && (
          <div className="relative mx-auto w-full max-w-52">
            <ChartBox height={208}>
              <ResponsiveContainer width="100%" height="100%">
                <PieChart>
                  <Pie
                    isAnimationActive={false}
                    data={drawn}
                    dataKey="value"
                    nameKey="name"
                    innerRadius="70%"
                    outerRadius="98%"
                    startAngle={90}
                    endAngle={-270}
                    paddingAngle={drawn.length > 1 ? 1.5 : 0}
                    cornerRadius={3}
                    stroke="none"
                    onMouseEnter={(_, i) => pick.hover(drawn[i]?.key ?? null)}
                    onMouseLeave={() => pick.hover(null)}
                    onClick={(_, i) => pick.pin(drawn[i]?.key === pick.pinned ? null : drawn[i]?.key ?? null)}
                  >
                    {drawn.map((p) => <Cell key={p.key} fill={p.color} fillOpacity={on && on !== p ? 0.35 : 1} />)}
                  </Pie>
                </PieChart>
              </ResponsiveContainer>
            </ChartBox>
            <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-10 text-center md:@max-md:px-5">
              <div className="line-clamp-2 text-xs text-sub">{on ? on.name : totalLabel}</div>
              <div className="mt-0.5 text-[1.0625rem] font-semibold md:@max-md:text-sm tracking-tight text-ink"><AmountDisplay amount={on ? on.amount : total} currency={currency} /></div>
              {on && <div className="text-xs text-sub">{share(on.value, sum)}</div>}
            </div>
          </div>
        )}
        <div className={`min-w-0 ${sum <= 0 ? 'col-span-full' : ''}`}><SliceRows parts={parts} sum={sum} on={on} currency={currency} pick={pick} /></div>
      </div>
    </div>
  )
}
