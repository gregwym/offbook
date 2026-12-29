import { absDecimal } from '../../lib/decimal'
import type { ImportResult, ImportReview, ImportRowResult, OpeningChange } from '../../types/transaction'

// openAdjustments are old adjustments that the owner has to explain.
export const openAdjustments = (change: OpeningChange) => (change.adjustments ?? []).filter((a) => a.reason !== 'Unchanged')

const openChange = (change: OpeningChange) => !!change.blocked || openAdjustments(change).length > 0

// unusable lines wait, but no answer here would let them in.
const unusable = (row: ImportRowResult) =>
  row.status === 'review' && (!!row.conflict || (!row.candidates?.length && !row.same_day))

// sortLines puts each line where the owner looks for it. Only asked needs an
// answer. A line keeps its place after the answer.
export function sortLines(result: ImportResult, review: ImportReview) {
  const blocked = new Set((result.changes ?? []).map((c) => c.blocked).filter(Boolean))
  const lines = { asked: [] as ImportRowResult[], stuck: [] as ImportRowResult[], held: [] as ImportRowResult[], found: [] as ImportRowResult[], covered: [] as ImportRowResult[] }
  for (const row of result.rows) {
    if (row.status === 'review' && blocked.has(row.error)) lines.held.push(row)
    else if (unusable(row)) lines.stuck.push(row)
    else if (row.status === 'review' || row.same_day || review.matches?.[row.line] !== undefined) lines.asked.push(row)
    else if (row.status !== 'error' && (row.match || row.restored)) lines.found.push(row)
    else if (row.early && row.status === 'new') lines.covered.push(row)
  }
  return lines
}

// openDecisions counts what is still waiting for an answer.
export function openDecisions(result: ImportResult, review: ImportReview): number {
  const { asked } = sortLines(result, review)
  return (result.asset_types ?? []).filter((a) => !a.kind).length
    + (result.oversold ?? []).filter((o) => !o.settled).length
    + (result.assets ?? []).filter((a) => a.needs_confirmation).length
    + result.rows.filter((r) => r.needs_activity || (r.status === 'new' && r.card_credit?.needs_category)).length
    // One answer settles all the lines of a total.
    + asked.filter((r) => r.status === 'review' && (!r.together || r.together[0] === r.line)).length
    + (result.changes ?? []).filter(openChange).length
}

type Effect = { before_difference: string; difference: string }
export const furtherOff = (e: Effect) => Number(absDecimal(e.difference)) > Number(absDecimal(e.before_difference))

// brokenReports counts the past bank reports that the ledger would agree with
// less than before.
export const brokenReports = (result: ImportResult) =>
  (result.changes ?? []).flatMap((c) => (c.blocked ? [] : c.effects ?? [])).filter(furtherOff).length
