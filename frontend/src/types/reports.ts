// Reports API types mirror backend service/reports_service.go. Money fields
// are decimal strings; format via AmountDisplay. `every` is the granularity
// the trend actually uses, which can be coarser than the requested interval,
// or `total` when even quarterly steps exceed the server's point budget.
import type { Interval } from '../lib/period'

export type ReportGroupBy = 'category' | 'merchant' | 'account'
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
