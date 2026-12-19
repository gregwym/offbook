package model

import "time"

// ClassificationWorkItem is one committed ledger row waiting for automatic
// classification. A later commit for the same row upserts its snapshot and
// resets it to pending, so a stale response can never apply over the new
// version. Rows are deleted once processed or resolved locally.
type ClassificationWorkItem struct {
	ID                   int64     `gorm:"primaryKey"`
	UserID               int64     `gorm:"not null"`
	Kind                 string    `gorm:"not null;default:auto"`
	AccountID            int64     `gorm:"not null"`
	TransactionID        int64     `gorm:"not null"`
	TransactionUpdatedAt time.Time `gorm:"not null"`
	State                string    `gorm:"not null;default:pending"`
	JobID                *int64
	TaskID               *string
	AvailableAt          time.Time `gorm:"not null"`
	LockedUntil          *time.Time
	Attempts             int `gorm:"not null;default:0"`
	Guidance             *string
	GuidanceDigest       *string
	LastError            *string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (ClassificationWorkItem) TableName() string { return "classification_work_items" }

// ClassificationBudgetDay is the instance-wide actual request counter for one
// UTC day. Updates are atomic conditional increments; it is never reset by a
// process restart.
type ClassificationBudgetDay struct {
	Day       time.Time `gorm:"primaryKey;type:date"`
	Calls     int       `gorm:"not null;default:0"`
	UpdatedAt time.Time
}

func (ClassificationBudgetDay) TableName() string { return "classification_budget_days" }
