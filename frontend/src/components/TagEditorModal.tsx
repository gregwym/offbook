import { useState } from 'react'
import { X } from 'lucide-react'
import { updateTransaction } from '../api/transactions'
import type { TagCount, Transaction } from '../types/transaction'
import { MAX_TAG_LENGTH, mergeTags } from '../lib/tags'
import { ModalShell } from './ModalShell'

type Props = {
  tx: Transaction
  // The user's existing tags, offered as one-tap suggestions.
  suggestions: TagCount[]
  onClose: () => void
  onSaved: () => void
}

// TagEditorModal edits one transaction's tags (#544). Tags are labels only —
// they never change spending, budgets or balances.
export function TagEditorModal({ tx, suggestions, onClose, onSaved }: Props) {
  const [tags, setTags] = useState<string[]>(tx.tags ?? [])
  const [draft, setDraft] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const label = tx.description ?? tx.merchant_name ?? 'transaction'

  const has = (t: string) => tags.some((x) => x.toLowerCase() === t.toLowerCase())

  // add applies one or more comma-separated tags; returns the new list, or
  // null after setting an error.
  const add = (raw: string): string[] | null => {
    const { next, error: err } = mergeTags(tags, raw, suggestions)
    setError(err)
    if (next) setTags(next)
    return next
  }

  const save = async () => {
    // A typed-but-not-added tag counts, so "type, then Save" just works.
    const next = draft.trim() === '' ? tags : add(draft)
    if (!next) return
    setDraft('')
    setSaving(true)
    try {
      await updateTransaction(tx.id, { tags: next })
      onSaved()
      onClose()
    } catch (err) {
      const r = (err as { response?: { data?: { error?: string } } }).response
      setError(r?.data?.error ?? 'Could not save tags. Try again.')
    } finally {
      setSaving(false)
    }
  }

  const unused = suggestions.filter((s) => !has(s.name)).slice(0, 12)

  return (
    <ModalShell title="Tags" aria-label={`Tags for ${label}`} sub={label} onClose={onClose} closeDisabled={saving}>
      <div className="sheet-body space-y-4">
        <p className="text-sm text-sub">
          Tags group transactions across categories, like <em>vacation</em> or <em>reimbursable</em>.
        </p>
        <ul aria-label="Current tags" className="flex flex-wrap gap-2">
          {tags.length === 0 && <li className="text-sm text-sub">No tags yet.</li>}
          {tags.map((t) => (
            <li key={t} className="badge badge-accent pr-1 text-[0.8125rem]">
              {t}
              <button
                type="button"
                aria-label={`Remove tag ${t}`}
                onClick={() => setTags((ts) => ts.filter((x) => x !== t))}
                className="inline-flex min-h-7 min-w-7 items-center justify-center rounded-full hover:bg-tint"
              >
                <X size={14} />
              </button>
            </li>
          ))}
        </ul>
        <form
          className="flex gap-2"
          onSubmit={(e) => { e.preventDefault(); if (add(draft)) setDraft('') }}
        >
          <input
            aria-label="New tag"
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder="Add a tag"
            maxLength={MAX_TAG_LENGTH * 4}
            className="input min-w-0 flex-1"
          />
          <button type="submit" className="btn">Add</button>
        </form>
        {unused.length > 0 && (
          <div>
            <div className="mb-1 text-xs font-medium text-sub">Your tags</div>
            <div className="flex flex-wrap gap-2">
              {unused.map((s) => (
                <button
                  key={s.name}
                  type="button"
                  onClick={() => add(s.name)}
                  aria-label={`Add tag ${s.name}`}
                  className="btn btn-sm"
                >
                  + {s.name}
                </button>
              ))}
            </div>
          </div>
        )}
        {error && <div role="alert" className="note note-error">{error}</div>}
      </div>
      <div className="sheet-foot">
        <button type="button" onClick={onClose} className="btn">Cancel</button>
        <button
          type="button"
          disabled={saving}
          onClick={() => void save()}
          className="btn btn-primary"
        >
          {saving ? 'Saving…' : 'Save tags'}
        </button>
      </div>
    </ModalShell>
  )
}
