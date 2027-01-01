import { AmountDisplay } from './AmountDisplay'

// PrincipalPaid is the line beside spending totals for what loan payments
// paid down on the principal (#1247). It is absent when the range has no loan
// payment rows and opens the rows that make up the figure. Cash Flow names
// the kind of outflow instead, as its charts do.
export function PrincipalPaid({ name = 'Principal paid', amount, complete = true, currency, color, onOpen, className = '' }: {
  name?: string
  amount?: string
  complete?: boolean
  currency?: string
  // The chart colour it is drawn in, where a chart is next to it.
  color?: string
  onOpen?: () => void
  className?: string
}) {
  if (amount == null || amount === '') return null
  const content = (
    <>
      <span className="flex items-center gap-1.5 text-sub">
        {color && <span className="dot shrink-0" style={{ background: color }} aria-hidden="true" />}
        {name}{complete ? '' : ' *'}
      </span>
      <AmountDisplay amount={amount} currency={currency} className="font-medium text-ink" />
    </>
  )
  if (!onOpen) {
    return <div className={`flex items-center justify-between gap-3 text-xs ${className}`}>{content}</div>
  }
  return (
    <button type="button" onClick={onOpen} className={`flex w-full items-center justify-between gap-3 text-left text-xs hover:underline ${className}`}>
      {content}
    </button>
  )
}
