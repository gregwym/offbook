import { apiClient, unwrap, type ApiItem } from './client'
import { inScope } from './scope'
import type { ReportDetails, ReportOptions, ReportSummary } from '../types/reports'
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

export type ReportDetailParams = {
  from: string
  to: string
  direction: string
  group_by: string
  group_key?: string
  account_id?: string
  category_id?: string
  uncategorized?: 'true'
  merchant?: string
  tag?: string
  limit?: number
  offset?: number
}

export const getReportOptions = (scope: Scope) =>
  unwrap(apiClient.get<ApiItem<ReportOptions>>('/reports/options', inScope(scope)))

export const getReportSummary = (scope: Scope, params: ReportSummaryParams) =>
  unwrap(apiClient.get<ApiItem<ReportSummary>>('/reports/summary', inScope(scope, params)))

// /reports/transactions answers with the ReportDetails object directly (not
// wrapped in { data }), matching the backend handler.
export const getReportTransactions = (scope: Scope, params: ReportDetailParams): Promise<ReportDetails> =>
  apiClient.get<ReportDetails>('/reports/transactions', inScope(scope, params)).then((res) => res.data)
