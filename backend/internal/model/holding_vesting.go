package model

import (
	"time"

	"github.com/shopspring/decimal"
)

const (
	VestingComplete = "complete"
	VestingPartial  = "partial"
	VestingUnknown  = "unknown"
	// VestingSourceStatement marks the vested/unvested split read from an
	// equity plan Account Summary rather than from a bank's holdings report.
	VestingSourceStatement = "statement"
)

// HoldingVestingEvidence is one reported vesting split for an account's asset,
// kept by the day it was learned. It never rewrites positions or transactions.
type HoldingVestingEvidence struct {
	ID               int64            `gorm:"primaryKey" json:"id"`
	UserID           int64            `gorm:"not null" json:"user_id"`
	AccountID        int64            `gorm:"not null" json:"account_id"`
	AssetID          int64            `gorm:"not null" json:"asset_id"`
	AsOf             time.Time        `gorm:"not null" json:"as_of"`
	Source           string           `gorm:"not null" json:"source"`
	Quantity         *decimal.Decimal `gorm:"type:numeric(30,18)" json:"quantity,omitempty"`
	VestedQuantity   *decimal.Decimal `gorm:"type:numeric(30,18)" json:"vested_quantity,omitempty"`
	UnvestedQuantity *decimal.Decimal `gorm:"type:numeric(30,18)" json:"unvested_quantity,omitempty"`
	UnknownQuantity  *decimal.Decimal `gorm:"type:numeric(30,18)" json:"unknown_quantity,omitempty"`
	VestedValue      *decimal.Decimal `gorm:"type:numeric(30,18)" json:"vested_value,omitempty"`
	Currency         string           `gorm:"not null;default:''" json:"currency"`
	State            string           `gorm:"not null" json:"state"`
	Reason           string           `gorm:"not null;default:''" json:"reason"`
	StockPlan        bool             `gorm:"not null;default:false" json:"stock_plan"`
	CreatedAt        time.Time        `json:"created_at"`
}

func (HoldingVestingEvidence) TableName() string { return "holding_vesting_evidence" }

// HoldingVestingAccount remembers that an account belongs to a known equity
// plan provider or was reported as a stock plan, even without holdings today.
type HoldingVestingAccount struct {
	AccountID int64     `gorm:"primaryKey" json:"account_id"`
	UserID    int64     `gorm:"not null" json:"user_id"`
	StockPlan bool      `gorm:"not null;default:false" json:"stock_plan"`
	Source    string    `gorm:"not null" json:"source"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`
}

func (HoldingVestingAccount) TableName() string { return "holding_vesting_accounts" }
