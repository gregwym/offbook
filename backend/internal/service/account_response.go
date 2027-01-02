package service

import (
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// AccountResponse is the JSON shape returned from account read endpoints.
//
// It embeds the raw model.Account so existing client fields stay byte-stable
// (#65 is purely additive on the wire) and layers on three sync-status
// fields joined from the underlying plaid_items row.
//
// For non-Plaid accounts, all three sync fields are nil and marshal as
// `null` (not omitted) so the frontend can treat the wire shape uniformly:
// "if last_sync_status === null, this account isn't Plaid-linked".
type AccountResponse struct {
	*model.Account
	LastSyncStatus *string    `json:"last_sync_status"`
	LastSyncedAt   *time.Time `json:"last_synced_at"`
	LastSyncError  *string    `json:"last_sync_error"`
	HoldingsNotice string     `json:"holdings_notice,omitempty"`
	// SyncPaused and ReauthReminderDays mirror the underlying connection's
	// preferences so every account it feeds makes the same reminder decision.
	SyncPaused         bool       `json:"sync_paused"`
	ReauthReminderDays int64      `json:"reauth_reminder_days"`
	LastCompleteSyncAt *time.Time `json:"last_complete_sync_at"`
	// ConsentExpiresAt is when the connection's access ends, so that an
	// account asks for a sign-in when the connection does. Most banks give none.
	ConsentExpiresAt *time.Time `json:"consent_expires_at,omitempty"`

	// Balance is the valuation-derived account value — Σ positions × prices
	// in the account's primary quote asset, at response time. ADR-0013
	// dropped the stored scalar, so this is the only balance the API serves
	// (#291). Marshals as a decimal string.
	Balance decimal.Decimal `json:"balance"`
	// BalanceComplete requires confirmed quantities and a price for each.
	BalanceComplete bool `json:"balance_complete"`
	// PricesFrom is the date of the oldest price in Balance; nil when none was needed.
	PricesFrom *time.Time `json:"prices_from,omitempty"`
	// HoldingsPending distinguishes a missing first Plaid snapshot from an unpriced holding.
	HoldingsPending bool `json:"holdings_pending,omitempty"`
	// VestingPartial is true while some reported units have unknown vesting
	// and are left out of the balance.
	VestingPartial bool   `json:"vesting_partial,omitempty"`
	VestingReason  string `json:"vesting_reason,omitempty"`
	// UnpricedAssets names only confirmed holdings that need a price.
	UnpricedAssets []UnpricedAsset `json:"unpriced_assets"`
	// Positions are included on the detail response for investment and crypto accounts.
	Positions      *[]AccountPosition `json:"positions,omitempty"`
	HoldingSources []HoldingSource    `json:"holding_sources,omitempty"`
	HoldingsGain   *HoldingsGain      `json:"holdings_gain,omitempty"`

	// LastObservedAt/LastObservedSource surface the most recent
	// account_balance_observations row (ADR-0017) across the account's
	// positions — the "as of" provenance #369 adds so the UI can show when
	// a balance was last confirmed against the institution, independent of
	// LastSyncedAt (which tracks the plaid_item's transaction sync, not a
	// balance/holdings observation). Both nil for accounts with no recorded
	// observation (manual accounts; a Plaid account never yet reconciled).
	LastObservedAt     *time.Time `json:"last_observed_at"`
	LastObservedSource *string    `json:"last_observed_source"`
	// LastObservedBalance is the figure that observation reported, signed
	// like Balance, so the UI can say what was reported rather than pairing
	// the observation's date with today's derived balance (#673). Set only
	// when the observation is of the account's primary quote asset (its cash
	// balance); nil for a holding-quantity observation or no observation.
	LastObservedBalance *decimal.Decimal `json:"last_observed_balance"`

	// Unconfirmed is independent of missing prices. A missing report is not zero.
	Unconfirmed     bool         `json:"balance_unconfirmed,omitempty"`
	Card            *CardBalance `json:"card_balance,omitempty"`
	StatementStatus string       `json:"statement_status,omitempty"`
	NeedsAttention  bool         `json:"needs_attention"`
	AttentionCount  int          `json:"attention_count"`
	// Only a single difference in the account currency has an amount.
	AttentionAmount *decimal.Decimal `json:"attention_amount"`
	// FixedAsset is the owner-facing detail of a fixed asset account: its
	// attached loans, equity, owed percentage and value history (#1243).
	FixedAsset *FixedAssetSummary `json:"fixed_asset,omitempty"`
}

// FixedAssetLoan is one loan attached to a fixed asset, with what it owes
// converted to the asset's currency.
type FixedAssetLoan struct {
	ID              int64           `json:"id"`
	Name            string          `json:"name"`
	Balance         decimal.Decimal `json:"balance"`
	BalanceComplete bool            `json:"balance_complete"`
	Currency        string          `json:"currency"`
}

// AssetValuePoint is the asset's value at the end of a day.
type AssetValuePoint struct {
	Date  string          `json:"date"`
	Value decimal.Decimal `json:"value"`
}

// FixedAssetSummary is what a fixed asset page shows beyond the account value.
type FixedAssetSummary struct {
	Loans        []FixedAssetLoan  `json:"loans"`
	Owed         decimal.Decimal   `json:"owed"`
	Equity       decimal.Decimal   `json:"equity"`
	OwedPercent  *decimal.Decimal  `json:"owed_percent"`
	Complete     bool              `json:"complete"`
	AsOf         string            `json:"as_of"`
	ValueHistory []AssetValuePoint `json:"value_history"`
}

// Posted is nil until a balance is known. Pending is a signed ledger delta.
type CardBalance struct {
	StatementDay string           `json:"statement_day,omitempty"`
	Posted       *decimal.Decimal `json:"posted"`
	Pending      decimal.Decimal  `json:"pending"`
	// OpenDifference is what the bank reports now less the ledger. It waits
	// for this period's statement, as in the reconciliation report.
	OpenDifference *decimal.Decimal `json:"open_difference,omitempty"`
}

// UnpricedAsset is a holding or currency with no price in Quote (#530).
type UnpricedAsset struct {
	AssetID int64  `json:"asset_id"`
	Symbol  string `json:"symbol"`
	Kind    string `json:"kind"`
	Quote   string `json:"quote"`
}

// HoldingsGain adds up the holdings whose cost is known. Unknown counts the
// others, so the total is never read as the whole account.
type HoldingsGain struct {
	Cost    decimal.Decimal `json:"cost"`
	Gain    decimal.Decimal `json:"gain"`
	Unknown int             `json:"unknown"`
}

type AccountPosition struct {
	Unconfirmed    bool             `json:"balance_unconfirmed,omitempty"`
	AssetID        int64            `json:"asset_id"`
	Symbol         string           `json:"symbol"`
	Kind           string           `json:"kind"`
	AllocationKind string           `json:"allocation_kind"`
	DisplayName    *string          `json:"display_name,omitempty"`
	Quantity       decimal.Decimal  `json:"quantity"`
	Value          *decimal.Decimal `json:"value"`
	// Price is Value for one unit. Absent when the value needed no price.
	Price     *decimal.Decimal `json:"price,omitempty"`
	PriceAsOf *time.Time       `json:"price_as_of,omitempty"`
	// Cost is what the units held were bought for, and Gain is Value less that.
	// Absent unless the cost of every unit is known.
	Cost *decimal.Decimal `json:"cost,omitempty"`
	Gain *decimal.Decimal `json:"gain,omitempty"`
	// Vested, unvested and unknown vesting quantities are present only for
	// holdings with vesting evidence. Quantity remains the reported total.
	VestedQuantity         *decimal.Decimal `json:"vested_quantity,omitempty"`
	UnvestedQuantity       *decimal.Decimal `json:"unvested_quantity,omitempty"`
	UnknownVestingQuantity *decimal.Decimal `json:"unknown_vesting_quantity,omitempty"`
	VestingState           string           `json:"vesting_state,omitempty"`
	VestingReason          string           `json:"vesting_reason,omitempty"`
}
