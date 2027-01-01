// useReportsData reads the Reports options and the summary of the chosen
// view. Every answer is kept under the scope and the full query, so a late one
// or the previous book's figures are never shown under the new choice.
import { getReportOptions, getReportSummary } from '../api/reports'
import { type ReportSummaryQuery, summaryRequestParams } from '../lib/reports'
import type { Scope } from '../types/scope'
import { useAnswer } from './useAnswer'

export const useReportOptions = (scope: Scope) =>
  useAnswer(`${scope}/reports/options`, () => getReportOptions(scope))

export const useReportSummary = (scope: Scope, query: ReportSummaryQuery | null) =>
  useAnswer(
    query && `${scope}/reports/summary/${JSON.stringify([
      query.from, query.to, query.interval, query.groupBy,
      query.filter.accounts, query.filter.categories, query.filter.merchant, query.filter.tag,
    ])}`,
    () => getReportSummary(scope, summaryRequestParams(query!)),
  )
