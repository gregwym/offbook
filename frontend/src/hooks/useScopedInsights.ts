// useScopedInsights loads the Insights page for the active book (see
// README.md). Both books read the same reports; only the account list differs,
// because the household sees less about each account than its owner does.
import { useCallback, useEffect, useRef, useState } from 'react'
import { listAccounts } from '../api/accounts'
import { listCategories } from '../api/categories'
import { getAccountBalances, getAllocation, getDashboardSummary, getHistoryBounds, getRecurring } from '../api/dashboard'
import { listItems } from '../api/plaid'
import { listGoals } from '../api/savingsGoals'
import { institutionLabel } from '../lib/accountGroups'
import { errMsg } from '../lib/errors'
import type { UnpricedAsset } from '../types/account'
import type { Category } from '../types/category'
import type { AfterTaxSummary, AssetClassAllocation, RecurringItem } from '../types/dashboard'
import type { SavingsGoal } from '../types/savingsGoal'
import { SCOPE_HOUSEHOLD, type Scope } from '../types/scope'
import { useBook } from './useBook'

type InsightsAccountRow = {
  id: number
  name: string
  account_type: string
  currency: string
  balance: string
  // false when the balance leaves out unpriced or unconfirmed positions —
  // render as partial, never as a confident total (#339).
  balance_complete: boolean
  prices_from?: string
  balance_checked_on?: string
  // Where the account lives, in the same words Accounts uses
  // (institutionLabel, #659). Null in household scope: how a member's account
  // is connected is theirs to know.
  institution: string | null
  // The #370 unacknowledged-adjustment flag; personal scope only.
  needs_attention?: boolean
  // Household scope: reports_only counts in totals; full_read also names
  // merchants, recurring charges and holdings.
  visibility?: 'reports_only' | 'full_read'
  // Household scope: whose account it is.
  owner_user_id?: number
}

export type InsightsData = {
  scope: Scope
  // False until the slow summary read arrives; today's cards and the period
  // charts can show before its net worth and currency do (#1287).
  summaryReady: boolean
  net_worth: string
  // Coverage includes both balances and prices.
  net_worth_complete: boolean
  // Missing prices visible in this scope. An empty list can accompany a partial total.
  net_worth_unpriced?: UnpricedAsset[]
  net_worth_prices_from?: string
  net_worth_currency?: string
  // After-tax estimate of the headline (personal book only, absent for a household).
  after_tax?: AfterTaxSummary
  // The first day with any entry, and the first with income or spending.
  history_from: string | null
  flows_from: string | null
  categories: ReadonlyMap<number, Category>
  allocation: AssetClassAllocation[]
  goals: SavingsGoal[]
  accounts: InsightsAccountRow[]
  // Null while it is on its way: this slow read arrives after the page (#814).
  recurring: RecurringItem[] | null
  // One of the user's own banks no longer lets Offbook in, or may not, so
  // recent activity may be missing.
  bank_disconnected: boolean
  // The recurring charges could not be read, so an empty list means nothing.
  recurring_failed: boolean
}

type Result =
  | { state: 'loading' }
  | { state: 'error'; error: string }
  | { state: 'ready'; data: InsightsData }

// useScopedInsights loads what the page says about today. What belongs to the
// chosen days comes from usePeriodReport. reload reads both again in place,
// for instance after a price refresh; `version` counts those.
export function useScopedInsights(): Result & { reload: () => void; version: number; scope: Scope; ready: boolean; householdMissing: boolean } {
  const { scope, ready, householdMissing } = useBook()
  const [result, setResult] = useState<Result>({ state: 'loading' })
  const summaryRef = useRef<{ scope: Scope; data: Awaited<ReturnType<typeof getDashboardSummary>> } | null>(null)
  const [version, setVersion] = useState(0)
  const reload = useCallback(() => setVersion((n) => n + 1), [])

  useEffect(() => {
    if (!ready) return
    let cancelled = false
    let base: BaseData | null = null
    // A reload after a refresh keeps the last summary on screen until its
    // replacement arrives, so net-worth-driven controls do not unmount.
    let summary: Awaited<ReturnType<typeof getDashboardSummary>> | null =
      summaryRef.current?.scope === scope ? summaryRef.current.data : null
    let failed: unknown = null
    let recurring: { items: RecurringItem[] | null; failed: boolean } = { items: null, failed: false }
    const publish = () => {
      if (cancelled || !base) return
      if (failed != null) {
        setResult({ state: 'error', error: errMsg(failed) })
        return
      }
      setResult({ state: 'ready', data: assemble(scope, base, summary, recurring) })
    }
    // Every read starts now; the page shows each block as soon as it arrives,
    // so a slow summary or chart never holds the other cards.
    getRecurring(scope).then(
      (items) => { if (!cancelled) { recurring = { items, failed: false }; publish() } },
      () => { if (!cancelled) { recurring = { items: [], failed: true }; publish() } },
    )
    getDashboardSummary(scope, 'current_month').then(
      (data) => { if (!cancelled) { summaryRef.current = { scope, data }; summary = data; publish() } },
      (err: unknown) => { if (!cancelled) { failed = err; setResult({ state: 'error', error: errMsg(err) }) } },
    )
    loadBase(scope).then(
      (data) => { if (!cancelled) { base = data; publish() } },
      (err: unknown) => { if (!cancelled) { failed = err; setResult({ state: 'error', error: errMsg(err) }) } },
    )
    return () => {
      cancelled = true
    }
  }, [ready, scope, version])

  return { ...result, reload, version, scope, ready, householdMissing }
}

type BaseData = {
  allocation: AssetClassAllocation[]
  goals: SavingsGoal[]
  categories: ReadonlyMap<number, Category>
  accounts: { rows: InsightsAccountRow[]; disconnected: boolean }
  history_from: string | null
  flows_from: string | null
}

function assemble(
  scope: Scope,
  base: BaseData,
  summary: Awaited<ReturnType<typeof getDashboardSummary>> | null,
  recurring: { items: RecurringItem[] | null; failed: boolean },
): InsightsData {
  return {
    scope,
    summaryReady: summary != null,
    net_worth: summary?.net_worth ?? '',
    net_worth_complete: summary?.net_worth_complete ?? false,
    net_worth_unpriced: summary?.net_worth_unpriced,
    net_worth_prices_from: summary?.net_worth_prices_from,
    net_worth_currency: summary?.net_worth_currency,
    after_tax: summary?.after_tax,
    history_from: summary ? summary.history_from : base.history_from,
    flows_from: summary ? summary.flows_from : base.flows_from,
    allocation: base.allocation,
    categories: base.categories,
    goals: base.goals,
    accounts: base.accounts.rows,
    bank_disconnected: base.accounts.disconnected,
    recurring: recurring.items,
    recurring_failed: recurring.failed,
  }
}

async function loadBase(scope: Scope): Promise<BaseData> {
  const [allocation, goals, categories, accounts, bounds] = await Promise.all([
    getAllocation(scope),
    listGoals(scope),
    listCategories(),
    scope === SCOPE_HOUSEHOLD ? householdAccounts(scope).then((rows) => ({ rows, disconnected: false })) : ownAccounts(),
    getHistoryBounds(scope).catch(() => ({ history_from: null, flows_from: null })),
  ])
  return {
    allocation,
    goals,
    categories: new Map(categories.map((c) => [c.id, c])),
    accounts,
    history_from: bounds.history_from,
    flows_from: bounds.flows_from,
  }
}

async function ownAccounts(): Promise<{ rows: InsightsAccountRow[]; disconnected: boolean }> {
  const { items } = await listAccounts({})
  // Linked accounts are labelled by their institution's name; only asked
  // for when some account is linked. A failure falls back to "Linked bank".
  const linked = items.some((a) => a.plaid_item_id) ? await listItems().catch(() => null) : null
  const names = new Map<string, string>()
  for (const it of linked?.items ?? []) if (it.institution_name) names.set(it.plaid_item_id, it.institution_name)
  const rows = items.map((a) => ({
    id: a.id,
    name: a.name,
    account_type: a.account_type,
    currency: a.currency,
    balance: a.balance,
    balance_complete: a.balance_complete,
    prices_from: a.prices_from,
    institution: institutionLabel(a, names),
    needs_attention: a.needs_attention,
  }))
  // Not known counts as out of reach: better no forecast than a wrong one.
  const disconnected = linked ? linked.items.some((it) => it.last_sync_status === 'reauth_required' && !it.all_hidden) : items.some((a) => a.plaid_item_id)
  return { rows, disconnected }
}

async function householdAccounts(scope: Scope): Promise<InsightsAccountRow[]> {
  const shared = await getAccountBalances(scope)
  return shared.map((a) => ({
    id: a.account_id,
    name: a.name,
    account_type: a.account_type,
    currency: a.currency,
    balance: a.balance,
    balance_complete: a.complete,
    prices_from: a.prices_from,
    balance_checked_on: a.balance_checked_on,
    institution: null,
    visibility: a.visibility,
    owner_user_id: a.owner_user_id,
  }))
}
