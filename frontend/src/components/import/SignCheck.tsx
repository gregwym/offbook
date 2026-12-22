import { AmountDisplay } from '../AmountDisplay'
import { absDecimal, addDecimal } from '../../lib/decimal'
import type { ImportResult } from '../../types/transaction'

// A row the server identified as a non-purchase credit (repayment, refund,
// cashback/reward/statement credit/tax refund, or a chosen real category) is
// not evidence that purchases were exported backwards. Generic ambiguous
// positive rows stay in the warning count so reversed spending is still caught.
function isIdentifiedCredit(row: ImportResult['rows'][number]): boolean {
  const credit = row.card_credit
  if (!credit) return false
  if (credit.category_id != null) return true
  if (credit.treatment === 'transfer' || credit.treatment === 'refund') return true
  return ['repayment', 'refund', 'cashback', 'rewards', 'statement_credit', 'tax_refund'].includes(credit.nature)
}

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
    const identified = isIdentifiedCredit(row)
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
