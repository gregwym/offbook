import { describe, expect, it } from 'vitest'
import { buildCategoryTree, flattenCategoryTree } from './categoryTree'

describe('categoryTree', () => {
  it('keeps input order, groups children by ID and falls back to top level for missing parents', () => {
    const categories = [
      { id: 1, name: 'Food', parent_id: null },
      { id: 11, name: 'Restaurants', parent_id: 1 },
      { id: 12, name: 'Coffee', parent_id: 1 },
      { id: 2, name: 'Coffee', parent_id: null },
      { id: 61, name: 'Stray', parent_id: 999 },
    ]
    const tree = buildCategoryTree(categories)
    expect(tree.map((node) => ({
      id: node.category.id,
      path: node.path,
      children: node.children.map((child) => ({ id: child.category.id, path: child.path })),
    }))).toEqual([
      {
        id: 1,
        path: 'Food',
        children: [
          { id: 11, path: 'Food / Restaurants' },
          { id: 12, path: 'Food / Coffee' },
        ],
      },
      { id: 2, path: 'Coffee', children: [] },
      { id: 61, path: 'Stray', children: [] },
    ])
    expect(flattenCategoryTree(tree)).toEqual([
      { category: categories[0], path: 'Food', depth: 0 },
      { category: categories[1], path: 'Food / Restaurants', depth: 1 },
      { category: categories[2], path: 'Food / Coffee', depth: 1 },
      { category: categories[3], path: 'Coffee', depth: 0 },
      { category: categories[4], path: 'Stray', depth: 0 },
    ])
  })
})
