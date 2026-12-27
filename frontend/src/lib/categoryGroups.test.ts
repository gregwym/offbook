import { describe, expect, it } from 'vitest'
import type { SpendByCategoryItem } from '../types/dashboard'
import { categoryKey } from './categoryTree'
import { categoryCatalog, parentOf } from './categoryTree'
import { groupCategoryChanges, groupSpendByCategory } from './categoryGroups'

const cat = (id: number, name: string, parent_id: number | null = null, color: string | null = null) =>
  ({ id, name, parent_id, color })

const spend = (category_id: number | null, name: string, amount: string, complete = true): SpendByCategoryItem =>
  ({ category_id, name, amount, complete })

// Food & Dining (1) owns Groceries (2) and Restaurants (3); Shopping (4) has
// its own Coffee (12); Coffee (2? id 11) under Food tests same names.
const catalog = categoryCatalog([
  cat(1, 'Food & Dining', null, '#111111'),
  cat(2, 'Groceries', 1, '#222222'),
  cat(3, 'Restaurants', 1, '#333333'),
  cat(4, 'Shopping', null, '#444444'),
  cat(11, 'Coffee', 1, '#aaaaaa'),
  cat(12, 'Coffee', 4, '#bbbbbb'),
])

describe('categoryTree catalog helpers', () => {
  it('finds a parent only when the shared catalog knows it', () => {
    expect(parentOf(catalog, 2)).toBe(1)
    expect(parentOf(catalog, 1)).toBeNull()
    expect(parentOf(catalog, 99)).toBeNull()
    expect(parentOf(catalog, null)).toBeNull()
    // A parent id missing from the catalog is not guessed or invented.
    const orphan = categoryCatalog([cat(5, 'Orphan', 404)])
    expect(parentOf(orphan, 5)).toBeNull()
  })

  it('writes stable category keys', () => {
    expect(categoryKey(12)).toBe('category:12')
    expect(categoryKey(null)).toBe('category:none')
  })
})

describe('groupSpendByCategory', () => {
  it('summarises a parent with direct and child postings, keeps the subtotal and its visible children', () => {
    const groups = groupSpendByCategory(catalog, [
      spend(2, 'Groceries', '380'),
      spend(1, 'Food & Dining', '30'),
      spend(3, 'Restaurants', '210'),
      spend(4, 'Shopping', '250'),
    ])
    expect(groups.map((g) => [g.key, g.name, g.amount, g.hasChildren, g.direct?.amount, g.children.map((c) => [c.name, c.amount])])).toEqual([
      ['category:1', 'Food & Dining', '620', true, '30', [['Groceries', '380'], ['Restaurants', '210']]],
      ['category:4', 'Shopping', '250', false, '250', []],
    ])
    expect(groups[0].target).toEqual({ categoryID: 1, subcategoryIDs: [2, 3] })
    expect(groups[1].target).toEqual({ categoryID: 4 })
  })

  it('finds a parent named only by the catalog when the parent has no direct postings', () => {
    const groups = groupSpendByCategory(catalog, [spend(2, 'Groceries', '380'), spend(3, 'Restaurants', '210')])
    expect(groups).toHaveLength(1)
    expect(groups[0]).toMatchObject({
      key: 'category:1', categoryID: 1, name: 'Food & Dining', catalog: { id: 1 }, direct: null,
      amount: '590', hasChildren: true, complete: true,
      target: { categoryID: 1, subcategoryIDs: [2, 3] },
    })
  })

  it('keeps children with the same name in their own parent groups', () => {
    const groups = groupSpendByCategory(catalog, [spend(11, 'Coffee', '40'), spend(12, 'Coffee', '90')])
    expect(groups.map((g) => [g.name, g.amount, g.children.map((c) => c.category_id)])).toEqual([
      ['Shopping', '90', [12]],
      ['Food & Dining', '40', [11]],
    ])
  })

  it('keeps unknown catalog categories and uncategorized visible without guessing a parent', () => {
    const groups = groupSpendByCategory(catalog, [
      spend(99, 'Mystery', '70', false),
      spend(null, 'Uncategorized', '15'),
      spend(3, 'Restaurants', '210'),
    ])
    expect(groups.map((g) => [g.key, g.name, g.amount, g.hasChildren, g.complete])).toEqual([
      ['category:1', 'Food & Dining', '210', true, true],
      ['category:99', 'Mystery', '70', false, false],
      ['category:none', 'Uncategorized', '15', false, true],
    ])
  })

  it('adds refunds and mixed direct postings with decimal precision', () => {
    const groups = groupSpendByCategory(catalog, [
      spend(1, 'Food & Dining', '10.10'),
      spend(2, 'Groceries', '0.20'),
      spend(3, 'Restaurants', '-20.05'),
    ])
    expect(groups[0].amount).toBe('-9.75')
    expect(groups[0].complete).toBe(true)
  })

  it('keeps a group whose components cancel to zero so it can still be expanded', () => {
    const groups = groupSpendByCategory(catalog, [spend(2, 'Groceries', '100'), spend(3, 'Restaurants', '-100')])
    expect(groups).toHaveLength(1)
    expect(groups[0]).toMatchObject({ key: 'category:1', amount: '0', hasChildren: true })
    expect(groups[0].children.map((c) => c.amount)).toEqual(['100', '-100'])
  })

  it('drops a group from a fresh result when every one of its rows is gone', () => {
    expect(groupSpendByCategory(catalog, [spend(4, 'Shopping', '250')]).map((g) => g.key)).toEqual(['category:4'])
  })
})

describe('groupCategoryChanges', () => {
  it('aggregates each period by parent before comparing, including previous-only groups and children', () => {
    const current = [spend(1, 'Food & Dining', '30'), spend(2, 'Groceries', '380'), spend(4, 'Shopping', '250')]
    const before = [spend(1, 'Food & Dining', '10'), spend(2, 'Groceries', '100'), spend(3, 'Restaurants', '200'), spend(7, 'Travel', '150')]
    const changes = groupCategoryChanges(catalog, current, before)
    expect(changes.map((g) => [g.category_id, g.name, g.amount, g.before, g.change, g.children.map((c) => [c.category_id, c.amount, c.before, c.change])])).toEqual([
      [4, 'Shopping', '250', '0', '250', []],
      [7, 'Travel', '0', '150', '-150', []],
      [1, 'Food & Dining', '410', '310', '100', [
        [2, '380', '100', '280'],
        [3, '0', '200', '-200'],
      ]],
    ])
    const food = changes.find((g) => g.key === 'category:1')!
    expect(food.direct).toMatchObject({ category_id: 1, amount: '30', before: '10', change: '20' })
    expect(food.before).toBe('310')
    expect(food.target).toEqual({ categoryID: 1, subcategoryIDs: [2, 3] })
  })

  it('nulls a group change when any included row is incomplete on either side', () => {
    const changes = groupCategoryChanges(catalog, [spend(2, 'Groceries', '100', false), spend(3, 'Restaurants', '50')], [spend(2, 'Groceries', '80'), spend(3, 'Restaurants', '50')])
    expect(changes[0].change).toBeNull()
    expect(changes[0].complete).toBe(false)
    expect(changes[0].children.every((c) => c.change === null)).toBe(false)
  })

  it('keeps a cancelled-out active group visible with a zero group change', () => {
    const changes = groupCategoryChanges(catalog, [spend(2, 'Groceries', '100'), spend(3, 'Restaurants', '-100')], [])
    expect(changes).toHaveLength(1)
    expect(changes[0]).toMatchObject({ key: 'category:1', amount: '0', before: '0', change: '0' })
    expect(changes[0].children.map((c) => c.change)).toEqual(['100', '-100'])
  })
})
