export type TreeCategory = { id: number, name: string, parent_id?: number | null }

export type CategoryTreeChild<T extends TreeCategory> = { category: T, path: string }

export type CategoryTreeNode<T extends TreeCategory> = {
  category: T
  path: string
  children: CategoryTreeChild<T>[]
}

export type CategoryTreeEntry<T extends TreeCategory> = {
  category: T
  path: string
  depth: 0 | 1
}

// Two-level category tree shared by CategoryPicker and Settings (#971).
// Children follow their parent. A child whose parent is not in the list
// stands at the top level.
export function buildCategoryTree<T extends TreeCategory>(categories: T[], separator = ' / '): CategoryTreeNode<T>[] {
  const ids = new Set(categories.map((c) => c.id))
  const top = categories.filter((c) => c.parent_id == null || !ids.has(c.parent_id))
  return top.map((c) => ({
    category: c,
    path: c.name,
    children: categories
      .filter((child) => child.parent_id === c.id && child.id !== c.id)
      .map((child) => ({ category: child, path: c.name + separator + child.name })),
  }))
}

// Flattens the tree in display order for the searchable picker list.
export function flattenCategoryTree<T extends TreeCategory>(nodes: CategoryTreeNode<T>[]): CategoryTreeEntry<T>[] {
  return nodes.flatMap((node) => [
    { category: node.category, path: node.path, depth: 0 as const },
    ...node.children.map((child) => ({ category: child.category, path: child.path, depth: 1 as const })),
  ])
}
