import { useCallback, useState } from 'react'
import { Coins, Pencil, Trash2 } from 'lucide-react'
import type { GoalContribution, SavingsGoal } from '../../types/savingsGoal'
import { ActionRow } from '../ActionRow'
import { AmountDisplay } from '../AmountDisplay'
import { ConfirmDialog } from '../ConfirmDialog'
import { DetailLine } from '../DetailLine'
import { ModalShell } from '../ModalShell'
import { GoalArt } from './GoalArt'
import { GoalHistory } from './GoalHistory'
import { GoalProgress } from './GoalProgress'

// GoalDrawer is everything about one goal, and what can be done with it.
export function GoalDrawer({ goal, account, loadHistory, onContribute, onEdit, onDelete, onClose }: {
  goal: SavingsGoal
  // The name of the account it is linked to.
  account?: string
  loadHistory: (id: number) => Promise<GoalContribution[]>
  onContribute?: () => void
  onEdit?: () => void
  onDelete?: () => Promise<void>
  onClose: () => void
}) {
  const [deleting, setDeleting] = useState(false)
  const load = useCallback(() => loadHistory(goal.id), [loadHistory, goal.id])
  return (
    <>
      <ModalShell title={goal.name} aria-label={`${goal.name} goal`} dismissable onClose={onClose}>
        <div className="sheet-body">
          <GoalArt id={goal.id} className="mb-4 h-28 rounded-lg" />
          <GoalProgress goal={goal} />
          <dl className="mt-4 divide-y divide-line border-y border-line">
            <DetailLine label="Remaining"><AmountDisplay amount={goal.remaining} currency="USD" /></DetailLine>
            {account && <DetailLine label="Linked account">{account}</DetailLine>}
          </dl>
          {(onContribute || onEdit) && (
            <div className="mt-2">
              {onContribute && <ActionRow icon={Coins} title="Contribute" sub="Add money or take some out" label={`Contribute to ${goal.name}`} onClick={onContribute} />}
              {onEdit && <ActionRow icon={Pencil} title="Edit goal" label={`Edit ${goal.name} goal`} onClick={onEdit} />}
            </div>
          )}
          <h3 className="mt-5 font-semibold">History</h3>
          {/* A contribution changes the total, so the list loads again. */}
          <GoalHistory key={goal.current_amount} goalName={goal.name} currentAmount={goal.current_amount} load={load} />
          {onDelete && (
            <button type="button" onClick={() => setDeleting(true)} aria-label={`Delete ${goal.name} goal`} className="btn btn-ghost btn-quiet-danger mt-3 -ml-2">
              <Trash2 size={16} /> Delete goal
            </button>
          )}
        </div>
      </ModalShell>
      {deleting && onDelete && (
        <ConfirmDialog title="Delete this goal?" sub={goal.name} onConfirm={async () => { await onDelete(); onClose() }} onClose={() => setDeleting(false)}>
          Its contribution history goes away. Your accounts and transactions stay.
        </ConfirmDialog>
      )}
    </>
  )
}
