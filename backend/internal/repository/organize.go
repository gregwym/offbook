package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// ordinaryFlows are posted, visible cash flows without split details, outside
// Transfer: only the Transfer category and hiding take a flow out of reports
// (#814).
func ordinaryFlows(q *gorm.DB) *gorm.DB {
	return q.Where("transactions.kind = ? AND transactions.restored_after_user_delete_at IS NULL", model.KindFlow).
		Where("NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id)").
		Where("NOT transactions.pending AND transactions.hidden_at IS NULL").
		Where("NOT txn_in_transfer_category(transactions.category_id)")
}

func ManualChoices(ctx context.Context, db *gorm.DB, uid int64) ([]model.Transaction, error) {
	var rows []model.Transaction
	err := ordinaryFlows(db.WithContext(ctx).Model(&model.Transaction{})).
		Select("transactions.id, transactions.source, transactions.transaction_date, transactions.account_id, transactions.asset_id, transactions.amount, transactions.merchant_name, transactions.description_clean, transactions.category_id, transactions.tags, transactions.auto_tags").
		Joins("JOIN categories c ON c.id=transactions.category_id AND c.deleted_at IS NULL AND c.slug <> ? AND c.slug <> 'transfer'", model.ReconciliationCategorySlug).
		Where("transactions.user_id = ? AND transactions.categorization_method = 'manual'", uid).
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
