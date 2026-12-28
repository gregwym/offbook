import type { ApplyResult, DraftPreview } from '../types/categorizationRule'
import type { Run, Undone } from '../types/change'

// Words for what rules change (#552), shared by the Rules page's
// preview/apply banner and the rule form's live impact so both describe a
// rule's effect the same way: by action, not as "re-categorized" for all.

export type RuleChangeCounts = {
  category: number
  renamed: number
  hidden: number
  tagged: number
}

type Tense = 'would' | 'did'

// The first part carries the verb ("3 would change category, 2 renamed");
// zero counts are omitted. Returns '' when nothing visible changes.
export function describeRuleChanges(c: RuleChangeCounts, tense: Tense): string {
  const parts: [number, string, string, string][] = [
    // [count, would-first, did-first, later]
    [c.category, 'would change category', 'changed category', 'changed category'],
    [c.renamed, 'would be renamed', 'renamed', 'renamed'],
    [c.hidden, 'would be hidden', 'hidden', 'hidden'],
    [c.tagged, 'would be tagged', 'tagged', 'tagged'],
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
export function formatApplyResult(r: ApplyResult): string {
  const tense = r.dry_run ? 'would' : 'did'
  const changes = describeRuleChanges(
    {
      category: r.recategorized ?? 0,
      renamed: r.renamed ?? 0,
      hidden: r.hidden ?? 0,
      tagged: r.tagged ?? 0,
    },
    tense,
  )
  const manual = describeManualPicks(r.skipped_manual, tense)
  let body: string
  if (r.updated === 0) {
    body = r.dry_run
      ? 'No transactions would change'
      : 'Nothing to update'
    if (manual) body += `; ${manual}`
  } else {
    const sourceChange = r.dry_run ? 'they would only record a rule as their source' : 'they now record a rule as their source'
    const what = changes || sourceChange
    body = r.dry_run
      ? `${plural(r.updated, 'transaction', 'transactions')}: ${what}`
      : `Updated ${plural(r.updated, 'transaction', 'transactions')}: ${what}`
    if (manual) body += `; ${manual}`
  }
  return `${body}.`
}

// The live impact sentence of a draft rule, in the same action words as the
// Rules page's preview/apply banner (#552), plus what each action means for
// this draft. With include_manual=false and no other matches it still names
// how many manual picks the draft would have hit (#1198).
export function describeDraftImpact(d: DraftPreview, draft: { rename: string; tags: string[]; keepCategory: boolean }): string {
  const manual = describeManualPicks(d.skipped_manual, 'would')
  const skipped = manual ? ` ${manual[0].toUpperCase()}${manual.slice(1)}.` : ''
  if (d.matched === 0) return `No existing transactions would use this rule.${skipped}`
  const changes = describeRuleChanges(
    {
      category: d.would_recategorize ?? 0,
      renamed: d.would_rename,
      hidden: d.would_hide,
      tagged: d.would_tag,
    },
    'would',
  )
  let out = `Applies to ${d.matched} existing transaction${d.matched === 1 ? '' : 's'}`
  if (changes) out += `: ${changes}.`
  else if (d.would_change > 0) out += '; they would only record this rule as their source.'
  else out += '; they already look like this.'
  if (draft.rename && d.would_rename > 0) out += ` Renamed ones show merchant \u201c${draft.rename}\u201d.`
  if (d.would_hide > 0) out += ' Hidden ones leave spending and budgets.'
  if (draft.tags.length > 0 && d.would_tag > 0) out += ` Tags: ${draft.tags.join(', ')}.`
  if (draft.keepCategory) out += ' Categories stay as they are.'
  if (skipped) out += skipped
  return out
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

// Says what undoing a run did (#565), e.g. "Undone: 11 transactions
// are back as they were; 1 transaction changed since then stays as it is."
export function formatUndone({ restored, kept, kept_categories: categories }: Undone): string {
  let body =
    restored === 0
      ? 'Undone: no transactions needed restoring'
      : `Undone: ${plural(restored, 'transaction is', 'transactions are')} back as ${restored === 1 ? 'it was' : 'they were'}`
  if (kept > 0) {
    body += `; ${plural(kept, 'transaction', 'transactions')} changed since then ${kept === 1 ? 'stays as it is' : 'stay as they are'}`
  }
  return `${body}.${categories > 0 ? ' Categories still in use were kept.' : ''}`
}

export const runWords: Record<Run['origin'], { name: string; undo: string }> = {
  rules: { name: 're-apply', undo: 'Undo re-apply' },
  organize: { name: 'Organize run', undo: 'Undo Organize' },
  auto: { name: 'automatic classification', undo: 'Undo automatic changes' },
  bulk_edit: { name: 'bulk edit', undo: 'Undo bulk edit' },
}

// "Last re-apply changed 12 transactions." — the undo offer's lead (#565).
export function describeRun(run: Run): string {
  return `Last ${runWords[run.origin].name} changed ${plural(run.changed, 'transaction', 'transactions')}.`
}
