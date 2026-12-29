import { exactDigits, moneyParts } from '../lib/money'

// AmountDisplay shows every amount in the UI, chart axes aside.

type Props = {
  amount: string | undefined | null
  currency?: string
  // Override display precision; default is currency-default (2 for fiat).
  fractionDigits?: number
  // Keep every decimal, for units and for checks where a small difference matters.
  exact?: boolean
  // Color by sign: green in, red out.
  signed?: boolean
  // Color money in and leave money out plain, for lists where most rows are spending.
  inflow?: boolean
  showPlus?: boolean
  // A card's headline number: the cents step back.
  headline?: boolean
  className?: string
}

export function AmountDisplay({ amount, currency = 'USD', fractionDigits, exact, signed, inflow, showPlus, headline, className = '' }: Props) {
  if (amount === undefined || amount === null || amount === '') {
    return <span className={className}>—</span>
  }
  const { negative, zero, whole, rest } = moneyParts(amount, currency, exact ? exactDigits(amount, currency) : fractionDigits)
  const sign = negative ? '−' : showPlus && !zero ? '+' : ''
  const color = !signed && !inflow ? '' : !negative ? 'text-gain' : signed ? 'text-loss' : ''
  // Never break inside an amount (#563).
  return (
    <span className={['whitespace-nowrap', color, className].filter(Boolean).join(' ')}>
      {headline ? <>{sign + whole}<span className="text-[0.7em] font-medium text-sub">{rest}</span></> : sign + whole + rest}
    </span>
  )
}
