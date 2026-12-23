import { AmountDisplay } from '../AmountDisplay'
import { absDecimal, addDecimal } from '../../lib/decimal'
import type { ImportResult } from '../../types/transaction'

// SignCheck shows a CSV preview's money in / money out totals and lets the
// user flip every amount's sign (#542). Some card exports list purchases as
// positive; imported as-is they'd count as income. On a credit card or loan,
// where most rows should be money out, a money-in majority is called out.
export function SignCheck({
  result,
  currency,
  liability,
  flipped,
  disabled,
  onFlip,
}: {
  result: ImportResult
  currency?: string
  liability: boolean
  // flipped is the user's choice, shown at once while the re-preview loads;
  // the totals and warning follow the preview the server actually parsed.
  flipped: boolean
  disabled: boolean
  onFlip: (flip: boolean) => void
}) {
  let moneyIn = '0'
  let moneyOut = '0'
  let inCount = 0
  let outCount = 0
  let potentialIn = 0
  let potentialOut = 0
  for (const row of result.rows) {
    // Duplicates, excluded/review rows, invalid rows and non-flow rows never
    // vote on the statement's direction.
    if (row.status !== 'new' || row.symbol || !row.amount.trim()) continue
    if (['opening', 'closing', 'position'].includes(row.activity ?? '')) continue
    const negative = row.amount.trim().startsWith('-')
    // Money in that already has a category is a known repayment, refund or
    // reward, not a purchase exported backwards.
    const identified = row.card_credit?.category_id != null
    if (negative) {
      moneyOut = addDecimal(moneyOut, absDecimal(row.amount))
      outCount++
      if (!identified) potentialOut++
    } else {
      moneyIn = addDecimal(moneyIn, row.amount)
      inCount++
      if (!identified) potentialIn++
    }
  }
  const suspicious = liability && !result.mapping.flip_sign && potentialIn > potentialOut
  const split = !!(result.mapping.debit || result.mapping.credit)

  return (
    <div
      role={suspicious ? 'alert' : undefined}
      className={`rounded-md border px-3 py-2 text-sm ${suspicious ? 'border-amber-300 bg-amber-50 text-amber-900' : 'border-gray-200 bg-gray-50 text-gray-700'}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p>
          Money in <AmountDisplay amount={moneyIn} currency={currency} /> ({inCount}) · Money out{' '}
          <AmountDisplay amount={moneyOut} currency={currency} /> ({outCount})
        </p>
        <label className="flex items-center gap-1.5 text-sm font-medium">
          <input type="checkbox" checked={flipped} disabled={disabled} onChange={(e) => onFlip(e.target.checked)} />
          Flip signs
        </label>
      </div>
      {suspicious && (
        <p className="mt-1">
          Most rows are money in. On a credit card or loan, purchases should be money out. If these are purchases,
          flip the signs before importing.
        </p>
      )}
      {split && (
        <p className="mt-1 text-xs text-gray-500">
          Amounts read from {result.mapping.debit ? `“${result.mapping.debit}” as money out` : ''}
          {result.mapping.debit && result.mapping.credit ? ' and ' : ''}
          {result.mapping.credit ? `“${result.mapping.credit}” as money in` : ''}.
        </p>
      )}
    </div>
  )
}
