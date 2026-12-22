// Mirror of backend service/household/aggregator types.

import type { UnpricedAsset } from './account'

export type HouseholdPeriodKey = 'current_month' | 'last_30d' | 'ytd'

export type HouseholdPeriod = {
  key: HouseholdPeriodKey
  from: string
  to: string
}

export type CategorySpendingItem = {
  complete: boolean
  category_id: number | null
  name: string
  amount: string // decimal string (NUMERIC(30,18))
}

export type HouseholdMemberContribution = {
  flow_complete: boolean
  user_id: number
  role: 'owner' | 'contributor' | 'view_only'
  net_worth_contribution: string
  spending_contribution: string
  account_count: number
}

// BudgetPaceItem mirrors service/household.BudgetPaceItem.
export type BudgetPaceItem = {
  currency: string
  spending_complete: boolean
  budget_id: number
  category_id: number
  category_name: string // '' if the category is gone (#615)
  period: 'monthly' | 'weekly' | 'annual'
  budget: string
  spent: string
  carryover: string // rolled-in balance; '0' unless rollover is on
  available: string // budget + carryover
  remaining: string // available - spent
  pace: string // ratio 0..N (1.0 = on budget)
}

// GoalProgressItem mirrors service/household.GoalProgressItem.
export type GoalProgressItem = {
  goal_id: number
  name: string
  target_amount: string
  current_amount: string
  progress: string // ratio 0..1
  target_date?: string | null
}

export type HouseholdDashboard = {
  flow_complete: boolean
  period: HouseholdPeriod
  net_worth: string
  net_worth_currency: string
  // False for missing holdings, unconfirmed quantities or missing prices.
  net_worth_complete: boolean
  // Only visible missing prices. Even a partial total may have no suggestions (#751).
  net_worth_unpriced?: UnpricedAsset[]
  net_worth_prices_from?: string
  income: string
  spending: string
  account_count: number
  transaction_count: number
  by_category: CategorySpendingItem[]
  live_member_count: number
  in_grace_count: number
  members: HouseholdMemberContribution[]
}

// AssetClassAllocation mirrors service/household.AssetClassAllocation.
// `kind` is the position's asset kind (e.g. "cash", "equity", "crypto").
// `complete` is false when a position of this kind had no available price, so
// `value` is a partial sum (#282).
export type HouseholdAssetClassAllocation = {
  kind: string
  value: string
  complete: boolean
}

// NetWorthPoint mirrors service/household.NetWorthPoint. Date arrives as
// RFC3339 (e.g. "2024-01-15T00:00:00Z"); the UI slices for month buckets.
// The latest month also reflects a pending first holdings snapshot.
export type HouseholdNetWorthPoint = {
  date: string
  value: string
  complete: boolean
  by_kind?: { kind: string; value: string; complete: boolean }[]
}

// AccountSummary mirrors service/household.AccountSummary — lightweight,
// non-PII account projection used for the Insights account list band.
// Incomplete balances can reflect pending holdings or a missing price.
export type HouseholdAccountSummary = {
  balance_checked_on?: string
  account_id: number
  name: string
  account_type: string
  currency: string
  balance: string
  owner_user_id: number
  visibility: 'balance_only' | 'balance_and_txns'
  complete: boolean
  prices_from?: string
}

// HouseholdCategoryTrendItem mirrors service/household.CategoryTrendItem
// (#367) — wire-identical to the personal CategoryTrendItem shape so the
// Insights hook renders both scopes uniformly.
export type HouseholdCategoryTrendItem = {
  complete: boolean
  category_id: number | null
  name: string
  months: Array<{ month: string; amount: string }>
  this_month: string
  trailing_average: string
  // Months trailing_average averages (#692); 0 = nothing earlier.
  trailing_months: number
  // #695: partial_month = this_month is month-to-date (the month in
  // progress); it is compared with expected_by_now, the trailing average
  // pro-rated server-side to elapsed_days of days_in_month.
  partial_month?: boolean
  expected_by_now?: string
  elapsed_days?: number
  days_in_month?: number
}

// HouseholdMerchantSpendItem mirrors service/household.MerchantSpendItem
// (#367). Amount is a positive decimal string (outflow sign flipped).
export type HouseholdMerchantSpendItem = {
  complete: boolean
  merchant: string
  amount: string
  count: number
}

// HouseholdCashFlowMonth mirrors service/household.CashFlowMonth (#367).
export type HouseholdCashFlowMonth = {
  complete: boolean
  month: string
  inflow: string
  outflow: string
  net: string
}
