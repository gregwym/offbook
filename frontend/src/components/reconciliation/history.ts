import { isZero, subDecimal } from '../../lib/decimal'
import type { ReconciliationCheckpoint } from '../../types/reconciliation'

// groupReports folds consecutive reports of one asset that say the same thing
// into one group. A report with a difference, an entry or a review behind it
// always stands alone, and so does the first report after it.
export function groupReports(checkpoints: ReconciliationCheckpoint[]): ReconciliationCheckpoint[][] {
  const groups: ReconciliationCheckpoint[][] = []
  const last = new Map<number, ReconciliationCheckpoint[]>()
  for (const cp of checkpoints) {
    const group = last.get(cp.asset_id)
    if (group && ordinary(cp) && ordinary(group[0]) && same(group[0], cp)) {
      group.push(cp)
      continue
    }
    const started = [cp]
    groups.push(started)
    last.set(cp.asset_id, started)
  }
  return groups
}

const same = (a: ReconciliationCheckpoint, b: ReconciliationCheckpoint) =>
  a.source === b.source && a.report_kind === b.report_kind && isZero(subDecimal(a.observed_quantity, b.observed_quantity))

const ordinary = (cp: ReconciliationCheckpoint) =>
  !cp.kind && cp.transaction_id == null && !cp.resolution && !cp.needs_attention && !cp.cutoff_uncertain
  && cp.ledger != null && cp.difference != null && isZero(cp.difference) && isZero(cp.delta)
