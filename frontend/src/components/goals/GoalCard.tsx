import { Plus } from 'lucide-react'
import type { SavingsGoal } from '../../types/savingsGoal'
import { CardHeader } from '../CardHeader'
import { GoalArt } from './GoalArt'
import { GoalProgress } from './GoalProgress'

export function GoalCard({ goal, onOpen, onContribute }: {
  goal: SavingsGoal
  onOpen: () => void
  onContribute?: () => void
}) {
  return (
    <section aria-label={goal.name} className="card flex flex-col overflow-hidden">
      <GoalArt id={goal.id} className="h-26" />
      <div className="card-pad flex flex-1 flex-col">
        <CardHeader title={goal.name} detail={{ label: `Open ${goal.name} goal`, onOpen }} />
        <div className="mt-3"><GoalProgress goal={goal} /></div>
        {onContribute && (
          <button type="button" onClick={onContribute} aria-label={`Contribute to ${goal.name}`} className="btn btn-tint mt-5 self-start">
            <Plus size={15} /> Contribute
          </button>
        )}
      </div>
    </section>
  )
}
