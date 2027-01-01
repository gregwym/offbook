import {
  ChartColumnIncreasing,
  ChartNoAxesCombined,
  ChartPie,
  LayoutDashboard,
  ReceiptText,
  Settings,
  Target,
  Wallet,
} from 'lucide-react'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'

export type NavKey =
  | 'insights'
  | 'accounts'
  | 'investments'
  | 'reports'
  | 'transactions'
  | 'budgets'
  | 'goals'
  | 'settings'

export type NavItem = { key: NavKey; to: string; label: string; icon: typeof LayoutDashboard }

// Personal-scope routes — mutually exclusive with HOUSEHOLD_NAV per
// .claude/rules/frontend.md (sidebar renders only the active scope's list).
// Investments compares accounts. Account management and trades stay in
// Accounts and Transactions respectively. The order here is the default order;
// each person can reorder the tabs below Settings and the order follows the
// account to every device.
export const PERSONAL_NAV: NavItem[] = [
  { key: 'insights',     to: '/insights',      label: 'Insights',     icon: LayoutDashboard },
  { key: 'accounts',     to: '/accounts',      label: 'Accounts',     icon: Wallet },
  { key: 'investments',  to: '/investments',   label: 'Investments',  icon: ChartNoAxesCombined },
  { key: 'reports',      to: '/reports',       label: 'Reports',      icon: ChartColumnIncreasing },
  { key: 'transactions', to: '/transactions',  label: 'Transactions', icon: ReceiptText },
  { key: 'budgets',      to: '/budgets',       label: 'Budgets',      icon: ChartPie },
  { key: 'goals',        to: '/savings-goals', label: 'Goals',        icon: Target },
  { key: 'settings',     to: '/settings',      label: 'Settings',     icon: Settings },
]

// Household-scope routes — all under /h/* (frontend rule). Only rendered when
// the user has an active membership AND has picked household scope.
export const HOUSEHOLD_NAV: NavItem[] = [
  { key: 'insights',    to: '/h/insights',    label: 'Insights',    icon: LayoutDashboard },
  { key: 'investments', to: '/h/investments', label: 'Investments', icon: ChartNoAxesCombined },
  { key: 'reports',     to: '/h/reports',     label: 'Reports',     icon: ChartColumnIncreasing },
  { key: 'budgets',     to: '/h/budgets',     label: 'Budgets',     icon: ChartPie },
  { key: 'goals',       to: '/h/goals',       label: 'Goals',       icon: Target },
  { key: 'settings',    to: '/settings',      label: 'Settings',    icon: Settings },
]

// Settings is the way to reach the reorder control, so it stays last. On a
// phone the first four tabs sit in the bottom bar; the rest go under More.
export const PINNED_NAV_KEY: NavKey = 'settings'
export const PHONE_BAR_COUNT = 4

// The browser keys from before the order followed the account (#1343). They
// are read once to bring an old device's order up, then removed.
export const NAV_ORDER_STORAGE_PREFIX = 'offbook.nav.order'

export function navItemsFor(scope: Scope): NavItem[] {
  return scope === SCOPE_HOUSEHOLD ? HOUSEHOLD_NAV : PERSONAL_NAV
}

function defaultOrder(scope: Scope): NavKey[] {
  return navItemsFor(scope).map((item) => item.key)
}

const DEFAULT_ORDERS: Record<Scope, NavKey[]> = {
  [SCOPE_PERSONAL]: defaultOrder(SCOPE_PERSONAL),
  [SCOPE_HOUSEHOLD]: defaultOrder(SCOPE_HOUSEHOLD),
}

export function defaultNavOrder(scope: Scope): NavKey[] {
  return DEFAULT_ORDERS[scope]
}

export function navOrderStorageKey(userId: number | null | undefined, scope: Scope): string | null {
  if (userId == null) return null
  return `${NAV_ORDER_STORAGE_PREFIX}.${userId}.${scope}`
}

export function normalizeNavOrder(stored: unknown, scope: Scope): NavKey[] {
  const defaults = defaultOrder(scope)
  const movable = defaults.filter((key) => key !== PINNED_NAV_KEY)
  const allowed = new Set<NavKey>(movable)
  const kept: NavKey[] = []
  if (Array.isArray(stored)) {
    for (const value of stored) {
      if (typeof value !== 'string' || !allowed.has(value as NavKey)) continue
      const key = value as NavKey
      if (!kept.includes(key)) kept.push(key)
    }
  }
  // A tab added in a later version joins before Settings, so nobody loses it.
  return [...kept, ...movable.filter((key) => !kept.includes(key)), ...defaults.filter((key) => !movable.includes(key))]
}

export function isDefaultNavOrder(order: NavKey[], scope: Scope): boolean {
  const defaults = defaultOrder(scope)
  return order.length === defaults.length && order.every((key, i) => key === defaults[i])
}

export function orderNavItems(scope: Scope, order: NavKey[]): NavItem[] {
  const byKey = new Map(navItemsFor(scope).map((item) => [item.key, item]))
  const seen = new Set<NavKey>()
  const items: NavItem[] = []
  for (const key of order) {
    const item = byKey.get(key)
    if (!item || seen.has(key)) continue
    seen.add(key)
    items.push(item)
  }
  for (const item of navItemsFor(scope)) {
    if (!seen.has(item.key)) items.push(item)
  }
  return items
}

// movedNavOrder swaps one tab with its neighbour. Settings never moves, and no
// tab can move past Settings.
export function movedNavOrder(current: NavKey[], scope: Scope, key: NavKey, direction: -1 | 1): NavKey[] {
  const normalized = normalizeNavOrder(current, scope)
  const movable = normalized.filter((k) => k !== PINNED_NAV_KEY)
  const from = movable.indexOf(key)
  const to = from + direction
  if (from < 0 || to < 0 || to >= movable.length) return normalized
  ;[movable[from], movable[to]] = [movable[to], movable[from]]
  return normalizeNavOrder([...movable, ...normalized.filter((k) => k === PINNED_NAV_KEY)], scope)
}

// readLegacyNavOrder returns the order left on this device before tab order
// moved to the account. present is false when there is no old value.
export function readLegacyNavOrder(userId: number | null | undefined, scope: Scope): { present: boolean; value: unknown } {
  const key = navOrderStorageKey(userId, scope)
  if (!key) return { present: false, value: null }
  let raw: string | null
  try {
    raw = window.localStorage.getItem(key)
  } catch {
    return { present: false, value: null }
  }
  if (raw === null) return { present: false, value: null }
  try {
    return { present: true, value: JSON.parse(raw) }
  } catch {
    return { present: true, value: null }
  }
}

export function removeLegacyNavOrder(userId: number | null | undefined, scope: Scope): void {
  const key = navOrderStorageKey(userId, scope)
  if (!key) return
  try {
    window.localStorage.removeItem(key)
  } catch {
    // Browser storage is blocked; there is nothing to clear.
  }
}
