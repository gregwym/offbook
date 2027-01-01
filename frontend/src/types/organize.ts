// Mirrors backend/internal/service/organize (ADR 0043, ADR 0054).

export type OrganizeTransaction = {
  id: number
  date: string
  name: string
  // The bank’s own text, also when the name is the same. Empty when it gave none.
  bank_description: string
  amount: string
  currency: string
  account_id: number
  category_id: number | null
  // Nobody is sure about its category yet.
  unsettled?: boolean
}

export type NewCategory = { name: string, parent_id?: number, parent_name?: string }

export type OrganizeGroup = {
  key: string
  merchant: string
  direction: string
  from_id: number
  // The transactions have different categories now.
  from_mixed?: boolean
  suggestion?: { category_id?: number, new?: NewCategory }
  source?: 'current' | 'rule' | 'history' | 'bank' | 'ai'
  reason?: string
  confidence?: number
  // Starts selected.
  ready: boolean
  // This merchant has several different suggestions.
  conflict?: boolean
  // The model has not answered yet.
  pending?: boolean
  transactions: OrganizeTransaction[]
}

export type OrganizeOption = {
  id: number
  name: string
  parent_id?: number
  can_parent: boolean
  // The active budget that counts this category, or ''.
  budget: string
  // Filled in from the shared category catalog for pickers; not part of the
  // /organize response.
  icon?: string | null
  color?: string | null
}

export type OrganizeRun = {
  id: number
  state: 'running' | 'paused' | 'failed' | 'done'
  // Set when the owner asked again about every transaction.
  since?: string
  total: number
  remaining: number
  failed: number
  error_code?: string
  created_at: string
  updated_at: string
}

export type BudgetMove = {
  household?: boolean
  from?: string
  to?: string
  // Both had a budget for the same period, so their limits are added together.
  added?: boolean
  // Spending already in To moves from From to To.
  existing?: boolean
}

// One change to the categories, tags or rules that the ledger gives a reason
// for (ADR 0054). It is applied or dismissed as a whole.
export type Improvement = {
  key: string
  // Names what it says, so only what the owner saw is applied.
  version: string
  kind: 'rename' | 'move' | 'merge' | 'remove' | 'file' | 'rule' | 'merge_tag' | 'remove_tag'
  subject: string
  target?: string
  reason: string
  // How many transactions change.
  count: number
  // What moves in the spending report. Without it the report stays as it is.
  impact?: {
    from: string
    to: string
    count: number
    totals: { currency: string, amount: string }[]
  }[]
  // What it does to the owner’s own and household budgets.
  budget_moves?: BudgetMove[]
  // What goes along with a category, and other members' transactions in it.
  rules?: number
  budgets?: number
  others?: number
  // The newest ones it is about. The first `count` of them change.
  transactions: OrganizeTransaction[]
  category_id?: number
  target_id?: number
}

export type OrganizeView = {
  groups: OrganizeGroup[]
  options: OrganizeOption[]
  unsettled: number
  pending: number
  model?: string
  // The owner's own rules for categories.
  preferences: string
  // The fixed rules every request starts with.
  rules: string
  run: OrganizeRun | null
  suggestions?: Improvement[]
}

export type OrganizeEstimate = {
  questions: number
  calls: number
  input_tokens: number
  output_tokens: number
  effort: string
}

// What the owner chose for some transactions: one of category_id, new and
// keep.
export type OrganizeDecision = {
  key: string
  transaction_ids: number[]
  category_id?: number
  new?: NewCategory
  keep?: boolean
}

export type OrganizeApplied = {
  // Undoes it. Absent when nothing changed.
  receipt_id?: number
  updated: number
  refused?: { key: string, reason: string }[]
  // Removed or split meanwhile, so the category does not apply to them.
  skipped?: number[]
}
