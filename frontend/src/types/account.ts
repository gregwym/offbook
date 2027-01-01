import type { Vesting } from '../lib/vesting'
import type { AssetKind } from './asset'

// Account mirrors backend model.Account. Money fields arrive as decimal
// strings (NUMERIC(30,18)) — never parse into Number; format via AmountDisplay.
//
// The three last_sync_* fields are joined from the underlying plaid_items
// row server-side (#65). They are `null` for accounts not linked to Plaid
// (manual entries) — the frontend uses that as the signal to hide the pill.
// UnpricedAsset mirrors backend service.UnpricedAsset: a holding whose price
// was missing when the balance was valued.
export type UnpricedAsset = {
  asset_id: number
  symbol: string
  kind: string
  // The currency the missing price is in (#601).
  quote?: string
}

export type HoldingSourcePart = {
  quantity: string | null
  reason?: 'duplicate' | 'total' | 'included'
  vested_quantity?: string
  vested_value?: string
  vesting_state?: string
  vesting_reason?: string
}

export type HoldingSource = {
  activity_only?: boolean
  activity_units?: string
  security_name?: string
  id: number
  symbol: string
  as_of: string
  automatic_id: number | null
  chosen_asset_id: number | null
  target_id: number | null
  quantity: string | null
  ledger: string | null
  parts: HoldingSourcePart[]
  vested_quantity?: string
  unvested_quantity?: string
  unknown_vesting_quantity?: string
  vested_value?: string
  vesting_state?: string
  vesting_reason?: string
  stock_plan?: boolean
  last_vested_quantity?: string
  last_vesting_as_of?: string
  // The asset group's owned reported units less the ledger, from the server.
  // Absent when the owned part is unknown.
  target_difference?: string
  // For a historical source, the difference each reported asset would have
  // after matching this source there, keyed by asset ID. Null means unknown.
  match_differences?: Record<string, string | null>
  target_vesting?: {
    vested_quantity?: string
    unvested_quantity?: string
    unknown_vesting_quantity?: string
    vested_value?: string
    vesting_state?: string
    vesting_reason?: string
  }
}

export type Account = {
  id: number
  user_id: number
  name: string
  institution_slug: string
  account_type: AccountType
  currency: string
  // primary_quote_asset_id is the cash sleeve's asset for this account
  // (per ADR-0013). Derived server-side from the chosen currency on
  // create — clients shouldn't try to mutate it.
  primary_quote_asset_id: number
  // The server derives the balance from positions × prices (ADR-0013).
  // A complete balance needs confirmed quantities and a price for each holding.
  balance: string
  balance_complete: boolean
  // When the oldest price in balance was set. Absent when nothing needed a price.
  prices_from?: string
  holdings_pending?: boolean
  // Price suggestions cover confirmed quantities only.
  unpriced_assets?: UnpricedAsset[]
  // Included only when reading one investment or crypto account.
  positions?: AccountPosition[]
  holding_sources?: HoldingSource[]
  // Adds up the holdings whose cost is known; unknown counts the others.
  holdings_gain?: { cost: string; gain: string; unknown: number }
  last_four?: string | null
  plaid_account_id?: string | null
  plaid_item_id?: string | null
  is_active: boolean
  // How after-tax net worth treats an investment account; nil/absent = taxable.
  tax_treatment?: 'taxable' | 'taxed_on_withdrawal' | 'tax_free' | null
  // A loan with no asset behind it, such as a student loan. Its principal is
  // debt repaid, not money into fixed assets.
  unsecured?: boolean
  // The fixed asset account a loan paid for (#1243). Present when linked.
  fixed_asset_account_id?: number | null
  // Detail for a fixed asset account's own page (#1243).
  fixed_asset?: FixedAssetSummary
  created_at: string
  updated_at: string
  last_sync_status: SyncStatus | null
  last_synced_at: string | null
  last_sync_error: string | null
  holdings_notice?: string
  // Those of the connection that feeds it (#1174).
  sync_paused?: boolean
  reauth_reminder_days?: number
  last_complete_sync_at?: string | null
  consent_expires_at?: string | null
  // last_observed_at/last_observed_source join the most recent
  // account_balance_observations row (ADR-0017) across the account's
  // positions (#369) — when a balance/holdings figure was last confirmed
  // against the institution, distinct from last_synced_at (which tracks the
  // transaction sync, not a balance observation). Null for accounts with no
  // recorded observation (manual accounts; a Plaid account never reconciled).
  last_observed_at: string | null
  statement_status?: 'unverified'
  // open_difference is what the bank reports less the ledger. It waits for
  // this period's statement.
  card_balance?: { posted: string | null; pending: string; statement_day?: string; open_difference?: string }
  last_observed_source: string | null
  // last_observed_balance is the figure that observation reported, signed
  // like balance (#673). Null unless it was a cash-balance observation.
  last_observed_balance?: string | null
  balance_unconfirmed?: boolean
  needs_attention: boolean
  // Latest differences, counted by asset.
  attention_count?: number
  attention_amount?: string | null
}

// HiddenAccount is what GET /accounts?is_active=false says about an account
// the owner put away: which one it is, and no amounts.
export type HiddenAccount = Pick<Account, 'id' | 'name' | 'institution_slug' | 'account_type' | 'last_four' | 'plaid_item_id'> & {
  // A bank connection still feeds it.
  syncing: boolean
}

// FixedAssetLoan is one loan attached to a fixed asset, in the asset's
// currency and with what it owes (#1243).
export type FixedAssetLoan = {
  id: number
  name: string
  balance: string
  balance_complete: boolean
  currency: string
}

// AssetValuePoint is the asset's value at the end of a day.
export type AssetValuePoint = {
  date: string
  value: string
}

// FixedAssetSummary is what a fixed asset account page shows beyond its value.
// owed_percent is a percentage (60 means 60%), null when it cannot be worked
// out (no loans, incomplete valuation, or value not above zero).
export type FixedAssetSummary = {
  loans: FixedAssetLoan[]
  owed: string
  equity: string
  owed_percent: string | null
  complete: boolean
  as_of: string
  value_history: AssetValuePoint[]
}

// The vesting fields split quantity. They are absent on ordinary holdings.
export type AccountPosition = Pick<UnpricedAsset, 'asset_id' | 'symbol'> & Vesting & {
  kind: AssetKind
  allocation_kind?: AssetKind
  display_name?: string
  quantity: string
  balance_unconfirmed?: boolean
  value: string | null
  price?: string
  price_as_of?: string
  // Present only when the cost of every unit is known.
  cost?: string
  gain?: string
}

// SyncStatus mirrors the CHECK constraint in migration 000027 on
// plaid_items.last_sync_status (widened from the original 4-state enum by
// #364's reauth_required + the earlier ok_with_errors DLQ terminus).
export type SyncStatus = 'never' | 'syncing' | 'ok' | 'ok_with_errors' | 'error' | 'reauth_required'

// Mirrors the CHECK constraint in migration 000001 + service.validAccountTypes.
export const ACCOUNT_TYPES = [
  'checking',
  'savings',
  'credit_card',
  'loan',
  'investment',
  'crypto',
  'cash',
  'other',
  'fixed_asset',
] as const
export type AccountType = (typeof ACCOUNT_TYPES)[number]

// accountTypeLabel turns the wire enum into the words shown to the user
// ("credit_card" → "Credit card").
export function accountTypeLabel(t: string): string {
  const words = t.replace(/_/g, ' ')
  return words.charAt(0).toUpperCase() + words.slice(1)
}

// isLiabilityType: balances on these accounts are what the user owes, stored
// negative. Forms take the amount owed as a positive figure (lib/liabilityEntry).
export function isLiabilityType(t: string): boolean {
  return t === 'credit_card' || t === 'loan'
}

export function isFixedAssetType(t: string): boolean {
  return t === 'fixed_asset'
}

// CreateAccountRequest mirrors backend handler.createAccountRequest. Balance
// is a decimal string when sent over the wire.
export type CreateAccountInput = {
  name: string
  institution_slug: string
  account_type: AccountType
  currency: string
  balance?: string
  // The calendar day a fixed asset's opening value is dated (YYYY-MM-DD).
  balance_as_of?: string
  last_four?: string | null
  is_active?: boolean
  tax_treatment?: 'taxable' | 'taxed_on_withdrawal' | 'tax_free' | null
  // For a loan. Left out on create, the server goes by the name.
  unsecured?: boolean
  // For a loan: the fixed asset it paid for, or null for "no asset" (#1243).
  fixed_asset_account_id?: number | null
}

// UpdateAccountInput is a sparse patch; only provided fields are mutated.
// balance is excluded: it only exists on create (as the opening position);
// afterwards balance is derived and changed via transactions/trades.
export type UpdateAccountInput = Partial<Omit<CreateAccountInput, 'balance'>>

// AccountIdentity is GET and PATCH /accounts/:id/identity. An empty string means
// nothing is saved.
export type AccountIdentity = {
  holder_name: string
  account_number: string
  routing_number: string
  address: string
}

// POST /accounts/:id/balance (#504): a user-reported balance for a manual
// account. balance is signed like Account.balance; as_of is YYYY-MM-DD.
export type UpdateBalanceInput = {
  balance: string
  as_of?: string
}

// recorded is the ledger row the update wrote (opening_balance on the first
// reconcile, adjustment after); null when the ledger already matched.
export type UpdateBalanceResult = {
  account: Account
  recorded: { id: number; kind: 'opening_balance' | 'adjustment'; amount: string } | null
}
