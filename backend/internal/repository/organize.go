package repository

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

func flows(q *gorm.DB) *gorm.DB {
	return q.Where("transactions.kind = ? AND transactions.restored_after_user_delete_at IS NULL", model.KindFlow).
		Where("NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id)").
		Where("NOT transactions.pending AND transactions.hidden_at IS NULL")
}

func ordinaryFlows(q *gorm.DB) *gorm.DB {
	// Same transfer rule as reports (#814): only the Transfer category and
	// hidden take a flow out. Confirm files both legs under Transfer, so the
	// pair link and is_transfer need no check of their own.
	return flows(q).Where("NOT txn_in_transfer_category(transactions.category_id)")
}

// The organizer also reviews unreviewed Transfer rows (#939). It keeps their
// category, so the daily pass and learned choices still leave them out.
func organizableFlows(q *gorm.DB) *gorm.DB {
	return flows(q).Where("(NOT txn_in_transfer_category(transactions.category_id) OR transactions.reviewed_at IS NULL)")
}

func ManualChoices(ctx context.Context, db *gorm.DB, uid int64) ([]model.Transaction, error) {
	var rows []model.Transaction
	err := ordinaryFlows(db.WithContext(ctx).Model(&model.Transaction{})).
		Select("transactions.id, transactions.source, transactions.transaction_date, transactions.account_id, transactions.asset_id, transactions.amount, transactions.merchant_name, transactions.description_clean, transactions.category_id, transactions.tags, transactions.auto_tags").
		Joins("JOIN categories c ON c.id=transactions.category_id AND c.deleted_at IS NULL AND (c.user_id IS NULL OR c.user_id=?) AND c.slug <> ? AND c.slug <> 'transfer'", uid, model.ReconciliationCategorySlug).
		Where("transactions.user_id = ? AND transactions.categorization_method = 'manual'", uid).
		Order("transactions.id").Find(&rows).Error
	return rows, err
}

// SaveOrganization only changes metadata. An intervening edit, split or
// explicit review wins even when it lands while a batch is running.
func SaveOrganization(ctx context.Context, db *gorm.DB, t *model.Transaction, priorReview *time.Time) (bool, error) {
	result := organizableFlows(db.WithContext(ctx).Model(t)).
		Where("user_id=? AND updated_at=? AND reviewed_at IS NOT DISTINCT FROM ?", t.UserID, t.UpdatedAt, priorReview).
		Select("category_id", "categorization_method", "categorization_rule_id", "tags", "auto_tags", "reviewed_at", "updated_at").
		Updates(t)
	return result.RowsAffected == 1, result.Error
}

// ReviewRows uses the same unfiltered inbox as the personal Transactions page.
// It loads the fields needed to group review-only rows without widening the
// organizer's normal query.
func ReviewRows(ctx context.Context, db *gorm.DB, uid int64) ([]model.Transaction, error) {
	var rows []model.Transaction
	repo := transactionRepo{db: db}
	err := repo.filtered(ctx, uid, TransactionFilter{Reviewed: new(false)}).
		Select("id,user_id,account_id,asset_id,category_id,kind,amount,description_clean,merchant_name,transaction_date,source,categorization_method,categorization_rule_id,is_transfer,transfer_pair_id,reviewed_at,hidden_at,pending,tags,auto_tags,restored_after_user_delete_at,created_at,updated_at").
		Order("id ASC").Find(&rows).Error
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

// SaveReviewOnly marks one review-only row reviewed without touching its
// category, ownership, tags, splits or pending state. The snapshot, state and
// unreviewed guards make a stale organizer return false.
func SaveReviewOnly(ctx context.Context, db *gorm.DB, t *model.Transaction, priorUpdatedAt time.Time) (bool, error) {
	result := db.WithContext(ctx).Model(&model.Transaction{}).
		Where("transactions.id = ? AND transactions.user_id = ? AND transactions.kind = ? AND transactions.reviewed_at IS NULL AND transactions.updated_at = ?",
			t.ID, t.UserID, model.KindFlow, priorUpdatedAt).
		Where("(transactions.pending OR transactions.hidden_at IS NOT NULL OR transactions.restored_after_user_delete_at IS NOT NULL OR transactions.source NOT IN ? OR EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id))",
			[]string{"plaid", "csv", "pdf", "photo", "manual"}).
		UpdateColumns(map[string]any{"reviewed_at": t.ReviewedAt, "updated_at": t.UpdatedAt})
	return result.RowsAffected == 1, result.Error
}

// ReviewOnlyAcknowledged lists rows an organizer run marked reviewed while
// they had no category or manual choice. Pending rows acknowledged this way
// keep the record after posting even though their updated_at changed; undoing
// the run removes it.
func ReviewOnlyAcknowledged(ctx context.Context, db *gorm.DB, uid int64) (map[int64]bool, error) {
	var ids []int64
	err := db.WithContext(ctx).Model(&model.RuleApplyChange{}).
		Joins("JOIN rule_apply_runs r ON r.id = rule_apply_changes.run_id").
		Where("r.user_id = ? AND r.scope = ? AND r.undone_at IS NULL", uid, CategorizationScopeOrganize).
		Where("rule_apply_changes.prev_reviewed_at IS NULL AND rule_apply_changes.prev_category_id IS NULL").
		Where("rule_apply_changes.prev_categorization_method IS NULL AND rule_apply_changes.prev_categorization_rule_id IS NULL").
		Distinct().Pluck("rule_apply_changes.transaction_id", &ids).Error
	out := map[int64]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

// An unchanged, reviewed category in an applied organization is settled for
// this row only. Undo or an intervening edit invalidates the snapshot.
func ReviewedInOrganization(ctx context.Context, db *gorm.DB, uid int64) (map[int64]bool, error) {
	var ids []int64
	err := db.WithContext(ctx).Model(&model.Transaction{}).
		Joins("JOIN rule_apply_changes c ON c.transaction_id=transactions.id AND c.applied_updated_at=transactions.updated_at").
		Joins("JOIN rule_apply_runs r ON r.id=c.run_id AND r.user_id=transactions.user_id").
		Where("transactions.user_id=? AND r.scope=? AND r.undone_at IS NULL", uid, CategorizationScopeOrganize).
		Where("c.prev_reviewed_at IS NULL AND transactions.reviewed_at IS NOT NULL AND c.prev_category_id=transactions.category_id").
		Where("c.prev_categorization_method IS NOT DISTINCT FROM transactions.categorization_method").
		Pluck("transactions.id", &ids).Error
	out := map[int64]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}
