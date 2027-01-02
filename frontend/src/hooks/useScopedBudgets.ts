// useScopedBudgets loads and edits the budgets of the active book (see
// README.md), for the current periods or for one past month (#577).
import { useMemo } from 'react'
import { createBudget, deleteBudget, getBudgetSummary, listBudgets, listBudgetSpend, updateBudget } from '../api/budgets'
import { pastMonth } from '../lib/keptViews'
import { budgetsOn, currentMonth } from '../lib/month'
import { type PeriodChoice, monthChoice, monthOfChoice, readChoice, writeChoice } from '../lib/period'
import { todayISO } from '../lib/today'
import type { Answer } from '../lib/readCache'
import type { Budget, BudgetMonthSummary, BudgetPeriod, BudgetSpend } from '../types/budget'
import type { Scope } from '../types/scope'
import { useAnswer, useHeld } from './useAnswer'
import { useBook } from './useBook'
import { useKeptView } from './useKeptView'

// BudgetRow is a budget with its spending. spend is null for a paused budget
// and when the spending did not load.
export type BudgetRow = Budget & { spend: BudgetSpend | null }

export type BudgetInput = {
  category_id: number
  period: BudgetPeriod
  amount: string
  rollover: boolean
  rollover_start: string
  is_active: boolean
}

export type UseScopedBudgets = {
  scope: Scope
  // Month on view as YYYY-MM; null is the current period.
  month: string | null
  // The shared time choice.
  choice: PeriodChoice
  setMonth: (month: string | null) => void
  // Picks a time from the shared list, dropping any one-visit month link.
  setChoice: (next: PeriodChoice) => void
  rows: BudgetRow[]
  // The budgets were read at least once, so an empty list means none.
  loaded: boolean
  // Every budget's spending failed to load; the budgets still render.
  spendFailed: boolean
  // Month totals (#589); null while loading or when only that fetch failed
  // (summaryFailed) — the cards still render.
  summary: BudgetMonthSummary | null
  summaryFailed: boolean
  // The figures on screen are not yet those of `month`.
  loading: boolean
  // The budgets could not be read and none are known from before.
  failed: boolean
  answers: Answer<unknown>[]
  canMutate: boolean
  householdMissing: boolean
  reload: () => void
  create: (input: BudgetInput) => Promise<void>
  update: (id: number, input: BudgetInput) => Promise<void>
  remove: (id: number) => Promise<void>
}

const NONE: BudgetRow[] = []

export function useScopedBudgets(): UseScopedBudgets {
  const { scope, ready, householdMissing, canMutate } = useBook()
  // In the address, so the way back from a budget's transactions keeps it.
  const [params, setParams] = useKeptView('budgets')
  const choice = readChoice(params)
  const day = todayISO()
  // A link may name one month for this visit; otherwise Budgets shows the
  // month of the last day of the shared time, capped at this month.
  const month = pastMonth(params.get('month')) ?? monthOfChoice(choice, day)
  const on = month ?? currentMonth()
  const key = (part: string) => (ready ? `${scope}/budgets${part}` : null)
  // The budgets themselves have to load. Spending and the month's totals only
  // leave their own part of the page empty when they fail (#266), and it says so.
  const budgets = useAnswer(key(''), () => listBudgets(scope))
  const spend = useAnswer(key(`/spend/${on}`), () => listBudgetSpend(scope, budgetsOn(month)))
  const summary = useAnswer(key(`/summary/${on}`), () => getBudgetSummary(scope, month ?? undefined))
  // While another month loads, the last one stays, marked as loading.
  const shownSpend = useHeld(spend.data, scope)
  const shownSummary = useHeld(summary.data, scope)

  const rows = useMemo(() => {
    if (!budgets.data) return NONE
    const of = new Map((shownSpend ?? []).filter((s) => s.is_active).map((s) => [s.budget_id, s]))
    return budgets.data.map((b) => ({ ...b, spend: of.get(b.id) ?? null }))
  }, [budgets.data, shownSpend])

  const answers = [budgets, spend, summary]
  const reload = () => { for (const answer of answers) answer.reload() }
  const saved = async (write: Promise<unknown>) => {
    await write
    reload()
  }
  const missing = (answer: Answer<unknown>) => answer.error != null && answer.data === undefined
  const waiting = (answer: Answer<unknown>) => answer.data === undefined && answer.error == null

  return {
    scope,
    month,
    choice,
    setMonth: (next) => setParams((now) => {
      const at = new URLSearchParams(now)
      at.delete('month')
      return writeChoice(at, monthChoice(next ?? currentMonth(), day))
    }),
    setChoice: (next) => setParams((now) => {
      const at = new URLSearchParams(now)
      at.delete('month')
      return writeChoice(at, next)
    }),
    // The limits and their spending come in together.
    rows: budgets.data && waiting(spend) && !shownSpend ? NONE : rows,
    loaded: budgets.data !== undefined && !(waiting(spend) && !shownSpend),
    spendFailed: missing(spend),
    summary: missing(summary) ? null : shownSummary ?? null,
    summaryFailed: missing(summary),
    loading: waiting(budgets) || waiting(spend) || waiting(summary),
    failed: missing(budgets),
    answers,
    canMutate,
    householdMissing,
    reload,
    create: (input) => saved(createBudget(scope, input)),
    update: (id, input) => saved(updateBudget(scope, id, input)),
    remove: (id) => saved(deleteBudget(scope, id)),
  }
}
