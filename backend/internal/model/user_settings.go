package model

import "time"

// UserSettings holds one person's preferences. AI settings are instance-wide
// and live in AIConnection and AIUseCaseConfig.
type UserSettings struct {
	UserID int64 `gorm:"primaryKey" json:"user_id"`
	// AutoPriceRefresh is the ADR-0014 §3 opt-in: a background price refresh
	// sends the held symbols upstream without a user action.
	AutoPriceRefresh bool      `gorm:"column:auto_price_refresh;not null;default:false" json:"auto_price_refresh"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (UserSettings) TableName() string { return "user_settings" }
