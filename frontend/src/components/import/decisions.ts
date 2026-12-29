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

export const assetName = (v: OpeningChange) => v.symbol ?? `Asset #${v.asset_id}`

// driftingAssets names what the ledger would agree about less with past bank
// reports than before.
export const driftingAssets = (result: ImportResult, currency: string) =>
  (result.changes ?? []).filter((c) => !c.blocked && c.effects?.some(furtherOff)).map((c) => (c.symbol === currency ? 'cash' : assetName(c)))

type Report = NonNullable<OpeningChange['effects']>[number]
type EffectRun = { first: Report; last: Report; reported?: string }

// effectRuns joins the reports in a row whose gap changes the same way, and
// counts those that nothing changes for. reported is what all of a run say.
export function effectRuns(change: OpeningChange) {
  const moved: EffectRun[] = []
  let same = 0
  for (const e of [...(change.effects ?? [])].sort((a, b) => a.day.localeCompare(b.day))) {
    const run = moved.at(-1)
    if (e.before_difference === e.difference) same++
    else if (run && run.first.before_difference === e.before_difference && run.first.difference === e.difference) {
      run.last = e
      if (run.reported !== e.reported) run.reported = undefined
    } else moved.push({ first: e, last: e, reported: e.reported })
  }
  return { moved, same }
}
