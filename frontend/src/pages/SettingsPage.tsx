import { useCallback, useEffect, useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { usePlaidLink, type PlaidLinkError } from 'react-plaid-link'
import { clearPendingLink, savePendingLink } from '../lib/plaidOAuth'
import { LINKED_INSTITUTIONS_ID } from '../lib/plaidReconnect'
import { AlertTriangle, Check, ChevronDown, ChevronRight, Info, Landmark, Palette, Pencil, Plug, Plus, RefreshCw, Tag, Trash2, X } from 'lucide-react'
import { setThemePreference, useThemePreference, type ThemePreference } from '../lib/theme'
import { PlaidRelinkModal } from '../components/PlaidRelinkModal'
import { MCPKeySection } from '../components/MCPKeySection'
import { TimeAgo } from '../components/TimeAgo'
import {
  createLinkToken,
  disconnectItem,
  undoReplacement,
  dismissSyncError,
  listItems,
  listSyncErrors,
  needsPlaidRelinkReview,
  retrySyncError,
  syncItem,
} from '../api/plaid'
import { getHealth } from '../api/health'
import { useHashAnchor } from '../hooks/useHashAnchor'
import { getUserSettings, updateUserSettings } from '../api/userSettings'
import { GlobalAISettingsSection } from '../components/GlobalAISettingsSection'
import { useAuthStore } from '../store/authStore'
import { getCategoryUsage } from '../api/categories'
import { useCategoriesStore } from '../store/categoriesStore'
import { buildCategoryTree } from '../lib/categoryTree'
import { categoryErr } from '../lib/categoryErr'
import type { Category, CategoryUsage } from '../types/category'
import type { PlaidItem, PlaidSyncError } from '../types/plaid'
import type { UserSettingsView } from '../types/userSettings'

export function SettingsPage() {
  // "Manage categories" links land on #categories (#581); the reconnect
  // banner and Accounts pill land on #linked-institutions (#641). The target
  // stays pinned while the sections above it finish loading (#647).
  const { hash } = useLocation()
  useHashAnchor(hash)
  return (
    <div className="space-y-8">
      <div>
        <h1 className="text-2xl font-semibold text-gray-900">Settings</h1>
      </div>
      <AppearanceSection />
      <CategoriesSection />
      <GlobalAISettingsSection />
      <MCPKeySection />
      <PriceSettingsSection />
      <LinkedInstitutionsSection />
      <AboutSection />
    </div>
  )
}

const THEME_OPTIONS: Array<{ value: ThemePreference; label: string; hint: string }> = [
  { value: 'system', label: 'System', hint: 'Follow this device setting' },
  { value: 'light', label: 'Light', hint: 'Always use light colors' },
  { value: 'dark', label: 'Dark', hint: 'Always use dark colors' },
]

// AppearanceSection stores the theme preference per device in localStorage;
// it needs no account or backend field, so sign-in and setup pages match.
function AppearanceSection() {
  const theme = useThemePreference()
  return (
    <section id="appearance" aria-labelledby="appearance-heading" className="rounded-lg border border-gray-200 bg-surface">
      <div className="flex items-center gap-2 border-b border-gray-200 px-5 py-3">
        <Palette size={16} className="text-gray-500" />
        <h2 id="appearance-heading" className="text-base font-medium text-gray-900">Appearance</h2>
      </div>
      <div className="px-5 py-4">
        <p className="text-sm text-gray-600">Choose how Offbook looks on this device.</p>
        <fieldset className="mt-3">
          <legend className="sr-only">Theme</legend>
          <div className="grid gap-2 sm:grid-cols-3">
            {THEME_OPTIONS.map((option) => {
              const checked = theme === option.value
              const hintID = `appearance-${option.value}-hint`
              return (
                <label
                  key={option.value}
                  className={[
                    'flex cursor-pointer items-start gap-2 rounded-md border p-3',
                    checked ? 'border-indigo-500 bg-indigo-50' : 'border-gray-200 hover:bg-gray-50',
                  ].join(' ')}
                >
                  <input
                    type="radio"
                    name="appearance-theme"
                    value={option.value}
                    checked={checked}
                    onChange={() => setThemePreference(option.value)}
                    aria-label={option.label}
                    aria-describedby={hintID}
                    className="mt-0.5"
                  />
                  <div>
                    <div className="text-sm font-medium text-gray-900">{option.label}</div>
                    <div id={hintID} className="text-xs text-gray-600">{option.hint}</div>
                  </div>
                </label>
              )
            })}
          </div>
        </fieldset>
      </div>
    </section>
  )
}

// CategoriesSection manages the instance-wide shared catalog. Every member
// can read and select from it; only an instance administrator sees and can use
// create, rename/move and merge/delete controls. The server enforces the same
// permission on every write.
function categoryPath(c: Category, byID: Map<number, Category>): string {
  if (c.parent_id != null) {
    const p = byID.get(c.parent_id)
    if (p) return `${p.name} / ${c.name}`
  }
  return c.name
}

function CategoriesSection() {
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

function plural(n: number, noun: string, nouns = `${noun}s`): string {
  return `${n} ${n === 1 ? noun : nouns}`
}

// usageSentence lists what uses a category, e.g. "2 transactions, 1 rule
// and 1 budget".
function usageSentence(u: CategoryUsage): string {
  const parts = [
    u.transactions > 0 && plural(u.transactions, 'transaction'),
    u.splits > 0 && plural(u.splits, 'split line'),
    u.rules > 0 && plural(u.rules, 'rule'),
    u.budgets > 0 && plural(u.budgets, 'budget'),
    u.subcategories > 0 && plural(u.subcategories, 'subcategory', 'subcategories'),
  ].filter(Boolean) as string[]
  if (parts.length <= 1) return parts.join('')
  return `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`
}

const roleSlugs = new Set(['income', 'transfer', 'reconciliation'])

function CategoryRow({ category, parentID, parentName, canManage, groups, paths, onUpdate, replacements, onDelete, depth = 0, childCount, expanded, controlsID, onToggle }: {
  category: Category
  parentID?: number
  parentName?: string
  canManage: boolean
  groups: Category[]
  paths: Map<number, string>
  onUpdate: (patch: { name?: string; parent_id?: number | null }) => Promise<void>
  replacements: Category[]
  onDelete: (replaceWith: number | 'none') => Promise<void>
  depth?: 0 | 1
  childCount?: number
  expanded?: boolean
  controlsID?: string
  onToggle?: () => void
}) {
  const [deleting, setDeleting] = useState(false)
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(category.name)
  const parentText = category.parent_id != null ? String(category.parent_id) : ''
  const [parentDraft, setParentDraft] = useState(parentText)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const indentation = depth > 0 ? 'pl-9 pr-3' : 'px-3'
  const roleProtected = roleSlugs.has(category.slug)

  const startEditing = () => {
    setDraft(category.name)
    setParentDraft(category.parent_id != null ? String(category.parent_id) : '')
    setError(null)
    setEditing(true)
  }

  const save = async (e: FormEvent) => {
    e.preventDefault()
    const patch: { name?: string; parent_id?: number | null } = {}
    if (draft.trim() !== category.name) {
      if (!draft.trim()) {
        setError('Enter a name for the category.')
        return
      }
      patch.name = draft.trim()
    }
    const nextParent = parentDraft ? Number(parentDraft) : null
    const currentParent = category.parent_id ?? null
    if (nextParent !== currentParent) patch.parent_id = nextParent
    if (patch.name === undefined && patch.parent_id === undefined) {
      setEditing(false)
      return
    }
    setSaving(true)
    setError(null)
    try {
      await onUpdate(patch)
      setEditing(false)
    } catch (err) {
      setError(categoryErr(err, draft.trim()))
    } finally {
      setSaving(false)
    }
  }

  if (editing) {
    return (
      <div data-category-id={category.id} data-parent-id={parentID} data-depth={depth} className={`${indentation} py-2`}>
        <form onSubmit={(e) => void save(e)} className="flex flex-wrap items-center gap-2">
          <input
            type="text"
            value={draft}
            maxLength={60}
            autoFocus
            aria-label={`New name for ${category.name}`}
            onChange={(e) => { setDraft(e.target.value); if (error) setError(null) }}
            onKeyDown={(e) => { if (e.key === 'Escape') { setEditing(false); setDraft(category.name); setParentDraft(parentText); setError(null) } }}
            className="min-h-9 min-w-0 flex-1 rounded-md border border-gray-300 px-2 py-1 text-sm"
          />
          {!roleProtected && <label className="text-xs text-gray-600">
            <span className="sr-only">Group for {category.name}</span>
            <select
              aria-label={`Group for ${category.name}`}
              value={parentDraft}
              onChange={(e) => { setParentDraft(e.target.value); if (error) setError(null) }}
              className="min-h-9 rounded-md border border-gray-300 bg-surface px-2 text-sm"
            >
              <option value="">None</option>
              {groups.filter((g) => g.id !== category.id).map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
            </select>
          </label>}
          <button
            type="submit"
            disabled={saving}
            className="min-h-9 rounded-md bg-indigo-600 px-3 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
          >
            {saving ? 'Saving…' : 'Save'}
          </button>
          <button
            type="button"
            onClick={() => { setEditing(false); setDraft(category.name); setParentDraft(parentText); setError(null) }}
            className="min-h-9 rounded-md px-3 text-sm text-gray-700 hover:bg-gray-100"
          >
            Cancel
          </button>
        </form>
        {error && <p role="alert" className="mt-1 text-sm text-red-700">{error}</p>}
      </div>
    )
  }

  if (deleting) {
    return (
      <div data-category-id={category.id} data-parent-id={parentID} data-depth={depth} className={`${indentation} py-3`}>
        <DeleteCategoryPanel
          category={category}
          paths={paths}
          replacements={replacements}
          onCancel={() => setDeleting(false)}
          onDelete={onDelete}
        />
      </div>
    )
  }

  return (
    <div
      data-category-id={category.id}
      data-parent-id={parentID}
      data-depth={depth}
      className={`flex flex-wrap items-center justify-between gap-x-3 gap-y-1 py-2 text-sm ${indentation}`}
    >
      <span className="flex min-w-0 flex-auto items-center gap-1">
        {onToggle && (
          <button
            type="button"
            onClick={onToggle}
            aria-expanded={expanded ? true : false}
            aria-controls={controlsID}
            aria-label={`${expanded ? 'Collapse' : 'Expand'} ${category.name}`}
            className="-ml-1 inline-flex min-h-9 min-w-9 shrink-0 items-center justify-center rounded-md text-gray-500 hover:bg-gray-100 hover:text-gray-700"
          >
            {expanded ? <ChevronDown size={16} aria-hidden="true" /> : <ChevronRight size={16} aria-hidden="true" />}
          </button>
        )}
        <span className="min-w-0 break-words wrap-anywhere">
          <span className="font-medium text-gray-900">{category.name}</span>
          {childCount != null && <span className="ml-1 text-xs tabular-nums text-gray-500">({childCount})</span>}
          {parentName && <span className="ml-2 text-xs text-gray-500">in {parentName}</span>}
          {roleProtected && <span className="ml-2 text-xs text-gray-500">accounting role</span>}
        </span>
      </span>
      {canManage && (
        <span className="ml-auto flex shrink-0 items-center gap-1">
          <button
            type="button"
            onClick={startEditing}
            aria-label={`Rename ${category.name}`}
            className="inline-flex min-h-9 items-center gap-1 rounded-md px-2 text-sm text-gray-700 hover:bg-gray-100"
          >
            <Pencil size={14} /> Rename
          </button>
          {!roleProtected && (
            <button
              type="button"
              onClick={() => setDeleting(true)}
              aria-label={`Delete or merge ${category.name}`}
              className="inline-flex min-h-9 items-center gap-1 rounded-md px-2 text-sm text-red-700 hover:bg-red-50"
            >
              <Trash2 size={14} /> Delete
            </button>
          )}
        </span>
      )}
    </div>
  )
}

// DeleteCategoryPanel confirms deleting a category (#575). It shows what
// uses the category and requires somewhere to move it: another category
// (which merges the two) or Uncategorized.
function DeleteCategoryPanel({ category, paths, replacements, onCancel, onDelete }: {
  category: Category
  paths: Map<number, string>
  replacements: Category[]
  onCancel: () => void
  onDelete: (replaceWith: number | 'none') => Promise<void>
}) {
  const [usage, setUsage] = useState<CategoryUsage | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [target, setTarget] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let cancelled = false
    getCategoryUsage(category.id)
      .then((u) => {
        if (cancelled) return
        setUsage(u)
        // Nothing to move: Uncategorized is as good a choice as any.
        if (Object.values(u).every((n) => n === 0)) setTarget((t) => t || 'none')
      })
      .catch((err: unknown) => { if (!cancelled) setLoadError(errMsg(err)) })
    return () => { cancelled = true }
  }, [category.id, attempt])

  const into = target && target !== 'none' ? replacements.find((c) => String(c.id) === target) : undefined
  const used = usage ? usageSentence(usage) : ''
  const titleID = `delete-category-${category.id}`

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!target) {
      setError('Choose where to move what uses this category.')
      return
    }
    setSaving(true)
    setError(null)
    try {
      await onDelete(target === 'none' ? 'none' : Number(target))
    } catch (err) {
      const code = (err as { response?: { data?: { code?: string } } })?.response?.data?.code
      setError(code === 'INVALID_REPLACEMENT'
        ? 'That category is no longer available. Pick another one.'
        : categoryErr(err, category.name))
      setSaving(false)
    }
  }

  return (
    <form
      onSubmit={(e) => void submit(e)}
      onKeyDown={(e) => { if (e.key === 'Escape') onCancel() }}
      aria-labelledby={titleID}
      className="space-y-3 text-sm"
    >
      <h4 id={titleID} className="font-medium text-gray-900">Delete “{category.name}”</h4>
      {!usage && !loadError && <p className="text-gray-400">Checking what uses it…</p>}
      {loadError && (
        <p className="text-red-700">
          Couldn't check what uses this category: {loadError}{' '}
          <button
            type="button"
            onClick={() => { setLoadError(null); setAttempt((n) => n + 1) }}
            className="font-medium underline"
          >
            Try again
          </button>
        </p>
      )}
      {usage && (
        <p className="text-gray-700">
          {used ? <>Used by {used}.</> : <>Nothing uses it yet.</>}
        </p>
      )}
      {usage && (
        <label className="block">
          <span className="mb-1 block font-medium text-gray-700">Move everything to</span>
          <select
            value={target}
            autoFocus
            onChange={(e) => { setTarget(e.target.value); if (error) setError(null) }}
            aria-invalid={error ? true : undefined}
            className="min-h-10 w-full rounded-md border border-gray-300 bg-surface px-3 py-2 text-sm sm:w-72"
          >
            <option value="">Choose a category…</option>
            <option value="none">Uncategorized</option>
            {replacements.map((c) => <option key={c.id} value={c.id}>{paths.get(c.id) ?? c.name}</option>)}
          </select>
        </label>
      )}
      {usage && used && into && (
        <p className="text-gray-600">
          Everything moves to “{into.name}”, which merges the two.
          {usage.budgets > 0 && ` If “${into.name}” already has a budget for the same period, the two amounts are added together.`}
        </p>
      )}
      {usage && used && target === 'none' && (
        <p className="text-gray-600">
          Transactions and split lines become uncategorized.
          {usage.rules > 0 && ' Rules stop setting a category; a rule with nothing else to do is turned off.'}
          {usage.budgets > 0 && ` Budgets for “${category.name}” are removed.`}
        </p>
      )}
      {usage && usage.subcategories > 0 && target && (
        <p className="text-gray-600">
          {into && (into.parent_id == null || into.parent_id === category.id)
            ? `Its subcategories move under “${into.name}”.`
            : 'Its subcategories become top-level categories.'}
        </p>
      )}
      {error && <p role="alert" className="text-red-700">{error}</p>}
      <div className="flex flex-wrap gap-2">
        <button
          type="submit"
          disabled={saving || !usage}
          className="min-h-10 rounded-md bg-red-600 px-4 font-medium text-white hover:bg-red-700 disabled:opacity-50"
        >
          {saving ? 'Working…' : into ? `Merge into “${into.name}”` : `Delete “${category.name}”`}
        </button>
        <button
          type="button"
          onClick={onCancel}
          className="min-h-10 rounded-md px-4 text-gray-700 hover:bg-gray-100"
        >
          Cancel
        </button>
      </div>
    </form>
  )
}

// AboutSection surfaces the running build's git SHA (from GET /health) so
// deploy freshness is verifiable from the UI without shell access (#310).
function AboutSection() {
  const [version, setVersion] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    void getHealth()
      .then((h) => { if (!cancelled) setVersion(h.version ?? 'unknown') })
      .catch(() => { if (!cancelled) setVersion('unknown') })
    return () => { cancelled = true }
  }, [])

  return (
    <section className="rounded-lg border border-gray-200 bg-surface">
      <div className="flex items-center gap-2 border-b border-gray-200 px-5 py-3">
        <Info size={16} className="text-gray-500" />
        <h2 className="text-base font-medium text-gray-900">About</h2>
      </div>
      <div className="px-5 py-4">
        <div className="grid gap-2 text-sm sm:flex sm:items-baseline sm:justify-between">
          <span className="shrink-0 text-gray-500">Build version</span>
          <span className="font-mono wrap-anywhere text-gray-900">{version ?? '…'}</span>
        </div>
      </div>
    </section>
  )
}

// Per-protocol presentation. Internal values stay claude|ollama|openai for
// wire stability; the UI frames them as protocols.
// PriceSettingsSection owns the scheduled price refresh opt-in (#338
// Phase 3). Kept separate from the AI section: it's a different egress
// consent (price providers, not AI providers), per ADR-0014 §3.
function PriceSettingsSection() {
  const [settings, setSettings] = useState<UserSettingsView | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [savedFlash, setSavedFlash] = useState(false)

  useEffect(() => {
    getUserSettings()
      .then((v) => setSettings(v))
      .catch((e: unknown) => setError(errMsg(e)))
  }, [])

  const toggle = async (enabled: boolean) => {
    setSaving(true)
    setError(null)
    try {
      const v = await updateUserSettings({ auto_price_refresh: enabled })
      setSettings(v)
      setSavedFlash(true)
      window.setTimeout(() => setSavedFlash(false), 1500)
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setSaving(false)
    }
  }

  if (!settings) {
    return (
      <section className="rounded-lg border border-gray-200 bg-surface px-5 py-6 text-sm text-gray-400">
        {error ?? 'Loading price settings…'}
      </section>
    )
  }

  return (
    <section className="rounded-lg border border-gray-200 bg-surface">
      <div className="flex items-center justify-between border-b border-gray-200 px-5 py-3">
        <div className="flex items-center gap-2">
          <RefreshCw size={16} className="text-gray-500" />
          <h2 className="text-base font-medium text-gray-900">Market Prices</h2>
        </div>
        {savedFlash && (
          <span className="inline-flex items-center gap-1 text-xs text-emerald-700">
            <Check size={14} /> Saved
          </span>
        )}
      </div>

      {error && (
        <div className="mx-5 mt-3 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          {error}
        </div>
      )}

      <div className="px-5 py-4">
        <label className="flex cursor-pointer items-start gap-3 text-sm">
          <input
            type="checkbox"
            className="mt-0.5"
            checked={settings.auto_price_refresh}
            onChange={(e) => void toggle(e.target.checked)}
            disabled={saving}
          />
          <span>
            <span className="font-medium text-gray-800">Refresh prices automatically (daily)</span>
            <span className="mt-0.5 block text-xs text-gray-500">
              Sends only symbols and dates to Stooq (stocks and funds), CoinGecko
              and Coinbase (crypto), Frankfurter (ECB exchange rates) and, when the server has a key, Alpha Vantage.
            </span>
          </span>
        </label>
      </div>
    </section>
  )
}

function LinkedInstitutionsSection() {
  const [items, setItems] = useState<PlaidItem[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [disconnecting, setDisconnecting] = useState<string | null>(null)
  const [syncing, setSyncing] = useState<string | null>(null)
  const [relinkItem, setRelinkItem] = useState<PlaidItem | null>(null)
  const [errorModalItem, setErrorModalItem] = useState<PlaidItem | null>(null)

  const [reconnectItemID, setReconnectItemID] = useState<string | null>(null)
  const [reconnectToken, setReconnectToken] = useState<string | null>(null)
  // Keyed by item: a failed attempt clears reconnectItemID, so the message
  // must remember which row it belongs to or it never renders (#641).
  const [reconnectError, setReconnectError] = useState<{ itemID: string; message: string; afterLink?: boolean } | null>(null)

  const refresh = useCallback(() => {
    return listItems()
      .then((r) => {
        setItems(r.items)
        setError(null)
      })
      .catch((e: unknown) => setError(errMsg(e)))
      .finally(() => setLoading(false))
  }, [])

  useEffect(() => {
    // setState only fires inside the then/catch callbacks — the effect body
    // itself is sync-pure, satisfying react-hooks/set-state-in-effect.
    void refresh()
  }, [refresh])

  const onSync = async (item: PlaidItem) => {
    setSyncing(item.plaid_item_id)
    setError(null)
    try {
      await syncItem(item.plaid_item_id)
      await refresh()
    } catch (e) {
      if (needsPlaidRelinkReview(e)) {
        await refresh()
        setRelinkItem(item)
      } else {
        setError(errMsg(e))
      }
    } finally {
      setSyncing(null)
    }
  }

  const onDisconnect = async (item: PlaidItem) => {
    const label = item.institution_name ?? item.plaid_item_id
    const question = item.replaces_item_id
      ? `Undo the ${label} replacement? Offbook will reconnect existing accounts to the original connection and disconnect this replacement. Existing transactions stay visible.`
      : `Disconnect ${label}? Existing accounts and transactions stay visible.`
    if (!window.confirm(question)) {
      return
    }
    setDisconnecting(item.plaid_item_id)
    setError(null)
    let originalID: string | undefined
    try {
      if (item.replaces_item_id) {
        originalID = await undoReplacement(item.plaid_item_id)
        setSyncing(originalID)
        await syncItem(originalID)
      } else {
        await disconnectItem(item.plaid_item_id)
      }
      await refresh()
    } catch (e) {
      await refresh()
      setError(originalID ? `Original connection restored. Sync did not finish: ${errMsg(e)}` : errMsg(e))
    } finally {
      if (originalID) setSyncing(null)
      setDisconnecting(null)
    }
  }

  const onReconnectSuccess = useCallback(() => {
    // Update-mode Link doesn't need a public_token exchange — the item's
    // access_token is unchanged. Resuming a sync is what actually clears
    // reauth_required once the credentials verify.
    clearPendingLink()
    setReconnectItemID(null)
    setReconnectToken(null)
    if (!reconnectItemID) return
    setSyncing(reconnectItemID)
    syncItem(reconnectItemID)
      .then(() => refresh())
      .catch((e: unknown) => {
        if (needsPlaidRelinkReview(e)) return refresh()
        setError(errMsg(e))
      })
      .finally(() => setSyncing(null))
  }, [reconnectItemID, refresh])

  const onReconnectExit = useCallback((exitError: PlaidLinkError | null) => {
    const itemID = reconnectItemID
    clearPendingLink()
    setReconnectItemID(null)
    setReconnectToken(null)
    if (exitError && itemID) {
      setReconnectError({
        itemID,
        message: exitError.display_message || exitError.error_message || 'Plaid closed before reauthorization finished.',
        afterLink: true,
      })
    }
  }, [reconnectItemID])

  const { open: openReconnectLink, ready: reconnectLinkReady } = usePlaidLink({
    token: reconnectToken,
    onSuccess: onReconnectSuccess,
    onExit: onReconnectExit,
  })

  useEffect(() => {
    if (reconnectToken && reconnectLinkReady) {
      openReconnectLink()
    }
  }, [reconnectToken, reconnectLinkReady, openReconnectLink])

  const onReconnect = async (item: PlaidItem) => {
    setReconnectError(null)
    setReconnectItemID(item.plaid_item_id)
    try {
      const t = await createLinkToken({ plaid_item_id: item.plaid_item_id })
      // OAuth banks resume on /plaid/oauth-return after a full-page
      // redirect (#502) — stash what that page needs to finish re-auth.
      savePendingLink({
        mode: 'update',
        linkToken: t.link_token,
        expiration: t.expiration,
        itemId: item.plaid_item_id,
      })
      setReconnectToken(t.link_token)
    } catch (e) {
      setReconnectError({ itemID: item.plaid_item_id, message: errMsg(e) })
      setReconnectItemID(null)
    }
  }

  return (
    <section id={LINKED_INSTITUTIONS_ID} className="scroll-mt-16 rounded-lg border border-gray-200 bg-surface md:scroll-mt-4">
      <div className="flex items-center justify-between border-b border-gray-200 px-5 py-3">
        <div className="flex items-center gap-2">
          <Plug size={16} className="text-gray-500" />
          <h2 className="text-base font-medium text-gray-900">Linked Institutions</h2>
        </div>
        <Link
          to="/accounts/add"
          className="rounded-md border border-gray-300 px-3 py-1.5 text-sm font-medium text-gray-700 hover:bg-gray-50"
        >
          Connect new
        </Link>
      </div>

      {error && (
        <div className="mx-5 mt-3 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          {error}
        </div>
      )}

      <div className="divide-y divide-gray-100">
        {loading && items.length === 0 && (
          <div className="px-5 py-6 text-center text-sm text-gray-400">Loading…</div>
        )}
        {!loading && items.length === 0 && (
          <div className="px-5 py-6 text-center text-sm text-gray-400">
            No linked institutions yet. Use Connect Bank to add one.
          </div>
        )}
        {items.map((it) => {
          const errCount = it.unresolved_sync_errors ?? 0
          const needsReconnect = it.last_sync_status === 'reauth_required'
          const reauthorizationData = it.reauthorize_for?.map((product) =>
            product === 'transactions' ? 'account transactions' : 'investment activity').join(' and ')
          const label = it.institution_name ?? it.plaid_item_id
          const isOriginal = items.some((other) => other.replaces_item_id === it.plaid_item_id)
          const duplicate = items.some((other) => other.id !== it.id && (other.institution_name ?? other.plaid_item_id) === label)
          const connectionDate = duplicate ? new Date(it.created_at).toLocaleString() : null
          const connectionLabel = connectionDate ? `${label}, connected ${connectionDate}` : label
          const disconnectLabel = it.replaces_item_id ? 'Undo replacement' : 'Disconnect'
          const disconnectBlocked = isOriginal || (it.replacement_pending && !it.replaces_item_id)
          return (
            <div key={it.id} className={needsReconnect ? 'bg-amber-50/50' : undefined}>
              {/* Wraps on narrow screens so the actions drop below the name
                  and status instead of squeezing them to one word a line. */}
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3">
                <div className="flex min-w-[12rem] flex-1 items-center gap-4">
                  <div className="rounded-md bg-gray-50 p-2 text-gray-500">
                    <Landmark size={18} />
                  </div>
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-2">
                      <div className="truncate font-medium text-gray-900">{label}</div>
                      {errCount > 0 && (
                        <button
                          type="button"
                          onClick={() => setErrorModalItem(it)}
                          className="inline-flex items-center gap-1 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800 hover:bg-amber-200"
                          aria-label={`Review ${errCount} sync errors for ${label}`}
                        >
                          <AlertTriangle size={12} />
                          {errCount}
                        </button>
                      )}
                    </div>
                    <div className="mt-0.5 text-xs text-gray-500">
                      {isOriginal && 'Original connection · '}
                      {it.replacement_pending && 'Replacement · import pending · '}
                      {connectionDate && `Connected ${connectionDate} · `}
                      {statusSummary(it)}
                      {/* A reauth row's error is the raw Plaid code
                          (ITEM_LOGIN_REQUIRED: …) — the summary already says
                          what to do, so only other statuses show it (#641). */}
                      {it.last_sync_error && !needsReconnect && !it.replaces_item_id ? ` · ${it.last_sync_error}` : ''}
                    </div>
                    {reauthorizationData && (
                      <p className="mt-0.5 text-xs text-gray-500">Reauthorize to share {reauthorizationData}.</p>
                    )}
                    {isOriginal && (
                      <p className="mt-0.5 text-xs text-gray-500">Undo or finish the pending replacement before disconnecting this connection.</p>
                    )}
                    {it.replacement_pending && (
                      <p className="mt-0.5 text-xs text-gray-500">
                        {it.replaces_item_id ? 'Reauthorize the original connection before undoing the replacement.' : 'Offbook could not identify an original connection for all of these accounts.'}
                      </p>
                    )}
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {it.needs_relink_review && (
                    <button
                      type="button"
                      onClick={() => setRelinkItem(it)}
                      className="min-h-[44px] rounded-md bg-amber-100 px-2.5 py-1 text-xs font-medium text-amber-800 md:min-h-0"
                      aria-label={`Review connection for ${connectionLabel}`}
                    >
                      Review connection
                    </button>
                  )}
                  {!needsReconnect && (
                    <button
                      type="button"
                      onClick={() => onSync(it)}
                      disabled={syncing === it.plaid_item_id || disconnecting === it.plaid_item_id}
                      className="inline-flex min-h-[44px] items-center gap-1 rounded-md border border-gray-300 px-2.5 py-1 text-xs font-medium text-gray-700 hover:bg-gray-50 disabled:opacity-50 md:min-h-0"
                      aria-label={`Sync ${connectionLabel}`}
                    >
                      <RefreshCw size={14} className={syncing === it.plaid_item_id ? 'animate-spin' : ''} />
                      {syncing === it.plaid_item_id ? 'Syncing…' : 'Sync'}
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => void onReconnect(it)}
                    disabled={reconnectItemID !== null || syncing === it.plaid_item_id || disconnecting === it.plaid_item_id}
                    className={`inline-flex min-h-[44px] items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium disabled:opacity-50 md:min-h-0 ${
                      needsReconnect
                        ? 'bg-amber-600 text-white hover:bg-amber-700'
                        : 'border border-gray-300 text-gray-700 hover:bg-gray-50'
                    }`}
                    aria-label={`Reauthorize ${connectionLabel}`}
                  >
                    {needsReconnect && <AlertTriangle size={14} aria-hidden="true" />}
                    {reconnectItemID === it.plaid_item_id ? 'Reauthorizing…' : 'Reauthorize'}
                  </button>
                  <button
                    type="button"
                    onClick={() => onDisconnect(it)}
                    disabled={disconnectBlocked || disconnecting === it.plaid_item_id || syncing === it.plaid_item_id}
                    className={`inline-flex min-h-[44px] items-center gap-1 rounded-md border px-2.5 py-1 text-xs font-medium disabled:opacity-50 md:min-h-0 ${
                      it.replaces_item_id ? 'border-blue-200 bg-blue-50 text-blue-800 hover:bg-blue-100' : 'border-gray-300 text-gray-700 hover:bg-gray-50'
                    }`}
                    aria-label={`${disconnectLabel} ${connectionLabel}`}
                  >
                    {!it.replaces_item_id && <Trash2 size={14} />}
                    {disconnecting === it.plaid_item_id ? 'Working…' : disconnectLabel}
                  </button>
                </div>
              </div>
              {reconnectError?.itemID === it.plaid_item_id && (
                <div role="alert" className="mx-5 mb-3 rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800">
                  {reconnectError.afterLink ? 'Reauthorization didn’t finish: ' : 'Couldn’t start reauthorization: '}
                  {reconnectError.message}
                </div>
              )}
            </div>
          )
        })}
      </div>
      {relinkItem && (
        <PlaidRelinkModal
          item={relinkItem}
          onClose={() => {
            setRelinkItem(null)
            void refresh()
          }}
        />
      )}
      {errorModalItem && (
        <SyncErrorsModal
          item={errorModalItem}
          onClose={() => {
            setErrorModalItem(null)
            // Refresh the badge count after potential resolutions.
            void refresh()
          }}
        />
      )}
    </section>
  )
}

function SyncErrorsModal({ item, onClose }: { item: PlaidItem; onClose: () => void }) {
  const [errors, setErrors] = useState<PlaidSyncError[]>([])
  const [loading, setLoading] = useState(true)
  const [busyID, setBusyID] = useState<number | null>(null)
  const [err, setErr] = useState<string | null>(null)

  const load = useCallback(() => {
    return listSyncErrors(item.plaid_item_id, 'unresolved')
      .then((r) => {
        setErrors(r.errors)
        setErr(null)
      })
      .catch((e: unknown) => setErr(errMsg(e)))
      .finally(() => setLoading(false))
  }, [item.plaid_item_id])

  useEffect(() => {
    // setState only fires inside then/catch/finally — effect body is sync-pure.
    void load()
  }, [load])

  const reload = useCallback(async () => {
    setLoading(true)
    await load()
  }, [load])

  const onRetry = async (row: PlaidSyncError) => {
    setBusyID(row.id)
    try {
      await retrySyncError(row.id)
      await reload()
    } catch (e) {
      setErr(errMsg(e))
    } finally {
      setBusyID(null)
    }
  }

  const onDismiss = async (row: PlaidSyncError) => {
    setBusyID(row.id)
    try {
      await dismissSyncError(row.id)
      await reload()
    } catch (e) {
      setErr(errMsg(e))
    } finally {
      setBusyID(null)
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4"
      role="dialog"
      aria-modal="true"
      aria-label="Sync errors"
      onClick={onClose}
    >
      <div
        className="max-h-[90vh] w-full max-w-3xl overflow-hidden rounded-lg bg-surface shadow-xl"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between border-b border-gray-200 px-5 py-3">
          <div className="flex items-center gap-2">
            <AlertTriangle size={16} className="text-amber-600" />
            <h3 className="text-base font-medium text-gray-900">
              Sync errors — {item.institution_name ?? item.plaid_item_id}
            </h3>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close"
            className="rounded p-1 text-gray-400 hover:bg-gray-100 hover:text-gray-600"
          >
            <X size={16} />
          </button>
        </div>
        {err && (
          <div className="mx-5 mt-3 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
            {err}
          </div>
        )}
        <div className="max-h-[70vh] overflow-y-auto">
          {loading && (
            <div className="px-5 py-6 text-center text-sm text-gray-400">Loading…</div>
          )}
          {!loading && errors.length === 0 && (
            <div className="px-5 py-6 text-center text-sm text-gray-400">
              All errors resolved.
            </div>
          )}
          {errors.map((row) => (
            <div key={row.id} className="border-b border-gray-100 px-5 py-4 last:border-b-0">
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="rounded bg-gray-100 px-1.5 py-0.5 font-mono text-xs text-gray-700">
                      {row.error_code}
                    </span>
                    <span className="text-xs text-gray-500">
                      <TimeAgo when={row.occurred_at} />
                    </span>
                  </div>
                  <p className="mt-1 text-sm text-gray-900">{row.error_message}</p>
                  {row.plaid_transaction_id && (
                    <p className="mt-0.5 font-mono text-xs text-gray-500">
                      txn_id: {row.plaid_transaction_id}
                    </p>
                  )}
                </div>
                <div className="flex shrink-0 gap-2">
                  <button
                    type="button"
                    onClick={() => onRetry(row)}
                    disabled={busyID === row.id}
                    className="rounded-md border border-gray-300 bg-surface px-2.5 py-1 text-xs font-medium text-gray-700 hover:bg-gray-50 disabled:opacity-50"
                  >
                    {busyID === row.id ? '…' : 'Retry'}
                  </button>
                  <button
                    type="button"
                    onClick={() => onDismiss(row)}
                    disabled={busyID === row.id}
                    className="rounded-md border border-gray-300 bg-surface px-2.5 py-1 text-xs font-medium text-gray-700 hover:bg-gray-50 disabled:opacity-50"
                  >
                    Dismiss
                  </button>
                </div>
              </div>
              <pre className="mt-2 max-h-48 overflow-auto rounded bg-gray-50 p-2 font-mono text-xs text-gray-800">
                {JSON.stringify(row.raw_payload, null, 2)}
              </pre>
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}

function statusSummary(it: PlaidItem): ReactNode {
  const status = it.last_sync_status
  const pending = it.transactions_pending ? ' · Waiting for the bank\'s first transactions' : ''
  switch (status) {
    case 'ok':
      return it.last_synced_at
        ? <>Synced <TimeAgo when={it.last_synced_at} />{pending}</>
        : `Synced${pending}`
    case 'ok_with_errors':
      if (it.holdings_notice) return <span className="text-amber-800">{it.holdings_notice}</span>
      return it.last_synced_at
        ? <>Synced <TimeAgo when={it.last_synced_at} /> (with errors){pending}</>
        : `Synced (with errors)${pending}`
    case 'syncing':
      return 'Syncing…'
    case 'error':
      return 'Last sync failed'
    case 'reauth_required':
      return it.last_synced_at ? (
        <>Your bank needs you to sign in again · last synced <TimeAgo when={it.last_synced_at} /></>
      ) : 'Your bank needs you to sign in again'
    case 'never':
      return 'Not yet synced'
    default:
      return status
  }
}

function errMsg(err: unknown): string {
  if (err && typeof err === 'object' && 'response' in err) {
    const r = (err as { response?: { data?: { error?: string; code?: string } } }).response
    if (r?.data?.code === 'PLAID_NOT_CONFIGURED') {
      return 'Plaid is not configured on this instance. Ask the admin to set PLAID_CLIENT_ID and PLAID_SECRET.'
    }
    if (r?.data?.error) return r.data.error
  }
  if (err instanceof Error) return err.message
  return 'request failed'
}
