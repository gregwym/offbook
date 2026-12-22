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
}

// PersonalBook covers everything one person owns.
func PersonalBook(userID int64) Book {
	own := AccountsOf(userID)
	return Book{Plans: UserOwner(userID), CurrencyOf: userID, Balances: own, Flows: own}
}

// NamesHoldings reports whether a report may name what the account holds. A
// member who shares only a balance shows its value, not its contents.
func (b Book) NamesHoldings(accountID int64) bool {
	return b.Flows.owner != 0 || slices.Contains(b.Flows.ids, accountID)
}

// AccountSet names accounts a query may read. The zero value names none.
type AccountSet struct {
	owner int64
	ids   []int64
}

// AccountsOf is every account of one user.
func AccountsOf(userID int64) AccountSet { return AccountSet{owner: userID} }

// Accounts is a fixed list of accounts, whoever owns them.
func Accounts(ids ...int64) AccountSet { return AccountSet{ids: ids} }

// where is the condition on a table's owner and account columns, with its
// argument.
func (s AccountSet) where(ownerColumn, accountColumn string) (string, any) {
	if s.owner != 0 {
		return ownerColumn + " = ?", s.owner
	}
	return accountColumn + " IN ?", s.ids
}
