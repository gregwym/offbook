import type { PeriodChoice } from './period'
import {
  writeReportChart,
  type ReportChart,
  type ReportTab,
} from './reports'
import type { ReportGroupBy } from '../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'

export type InsightsReportTab = Extract<ReportTab, 'cash-flow' | 'spending'>

// reportsHref links an Insights card to its Reports tab in the same book. The
// period is always explicit, including This month, so the link opens these
// days rather than the view Reports was left with. Grouping and chart follow
// what the card shows.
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
  params.set('tab', tab)
  params.set('group_by', groupBy)
  const withChart = chart ? writeReportChart(params, chart, tab) : params
  return `${scope === SCOPE_HOUSEHOLD ? '/h/reports' : '/reports'}?${withChart.toString()}`
}
