import type { PeriodReport } from '../../hooks/usePeriodReport'
import type { InsightsData } from '../../hooks/useScopedInsights'
import type { Period } from '../../lib/period'

// PeriodView is what the net worth, cash flow and spending cards show: the
// same days in all of them.
export type PeriodView = {
  // The days on screen. They change together with the report.
  period: Period
  // Null until the first report arrives.
  report: PeriodReport | null
  // Other days are on their way.
  loading: boolean
  retry: () => void
}

// comparable is the report for the days before, if the book already had
// income or spending when they began. A shorter history would look like a jump.
export function comparable({ report }: PeriodView, data: InsightsData): PeriodReport['before'] {
  const previous = report?.period.previous
  return previous && data.flows_from && data.flows_from <= previous.from ? report.before : null
}

// whileLoading dims a card that still shows the days before the new choice.
export const whileLoading = (view: PeriodView) => (view.report && view.loading ? 'opacity-60' : '')

// SPENDING_VIEWS are the ways to read the same spending.
export const SPENDING_VIEWS = [
  { value: 'categories', label: 'Categories' },
  { value: 'merchants', label: 'Merchants' },
  { value: 'trend', label: 'Trend' },
] as const
export type SpendingView = (typeof SPENDING_VIEWS)[number]['value']
