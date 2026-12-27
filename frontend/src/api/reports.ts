import { apiClient, unwrap, type ApiItem } from './client'
import { inScope } from './scope'
import type { ReportOptions, ReportSummary } from '../types/reports'
import type { Scope } from '../types/scope'

// ReportSummaryParams is the summary query sent to /reports/summary. Lists of
// account and category ids are comma-separated; merchant and tag are exact
// values from /reports/options.
export type ReportSummaryParams = {
  from: string
  to: string
  interval: string
  group_by: string
  account_id?: string
  category_id?: string
  uncategorized?: 'true'
  merchant?: string
  tag?: string
}

export const getReportOptions = (scope: Scope) =>
  unwrap(apiClient.get<ApiItem<ReportOptions>>('/reports/options', inScope(scope)))

export const getReportSummary = (scope: Scope, params: ReportSummaryParams) =>
  unwrap(apiClient.get<ApiItem<ReportSummary>>('/reports/summary', inScope(scope, params)))
