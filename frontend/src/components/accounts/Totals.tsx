import { AccountBalance } from '../AccountBalance'
import { PartialBadge } from '../PartialBadge'
import type { CurrencyTotal } from '../../lib/accountGroups'

export function SummaryTile({ label, amount, currency, complete, strong, liability }: {
  label: string
  amount: string
  currency: string
  complete: boolean
  strong?: boolean
  liability?: boolean
}) {
  return (
    // Phones: one card, a row per figure (label left, amount right) so a long
    // balance never squeezes. From sm up: three tiles.
    <div className="flex min-w-0 items-baseline justify-between gap-3 px-4 py-2 sm:block sm:rounded-lg sm:border sm:border-gray-200 sm:bg-surface sm:py-3">
      <dt className="text-xs font-medium uppercase tracking-wider text-gray-500">{label}</dt>
      <dd className={`${strong ? 'font-semibold text-gray-900' : 'text-gray-800'} text-sm sm:mt-0.5 sm:text-lg`}>
        <AccountBalance balance={amount} currency={currency} liability={liability} />
        {!complete && <PartialBadge />}
      </dd>
    </div>
  )
}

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
