import { AmountDisplay } from '../AmountDisplay'
import { type BudgetView, budgetTone } from './budgetView'

// BudgetMeter is how much of a budget is used and what that leaves. The share
// is of the budget, never "N% over": 60 of 50 is 120% used, and the other side
// already names the overspend (#706).
export function BudgetMeter({ row, currency }: Pick<BudgetView, 'row' | 'currency'>) {
  const { spend } = row
  if (!spend) return null
  const tone = budgetTone(spend.pct)
  const over = spend.remaining.startsWith('-')
  return (
    <>
      <div className="meter"><span className={tone.bar} style={{ width: `${Math.min(Math.max(spend.pct, 0), 1) * 100}%` }} /></div>
      <div className="mt-1.5 flex flex-wrap justify-between gap-x-3 text-xs">
        <span className={tone.text}>{Math.round(spend.pct * 100)}% used</span>
        <span className={over ? 'text-loss' : 'text-sub'}>
          <AmountDisplay amount={spend.remaining.replace(/^-/, '')} currency={currency} /> {over ? 'over budget' : 'remaining'}
        </span>
      </div>
    </>
  )
}
