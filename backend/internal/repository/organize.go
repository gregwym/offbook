package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// wholeFlows are posted, visible cash flows without split details, so one
// category says all about them.
func wholeFlows(q *gorm.DB) *gorm.DB {
	return q.Where("transactions.kind = ? AND NOT transactions.pending AND transactions.hidden_at IS NULL", model.KindFlow).
		Where("NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id)")
}

const unsettledCategory = "(transactions.categorization_method = '" + model.CategorizationGuess + "' OR transactions.category_id IS NULL AND transactions.categorization_method IS NULL)"

// unsettled are the flows nobody is sure about yet, the ones
// model.Transaction.Unsettled reports.
func unsettled(q *gorm.DB) *gorm.DB { return wholeFlows(q).Where(unsettledCategory) }

// notUncountedCategory is the condition that column is neither Transfer nor
// Investments (nor a direct subcategory of either). The uncorrelated subquery
// checks each category once, not each ledger row, like unmatched_transfers.go.
func notUncountedCategory(column string) string {
	return "(" + column + " IS NULL OR " + column + " NOT IN (SELECT id FROM categories WHERE txn_in_uncounted_category(id)))"
}

// notIncomeCategory is the condition that column is not Income or one of its
// direct subcategories.
func notIncomeCategory(column string) string {
	return "(" + column + " IS NULL OR " + column + " NOT IN (SELECT id FROM categories WHERE txn_in_income_category(id)))"
}

// ManualChoices are the categories a person picked in the given accounts.
// Trades file themselves, so a choice of Investments teaches nothing.
func ManualChoices(ctx context.Context, db *gorm.DB, accounts AccountSet) ([]model.Transaction, error) {
	where, arg := accounts.where("transactions.user_id", "transactions.account_id")
	var rows []model.Transaction
	err := wholeFlows(db.WithContext(ctx).Model(&model.Transaction{})).
		Where("("+notUncountedCategory("transactions.category_id")+
			" OR transactions.category_id IN (SELECT id FROM categories WHERE txn_in_transfer_category(id)))").
		Select("transactions.id, transactions.source, transactions.transaction_date, transactions.account_id, transactions.asset_id, transactions.amount, transactions.merchant_name, transactions.description_clean, transactions.category_id, transactions.tags, transactions.auto_tags").
		Joins("JOIN categories c ON c.id=transactions.category_id AND c.deleted_at IS NULL AND c.slug <> ?", model.ReconciliationCategorySlug).
		Where(where, arg).Where("transactions.categorization_method = 'manual'").
		Order("transactions.id").Find(&rows).Error
	return rows, err
}

// SplitTransactionIDs reports which of the user's rows carry split details.
func SplitTransactionIDs(ctx context.Context, db *gorm.DB, uid int64) (map[int64]bool, error) {
	var ids []int64
	err := db.WithContext(ctx).Model(&model.TransactionSplit{}).
		Where("user_id = ?", uid).Distinct().Pluck("transaction_id", &ids).Error
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}
