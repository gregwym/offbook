import { useLayoutEffect } from 'react'
import { create } from 'zustand'
import { createSavedReport, deleteSavedReport, listSavedReports, updateSavedReport } from '../api/savedReports'
import { getUserSettings, updateUserSettings } from '../api/userSettings'
import { keepStore } from '../lib/deviceCopy'
import { errMsg } from '../lib/errors'
import {
  defaultNavOrder,
  isDefaultNavOrder,
  normalizeNavOrder,
  readLegacyNavOrder,
  removeLegacyNavOrder,
  type NavKey,
} from '../lib/navigation'
import {
  readLegacySavedReports,
  removeLegacySavedReports,
  type SavedReport,
} from '../lib/reportSavedViews'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'
import type {
  SavedReportChange,
  SavedReportInput,
  SavedReportRow,
  UpdateUserSettingsInput,
  UserSettingsView,
} from '../types/userSettings'

type Status = 'idle' | 'loading' | 'ready' | 'error'
type ReportsStatus = 'idle' | 'loading' | 'ready' | 'error'

export type NavOrders = Record<Scope, NavKey[] | null>

const EMPTY_ORDERS: NavOrders = { personal: null, household: null }

const SCOPES: Scope[] = [SCOPE_PERSONAL, SCOPE_HOUSEHOLD]

const navField = (scope: Scope): 'nav_order_personal' | 'nav_order_household' =>
  scope === SCOPE_PERSONAL ? 'nav_order_personal' : 'nav_order_household'

function storedOrder(value: unknown, scope: Scope): NavKey[] | null {
  return Array.isArray(value) ? normalizeNavOrder(value, scope) : null
}

function validReports(rows: unknown): SavedReportRow[] {
  if (!Array.isArray(rows)) return []
  const out: SavedReportRow[] = []
  for (const row of rows) {
    if (!row || typeof row !== 'object') continue
    const value = row as Partial<SavedReportRow>
    if (typeof value.id !== 'number' || (value.scope !== SCOPE_PERSONAL && value.scope !== SCOPE_HOUSEHOLD)) continue
    if (typeof value.name !== 'string' || value.name.trim() === '' || typeof value.query !== 'string') continue
    out.push({ id: value.id, scope: value.scope, name: value.name, query: value.query })
  }
  return out
}

function upsertReport(rows: SavedReportRow[], row: SavedReportRow): SavedReportRow[] {
  return rows.some((item) => item.id === row.id)
    ? rows.map((item) => (item.id === row.id ? row : item))
    : [row, ...rows]
}

const reportKey = (scope: Scope, name: string, query: string) => `${scope}\u0000${name}\u0000${query}`

type AccountViewsState = {
  userId: number | null
  status: Status
  error: string | null
  reportsStatus: ReportsStatus
  navOrders: NavOrders
  savedReports: SavedReportRow[]
  load: (userId: number, options?: { force?: boolean }) => Promise<void>
  refreshReports: (userId: number) => Promise<void>
  reset: () => void
  setNavOrder: (userId: number, scope: Scope, order: NavKey[] | null) => Promise<void>
  createReport: (userId: number, input: SavedReportInput) => Promise<SavedReportRow>
  updateReport: (userId: number, id: number, change: SavedReportChange) => Promise<SavedReportRow>
  deleteReport: (userId: number, id: number) => Promise<void>
}

let inflight: { userId: number; promise: Promise<void> } | null = null
let reportsInflight: { userId: number; promise: Promise<void> } | null = null

export const useAccountViewsStore = create<AccountViewsState>((set, get) => ({
  userId: null,
  status: 'idle',
  error: null,
  reportsStatus: 'idle',
  navOrders: { ...EMPTY_ORDERS },
  savedReports: [],

  load: (userId, options) => {
    const current = get()
    if (current.userId === userId && inflight?.userId === userId) {
      return inflight.promise
    }
    if (current.userId === userId && current.status === 'ready' && !options?.force) {
      return Promise.resolve()
    }
    const switching = current.userId !== userId
    // What is there stays while it is read again, also when that fails.
    const settled = !switching && current.status === 'ready' ? 'ready' : null
    set({
      userId,
      status: settled ?? 'loading',
      error: null,
      reportsStatus: 'loading',
      ...(switching ? { navOrders: { ...EMPTY_ORDERS }, savedReports: [] } : {}),
    })
    const promise = (async () => {
      try {
        const view: UserSettingsView = await getUserSettings()
        if (get().userId !== userId) return
        let orders: NavOrders = {
          personal: storedOrder(view.nav_order_personal, SCOPE_PERSONAL),
          household: storedOrder(view.nav_order_household, SCOPE_HOUSEHOLD),
        }
        let reports = validReports(view.saved_reports)

        // Tab order from before the upgrade follows the account. An account
        // order always wins; a device order is uploaded only when that book
        // has none, and its browser key is cleared only after the upload works.
        const patch: UpdateUserSettingsInput = {}
        const migrating: Scope[] = []
        for (const scope of SCOPES) {
          const legacy = readLegacyNavOrder(userId, scope)
          if (orders[scope] !== null) {
            if (legacy.present) removeLegacyNavOrder(userId, scope)
            continue
          }
          if (!legacy.present) continue
          const normalized = normalizeNavOrder(legacy.value, scope)
          if (isDefaultNavOrder(normalized, scope)) {
            removeLegacyNavOrder(userId, scope)
            continue
          }
          orders = { ...orders, [scope]: normalized }
          patch[navField(scope)] = normalized
          migrating.push(scope)
        }
        if (migrating.length > 0) {
          try {
            const saved = await updateUserSettings(patch)
            if (get().userId !== userId) return
            for (const scope of migrating) {
              const raw = saved[navField(scope)]
              const next = storedOrder(raw, scope) ?? orders[scope]
              orders = { ...orders, [scope]: next }
              removeLegacyNavOrder(userId, scope)
            }
          } catch {
            // Keep what the device had for the next try; the app still opens
            // with the device's order while the account stays untouched.
            if (get().userId !== userId) return
          }
        }

        // Saved reports from before the upgrade merge into the account list:
        // an identical name and query is already there, while the same name
        // with different content stays as its own row. The browser key is
        // cleared only when every good entry in it has a row.
        const legacyReports = new Map<Scope, { present: boolean; reports: SavedReport[] }>()
        for (const scope of SCOPES) legacyReports.set(scope, readLegacySavedReports(userId, scope))
        const seen = new Set(reports.map((row) => reportKey(row.scope, row.name, row.query)))
        const missing: SavedReportInput[] = []
        for (const scope of SCOPES) {
          const legacy = legacyReports.get(scope)!
          if (!legacy.present) continue
          for (const entry of legacy.reports) {
            const key = reportKey(scope, entry.name, entry.query)
            if (seen.has(key)) continue
            seen.add(key)
            missing.push({ scope, name: entry.name, query: entry.query })
          }
        }
        const failedScopes = new Set<Scope>()
        for (const input of missing) {
          try {
            const row = await createSavedReport(input)
            if (get().userId !== userId) return
            reports = upsertReport(reports, row)
          } catch {
            // Leave the browser key in place so the next open tries again.
            if (get().userId !== userId) return
            failedScopes.add(input.scope)
          }
        }
        for (const scope of SCOPES) {
          const legacy = legacyReports.get(scope)!
          if (legacy.present && !failedScopes.has(scope)) removeLegacySavedReports(userId, scope)
        }

        if (get().userId !== userId) return
        set({ status: 'ready', error: null, reportsStatus: 'ready', navOrders: orders, savedReports: reports })
      } catch (e) {
        if (get().userId !== userId) return
        set({ status: settled ?? 'error', error: errMsg(e), reportsStatus: 'error' })
      }
    })()
    inflight = { userId, promise }
    void promise.finally(() => {
      if (inflight?.promise === promise) inflight = null
    })
    return promise
  },

  refreshReports: (userId) => {
    const current = get()
    if (current.userId !== userId || current.status !== 'ready') return Promise.resolve()
    if (reportsInflight?.userId === userId) return reportsInflight.promise
    set({ reportsStatus: 'loading' })
    const promise = listSavedReports()
      .then((rows) => {
        if (get().userId !== userId) return
        set({ savedReports: validReports(rows), reportsStatus: 'ready' })
      })
      .catch(() => {
        if (get().userId !== userId) return
        set({ reportsStatus: 'error' })
      })
    reportsInflight = { userId, promise }
    void promise.finally(() => {
      if (reportsInflight?.promise === promise) reportsInflight = null
    })
    return promise
  },

  reset: () => {
    inflight = null
    reportsInflight = null
    set({
      userId: null,
      status: 'idle',
      error: null,
      reportsStatus: 'idle',
      navOrders: { ...EMPTY_ORDERS },
      savedReports: [],
    })
  },

  setNavOrder: async (userId, scope, order) => {
    const input: UpdateUserSettingsInput = order === null
      ? { [navField(scope)]: null }
      : { [navField(scope)]: order }
    const saved = await updateUserSettings(input)
    if (get().userId !== userId) return
    const raw = saved[navField(scope)]
    const next = order === null ? null : (storedOrder(raw, scope) ?? normalizeNavOrder(order, scope))
    set((state) => ({ navOrders: { ...state.navOrders, [scope]: next } }))
    removeLegacyNavOrder(userId, scope)
  },

  createReport: async (userId, input) => {
    const row = await createSavedReport(input)
    if (get().userId === userId) {
      set((state) => ({ savedReports: upsertReport(state.savedReports, row) }))
    }
    return row
  },

  updateReport: async (userId, id, change) => {
    const row = await updateSavedReport(id, change)
    if (get().userId === userId) {
      set((state) => ({ savedReports: upsertReport(state.savedReports, row) }))
    }
    return row
  },

  deleteReport: async (userId, id) => {
    await deleteSavedReport(id)
    if (get().userId === userId) {
      set((state) => ({ savedReports: state.savedReports.filter((row) => row.id !== id) }))
    }
  },
}))

// useAccountViews makes sure the signed-in person's views are loaded. AppShell
// asks for a fresh read on every open so another device's changes show up.
export function useAccountViews(userId: number | null | undefined, options?: { refreshOnMount?: 'all' | 'reports' }) {
  const owner = useAccountViewsStore((s) => s.userId)
  const status = useAccountViewsStore((s) => s.status)
  const error = useAccountViewsStore((s) => s.error)
  const reportsStatus = useAccountViewsStore((s) => s.reportsStatus)
  const refreshMode = options?.refreshOnMount

  useLayoutEffect(() => {
    if (userId == null) return
    const state = useAccountViewsStore.getState()
    if (state.userId !== userId || state.status === 'idle' || state.status === 'error') {
      void state.load(userId, { force: state.userId === userId })
    } else if (state.status === 'ready') {
      if (refreshMode === 'all') void state.load(userId, { force: true })
      else if (refreshMode === 'reports') void state.refreshReports(userId)
    }
    // Only the signed-in person changes what should be loaded; mount runs once.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [userId])

  const ready = userId != null && owner === userId && status === 'ready'
  const retry = () => {
    if (userId != null) void useAccountViewsStore.getState().load(userId, { force: true })
  }
  const retryReports = () => {
    if (userId != null) {
      const state = useAccountViewsStore.getState()
      if (state.status !== 'ready') void state.load(userId, { force: true })
      else void state.refreshReports(userId)
    }
  }
  return { ready, status: owner === userId ? status : 'idle' as Status, error, reportsStatus, retry, retryReports }
}

export function useNavOrder(userId: number | null | undefined, scope: Scope): NavKey[] {
  const owner = useAccountViewsStore((s) => s.userId)
  const order = useAccountViewsStore((s) => s.navOrders[scope])
  if (userId == null || owner !== userId || order == null) return defaultNavOrder(scope)
  return order
}

keepStore('views', useAccountViewsStore, ({ userId, status, navOrders, savedReports }) =>
  (status === 'ready' ? { userId, status, navOrders, savedReports, reportsStatus: 'ready' as const } : null))
