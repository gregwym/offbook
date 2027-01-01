package model

import "time"

// SavedReport is one named Reports view belonging to its owner in one book.
// Rows are added, renamed and deleted one by one so two devices adding a view
// at the same time both keep theirs. It holds view settings only, never a
// report result or amount.
type SavedReport struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	UserID    int64     `gorm:"not null" json:"-"`
	Scope     string    `gorm:"not null" json:"scope"`
	Name      string    `gorm:"not null" json:"name"`
	Query     string    `gorm:"not null" json:"query"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (SavedReport) TableName() string { return "saved_reports" }
