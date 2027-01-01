// Reports API types mirror backend service/reports_service.go. Money fields
// are decimal strings; format via AmountDisplay. `every` is the granularity
// the trend actually uses, which can be coarser than the requested interval,
// or `total` when even quarterly steps exceed the server's point budget.
import type { Interval } from '../lib/period'
import type { OtherOutflow } from './dashboard'

export type ReportGroupBy = 'category' | 'merchant' | 'account'
export type ReportDirection = 'income' | 'spending' | 'net' | 'principal'
export type ReportEvery = Interval | 'total'

export type ReportGroup = {
  key: string
  id?: number | null
  name: string
  color?: string
  income: string
  spending: string
  income_complete: boolean
  spending_complete: boolean
  count?: number
}

export type ReportTrendPart = {
  key: string
  income: string
  spending: string
  income_complete: boolean
  spending_complete: boolean
}

export type ReportTrendBucket = {
  from: string
  to: string
  income: string
  spending: string
  net: string
  income_complete: boolean
  spending_complete: boolean
  // This step's part of the summary's other_outflows.
  other_outflows?: OtherOutflow[]
  parts: ReportTrendPart[]
}

export type ReportMissing = {
  currency: string
  income: string
  spending: string
  count?: number
}

export type ReportSummary = {
  from: string
  to: string
  every: ReportEvery
  group_by: ReportGroupBy
  currency: string
  income: string
  spending: string
  net: string
  income_complete: boolean
  spending_complete: boolean
  complete: boolean
  history_from: string | null
  flows_from: string | null
  // Money out that is not spending; net subtracts it. Empty when the report is
  // filtered by category, merchant or tag.
  other_outflows?: OtherOutflow[]
  // The principal of every loan payment in the range, shown beside spending.
  // Part of other_outflows; absent when there is none.
  principal_paid?: string
  principal_paid_complete?: boolean
  count?: number
  groups: ReportGroup[]
  trend: ReportTrendBucket[]
  missing?: ReportMissing[]
}

export type ReportAccountOption = { id: number; name: string }
export type ReportCategoryOption = {
  id?: number | null
  key: string
  name: string
  color?: string
  uncategorized?: boolean
}

export type ReportOptions = {
  currency: string
  history_from: string | null
  flows_from: string | null
  accounts?: ReportAccountOption[]
  categories: ReportCategoryOption[]
  merchants?: string[]
  tags?: string[]
}

// ReportDetails mirrors the /reports/transactions response.
// Amount is signed in the chosen direction: spending keeps purchases positive
// and refunds negative; income keeps money in positive; net uses the ledger
// sign. AmountTotal equals the selected summary value across all pages.
export type ReportTransaction = {
  transaction_id: number
  date: string
  merchant: string
  account_id: number
  account_name: string
  amount: string
  categories: string[]
  refund: boolean
  // Money in on a loan that pays back principal, not a merchant refund.
  principal_repayment?: boolean
  // Which part of a loan payment this row is on a principal-paid detail.
  loan_part?: 'receipt' | 'interest' | 'escrow' | 'fees'
  split: boolean
}

export type ReportDetails = {
  from: string
  to: string
  direction: ReportDirection
  group_by: ReportGroupBy
  currency: string
  data: ReportTransaction[]
  total: number
  limit: number
  offset: number
  amount_total: string
  // The part of amount_total from other members' accounts shared for reports
  // only, whose rows are not listed. Absent when that part is zero or the book is personal.
  reports_only_amount?: string
  // What a net selection subtracts on top of its rows.
  other_outflows?: OtherOutflow[]
}
