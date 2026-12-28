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
    // count. A trade row's effective cash is the signed trade cash the detail
    // shows next to its units, never its units or quantity × price; a stock
    // row without cash moves no money. Ordinary cash rows keep their amount.
    if (row.status !== 'new') continue
    if (['opening', 'closing', 'position'].includes(row.activity ?? '')) continue
    const cash = (row.symbol ? row.cash : row.amount)?.trim() ?? ''
    if (!cash) continue
    const negative = cash.startsWith('-')
    // Money in that already has a category is a known repayment, refund or
    // reward, not a purchase exported backwards. Trades do not vote on the
    // statement direction; their cash only adds to the totals.
    const identified = row.card_credit?.category_id != null || !!row.symbol
    if (negative) {
      moneyOut = addDecimal(moneyOut, absDecimal(cash))
      outCount++
      if (!identified) potentialOut++
    } else {
      moneyIn = addDecimal(moneyIn, cash)
      inCount++
      if (!identified) potentialIn++
    }
  }
  const suspicious = liability && !result.mapping.flip_sign && potentialIn > potentialOut
  const split = !!(result.mapping.debit || result.mapping.credit)

  return (
    <div
      role={suspicious ? 'alert' : undefined}
      className={`rounded-md border px-3 py-2 text-sm ${suspicious ? 'border-warn/30 bg-warn-wash text-warn' : 'border-line bg-muted text-body'}`}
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
        <p className="mt-1 text-xs text-sub">
          Amounts read from {result.mapping.debit ? `“${result.mapping.debit}” as money out` : ''}
          {result.mapping.debit && result.mapping.credit ? ' and ' : ''}
          {result.mapping.credit ? `“${result.mapping.credit}” as money in` : ''}.
        </p>
      )}
    </div>
  )
}
