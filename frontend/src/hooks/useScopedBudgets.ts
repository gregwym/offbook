// useScopedBudgets loads and edits the budgets of the active book (see
// README.md), for the current periods or for one past month (#577).
import { useCallback, useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { createBudget, deleteBudget, getBudgetSummary, listBudgets, listBudgetSpend, updateBudget } from '../api/budgets'
import { errMsg } from '../lib/errors'
import { currentMonth } from '../lib/month'
import type { Budget, BudgetMonthSummary, BudgetPeriod, BudgetSpend } from '../types/budget'
import type { Scope } from '../types/scope'
import { useBook } from './useBook'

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
  setMonth: (month: string | null) => void
  rows: BudgetRow[]
  // The budgets were read at least once, so an empty list means none.
  loaded: boolean
  // Every budget's spending failed to load; the budgets still render.
  spendFailed: boolean
  // Month totals (#589); null while loading or when only that fetch failed
  // (summaryFailed) — the cards still render.
  summary: BudgetMonthSummary | null
  summaryFailed: boolean
  loading: boolean
  error: string | null
  canMutate: boolean
  householdMissing: boolean
  reload: () => Promise<void>
  create: (input: BudgetInput) => Promise<void>
  update: (id: number, input: BudgetInput) => Promise<void>
  remove: (id: number) => Promise<void>
  clearError: () => void
}

const NONE: BudgetRow[] = []

type Loaded = { rows: BudgetRow[]; spendFailed: boolean; summary: BudgetMonthSummary | null }

export function useScopedBudgets(): UseScopedBudgets {
  const { scope, ready, householdMissing, canMutate } = useBook()
  const [read, setRead] = useState<Loaded | null>(null)
  const [summaryFailed, setSummaryFailed] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  // In the address, so the way back from a budget's transactions keeps it.
  const [params, setParams] = useSearchParams()
  const month = pastMonth(params.get('month'))

  const show = useCallback((next: Loaded) => {
    setRead(next)
    setSummaryFailed(next.summary == null)
    setError(null)
  }, [])

  useEffect(() => {
    if (!ready) return
    let cancelled = false
    load(scope, month)
      .then((next) => {
        if (!cancelled) show(next)
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(errMsg(e))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [ready, scope, month, show])

  const reload = useCallback(async () => {
    setLoading(true)
    setError(null)
    try {
      show(await load(scope, month))
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setLoading(false)
    }
  }, [scope, month, show])

  const saved = useCallback(
    async (write: Promise<unknown>) => {
      await write
      await reload()
    },
    [reload],
  )

  return {
    scope,
    month,
    // Flag the load up front so the page doesn't show the previous month's
    // figures under the new month's label while it fetches.
    setMonth: useCallback((next) => {
      setLoading(true)
      setParams((now) => {
        const at = new URLSearchParams(now)
        if (next) at.set('month', next)
        else at.delete('month')
        return at
      }, { replace: true })
    }, [setParams]),
    rows: read?.rows ?? NONE,
    loaded: read != null,
    spendFailed: read?.spendFailed ?? false,
    summary: read?.summary ?? null,
    summaryFailed,
    loading,
    error,
    canMutate,
    householdMissing,
    reload,
    create: useCallback((input) => saved(createBudget(scope, input)), [saved, scope]),
    update: useCallback((id, input) => saved(updateBudget(scope, id, input)), [saved, scope]),
    remove: useCallback((id) => saved(deleteBudget(scope, id)), [saved, scope]),
    clearError: () => setError(null),
  }
}

// The budgets themselves have to load. Spending and the month's totals only
// leave their own part of the page empty when they fail (#266), and it says so.
async function load(scope: Scope, month: string | null): Promise<Loaded> {
  const [budgets, spend, summary] = await Promise.all([
    listBudgets(scope),
    listBudgetSpend(scope, month ? lastDayOfMonth(month) : undefined).catch(() => null),
    getBudgetSummary(scope, month ?? undefined).catch(() => null),
  ])
  const spendOf = new Map((spend ?? []).filter((s) => s.is_active).map((s) => [s.budget_id, s]))
  return { rows: budgets.map((b) => ({ ...b, spend: spendOf.get(b.id) ?? null })), spendFailed: spend == null, summary }
}

// pastMonth reads a month before this one.
const pastMonth = (month: string | null) =>
  month && /^\d{4}-(0[1-9]|1[0-2])$/.test(month) && month < currentMonth() ? month : null

// lastDayOfMonth turns YYYY-MM into its last calendar day, YYYY-MM-DD — the
// reference date for a past month's budget periods.
function lastDayOfMonth(month: string): string {
  const [y, m] = month.split('-').map(Number)
  const last = new Date(Date.UTC(y, m, 0)).getUTCDate()
  return `${month}-${String(last).padStart(2, '0')}`
}
