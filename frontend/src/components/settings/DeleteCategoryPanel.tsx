import { type FormEvent, useEffect, useState } from 'react'
import { errMsg } from '../../lib/errors'
import { getCategoryUsage } from '../../api/categories'
import { categoryErr } from '../../lib/categoryErr'
import type { Category, CategoryUsage } from '../../types/category'
import { usageSentence } from './categoryText'

// DeleteCategoryPanel confirms deleting a category (#575). It shows what
// uses the category and requires somewhere to move it: another category
// (which merges the two) or Uncategorized.
export function DeleteCategoryPanel({ category, paths, replacements, onCancel, onDelete }: {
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
