import { goalPercent } from '../../lib/money'
import type { SavingsGoal } from '../../types/savingsGoal'
import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'

// GoalProgress is how much of a goal is saved and by when it should be there.
export function GoalProgress({ goal }: { goal: SavingsGoal }) {
  const saved = goalPercent(goal.progress_pct)
  return (
    <>
      <div className="flex flex-wrap items-baseline gap-x-2 text-sub">
        <span className="text-[1.75rem] font-semibold leading-tight tracking-[-0.04em] text-ink"><AmountDisplay amount={goal.current_amount} currency="USD" /></span>
        <span>of <AmountDisplay amount={goal.target_amount} currency="USD" /></span>
      </div>
      <div className="meter mt-3">
        <span className={saved >= 100 ? 'bg-income' : 'bg-chart'} style={{ width: `${Math.min(Math.max(saved, 0), 100)}%` }} />
      </div>
      <div className="mt-1.5 flex flex-wrap justify-between gap-x-3 text-xs text-sub">
        <span className={saved >= 100 ? 'text-gain' : undefined}>{saved}% saved</span>
        <span>{goal.target_date ? <>By <DateDisplay value={goal.target_date} /></> : 'No target date'}</span>
      </div>
    </>
  )
}
