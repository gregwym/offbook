import { type PointerEvent, useId, useState } from 'react'
import { moneyText, num, priceDigits } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'
import { ChartTip } from '../charts/chart'
import { DateDisplay } from '../DateDisplay'

const WIDTH = 86
const HEIGHT = 29

// Sparkline is the price of a holding over the period, green when it ends
// higher. Pointing at it reads one day.
export function Sparkline({ trend, currency, name }: { trend: { date: string; price: string }[]; currency: string; name: string }) {
  const fill = useId()
  const [at, setAt] = useState<number | null>(null)
  if (trend.length < 2) return null
  const values = trend.map((p) => num(p.price))
  const [low, high] = [Math.min(...values), Math.max(...values)]
  const last = values.length - 1
  const place = (v: number, i: number): [number, number] => [(i * WIDTH) / last, HEIGHT - 4 - ((v - low) / (high - low || 1)) * (HEIGHT - 7)]
  const line = values.map((v, i) => `${i ? 'L' : 'M'}${place(v, i).map((n) => n.toFixed(1)).join(' ')}`).join('')
  const color = values[last] >= values[0] ? 'var(--color-gain)' : 'var(--color-loss)'
  const on = at == null ? null : trend[at]
  return (
    <span
      className="relative mx-auto block"
      style={{ width: WIDTH }}
      onPointerMove={(e: PointerEvent) => {
        const box = e.currentTarget.getBoundingClientRect()
        setAt(Math.max(0, Math.min(last, Math.round(((e.clientX - box.left) / (box.width || 1)) * last))))
      }}
      onPointerLeave={() => setAt(null)}
    >
      <svg viewBox={`0 0 ${WIDTH} ${HEIGHT}`} role="img" aria-label={`${name} price · ${moneyText(trend[0].price, currency)} to ${moneyText(trend[last].price, currency)}`} className="block w-full">
        <defs>
          <linearGradient id={fill} x1="0" x2="0" y1="0" y2="1">
            <stop offset="0" stopColor={color} stopOpacity={0.16} />
            <stop offset="1" stopColor={color} stopOpacity={0.01} />
          </linearGradient>
        </defs>
        <path d={`${line}L${WIDTH} ${HEIGHT}H0Z`} fill={`url(#${fill})`} />
        <path d={line} fill="none" stroke={color} strokeWidth={1.6} strokeLinecap="round" strokeLinejoin="round" />
        {at != null && <circle cx={place(values[at], at)[0]} cy={place(values[at], at)[1]} r={2.75} fill={color} />}
      </svg>
      {on && (
        <span className="pointer-events-none absolute bottom-full left-1/2 z-10 mb-1.5 -translate-x-1/2">
          <ChartTip title={<DateDisplay value={on.date} />} value={<AmountDisplay amount={on.price} currency={currency} fractionDigits={priceDigits(on.price)} />} />
        </span>
      )}
    </span>
  )
}
