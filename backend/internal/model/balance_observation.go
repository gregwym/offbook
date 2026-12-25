package model

import (
	"time"

	"github.com/shopspring/decimal"
)

// AccountBalanceObservation is an append-only record of what a sync source
// (Plaid, CSV, …) reported as the holding of AssetID in AccountID at AsOf
// (ADR-0017). It is the reconciliation input + audit trail, NOT the quantity
// source of truth. The first report may establish the opening. Later
// adjustments require the owner's confirmation (ADR-0023).
type AccountBalanceObservation struct {
	ReportKind       string          `json:"report_kind,omitempty"`
	CardResolution   *CardResolution `gorm:"type:jsonb;serializer:json" json:"-"`
	ID               int64           `gorm:"primaryKey" json:"id"`
	UserID           int64           `gorm:"not null" json:"user_id"`
	AccountID        int64           `gorm:"not null" json:"account_id"`
	AssetID          int64           `gorm:"not null" json:"asset_id"`
	ObservedQuantity decimal.Decimal `gorm:"type:numeric(30,18);not null" json:"observed_quantity"`
	AsOf             time.Time       `gorm:"not null" json:"as_of"`
	Source           string          `gorm:"not null" json:"source"`
	// ImportJobID is set when a statement import produced this observation, so
	// undoing the import removes it with the adjustment it caused (#483).
	ImportJobID *int64    `json:"import_job_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type CardResolution struct {
	Action          string          `json:"action,omitempty"` // only in older statements
	Excluded        []int64         `json:"excluded,omitempty"`
	Ledger          decimal.Decimal `json:"ledger"`
	PreviousOpening decimal.Decimal `json:"previous_opening"`
}

func (AccountBalanceObservation) TableName() string { return "account_balance_observations" }
