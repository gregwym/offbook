package repository

import (
	"context"
	"encoding/json"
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

// The organizer also covers pending purchases and paired investment legs for
// explicit analysis (#977), plus unreviewed Transfer rows (#939). Daily,
// imports and learned choices keep using ordinaryFlows, so none of these rows
// leak into automatic processing.
func organizableFlows(q *gorm.DB) *gorm.DB {
	return q.Where("transactions.kind IN ? AND transactions.restored_after_user_delete_at IS NULL", []string{model.KindFlow, model.KindTradeLeg}).
		Where("NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id)").
		Where("transactions.hidden_at IS NULL").
		Where("(transactions.pending = FALSE OR (transactions.kind = ? AND transactions.category_id IS NULL AND transactions.categorization_method IS NULL))", model.KindFlow).
		Where("(NOT txn_in_transfer_category(transactions.category_id) OR transactions.reviewed_at IS NULL)")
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

// SaveOrganization only changes metadata. An intervening edit, split or
// explicit review wins even when it lands while a batch is running.
func SaveOrganization(ctx context.Context, db *gorm.DB, t *model.Transaction, priorReview *time.Time) (bool, error) {
	result := organizableFlows(db.WithContext(ctx).Model(t)).
		Where("user_id=? AND updated_at=? AND reviewed_at IS NOT DISTINCT FROM ? AND transactions.pending = ?", t.UserID, t.UpdatedAt, priorReview, t.Pending).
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
		Select("id,user_id,account_id,asset_id,category_id,kind,amount,description,description_clean,merchant_name,transaction_date,source,categorization_method,categorization_rule_id,is_transfer,transfer_pair_id,reviewed_at,hidden_at,pending,tags,auto_tags,restored_after_user_delete_at,created_at,updated_at").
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

// SaveReviewOnly saves the owner's review of one row the organizer does not
// analyze, with the category they chose if any. Tags, splits and pending state
// stay. The snapshot, state and unreviewed guards make a stale organizer
// return false.
func SaveReviewOnly(ctx context.Context, db *gorm.DB, t *model.Transaction, priorUpdatedAt time.Time) (bool, error) {
	result := db.WithContext(ctx).Model(&model.Transaction{}).
		Where("transactions.id = ? AND transactions.user_id = ? AND transactions.kind = ? AND transactions.reviewed_at IS NULL AND transactions.updated_at = ?",
			t.ID, t.UserID, model.KindFlow, priorUpdatedAt).
		Where("(transactions.pending OR transactions.hidden_at IS NOT NULL OR transactions.restored_after_user_delete_at IS NOT NULL OR transactions.source NOT IN ? OR EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id))",
			[]string{"plaid", "csv", "pdf", "photo", "manual"}).
		UpdateColumns(map[string]any{
			"category_id": t.CategoryID, "categorization_method": t.CategorizationMethod, "categorization_rule_id": t.CategorizationRuleID,
			"reviewed_at": t.ReviewedAt, "updated_at": t.UpdatedAt,
		})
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

// BankPostingEvidence records the first booked source observation while a
// Plaid bank entry was pending and the first booked observation after it
// posted. Only source revisions linked to the same owner, account and ledger
// transaction contribute; repeated sync sightings keep first_seen_at.
type BankPostingEvidence struct {
	FirstPending time.Time
	FirstPosted  time.Time
}

func PendingPostingEvidence(ctx context.Context, db *gorm.DB, uid int64, ids []int64) (map[int64]BankPostingEvidence, error) {
	out := map[int64]BankPostingEvidence{}
	if len(ids) == 0 {
		return out, nil
	}
	type row struct {
		TransactionID int64
		FirstSeenAt   time.Time
		Payload       string
	}
	var rows []row
	err := db.WithContext(ctx).Raw(`
 SELECT s.transaction_id, s.first_seen_at, p.value AS payload
 FROM plaid_source_rows s
 JOIN transactions t ON t.id = s.transaction_id AND t.user_id = s.user_id AND t.account_id = s.account_id
 JOIN pii_store p ON p.entity_type = 'plaid_source_row' AND p.entity_id = s.id AND p.field_name = 'payload'
 WHERE s.user_id = ? AND s.product = 'bank' AND s.transaction_id IN ?
   AND s.outcome = 'booked' AND s.event <> 'removed'
   AND s.reason NOT IN ('history_capture', 'cursor_already_advanced', 'duplicate_added')
 ORDER BY s.id`, uid, ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		var meta struct {
			Pending *bool `json:"pending"`
		}
		if json.Unmarshal([]byte(r.Payload), &meta) != nil || meta.Pending == nil {
			continue
		}
		ev := out[r.TransactionID]
		if *meta.Pending {
			if ev.FirstPending.IsZero() || r.FirstSeenAt.Before(ev.FirstPending) {
				ev.FirstPending = r.FirstSeenAt
			}
		} else if ev.FirstPosted.IsZero() || r.FirstSeenAt.Before(ev.FirstPosted) {
			ev.FirstPosted = r.FirstSeenAt
		}
		out[r.TransactionID] = ev
	}
	return out, nil
}

// OrganizerRetainedReview lists rows whose reviewed state was explicitly set
// by an applied organizer run while leaving their category and category
// method unchanged. Posting can advance updated_at after such a run, so this
// keeps the owner's explicit keep or review-only acknowledgement protected.
func OrganizerRetainedReview(ctx context.Context, db *gorm.DB, uid int64, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	var found []int64
	err := db.WithContext(ctx).Model(&model.RuleApplyChange{}).
		Joins("JOIN rule_apply_runs r ON r.id = rule_apply_changes.run_id").
		Joins("JOIN transactions t ON t.id = rule_apply_changes.transaction_id AND t.user_id = r.user_id").
		Where("r.user_id = ? AND r.scope = ? AND r.undone_at IS NULL", uid, CategorizationScopeOrganize).
		Where("rule_apply_changes.transaction_id IN ?", ids).
		Where("rule_apply_changes.prev_reviewed_at IS NULL").
		Where("t.category_id IS NOT NULL AND rule_apply_changes.prev_category_id IS NOT DISTINCT FROM t.category_id").
		Where("rule_apply_changes.prev_categorization_method IS NOT DISTINCT FROM t.categorization_method").
		Distinct().Pluck("rule_apply_changes.transaction_id", &found).Error
	if err != nil {
		return nil, err
	}
	for _, id := range found {
		out[id] = true
	}
	return out, nil
}
