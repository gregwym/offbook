// useScopedGoals loads and edits the goals of the active book (see README.md).
import { useCallback } from 'react'
import { contributeToGoal, createGoal, deleteGoal, listGoalContributions, listGoals, updateGoal } from '../api/savingsGoals'
import type { Answer } from '../lib/readCache'
import type { GoalContribution, SavingsGoal } from '../types/savingsGoal'
import type { Scope } from '../types/scope'
import { useAnswer } from './useAnswer'
import { useBook } from './useBook'

// GoalInput is what the goal form produces. A null date or account means the
// goal has none. Household goals never link an account.
export type GoalInput = {
  name: string
  target_amount: string
  target_date: string | null
  account_id: number | null
}

export type UseScopedGoals = {
  scope: Scope
  rows: SavingsGoal[]
  // The list was read at least once, so an empty one means no goals.
  loaded: boolean
  // It could not be read and none is known from before.
  failed: boolean
  answers: Answer<unknown>[]
  canMutate: boolean
  householdMissing: boolean
  create: (input: GoalInput) => Promise<void>
  update: (id: number, input: GoalInput) => Promise<void>
  remove: (id: number) => Promise<void>
  contribute: (id: number, amount: string) => Promise<void>
  // history lists a goal's recorded contributions, newest first (#682).
  history: (id: number) => Promise<GoalContribution[]>
  reload: () => void
}

const NONE: SavingsGoal[] = []

export function useScopedGoals(): UseScopedGoals {
  const { scope, ready, householdMissing, canMutate } = useBook()
  const goals = useAnswer(ready ? `${scope}/goals` : null, () => listGoals(scope))
  const { reload } = goals
  const saved = useCallback(
    async (write: Promise<unknown>) => {
      await write
      reload()
    },
    [reload],
  )

  return {
    scope,
    rows: goals.data ?? NONE,
    loaded: goals.data !== undefined,
    failed: goals.error != null && goals.data === undefined,
    answers: [goals],
    canMutate,
    householdMissing,
    reload,
    create: useCallback((input) => saved(createGoal(scope, input)), [saved, scope]),
    update: useCallback(
      (id, { target_date, account_id, ...rest }) =>
        saved(
          updateGoal(scope, id, {
            ...rest,
            ...(target_date ? { target_date } : { clear_target_date: true }),
            ...(account_id != null ? { account_id } : { clear_account_id: true }),
          }),
        ),
      [saved, scope],
    ),
    remove: useCallback((id) => saved(deleteGoal(scope, id)), [saved, scope]),
    contribute: useCallback((id, amount) => saved(contributeToGoal(scope, id, { amount })), [saved, scope]),
    history: useCallback((id) => listGoalContributions(scope, id), [scope]),
  }
}
