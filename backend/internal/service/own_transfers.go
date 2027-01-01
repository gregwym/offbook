package service

import (
	"cmp"
	"context"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// OwnTransfers finds the entries that the ledger proves to be money moved
// between two accounts of the owner: the opposite entry is there as well, and
// nothing says that either was for something else. Hidden accounts count as
// proof, so a transfer to one stays a transfer.
func (f *Filer) OwnTransfers(ctx context.Context, db *gorm.DB, uid int64) (map[int64]bool, error) {
	rows, err := repository.OppositeFlows(ctx, db, repository.AccountsWithHidden(uid))
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	bank, err := repository.BankCategories(ctx, db, uid, ids)
	if err != nil {
		return nil, err
	}
	type half struct {
		*model.Transaction
		moved bool
	}
	type sum struct {
		asset  int64
		amount string
	}
	arrived := map[sum][]half{}
	var left []half
	for i := range rows {
		t := &rows[i]
		moved, possible := f.moved(t, bank[t.ID])
		switch {
		case !possible:
		case t.Amount.IsNegative():
			left = append(left, half{t, moved})
		default:
			key := sum{t.AssetID, t.Amount.String()}
			arrived[key] = append(arrived[key], half{t, moved})
		}
	}
	type pair struct {
		out, in half
		apart   time.Duration
	}
	var pairs []pair
	for _, out := range left {
		for _, in := range arrived[sum{out.AssetID, out.Amount.Neg().String()}] {
			apart := in.TransactionDate.Sub(out.TransactionDate).Abs()
			if in.AccountID != out.AccountID && (in.moved || out.moved) && apart <= repository.TransferWindow {
				pairs = append(pairs, pair{out, in, apart})
			}
		}
	}
	// The closest days belong together, and every entry has one other half.
	slices.SortFunc(pairs, func(a, b pair) int {
		return cmp.Or(cmp.Compare(a.apart, b.apart), cmp.Compare(a.out.ID, b.out.ID), cmp.Compare(a.in.ID, b.in.ID))
	})
	found := map[int64]bool{}
	for _, p := range pairs {
		if !found[p.out.ID] && !found[p.in.ID] {
			found[p.out.ID], found[p.in.ID] = true, true
		}
	}
	return found, nil
}

// moved reports whether t is known to be money moved between accounts, and
// whether it can be at all.
func (f *Filer) moved(t *model.Transaction, bank repository.BankCategory) (moved, possible bool) {
	if method := value(t.CategorizationMethod); method != MethodBank && !t.Unsettled() {
		// The owner, a rule or a model said what it is.
		moved = f.transfer(value(t.CategoryID))
		return moved, moved
	}
	filing := f.Decide(t, bank, f.Rule(t))
	if filing.Category == 0 {
		return false, true
	}
	moved = f.transfer(filing.Category)
	return moved, moved
}

// transfer reports whether a category is Transfer or below it.
func (f *Filer) transfer(id int64) bool {
	c := f.categories[id]
	return c.Slug == model.TransferCategorySlug || c.ParentID != nil && f.categories[*c.ParentID].Slug == model.TransferCategorySlug
}

// BetweenOwnAccounts is the filing of an entry that OwnTransfers found.
func (f *Filer) BetweenOwnAccounts() Filing {
	return bankFiling(f.slugs[model.TransferCategorySlug], true)
}
