export type TreeCategory = { id: number, name: string, parent_id?: number | null }

export type CategoryCatalogEntry = TreeCategory & { color?: string | null, icon?: string | null }
export type CategoryCatalog = ReadonlyMap<number, CategoryCatalogEntry>

// categoryCatalog indexes the shared category directory by ID. Grouping reads
// names, colors, icons and parents only from here, never from a second shape.
export function categoryCatalog<T extends CategoryCatalogEntry>(categories: readonly T[]): Map<number, T> {
  return new Map(categories.map((c) => [c.id, c]))
}

// parentOf returns an existing parent from the shared catalog. A missing
// parent, a self-reference or a two-way cycle leaves the category on its own;
// callers never guess where an unknown category belongs.
export function parentOf(catalog: CategoryCatalog, id: number | null | undefined): number | null {
  if (id == null) return null
  const parent = catalog.get(id)?.parent_id
  if (parent == null || parent === id || !catalog.has(parent)) return null
  if (catalog.get(parent)?.parent_id === id) return null
  return parent
}

// childIDsOf lists the catalog children of one parent in catalog order.
export function childIDsOf(catalog: CategoryCatalog, id: number | null | undefined): number[] {
  if (id == null) return []
  const ids: number[] = []
  for (const entry of catalog.values()) {
    if (entry.id !== id && parentOf(catalog, entry.id) === id) ids.push(entry.id)
  }
  return ids
}

// categoryKey is the stable key of a top-level category group: "category:<id>"
// or "category:none" for Uncategorized, matching Reports group keys.
export function categoryKey(id: number | null | undefined): string {
  return id == null ? 'category:none' : `category:${id}`
}

// categoryIDFromKey reads a Reports category group key back. Non-category
// groups (merchants, accounts) return undefined.
export function categoryIDFromKey(key: string): number | null | undefined {
  if (key === 'category:none') return null
  if (!key.startsWith('category:')) return undefined
  const raw = key.slice('category:'.length)
  const id = Number(raw)
  return Number.isInteger(id) && id > 0 && String(id) === raw ? id : undefined
}

type CategoryTreeChild<T extends TreeCategory> = { category: T, path: string }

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
