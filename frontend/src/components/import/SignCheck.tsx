import { AmountDisplay } from '../AmountDisplay'
import type { ImportResult } from '../../types/transaction'
import type { signTotals } from './signTotals'

// MoneyTotals adds up the signed cash of the new rows of a CSV preview.
export function MoneyTotals({ totals: t, currency }: { totals: ReturnType<typeof signTotals>; currency?: string }) {
  return (
    <p>
      Money in <AmountDisplay amount={t.moneyIn} currency={currency} /> ({t.inCount}) · Money out{' '}
      <AmountDisplay amount={t.moneyOut} currency={currency} /> ({t.outCount})
    </p>
  )
}

// FlipSigns turns every amount of a CSV around (#542). Some card exports list
// purchases as positive; imported as-is they'd count as income.
export function FlipSigns({ flipped, disabled, onFlip }: {
  // flipped is the user's choice, shown at once while the re-preview loads;
  // the totals and warning follow the preview the server actually parsed.
  flipped: boolean
  disabled: boolean
  onFlip: (flip: boolean) => void
}) {
  return (
    <label className="flex items-center gap-1.5 text-sm font-medium">
      <input type="checkbox" checked={flipped} disabled={disabled} onChange={(e) => onFlip(e.target.checked)} />
      Flip signs
    </label>
  )
}

// SignCheck is open while a card file reads backwards or was turned around.
// Otherwise nobody has to think about signs.
export function SignCheck({ totals, currency, suspicious, ...flip }: {
  totals: ReturnType<typeof signTotals>
  currency?: string
  suspicious: boolean
} & Parameters<typeof FlipSigns>[0]) {
  return (
    <div
      role={suspicious ? 'alert' : undefined}
      className={`rounded-md border px-3 py-2 text-sm ${suspicious ? 'border-warn/30 bg-warn-wash text-warn' : 'border-line bg-muted text-body'}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <MoneyTotals totals={totals} currency={currency} />
        <FlipSigns {...flip} />
      </div>
      {suspicious && (
        <p className="mt-1">
          Most rows are money in. On a credit card or loan, purchases should be money out. If these are purchases,
          flip the signs before importing.
        </p>
      )}
    </div>
  )
}

// AmountColumns names the two columns that a CSV splits its amounts over.
export function AmountColumns({ mapping }: { mapping: ImportResult['mapping'] }) {
  if (!mapping.debit && !mapping.credit) return null
  return (
    <p className="text-xs text-sub">
      Amounts read from {mapping.debit ? `“${mapping.debit}” as money out` : ''}
      {mapping.debit && mapping.credit ? ' and ' : ''}
      {mapping.credit ? `“${mapping.credit}” as money in` : ''}.
    </p>
  )
}
