package plaid

import (
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
)

// MapAccountType collapses Plaid's (type, subtype) into the internal
// account_type enum allowed by the accounts table CHECK constraint:
// checking | savings | credit_card | loan | investment | crypto | cash | other.
//
// An investment HSA can hold securities, whereas a depository HSA holds cash.
func MapAccountType(plaidType, plaidSubtype string) string {
	t := strings.ToLower(strings.TrimSpace(plaidType))
	s := strings.ToLower(strings.TrimSpace(plaidSubtype))

	if s == "crypto exchange" {
		return "crypto"
	}
	if t == "investment" || t == "brokerage" {
		return "investment"
	}

	// Subtype is the more precise signal; check it first when present.
	switch s {
	case "checking", "cash management":
		return "checking"
	case "savings", "cd", "money market", "hsa", "prepaid":
		return "savings"
	case "credit card", "paypal":
		return "credit_card"
	}

	// Type-level fallbacks for subtypes we don't enumerate above.
	switch t {
	case "depository":
		return "checking" // safest depository default
	case "credit":
		return "credit_card"
	case "loan":
		return "loan"
	}
	return "other"
}

// TaxTreatmentForAccount maps the bank's account type and subtype to the
// after-tax treatment when it is clear (#1261). Nil means leave the default.
func TaxTreatmentForAccount(plaidType, plaidSubtype string) *string {
	if !model.IsPortfolioAccountType(MapAccountType(plaidType, plaidSubtype)) {
		return nil
	}
	s := strings.ToLower(strings.TrimSpace(plaidSubtype))
	switch {
	case strings.Contains(s, "roth"), s == "hsa", strings.Contains(s, "health savings"):
		return new(model.TaxTreatmentTaxFree)
	case strings.Contains(s, "401k"), strings.Contains(s, "401a"), strings.Contains(s, "403b"),
		strings.Contains(s, "457"), strings.Contains(s, "ira"), strings.Contains(s, "pension"),
		strings.Contains(s, "retirement"), strings.Contains(s, "profit sharing"),
		strings.Contains(s, "keogh"), strings.Contains(s, "sep "), s == "sep", strings.Contains(s, "sarsep"),
		strings.Contains(s, "simple"), strings.Contains(s, "defined benefit"):
		return new(model.TaxTreatmentTaxedOnWithdrawal)
	case s == "brokerage", s == "brokerage margin", s == "trust", s == "ugma", s == "utma",
		s == "crypto exchange", s == "stock plan", s == "employee stock purchase plan":
		return new(model.TaxTreatmentTaxable)
	}
	return nil
}
