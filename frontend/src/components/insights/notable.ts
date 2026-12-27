import type { InsightsData } from '../../hooks/useScopedInsights'
import { type CategoryChangeGroup, groupCategoryChanges } from '../../lib/categoryGroups'
import { addDecimal, subDecimal } from '../../lib/decimal'
import { num } from '../../lib/money'
import { addDays } from '../../lib/period'
import { dayBefore } from '../../lib/spendingLink'
import type { BudgetSpend } from '../../types/budget'
import type { RecurringItem } from '../../types/dashboard'
import { comparable, type PeriodView } from './view'

// SpendingChange is what the period's spending did against the days before,
// compared by top-level category group after aggregating each period.
export type SpendingChange = { total: string; change: string; than: string; categories: CategoryChangeGroup[] }

// Fact is one line of the summary. Each names what its detail shows.
export type Fact =
  | { kind: 'spending'; change: string; than: string; most: CategoryChangeGroup }
  | { kind: 'budget'; budget: BudgetSpend; over: string }
  | { kind: 'upcoming'; total: string | null; charges: RecurringItem[] }

// Spending that moved by less than this share is the usual up and down.
const NOTABLE = 0.05
const UPCOMING_DAYS = 7

// spendingChange is null when the comparison would not be fair: the book has no
// history that far back, or an amount on either side has no exchange rate.
export function spendingChange(view: PeriodView, data: InsightsData): SpendingChange | null {
  const before = comparable(view, data)
  const { flow, categories, period } = view.report ?? {}
  if (!before || !flow || !categories || !period?.previous) return null
  if (!before.flow.complete || flow.some((s) => !s.complete)) return null
  const all = groupCategoryChanges(data.categories ?? new Map(), categories, before.categories)
  if (all.some((c) => c.change == null)) return null
  const total = flow.reduce((sum, s) => addDecimal(sum, s.outflow), '0')
  return { total, change: subDecimal(total, before.flow.outflow), than: period.previous.label, categories: all }
}

// upcoming is the days the next charges are looked for, from today on.
export const upcoming = (today: string) => ({ from: today, to: addDays(today, UPCOMING_DAYS) })

export function upcomingCharges(data: InsightsData, today: string): RecurringItem[] {
  const { from, to } = upcoming(today)
  return (data.recurring ?? [])
    .filter((r) => r.status === 'active' && r.next_expected_date >= from && r.next_expected_date < to)
    .sort((a, b) => a.next_expected_date.localeCompare(b.next_expected_date))
}

// upcomingTotal is null when a charge has no exchange rate to add it with.
export const upcomingTotal = (charges: RecurringItem[]) =>
  charges.reduce<string | null>((sum, r) => (sum == null || r.reported_amount == null ? null : addDecimal(sum, r.reported_amount)), '0')

// notable picks what is worth a look: a real change in spending, the budget
// furthest over its limit, and charges about to come. Most days that is little
// or nothing.
export function notable(data: InsightsData, view: PeriodView, today: string): Fact[] {
  const { report } = view
  if (!report) return []
  const facts: Fact[] = []

  const spending = spendingChange(view, data)
  if (spending) {
    const moved = num(spending.change)
    const before = num(spending.total) - moved
    const most = spending.categories.find((c) => num(c.change!) * moved > 0)
    if (most && before > 0 && Math.abs(moved) >= before * NOTABLE) facts.push({ kind: 'spending', change: spending.change, than: spending.than, most })
  }

  // A budget is one month, so it says nothing about a longer period.
  if (report.period.from.slice(0, 7) === dayBefore(report.period.to).slice(0, 7)) {
    const over = (report.budgets ?? [])
      .filter((b) => b.spending_complete && b.pct > 1)
      .map((budget) => ({ budget, over: subDecimal(budget.spent, budget.available) }))
      .sort((a, b) => num(b.over) - num(a.over))[0]
    if (over) facts.push({ kind: 'budget', ...over })
  }

  // The charges are found in the owner's own transactions. With a bank out of
  // reach, one may already have come.
  if (data.scope === 'personal' && !report.period.past && !data.bank_disconnected) {
    const charges = upcomingCharges(data, today)
    if (charges.length) facts.push({ kind: 'upcoming', total: upcomingTotal(charges), charges })
  }
  return facts
}
