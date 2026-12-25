import { X } from 'lucide-react'
import { MAX_TAG_LENGTH } from '../../lib/tags'
import type { TagCount } from '../../types/transaction'

// TagsField edits a list of tags (#544). Tags are labels only: they never
// change spending, budgets or balances.
export function TagsField({ tags, draft, suggestions, onRemove, onDraft, onAdd }: {
  tags: string[]
  // Typed but not added yet.
  draft: string
  // The user's other tags, offered as one-tap suggestions.
  suggestions: TagCount[]
  onRemove: (tag: string) => void
  onDraft: (text: string) => void
  onAdd: (text: string) => void
}) {
  const has = (name: string) => tags.some((t) => t.toLowerCase() === name.toLowerCase())
  const unused = suggestions.filter((s) => !has(s.name)).slice(0, 12)
  return (
    <div>
      <div className="field-label">Tags</div>
      {tags.length > 0 && (
        <ul aria-label="Current tags" className="mt-1.5 flex flex-wrap gap-1.5">
          {tags.map((t) => (
            <li key={t} className="badge badge-accent max-w-full py-0 pr-0 text-[0.8125rem]">
              <span className="truncate">{t}</span>
              <button type="button" aria-label={`Remove tag ${t}`} onClick={() => onRemove(t)} className="inline-flex size-8 shrink-0 items-center justify-center rounded-sm hover:text-ink">
                <X size={14} />
              </button>
            </li>
          ))}
        </ul>
      )}
      <div className="mt-1.5 flex gap-2">
        <input
          aria-label="New tag"
          value={draft}
          onChange={(e) => onDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== 'Enter' || draft.trim() === '') return
            e.preventDefault()
            onAdd(draft)
          }}
          placeholder="Such as vacation or reimbursable"
          maxLength={MAX_TAG_LENGTH * 4}
          className="input min-w-0 flex-1"
        />
        <button type="button" onClick={() => onAdd(draft)} disabled={draft.trim() === ''} className="btn">Add</button>
      </div>
      {unused.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-1.5">
          {unused.map((s) => (
            <button key={s.name} type="button" onClick={() => onAdd(s.name)} aria-label={`Add tag ${s.name}`} className="btn btn-sm max-w-full">
              <span className="truncate">+ {s.name}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
