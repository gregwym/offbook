import type { UnpricedAsset } from './account'

// DashboardSummary mirrors backend service.DashboardSummary. Money fields
// are decimal strings; format via AmountDisplay.
export type DashboardSummary = {
  flow_complete: boolean
  period: { key: string; from: string; to: string }
  net_worth: string
  // false when a held position had no fresh price — net_worth is a
  // partial sum (#344).
  net_worth_complete: boolean
  // net_worth_unpriced names each asset the headline left out (#599): a
  // fiat entry is a missing exchange rate into net_worth_currency, anything
  // else a missing price. [] when complete.
  net_worth_unpriced?: UnpricedAsset[]
  net_worth_currency?: string
  income: string
  spending: string
  account_count: number
  transaction_count: number
  by_category: Array<{ complete: boolean; category_id: number | null; name: string; amount: string }>
}

export const DASHBOARD_PERIODS = ['current_month', 'last_30d', 'ytd'] as const
export type DashboardPeriod = (typeof DASHBOARD_PERIODS)[number]

// BudgetAlert mirrors backend service.BudgetAlert. pct is uncapped — over-
// budget rows can report > 1.0 (e.g. 1.30 = 30% over).
export type BudgetAlert = {
  currency: string
  spending_complete: boolean
  budget_id: number
  category_id: number
  category_name: string
  period: string
  spent: string
  limit: string
  pct: number
  severity: 'warning' | 'over'
}

// Chart payload types — mirror service.SpendByCategoryItem, CashFlowMonth,
// NetWorthPoint. Money fields are decimal strings; parse to Number only at
// the chart boundary.
export type SpendByCategoryItem = {
  complete: boolean
  category_id: number | null
  name: string
  color?: string
  amount: string
}

export type CashFlowMonth = {
  complete: boolean
  month: string // YYYY-MM-DD (first of month)
  inflow: string
  outflow: string
  net: string
}

export type NetWorthPoint = {
  date: string // YYYY-MM-DD (month-end)
  total: string
  // false when an asset held at this month-end had no available price, so
  // `total` is a partial sum (#282).
  complete: boolean
  // Month-end value split by asset kind (#374 drill-in); slices sum to total.
  by_kind?: { kind: string; value: string; complete: boolean }[]
}

// AssetClassAllocation mirrors backend service.AssetClassAllocation (#341).
// Wire-identical to the household aggregator's allocation row, so the
// Insights band renders both scopes from one shape.
export type AssetClassAllocation = {
  kind: string
  value: string
  // false when a position of this kind had no fresh price — `value` is a
  // partial sum (#282).
  complete: boolean
}

// CategoryTrendMonth is one month of a category's spend series. Amount is
// a positive decimal string (outflow sign flipped), zero-filled for months
// with no spend in that category.
export type CategoryTrendMonth = {
  month: string // YYYY-MM-DD (first of month)
  amount: string
}

// CategoryTrendItem mirrors backend service.CategoryTrendItem (#367):
// month-over-month spend per category plus the this-month vs.
// trailing-average comparison.
export type CategoryTrendItem = {
  complete: boolean
  category_id: number | null
  name: string
  months: CategoryTrendMonth[]
  this_month: string
  trailing_average: string
  // Months trailing_average averages: earlier months on or after the
  // book's first flow row (#692). 0 = nothing earlier to compare.
  trailing_months: number
  // #695: partial_month = this_month is month-to-date (the month in
  // progress); it is compared with expected_by_now, the trailing average
  // pro-rated server-side to elapsed_days of days_in_month.
  partial_month?: boolean
  expected_by_now?: string
  elapsed_days?: number
  days_in_month?: number
}

// MerchantSpendItem mirrors backend service.MerchantSpendItem (#367).
// Amount is a positive decimal string (outflow sign flipped).
export type MerchantSpendItem = {
  complete: boolean
  merchant: string
  amount: string
  count: number
}

// RecurringItem mirrors backend service.RecurringItem (#368) — a
// deterministically detected recurring charge. last_amount and
// monthly_equivalent are positive decimal strings (outflow sign flipped).
// Read-only lens over real transactions; never a stored entity.
export type RecurringItem = {
  merchant: string
  cadence: 'weekly' | 'monthly' | 'annual'
  occurrences: number
  last_amount: string
  last_date: string // YYYY-MM-DD
  next_expected_date: string // YYYY-MM-DD
  monthly_equivalent: string
  // 'lapsed' once the charge stopped arriving (#653); not part of the
  // monthly total.
  status: 'active' | 'lapsed'
}
