import type { Answer } from '../lib/readCache'
import { updatedAt } from '../lib/updatedAt'

// StaleNote stands over a page whose figures are an earlier answer because a
// newer one could not be read: it says from when they are.
export function StaleNote({ answers, retry }: { answers: Pick<Answer<unknown>, 'data' | 'at' | 'error'>[]; retry: () => void }) {
  const stale = answers.filter((answer) => answer.error != null && answer.data !== undefined)
  if (stale.length === 0) return null
  const at = new Date(Math.min(...stale.map((answer) => answer.at ?? Infinity)))
  return (
    <div role="alert" className="note note-warn mb-4 flex flex-wrap items-center justify-between gap-3">
      <span>Couldn’t update this page. It shows what was here <time dateTime={at.toISOString()}>{updatedAt(at)}</time>.</span>
      <button type="button" onClick={retry} className="btn btn-sm">Retry</button>
    </div>
  )
}
