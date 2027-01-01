package model

import (
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Account is a container of positions. Per ADR-0013, an account's value is
// derived from its positions × the latest prices in the user's primary
// currency — never read from a stored balance column. AccountType is a
// display hint (which UI to render), not a data-shape switch.
type Account struct {
	ID              int64  `gorm:"primaryKey" json:"id"`
	UserID          int64  `gorm:"not null" json:"user_id"`
	Name            string `gorm:"not null" json:"name"`
	InstitutionSlug string `gorm:"not null" json:"institution_slug"`
	AccountType     string `gorm:"not null" json:"account_type"`
	// Currency is derived, not stored (#284). The single source of truth is
	// PrimaryQuoteAssetID; for a fiat asset assets.symbol IS the currency
	// code. gorm:"-" keeps it out of reads/writes; the service hydrates it
	// from the asset on read, and Create/Update set it from the request.
	Currency            string  `gorm:"-" json:"currency"`
	PrimaryQuoteAssetID int64   `gorm:"column:primary_quote_asset_id;not null" json:"primary_quote_asset_id"`
	LastFour            *string `json:"last_four,omitempty"`
	PlaidAccountID      *string `gorm:"column:plaid_account_id" json:"plaid_account_id,omitempty"`
	PlaidItemID         *string `gorm:"column:plaid_item_id" json:"plaid_item_id,omitempty"`
	PlaidPersistentID   *string `gorm:"column:plaid_persistent_id" json:"-"`
	IsActive            bool    `gorm:"not null;default:true" json:"is_active"`
	// TaxTreatment is how the after-tax net worth estimate treats this
	// account (#1261): taxable (nil/default), taxed_on_withdrawal or tax_free.
	TaxTreatment *string `gorm:"column:tax_treatment" json:"tax_treatment,omitempty"`
	// Unsecured marks a loan with no fixed asset behind it, such as a student
	// loan. Principal paid on it is debt repaid; on any other loan it is money
	// into a fixed asset (#1243).
	Unsecured bool `gorm:"not null" json:"unsecured"`
	// FixedAssetAccountID points a loan at the fixed asset it paid for (#1243).
	// Only loans may set it, and only to the same owner's fixed_asset account.
	FixedAssetAccountID *int64         `gorm:"column:fixed_asset_account_id" json:"fixed_asset_account_id,omitempty"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
	DeletedAt           gorm.DeletedAt `gorm:"index" json:"-"`
}

// AccountTypes are the kinds of account, as in the CHECK constraint on the
// table. Every account is a bag of positions (ADR-0013); the type picks the
// screens and what IsPortfolioAccountType allows.
var AccountTypes = []string{"checking", "savings", "credit_card", "loan", "investment", "crypto", "cash", "other", "fixed_asset"}

// IsPortfolioAccountType reports whether an account holds securities and
// takes trades next to its cash.
func IsPortfolioAccountType(accountType string) bool {
	return accountType == "investment" || accountType == "crypto"
}

// IsLiabilityAccountType reports whether an account holds money owed. Its
// balance is negative here, while banks report it as a positive amount.
func IsLiabilityAccountType(accountType string) bool {
	return accountType == "credit_card" || accountType == "loan"
}

// IsBankAccountType reports whether a bank reports transactions for an account
// of this type.
func IsBankAccountType(accountType string) bool {
	return accountType == "checking" || accountType == "savings" || IsLiabilityAccountType(accountType)
}

// UnsecuredLoan is the default of Unsecured for a new loan, from the words of
// its name, lender and bank kind.
func UnsecuredLoan(accountType string, words ...string) bool {
	text := strings.ToLower(strings.Join(words, " "))
	has := func(list ...string) bool {
		return slices.ContainsFunc(list, func(w string) bool { return strings.Contains(text, w) })
	}
	return accountType == "loan" && has("student", "tuition", "education loan", "personal loan") &&
		!has("mortgage", "home", "heloc", "housing", "real estate")
}

func (Account) TableName() string { return "accounts" }

// Account tax treatments for after-tax net worth (#1261).
const (
	TaxTreatmentTaxable           = "taxable"
	TaxTreatmentTaxedOnWithdrawal = "taxed_on_withdrawal"
	TaxTreatmentTaxFree           = "tax_free"
)

// EffectiveTaxTreatment is the stored treatment or taxable when unset.
func (a Account) EffectiveTaxTreatment() string {
	if a.TaxTreatment == nil || *a.TaxTreatment == "" {
		return TaxTreatmentTaxable
	}
	return *a.TaxTreatment
}

// ValidTaxTreatment reports whether s names one of the three treatments.
func ValidTaxTreatment(s string) bool {
	switch s {
	case TaxTreatmentTaxable, TaxTreatmentTaxedOnWithdrawal, TaxTreatmentTaxFree:
		return true
	}
	return false
}
