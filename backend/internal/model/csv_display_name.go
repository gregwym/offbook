package model

import "time"

// CSVDisplayName is the separate, recomputable cache of readable names for
// entries with a bank's text, from a file or a connection (ADR 0058). It never
// changes the ledger row it describes.
type CSVDisplayName struct {
	ID            int64      `gorm:"primaryKey"`
	UserID        int64      `gorm:"not null"`
	TransactionID int64      `gorm:"not null"`
	InputKey      string     `gorm:"not null"`
	DisplayName   string     `gorm:"not null"`
	AIName        *string    `gorm:"column:ai_name"`
	Attempts      int        `gorm:"not null"`
	RetryAfter    *time.Time `gorm:"column:retry_after"`
	CreatedAt     time.Time  `gorm:"not null"`
	UpdatedAt     time.Time  `gorm:"not null"`
}

func (CSVDisplayName) TableName() string { return "csv_display_names" }

// CSVDisplayNameCall records one model request for the shared daily budget.
type CSVDisplayNameCall struct {
	ID       int64     `gorm:"primaryKey"`
	CalledAt time.Time `gorm:"not null"`
}

func (CSVDisplayNameCall) TableName() string { return "csv_display_name_calls" }
