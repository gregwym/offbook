import { ArrowUpRight } from 'lucide-react'
import { Link } from 'react-router-dom'
import type { PeriodChoice } from '../../lib/period'
import { reportsHref, type InsightsReportTab } from '../../lib/reportLinks'
import type { ReportChart } from '../../lib/reports'
import type { ReportGroupBy } from '../../types/reports'
import type { Scope } from '../../types/scope'

// ReportsLink sits in the same place in the Cash flow and Spending detail
// sheets. It keeps the open book, dates, grouping and selected view.
export function ReportsLink({ scope, choice, tab, groupBy, chart }: {
  scope: Scope
  choice: PeriodChoice
  tab: InsightsReportTab
  groupBy?: ReportGroupBy
  chart?: ReportChart
}) {
  return (
    <Link to={reportsHref({ scope, choice, tab, groupBy, chart })} className="btn btn-sm">
      Reports <ArrowUpRight size={15} aria-hidden="true" />
    </Link>
  )
}
