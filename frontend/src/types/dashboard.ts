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
  // The first day with any entry, and the first with income or spending.
  history_from: string | null
  flows_from: string | null
  income: string
  spending: string
  account_count: number
  transaction_count: number
  by_category: Array<{ complete: boolean; category_id: number | null; name: string; amount: string }>
  // Net of loan payment rows in the period; absent when there are none.
  principal_paid?: string
  principal_paid_complete?: boolean
  // Cash that left without being spending: money into fixed assets and debt
  // repaid. Net subtracts it (#1243).
  other_outflows?: OtherOutflow[]
  // Income less spending and other outflows.
  net?: string
  // After-tax net worth estimate for a personal book now (#1261).
  after_tax?: AfterTaxSummary
}

export type AfterTaxHolding = {
  account_id: number
  account_name: string
  asset_id: number
  symbol: string
  account_type: string
  tax_treatment: string
  quantity: string
  value: string
  cost?: string
  gain?: string
  term?: 'long' | 'short' | 'mixed' | ''
  long_term_gain?: string
  short_term_gain?: string
}

export type AfterTaxFillRow = {
  id: number
  date: string
  description?: string
  amount: string
}

export type AfterTaxUnknown = {
  account_id: number
  account_name: string
  asset_id: number
  symbol: string
  value: string
  rows: AfterTaxFillRow[]
}

export type AfterTaxSummary = {
  currency: string
  net_worth: string
  estimated_tax?: string
  after_tax?: string
  needs_rates: boolean
  complete: boolean
  long_term_rate?: string
  short_term_rate?: string
  long_term_gain: string
  short_term_gain: string
  unused_loss: string
  taxed_long_term_gain: string
  taxed_short_term_gain: string
  taxed_withdrawal_value: string
  holdings: AfterTaxHolding[]
  unknown_cost: AfterTaxUnknown[]
}

// OtherOutflowShare is one fixed asset's part of the Fixed assets outflow, or
// the part not attributed to any asset. Shares add up to their parent.
export type OtherOutflowShare = {
  key: string
  asset_id?: number | null
  name: string
  amount: string
  complete: boolean
}

// OtherOutflow is money out that is not spending: into fixed assets, or debt
// repaid. Net subtracts it. Fixed assets carries one share per asset and one
// for Other fixed assets (#1243).
export type OtherOutflow = {
  key: string
  name: string
  amount: string
  complete: boolean
  shares?: OtherOutflowShare[]
}

export type PrincipalPaidSummary = {
  principal_paid?: string
  complete: boolean
}

export type DashboardPeriod = 'current_month' | 'last_30d' | 'ytd'

// Chart payload types — mirror service.SpendByCategoryItem, CashFlowStep,
// NetWorthPoint. Money fields are decimal strings; parse to Number only at
// the chart boundary.
export type SpendByCategoryItem = {
  complete: boolean
  category_id: number | null
  name: string
  color?: string
  amount: string
}

// One day, week, month or quarter: the days [from, to).
export type CashFlowStep = {
  complete: boolean
  from: string // YYYY-MM-DD
  to: string
  inflow: string
  outflow: string
  other_outflows?: OtherOutflow[]
  net: string
}

export type NetWorthPoint = {
  date: string // YYYY-MM-DD, the day whose closing value this is
  total: string
  // The latest point also reflects a pending first holdings snapshot.
  complete: boolean
  // The same value split by asset kind (#374 drill-in); slices sum to total.
  by_kind?: { kind: string; value: string; complete: boolean }[]
  // What accounts already held when their history started, after the point
  // before this one. A change over a period that includes it can count those
  // balances as newly added. Accounts that share only their balance are one
  // sum without a name. A holding that never had a price has no value, which
  // leaves its opening unknown but does not stop comparing complete totals.
  joined?: { account_id?: number; name?: string; date?: string; kind?: string; value?: string }[]
}

// AssetClassAllocation mirrors backend service.KindValue (#341).
export type AssetClassAllocation = {
  kind: string
  value: string
  // false when a position of this kind had no price — `value` is a
  // partial sum (#282).
  complete: boolean
}

// AccountChange is how far a balance moved, in the account's own currency. An
// account whose balance is not known on both days is left out.
export type AccountChange = { account_id: number; change: string }

// AccountBalance mirrors backend service.AccountBalance: one account of the
// book and whose it is. Every account here counts in every figure. full_read
// says that the reader can open its transactions: it is theirs, or another
// member made it fully visible.
export type AccountBalance = {
  account_id: number
  name: string
  account_type: string
  currency: string
  // The account's cash asset, used to tell cash amounts from security units.
  primary_quote_asset_id: number
  balance: string
  // false when the balance leaves out unpriced or unconfirmed holdings.
  complete: boolean
  prices_from?: string
  balance_checked_on?: string
  owner_user_id: number
  visibility: 'reports_only' | 'full_read'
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
// monthly_equivalent are positive decimal strings (outflow sign flipped) in
// the charge's own currency.
// Read-only lens over real transactions; never a stored entity.
export type RecurringItem = {
  merchant: string
  currency: string
  cadence: 'weekly' | 'monthly' | 'annual'
  occurrences: number
  last_amount: string
  last_date: string // YYYY-MM-DD
  next_expected_date: string // YYYY-MM-DD
  monthly_equivalent: string
  // The same two in the book's currency, to add up. Null without a rate.
  reported_amount: string | null
  reported_monthly: string | null
  // 'lapsed' once the charge stopped arriving (#653); not part of the
  // monthly total.
  status: 'active' | 'lapsed'
}
