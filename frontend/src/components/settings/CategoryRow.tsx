import { type FormEvent, useState } from 'react'
import { ChevronDown, ChevronRight, Pencil, Trash2 } from 'lucide-react'
import { categoryErr } from '../../lib/categoryErr'
import type { Category } from '../../types/category'
import { DeleteCategoryPanel } from './DeleteCategoryPanel'

const roleSlugs = new Set([
  'income', 'transfer', 'reconciliation', 'investments', 'investment-buys', 'investment-sells',
  'interest', 'dividends', 'rewards',
])

export function CategoryRow({ category, parentID, parentName, canManage, groups, paths, onUpdate, replacements, onDelete, depth = 0, childCount, expanded, controlsID, onToggle }: {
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
