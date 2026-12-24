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

  return <section aria-label="Suggested category changes" className="space-y-2 rounded-xl border border-gray-200 bg-surface p-4">
    <div className="flex flex-wrap items-baseline justify-between gap-2">
      <h3 className="text-base font-semibold text-gray-900">Category structure</h3>
      <span className="text-xs text-gray-500">{suggestions.length} {suggestions.length === 1 ? 'suggestion' : 'suggestions'} · apply or dismiss each</span>
    </div>
    <div className="divide-y divide-gray-200">
      {suggestions.map(s => <article key={s.category_id} className="flex flex-wrap items-center gap-2 py-2">
        <div className="min-w-0 flex-1">
          <p className="font-medium text-gray-900" title={s.reason}>
            {verbs[s.action]} {s.before} {joins[s.action]} {s.after} · {transactions(s.usage.transactions)}
            {!!s.examples?.length && <span className="font-normal text-gray-500"> · {s.examples.join(', ')}</span>}
          </p>
          {errors[s.category_id] && <p role="alert" className="text-xs text-red-800">{errors[s.category_id]}</p>}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <button type="button" disabled={busy} onClick={() => void answer(s, onDismiss)}
            className="min-h-9 rounded-lg border border-gray-300 px-3 text-xs font-medium text-gray-700 disabled:text-gray-400">Dismiss</button>
          <button type="button" disabled={busy} onClick={() => void answer(s, onApply)}
            className="min-h-9 rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white disabled:bg-gray-200 disabled:text-gray-600">Apply</button>
        </div>
      </article>)}
    </div>
  </section>
}
