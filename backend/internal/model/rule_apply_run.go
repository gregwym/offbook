package model

import (
	"time"

	"github.com/lib/pq"
)

// RuleApplyRun is one committed "Apply rules to existing transactions" run
// (#565). Its RuleApplyChange rows hold the prior state of every transaction
// the run changed, so the run can be undone. Append-only audit: never
// soft-deleted; UndoneAt marks a reverted run.
type RuleApplyRun struct {
	ID                 int64         `gorm:"primaryKey" json:"id"`
	UserID             int64         `gorm:"not null" json:"-"`
	Scope              string        `gorm:"not null" json:"scope"`
	RetainedCategories int           `gorm:"-" json:"retained_categories,omitempty"`
	CreatedCategories  pq.Int64Array `gorm:"type:bigint[];default:'{}'" json:"-"`
	RowsChanged        int           `gorm:"not null" json:"rows_changed"`
	CreatedAt          time.Time     `json:"created_at"`
	UndoneAt           *time.Time    `json:"undone_at,omitempty"`
	RowsRestored       *int          `json:"rows_restored,omitempty"`
	RowsKept           *int          `json:"rows_kept,omitempty"`
}

func (RuleApplyRun) TableName() string { return "rule_apply_runs" }

// RuleApplyChange is a transaction's state before a rule apply run changed
// it. AppliedUpdatedAt is the updated_at the run wrote; undo restores the row
// only while its updated_at still equals it.
type RuleApplyChange struct {
	ID                       int64      `gorm:"primaryKey" json:"id"`
	RunID                    int64      `gorm:"not null" json:"run_id"`
	TransactionID            int64      `gorm:"not null" json:"transaction_id"`
	PrevCategoryID           *int64     `json:"prev_category_id"`
	PrevCategorizationMethod *string    `json:"prev_categorization_method"`
	PrevCategorizationRuleID *int64     `json:"prev_categorization_rule_id"`
	PrevMerchantName         *string    `json:"prev_merchant_name"`
	PrevHiddenAt             *time.Time `json:"prev_hidden_at"`
	PrevReviewedAt           *time.Time `json:"prev_reviewed_at"`
	PrevTags                 Tags       `gorm:"type:text[];not null;default:'{}'" json:"prev_tags"`
	PrevAutoTags             Tags       `gorm:"type:text[];not null;default:'{}'" json:"prev_auto_tags"`
	AppliedUpdatedAt         time.Time  `gorm:"not null" json:"applied_updated_at"`
}

func (RuleApplyChange) TableName() string { return "rule_apply_changes" }

// ChangeFromTransaction snapshots the fields a rule apply can change.
func ChangeFromTransaction(t *Transaction) RuleApplyChange {
	tags := make(Tags, len(t.Tags))
	copy(tags, t.Tags)
	return RuleApplyChange{
		TransactionID:            t.ID,
		PrevCategoryID:           t.CategoryID,
		PrevCategorizationMethod: t.CategorizationMethod,
		PrevCategorizationRuleID: t.CategorizationRuleID,
		PrevMerchantName:         t.MerchantName,
		PrevHiddenAt:             t.HiddenAt,
		PrevReviewedAt:           t.ReviewedAt,
		PrevTags:                 tags,
		PrevAutoTags:             append(Tags{}, t.AutoTags...),
	}
}
