package model

import "time"

// Global AI use cases. They are fixed product surfaces, not user-created IDs.
const (
	AIUseCaseCategorization      = "categorization"
	AIUseCaseStatementExtraction = "statement_extraction"
	AIUseCasePersonalQA          = "personal_qa"
	AIUseCaseHouseholdQA         = "household_qa"
)

// AIUseCases is the fixed display and validation order.
var AIUseCases = []string{
	AIUseCaseCategorization,
	AIUseCaseStatementExtraction,
	AIUseCasePersonalQA,
	AIUseCaseHouseholdQA,
}

// AIConnection is one administrator-managed provider connection. It has no
// user or household owner: every signed-in user shares the same target.
type AIConnection struct {
	ID        int64     `gorm:"primaryKey"`
	Name      string    `gorm:"not null"`
	Protocol  string    `gorm:"not null"` // openai | claude | ollama
	Endpoint  string    `gorm:"not null"`
	TokenEnc  []byte    `gorm:"column:token_enc"`
	CreatedAt time.Time `gorm:"not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

func (AIConnection) TableName() string { return "ai_connections" }

// AIUseCaseConfig selects a connection and optional model/thinking depth for
// one use case. A nil ConnectionID means the use case is off.
type AIUseCaseConfig struct {
	Key          string  `gorm:"primaryKey"`
	ConnectionID *int64  `gorm:"column:connection_id"`
	Model        string  `gorm:"not null;default:''"`
	Effort       *string `gorm:"column:effort"`
	// ActiveSince is when automatic classification was switched on; only
	// transactions added after it are classified without being asked.
	ActiveSince *time.Time `gorm:"column:active_since"`
	UpdatedAt   time.Time  `gorm:"not null"`
}

func (AIUseCaseConfig) TableName() string { return "ai_use_cases" }
