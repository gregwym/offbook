import { expect, it } from 'vitest'
import type { PeriodReport } from '../../hooks/usePeriodReport'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { periodOf } from '../../lib/period'
import { budgetSpend1, recurring } from '../../test/fixtures'
import { notable, upcomingTotal } from './notable'

const TODAY = '2026-10-24'
const spent = (category_id: number, name: string, amount: string, complete = true) => ({ category_id, name, amount, complete })
const flow = (outflow: string, complete = true) => ({ inflow: '0', outflow, net: `-${outflow}`, complete })

const data = (over: Partial<InsightsData> = {}) => ({
  scope: 'personal', flows_from: '2026-01-01', recurring: [], bank_disconnected: false, ...over,
}) as InsightsData

function facts(report: Partial<PeriodReport>, book: Partial<InsightsData> = {}, key: 'month' | 'last-month' | '3m' | 'all' = 'month') {
  const period = periodOf({ key }, TODAY, '2026-01-01')
  return notable(data(book), {
    period, loading: false, retry: () => {}, reload: () => {},
    report: {
      period, net_worth: null, merchants: null, principal: null, budgets: [],
      flow: [{ from: period.from, to: period.to, ...flow('700') }],
      categories: [spent(1, 'Dining', '200'), spent(2, 'Travel', '500')],
      before: { flow: flow('700'), categories: [spent(1, 'Dining', '200'), spent(2, 'Travel', '500')] },
      ...report,
    },
  }, TODAY)
}

it('says nothing on an ordinary day', () => {
  expect(facts({})).toEqual([])
  // A few dollars are not a change.
  expect(facts({ before: { flow: flow('690'), categories: [spent(1, 'Dining', '190'), spent(2, 'Travel', '500')] } })).toEqual([])
})

it('names the category that moved most the same way', () => {
  const before = { flow: flow('1200'), categories: [spent(1, 'Dining', '500'), spent(2, 'Travel', '300'), spent(3, 'Home', '400')] }
  expect(facts({ before })).toMatchObject([{ kind: 'spending', change: '-500', than: 'Sep 1 – Sep 24, 2026', most: { name: 'Home', change: '-400' } }])
})

it('compares only when both sides are whole', () => {
  const before = { flow: flow('1200'), categories: [spent(1, 'Dining', '1200')] }
  expect(facts({ before }, { flows_from: '2026-09-10' })).toEqual([])
  expect(facts({ before: { ...before, flow: flow('1200', false) } })).toEqual([])
  expect(facts({ before, categories: [spent(1, 'Dining', '200', false)] })).toEqual([])
  expect(facts({ before: null })).toEqual([])
  expect(facts({ before }, {}, 'all')).toEqual([])
})

it('shows the budget furthest over, for one month only', () => {
  const budgets = [
    { ...budgetSpend1, budget_id: 1, spent: '520', pct: 1.04 },
    { ...budgetSpend1, budget_id: 2, spent: '610.5', pct: 1.22 },
    { ...budgetSpend1, budget_id: 3, spent: '900', pct: 1.8, spending_complete: false },
  ]
  expect(facts({ budgets })).toMatchObject([{ kind: 'budget', over: '110.5', budget: { budget_id: 2 } }])
  expect(facts({ budgets }, {}, 'last-month')).toHaveLength(1)
  expect(facts({ budgets }, {}, '3m')).toEqual([])
})

it('adds up the charges of the next seven days', () => {
  const charge = (merchant: string, next_expected_date: string, last_amount: string, status: 'active' | 'lapsed' = 'active') =>
    ({ ...recurring[0], merchant, next_expected_date, last_amount, reported_amount: last_amount, status })
  const book = {
    recurring: [
      charge('Gym', '2026-10-30', '43'), charge('Rent', '2026-10-24', '2150'), charge('Later', '2026-10-31', '9'),
      charge('Late', '2026-10-23', '9'), charge('Gone', '2026-10-26', '9', 'lapsed'),
    ],
  }
  expect(facts({}, book)).toMatchObject([{ kind: 'upcoming', total: '2193', charges: [{ merchant: 'Rent' }, { merchant: 'Gym' }] }])
  // A month that is over expects nothing, and a bank out of reach may hide one that came.
  expect(facts({}, book, 'last-month')).toEqual([])
  expect(facts({}, { ...book, bank_disconnected: true })).toEqual([])
  expect(facts({}, { ...book, scope: 'household' })).toEqual([])
})

it('adds charges up in the book’s currency, or not at all without a rate', () => {
  const dollars = { ...recurring[0], last_amount: '30', reported_amount: '30' }
  const euros = { ...recurring[0], currency: 'EUR', last_amount: '20', reported_amount: '23.4' }
  expect(upcomingTotal([euros, dollars])).toBe('53.4')
  expect(upcomingTotal([{ ...euros, reported_amount: null }, dollars])).toBeNull()
})
