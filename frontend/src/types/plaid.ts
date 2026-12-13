// PlaidItem mirrors backend model.PlaidItem (JSON tags). The encrypted
// access_token is intentionally absent — backend serializes `json:"-"` on it.
// `null` for optional pointer fields preserves explicit-null semantics.
// `unresolved_sync_errors` is populated only by GET /plaid/items (the
// list endpoint joins it in to avoid an N+1) — see ADR-0011.
export type PlaidItem = {
  id: number
  user_id: number
  plaid_item_id: string
  institution_id?: string | null
  institution_name?: string | null
  status: string
  last_synced_at?: string | null
  holdings_notice?: string
  last_sync_error?: string | null
  last_sync_status: 'never' | 'syncing' | 'ok' | 'ok_with_errors' | 'error' | 'reauth_required'
  unresolved_sync_errors?: number
  needs_relink_review?: boolean
  replaces_item_id?: string
  replacement_pending?: boolean
  reauthorize_for?: PlaidInstitution["products"]
  created_at: string
  updated_at: string
}

// PlaidSyncError mirrors backend model.PlaidSyncError. raw_payload is the
// original Plaid transaction object — `unknown` rather than a typed shape
// because the whole point of the DLQ is to preserve whatever Plaid sent,
// including fields we don't know yet.
export type PlaidSyncError = {
  id: number
  user_id: number
  plaid_item_id: number
  plaid_transaction_id?: string | null
  raw_payload: unknown
  error_code: string
  error_message: string
  occurred_at: string
  resolved_at?: string | null
  resolution?: 'retried_ok' | 'dismissed' | null
}

// LinkTokenResponse — POST /plaid/link/token.
export type LinkTokenResponse = {
  link_token: string
  expiration: string
}

// ExchangeResponse — POST /plaid/link/exchange. `item_id` is the Plaid
// item_id (string) used to route subsequent /plaid/items/:item_id/... calls.
export type ExchangeResponse = {
  id: number
  item_id: string
  institution?: string | null
  status: string
}

export type PlaidInstitution = {
  id: string
  name: string
  products: Array<'transactions' | 'investments'>
}

type RelinkAccount = { id: number; name: string; mask?: string; currency: string; account_type: string }

export type PlaidRelinkReview =
  | {
      kind: 'account'
      account: RelinkAccount
      accounts?: Array<{ id: number; name: string; last_four?: string }>
    }
  | {
      kind: 'transaction'
      account: RelinkAccount
      transaction: { id: number; date: string; description: string; amount: string }
      transactions?: Array<{ id: number; transaction_date: string; description?: string; amount: string; notes?: string }>
    }

export type PlaidRelinkSelection = {
  kind: PlaidRelinkReview['kind']
  review_id: number
} & ({ new: true } | { match_id: number })
