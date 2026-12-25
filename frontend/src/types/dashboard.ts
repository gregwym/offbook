import type { UnpricedAsset } from './account'

// DashboardSummary mirrors backend service.DashboardSummary. Money fields
// are decimal strings; format via AmountDisplay.
export type DashboardSummary = {
  flow_complete: boolean
  period: { key: string; from: string; to: string }
  net_worth: string
  // False for missing holdings, unconfirmed quantities or missing prices.
  net_worth_complete: boolean
  // Only confirmed quantities can need a price or an exchange rate.
  net_worth_unpriced?: UnpricedAsset[]
  net_worth_currency?: string
  // When the oldest price in net_worth was set.
  net_worth_prices_from?: string
  income: string
  spending: string
  account_count: number
  transaction_count: number
  by_category: Array<{ complete: boolean; category_id: number | null; name: string; amount: string }>
}

export type DashboardPeriod = 'current_month' | 'last_30d' | 'ytd'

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

// How far apart the points of a net-worth trend are.
export type TrendInterval = 'day' | 'week' | 'month'

export type NetWorthPoint = {
  date: string // YYYY-MM-DD, the day whose closing value this is
  total: string
  // The latest point also reflects a pending first holdings snapshot.
  complete: boolean
  // The same value split by asset kind (#374 drill-in); slices sum to total.
  by_kind?: { kind: string; value: string; complete: boolean }[]
}

// AssetClassAllocation mirrors backend service.KindValue (#341).
export type AssetClassAllocation = {
  kind: string
  value: string
  // false when a position of this kind had no price — `value` is a
  // partial sum (#282).
  complete: boolean
}

// AccountBalance mirrors backend service.AccountBalance: one account of the
// book and whose it is. In the household book, visibility says whether its
// entries are shared or only its balance.
export type AccountBalance = {
  account_id: number
  name: string
  account_type: string
  currency: string
  balance: string
  // false when the balance leaves out unpriced or unconfirmed holdings.
  complete: boolean
  prices_from?: string
  balance_checked_on?: string
  owner_user_id: number
  visibility: 'balance_only' | 'balance_and_txns'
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
