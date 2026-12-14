import type { Transaction } from '../types/transaction'

export function reviewGroups(rows: Transaction[]) {
  const groups = new Map<string, { merchant: string, row: Transaction, ids: number[] }>()
  for (const row of rows) {
    if (row.kind !== 'flow' || row.pending || row.hidden_at || row.reviewed_at || row.splits?.length || row.is_transfer ||
        row.transfer_pair_id || row.restored_after_user_delete_at || row.categorization_method === 'manual') continue
    const merchant = row.merchant_name?.trim() || row.description_clean?.trim()
    if (!merchant) continue
    const key = JSON.stringify([row.account_id, row.asset_id, row.source, row.category_id, row.amount.startsWith('-'), merchant.toUpperCase()])
    const group = groups.get(key)
    if (group) group.ids.push(row.id)
    else groups.set(key, { merchant, row, ids: [row.id] })
  }
  return [...groups.values()].filter(group => group.ids.length > 1)
}
