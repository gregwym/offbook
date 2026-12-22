import { emptyDraft, hasDecisions, type CategoryDraft, type OrganizeDraft } from './organize'

// The owner's unfinished Organize choices, kept in this browser until they are
// applied or discarded. Only ids, picks and category names are stored, never
// merchants or amounts.
const storageKey = (userId: number) => 'offbook.organize.' + userId
// Used when the browser blocks storage; it lasts until the page reloads.
const memory = new Map<number, string>()

export function saveOrganizeDraft(userId: number, draft: OrganizeDraft) {
  if (!hasDecisions(draft)) return clearOrganizeDraft(userId)
  const value = JSON.stringify(draft)
  try {
    window.localStorage.setItem(storageKey(userId), value)
    memory.delete(userId)
  } catch {
    memory.set(userId, value)
  }
}

export function loadOrganizeDraft(userId: number): OrganizeDraft {
  let value = memory.get(userId) ?? null
  try {
    value ??= window.localStorage.getItem(storageKey(userId))
  } catch {
    // Nothing stored that can be read.
  }
  try {
    const saved = JSON.parse(value ?? '{}') as (Partial<OrganizeDraft> & Partial<MerchantDraft>) | null
    if (saved?.state && Array.isArray(saved.rows)) return fromMerchantDraft({ state: saved.state, rows: saved.rows })
    return { ...emptyDraft(), ...saved }
  } catch {
    return emptyDraft()
  }
}

export function clearOrganizeDraft(userId: number) {
  memory.delete(userId)
  try {
    window.localStorage.removeItem(storageKey(userId))
  } catch {
    // Nothing was stored.
  }
}

// Until 0.58 choices were stored per merchant row, with the transactions each
// row stood for.
type MerchantDraft = {
  state: {
    picks?: Record<string, boolean>
    choices?: Record<string, string>
    drafts?: Record<string, CategoryDraft>
    own?: { key: string, draft: CategoryDraft }[]
    excluded?: Record<number, boolean>
  }
  rows: { key: string, ids: number[], picked: boolean }[]
}

function fromMerchantDraft({ state, rows }: MerchantDraft): OrganizeDraft {
  const out = emptyDraft()
  Object.assign(out.created, state.drafts, Object.fromEntries((state.own ?? []).map(p => [p.key, p.draft])))
  for (const row of rows) {
    const choice = state.choices?.[row.key]
    if (!choice && state.picks?.[row.key] === undefined && !row.ids.some(id => state.excluded?.[id])) continue
    for (const id of row.ids) {
      if (choice) out.choices[id] = choice
      out.picks[id] = row.picked && !state.excluded?.[id]
    }
  }
  return out
}
