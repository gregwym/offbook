package service

import (
	"context"
	"slices"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// FollowChoices files the other transactions of a merchant the way the owner
// just filed these ones. Every way to choose a category by hand ends here, in
// the same database transaction and receipt, so one undo takes all of it back.
// What the owner or a rule filed stays. It returns what it filed.
func FollowChoices(ctx context.Context, tx *gorm.DB, uid int64, ids []int64) ([]model.Transaction, error) {
	if tx == nil || len(ids) == 0 {
		return nil, nil
	}
	type name struct {
		asset int64
		debit bool
		text  string
	}
	of := func(t *model.Transaction) name {
		return name{t.AssetID, t.Amount.IsNegative(), categorization.NormalizeMerchantKey(t.MerchantName, t.DescriptionClean)}
	}
	var chosen []model.Transaction
	if err := tx.WithContext(ctx).Where("user_id = ? AND id IN ? AND category_id IS NOT NULL AND categorization_method = 'manual'", uid, ids).
		Find(&chosen).Error; err != nil {
		return nil, err
	}
	names := map[name]bool{}
	var assets []int64
	for i := range chosen {
		if n := of(&chosen[i]); n.text != "" {
			names[n] = true
			assets = append(assets, n.asset)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	slices.Sort(assets)
	rows, err := repository.RowsToFollow(ctx, tx, uid, slices.Compact(assets))
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(t model.Transaction) bool { return !names[of(&t)] })
	if len(rows) == 0 {
		return nil, nil
	}
	left := make([]int64, len(rows))
	for i := range rows {
		left[i] = rows[i].ID
	}
	bank, err := repository.BankCategories(ctx, tx, uid, left)
	if err != nil {
		return nil, err
	}
	filer, err := LoadFiler(ctx, tx, uid, repository.ShownAccounts(uid))
	if err != nil {
		return nil, err
	}
	var followed []model.Transaction
	byCategory := map[int64][]int64{}
	for _, t := range rows {
		f := filer.Decide(&t, bank[t.ID], filer.Rule(&t))
		if f.Method != MethodHistory || !t.Unsettled() && value(t.CategoryID) == f.Category {
			continue
		}
		byCategory[f.Category] = append(byCategory[f.Category], t.ID)
		followed = append(followed, t)
	}
	for category, ids := range byCategory {
		if err := repository.FileRows(ctx, tx, uid, ids, category, MethodHistory); err != nil {
			return nil, err
		}
	}
	return followed, nil
}
