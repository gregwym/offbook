package model

import (
	"encoding/json"
	"time"
)

// SuggestionReview is where the weekly look for improvements stands for one
// user (ADR 0054). The suggestions themselves follow from the ledger.
type SuggestionReview struct {
	UserID    int64      `gorm:"primaryKey"`
	CheckedAt *time.Time `gorm:""`
	// Offered are the keys of the suggestions the last look came up with.
	Offered []string `gorm:"type:jsonb;serializer:json"`
	// Dismissed is how much spoke for each suggestion when the owner
	// dismissed it.
	Dismissed map[string]int `gorm:"type:jsonb;serializer:json"`
	// Overlaps is what the model said about the category list with the digest
	// Catalog.
	Overlaps json.RawMessage `gorm:"column:reviewed;type:jsonb;not null"`
	Catalog  string          `gorm:"not null"`
}

func (SuggestionReview) TableName() string { return "suggestion_reviews" }
