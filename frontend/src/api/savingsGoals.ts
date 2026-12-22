import { apiClient, type ApiItem, type ApiList } from './client'
import { inScope } from './scope'
import type {
  ContributionInput,
  CreateGoalInput,
  GoalContribution,
  SavingsGoal,
  UpdateGoalInput,
} from '../types/savingsGoal'
import type { Scope } from '../types/scope'

export async function listGoals(scope: Scope): Promise<SavingsGoal[]> {
  const res = await apiClient.get<ApiList<SavingsGoal>>('/savings-goals', inScope(scope))
  return res.data.data
}

export async function createGoal(scope: Scope, input: CreateGoalInput): Promise<SavingsGoal> {
  const res = await apiClient.post<ApiItem<SavingsGoal>>('/savings-goals', input, inScope(scope))
  return res.data.data
}

export async function updateGoal(scope: Scope, id: number, input: UpdateGoalInput): Promise<SavingsGoal> {
  const res = await apiClient.patch<ApiItem<SavingsGoal>>(`/savings-goals/${id}`, input, inScope(scope))
  return res.data.data
}

export async function deleteGoal(scope: Scope, id: number): Promise<void> {
  await apiClient.delete(`/savings-goals/${id}`, inScope(scope))
}

export async function contributeToGoal(scope: Scope, id: number, input: ContributionInput): Promise<SavingsGoal> {
  const res = await apiClient.post<ApiItem<SavingsGoal>>(`/savings-goals/${id}/contributions`, input, inScope(scope))
  return res.data.data
}

export async function listGoalContributions(scope: Scope, id: number): Promise<GoalContribution[]> {
  const res = await apiClient.get<ApiList<GoalContribution>>(`/savings-goals/${id}/contributions`, inScope(scope))
  return res.data.data
}
