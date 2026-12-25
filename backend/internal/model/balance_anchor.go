package model

import (
	"time"

	"github.com/shopspring/decimal"
)

// BalanceAnchor is what an account held at the bank's or the owner's first
// report, noted before a statement moves the opening that report led to
// (ADR 0051). Starts is the day of that opening.
type BalanceAnchor struct {
	ID            int64 `gorm:"primaryKey"`
	UserID        int64
	AccountID     int64
	AssetID       int64
	ObservationID int64
	Day           time.Time       `gorm:"type:date"`
	Quantity      decimal.Decimal `gorm:"type:numeric(30,18)"`
	Starts        time.Time       `gorm:"type:date"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (BalanceAnchor) TableName() string { return "balance_anchors" }
