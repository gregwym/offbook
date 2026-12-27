import { useEffect, useMemo, useState } from 'react'
import { ChevronDown, Plus, Search } from 'lucide-react'
import { useAuthStore } from '../../store/authStore'
import { useCategoriesStore } from '../../store/categoriesStore'
import { useFlash } from '../../hooks/useFlash'
import type { CategoryPatch } from '../../api/categories'
import { buildCategoryTree } from '../../lib/categoryTree'
import type { Category } from '../../types/category'
import { categoryPath, plural } from './categoryText'
import { CategoryIcon } from '../CategoryIcon'
import { LoadFailed } from '../LoadFailed'
import { NewCategoryDialog } from '../NewCategoryDialog'
import { RowLink } from '../RowLink'
import { CategoryDrawer } from './CategoryDrawer'
import { SettingsCard } from './SettingsCard'

export function CategoriesSection() {
  const { categories, loaded, error: loadError, fetch, update, remove } = useCategoriesStore()
  const canManage = useAuthStore((s) => s.user?.is_admin === true)
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<number | null>(null)
  const [flash, showFlash] = useFlash<string>(2500)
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

  const updateRow = async (c: Category, patch: CategoryPatch) => {
    const r = await update(c.id, patch)
    const named = patch.name !== undefined
    const moved = patch.parent_id !== undefined
    const restyled = patch.icon !== undefined || patch.color !== undefined
    if (named && !moved && !restyled) showFlash(`Renamed to “${r.name}”`)
    else if (moved && !named && !restyled) showFlash(`Moved “${r.name}”`)
    else showFlash(`Updated “${r.name}”`)
  }

  const deleteRow = async (c: Category, replaceWith: number | 'none') => {
    const moved = await remove(c.id, replaceWith)
    const into = replaceWith === 'none' ? undefined : byID.get(replaceWith)?.name
    const n = moved.transactions + moved.splits
    const what = n > 0 ? ` and moved ${plural(n, 'transaction')}` : ''
    showFlash(into ? `Merged “${c.name}” into “${into}”` : `Deleted “${c.name}”${what}`)
  }

  const added = (c: Category) => {
    setAdding(false)
    // A new child must be visible immediately, even if it was added while its
    // parent was collapsed or an old search was active.
    changeQuery('')
    if (c.parent_id != null) setExpanded((current) => new Set(current).add(c.parent_id!))
    showFlash(`Added “${c.name}”`)
  }

  const edited = canManage ? byID.get(editing ?? -1) : undefined

  return (
    <SettingsCard
      title="Categories"
      saved={flash}
      sub={canManage ? 'Everyone shares these categories.' : 'Everyone shares these categories. An instance administrator manages their names and groups.'}
      action={canManage && <button type="button" onClick={() => setAdding(true)} className="btn btn-sm btn-primary shrink-0"><Plus size={15} /> New category</button>}
    >
      {!loaded && !loadError && <p className="text-soft">Loading categories…</p>}
      {!loaded && loadError && <LoadFailed what="your categories" retry={() => void fetch()} />}
      {loaded && categories.length === 0 && <p className="text-sub">No categories yet.</p>}
      {categories.length > 0 && (
        <>
          <label className="relative block">
            <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-soft" aria-hidden="true" />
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
              className="input w-full pl-9!"
            />
          </label>
          {visibleTree.length === 0 && <p className="empty">No matching categories</p>}
          <ul aria-label="Categories" className="mt-2">
            {visibleTree.map(({ category: c, children }) => {
              const open = searching ? !searchCollapsed.has(c.id) : expanded.has(c.id)
              const edit = canManage ? setEditing : undefined
              if (children.length === 0) return <Row key={c.id} category={c} onEdit={edit} />
              return (
                <li key={c.id} data-category-id={c.id} className="border-t border-line first:border-t-0">
                  <button
                    type="button"
                    onClick={() => toggleGroup(c.id)}
                    aria-expanded={open}
                    aria-controls={open ? `category-group-${c.id}` : undefined}
                    aria-label={`${open ? 'Collapse' : 'Expand'} ${c.name}`}
                    className="flex min-h-14 w-full items-center gap-3 py-2 text-left hover:bg-canvas"
                  >
                    <CategoryIcon category={c} />
                    <span className="min-w-0 wrap-anywhere font-semibold text-ink">{c.name}</span>
                    <span className="badge">{children.length}</span>
                    <ChevronDown size={16} className={`mr-0.5 ml-auto shrink-0 text-sub transition-transform ${open ? 'rotate-180' : ''}`} aria-hidden="true" />
                  </button>
                  {open && (
                    <ul id={`category-group-${c.id}`} aria-label={c.name} className="mb-2 ml-4 border-l border-line pl-4 md:pl-6">
                      {edit && (
                        <li className="relative flex min-h-11 items-center gap-3 text-sub hover:bg-canvas hover:text-ink">
                          <span className="min-w-0 flex-1 text-[0.8125rem]">Edit this group</span>
                          <RowLink wide onOpen={() => edit(c.id)} label={`Edit ${c.name}`} />
                        </li>
                      )}
                      {children.map((child) => <Row key={child.category.id} category={child.category} small onEdit={edit} />)}
                    </ul>
                  )}
                </li>
              )
            })}
          </ul>
        </>
      )}
      {adding && <NewCategoryDialog onCreated={added} onCancel={() => setAdding(false)} />}
      {edited && (
        <CategoryDrawer
          key={edited.id}
          category={edited}
          groups={groups}
          paths={paths}
          replacements={categories.filter((x) => x.id !== edited.id)}
          onUpdate={(patch) => updateRow(edited, patch)}
          onDelete={(replaceWith) => deleteRow(edited, replaceWith)}
          onClose={() => setEditing(null)}
        />
      )}
    </SettingsCard>
  )
}

function Row({ category, small, onEdit }: { category: Category; small?: boolean; onEdit?: (id: number) => void }) {
  return (
    <li data-category-id={category.id} className={`relative flex items-center gap-3 border-t border-line py-2 ${onEdit ? 'hover:bg-canvas' : ''} ${small ? 'min-h-12' : 'min-h-14 first:border-t-0'}`}>
      <CategoryIcon category={category} size={small ? 30 : 34} />
      <span className={`min-w-0 flex-1 wrap-anywhere ${small ? 'text-body' : 'font-semibold text-ink'}`}>{category.name}</span>
      {onEdit && <RowLink wide onOpen={() => onEdit(category.id)} label={`Edit ${category.name}`} />}
    </li>
  )
}
