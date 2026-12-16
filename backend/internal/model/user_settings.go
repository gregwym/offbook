package model

import "time"

// UserSettings is per-user configuration for the AI advisor (and the
// scaffolding for any future per-user settings). One row per user; the
// settings service auto-creates the row on first read so handlers can
// treat absence as "all defaults" rather than handling a not-found path.
type UserSettings struct {
	UserID int64 `gorm:"primaryKey" json:"user_id"`
	// PreferredProvider is the API protocol the advisor speaks:
	// claude (Anthropic Messages) | ollama | openai (Chat Completions).
	PreferredProvider string `gorm:"column:preferred_provider;not null;default:claude" json:"preferred_provider"`
	// APIEndpoint is the protocol's endpoint/base URL (NULL → provider
	// default). APITokenEnc is the bearer token, encrypted at rest via the
	// SecretBox (NULL when the endpoint needs no token, e.g. local Ollama).
	APIEndpoint    *string `gorm:"column:api_endpoint" json:"api_endpoint,omitempty"`
	APITokenEnc    []byte  `gorm:"column:api_token_enc" json:"-"`
	PreferredModel *string `gorm:"column:preferred_model" json:"preferred_model,omitempty"`
	// AutoPriceRefresh is the ADR-0014 §3 opt-in: background price refresh
	// sends the user's held-symbol list upstream without a user action, so
	// it must be explicitly enabled. Default false.
	AutoPriceRefresh bool `gorm:"column:auto_price_refresh;not null;default:false" json:"auto_price_refresh"`
	// AutoCategorize is the ADR-0022 §8 opt-in: the daily AI categorization
	// batch pass sends uncategorized merchant strings to the user's configured
	// AI provider without a per-import click, so it must be explicitly
	// enabled. Default false, same shape as AutoPriceRefresh.
	CategorizeSince *time.Time `json:"-"`
	AutoCategorize  bool       `gorm:"column:auto_categorize;not null;default:false" json:"auto_categorize"`
	// ReasoningEffort is the thinking depth for AI categorization (#954):
	// none | low | medium | high. A model outside the capability table in
	// package categorization ignores it.
	ReasoningEffort string    `gorm:"column:reasoning_effort;not null;default:none" json:"reasoning_effort"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (UserSettings) TableName() string { return "user_settings" }
