import type { ApplyResult, ApplyScope, RuleApplyRun } from '../types/categorizationRule'

// Words for what rules change (#552), shared by the Rules page's
// preview/apply banner and the rule form's live impact so both describe a
// rule's effect the same way: by action, not as "re-categorized" for all.

export type RuleChangeCounts = {
  category: number
  renamed: number
  hidden: number
  reviewed: number
  tagged: number
}

type Tense = 'would' | 'did'

// The first part carries the verb ("3 would change category, 2 renamed");
// zero counts are omitted. Returns '' when nothing visible changes.
export function describeRuleChanges(c: RuleChangeCounts, tense: Tense, scope?: ApplyScope): string {
  const parts: [number, string, string, string][] = [
    // [count, would-first, did-first, later]
    [c.category, 'would change category', 'changed category', 'changed category'],
    [c.renamed, 'would be renamed', 'renamed', 'renamed'],
    [c.hidden, 'would be hidden', 'hidden', 'hidden'],
    [c.reviewed, 'would be marked reviewed', 'marked reviewed', 'marked reviewed'],
    scope === 'organize'
      ? [c.tagged, 'would have tag changes', 'had tag changes', 'with tag changes']
      : [c.tagged, 'would be tagged', 'tagged', 'tagged'],
  ]
  return parts
    .filter(([n]) => n > 0)
    .map(([n, wouldFirst, didFirst, later], i) => `${n} ${i > 0 ? later : tense === 'would' ? wouldFirst : didFirst}`)
    .join(', ')
}

// "1 manual pick stays" / "2 manual picks stayed"; '' for zero.
export function describeManualPicks(n: number, tense: Tense): string {
  if (n <= 0) return ''
  const picks = n === 1 ? 'manual pick' : 'manual picks'
  if (tense === 'did') return `${n} ${picks} stayed as ${n === 1 ? 'it was' : 'they were'}`
  return `${n} ${picks} ${n === 1 ? 'stays' : 'stay'} as ${n === 1 ? 'it is' : 'they are'}`
}

// Says what a bulk preview/apply changes per action (#552), e.g.
// "3 transactions: 3 would change category, 2 renamed; 1 manual pick stays
// as it is."
export function formatApplyResult(r: ApplyResult, scope?: ApplyScope): string {
  const tense = r.dry_run ? 'would' : 'did'
  const changes = describeRuleChanges(
    {
      category: r.recategorized ?? 0,
      renamed: r.renamed ?? 0,
      hidden: r.hidden ?? 0,
      reviewed: r.marked_reviewed ?? 0,
      tagged: r.tagged ?? 0,
    },
    tense,
    scope,
  )
  const manual = describeManualPicks(r.skipped_manual, tense)
  let body: string
  if (r.updated === 0) {
    body = r.dry_run
      ? 'No transactions would change'
      : 'Nothing to update'
    if (manual) body += `; ${manual}`
  } else {
    const sourceChange = scope === 'organize'
      ? (r.dry_run ? 'only the category source would change' : 'category choices saved without changing the categories')
      : (r.dry_run ? 'they would only record a rule as their source' : 'they now record a rule as their source')
    const what = changes || sourceChange
    body = r.dry_run
      ? `${plural(r.updated, 'transaction', 'transactions')}: ${what}`
      : `Updated ${plural(r.updated, 'transaction', 'transactions')}: ${what}`
    if (manual) body += `; ${manual}`
  }
  return `${body}.`
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

// Says what undoing a re-apply did (#565), e.g. "Undone: 11 transactions
// are back as they were; 1 transaction changed since then stays as it is."
export function formatUndoResult(run: RuleApplyRun): string {
  const restored = run.rows_restored ?? 0
  const kept = run.rows_kept ?? 0
  let body =
    restored === 0
      ? 'Undone: no transactions needed restoring'
      : `Undone: ${plural(restored, 'transaction is', 'transactions are')} back as ${restored === 1 ? 'it was' : 'they were'}`
  if (kept > 0) {
    body += `; ${plural(kept, 'transaction', 'transactions')} changed since then ${kept === 1 ? 'stays as it is' : 'stay as they are'}`
  }
  return `${body}.`
}

// "Last re-apply changed 12 transactions." — the undo offer's lead (#565).
export function describeApplyRun(run: RuleApplyRun): string {
  if (run.scope === 'auto') {
    return `Last automatic classification changed ${plural(run.rows_changed, 'transaction', 'transactions')}.`
  }
  return `Last re-apply changed ${plural(run.rows_changed, 'transaction', 'transactions')}.`
}
