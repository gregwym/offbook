import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { categoryErr } from '../lib/categoryErr'
import { useCategoriesStore } from '../store/categoriesStore'
import type { Category } from '../types/category'
import { ModalShell } from './ModalShell'

const CATEGORIES_PATH = '/settings/categories'

// Staging keeps the category in the caller until it applies its changes
// (#954): `submit` returns an error to show, or null once it took the name.
type StageCategory = {
  parents: { id: number, name: string }[]
  submit: (name: string, parentID?: number) => string | null
}

type Props = {
  onCancel: () => void
  // The picker that opened the dialog; focus goes back to it on close.
  // Defaults to whatever had focus when the dialog mounted.
  returnFocusTo?: HTMLElement | null
  initialName?: string
} & ({ onCreated: (c: Category) => void, stage?: never } | { stage: StageCategory, onCreated?: never })

// NewCategoryDialog creates a category in the shared catalog from wherever an
// administrator is picking one (#581) — a transaction row, the bulk bar, a
// rule or a budget. The store adds it to every picker at once and the caller
// selects it in the control that opened the dialog. Focus returns to that
// control when the dialog closes. With `stage`, nothing is saved here; the
// caller creates it later. The server still rejects non-administrator writes.
export function NewCategoryDialog({ onCreated, onCancel, returnFocusTo, initialName = '', stage }: Props) {
  const { categories, create } = useCategoriesStore()
  const { pathname } = useLocation()
  const [name, setName] = useState(initialName)
  const [parentID, setParentID] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const opener = useRef<HTMLElement | null>(
    returnFocusTo ?? (typeof document !== 'undefined' ? (document.activeElement as HTMLElement | null) : null),
  )
  const nameInput = useRef<HTMLInputElement>(null)
  // Only top-level categories can be a group; the taxonomy is two levels.
  const groups = stage?.parents ?? categories.filter((c) => c.parent_id == null)

  useEffect(() => {
    const el = opener.current
    nameInput.current?.focus()
    return () => {
      if (el && el.isConnected) el.focus()
    }
  }, [])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const trimmed = name.trim()
    if (!trimmed) {
      setError('Enter a name for the category.')
      return
    }
    if (stage) {
      setError(stage.submit(trimmed, parentID ? Number(parentID) : undefined))
      return
    }
    setSaving(true)
    setError(null)
    try {
      const c = await create({ name: trimmed, parent_id: parentID ? Number(parentID) : null })
      onCreated?.(c)
    } catch (err) {
      setError(categoryErr(err, trimmed))
      setSaving(false)
    }
  }

  return (
    <ModalShell
      title="New category"
      sub={stage ? 'It is created when you apply these changes.' : 'It joins the shared catalog everywhere anyone picks a category.'}
      onClose={onCancel}
      closeDisabled={saving}
    >
      <form className="contents" onSubmit={(e) => void submit(e)}>
        <div className="sheet-body space-y-5">
          <div>
            <label htmlFor="new-category-name" className="text-sm font-medium text-body">Name</label>
            <input
              ref={nameInput}
              id="new-category-name"
              autoFocus
              value={name}
              maxLength={60}
              onChange={(e) => { setName(e.target.value); if (error) setError(null) }}
              placeholder="e.g. Pets"
              aria-invalid={error ? true : undefined}
              aria-describedby={error ? 'new-category-error' : undefined}
              className="input mt-1 block w-full"
            />
          </div>
          <div>
            <label htmlFor="new-category-parent" className="text-sm font-medium text-body">Group under (optional)</label>
            <select
              id="new-category-parent"
              value={parentID}
              onChange={(e) => setParentID(e.target.value)}
              className="input mt-1 block w-full"
            >
              <option value="">None</option>
              {groups.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
          </div>
          {error && <p id="new-category-error" role="alert" className="text-sm text-loss">{error}</p>}
          {pathname !== CATEGORIES_PATH && (
            <p className="text-xs text-sub">
              Rename, merge or delete your categories in{' '}
              <Link to={CATEGORIES_PATH} className="link">Manage categories</Link>.
            </p>
          )}
        </div>
        <div className="sheet-foot">
          <button type="button" onClick={onCancel} className="btn">Cancel</button>
          <button
            type="submit"
            disabled={saving}
            className="btn btn-primary"
          >
            {stage ? 'Add' : saving ? 'Creating…' : 'Create'}
          </button>
        </div>
      </form>
    </ModalShell>
  )
}
