package model

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Position is the current (account × asset) holding. Quantity is the fact;
// market value derives from quantity × the latest price for asset_id in the
// user's primary currency.
//
// CostBasis is the running average-cost basis in the user's primary
// currency. NULL when unknown (e.g. positions backfilled from holdings
// snapshots that didn't carry cost basis).
type Position struct {
	ID        int64            `gorm:"primaryKey" json:"id"`
	UserID    int64            `gorm:"not null" json:"user_id"`
	AccountID int64            `gorm:"not null" json:"account_id"`
	AssetID   int64            `gorm:"not null" json:"asset_id"`
	Quantity  decimal.Decimal  `gorm:"type:numeric(30,18);not null" json:"quantity"`
	CostBasis *decimal.Decimal `gorm:"type:numeric(30,18)" json:"cost_basis,omitempty"`
	UpdatedAt time.Time        `json:"updated_at"`
	DeletedAt gorm.DeletedAt   `gorm:"index" json:"-"`
	// BalanceUnconfirmed marks a current projection backed only by imported
	// activity whose starting or current balance was never confirmed.
	BalanceUnconfirmed bool `gorm:"->;-:migration" json:"-"`
	// UnitsDiffer marks a current projection where the bank last reported other
	// units than the ledger holds, so its cost may belong to those.
	UnitsDiffer bool `gorm:"->;-:migration" json:"-"`
	// Vesting split for valuation; the fields are projected at read time and
	// Quantity remains the reported total.
	VestingTracked         bool            `gorm:"->;-:migration" json:"-"`
	VestedQuantity         decimal.Decimal `gorm:"->;-:migration" json:"-"`
	UnvestedQuantity       decimal.Decimal `gorm:"->;-:migration" json:"-"`
	UnknownVestingQuantity decimal.Decimal `gorm:"->;-:migration" json:"-"`
	VestingState           string          `gorm:"->;-:migration" json:"-"`
	VestingReason          string          `gorm:"->;-:migration" json:"-"`
	// Mapped marks a total made of the current reports that map to the asset.
	Mapped bool `gorm:"->;-:migration" json:"-"`
	// AssetKind is projected with the holding so stock plan identity does not
	// turn cash or funds into unknown vesting units.
	AssetKind string `gorm:"->;-:migration" json:"-"`
}

// CountedQuantity is what valuation includes: vested units for a tracked
// vesting holding, otherwise the reported total.
func (p Position) CountedQuantity() decimal.Decimal {
	if p.VestingTracked {
		return p.VestedQuantity
	}
	return p.Quantity
}

// VestingPartial is true while some reported units lack a vesting state.
func (p Position) VestingPartial() bool {
	return p.VestingTracked && (p.UnknownVestingQuantity.IsPositive() ||
		p.VestingState == VestingPartial || p.VestingState == VestingUnknown)
}

func (Position) TableName() string { return "positions" }
