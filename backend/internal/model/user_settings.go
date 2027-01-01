package model

import (
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"
)

// UserSettings holds one person's preferences. AI settings are instance-wide
// and live in AIConnection and AIUseCaseConfig.
type UserSettings struct {
	UserID int64 `gorm:"primaryKey" json:"user_id"`
	// ClassificationPreferences are the owner's own rules for categories, in
	// their words. Every classification request carries them.
	ClassificationPreferences string `gorm:"not null" json:"classification_preferences"`
	// LongTermTaxRate and ShortTermTaxRate are percentages (0–100) the owner
	// typed for the after-tax net worth estimate (#1261). Nil = not set.
	LongTermTaxRate  *decimal.Decimal `gorm:"column:long_term_tax_rate;type:numeric(9,4)" json:"long_term_tax_rate,omitempty"`
	ShortTermTaxRate *decimal.Decimal `gorm:"column:short_term_tax_rate;type:numeric(9,4)" json:"short_term_tax_rate,omitempty"`
	// NavOrderPersonal and NavOrderHousehold are the tab keys in the order
	// their owner chose, one per book. Null means the account never saved one.
	NavOrderPersonal  json.RawMessage `gorm:"column:nav_order_personal;type:jsonb" json:"-"`
	NavOrderHousehold json.RawMessage `gorm:"column:nav_order_household;type:jsonb" json:"-"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

func (UserSettings) TableName() string { return "user_settings" }
