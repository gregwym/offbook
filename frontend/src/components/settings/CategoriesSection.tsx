import { type FormEvent, useEffect, useMemo, useState } from 'react'
import { Check, Plus, Tag } from 'lucide-react'
import { useAuthStore } from '../../store/authStore'
import { useCategoriesStore } from '../../store/categoriesStore'
import { buildCategoryTree } from '../../lib/categoryTree'
import { categoryErr } from '../../lib/categoryErr'
import type { Category } from '../../types/category'
import { categoryPath, plural } from './categoryText'
import { CategoryRow } from './CategoryRow'

export function CategoriesSection() {
  const { categories, loaded, error: loadError, fetch, create, update, remove } = useCategoriesStore()
  const canManage = useAuthStore((s) => s.user?.is_admin === true)
  const [name, setName] = useState('')
  const [parentID, setParentID] = useState('')
  const [adding, setAdding] = useState(false)
  const [addError, setAddError] = useState<string | null>(null)
  const [flash, setFlash] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const [expanded, setExpanded] = useState<Set<number>>(() => new Set())
  const [searchCollapsed, setSearchCollapsed] = useState<Set<number>>(() => new Set())

  useEffect(() => { void fetch() }, [fetch])

  const tree = useMemo(() => buildCategoryTree(categories), [categories])
  const byID = useMemo(() => new Map(categories.map((c) => [c.id, c])), [categories])
  const paths = useMemo(() => new Map(categories.map((c) => [c.id, categoryPath(c, byID)])), [categories, byID])
  // Only top-level categories can be a group; the taxonomy is two levels.
  const groups = categories.filter((c) => c.parent_id == null)
  const searchText = query.trim().toLowerCase()
  const searching = searchText.length > 0
  // Search keeps matching parents open without touching the browsing state.
  const visibleTree = searching
    ? tree.flatMap((node) => {
        if (node.category.name.toLowerCase().includes(searchText)) return [node]
        const children = node.children.filter((child) => child.category.name.toLowerCase().includes(searchText))
        return children.length > 0 ? [{ ...node, children }] : []
      })
    : tree

  const showFlash = (msg: string) => {
    setFlash(msg)
    window.setTimeout(() => setFlash(null), 2500)
  }

  const changeQuery = (next: string) => {
    setQuery(next)
    setSearchCollapsed(new Set())
  }

  const toggleGroup = (id: number) => {
    const updateSet = (current: Set<number>) => {
      const next = new Set(current)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    }
    if (searching) setSearchCollapsed(updateSet)
    else setExpanded(updateSet)
  }

  const updateRow = async (c: Category, patch: { name?: string; parent_id?: number | null }) => {
    const r = await update(c.id, patch)
    if (patch.name !== undefined && patch.parent_id === undefined) showFlash(`Renamed to “${r.name}”`)
    else if (patch.parent_id !== undefined && patch.name === undefined) showFlash(`Moved “${r.name}”`)
    else showFlash(`Updated “${r.name}”`)
  }

  const deleteRow = async (c: Category, replaceWith: number | 'none') => {
    const moved = await remove(c.id, replaceWith)
    const into = replaceWith === 'none' ? undefined : byID.get(replaceWith)?.name
    const n = moved.transactions + moved.splits
    const what = n > 0 ? ` and moved ${plural(n, 'transaction')}` : ''
    showFlash(into ? `Merged “${c.name}” into “${into}”` : `Deleted “${c.name}”${what}`)
  }

  const add = async (e: FormEvent) => {
    e.preventDefault()
    if (!canManage) return
    if (!name.trim()) {
      setAddError('Enter a name for the category.')
      return
    }
    setAdding(true)
    setAddError(null)
    try {
      const c = await create({ name: name.trim(), parent_id: parentID ? Number(parentID) : null })
      setName('')
      setParentID('')
      // A new child must be visible immediately, even if it was added while
      // its parent was collapsed or an old search filter was active.
      changeQuery('')
      if (c.parent_id != null) {
        const groupID = c.parent_id
        setExpanded((current) => {
          if (current.has(groupID)) return current
          const next = new Set(current)
          next.add(groupID)
          return next
        })
      }
      showFlash(`Added “${c.name}”`)
    } catch (err) {
      setFlash(null)
      setAddError(categoryErr(err, name.trim()))
    } finally {
      setAdding(false)
    }
  }

  return (
    <section id="categories" aria-labelledby="categories-heading" className="rounded-lg border border-gray-200 bg-surface">
      <div className="flex items-center justify-between border-b border-gray-200 px-5 py-3">
        <div className="flex items-center gap-2">
          <Tag size={16} className="text-gray-500" />
          <h2 id="categories-heading" className="text-base font-medium text-gray-900">Categories</h2>
        </div>
      </div>

      <div className="space-y-4 px-5 py-4">
        <p className="text-sm text-gray-600">
          {canManage
            ? 'All accounts share this category catalog. Add, rename, move, merge or delete categories here; they show up wherever anyone picks a category.'
            : 'All accounts share this category catalog. An instance administrator manages its names and hierarchy; you can pick any existing category for your transactions, rules and budgets.'}
        </p>

        {canManage && <form onSubmit={(e) => void add(e)} className="flex flex-col gap-2 sm:flex-row sm:items-end">
          <label className="flex-1 text-sm">
            <span className="mb-1 block font-medium text-gray-700">New category</span>
            <input
              type="text"
              value={name}
              maxLength={60}
              onChange={(e) => { setName(e.target.value); if (addError) setAddError(null) }}
              placeholder="e.g. Coffee"
              aria-invalid={addError ? true : undefined}
              aria-describedby={addError ? 'category-add-error' : undefined}
              className="min-h-10 w-full rounded-md border border-gray-300 px-3 py-2 text-sm"
            />
          </label>
          <label className="text-sm sm:w-56">
            <span className="mb-1 block font-medium text-gray-700">Group under (optional)</span>
            <select
              value={parentID}
              onChange={(e) => setParentID(e.target.value)}
              className="min-h-10 w-full rounded-md border border-gray-300 bg-surface px-3 py-2 text-sm"
            >
              <option value="">None</option>
              {groups.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
          </label>
          <button
            type="submit"
            disabled={adding}
            className="inline-flex min-h-10 items-center justify-center gap-1 rounded-md bg-indigo-600 px-4 py-2 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
          >
            <Plus size={16} /> {adding ? 'Adding…' : 'Add category'}
          </button>
        </form>}
        {addError && (
          <p id="category-add-error" role="alert" className="text-sm text-red-700">{addError}</p>
        )}

        <div>
          {/* The note sits by the list, not in the header, so it stays in
              view on a phone after a delete deep in the list. */}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="text-sm font-medium text-gray-900">All categories</h3>
            {flash && (
              <span role="status" className="inline-flex items-center gap-1 text-xs text-emerald-700">
                <Check size={14} /> {flash}
              </span>
            )}
          </div>
          {!loaded && !loadError && <p className="mt-2 text-sm text-gray-400">Loading categories…</p>}
          {loadError && <p className="mt-2 text-sm text-red-700">Couldn't load categories: {loadError}</p>}
          {loaded && categories.length === 0 && (
            <p className="mt-2 text-sm text-gray-500">No categories yet.</p>
          )}
          {categories.length > 0 && (
            <div className="mt-3 space-y-2">
              <input
                type="search"
                value={query}
                onChange={(e) => changeQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Escape' && query) {
                    e.preventDefault()
                    changeQuery('')
                  }
                }}
                placeholder="Search categories"
                aria-label="Search categories"
                className="min-h-10 w-full rounded-md border border-gray-300 bg-surface px-3 py-2 text-sm"
              />
              {visibleTree.length > 0 ? (
                <ul aria-label="Categories" className="divide-y divide-gray-100 rounded-md border border-gray-200">
                  {visibleTree.flatMap((node) => {
                    const c = node.category
                    const children = node.children
                    const hasChildren = children.length > 0
                    const open = hasChildren && (searching ? !searchCollapsed.has(c.id) : expanded.has(c.id))
                    const childRowIDs = children.map((child) => `category-row-${child.category.id}`)
                    const rows = [
                      <li key={c.id}>
                        <CategoryRow
                          category={c}
                          canManage={canManage}
                          groups={groups}
                          paths={paths}
                          onUpdate={(patch) => updateRow(c, patch)}
                          replacements={categories.filter((x) => x.id !== c.id)}
                          onDelete={(replaceWith) => deleteRow(c, replaceWith)}
                          childCount={hasChildren ? children.length : undefined}
                          expanded={hasChildren ? open : undefined}
                          controlsID={open ? childRowIDs.join(' ') : undefined}
                          onToggle={hasChildren ? () => toggleGroup(c.id) : undefined}
                        />
                      </li>,
                    ]
                    if (open) {
                      for (const [index, child] of children.entries()) {
                        rows.push(
                          <li
                            key={child.category.id}
                            id={childRowIDs[index]}
                            className="bg-gray-50/50"
                          >
                            <CategoryRow
                              category={child.category}
                              parentID={c.id}
                              parentName={c.name}
                              depth={1}
                              canManage={canManage}
                              groups={groups}
                              paths={paths}
                              onUpdate={(patch) => updateRow(child.category, patch)}
                              replacements={categories.filter((x) => x.id !== child.category.id)}
                              onDelete={(replaceWith) => deleteRow(child.category, replaceWith)}
                            />
                          </li>,
                        )
                      }
                    }
                    return rows
                  })}
                </ul>
              ) : (
                <p className="mt-2 text-sm text-gray-500">No matching categories</p>
              )}
            </div>
          )}
        </div>
      </div>
    </section>
  )
}
