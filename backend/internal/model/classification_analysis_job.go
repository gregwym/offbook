package model

import "time"

// ClassificationAnalysisJob is one user-confirmed manual Organize analysis
// run. Work items live in classification_work_items with kind='manual', so a
// page close, refresh, device switch or server restart continues from storage.
type ClassificationAnalysisJob struct {
	ID                   int64      `gorm:"primaryKey"`
	UserID               int64      `gorm:"not null"`
	State                string     `gorm:"not null;default:running"`
	Reanalyze            bool       `gorm:"not null;default:false"`
	Since                *time.Time `gorm:"type:timestamptz"`
	ClassificationPrompt string     `gorm:"not null;default:''"`
	AnalysisKey          string     `gorm:"not null"`
	TotalTasks           int        `gorm:"not null;default:0"`
	CompletedTasks       int        `gorm:"not null;default:0"`
	RemainingTasks       int        `gorm:"not null;default:0"`
	FailedTasks          int        `gorm:"not null;default:0"`
	Batches              int        `gorm:"not null;default:0"`
	SummaryState         string     `gorm:"not null;default:''"`
	SummaryResult        *string    `gorm:"type:jsonb"`
	SummaryError         *string
	LastError            *string
	LockedUntil          *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
	FinishedAt           *time.Time
}

func (ClassificationAnalysisJob) TableName() string { return "classification_analysis_jobs" }
