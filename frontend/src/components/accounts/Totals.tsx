import { AccountBalance } from '../AccountBalance'
import { PartialBadge } from '../PartialBadge'
import type { CurrencyTotal } from '../../lib/accountGroups'

// Subtotals renders a group's total, one line per currency when it mixes them.
export function Subtotals({ totals, liability }: { totals: CurrencyTotal[]; liability: boolean }) {
  return (
    <>
      {totals.map((t) => (
        <div key={t.currency}>
          <AccountBalance liability={liability} balance={t.amount} currency={t.currency} />
          {!t.complete && <PartialBadge />}
        </div>
      ))}
    </>
  )
}
