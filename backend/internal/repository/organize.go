package repository

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

func ordinaryFlows(q *gorm.DB) *gorm.DB {
	return q.Where("transactions.kind = ? AND NOT transactions.is_transfer AND transactions.transfer_pair_id IS NULL AND transactions.restored_after_user_delete_at IS NULL", model.KindFlow).
		Where("NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id)").
		Where("NOT transactions.pending AND transactions.hidden_at IS NULL AND NOT txn_is_proposed_transfer(transactions) AND NOT txn_in_transfer_category(transactions.category_id)")
}

func ManualChoices(ctx context.Context, db *gorm.DB, uid int64) ([]model.Transaction, error) {
	var rows []model.Transaction
	err := ordinaryFlows(db.WithContext(ctx).Model(&model.Transaction{})).
		Select("transactions.id, transactions.source, transactions.account_id, transactions.asset_id, transactions.amount, transactions.merchant_name, transactions.description_clean, transactions.category_id, transactions.tags, transactions.auto_tags").
		Joins("JOIN categories c ON c.id=transactions.category_id AND c.deleted_at IS NULL AND (c.user_id IS NULL OR c.user_id=?) AND c.slug <> ? AND c.slug <> 'transfer'", uid, model.ReconciliationCategorySlug).
		Where("transactions.user_id = ? AND transactions.categorization_method = 'manual'", uid).
		Order("transactions.id").Find(&rows).Error
	return rows, err
}

// SaveOrganization only changes metadata. An intervening edit, split or
// explicit review wins even when it lands while a batch is running.
func SaveOrganization(ctx context.Context, db *gorm.DB, t *model.Transaction, priorReview *time.Time) (bool, error) {
	result := ordinaryFlows(db.WithContext(ctx).Model(t)).
		Where("user_id=? AND updated_at=? AND reviewed_at IS NOT DISTINCT FROM ?", t.UserID, t.UpdatedAt, priorReview).
		Select("category_id", "categorization_method", "categorization_rule_id", "tags", "auto_tags", "reviewed_at", "updated_at").
		Updates(t)
	return result.RowsAffected == 1, result.Error
}
