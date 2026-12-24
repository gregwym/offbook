import { type FormEvent, useEffect, useState } from 'react'
import { errMsg } from '../../lib/errors'
import { getCategoryUsage } from '../../api/categories'
import { categoryErr } from '../../lib/categoryErr'
import type { Category, CategoryUsage } from '../../types/category'
import { inputClass } from '../fieldStyles'
import { ModalShell } from '../ModalShell'
import { usageSentence } from './categoryText'

// DeleteCategoryDialog confirms deleting a category (#575). It shows what
// uses the category and requires somewhere to move it: another category
// (which merges the two) or Uncategorized.
export function DeleteCategoryDialog({ category, paths, replacements, onClose, onDelete }: {
  category: Category
  paths: Map<number, string>
  replacements: Category[]
  onClose: () => void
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
    <ModalShell look="dialog" title={`Delete “${category.name}”`} onClose={onClose} closeDisabled={saving}>
      <form className="contents" onSubmit={(e) => void submit(e)}>
        <div className="sheet-body space-y-3">
          {!usage && !loadError && <p className="text-soft">Checking what uses it…</p>}
          {loadError && (
            <p className="text-loss">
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
            <p className="text-body">
              {used ? <>Used by {used}.</> : <>Nothing uses it yet.</>}
            </p>
          )}
          {usage && (
            <label className="block">
              <span className="mb-1 block field-label">Move everything to</span>
              <select
                value={target}
                autoFocus
                onChange={(e) => { setTarget(e.target.value); if (error) setError(null) }}
                aria-invalid={error ? true : undefined}
                className={inputClass}
              >
                <option value="">Choose a category…</option>
                <option value="none">Uncategorized</option>
                {replacements.map((c) => <option key={c.id} value={c.id}>{paths.get(c.id) ?? c.name}</option>)}
              </select>
            </label>
          )}
          {usage && used && into && (
            <p className="text-sub">
              Everything moves to “{into.name}”, which merges the two.
              {usage.budgets > 0 && ` If “${into.name}” already has a budget for the same period, the two amounts are added together.`}
            </p>
          )}
          {usage && used && target === 'none' && (
            <p className="text-sub">
              Transactions and split lines become uncategorized.
              {usage.rules > 0 && ' Rules stop setting a category; a rule with nothing else to do is turned off.'}
              {usage.budgets > 0 && ` Budgets for “${category.name}” are removed.`}
            </p>
          )}
          {usage && usage.subcategories > 0 && target && (
            <p className="text-sub">
              {into && (into.parent_id == null || into.parent_id === category.id)
                ? `Its subcategories move under “${into.name}”.`
                : 'Its subcategories become top-level categories.'}
            </p>
          )}
          {error && <p role="alert" className="note note-error">{error}</p>}
        </div>
        <div className="sheet-foot">
          <button type="button" onClick={onClose} disabled={saving} className="btn">Cancel</button>
          <button type="submit" disabled={saving || !usage} className="btn btn-danger">
            {saving ? 'Working…' : into ? `Merge into “${into.name}”` : `Delete “${category.name}”`}
          </button>
        </div>
      </form>
    </ModalShell>
  )
}
