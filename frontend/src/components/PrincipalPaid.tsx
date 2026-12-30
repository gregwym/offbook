import { AmountDisplay } from './AmountDisplay'

// PrincipalPaid is the line beside spending totals for what loan payments
// paid down on the principal (#1247). It is absent when the range has no loan
// payment rows and opens the rows that make up the figure.
export function PrincipalPaid({ amount, complete = true, currency, onOpen, className = '' }: {
  amount?: string
  complete?: boolean
  currency?: string
  onOpen?: () => void
  className?: string
}) {
  if (amount == null || amount === '') return null
  const content = (
    <>
      <span className="text-sub">Principal paid{complete ? '' : ' *'}</span>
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
