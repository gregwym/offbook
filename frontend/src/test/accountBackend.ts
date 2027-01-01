// In-memory stand-in for the account views endpoints used by the default MSW
// handlers. Each test starts empty; requests are attributed to the signed-in
// auth user so switching accounts behaves like separate sessions.
import { useAuthStore } from '../store/authStore'
import type { SavedReportRow, UserSettingsView } from '../types/userSettings'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'

type SettingsRow = {
  user_id: number
  classification_preferences: string
  long_term_tax_rate?: string | null
  short_term_tax_rate?: string | null
  nav_order_personal?: string[]
  nav_order_household?: string[]
}

type StoredReport = SavedReportRow & { userId: number }

let settings = new Map<number, SettingsRow>()
let reports: StoredReport[] = []
let nextId = 1

export function resetAccountBackend(): void {
  settings = new Map()
  reports = []
  nextId = 1
}

export function currentBackendUser(): number {
  return useAuthStore.getState().user?.id ?? 1
}

function settingsRow(userId: number): SettingsRow {
  let row = settings.get(userId)
  if (!row) {
    row = { user_id: userId, classification_preferences: '' }
    settings.set(userId, row)
  }
  return row
}

export function backendReportsFor(userId: number): SavedReportRow[] {
  return reports
    .filter((row) => row.userId === userId)
    .slice()
    .sort((a, b) => b.id - a.id)
    .map(({ id, scope, name, query }) => ({ id, scope, name, query }))
}

export function accountSettingsView(userId = currentBackendUser()): UserSettingsView {
  const row = settingsRow(userId)
  return {
    user_id: row.user_id,
    classification_preferences: row.classification_preferences,
    ...(row.long_term_tax_rate !== undefined ? { long_term_tax_rate: row.long_term_tax_rate } : {}),
    ...(row.short_term_tax_rate !== undefined ? { short_term_tax_rate: row.short_term_tax_rate } : {}),
    ...(row.nav_order_personal !== undefined ? { nav_order_personal: row.nav_order_personal } : {}),
    ...(row.nav_order_household !== undefined ? { nav_order_household: row.nav_order_household } : {}),
    saved_reports: backendReportsFor(userId),
  }
}

export function patchAccountSettings(userId: number, body: Record<string, unknown>): UserSettingsView {
  const row = settingsRow(userId)
  if (typeof body.classification_preferences === 'string') {
    row.classification_preferences = body.classification_preferences.trim()
  }
  if (body.clear_long_term_tax_rate === true) delete row.long_term_tax_rate
  else if (typeof body.long_term_tax_rate === 'string' || body.long_term_tax_rate === null) {
    row.long_term_tax_rate = body.long_term_tax_rate
  }
  if (body.clear_short_term_tax_rate === true) delete row.short_term_tax_rate
  else if (typeof body.short_term_tax_rate === 'string' || body.short_term_tax_rate === null) {
    row.short_term_tax_rate = body.short_term_tax_rate
  }
  for (const field of ['nav_order_personal', 'nav_order_household'] as const) {
    if (!(field in body)) continue
    const value = body[field]
    if (value === null) delete row[field]
    else if (Array.isArray(value)) row[field] = value.map(String)
    else throw new Error('invalid request')
  }
  return accountSettingsView(userId)
}

function validScope(value: unknown): value is Scope {
  return value === SCOPE_PERSONAL || value === SCOPE_HOUSEHOLD
}

export function listBackendReports(userId: number): SavedReportRow[] {
  return backendReportsFor(userId)
}

export function createBackendReport(userId: number, body: Record<string, unknown>): { status: number; row: SavedReportRow } {
  if (!validScope(body.scope)) throw Object.assign(new Error('scope must be personal or household'), { status: 400 })
  const name = typeof body.name === 'string' ? body.name.trim() : ''
  const query = typeof body.query === 'string' ? body.query : null
  if (!name) throw Object.assign(new Error('name is required'), { status: 400 })
  if (query == null) throw Object.assign(new Error('invalid request'), { status: 400 })
  const existing = reports.find((row) =>
    row.userId === userId && row.scope === body.scope && row.name === name && row.query === query)
  if (existing) {
    return {
      status: 200,
      row: { id: existing.id, scope: existing.scope, name: existing.name, query: existing.query },
    }
  }
  const stored: StoredReport = { userId, id: nextId++, scope: body.scope, name, query }
  reports.push(stored)
  return { status: 201, row: { id: stored.id, scope: stored.scope, name: stored.name, query: stored.query } }
}

export function updateBackendReport(userId: number, id: number, body: Record<string, unknown>): SavedReportRow {
  const row = reports.find((item) => item.id === id && item.userId === userId)
  if (!row) throw Object.assign(new Error('saved report not found'), { status: 404, code: 'SAVED_REPORT_NOT_FOUND' })
  const hasName = Object.prototype.hasOwnProperty.call(body, 'name')
  const hasQuery = Object.prototype.hasOwnProperty.call(body, 'query')
  if (!hasName && !hasQuery) throw Object.assign(new Error('no change named'), { status: 400 })
  if (hasName) {
    const name = typeof body.name === 'string' ? body.name.trim() : ''
    if (!name) throw Object.assign(new Error('name is required'), { status: 400 })
    row.name = name
  }
  if (hasQuery) {
    if (typeof body.query !== 'string') throw Object.assign(new Error('invalid request'), { status: 400 })
    row.query = body.query
  }
  return { id: row.id, scope: row.scope, name: row.name, query: row.query }
}

export function deleteBackendReport(userId: number, id: number): void {
  const row = reports.find((item) => item.id === id && item.userId === userId)
  if (!row) throw Object.assign(new Error('saved report not found'), { status: 404, code: 'SAVED_REPORT_NOT_FOUND' })
  reports = reports.filter((item) => item !== row)
}
