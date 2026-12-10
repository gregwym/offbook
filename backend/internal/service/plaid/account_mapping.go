package plaid

import "strings"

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

// IsLiabilityAccountType reports whether an internal account_type represents
// a liability (amount owed) rather than an asset (amount held). Plaid's
// balances.current for credit/loan accounts is a positive "amount owed"
// figure — the opposite sign convention from positions.quantity, which must
// be negative for a liability so Σ(quantity × price) reduces net worth
// instead of inflating it (#369).
func IsLiabilityAccountType(accountType string) bool {
	switch accountType {
	case "credit_card", "loan":
		return true
	default:
		return false
	}
}

func hasHoldings(accountType string) bool {
	return accountType == "investment" || accountType == "crypto"
}
