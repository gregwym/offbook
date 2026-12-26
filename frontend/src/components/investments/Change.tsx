import { TrendingDown, TrendingUp } from 'lucide-react'
import { wholeDecimal } from '../../lib/decimal'
import { num, percentText } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'

// Whole is an amount without cents, where the exact one is a step away.
export const Whole = ({ amount, currency, showPlus, signed }: { amount: string; currency: string; showPlus?: boolean; signed?: boolean }) => (
  <AmountDisplay amount={wholeDecimal(amount)} currency={currency} fractionDigits={0} showPlus={showPlus} className={signed ? tone(amount) : ''} />
)

// GainAmount is green above zero and red below.
export const GainAmount = ({ amount, currency, className = '' }: { amount: string; currency: string; className?: string }) => (
  <AmountDisplay amount={amount} currency={currency} showPlus className={`${tone(amount)} ${className}`} />
)

const tone = (amount: string) => (num(amount) > 0 ? 'text-gain' : num(amount) < 0 ? 'text-loss' : '')

export function ReturnBadge({ value }: { value: string | null }) {
  if (value == null) return <span className="badge badge-warn">No return</span>
  const down = num(value) < 0
  const Icon = down ? TrendingDown : TrendingUp
  return <span className={`badge ${down ? 'badge-loss' : 'badge-gain'}`}><Icon size={13} aria-hidden="true" /> {percentText(value, 2, true)}</span>
}
