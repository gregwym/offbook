import {
  ChartColumnIncreasing,
  ChartNoAxesCombined,
  ChartPie,
  LayoutDashboard,
  ReceiptText,
  Settings,
  Target,
  UsersRound,
  Wallet,
} from 'lucide-react'
import { useSyncExternalStore } from 'react'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'

export type NavKey =
  | 'insights'
  | 'accounts'
  | 'investments'
  | 'reports'
  | 'transactions'
  | 'budgets'
  | 'goals'
  | 'members'
  | 'settings'

export type NavItem = { key: NavKey; to: string; label: string; icon: typeof LayoutDashboard }

// Personal-scope routes — mutually exclusive with HOUSEHOLD_NAV per
// .claude/rules/frontend.md (sidebar renders only the active scope's list).
// Investments compares accounts. Account management and trades stay in
// Accounts and Transactions respectively. The order here is the default order;
// each person can reorder the tabs below Settings on their device.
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
  { key: 'members',     to: '/h/members',     label: 'Members',     icon: UsersRound },
  { key: 'settings',    to: '/h/settings',    label: 'Settings',    icon: Settings },
]

// Settings is the way to reach the reorder control, so it stays last. On a
// phone the first four tabs sit in the bottom bar; the rest go under More.
export const PINNED_NAV_KEY: NavKey = 'settings'
export const PHONE_BAR_COUNT = 4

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

const listeners = new Set<() => void>()
const snapshots = new Map<string, { raw: string | null; order: NavKey[] }>()
// A blocked or full storage still lets the choice apply for this session.
const memory = new Map<string, NavKey[]>()
let storageBound = false

function emit(): void {
  listeners.forEach((listener) => listener())
}

function readRaw(key: string): string | null {
  try {
    return window.localStorage.getItem(key)
  } catch {
    return null
  }
}

// getNavOrder returns the person's order for one scope on this device. Without
// a user id it stays on the defaults, so a shared device never leaks one
// person's order into another's session.
export function getNavOrder(userId: number | null | undefined, scope: Scope): NavKey[] {
  const key = navOrderStorageKey(userId, scope)
  if (!key) return DEFAULT_ORDERS[scope]
  const remembered = memory.get(key)
  if (remembered) return remembered
  const raw = readRaw(key)
  const hit = snapshots.get(key)
  if (hit && hit.raw === raw) return hit.order
  let parsed: unknown = null
  if (raw !== null) {
    try {
      parsed = JSON.parse(raw)
    } catch {
      parsed = null
    }
  }
  const order = normalizeNavOrder(parsed, scope)
  snapshots.set(key, { raw, order })
  return order
}

function writeNavOrder(userId: number | null | undefined, scope: Scope, order: NavKey[]): void {
  const key = navOrderStorageKey(userId, scope)
  if (!key) return
  const normalized = normalizeNavOrder(order, scope)
  const raw = isDefaultNavOrder(normalized, scope) ? null : JSON.stringify(normalized)
  try {
    if (raw === null) window.localStorage.removeItem(key)
    else window.localStorage.setItem(key, raw)
    memory.delete(key)
    snapshots.set(key, { raw: readRaw(key), order: normalized })
  } catch {
    memory.set(key, normalized)
    snapshots.set(key, { raw: readRaw(key), order: normalized })
  }
  emit()
}

// moveNavItem swaps one tab with its neighbour. Settings never moves, and no
// tab can move past Settings.
export function moveNavItem(userId: number | null | undefined, scope: Scope, key: NavKey, direction: -1 | 1): void {
  const current = [...getNavOrder(userId, scope)]
  const movable = current.filter((k) => k !== PINNED_NAV_KEY)
  const from = movable.indexOf(key)
  const to = from + direction
  if (from < 0 || to < 0 || to >= movable.length) return
  ;[movable[from], movable[to]] = [movable[to], movable[from]]
  writeNavOrder(userId, scope, [...movable, ...current.filter((k) => k === PINNED_NAV_KEY)])
}

export function resetNavOrder(userId: number | null | undefined, scope: Scope): void {
  writeNavOrder(userId, scope, defaultOrder(scope))
}

function onStorage(event: StorageEvent): void {
  if (event.key !== null && !event.key.startsWith(`${NAV_ORDER_STORAGE_PREFIX}.`)) return
  if (event.key === null) {
    snapshots.clear()
    memory.clear()
  } else {
    snapshots.delete(event.key)
    memory.delete(event.key)
  }
  emit()
}

function subscribe(listener: () => void): () => void {
  if (!storageBound && typeof window !== 'undefined') {
    storageBound = true
    window.addEventListener('storage', onStorage)
  }
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function useNavOrder(userId: number | null | undefined, scope: Scope): NavKey[] {
  return useSyncExternalStore(
    subscribe,
    () => getNavOrder(userId, scope),
    () => DEFAULT_ORDERS[scope],
  )
}
