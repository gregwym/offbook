import type { LoanPreview } from './loan'
// Transaction mirrors backend model.Transaction. Money fields are decimal
// strings; format via AmountDisplay (never parse to Number). Per ADR-0013,
// the transaction's unit is `asset_id` — for cash legs it equals the
// parent account's primary_quote_asset; for trade security legs it's the
// security (AAPL, BTC, …).
export type TransactionSplit = {
  id: number
  transaction_id: number
  category_id?: number | null
  // The fixed asset this line bought, or null for "not added here" (#1243).
  fixed_asset_account_id?: number | null
  amount: string
  note?: string | null
}

export type Transaction = {
  id: number
  user_id: number
  account_id: number
  asset_id: number
  category_id?: number | null
  // The fixed asset this payment bought when its category is Fixed assets
  // (#1243). Null or absent is "not added here" (Other fixed assets).
  fixed_asset_account_id?: number | null
  // kind classifies the row (ADR-0017). 'flow' is ordinary cash movement;
  // 'opening_balance'/'adjustment' are reconciliation rows (#370) — quantity
  // facts excluded from spending/budget analytics. 'trade_leg' is one side
  // of a paired trade.
  kind: TransactionKind
  amount: string
  description?: string | null
  description_clean?: string | null
  merchant_name?: string | null
  // csv_display_name (#1117): a short readable name derived for a row
  // from a file or a bank connection. A user or rule merchant name still wins; the raw description
  // stays in the drawer.
  csv_display_name?: string | null
  // paid_through (#876): the payment app, marketplace or terminal between the
  // owner and the merchant, as the bank reports it.
  paid_through?: string | null
  // merchant_edited_at (#569): the user fixed the merchant by hand; sync and
  // rules keep it. Null/absent = the bank's (or a rule's) name.
  merchant_edited_at?: string | null
  transaction_date: string  // YYYY-MM-DD (DATE column)
  posted_date?: string | null
  source: TransactionSource
  categorization_method?: string | null
  transfer_pair_id?: number | null
  trade_partner?: Transaction
  notes?: string | null
  // total_cost (#1261): what a single-sided inflow of units cost in total, in
  // the owner's primary currency. Absent/null = not filled.
  total_cost?: string | null
  // total_cost_fillable (#1261): derived on read; an income or employee-purchase
  // inflow has no close in its window, so the edit sheet offers Total cost.
  total_cost_fillable?: boolean
  // caused_by_observation_id/acknowledged_* are reconciliation metadata
  // (#370), meaningful only on kind='adjustment'/'opening_balance' rows.
  caused_by_observation_id?: number | null
  acknowledged_at?: string | null
  acknowledged_note?: string | null
  // hidden_at (#465): the user excluded this flow row from spending, income,
  // budgets and merchant reports. Still in the list; balances are unaffected.
  hidden_at?: string | null
  // splits (#438): category allocation lines summing to amount; absent = unsplit.
  splits?: TransactionSplit[]
  // splits_need_attention (#445): the bank revised the amount so splits no
  // longer sum to it; reporting uses the parent row until re-split.
  splits_need_attention?: boolean
  // pending (#513): the bank hasn't posted this yet. The user's edits carry
  // over when it posts (the posted row adopts this one).
  pending?: boolean
  // tags (#544): user labels; metadata only, never affect spending/balances.
  tags?: string[]
  // restored_after_user_delete_at (#696): the user deleted this bank row and
  // the bank sent it again. Organize asks about it once.
  restored_after_user_delete_at?: string | null
  created_at: string
  updated_at: string
}

export const TRANSACTION_SOURCES = ['manual', 'plaid', 'csv', 'pdf'] as const
export type TransactionSource = (typeof TRANSACTION_SOURCES)[number]

export type TransactionKind = 'flow' | 'trade_leg' | 'opening_balance' | 'adjustment'

// CreateTransactionInput mirrors backend handler.createTransactionRequest.
// Per ADR-0013, no `currency` field — the asset is derived server-side
// from the parent account.
export type CreateTransactionInput = {
  account_id: number
  category_id?: number | null
  // The fixed asset a Fixed assets payment bought (#1243). Null or absent is
  // "not added here".
  fixed_asset_account_id?: number | null
  amount: string
  description?: string | null
  merchant_name?: string | null
  transaction_date: string  // YYYY-MM-DD accepted
  posted_date?: string | null
  source?: TransactionSource
  notes?: string | null
}

// ── CSV import (#330) — mirrors backend service.ImportResult ──

// ColumnMapping ties the three logical fields to source-CSV header names.
// ColumnMapping mirrors ingestion.ColumnMapping. Money comes from either one
// signed `amount` column or a `debit` (money out) + `credit` (money in) pair;
// flip_sign negates every amount, for exports that list purchases as positive
// (#542). The backend echoes the resolved mapping on every preview.
export type ColumnMapping = {
  date: string
  amount: string
  debit?: string
  credit?: string
  description: string
  // The balance after each line, when the file shows one.
  balance?: string
  flip_sign?: boolean
  // The amount column prints money in and money out alike, so what each line was
  // says which way its money went.
  unsigned?: boolean
  // Explicit date order (for example DD/MM/YYYY) when the default order fails.
  date_format?: string
  // Optional security activity columns with unfamiliar headings.
  activity?: string
  symbol?: string
  quantity?: string
  // The column with the currency of the money, or the one currency of all of it.
  currency?: string
  currency_code?: string
}

// SampleRow is one data record shown under its column headings before the
// owner maps the columns. Values stay aligned to the header positions.
export type SampleRow = {
  line: number
  values: string[]
}

export type ImportRowStatus = 'new' | 'duplicate' | 'error' | 'review' | 'report'

export type ImportReview = {
  version?: string
  preview?: boolean
  matches?: Record<number, number>
  not_covered?: number[]
  related?: number[]
  independent?: number[]
  complete?: boolean
  derive?: boolean
  absent_sold?: boolean
  // Entries a card statement does not list that stop counting. Absent takes
  // what the preview selected.
  leave_out?: number[]
  // Statement symbol or printed company name -> confirmed account ticker. In a
  // CSV, a symbol that stands for itself is a security of its own.
  symbols?: Record<string, string>
  // New symbol whose kind the file and existing assets did not settle ->
  // asset type confirmed in the preview.
  asset_kinds?: Record<string, string>
  // Source line of a CSV -> the activity that the owner chose. What AI read
  // stays with the import.
  activities?: Record<number, string>
  // Every amount of a CSV has the opposite sign.
  flip_signs?: boolean
}

export type Candidate = {
  id: number; source: string; description?: string; pending: boolean
  // Set when the shares of a whole day are the match: how many moved, and when.
  total?: string
  day?: string
  // The entries of a total that has several.
  entries?: number[]
  // The other side of a trade.
  cash?: string
}

export type ActivityEvidence = {
  id: number
  version: string
  source: string
  line: number
  booked_date: string
  // Absent for a line that moved nothing, such as a report of a balance.
  amount?: string
  asset_id: number
  transaction_id?: number
  outcome: string
  reason?: string
  candidates?: Candidate[]
  original: { description: string; raw?: string[]; reference?: string; activity?: string; cash?: string }
}

type Revision = { id: number; day: string; before: string; after: string }
export type OpeningChange = Revision & {
  asset_id: number
  symbol?: string
  start: string
  anchor: string
  proof?: string
  blocked?: string
  adjustments?: (Revision & { reason: string; observation_id?: number })[]
  effects?: (Revision & { reported: string; before_difference: string; difference: string; original?: string })[]
  current: string
  proposed: string
}

// CardCreditInfo explains new money in on a credit card. It counts as nothing
// until it has a category. RowKey names the row in a request that chooses one.
export type CardCreditInfo = {
  row_key: string
  detail: string
  category_id?: number
  category_name?: string
  needs_category?: boolean
}

// Request-only per-row category choices keyed by CardCreditInfo.row_key. These
// travel with a single preview or commit request, separate from ImportReview.
export type ImportRowCategories = Record<string, number>

export type ImportRowResult = {
  conflict?: boolean
  candidates?: Candidate[]
  match?: number
  // The lines that share one match because it equals their total.
  together?: number[]
  // The matching entry was left out before and counts again.
  restored?: boolean
  // How many units the line of the file has when the ledger has some of them
  // already. amount and cash are then what is added.
  listed?: string
  symbol?: string
  // The values are readable, but this row's activity still needs a choice in
  // the preview before it can be imported.
  needs_activity?: boolean
  // This row's activity came from AI explanation and must be carried into
  // re-preview and commit without asking the model again.
  activity_from_ai?: boolean
  // The file's own word for a line of money that nothing could read as one of
  // the activities. The line imports as it is.
  stated_activity?: string
  // Printed signed cash kept while a pending activity row shows asset units in
  // amount, so the preview can show the original values.
  original_amount?: string
  // Set when a cash row is booked in money other than the account's.
  currency?: string
  cash?: string
  early?: boolean
  // The bank first reported a balance that day, before or after this line.
  same_day?: boolean
  activity?: string
  line: number
  date: string
  amount: string
  description: string
  status: ImportRowStatus
  error?: string
  // confidence is the extractor's certainty (0–1). Deterministic CSV rows are
  // 1.0; the AI extractor (ADR-0019 phase 2) reports real values. needs_review
  // flags low-confidence new rows the UI surfaces before commit.
  confidence: number
  needs_review: boolean
  page?: number
  posted_date?: string
  source_text?: string
  source_locator?: string
  memo_lines?: string[]
  // Only on new money in on a card or loan.
  card_credit?: CardCreditInfo
}

export type StatementIssue = {
  code: string
  message: string
  page?: number
}

export type StatementPage = {
  page: number
  kind?: string
  rows?: number
  complete: boolean
  text_available?: boolean
  width?: number
  height?: number
}

export type StatementMetadata = {
  institution?: string
  account_type?: string
  account_last4?: string
  currency?: string
  period_start?: string
  period_end?: string
  closing_date?: string
  page_count: number
  processed_pages: number
  pages?: StatementPage[]
  summary?: {
    debits?: string
    credits?: string
    net?: string
    opening?: string
    closing?: string
    debit_count?: number
    credit_count?: number
  }
  balances?: Array<{ kind: string; amount: string; date?: string; page?: number }>
  credit_card?: { statement_balance?: string; minimum_payment?: string; due_date?: string }
  issues?: StatementIssue[]
  image_only_pages?: number[]
  extraction_method?: string
  target_host?: string
  model?: string
  effort?: string
}

// The columns of a CSV that are not known yet. mapping has the ones that are.
export type OpenColumns = {
  missing: string[]
  headers: string[]
  samples?: SampleRow[]
  mapping?: Partial<ColumnMapping>
  asked_ai?: boolean
  ai_failure?: string
}

export type ImportJob = {
  id: number
  account_id?: number
  status: 'processing' | 'extracted' | 'failed' | 'completed' | string
  phase: string
  source: string
  file_name?: string
  error_code?: string
  error_message?: string
  dispatch_state: 'not_sent' | 'may_have_sent' | 'received' | string
  rows_total: number
  content_hash?: string
  preview?: ImportResult
  // In the phase "columns": what the owner has to choose before a preview.
  columns?: OpenColumns
  statement?: StatementMetadata
  // Loan terms and payment breakdowns read from a loan statement (#1242).
  loan?: LoanPreview
  // List view of a pending job: Ready/Needs a look, date and key figures.
  summary?: ImportSummary
  created_at: string
  updated_at: string
  discarded_at?: string
}

export type ImportSummary = {
  state: 'reading' | 'ready' | 'needs_look' | 'failed'
  reason?: string
  statement_date?: string
  period_start?: string
  period_end?: string
  new_count: number
  closing_balance?: string
  currency?: string
  differences?: StatementDifference[]
}

export type ImportResult = {
  version?: string
  changes?: OpeningChange[]
  evidence_count?: number
  committed: boolean
  source: string
  mapping: ColumnMapping
  headers: string[]
  samples?: SampleRow[]
  total_rows: number
  new_count: number
  duplicate_count: number
  error_count: number
  review_count: number
  inserted_count: number
  rows: ImportRowResult[]
  // Lines of the file that are no transaction. They are not among the rows.
  notes?: { line: number; text: string }[]
  // AI-extraction fields (ADR-0019), absent for deterministic CSV:
  //   job_id     — the staged import job; pass to commitImportJob to apply.
  //   reconciled — null when no statement total was detected; else whether the
  //                row sum matched one.
  //   row_sum    — signed decimal sum of valid rows.
  //   doc_totals — statement totals the extractor detected.
  job_id?: number
  reconciled?: boolean | null
  // True only when the statement's own printed figures prove every row was
  // read (ingestion.RowsAddUp, or a loan's printed principal paid). Hints such
  // as source_unverified and source_mismatch are hidden only then.
  totals_prove_rows?: boolean
  row_sum?: string
  doc_totals?: string[]
  // Gap to the statement total when reconciled is false and no notice names it.
  reconcile_difference?: string
  // Opening + changes against the closing of each asset of a statement with
  // holdings. The cash has no name.
  checks?: { asset: string; opening?: string; changes: string; closing?: string; state: 'matched' | 'different' | 'unchecked'; rows: number }[]
  positions?: PositionPreview[]
  // Securities that a statement names without a ticker, and the asset each is booked to.
  assets?: ImportAssetPreview[]
  account_assets?: AccountAssetChoice[]
  // Symbols whose asset kind the owner chooses once; kind is set after choosing.
  asset_types?: ImportAssetType[]
  // Symbols of a CSV that are one security, and those it takes below zero.
  renames?: SymbolRename[]
  oversold?: Oversold[]
  // AI was asked about a CSV and gave no answer for all or part of it.
  ai_failed?: 'all' | 'part'
  // Why it gave none, as a sentence.
  ai_failure?: string
  // Holdings the account has and a holdings file leaves out (#720).
  absent?: { symbol: string; quantity: string }[]
  // Entries the ledger has and a card statement leaves out (ADR 0052).
  not_listed?: StatementReview
  closing_balance?: BalancePreview
  // Set for bank and card accounts, which statements settle by themselves.
  balance?: BalanceChange
  // Current holdings and cash of an investment account that the import
  // changes. The account's own cash has no symbol.
  moved?: { symbol?: string; before: string; after: string }[]
  positions_reconciled?: number
  adjustments_written?: number
  statement?: StatementMetadata
  loan?: LoanPreview
}

export type StatementReview = {
  // The lines add up to the statement's own totals, so none is missing.
  verified: boolean
  entries: UnlistedEntry[]
}

export type UnlistedEntry = {
  id: number
  date: string
  amount: string
  description: string
  // The statement line this entry repeats.
  like?: { date: string; description: string }
  // Another statement can still list it.
  open?: boolean
  leave_out: boolean
}

export type ImportAssetPreview = {
  source: string
  symbol: string
  name?: string
  asset_status?: 'existing' | 'new'
  in_account?: boolean
  needs_confirmation?: boolean
  // The statement repeats booked entries, so it stays with their asset.
  settled?: boolean
}

export type AccountAssetChoice = {
  symbol: string
  name?: string
}

export type ImportAssetType = {
  symbol: string
  name?: string
  kind?: string
  from_ai?: boolean
}

// The lines of symbol go to the asset to. old and now say which of the two the
// security goes by today, if AI read it.
export type SymbolRename = {
  symbol: string
  to: string
  old?: string
  now?: string
  merged: boolean
  from_ai?: boolean
}

export type Oversold = {
  symbol: string
  after: string
  // The owner said that this is right.
  settled?: boolean
  // Symbols that hold enough to be the same security.
  same?: SymbolRename[]
}

// ── Statement positions + closing balance (#375) — mirrors backend service ──

export type ReconcileEffect = {
  current_quantity: string
  // reported − current_quantity; "0" means no ledger row is written.
  adjustment: string
  kind: 'opening_balance' | 'adjustment' | 'pending' | ''
}

export type PositionPreview = {
  line: number
  symbol: string
  name?: string
  asset_kind: string
  quantity: string
  price?: string
  value?: string
  as_of: string
  confidence: number
  needs_review: boolean
  error?: string
  // 'new' = the asset is created on commit; shown so it is never silent.
  asset_status?: 'existing' | 'new'
  effect?: ReconcileEffect
  // Statement Share Units Outstanding for this holding; never added to quantity.
  unvested_quantity?: string
  // The account total exceeds the statement's holdings by exactly these units.
  unvested_explained?: boolean
}

export type BalancePreview = {
  symbol: string
  reported: string
  as_of: string
  effect: ReconcileEffect
}

// What a file or its undo does to the balance of a bank or card account.
// Zero before means the entry is new, zero after that it goes away.
export type BalanceMove = { day: string; before: string; after: string }
export type StatementDifference = {
  day: string
  kind?: string
  reported: string
  ledger: string
  difference: string
  missing_from?: string
  missing_to?: string
  // The missing days are covered by other waiting statements; saving them
  // first will check this balance again.
  deferred?: boolean
}
export type BalanceChange = {
  before: string
  after: string
  opening?: BalanceMove
  adjustments?: BalanceMove[]
  differences?: StatementDifference[]
}

export type PriorImport = {
  job_id: number
  file_name?: string
  imported_at?: string
}

// ImportHistoryEntry mirrors backend service.ImportHistoryEntry (#376).
export type ImportActivity = {
  entries: ImportHistoryEntry[]
  active: ImportJob[]
  failed: ImportJob[]
}

export type ImportHistoryEntry = {
  version?: string
  preview_available?: boolean
  changes?: OpeningChange[]
  preserved?: number
  balance?: BalanceChange
  job_id: number
  source: string
  extractor?: string
  file_name?: string
  imported_at: string
  rows_total: number
  rows_imported: number
  rows_duplicate: number
  rows_error: number
  // Entries this card statement stopped from counting.
  left_out?: number
  row_sum?: string
  doc_totals?: string[]
  // reconciled is null when the document had no statement total to compare;
  // difference is the gap to the nearest total when reconciled is false.
  reconciled: boolean | null
  difference?: string
  statement_date?: string
  period_start?: string
  period_end?: string
  // Undo (IMP-01): undone_at is set once the import's rows were removed;
  // can_undo is false for undone or legacy imports with no linked rows, and
  // for an older import while undo_blocked_by (a newer import that recorded
  // the account's balance) still stands — undo that one first.
  undone_at?: string
  rows_undone?: number
  can_undo: boolean
  undo_blocked_by?: number
}

// UpdateTransactionInput: sparse patch. `clear_category: true` with a null
// `category_id` uncategorizes; a non-null `category_id` sets it; absent both
// leaves the category alone.
export type UpdateTransactionInput = {
  category_id?: number | null
  clear_category?: boolean
  // The fixed asset a Fixed assets payment bought (#1243). Omitted keeps it,
  // null clears it, and a value picks that asset.
  fixed_asset_account_id?: number | null
  amount?: string
  description?: string | null
  merchant_name?: string | null
  transaction_date?: string
  posted_date?: string | null
  notes?: string | null
  // true hides the row from spending/budget reports, false unhides it (#465).
  hidden?: boolean
  // Replaces the row's tags (#544); [] clears them.
  tags?: string[]
  // total_cost (#1261): set what a single-sided inflow cost in total, or clear it.
  total_cost?: string
  clear_total_cost?: boolean
}

// TagCount is one of the user's tags and how many transactions carry it (#544).
export type TagCount = { name: string; count: number }

// Bulk edit (#567): exactly one action over the selected rows.
export type BulkEditAction = { category_id: number } | { clear_category: true } | { hidden: boolean }

// CategoryEdit says how many other transactions of the merchant took over a
// category. The receipt undoes the edit with all of them.
export type CategoryEdit = { followed?: number; receipt_id?: number }

export type BulkEditResult = {
  updated: number
  // Other transactions of the same merchants that took over the category.
  followed?: number
  // Split parents are skipped by a category edit: their category lives on the lines.
  skipped_split: number
  // Undoes the edit. Absent when nothing changed.
  receipt_id?: number
}
