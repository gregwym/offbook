// Package mcpscope defines what a limited assistant key may read: a book
// (Mine or Household) crossed with a data category. An empty scope list is full
// access, as every key had before scopes existed.
package mcpscope

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	Personal  = "personal"
	Household = "household"

	Totals        = "totals"
	Accounts      = "accounts"
	Spending      = "spending"
	Transactions  = "transactions"
	Investments   = "investments"
	Budgets       = "budgets"
	SourceRecords = "source_records"

	// Debug is the one scope of a key that reads and writes everything on this
	// Offbook, whoever it belongs to. Only an administrator can give it.
	Debug = "debug"

	// Always marks a view of catalogues and display settings that every key may read.
	Always = "always"
)

// ErrInvalid marks a request whose access is missing or names an unknown scope.
var ErrInvalid = errors.New("invalid key access")

var categoryOrder = []string{Totals, Accounts, Spending, Transactions, Investments, Budgets, SourceRecords}

var labels = map[string]string{
	Totals:        "Totals",
	Accounts:      "Accounts",
	Spending:      "Spending",
	Transactions:  "Transactions",
	Investments:   "Investments",
	Budgets:       "Budgets",
	SourceRecords: "Source records",
}

// Label is the category name people see in Settings.
func Label(category string) string {
	if l, ok := labels[category]; ok {
		return l
	}
	return category
}

// HouseholdCanGrant reports whether the category exists for the household book.
func HouseholdCanGrant(category string) bool {
	return slices.Contains(categoryOrder, category) && category != Transactions && category != SourceRecords
}

// Normalize keeps the valid scopes in display order without duplicates. An
// empty input stays empty (full access); the caller decides whether that is allowed.
func Normalize(raw []string) ([]string, error) {
	if slices.Equal(raw, []string{Debug}) {
		return raw, nil
	}
	allowed := map[string]bool{}
	for _, s := range raw {
		book, category, ok := strings.Cut(s, ":")
		if !ok || category == "" || strings.Contains(category, ":") {
			return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalid, s)
		}
		switch book {
		case Personal:
			if !slices.Contains(categoryOrder, category) {
				return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalid, s)
			}
		case Household:
			if !slices.Contains(categoryOrder, category) || !HouseholdCanGrant(category) {
				return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalid, s)
			}
		default:
			return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalid, s)
		}
		allowed[s] = true
	}
	if len(allowed) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(allowed))
	for _, book := range []string{Personal, Household} {
		for _, category := range categoryOrder {
			s := book + ":" + category
			if allowed[s] {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

// Access answers what one key may read. An empty scope list is full access.
type Access struct {
	full   bool
	debug  bool
	scopes map[string]bool
}

// New builds an access from stored scopes. Invalid scopes in storage are treated
// as absent, never as full access.
func New(scopes []string) Access {
	if len(scopes) == 0 {
		return Access{full: true}
	}
	if slices.Equal(scopes, []string{Debug}) {
		return Access{full: true, debug: true}
	}
	allow := make(map[string]bool, len(scopes))
	for _, s := range scopes {
		allow[s] = true
	}
	return Access{scopes: allow}
}

// Full reports whether the key may read and change everything of its user.
func (a Access) Full() bool { return a.full }

// Debug reports whether the key also reaches every other user and table.
func (a Access) Debug() bool { return a.debug }

// Can reports whether the key may read this category of this book.
func (a Access) Can(book, category string) bool {
	if a.full {
		return true
	}
	if category == Always {
		return true
	}
	return a.scopes[book+":"+category]
}
