import type { Account } from '../types/account'
import type { Category } from '../types/category'
import type { Transaction } from '../types/transaction'

// showsTotalCost reports whether the edit sheet offers "Total cost" for a
// single-sided inflow of units (#1261). It is shown when the cost is a filled
// value, when the rules cannot price the batch (transfer, uncategorized,
// opening), or when an income/employee-purchase inflow has no close in its
// window (the backend flags it as fillable). Splits price themselves.
export function showsTotalCost(
  tx: Transaction,
  account: Account | undefined,
  categoryByID: Map<number, Category>,
): boolean {
  if (tx.kind === 'trade_leg' || tx.transfer_pair_id != null) return false
  if (tx.amount.trim().startsWith('-')) return false
  if (!account || tx.asset_id === account.primary_quote_asset_id) return false
  if (tx.total_cost != null || tx.total_cost_fillable) return true
  const cat = tx.category_id != null ? categoryByID.get(tx.category_id) : undefined
  if (!cat) return true
  const parentSlug = cat.parent_id != null ? categoryByID.get(cat.parent_id)?.slug : undefined
  const priced = new Set(['income', 'investment-buys', 'stock-splits'])
  return !priced.has(cat.slug) && !(parentSlug && priced.has(parentSlug))
}
