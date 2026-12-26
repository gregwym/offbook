import { addDecimal, isZero, subDecimal } from '../../lib/decimal'
import { splitVesting } from '../../lib/vesting'
import type { LedgerTotal, ReconciliationReport } from '../../types/reconciliation'
import type { QuantityAsset } from './Quantity'

export type Assets = (id: number) => QuantityAsset

// openDifferences are the reports that the ledger should match and does not.
export const openDifferences = (report: ReconciliationReport) =>
  report.checkpoints.filter((cp) => cp.latest && !cp.cutoff_uncertain && cp.difference != null && !isZero(cp.difference))

export type HoldingRow = ReturnType<typeof holdingRow>

// holdingRow gathers what one line shows and decides where it goes.
export function holdingRow(total: LedgerTotal, asset: QuantityAsset, report: ReconciliationReport) {
  const reported = total.reported
  const { owned, awards } = reported ? splitVesting(reported) : { owned: '0', awards: [] }
  const differs = reported?.difference != null && !isZero(reported.difference)
  const unknown = awards.some((award) => award.status === 'Vesting unknown')
  // A ledger opened from the whole report holds awards beside the owned units.
  // The server counts them on the ledger's side.
  const held = reported?.difference != null && !unknown ? subDecimal(addDecimal(reported.ledger, reported.difference), owned) : '0'
  const cash = asset.kind === 'fiat'
  // The checkpoint that an adjustment can come from. A newer report in parts
  // leaves an older statement its own figures.
  const cp = openDifferences(report).find((c) => c.asset_id === total.asset_id)
  const own = cp && cp.observation_id === reported?.observation_id
  return {
    total, asset, reported, owned, awards, cash,
    unknown,
    held: isZero(held) || subDecimal(reported!.ledger, held).startsWith('-') ? undefined : held,
    // Awards alone can set a report apart from the ledger. Nothing is open then.
    checkpoint: own && differs ? cp : undefined,
    earlier: own || !cp?.can_confirm ? undefined : cp,
    entries: report.related?.[total.asset_id] ?? [],
    // What to look at first: differences, then what cannot be compared.
    rank: differs || (cp?.can_confirm && !own) ? 0 : reported?.difference == null ? 1 : 2,
    differs,
    // Nothing owned, nothing reported and nothing recorded needs no row.
    shown: cash || (reported
      ? total.entries > 0 || !isZero(owned) || unknown
      : !isZero(total.posted) || !isZero(total.pending)),
  }
}

// countDifferences counts the holdings whose own report the ledger misses.
export const countDifferences = (report: ReconciliationReport, asset: Assets) =>
  (report.totals ?? []).filter((total) => holdingRow(total, asset(total.asset_id), report).rank === 0).length
