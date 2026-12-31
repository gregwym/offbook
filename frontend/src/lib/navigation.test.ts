import { act, renderHook } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL } from '../types/scope'
import {
  HOUSEHOLD_NAV,
  NAV_ORDER_STORAGE_PREFIX,
  PERSONAL_NAV,
  defaultNavOrder,
  getNavOrder,
  isDefaultNavOrder,
  moveNavItem,
  navOrderStorageKey,
  normalizeNavOrder,
  orderNavItems,
  resetNavOrder,
  useNavOrder,
} from './navigation'

beforeEach(() => {
  window.localStorage.clear()
})

describe('navigation defaults', () => {
  it('puts the tabs in the default order for each book', () => {
    expect(PERSONAL_NAV.map((item) => item.label)).toEqual([
      'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings',
    ])
    expect(HOUSEHOLD_NAV.map((item) => item.label)).toEqual([
      'Insights', 'Investments', 'Reports', 'Budgets', 'Goals', 'Members', 'Settings',
    ])
    expect(defaultNavOrder(SCOPE_PERSONAL)).toEqual(PERSONAL_NAV.map((item) => item.key))
    expect(defaultNavOrder(SCOPE_HOUSEHOLD)).toEqual(HOUSEHOLD_NAV.map((item) => item.key))
  })

  it('returns the default order without a user id, so a shared device keeps no order', () => {
    expect(getNavOrder(null, SCOPE_PERSONAL)).toEqual(defaultNavOrder(SCOPE_PERSONAL))
    expect(getNavOrder(undefined, SCOPE_HOUSEHOLD)).toEqual(defaultNavOrder(SCOPE_HOUSEHOLD))
    expect(window.localStorage.length).toBe(0)
  })
})

describe('normalizeNavOrder', () => {
  it('falls back to the default for bad input', () => {
    expect(normalizeNavOrder(null, SCOPE_PERSONAL)).toEqual(defaultNavOrder(SCOPE_PERSONAL))
    expect(normalizeNavOrder({ order: ['budgets'] }, SCOPE_PERSONAL)).toEqual(defaultNavOrder(SCOPE_PERSONAL))
    expect(normalizeNavOrder(['bogus', 3], SCOPE_PERSONAL)).toEqual(defaultNavOrder(SCOPE_PERSONAL))
  })

  it('keeps the stored order, drops unknown and duplicate keys, and adds missing tabs before Settings', () => {
    expect(normalizeNavOrder(['budgets', 'settings', 'budgets', 'bogus', 'insights'], SCOPE_PERSONAL)).toEqual([
      'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
    ])
  })

  it('adds a tab that a book gains later before Settings', () => {
    expect(normalizeNavOrder(['goals', 'budgets', 'members', 'insights'], SCOPE_HOUSEHOLD)).toEqual([
      'goals', 'budgets', 'members', 'insights', 'investments', 'reports', 'settings',
    ])
  })

  it('never lets Settings move from the end', () => {
    expect(normalizeNavOrder(['budgets', 'settings', 'insights'], SCOPE_PERSONAL).at(-1)).toBe('settings')
  })
})

describe('stored order', () => {
  it('moves a tab one step, saves it under the user and book key, and leaves other books alone', () => {
    moveNavItem(1, SCOPE_PERSONAL, 'transactions', -1)

    const key = `${NAV_ORDER_STORAGE_PREFIX}.1.personal`
    expect(navOrderStorageKey(1, SCOPE_PERSONAL)).toBe(key)
    expect(getNavOrder(1, SCOPE_PERSONAL)).toEqual([
      'insights', 'accounts', 'investments', 'transactions', 'reports', 'budgets', 'goals', 'settings',
    ])
    expect(JSON.parse(window.localStorage.getItem(key) ?? 'null')).toEqual(getNavOrder(1, SCOPE_PERSONAL))
    expect(getNavOrder(1, SCOPE_HOUSEHOLD)).toEqual(defaultNavOrder(SCOPE_HOUSEHOLD))
    expect(getNavOrder(2, SCOPE_PERSONAL)).toEqual(defaultNavOrder(SCOPE_PERSONAL))
  })

  it('keeps Settings pinned and ignores moves past either end', () => {
    const before = defaultNavOrder(SCOPE_PERSONAL)
    moveNavItem(1, SCOPE_PERSONAL, 'insights', -1)
    moveNavItem(1, SCOPE_PERSONAL, 'settings', -1)
    moveNavItem(1, SCOPE_PERSONAL, 'goals', 1)
    expect(getNavOrder(1, SCOPE_PERSONAL)).toEqual(before)

    moveNavItem(1, SCOPE_PERSONAL, 'budgets', 1)
    expect(getNavOrder(1, SCOPE_PERSONAL)).toEqual([
      'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'budgets', 'settings',
    ])
  })

  it('sends a moved order back to the defaults with Reset, removing the stored key', () => {
    moveNavItem(1, SCOPE_HOUSEHOLD, 'members', -1)
    expect(getNavOrder(1, SCOPE_HOUSEHOLD)).toEqual([
      'insights', 'investments', 'reports', 'budgets', 'members', 'goals', 'settings',
    ])
    resetNavOrder(1, SCOPE_HOUSEHOLD)
    expect(window.localStorage.getItem(navOrderStorageKey(1, SCOPE_HOUSEHOLD) ?? '')).toBeNull()
    expect(isDefaultNavOrder(getNavOrder(1, SCOPE_HOUSEHOLD), SCOPE_HOUSEHOLD)).toBe(true)
  })

  it('reads a broken stored value as the default', () => {
    window.localStorage.setItem(navOrderStorageKey(1, SCOPE_PERSONAL) ?? '', '{oops')
    expect(getNavOrder(1, SCOPE_PERSONAL)).toEqual(defaultNavOrder(SCOPE_PERSONAL))
  })
})

describe('useNavOrder', () => {
  it('updates the page on a move and follows another tab writing the same key', () => {
    const { result } = renderHook(() => useNavOrder(1, SCOPE_PERSONAL))
    expect(result.current).toEqual(defaultNavOrder(SCOPE_PERSONAL))

    act(() => moveNavItem(1, SCOPE_PERSONAL, 'reports', -1))
    expect(result.current.slice(0, 4)).toEqual(['insights', 'accounts', 'reports', 'investments'])

    const next = [...defaultNavOrder(SCOPE_PERSONAL)]
    act(() => {
      window.localStorage.setItem(navOrderStorageKey(1, SCOPE_PERSONAL) ?? '', JSON.stringify(next))
      window.dispatchEvent(new StorageEvent('storage', { key: navOrderStorageKey(1, SCOPE_PERSONAL) }))
    })
    expect(result.current).toEqual(next)
  })

  it('keeps a move for the session when storage refuses the write', () => {
    const setItem = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    const { result } = renderHook(() => useNavOrder(99, SCOPE_PERSONAL))
    act(() => moveNavItem(99, SCOPE_PERSONAL, 'accounts', 1))
    expect(result.current.slice(0, 3)).toEqual(['insights', 'investments', 'accounts'])
    setItem.mockRestore()
  })
})

describe('orderNavItems', () => {
  it('returns the items in the chosen order', () => {
    const order = normalizeNavOrder(['budgets', 'insights'], SCOPE_HOUSEHOLD)
    expect(orderNavItems(SCOPE_HOUSEHOLD, order).map((item) => item.label)).toEqual([
      'Budgets', 'Insights', 'Investments', 'Reports', 'Goals', 'Members', 'Settings',
    ])
  })
})
