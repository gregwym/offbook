import { beforeEach, describe, expect, it } from 'vitest'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL } from '../types/scope'
import {
  HOUSEHOLD_NAV,
  NAV_ORDER_STORAGE_PREFIX,
  PERSONAL_NAV,
  defaultNavOrder,
  isDefaultNavOrder,
  movedNavOrder,
  navOrderStorageKey,
  normalizeNavOrder,
  orderNavItems,
  readLegacyNavOrder,
  removeLegacyNavOrder,
} from './navigation'

beforeEach(() => {
  window.localStorage.clear()
})

describe('navigation defaults', () => {
  it('puts the tabs in the same default order for both books', () => {
    expect(PERSONAL_NAV.map((item) => item.label)).toEqual([
      'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings',
    ])
    expect(HOUSEHOLD_NAV.map((item) => item.label)).toEqual(PERSONAL_NAV.map((item) => item.label))
    expect(defaultNavOrder()).toEqual(PERSONAL_NAV.map((item) => item.key))
  })

  it('names the legacy browser key by user and book', () => {
    expect(NAV_ORDER_STORAGE_PREFIX).toBe('offbook.nav.order')
    expect(navOrderStorageKey(1, SCOPE_PERSONAL)).toBe('offbook.nav.order.1.personal')
    expect(navOrderStorageKey(null, SCOPE_PERSONAL)).toBeNull()
  })
})

describe('normalizeNavOrder', () => {
  it('falls back to the default for bad input', () => {
    expect(normalizeNavOrder(null)).toEqual(defaultNavOrder())
    expect(normalizeNavOrder({ order: ['budgets'] })).toEqual(defaultNavOrder())
    expect(normalizeNavOrder(['bogus', 3])).toEqual(defaultNavOrder())
  })

  it('keeps the stored order, drops unknown and duplicate keys, and adds missing tabs before Settings', () => {
    expect(normalizeNavOrder(['budgets', 'settings', 'budgets', 'bogus', 'insights'])).toEqual([
      'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
    ])
  })

  it('drops a tab that moved into Settings and adds one that a book gains later', () => {
    expect(normalizeNavOrder(['goals', 'budgets', 'members', 'insights'])).toEqual([
      'goals', 'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'settings',
    ])
  })

  it('never lets Settings move from the end', () => {
    expect(normalizeNavOrder(['budgets', 'settings', 'insights']).at(-1)).toBe('settings')
  })

  it('knows when an order is the default', () => {
    expect(isDefaultNavOrder(defaultNavOrder())).toBe(true)
    expect(isDefaultNavOrder(movedNavOrder(defaultNavOrder(), 'budgets', 1))).toBe(false)
  })
})

describe('movedNavOrder', () => {
  it('moves a tab one step, keeps Settings pinned and ignores moves past either end', () => {
    const before = defaultNavOrder()
    expect(movedNavOrder(before, 'insights', -1)).toEqual(before)
    expect(movedNavOrder(before, 'settings', -1)).toEqual(before)
    expect(movedNavOrder(before, 'goals', 1)).toEqual(before)

    expect(movedNavOrder(before, 'budgets', 1)).toEqual([
      'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'budgets', 'settings',
    ])
    expect(movedNavOrder(['bogus' as never, ...before], 'transactions', -1)).toEqual([
      'insights', 'accounts', 'investments', 'transactions', 'reports', 'budgets', 'goals', 'settings',
    ])
  })
})

describe('pre-upgrade browser order', () => {
  it('reads a stored order for that user and book and removes it only there', () => {
    const key = navOrderStorageKey(1, SCOPE_PERSONAL)!
    window.localStorage.setItem(key, JSON.stringify(['budgets', 'insights', 'settings']))
    window.localStorage.setItem('offbook.nav.order.2.personal', JSON.stringify(['goals']))
    expect(readLegacyNavOrder(1, SCOPE_PERSONAL)).toEqual({ present: true, value: ['budgets', 'insights', 'settings'] })
    expect(readLegacyNavOrder(1, SCOPE_HOUSEHOLD)).toEqual({ present: false, value: null })
    expect(readLegacyNavOrder(null, SCOPE_PERSONAL)).toEqual({ present: false, value: null })

    removeLegacyNavOrder(1, SCOPE_PERSONAL)
    expect(window.localStorage.getItem(key)).toBeNull()
    expect(window.localStorage.getItem('offbook.nav.order.2.personal')).not.toBeNull()
  })

  it('reads a broken stored value as present and null', () => {
    window.localStorage.setItem(navOrderStorageKey(1, SCOPE_PERSONAL) ?? '', '{oops')
    expect(readLegacyNavOrder(1, SCOPE_PERSONAL)).toEqual({ present: true, value: null })
  })
})

describe('orderNavItems', () => {
  it('returns the items in the chosen order with each book’s addresses', () => {
    const order = normalizeNavOrder(['budgets', 'insights'])
    expect(orderNavItems(SCOPE_HOUSEHOLD, order).map((item) => item.label)).toEqual([
      'Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings',
    ])
    expect(orderNavItems(SCOPE_HOUSEHOLD, order).map((item) => item.to)).toEqual([
      '/h/budgets', '/h/insights', '/h/accounts', '/h/investments', '/h/reports', '/h/transactions', '/h/goals', '/settings',
    ])
  })
})
