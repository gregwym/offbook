import type { Transaction } from '../types/transaction'

type NameFields = Pick<Transaction, 'merchant_name' | 'csv_display_name' | 'description_clean' | 'description'>
type SearchFields = Pick<Transaction, 'merchant_name' | 'csv_display_name' | 'description'> & { description_clean?: string | null }

// The name a transaction row leads with (#579, #1117): a merchant the user
// fixed or a rule renamed comes first, then a CSV row's readable display
// name, then the old cleaned bank string, then the raw one. The raw bank string
// stays in the transaction's details.
export function txDisplayName(t: NameFields): string {
  return (
    t.merchant_name?.trim() ||
    t.csv_display_name?.trim() ||
    t.description_clean?.trim() ||
    t.description?.trim() ||
    ''
  )
}

// How much of a title fits before the single-line truncation can hide a hit.
// The same window keeps match reasons visible at phone and desktop widths.
const TITLE_MATCH_LIMIT = 26
const BEFORE = 16
const AFTER = 28

const folded = (value: string) => value.toLowerCase()

function titleShowsTerm(title: string, term: string) {
  const at = folded(title).indexOf(folded(term))
  return at >= 0 && at + term.length <= TITLE_MATCH_LIMIT
}

function excerpt(raw: string, term: string): string | null {
  const at = folded(raw).indexOf(folded(term))
  if (at < 0) return null
  let start = Math.max(0, at - BEFORE)
  if (start > 0) {
    // Start on a word once there is room to do so; otherwise keep the hit.
    const before = raw.slice(start, at)
    const boundary = before.search(/\s/)
    start = boundary >= 0 ? start + boundary + 1 : at
  }
  let end = Math.min(raw.length, at + term.length + AFTER)
  if (end < raw.length) {
    const after = raw.slice(at + term.length, end)
    const boundary = after.search(/\s\S*$/)
    if (boundary > 0) end = at + term.length + boundary
  }
  let text = raw.slice(start, end).replace(/\s+/g, ' ').trim()
  if (!text) return null
  if (start > 0) text = `…${text}`
  if (end < raw.length) text = `${text}…`
  return text
}

// What to quote under a search result when its title does not already show the
// hit. Only the fields the server searches count, and identical excerpts from
// two sides of one trade are printed once.
export function txMatchSnippets(t: SearchFields, search: string | undefined, shownTitle = txDisplayName(t)): string[] {
  const term = search?.trim() ?? ''
  if (!term || titleShowsTerm(shownTitle, term)) return []
  const snippets: string[] = []
  const seen = new Set<string>()
  for (const text of [t.description, t.merchant_name, t.csv_display_name]) {
    if (!text) continue
    const snippet = excerpt(text, term)
    if (snippet && !seen.has(snippet)) {
      seen.add(snippet)
      snippets.push(snippet)
    }
  }
  return snippets
}
