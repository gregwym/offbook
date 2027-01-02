import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useAuthStore } from '../store/authStore'
import { resetStores } from '../test/testUtils'
import { type KeptPage, forgetAccountFilters, keepSharedTime, keepView, sharedChoice, viewFor } from './keptViews'
import { periodOf, readChoice } from './period'

beforeEach(() => {
  resetStores()
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 27, 12) })
})
afterEach(() => { vi.useRealTimers() })

const USER = 1
const leave = (page: KeptPage, view: string) => keepView(USER, page, new URLSearchParams(view))
const open = (page: KeptPage, address = '', state: boolean | { visited?: boolean; link?: boolean } = false, user = USER) =>
  viewFor(user, page, new URLSearchParams(address), state)

const params = (page: KeptPage, address = '', state: boolean | { visited?: boolean; link?: boolean } = false, user = USER) => open(page, address, state, user)
const same = (a: URLSearchParams, b: Record<string, string>) => {
  expect(Object.fromEntries(a)).toEqual(b)
}

it('opens a page with its own view, unscoped by book', () => {
  leave('transactions', 'category_id=4&search=tea')
  expect(params('transactions').toString()).toBe('category_id=4&search=tea')
  expect(params('investments').toString()).toBe('')
})

it('reads one shared time on every time-bearing page, This month at first', () => {
  for (const page of ['insights', 'reports', 'investments', 'transactions', 'budgets'] as KeptPage[]) {
    expect(readChoice(params(page))).toEqual({ key: 'month' })
  }
  keepSharedTime(USER, { key: 'last-month' })
  for (const page of ['insights', 'reports', 'investments', 'transactions', 'budgets'] as KeptPage[]) {
    expect(readChoice(params(page))).toEqual({ key: 'last-month' })
  }
  keepSharedTime(USER, { key: '1y' })
  expect(readChoice(params('investments'))).toEqual({ key: '1y' })
  expect(readChoice(params('transactions'))).toEqual({ key: '1y' })
  expect(sharedChoice(USER)).toEqual({ key: '1y' })
})

it('keeps the page’s own conditions while sharing one time between pages', () => {
  keepSharedTime(USER, { key: 'last-month' })
  leave('insights', 'spending=merchants')
  leave('reports', 'tab=income&group_by=merchant')
  same(params('reports'), { period: 'last-month', tab: 'income', group_by: 'merchant' })
  keepSharedTime(USER, { key: 'custom', from: '2026-10-05', to: '2026-10-15' })
  same(params('insights'), { spending: 'merchants', period: 'custom', from: '2026-10-05', to: '2026-10-15' })
  expect(params('insights', 'period=last-month&spending=merchants', true).toString()).toContain('period=custom')
})

it('forgets remembered account filters on a book switch and keeps each page’s other conditions', () => {
  leave('investments', 'account=5&by=account&metric=return')
  leave('reports', 'account_id=4&tab=spending&category_id=2')
  leave('transactions', 'account_id=7&search=tea&tag=trip&category_id=4')
  forgetAccountFilters(USER)
  expect(params('investments').toString()).toBe('by=account&metric=return')
  const reports = params('reports')
  expect(reports.get('account_id')).toBeNull()
  expect(reports.get('tab')).toBe('spending')
  expect(reports.get('category_id')).toBe('2')
  const tx = params('transactions')
  expect(tx.get('account_id')).toBeNull()
  expect(tx.get('search')).toBe('tea')
  expect(tx.get('tag')).toBe('trip')
  expect(tx.get('category_id')).toBe('4')
  const stored = JSON.parse(window.localStorage.getItem('offbook.views.1') ?? '{}') as Record<string, string>
  expect(stored.investments).toBe('by=account&metric=return')
  expect(stored.reports).toBe('tab=spending&category_id=2')
  expect(stored.transactions).toBe('category_id=4&tag=trip&search=tea')
})

it('moves This month on with the calendar', () => {
  keepSharedTime(USER, { key: 'last-month' })
  vi.setSystemTime(new Date(2027, 1, 3, 12))
  expect(periodOf(readChoice(params('insights')), '2027-02-03')).toMatchObject({ from: '2027-01-01', to: '2027-02-01' })
})

it('lets a link with conditions or time of its own decide them for one visit without changing the shared choice', () => {
  keepSharedTime(USER, { key: 'last-month' })
  leave('reports', 'tab=spending&merchant=Nori+House')
  // A link with its own days keeps them and does not write the shared time.
  expect(params('reports', 'period=1y&tab=income').toString()).toBe('period=1y&tab=income')
  expect(sharedChoice(USER)).toEqual({ key: 'last-month' })
  // A link with its own other conditions still uses the shared time.
  same(params('reports', 'tab=income'), { tab: 'income', period: 'last-month' })
  // An opened transaction is not how the list was left.
  leave('transactions', 'category_id=4')
  same(params('transactions', 'transaction=9'), { transaction: '9', period: 'last-month' })
  leave('transactions', 'transaction=9')
  same(params('transactions'), { category_id: '4', period: 'last-month' })
})

it('shows Budgets from the shared time unless a one-visit month link names one', () => {
  keepSharedTime(USER, { key: '1y' })
  expect(params('budgets').toString()).toBe('period=1y')
  same(params('budgets', 'month=2026-10'), { period: '1y', month: '2026-10' })
  leave('budgets', 'month=2026-10')
  expect(params('budgets').toString()).toBe('period=1y')
  // The current month is not remembered as a link.
  expect(params('budgets', 'month=2026-12').toString()).toBe('period=1y')
})

it('drops the old per-page views and times, keeping the old personal shared time and personal views', () => {
  window.localStorage.setItem('offbook.views.1', JSON.stringify({
    'personal/time': 'period=1y',
    'household/time': 'period=3m',
    'personal/insights': 'spending=merchants&period=last-month',
    'household/insights': 'spending=income',
    'personal/reports': 'tab=income&period=3m&category_id=4',
    'personal/investments': 'account=5&period=3m',
    'personal/budgets': 'month=2026-10',
    'personal/transactions': 'search=tea&period=all',
  }))
  expect(sharedChoice(USER)).toEqual({ key: '1y' })
  expect(params('insights').toString()).toBe('spending=merchants&period=1y')
  same(params('reports'), { period: '1y', tab: 'income', category_id: '4' })
  same(params('investments'), { period: '1y', account: '5' })
  expect(params('budgets').toString()).toBe('period=1y')
  same(params('transactions'), { period: '1y', search: 'tea' })
  // The migrated copy replaces the old shape on this device.
  const stored = JSON.parse(window.localStorage.getItem('offbook.views.1') ?? '{}') as Record<string, string>
  expect(Object.keys(stored).every((key) => !key.includes('/'))).toBe(true)
})

it('uses the old household shared time when the personal one is missing, else This month', () => {
  window.localStorage.setItem('offbook.views.1', JSON.stringify({ 'household/time': 'period=3m', 'personal/insights': 'spending=merchants' }))
  expect(sharedChoice(USER)).toEqual({ key: '3m' })
  window.localStorage.setItem('offbook.views.2', JSON.stringify({ 'personal/investments': 'period=1y' }))
  expect(sharedChoice(2)).toEqual({ key: 'month' })
})

it('keeps users apart and keeps nothing once the user signs out', () => {
  keepSharedTime(USER, { key: '1y' })
  leave('insights', 'spending=merchants')
  same(params('insights', '', false, 2), {})
  useAuthStore.setState({ user: null })
  // Only the word to the other tabs that nobody is signed in.
  expect({ ...window.localStorage }).toEqual({ 'offbook.session': '' })
  expect(params('insights').toString()).toBe('')
})

it('keeps another open tab’s choice to itself and reopens on the last choice saved', async () => {
  keepSharedTime(USER, { key: 'last-month' })
  vi.resetModules()
  const second = await import('./keptViews')
  expect(second.sharedChoice(USER)).toEqual({ key: 'last-month' })
  second.keepSharedTime(USER, { key: '1y' })
  // The first tab keeps showing what it had; a reopened tab reads the last save.
  expect(sharedChoice(USER)).toEqual({ key: 'last-month' })
  expect(second.sharedChoice(USER)).toEqual({ key: '1y' })
  vi.resetModules()
  const reopened = await import('./keptViews')
  expect(reopened.sharedChoice(USER)).toEqual({ key: '1y' })
})
