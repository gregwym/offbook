import type { BudgetRow } from '../../hooks/useScopedBudgets'
import type { Category } from '../../types/category'

export type BudgetView = {
  row: BudgetRow
  currency: string
  category?: Category
  // Names of the subcategories a group budget also counts (#596).
  includes: string[]
}

export const budgetName = (view: Pick<BudgetView, 'row' | 'category'>) => view.category?.name ?? `#${view.row.category_id}`

// A budget turns orange close to its limit and red past it.
export function budgetTone(pct: number): { bar: string; text: string } {
  if (pct > 1) return { bar: 'bg-danger', text: 'text-loss' }
  if (pct > 0.8) return { bar: 'bg-series-3', text: 'text-warn' }
  return { bar: 'bg-chart', text: 'text-sub' }
}
