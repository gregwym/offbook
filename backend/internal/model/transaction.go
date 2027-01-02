package model

import (
	"errors"
	"regexp"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Plain decimal strings matching the ledger's NUMERIC(30,18) precision.
var ledgerAmount = regexp.MustCompile(`^-?[0-9]{1,12}(\.[0-9]{1,18})?$`)

// ParseLedgerAmount rejects inputs that would require rounding or overflow.
func ParseLedgerAmount(text string) (decimal.Decimal, error) {
	if !ledgerAmount.MatchString(text) {
		return decimal.Zero, errors.New("invalid ledger amount")
	}
	return decimal.NewFromString(text)
}

// Transaction kinds (ADR-0017). `kind` classifies a row for both quantity
// reconstruction (positions = Σ amount per account/asset) and flow analytics.
// Only KindFlow is counted by spending / cash-flow / budget aggregates;
// KindOpeningBalance and KindAdjustment are quantity facts but not flow.
const (
	KindFlow           = "flow"
	KindTradeLeg       = "trade_leg"
	KindOpeningBalance = "opening_balance"
	KindAdjustment     = "adjustment"
)

func (t Transaction) NeedsReconciliationCategory() bool {
	return t.CategoryID == nil && t.Source == "system" &&
		(t.Kind == KindOpeningBalance || t.Kind == KindAdjustment)
}

// Transaction is a movement of `Amount` units of `AssetID` in or out of
// `AccountID`. Per ADR-0013, `Amount` is the quantity (positive = in,
// negative = out) and `AssetID` is the unit. For cash transactions
// `AssetID` equals the parent account's primary_quote_asset. For trades
// (issue #238), the cash leg and security leg each carry their own
// `AssetID` and a shared `TransferPairID`. `Kind` (ADR-0017) classifies
// the row; it defaults to KindFlow.
type Transaction struct {
	ID                   int64           `gorm:"primaryKey" json:"id"`
	UserID               int64           `gorm:"not null" json:"user_id"`
	AccountID            int64           `gorm:"not null" json:"account_id"`
	AssetID              int64           `gorm:"not null" json:"asset_id"`
	CategoryID           *int64          `json:"category_id,omitempty"`
	Kind                 string          `gorm:"not null;default:flow" json:"kind"`
	Amount               decimal.Decimal `gorm:"type:numeric(30,18);not null" json:"amount"`
	Description          *string         `json:"description,omitempty"`
	DescriptionClean     *string         `json:"description_clean,omitempty"`
	MerchantName         *string         `json:"merchant_name,omitempty"`
	TransactionDate      time.Time       `gorm:"type:date;not null" json:"transaction_date"`
	PostedDate           *time.Time      `gorm:"type:date" json:"posted_date,omitempty"`
	Source               string          `gorm:"not null" json:"source"`
	CategorizationMethod *string         `json:"categorization_method,omitempty"`
	CategorizationRuleID *int64          `json:"categorization_rule_id,omitempty"`
	TransferPairID       *int64          `json:"transfer_pair_id,omitempty"`
	Notes                *string         `json:"notes,omitempty"`
	// CausedByObservationID links an opening_balance/adjustment row to the
	// account_balance_observations row that caused it (ADR-0017 §
	// reconciliation; #370). It also marks investment activity absorbed into
	// the automatic opening tied to that observation (#901). Audit linkage
	// only — nil on ordinary flow rows and on legacy reconciling rows written
	// before this column existed.
	CausedByObservationID *int64 `json:"caused_by_observation_id,omitempty"`
	// AcknowledgedAt/AcknowledgedNote let a user mark an adjustment reviewed
	// (#370) without altering ledger fields. On an opening it means the owner
	// set the amount or date, and sync leaves the row alone (ADR 0042).
	AcknowledgedAt   *time.Time `json:"acknowledged_at,omitempty"`
	AcknowledgedNote *string    `json:"acknowledged_note,omitempty"`
	// HiddenAt (#465) marks a flow row the user excluded from spending, income,
	// budgets and merchant reports. The ledger/balances are unaffected.
	HiddenAt *time.Time `json:"hidden_at,omitempty"`
	// MerchantEditedAt (#569) pins a merchant name the user fixed by hand:
	// Plaid sync and rule renames keep it instead of overwriting it. Nil =
	// bank/rule-owned; clearing the merchant un-pins it.
	MerchantEditedAt *time.Time `json:"merchant_edited_at,omitempty"`
	// Pending (#513) is true while the bank hasn't posted the row yet (Plaid
	// `pending`). Bank-owned: sync overwrites it; the pending -> posted
	// adoption clears it on the same row, keeping the user's edits.
	Pending bool `gorm:"not null;default:false" json:"pending"`
	// Tags (#544) are user labels ("vacation", "reimbursable"). Metadata
	// only — never affects ledger, spending or budgets.
	Tags Tags `gorm:"type:text[];not null;default:'{}'" json:"tags"`
	// AutoTags is the subset added by rules or merchant history.
	AutoTags Tags `gorm:"type:text[];not null;default:'{}'" json:"-"`
	// TotalCost is what one single-sided inflow of units cost in total, in the
	// owner's primary currency (#1261). Nil means not filled: the cost comes
	// from the cash leg, the market close, or is unknown.
	TotalCost *decimal.Decimal `gorm:"type:numeric(30,18)" json:"total_cost,omitempty"`
	// TotalCostFillable is derived on read (#1261): true when this single-sided
	// income or employee-purchase inflow has no close in its pricing window, so
	// the owner can fill Total cost. Never persisted.
	TotalCostFillable bool `gorm:"-" json:"total_cost_fillable,omitempty"`
	// ImportJobID links a statement-imported row to the ingestion_jobs audit
	// row that created it, so the import can be undone as a unit.
	ImportJobID *int64 `json:"import_job_id,omitempty"`
	// LoanPaymentID points a row of a loan payment's ledger group at the
	// payment it belongs to, and LoanPaymentPart says which part it is
	// (#1247). A row added to the loan's principal by the statement (capitalized
	// interest or fees) may carry a part without a payment.
	LoanPaymentID   *int64  `json:"loan_payment_id,omitempty"`
	LoanPaymentPart *string `json:"loan_payment_part,omitempty"`
	// FixedAssetAccountID points a payment in the Fixed assets category at the
	// asset it bought (#1243). Nil is "not added here" (Other fixed assets).
	FixedAssetAccountID *int64 `json:"fixed_asset_account_id,omitempty"`
	// LoanNet is the net amount of the payment's whole group, set on the
	// receipt row when a loan account is read so import matching sees the
	// principal the group represents. Never stored.
	LoanNet decimal.NullDecimal `gorm:"-" json:"-"`
	// DeletedBy (#696) records who soft-deleted the row: DeletedByUser,
	// DeletedBySync, DeletedByImportUndo or DeletedByStatement. Nil on live rows.
	// Internal only.
	DeletedBy *string `json:"-"`
	// RestoredAfterUserDeleteAt (#696) is set when Plaid sync brings back a
	// row the user had deleted (the bank posted or re-sent it). Organize
	// asks about the row and the UI explains why it reappeared.
	RestoredAfterUserDeleteAt *time.Time     `json:"restored_after_user_delete_at,omitempty"`
	CreatedAt                 time.Time      `json:"created_at"`
	UpdatedAt                 time.Time      `json:"updated_at"`
	DeletedAt                 gorm.DeletedAt `gorm:"index" json:"-"`

	// Splits is populated by the repository on reads (#438); never persisted
	// through this struct. Empty = unsplit.
	Splits []TransactionSplit `gorm:"-" json:"splits,omitempty"`
	// SplitsNeedAttention (#445) is true when the splits no longer sum to the
	// amount (the bank revised it, e.g. Plaid pending -> posted). The splits
	// are kept for the user to re-save, but reporting falls back to the
	// parent row until then. Derived on read; never persisted.
	SplitsNeedAttention bool `gorm:"-" json:"splits_need_attention,omitempty"`
	// CSVDisplayName (#1117) is the readable name of an entry from a file or a
	// bank connection, kept in its own cache table. Derived on read; never
	// persisted and never used as a merchant, classification or matching field.
	// Organize and reports only join what they show by it.
	CSVDisplayName *string `gorm:"-" json:"csv_display_name,omitempty"`
	// PaidThrough is the payment app, marketplace or terminal between the owner
	// and the merchant, as the bank reports it. Derived on read; never persisted.
	PaidThrough *string `gorm:"-" json:"paid_through,omitempty"`

	Account      *Account     `gorm:"foreignKey:AccountID" json:"-"`
	Asset        *Asset       `gorm:"foreignKey:AssetID" json:"-"`
	Category     *Category    `gorm:"foreignKey:CategoryID" json:"-"`
	TransferPair *Transaction `gorm:"foreignKey:TransferPairID" json:"trade_partner,omitempty"`
}

// Who soft-deleted a transaction (#696).
const (
	DeletedByUser       = "user"
	DeletedBySync       = "sync"
	DeletedByImportUndo = "import_undo"
	// DeletedByStatement sets aside an adjustment that the owner confirmed in
	// a period that a statement now closes, or an entry that a card statement
	// does not list and the owner left out. It comes back with the statement's
	// import (ADR 0051, ADR 0052).
	DeletedByStatement = "statement"
)

func (Transaction) TableName() string { return "transactions" }

// CategorizationGuess is the categorization_method of a category nobody is sure
// of: the bank gave it with low confidence, or the owner had deleted the row.
const CategorizationGuess = "guess"

// CategorizationBank is the category the bank is sure of.
const CategorizationBank = "plaid_default"

// Unsettled reports whether the row still needs a category somebody is sure
// of. The owner leaving it without one settles it too.
func (t *Transaction) Unsettled() bool {
	if t.CategorizationMethod == nil {
		return t.CategoryID == nil
	}
	return *t.CategorizationMethod == CategorizationGuess
}
