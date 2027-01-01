import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useAuthStore } from '../store/authStore'
import { resetStores } from '../test/testUtils'
import type { Scope } from '../types/scope'
import { type KeptPage, keepView, viewFor } from './keptViews'
import { periodOf, readChoice } from './period'

beforeEach(() => {
  resetStores()
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 27, 12) })
})
afterEach(() => { vi.useRealTimers() })

const USER = 1
const leave = (page: KeptPage, view: string, scope: Scope = 'personal') => keepView(USER, scope, page, new URLSearchParams(view))
const open = (page: KeptPage, address = '', { visited = false, scope = 'personal' as Scope, user = USER } = {}) =>
  viewFor(user, scope, page, new URLSearchParams(address), visited).toString()

it('opens a page the way it was left', () => {
  leave('transactions', 'period=3m&category_id=4&search=tea')
  expect(open('transactions')).toBe('period=3m&category_id=4&search=tea')
  expect(open('investments')).toBe('')
})

it('shows Insights and Reports at the same time, and Investments at its own', () => {
  leave('insights', 'period=last-month&spending=merchants')
  expect(open('reports')).toBe('period=last-month')
  leave('reports', 'period=custom&from=2026-10-05&to=2026-10-15&tab=income')
  expect(open('insights')).toBe('spending=merchants&period=custom&from=2026-10-05&to=2026-10-15')
  expect(open('investments')).toBe('')
  // Also on the way back to an address that still says another time.
  expect(open('insights', 'period=last-month&spending=merchants', { visited: true })).toContain('period=custom')
})

it('goes back to the usual time everywhere', () => {
  leave('insights', 'period=1y')
  leave('reports', '')
  expect(open('insights')).toBe('')
})

it('remembers the choice and not its days, so a new month moves it', () => {
  leave('insights', 'period=last-month')
  vi.setSystemTime(new Date(2027, 1, 3, 12))
  expect(periodOf(readChoice(new URLSearchParams(open('insights'))), '2027-02-03')).toMatchObject({ from: '2027-01-01', to: '2027-02-01' })
})

it('lets a link with conditions of its own decide the whole page', () => {
  leave('reports', 'period=1y&tab=spending&merchant=Nori+House')
  expect(open('reports', 'period=month&tab=income')).toBe('period=month&tab=income')
  leave('transactions', 'category_id=4')
  expect(open('transactions', 'transaction=9')).toBe('transaction=9')
  // One opened transaction is not how the list was left.
  leave('transactions', 'transaction=9')
  expect(open('transactions')).toBe('category_id=4')
})

it('remembers a past budget month, and not the current one', () => {
  leave('budgets', 'month=2026-10')
  expect(open('budgets')).toBe('month=2026-10')
  expect(open('budgets', 'month=2026-12')).toBe('')
})

it('keeps the books and the users apart', () => {
  leave('insights', 'period=1y')
  expect(open('insights', '', { scope: 'household' })).toBe('')
  expect(open('insights', '', { user: 2 })).toBe('')
})

it('keeps nothing once the user signs out or the session ends', () => {
  leave('insights', 'period=1y')
  window.localStorage.setItem('offbook.reports.recent.1.personal', 'tab=income')
  useAuthStore.setState({ user: null })
  // Only the word to the other tabs that nobody is signed in.
  expect({ ...window.localStorage }).toEqual({ 'offbook.session': '' })
  expect(open('insights')).toBe('')
})
