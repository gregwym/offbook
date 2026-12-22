// Mirrors backend/internal/model/categorization_rule.go.
export type MatchType = 'contains' | 'regex' | 'exact'

export const MATCH_TYPES: MatchType[] = ['contains', 'regex', 'exact']

export type CategorizationRule = {
  id: number
  user_id: number
  pattern: string
  // null: the rule keeps each matched transaction's category and only takes
  // its other actions (#553).
  category_id: number | null
  match_type: MatchType
  priority: number
  is_active: boolean
  // Merchant name written to every transaction this rule wins (#534).
  rename_merchant?: string | null
  // Hides every flow transaction this rule wins from spending, budgets and
  // merchant reports (#536). Never unhides.
  hide_matches?: boolean
  // Marks every flow transaction this rule wins reviewed, so it skips the
  // Needs review inbox (#538). Never un-reviews.
  mark_reviewed?: boolean
  // Tags added to every flow transaction this rule wins, skipping ones it
  // already has (#546). Never removes a tag.
  add_tags?: string[]
  // Conditions ANDed with the pattern (#550): only this account, and only
  // when |amount| is within [amount_min, amount_max] (decimal strings,
  // inclusive). Absent = no condition.
  account_id?: number | null
  amount_min?: string | null
  amount_max?: string | null
  created_at: string
  updated_at: string
}

export type CreateRuleInput = {
  pattern: string
  match_type: MatchType
  // Omit to keep each matched transaction's category (#553); the rule then
  // needs another action.
  category_id?: number
  priority: number
  is_active?: boolean
  // Blank clears the rename on update (#534).
  rename_merchant?: string
  hide_matches?: boolean
  mark_reviewed?: boolean
  // [] clears the rule's tags on update (#546).
  add_tags?: string[]
  // Optional conditions (#550); amounts are non-negative decimal strings.
  account_id?: number
  amount_min?: string
  amount_max?: string
}

export type UpdateRuleInput = Partial<CreateRuleInput> & {
  // Switch the rule to keeping each transaction's category (#553).
  clear_category_id?: boolean
  // Drop a condition on update (#550).
  clear_account_id?: boolean
  clear_amount_min?: boolean
  clear_amount_max?: boolean
}

export type AnalysisJobState = 'running' | 'paused' | 'completed' | 'failed' | 'discarded'
export type AnalysisJob = {
  id: number
  state: AnalysisJobState
  reanalyze?: boolean
  since?: string
  classification_prompt?: string
  total_groups: number
  completed_groups: number
  remaining_groups: number
  failed_groups: number
  batches?: number
  summary_state?: 'pending' | 'running' | 'completed' | 'failed'
  summary_error?: string
  discarded_at?: string
  discard_note?: string
  error_code?: string
  created_at: string
  updated_at: string
}

export type CategorySuggestionUsage = {
  transactions: number
  splits: number
  rules: number
  budgets: number
  subcategories: number
}

export type CategorySuggestion = {
  action: 'rename' | 'merge' | 'move'
  category_id: number
  category_slug: string
  category: string
  parent_id?: number
  parent?: string
  proposed_name?: string
  proposed_parent_id?: number
  proposed_parent?: string
  target_id?: number
  target?: string
  before: string
  after: string
  reason: string
  examples?: string[]
  usage: CategorySuggestionUsage
  confidence: number
}

export type PatternCategory = { name: string, parent_id?: number, parent_name?: string }
export type PatternOption = { id: number, name: string, budget: string, can_parent?: boolean, parent_id?: number }
export type PatternTransaction = {
  id: number
  date: string
  name: string
  bank_description: string
  amount: string
  currency: string
  account_id: number
  category_id?: number | null
}
export type PatternGroup = {
  can_keep?: boolean
  purpose?: string
  key: string
  merchant: string
  direction: string
  source: string
  account_id: number
  sample: string
  count: number
  // Rows still awaiting review that applying the group settles.
  unreviewed: number
  from: string
  to: string
  // The existing category `to` names; absent for a proposed new category.
  to_id?: number
  create?: boolean
  reliable?: boolean
  parent?: string
  parent_new?: boolean
  reason: string
  evidence?: string
  review: boolean
  // Review-only groups are not analyzed. They are marked reviewed unless the
  // owner chooses a category.
  review_only?: boolean
  // Split transactions keep a category on each part, so they take no choice here.
  mark_only?: boolean
  status?: string
  no_suggestion?: boolean
  pending?: boolean
  from_id: number
  changes_category: boolean
  changes_tags: boolean
  marks_reviewed: boolean
  amount: string
  symbol: string
  budget_from: string
  budget_to: string
  transactions?: PatternTransaction[]
  confidence?: number
  conflict?: boolean
  from_mixed?: boolean
}
// A submitted group that was not saved, and why. The others were.
export type RefusedGroup = { key: string, merchant: string, reason: string }
// Rows awaiting review across the personal book (#939).
export type ReviewInbox = { total: number }
export type ApplyResult = {
  inbox?: ReviewInbox
  model?: string
  analysis_key?: string
  pending_patterns?: number
  saved_patterns?: number
  calls?: number
  failed_tasks?: string[]
  groups?: PatternGroup[]
  refused?: RefusedGroup[]
  options?: PatternOption[]
  scanned: number
  updated: number
  skipped_manual: number
  // Per-action subsets of `updated` (#552); a row counts once per action.
  recategorized?: number
  renamed?: number
  hidden?: number
  marked_reviewed?: number
  tagged?: number
  // true when nothing was written; `updated` and the per-action counts then
  // describe what would change.
  dry_run?: boolean
  // Id of the committed run, for undo (#565). Absent on a dry run and when
  // nothing changed.
  run_id?: number
  // Start of a re-analysis (#954). Send it back with every later call.
  scan_rows?: {
    transaction_id: number
    pair_id?: number
    status: string
    current?: string
    proposed?: string
    reason?: string
    model?: string
    model_reason?: string
  }[]
  default_prompt?: string
  classification_prompt?: string
  reanalyze_since?: string
  estimate?: AnalysisEstimate
  analysis_job?: AnalysisJob
  analysis_round?: AnalysisJob
  discard_note?: string
  category_suggestions?: CategorySuggestion[]
}

// Labeled guess shown before a re-analysis. usd is absent when the model
// has no known price.
export type AnalysisEstimate = {
  patterns: number
  calls: number
  input_tokens: number
  output_tokens: number
  effort: string
  usd?: number
}

// Mirrors model.RuleApplyRun — a committed apply run that can be undone
// (#565). rows_restored/rows_kept are set once it is undone.
export type RuleApplyRun = {
  id: number
  scope: ApplyScope
  rows_changed: number
  created_at: string
  undone_at?: string
  rows_restored?: number
  rows_kept?: number
  retained_categories?: number
}

export type ApplyScope = 'organize' | 'auto' | 'all' | 'uncategorized' | 'plaid_default'

// Mirrors service.DraftPreview — POST /categorization-rules/preview.
export type DraftPreview = {
  scanned: number
  matched: number
  would_change: number
  // Matched rows whose category the draft would change (#552).
  would_recategorize: number
  // Matched rows whose merchant the draft's rename would change (#534).
  would_rename: number
  // Matched rows the draft would hide (#536).
  would_hide: number
  // Matched rows the draft would mark reviewed (#538).
  would_mark_reviewed: number
  // Matched rows that would gain at least one of the draft's tags (#546).
  would_tag: number
  skipped_manual: number
  samples: string[]
}
