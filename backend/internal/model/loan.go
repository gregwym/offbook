package model

import (
	"database/sql/driver"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

// LoanJobIDs lists every import whose statement lists this payment. A payment
// two statements both print stays until the last of them is undone.
type LoanJobIDs []int64

func (a LoanJobIDs) Value() (driver.Value, error) {
	if a == nil {
		return "{}", nil
	}
	return pq.Int64Array(a).Value()
}

func (a *LoanJobIDs) Scan(src any) error {
	var ids pq.Int64Array
	if err := ids.Scan(src); err != nil {
		return err
	}
	*a = LoanJobIDs(ids)
	if *a == nil {
		*a = LoanJobIDs{}
	}
	return nil
}

// Parts of a loan payment carried by ledger rows (#1247). The receipt is the
// payment the lender received; interest, escrow and fees are what it was used
// for. What is left is the principal.
const (
	LoanPartReceipt  = "receipt"
	LoanPartInterest = "interest"
	LoanPartEscrow   = "escrow"
	LoanPartFees     = "fees"
)

// Where a row of loan terms came from. A corrected row is a statement's row
// the owner changed: it still prints the terms in force now and their due day,
// but its values are the owner's.
const (
	LoanTermStatement = "statement"
	LoanTermCorrected = "corrected"
	LoanTermManual    = "manual"
)

// LoanTerm is one dated row of loan terms, from a statement or entered by
// hand. Every field except the effective day may be empty. Terms on any day
// take the latest non-empty value per field with an effective day on or before
// that day; the owner's row wins over a statement's on the same day.
type LoanTerm struct {
	ID                   int64            `gorm:"primaryKey" json:"id"`
	UserID               int64            `gorm:"not null" json:"user_id"`
	AccountID            int64            `gorm:"not null" json:"account_id"`
	EffectiveOn          time.Time        `gorm:"type:date;not null" json:"effective_on"`
	Rate                 *decimal.Decimal `gorm:"type:numeric(18,8)" json:"rate,omitempty"`
	RateType             *string          `json:"rate_type,omitempty"`
	RateChangesOn        *time.Time       `gorm:"type:date" json:"rate_changes_on,omitempty"`
	PrincipalAndInterest *decimal.Decimal `gorm:"type:numeric(30,18)" json:"principal_and_interest,omitempty"`
	Escrow               *decimal.Decimal `gorm:"type:numeric(30,18)" json:"escrow,omitempty"`
	MaturesOn            *time.Time       `gorm:"type:date" json:"matures_on,omitempty"`
	InterestOnlyUntil    *time.Time       `gorm:"type:date" json:"interest_only_until,omitempty"`
	OpenedOn             *time.Time       `gorm:"type:date" json:"opened_on,omitempty"`
	OriginalAmount       *decimal.Decimal `gorm:"type:numeric(30,18)" json:"original_amount,omitempty"`
	CreditLimit          *decimal.Decimal `gorm:"type:numeric(30,18)" json:"credit_limit,omitempty"`
	EscrowBalance        *decimal.Decimal `gorm:"type:numeric(30,18)" json:"escrow_balance,omitempty"`
	Source               string           `gorm:"not null" json:"source"`
	ImportJobID          *int64           `json:"import_job_id,omitempty"`
	CreatedAt            time.Time        `json:"created_at"`
	UpdatedAt            time.Time        `json:"updated_at"`
}

func (LoanTerm) TableName() string { return "loan_terms" }

// Printed reports whether a statement printed this row, corrected or not.
func (t LoanTerm) Printed() bool { return t.Source != LoanTermManual }

// ByOwner reports whether the owner entered or corrected this row's values.
func (t LoanTerm) ByOwner() bool { return t.Source != LoanTermStatement }

// LoanPayment is one payment a lender received and how it was applied. A part
// the statement does not print is nil.
type LoanPayment struct {
	ID           int64            `gorm:"primaryKey" json:"id"`
	UserID       int64            `gorm:"not null" json:"user_id"`
	AccountID    int64            `gorm:"not null" json:"account_id"`
	PaymentDate  time.Time        `gorm:"type:date;not null" json:"payment_date"`
	Total        *decimal.Decimal `gorm:"type:numeric(30,18)" json:"total,omitempty"`
	Principal    *decimal.Decimal `gorm:"type:numeric(30,18)" json:"principal,omitempty"`
	Interest     *decimal.Decimal `gorm:"type:numeric(30,18)" json:"interest,omitempty"`
	Escrow       *decimal.Decimal `gorm:"type:numeric(30,18)" json:"escrow,omitempty"`
	Fees         *decimal.Decimal `gorm:"type:numeric(30,18)" json:"fees,omitempty"`
	Unapplied    *decimal.Decimal `gorm:"type:numeric(30,18)" json:"unapplied,omitempty"`
	Source       string           `gorm:"not null" json:"source"`
	ImportJobID  *int64           `json:"import_job_id,omitempty"`
	ImportJobIDs LoanJobIDs       `gorm:"column:import_job_ids;type:bigint[];not null" json:"-"`
	CreatedAt    time.Time        `json:"created_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

func (LoanPayment) TableName() string { return "loan_payments" }
