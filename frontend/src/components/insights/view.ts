import type { PeriodReport } from '../../hooks/usePeriodReport'
import type { InsightsData } from '../../hooks/useScopedInsights'
import type { SpendTarget } from '../../lib/categoryGroups'
import type { DateSpan, Period } from '../../lib/period'
import { spendingHref } from '../../lib/spendingLink'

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

// A refund can cancel spending without removing the transactions behind it.
// Match the same category IDs that the Transactions link will query.
export function categoryPeriodHref(
  data: InsightsData,
  days: DateSpan,
  rows: PeriodReport['categories'] | undefined,
  target: SpendTarget,
) {
  if (data.scope !== 'personal') return undefined
  const present = rows?.some(({ category_id: id }) =>
    id === target.categoryID || (id != null && target.subcategoryIDs?.includes(id)))
  return present ? spendingHref({ start: days.from, end: days.to, ...target, currency: data.net_worth_currency }) : undefined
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
