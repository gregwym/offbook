import type { Vesting } from '../lib/vesting'
import type { StatementDifference } from './transaction'

// Mirrors backend service.ReconciliationCheckpoint / ReconciliationReport
// (#370). Money/quantity fields are decimal strings — format via
// AmountDisplay, never parse to Number.
export type ReconciliationCheckpoint = {
  resolution?: { action?: 'match' | 'opening' | 'adjustment'; ledger: string; previous_opening: string; excluded?: number[] }
  report_kind?: string
  cutoff_uncertain?: boolean
  observation_id: number
  asset_id: number
  as_of: string
  source: string
  observed_quantity: string
  prior_fold: string
  delta: string
  ledger?: string
  difference?: string
  current?: string
  after?: string
  latest?: boolean
  can_confirm?: boolean
  // The stock split that the difference looks like. Confirming records it.
  split?: { after: string; before: string }
  transaction_id?: number | null
  kind?: string
  acknowledged: boolean
  acknowledged_at?: string | null
  acknowledged_note?: string | null
  needs_attention: boolean
  unmatched_transfers?: UnmatchedTransfer[]
}

export type UnmatchedTransfer = {
  id: number
  date: string
  description?: string
  amount: string
}

// LedgerTotal is what the ledger holds of one asset today. entries tells an
// asset without transactions from one that adds up to zero.
export type LedgerTotal = {
  asset_id: number
  posted: string
  pending: string
  entries: number
  reported?: HoldingReport
}

// HoldingReport is the newest report of one asset in a brokerage account,
// beside the ledger on its day. Without observation_id the bank listed the
// asset in parts: there is nothing to post an adjustment from. Without
// difference the two cannot be compared yet.
export type HoldingReport = Vesting & {
  observation_id?: number
  quantity: string
  as_of: string
  source: string
  ledger: string
  difference?: string
}

export type ReconciliationReport = {
  ledger_as_of?: string
  totals?: LedgerTotal[]
  account_id: number
  statement_status?: 'unverified'
  open_difference?: string
  related?: Record<number, RelatedEntry[]>
  checkpoints: ReconciliationCheckpoint[]
  statement_differences?: StatementDifference[]
  needs_attention: boolean
}

export type RelatedEntry = {
  id: number
  date: string
  amount: string
  description?: string
  source: string
  pending?: boolean
  late?: boolean
  possible_duplicate?: boolean
}
