import { type FormEvent, useState } from 'react'
import { Merge } from 'lucide-react'
import { categoryErr } from '../../lib/categoryErr'
import type { Category } from '../../types/category'
import { ActionRow } from '../ActionRow'
import { CategoryIcon } from '../CategoryIcon'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'
import { ModalShell } from '../ModalShell'
import { DeleteCategoryDialog } from './DeleteCategoryDialog'

// Reports read these, so they keep their place in the list.
const roleSlugs = new Set([
  'income', 'transfer', 'reconciliation', 'investments', 'investment-buys', 'investment-sells',
  'interest', 'dividends', 'rewards',
])

// CategoryDrawer renames or moves a category, and leads to deleting it.
export function CategoryDrawer({ category, groups, paths, replacements, onUpdate, onDelete, onClose }: {
  category: Category
  groups: Category[]
  paths: Map<number, string>
  replacements: Category[]
  onUpdate: (patch: { name?: string; parent_id?: number | null }) => Promise<void>
  onDelete: (replaceWith: number | 'none') => Promise<void>
  onClose: () => void
}) {
  const [name, setName] = useState(category.name)
  const [parentID, setParentID] = useState(category.parent_id != null ? String(category.parent_id) : '')
  const [saving, setSaving] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const roleProtected = roleSlugs.has(category.slug)

  const save = async (e: FormEvent) => {
    e.preventDefault()
    const patch: { name?: string; parent_id?: number | null } = {}
    if (name.trim() !== category.name) {
      if (!name.trim()) {
        setError('Enter a name for the category.')
        return
      }
      patch.name = name.trim()
    }
    const parent = parentID ? Number(parentID) : null
    if (parent !== (category.parent_id ?? null)) patch.parent_id = parent
    if (Object.keys(patch).length === 0) {
      onClose()
      return
    }
    setSaving(true)
    setError(null)
    try {
      await onUpdate(patch)
      onClose()
    } catch (err) {
      setError(categoryErr(err, name.trim()))
      setSaving(false)
    }
  }

  return (
    <>
      <ModalShell
        title={<span className="flex items-center gap-3"><CategoryIcon category={category} size={42} /><span className="min-w-0">{category.name}</span></span>}
        aria-label={`Edit ${category.name}`}
        onClose={onClose}
        closeDisabled={saving}
      >
        <form className="contents" onSubmit={(e) => void save(e)}>
          <div className="sheet-body space-y-4">
            <Field label="Name">
              <input value={name} maxLength={60} onChange={(e) => { setName(e.target.value); setError(null) }} className={inputClass} />
            </Field>
            {roleProtected ? (
              <p className="note">Reports depend on this category. You can rename it, but not delete or move it.</p>
            ) : (
              <>
                <Field label="Group under">
                  <select value={parentID} onChange={(e) => { setParentID(e.target.value); setError(null) }} className={inputClass}>
                    <option value="">None</option>
                    {groups.filter((g) => g.id !== category.id).map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
                  </select>
                </Field>
                <ActionRow
                  icon={Merge}
                  title="Delete or merge"
                  sub="Move what uses it to another category"
                  label={`Delete or merge ${category.name}`}
                  onClick={() => setDeleting(true)}
                />
              </>
            )}
            {error && <p role="alert" className="note note-error">{error}</p>}
          </div>
          <div className="sheet-foot">
            <button type="button" onClick={onClose} disabled={saving} className="btn">Cancel</button>
            <button type="submit" disabled={saving} className="btn btn-primary">{saving ? 'Saving…' : 'Save'}</button>
          </div>
        </form>
      </ModalShell>
      {deleting && (
        <DeleteCategoryDialog
          category={category}
          paths={paths}
          replacements={replacements}
          onDelete={async (replaceWith) => { await onDelete(replaceWith); onClose() }}
          onClose={() => setDeleting(false)}
        />
      )}
    </>
  )
}
