package model

import "time"

// SignupMode says who can create an account on this server.
const (
	SignupModeLocalMultiTenant = "local_multi_tenant"
	SignupModeInviteOnly       = "invite_only"
)

// ValidSignupMode reports whether mode is one of the sign-up modes.
func ValidSignupMode(mode string) bool {
	return mode == SignupModeLocalMultiTenant || mode == SignupModeInviteOnly
}

// InstanceConfig is a singleton (id=1) with the settings of the whole server.
// /setup/admin writes it; an administrator changes it in Settings.
type InstanceConfig struct {
	ID         int16  `gorm:"primaryKey" json:"id"`
	SignupMode string `gorm:"not null" json:"signup_mode"`
	// AutoPriceRefresh is the ADR 0014 §3 opt-in: a background price refresh
	// sends the symbols everyone holds upstream without a user action.
	AutoPriceRefresh bool      `gorm:"not null" json:"auto_price_refresh"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (InstanceConfig) TableName() string { return "instance_config" }
