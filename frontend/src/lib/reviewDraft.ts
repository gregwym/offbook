import { hasDecisions, type ReviewDraft } from './organization'

// The owner's unfinished Organize choices, kept in this browser until they are
// applied or discarded. Only ids, picks and category names are stored, never
// merchants or amounts.
const storageKey = (userId: number) => 'offbook.organize.' + userId
// Used when the browser blocks storage; it lasts until the page reloads.
const memory = new Map<number, string>()

export function saveReviewDraft(userId: number, draft: ReviewDraft) {
  if (!hasDecisions(draft.state)) return clearReviewDraft(userId)
  const value = JSON.stringify(draft)
  try {
    window.localStorage.setItem(storageKey(userId), value)
    memory.delete(userId)
  } catch {
    memory.set(userId, value)
  }
}

export function loadReviewDraft(userId: number): ReviewDraft | undefined {
  let value = memory.get(userId) ?? null
  try {
    value ??= window.localStorage.getItem(storageKey(userId))
  } catch {
    // Nothing stored that can be read.
  }
  if (!value) return undefined
  try {
    const draft = JSON.parse(value) as { state?: Partial<ReviewDraft['state']>, rows?: ReviewDraft['rows'] } | null
    return draft?.state && Array.isArray(draft.rows)
      ? { rows: draft.rows, state: { picks: {}, choices: {}, drafts: {}, own: [], excluded: {}, ...draft.state } } : undefined
  } catch {
    return undefined
  }
}

export function clearReviewDraft(userId: number) {
  memory.delete(userId)
  try {
    window.localStorage.removeItem(storageKey(userId))
  } catch {
    // Nothing was stored.
  }
}
