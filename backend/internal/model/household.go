package model

import (
	"time"

	"gorm.io/gorm"
)

// Household roles. Only the owner can invite, remove, rename or dissolve.
const (
	RoleOwner       = "owner"
	RoleContributor = "contributor"
	RoleViewOnly    = "view_only"
)

// Account share visibility levels. Absence of an account_shares row = "private".
// VisibilityPrivate is an API-level value: sending it on PUT clears the share.
// It is never stored — the CHECK constraint only permits the other two.
// ReportsOnly counts the account in every household report; FullRead also
// lets the household read its transactions, merchants and holdings.
const (
	VisibilityPrivate     = "private"
	VisibilityReportsOnly = "reports_only"
	VisibilityFullRead    = "full_read"
)

type Household struct {
	ID   int64  `gorm:"primaryKey" json:"id"`
	Name string `gorm:"not null" json:"name"`
	// The household_members row with role='owner' is the ownership record.
	// uq_household_single_owner keeps it to one per household.
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Household) TableName() string { return "households" }

// HouseholdMember is one person in the household. Leaving deletes the row, and
// a person is in one household at most (ADR 0044).
type HouseholdMember struct {
	ID          int64     `gorm:"primaryKey" json:"id"`
	HouseholdID int64     `gorm:"not null" json:"household_id"`
	UserID      int64     `gorm:"not null" json:"user_id"`
	Role        string    `gorm:"not null" json:"role"`
	JoinedAt    time.Time `json:"joined_at"`
}

func (HouseholdMember) TableName() string { return "household_members" }

type HouseholdInvite struct {
	ID          int64      `gorm:"primaryKey" json:"id"`
	HouseholdID int64      `gorm:"not null" json:"household_id"`
	TokenHash   string     `gorm:"not null" json:"-"`
	Role        string     `gorm:"not null" json:"role"`
	CreatedBy   int64      `gorm:"not null" json:"created_by"`
	ExpiresAt   time.Time  `gorm:"not null" json:"expires_at"`
	AcceptedAt  *time.Time `json:"accepted_at,omitempty"`
	AcceptedBy  *int64     `json:"accepted_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (HouseholdInvite) TableName() string { return "household_invites" }

type AccountShare struct {
	ID          int64     `gorm:"primaryKey" json:"id"`
	AccountID   int64     `gorm:"not null" json:"account_id"`
	HouseholdID int64     `gorm:"not null" json:"household_id"`
	Visibility  string    `gorm:"not null" json:"visibility"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (AccountShare) TableName() string { return "account_shares" }

// Household-owned budgets and goals are no longer separate models: ADR-0018
// folded shared_budgets/shared_goals into the unified Budget / SavingsGoal
// tables, owned via HouseholdID. See repository.PlanOwner.
