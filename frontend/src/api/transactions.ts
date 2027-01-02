import { apiClient, type ApiItem, type ApiList } from './client'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'
import type {
  BulkEditAction,
  BulkEditResult,
  CategoryEdit,
  CreateTransactionInput,
  ActivityEvidence,
  TagCount,
  Transaction,
  UpdateTransactionInput,
} from '../types/transaction'

export type TransactionListFilter = {
  account_id?: number
  transaction_id?: number
  asset_id?: number
  group_trades?: boolean
  // Pass null for uncategorized-only (mapped to ?category_id=null on the wire).
  category_id?: number | null
  categorization_method?: 'plaid_default' | 'rule' | 'manual' | 'history' | 'ai' | 'guess'
  // Only transactions nobody is sure about yet, the ones Organize asks about.
  unsettled?: boolean
  from?: string  // YYYY-MM-DD
  to?: string
  search?: string
  // Exact tag (#544).
  tag?: string
  // Spending lens (#571): only rows the spending figures count; category_id
  // then matches split lines and the response carries spend_total.
  spending?: boolean
  // With spending: the exact Top merchants label.
  merchant?: string
  // With spending and category_id: more categories to match, a group
  // budget's subcategories (#596).
  subcategory_ids?: number[]
  // With spending: the fiat currency of spend_total, such as a budget's USD
  // fallback. The book currency when omitted (old links keep working).
  currency?: string
  limit?: number
  offset?: number
}

export async function listTransactions(
  f: TransactionListFilter = {},
  scope: Scope = SCOPE_PERSONAL,
): Promise<{
  items: Transaction[]
  total: number
  spend_total?: string
  spend_currency?: string
  spend_complete?: boolean
  reports_only_accounts?: number
}> {
  const params: Record<string, string | number> = {}
  if (scope === SCOPE_HOUSEHOLD) params.scope = scope
  if (f.account_id !== undefined) params.account_id = f.account_id
  if (f.transaction_id !== undefined) params.transaction_id = f.transaction_id
  if (f.asset_id !== undefined) params.asset_id = f.asset_id
  if (f.group_trades) params.group_trades = 'true'
  if (f.category_id !== undefined) {
    params.category_id = f.category_id === null ? 'null' : f.category_id
  }
  if (f.categorization_method) params.categorization_method = f.categorization_method
  if (f.unsettled) params.unsettled = 'true'
  if (f.from) params.from = f.from
  if (f.to) params.to = f.to
  if (f.search) params.search = f.search
  if (f.tag) params.tag = f.tag
  if (f.spending) params.spending = 'true'
  if (f.spending && f.merchant) params.merchant = f.merchant
  if (f.spending && f.category_id != null && f.subcategory_ids?.length) params.subcategory_ids = f.subcategory_ids.join(',')
  if (f.spending && f.currency) params.currency = f.currency
  if (f.limit !== undefined) params.limit = f.limit
  if (f.offset !== undefined) params.offset = f.offset

  const res = await apiClient.get<ApiList<Transaction> & {
    spend_total?: string
    spend_currency?: string
    spend_complete?: boolean
    reports_only_accounts?: number
  }>('/transactions', { params })
  return {
    items: res.data.data,
    total: res.data.total,
    spend_total: res.data.spend_total,
    spend_currency: res.data.spend_currency,
    spend_complete: res.data.spend_complete,
    reports_only_accounts: res.data.reports_only_accounts,
  }
}

// listTransactionTags returns the book's tags with row counts (#544).
export async function listTransactionTags(scope: Scope = SCOPE_PERSONAL): Promise<TagCount[]> {
  const res = await apiClient.get<ApiList<TagCount>>('/transactions/tags', {
    params: scope === SCOPE_HOUSEHOLD ? { scope } : undefined,
  })
  return res.data.data
}

export async function createTransaction(input: CreateTransactionInput): Promise<Transaction> {
  const res = await apiClient.post<ApiItem<Transaction>>('/transactions', input)
  return res.data.data
}

export async function updateTransaction(id: number, input: UpdateTransactionInput): Promise<Transaction> {
  const res = await apiClient.patch<ApiItem<Transaction>>(`/transactions/${id}`, input)
  return res.data.data
}

// categorizeTransaction sets the category of a transaction, or leaves it
// without one. The merchant's other transactions follow a category.
export async function categorizeTransaction(id: number, categoryID: number | null): Promise<CategoryEdit> {
  const res = await apiClient.patch<CategoryEdit>(`/transactions/${id}`, categoryID === null ? { clear_category: true } : { category_id: categoryID })
  return { followed: res.data.followed, receipt_id: res.data.receipt_id }
}

// bulkEditTransactions sets the category of, or hides/unhides, the selected
// rows in one request (#567).
export async function bulkEditTransactions(ids: number[], action: BulkEditAction): Promise<BulkEditResult> {
  const res = await apiClient.post<ApiItem<BulkEditResult>>('/transactions/bulk-edit', { ids, ...action })
  return res.data.data
}

export type SplitLineInput = {
  category_id: number | null
  amount: string
  note?: string
  // The fixed asset a Fixed assets line bought (#1243). Omitted keeps the
  // saved line's asset; null clears it.
  fixed_asset_account_id?: number | null
}

// replaceTransactionSplits sets (or, with [], clears) a transaction's category
// splits (#438). Amounts carry the parent's sign and must sum to its amount.
export async function replaceTransactionSplits(id: number, splits: SplitLineInput[]): Promise<Transaction> {
  const res = await apiClient.put<ApiItem<Transaction>>(`/transactions/${id}/splits`, { splits })
  return res.data.data
}

export async function deleteTransaction(id: number): Promise<void> {
  await apiClient.delete(`/transactions/${id}`)
}

export async function activityEvidence(accountID: number, choice?: { id: number; version: string; match: number }) {
  const path = `/accounts/${accountID}/transactions/evidence`
  const res = choice
    ? await apiClient.post<ApiList<ActivityEvidence>>(path, choice)
    : await apiClient.get<ApiList<ActivityEvidence>>(path)
  return res.data.data
}
