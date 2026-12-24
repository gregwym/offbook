import { AmountDisplay } from '../AmountDisplay'
import { CategoryIcon } from '../CategoryIcon'
import { PartialSpendingNote } from '../PartialSpendingNote'
import { RowLink } from '../RowLink'
import { BudgetMeter } from './BudgetMeter'
import { type BudgetView, budgetName } from './budgetView'

// BudgetLine is one budget in the list. The row opens the rest.
export function BudgetLine({ row, currency, category, includes, onOpen }: BudgetView & { onOpen: () => void }) {
  const { spend } = row
  const name = budgetName({ row, category })
  const about = [
    row.period === 'monthly' ? null : row.period === 'weekly' ? 'Weekly' : 'Annual',
    row.is_active ? null : 'Paused',
    includes.length > 0 ? `Includes ${includes.join(', ')}` : null,
  ].filter(Boolean)
  return (
    <li className="relative flex items-center gap-3 border-t border-line py-4 first:border-t-0 hover:bg-canvas lg:nth-2:border-t-0">
      <CategoryIcon category={category} size={38} />
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline justify-between gap-x-3">
          <h3 className="min-w-0 truncate font-semibold text-ink">{name}</h3>
          <span className="text-[0.8125rem] text-sub">
            {spend && <><AmountDisplay amount={spend.spent} currency={currency} className="font-semibold text-ink" /> of </>}
            <AmountDisplay amount={spend?.available ?? row.amount} currency={currency} />
          </span>
        </div>
        {about.length > 0 && <p className="text-xs text-sub">{about.join(' · ')}</p>}
        {spend && <div className="mt-2"><BudgetMeter row={row} currency={currency} /></div>}
        {spend?.spending_complete === false && <PartialSpendingNote />}
        {spend && Number(spend.carryover) > 0 && (
          <p className="mt-0.5 text-xs text-gain">Includes <AmountDisplay amount={spend.carryover} currency={currency} /> rolled over</p>
        )}
      </div>
      <RowLink wide onOpen={onOpen} label={`Open ${name} budget`} />
    </li>
  )
}
