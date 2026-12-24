import { useState } from 'react'
import { transactions } from '../../lib/organize'
import type { CategorySuggestion } from '../../types/organize'

const verbs = { rename: 'Rename', move: 'Move', merge: 'Merge' }
const joins = { rename: 'to', move: 'to', merge: 'into' }

// CategorySuggestions lists changes to the category list itself. Each is
// applied or dismissed on its own.
export function CategorySuggestions({ suggestions, onApply, onDismiss }: {
  suggestions: CategorySuggestion[]
  // Both return what went wrong, or ''.
  onApply: (s: CategorySuggestion) => Promise<string>
  onDismiss: (s: CategorySuggestion) => Promise<string>
}) {
  const [busy, setBusy] = useState(false)
  const [errors, setErrors] = useState<Record<number, string>>({})

  async function answer(s: CategorySuggestion, save: typeof onApply) {
    setBusy(true)
    setErrors(e => ({ ...e, [s.category_id]: '' }))
    const error = await save(s)
    setErrors(e => ({ ...e, [s.category_id]: error }))
    setBusy(false)
  }

  return <section aria-label="Suggested category changes" className="card card-pad space-y-2">
    <div className="flex flex-wrap items-baseline justify-between gap-2">
      <h3 className="text-base font-semibold text-ink">Category structure</h3>
      <span className="text-xs text-sub">{suggestions.length} {suggestions.length === 1 ? 'suggestion' : 'suggestions'} · apply or dismiss each</span>
    </div>
    <div className="divide-y divide-line">
      {suggestions.map(s => <article key={s.category_id} className="flex flex-wrap items-center gap-2 py-2">
        <div className="min-w-0 flex-1">
          <p className="font-medium text-ink">
            {verbs[s.action]} {s.before} {joins[s.action]} {s.after} · {transactions(s.usage.transactions)}
            {!!s.examples?.length && <span className="font-normal text-sub"> · {s.examples.join(', ')}</span>}
          </p>
          {s.reason && <p className="text-xs text-sub">{s.reason}</p>}
          {errors[s.category_id] && <p role="alert" className="text-xs text-loss">{errors[s.category_id]}</p>}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <button type="button" disabled={busy} onClick={() => void answer(s, onDismiss)}
            className="btn btn-sm">Dismiss</button>
          <button type="button" disabled={busy} onClick={() => void answer(s, onApply)}
            className="btn btn-sm btn-primary">Apply</button>
        </div>
      </article>)}
    </div>
  </section>
}
