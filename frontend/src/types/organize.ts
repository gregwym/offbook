// Mirrors backend/internal/service/organize (ADR 0043).

export type OrganizeTransaction = {
  id: number
  date: string
  name: string
  bank_description: string
  amount: string
  currency: string
  account_id: number
  category_id: number | null
  // Still in the review inbox.
  unreviewed?: boolean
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
  // Split transactions keep a category on each part.
  mark_only?: boolean
  transactions: OrganizeTransaction[]
}

export type OrganizeOption = {
  id: number
  name: string
  parent_id?: number
  can_parent: boolean
  // The active budget that counts this category, or ''.
  budget: string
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

export type CategorySuggestion = {
  action: 'rename' | 'move' | 'merge'
  category_id: number
  proposed_name?: string
  proposed_parent_id?: number
  target_id?: number
  before: string
  after: string
  reason: string
  examples?: string[]
  usage: { transactions: number }
}

export type OrganizeView = {
  groups: OrganizeGroup[]
  options: OrganizeOption[]
  inbox: number
  pending: number
  model?: string
  // The owner's own rules for categories.
  preferences: string
  // The fixed rules every request starts with.
  rules: string
  run: OrganizeRun | null
  suggestions?: CategorySuggestion[]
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
  run_id: number | null
  updated: number
  refused?: { key: string, reason: string }[]
  // Removed or split meanwhile, so the category does not apply to them.
  skipped?: number[]
}
