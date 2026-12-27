import type { PeriodChoice } from './period'
import {
  withReportScope,
  writeReportChart,
  type ReportChart,
  type ReportTab,
} from './reports'
import type { ReportGroupBy } from '../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'

export type InsightsReportTab = Extract<ReportTab, 'cash-flow' | 'spending'>

// reportsHref links an Insights detail to its Reports tab in the same book.
// The period is always explicit, including This month, so a fresh link opens
// these dates rather than the recent view. Grouping and the selected chart
// follow the Insights detail that was open.
export function reportsHref({ scope, choice, tab, groupBy = 'category', chart }: {
  scope: Scope
  choice: PeriodChoice
  tab: InsightsReportTab
  groupBy?: ReportGroupBy
  chart?: ReportChart
}): string {
  const params = new URLSearchParams()
  params.set('period', choice.key)
  if (choice.key === 'custom') {
    params.set('from', choice.from)
    params.set('to', choice.to)
  }
  // A household only ever groups by category; never carry a personal group.
  const safeGroup: ReportGroupBy = scope === SCOPE_HOUSEHOLD ? 'category' : groupBy
  params.set('tab', tab)
  params.set('group_by', safeGroup)
  const withChart = chart ? writeReportChart(params, chart, tab) : params
  const scoped = withReportScope(withChart, scope)
  return `${scope === SCOPE_HOUSEHOLD ? '/h/reports' : '/reports'}?${scoped.toString()}`
}
