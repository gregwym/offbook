import { apiClient, type ApiItem, type ApiList } from './client'
import { inScope } from './scope'
import type {
  Budget,
  BudgetMonthSummary,
  BudgetSpend,
  CreateBudgetInput,
  UpdateBudgetInput,
} from '../types/budget'
import type { Scope } from '../types/scope'

export async function listBudgets(scope: Scope): Promise<Budget[]> {
  const res = await apiClient.get<ApiList<Budget>>('/budgets', inScope(scope))
  return res.data.data
}

export async function createBudget(scope: Scope, input: CreateBudgetInput): Promise<Budget> {
  const res = await apiClient.post<ApiItem<Budget>>('/budgets', input, inScope(scope))
  return res.data.data
}

export async function updateBudget(scope: Scope, id: number, input: UpdateBudgetInput): Promise<Budget> {
  const res = await apiClient.patch<ApiItem<Budget>>(`/budgets/${id}`, input, inScope(scope))
  return res.data.data
}

export async function deleteBudget(scope: Scope, id: number): Promise<void> {
  await apiClient.delete(`/budgets/${id}`, inScope(scope))
}

// Every budget against its period containing on (YYYY-MM-DD, #577); omit it
// for the current periods.
export async function listBudgetSpend(scope: Scope, on?: string): Promise<BudgetSpend[]> {
  const res = await apiClient.get<ApiList<BudgetSpend>>('/budgets/spend', inScope(scope, on ? { on } : undefined))
  return res.data.data
}

// month (YYYY-MM) picks a past month (#589); omit it for the current month.
export async function getBudgetSummary(scope: Scope, month?: string): Promise<BudgetMonthSummary> {
  const res = await apiClient.get<ApiItem<BudgetMonthSummary>>('/budgets/summary', inScope(scope, month ? { month } : undefined))
  return res.data.data
}
