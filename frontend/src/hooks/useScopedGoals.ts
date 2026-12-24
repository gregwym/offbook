// useScopedGoals loads and edits the goals of the active book (see README.md).
import { useCallback, useEffect, useState } from 'react'
import { contributeToGoal, createGoal, deleteGoal, listGoalContributions, listGoals, updateGoal } from '../api/savingsGoals'
import { errMsg } from '../lib/errors'
import type { GoalContribution, SavingsGoal } from '../types/savingsGoal'
import type { Scope } from '../types/scope'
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
  error: string | null
  canMutate: boolean
  householdMissing: boolean
  create: (input: GoalInput) => Promise<void>
  update: (id: number, input: GoalInput) => Promise<void>
  remove: (id: number) => Promise<void>
  contribute: (id: number, amount: string) => Promise<void>
  // history lists a goal's recorded contributions, newest first (#682).
  history: (id: number) => Promise<GoalContribution[]>
  reload: () => Promise<void>
  clearError: () => void
}

const NONE: SavingsGoal[] = []

export function useScopedGoals(): UseScopedGoals {
  const { scope, ready, householdMissing, canMutate } = useBook()
  const [rows, setRows] = useState<SavingsGoal[] | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (!ready) return
    let cancelled = false
    listGoals(scope)
      .then((goals) => {
        if (cancelled) return
        setRows(goals)
        setError(null)
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(errMsg(e))
      })
    return () => {
      cancelled = true
    }
  }, [ready, scope])

  const reload = useCallback(async () => {
    setError(null)
    try {
      setRows(await listGoals(scope))
    } catch (e) {
      setError(errMsg(e))
    }
  }, [scope])

  const saved = useCallback(
    async (write: Promise<unknown>) => {
      await write
      await reload()
    },
    [reload],
  )

  return {
    scope,
    rows: rows ?? NONE,
    loaded: rows != null,
    error,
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
    clearError: () => setError(null),
  }
}
