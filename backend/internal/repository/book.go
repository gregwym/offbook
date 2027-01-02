package repository

import (
	"slices"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Book is what one report or plan covers: a person's own finances, or the
// part a household shares. The same queries serve both. They differ only in
// the accounts they may read, whose currency they report in, and who owns the
// budgets and goals.
type Book struct {
	Plans PlanOwner
	// CurrencyOf is the user whose primary currency the reports use.
	CurrencyOf int64
	// Balances are the accounts that count in reports and plans. Every sum over
	// them may be shown, by category, merchant, account or holding.
	// Listed are the ones among them whose single transactions may be shown:
	// the reader's own, and those another member shares as fully visible.
	Balances, Listed AccountSet
	// ReadOnly means the user may look at the plans but not change them.
	ReadOnly bool
	// Shared is true for a household book.
	Shared bool
	// ReaderID is the member reading a household book. Their own transactions
	// keep their own fixed asset links; another member's unshared links hide.
	ReaderID int64
}

// PersonalBook covers everything one person owns and does not hide.
func PersonalBook(userID int64) Book {
	own := ShownAccounts(userID)
	return Book{Plans: UserOwner(userID), CurrencyOf: userID, Balances: own, Listed: own, ReaderID: userID}
}

// Counts reports whether the account's numbers count in the book.
func (b Book) Counts(accountID int64) bool {
	return b.Balances.owner != 0 || slices.Contains(b.Balances.ids, accountID)
}

// Lists reports whether the book may show the account's single transactions.
func (b Book) Lists(accountID int64) bool {
	return b.Listed.owner != 0 || slices.Contains(b.Listed.ids, accountID)
}

// ReportsOnlyAccounts are the shared accounts that count in the book's
// numbers but whose transactions may not be listed. It is empty for a personal
// book.
func (b Book) ReportsOnlyAccounts() AccountSet {
	if b.Balances.owner != 0 {
		return AccountSet{}
	}
	var ids []int64
	for _, id := range b.Balances.ids {
		if !slices.Contains(b.Listed.ids, id) {
			ids = append(ids, id)
		}
	}
	return AccountSet{ids: ids}
}

// HideUnlistedFixedAssets removes another member's payment's or split line's
// fixed asset link when the book does not list that asset account, so a
// household read never names or numbers their unshared asset. The reader's
// own rows, and every row of a personal book, keep their links.
func (b Book) HideUnlistedFixedAssets(rows []model.Transaction) {
	if !b.Shared {
		return
	}
	listed := func(id *int64) *int64 {
		if id == nil || b.Lists(*id) {
			return id
		}
		return nil
	}
	for i := range rows {
		// The reader's own rows keep their own asset links (personal behavior).
		if b.ReaderID != 0 && rows[i].UserID == b.ReaderID {
			continue
		}
		rows[i].FixedAssetAccountID = listed(rows[i].FixedAssetAccountID)
		for j := range rows[i].Splits {
			rows[i].Splits[j].FixedAssetAccountID = listed(rows[i].Splits[j].FixedAssetAccountID)
		}
	}
}

// ReportsOnlyCount is how many shared accounts are not listed. It is zero for
// a personal book.
func (b Book) ReportsOnlyCount() int {
	if b.Balances.owner != 0 {
		return 0
	}
	n := 0
	for _, id := range b.Balances.ids {
		if !slices.Contains(b.Listed.ids, id) {
			n++
		}
	}
	return n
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

// Empty reports whether the set names no accounts at all.
func (s AccountSet) Empty() bool { return s.owner == 0 && len(s.ids) == 0 }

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

// MayHide reports whether the set can name an account that is hidden.
func (s AccountSet) MayHide() bool { return s.owner == 0 || s.withHidden }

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
