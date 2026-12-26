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

export type ReconciliationReport = {
  ledger_as_of?: string
  totals?: { asset_id: number; posted: string; pending: string }[]
  account_id: number
  statement_status?: 'unverified'
  open_difference?: string
  related?: Record<number, RelatedEntry[]>
  checkpoints: ReconciliationCheckpoint[]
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
