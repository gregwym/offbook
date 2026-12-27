package repository

import "slices"

// Book is what one report or plan covers: a person's own finances, or the
// part a household shares. The same queries serve both. They differ only in
// the accounts they may read, whose currency they report in, and who owns the
// budgets and goals.
type Book struct {
	Plans PlanOwner
	// CurrencyOf is the user whose primary currency the reports use.
	CurrencyOf int64
	// Balances are the accounts whose value counts. Flows are the ones whose
	// transactions may be read too.
	Balances, Flows AccountSet
	// ReadOnly means the user may look at the plans but not change them.
	ReadOnly bool
	// Shared is true for a household book. Reports of a shared book carry
	// aggregates by category only: no counts, merchants, accounts, tags or
	// original-currency details.
	Shared bool
}

// PersonalBook covers everything one person owns and does not hide.
func PersonalBook(userID int64) Book {
	own := ShownAccounts(userID)
	return Book{Plans: UserOwner(userID), CurrencyOf: userID, Balances: own, Flows: own}
}

// NamesHoldings reports whether a report may name what the account holds. A
// member who shares only a balance shows its value, not its contents.
func (b Book) NamesHoldings(accountID int64) bool {
	return b.Flows.owner != 0 || slices.Contains(b.Flows.ids, accountID)
}

// AccountSet names accounts a query may read. The zero value names none.
//
// An owner can hide an account (ADR 0059). It then keeps syncing, but whatever
// a person or the AI reads must be as if it did not exist. So a read asks for
// ShownAccounts, and only what keeps the ledger right asks for
// AccountsWithHidden.
type AccountSet struct {
	owner      int64
	withHidden bool
	ids        []int64
}

// ShownAccounts is every account of one user that is not hidden.
func ShownAccounts(userID int64) AccountSet { return AccountSet{owner: userID} }

// AccountsWithHidden is every account of one user, hidden ones too. It is for
// syncing, importing, matching and other writes, and never for an answer.
func AccountsWithHidden(userID int64) AccountSet {
	return AccountSet{owner: userID, withHidden: true}
}

// Accounts is a fixed list of accounts, whoever owns them, hidden or not. Who
// names them has looked them up.
func Accounts(ids ...int64) AccountSet { return AccountSet{ids: ids} }

// Shown is the condition that a column names an account that is not hidden.
func Shown(accountColumn string) string {
	return accountColumn + " NOT IN (SELECT id FROM accounts WHERE NOT is_active)"
}

// where is the condition on a table's owner and account columns, with its
// argument.
func (s AccountSet) where(ownerColumn, accountColumn string) (string, any) {
	switch {
	case s.owner == 0:
		return accountColumn + " IN ?", s.ids
	case s.withHidden:
		return ownerColumn + " = ?", s.owner
	}
	return "(" + ownerColumn + " = ? AND " + Shown(accountColumn) + ")", s.owner
}
