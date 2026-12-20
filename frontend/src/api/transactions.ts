import { apiClient, type ApiItem, type ApiList } from './client'
import type {
  BulkEditAction,
  BulkEditPrior,
  BulkEditResult,
  ColumnMapping,
  CreateTransactionInput,
  ActivityEvidence,
  ImportReview,
  ImportRowCategories,
  ImportHistoryEntry,
  ImportActivity,
  ImportJob,
  ImportResult,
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
  categorization_method?: 'plaid_default' | 'rule' | 'manual' | 'history' | 'ai'
  // false = the review inbox (unreviewed flow rows); true = reviewed rows (#424).
  reviewed?: boolean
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
  limit?: number
  offset?: number
}

export async function listTransactions(
  f: TransactionListFilter = {},
): Promise<{ items: Transaction[]; total: number; spend_total?: string }> {
  const params: Record<string, string | number> = {}
  if (f.account_id !== undefined) params.account_id = f.account_id
  if (f.transaction_id !== undefined) params.transaction_id = f.transaction_id
  if (f.asset_id !== undefined) params.asset_id = f.asset_id
  if (f.group_trades) params.group_trades = 'true'
  if (f.category_id !== undefined) {
    params.category_id = f.category_id === null ? 'null' : f.category_id
  }
  if (f.categorization_method) params.categorization_method = f.categorization_method
  if (f.reviewed !== undefined) params.reviewed = String(f.reviewed)
  if (f.from) params.from = f.from
  if (f.to) params.to = f.to
  if (f.search) params.search = f.search
  if (f.tag) params.tag = f.tag
  if (f.spending) params.spending = 'true'
  if (f.spending && f.merchant) params.merchant = f.merchant
  if (f.spending && f.category_id != null && f.subcategory_ids?.length) params.subcategory_ids = f.subcategory_ids.join(',')
  if (f.limit !== undefined) params.limit = f.limit
  if (f.offset !== undefined) params.offset = f.offset

  const res = await apiClient.get<ApiList<Transaction> & { spend_total?: string }>('/transactions', { params })
  return { items: res.data.data, total: res.data.total, spend_total: res.data.spend_total }
}

// listTransactionTags returns the user's tags with row counts (#544).
export async function listTransactionTags(): Promise<TagCount[]> {
  const res = await apiClient.get<ApiList<TagCount>>('/transactions/tags')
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

// setTransactionsReviewed marks the given rows reviewed (or undoes it) in one
// call; returns how many rows changed (#424).
export async function setTransactionsReviewed(ids: number[], reviewed: boolean): Promise<number> {
  const res = await apiClient.post<ApiItem<{ updated: number }>>('/transactions/review', { ids, reviewed })
  return res.data.data.updated
}

// bulkEditTransactions sets the category of, or hides/unhides, the selected
// rows in one request (#567). The result's undo list reverts exactly this edit.
export async function bulkEditTransactions(ids: number[], action: BulkEditAction): Promise<BulkEditResult> {
  const res = await apiClient.post<ApiItem<BulkEditResult>>('/transactions/bulk-edit', { ids, ...action })
  return res.data.data
}

// undoBulkEdit reverts a bulk edit. Rows edited since are kept, not overwritten.
export async function undoBulkEdit(undo: BulkEditPrior[]): Promise<{ restored: number; kept: number }> {
  const res = await apiClient.post<ApiItem<{ restored: number; kept: number }>>('/transactions/bulk-edit/undo', { undo })
  return res.data.data
}

export type SplitLineInput = { category_id: number | null; amount: string; note?: string }

// replaceTransactionSplits sets (or, with [], clears) a transaction's category
// splits (#438). Amounts carry the parent's sign and must sum to its amount.
export async function replaceTransactionSplits(id: number, splits: SplitLineInput[]): Promise<Transaction> {
  const res = await apiClient.put<ApiItem<Transaction>>(`/transactions/${id}/splits`, { splits })
  return res.data.data
}

export async function deleteTransaction(id: number): Promise<void> {
  await apiClient.delete(`/transactions/${id}`)
}

// ImportUnmappableError is thrown when the backend couldn't auto-detect the
// required columns (code IMPORT_UNMAPPABLE). It carries the source headers and
// the unmatched fields so the UI can render manual column pickers.
export class ImportUnmappableError extends Error {
  headers: string[]
  missing: string[]
  constructor(message: string, headers: string[], missing: string[]) {
    super(message)
    this.name = 'ImportUnmappableError'
    this.headers = headers
    this.missing = missing
  }
}

// ImportError carries the backend machine code (e.g. AI_IMPORT_UNAVAILABLE,
// IMPORT_UNSUPPORTED_TYPE) so the modal can branch — e.g. prompt the user to
// add a provider key in Settings rather than just showing a raw message.
export class ImportError extends Error {
  code: string
  data?: unknown
  constructor(message: string, code: string, data?: unknown) {
    super(message)
    this.name = 'ImportError'
    this.code = code
    this.data = data
  }
}

function asImportError(err: unknown): never {
  const body = (err as { response?: { data?: { code?: string; error?: string; data?: unknown } } })?.response?.data
  if (body?.code) {
    throw new ImportError(body.error ?? 'Import failed', body.code, body.data ?? body)
  }
  throw err
}

export async function activityEvidence(accountID: number, choice?: { id: number; version: string; match: number }) {
  const path = `/accounts/${accountID}/transactions/evidence`
  const res = choice
    ? await apiClient.post<ApiList<ActivityEvidence>>(path, choice)
    : await apiClient.get<ApiList<ActivityEvidence>>(path)
  return res.data.data
}

// listImportHistory returns the account's committed imports, newest first (#376).
export async function listImportHistory(accountID: number): Promise<ImportHistoryEntry[]> {
  const res = await apiClient.get<ApiList<ImportHistoryEntry>>(`/accounts/${accountID}/imports`)
  return res.data.data
}

// listImportActivity returns committed history and resumable work separately.
// Resumable jobs are never mixed into the undoable rows.
export async function listImportActivity(accountID: number): Promise<ImportActivity> {
  const res = await apiClient.get<ApiList<ImportHistoryEntry> & { active?: ImportJob[] }>(`/accounts/${accountID}/imports`)
  return { entries: res.data.data, active: res.data.active ?? [] }
}

// undoImport removes the rows a committed import created (IMP-01). The
// returned entry carries undone_at / rows_undone.
export async function undoImport(accountID: number, jobID: number, review?: ImportReview): Promise<ImportHistoryEntry> {
  const res = await apiClient.post<ApiItem<ImportHistoryEntry>>(`/accounts/${accountID}/imports/${jobID}/undo`, review)
  return res.data.data
}

// extractStatement starts one extraction job for the exact global target the
// user saw. Consent is never implicit: the modal only calls this after the
// explicit Send & preview click, and sends the config version bound to it.
export async function extractStatement(
  accountID: number,
  file: File,
  opts: { configVersion: string; allowDuplicate?: boolean; consent: true },
): Promise<ImportJob> {
  const form = new FormData()
  form.append('file', file)
  form.append('consent', opts.consent ? 'true' : 'false')
  form.append('config_version', opts.configVersion)
  if (opts.allowDuplicate) form.append('allow_duplicate', 'true')
  try {
    const res = await apiClient.post<ApiItem<ImportJob>>(
      `/accounts/${accountID}/transactions/import/extract`,
      form,
      { headers: { 'Content-Type': 'multipart/form-data' } },
    )
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

export async function getImportJob(jobID: number): Promise<ImportJob> {
  try {
    const res = await apiClient.get<ApiItem<ImportJob>>(`/transactions/import/jobs/${jobID}`)
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

export async function discardImportJob(jobID: number): Promise<ImportJob> {
  try {
    const res = await apiClient.post<ApiItem<ImportJob>>(`/transactions/import/jobs/${jobID}/discard`)
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

// commitImportJob applies the rows staged by a prior extractStatement call.
// No second egress — the staged rows are re-validated and inserted server-side.
// Per-row category choices travel separately from the review object.
export async function commitImportJob(
  jobID: number,
  review?: ImportReview,
  rowCategories?: ImportRowCategories,
): Promise<ImportResult> {
  try {
    const body = rowCategories && Object.keys(rowCategories).length
      ? { ...(review ?? {}), row_categories: rowCategories }
      : review
    const res = await apiClient.post<ApiItem<ImportResult>>(
      `/transactions/import/jobs/${jobID}/commit`, body,
    )
    return res.data.data
  } catch (err) {
    return asImportError(err)
  }
}

// importTransactions uploads a CSV statement into an account. commit=false
// (default) previews — the backend classifies rows and writes nothing; pass
// commit=true to insert the new rows. Optional mapping overrides the
// auto-detected column→field assignment.
export async function importTransactions(
  accountID: number,
  file: File,
  opts: {
    review?: ImportReview
    commit?: boolean
    mapping?: Partial<ColumnMapping>
    rowCategories?: ImportRowCategories
  } = {},
): Promise<ImportResult> {
  const form = new FormData()
  form.append('file', file)
  form.append('commit', opts.commit ? 'true' : 'false')
  if (opts.review) form.append('review', JSON.stringify(opts.review))
  if (opts.rowCategories && Object.keys(opts.rowCategories).length) {
    form.append('row_categories', JSON.stringify(opts.rowCategories))
  }
  if (opts.mapping?.date) form.append('date_col', opts.mapping.date)
  if (opts.mapping?.amount) form.append('amount_col', opts.mapping.amount)
  if (opts.mapping?.description) form.append('description_col', opts.mapping.description)
  if (opts.mapping?.debit) form.append('debit_col', opts.mapping.debit)
  if (opts.mapping?.credit) form.append('credit_col', opts.mapping.credit)
  if (opts.mapping?.flip_sign) form.append('flip_sign', 'true')

  try {
    const res = await apiClient.post<ApiItem<ImportResult>>(
      `/accounts/${accountID}/transactions/import`,
      form,
      // Let the browser set the multipart boundary; override the client's
      // default application/json.
      { headers: { 'Content-Type': 'multipart/form-data' } },
    )
    return res.data.data
  } catch (err) {
    const body = (err as { response?: { data?: { code?: string; headers?: string[]; missing?: string[]; error?: string } } })
      ?.response?.data
    if (body?.code === 'IMPORT_UNMAPPABLE') {
      throw new ImportUnmappableError(body.error ?? 'Could not detect columns', body.headers ?? [], body.missing ?? [])
    }
    throw err
  }
}
