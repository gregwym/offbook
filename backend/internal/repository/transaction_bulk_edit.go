package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// BulkEdit is exactly one bulk action (#567): set or clear the category, or
// set the hidden state.
type BulkEdit struct {
	CategoryID    *int64
	ClearCategory bool
	Hidden        *bool
	// Follow changes what goes with the edit, in the same receipt.
	Follow func(tx *gorm.DB) error
}

// BulkEdited says what a bulk edit did. ReceiptID undoes it and is zero when
// nothing changed.
type BulkEdited struct {
	ReceiptID    int64
	Updated      int
	SkippedSplit int
}

func (r *transactionRepo) BulkEdit(ctx context.Context, userID int64, ids []int64, edit BulkEdit) (BulkEdited, error) {
	var out BulkEdited
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		receipt := model.ChangeReceipt{UserID: userID, Origin: model.OriginBulkEdit}
		if err := OpenReceipt(ctx, tx, &receipt); err != nil {
			return err
		}
		rows := tx.Model(&model.Transaction{}).
			Where("user_id = ? AND id IN ? AND kind = ?", userID, ids, model.KindFlow)
		set := map[string]any{"updated_at": gorm.Expr("now()")}
		if edit.Hidden != nil {
			rows = rows.Where("(hidden_at IS NULL) = ?", *edit.Hidden)
			set["hidden_at"] = nil
			if *edit.Hidden {
				set["hidden_at"] = gorm.Expr("now()")
			}
		} else {
			// The category of a split entry is on its lines.
			const split = "EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id)"
			var skipped int64
			if err := rows.Session(&gorm.Session{}).Where(split).Count(&skipped).Error; err != nil {
				return err
			}
			out.SkippedSplit = int(skipped)
			rows = rows.Where("NOT "+split).
				Where("(category_id IS DISTINCT FROM ? OR categorization_method IS DISTINCT FROM 'manual')", edit.CategoryID)
			set["category_id"], set["categorization_method"], set["categorization_rule_id"] = edit.CategoryID, "manual", nil
			// A bulk category change starts with no asset picked (#1243).
			set["fixed_asset_account_id"] = nil
		}
		if err := rows.Updates(set).Error; err != nil {
			return err
		}
		if edit.Follow != nil {
			if err := edit.Follow(tx); err != nil {
				return err
			}
		}
		var err error
		out.Updated, err = CloseReceipt(ctx, tx, &receipt)
		out.ReceiptID = receipt.ID
		return err
	})
	return out, err
}
