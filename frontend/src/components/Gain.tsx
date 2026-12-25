import { num } from '../lib/money'
import { AmountDisplay } from './AmountDisplay'

// Gain is how far a holding's value is from what it cost, as money and percent.
export function Gain({ gain, cost, currency, className = '' }: { gain: string; cost: string; currency: string; className?: string }) {
  const percent = num(cost) > 0 ? Math.abs(num(gain) / num(cost)) * 100 : null
  return (
    <span className={`${num(gain) < 0 ? 'text-loss' : 'text-gain'} ${className}`}>
      <AmountDisplay amount={gain} currency={currency} showPlus />
      {percent !== null && ` (${percent.toFixed(1)}%)`}
    </span>
  )
}
