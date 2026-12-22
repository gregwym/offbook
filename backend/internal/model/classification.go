package model

import "time"

const (
	ClassifyOwner = "owner"
	ClassifyAuto  = "auto"

	RunRunning = "running"
	RunPaused  = "paused"
	RunFailed  = "failed"
	RunDone    = "done"
)

// ClassificationRun is one pass that asks the model about transactions
// without an answer (ADR 0043). The owner has at most one until discarding
// it; new transactions start automatic ones.
type ClassificationRun struct {
	ID      int64  `gorm:"primaryKey" json:"id"`
	UserID  int64  `gorm:"not null" json:"-"`
	Trigger string `gorm:"not null" json:"-"`
	State   string `gorm:"not null" json:"state"`
	// Since is set when the owner asked again about every transaction.
	Since       *time.Time `json:"since,omitempty"`
	Prompt      string     `gorm:"not null" json:"prompt"`
	Total       int        `gorm:"not null" json:"total"`
	Remaining   int        `gorm:"not null" json:"remaining"`
	Failed      int        `gorm:"not null" json:"failed"`
	Calls       int        `gorm:"not null" json:"-"`
	ErrorCode   string     `gorm:"not null" json:"error_code,omitempty"`
	Suggestions *string    `gorm:"type:jsonb" json:"-"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func (ClassificationRun) TableName() string { return "classification_runs" }

// ClassificationAnswer is the model's saved suggestion for one question: an
// existing category, the name of a missing one, or neither with a reason.
type ClassificationAnswer struct {
	ID         int64     `gorm:"primaryKey"`
	UserID     int64     `gorm:"not null"`
	RunID      int64     `gorm:"not null"`
	Question   string    `gorm:"not null"`
	CategoryID *int64    `gorm:""`
	NewName    string    `gorm:"not null"`
	NewParent  string    `gorm:"not null"`
	Confidence float64   `gorm:"not null"`
	Reason     string    `gorm:"not null"`
	Unusable   bool      `gorm:"not null"`
	CreatedAt  time.Time `gorm:"not null"`
}

func (ClassificationAnswer) TableName() string { return "classification_answers" }
