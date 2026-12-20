package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// unmatchedTransferWindowDays is how far apart two opposite legs of the same
// transfer may be dated and still count as matching.
const unmatchedTransferWindowDays = 5

func (r *transactionRepo) UnlinkTransferPair(ctx context.Context, userID, transactionID int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var t model.Transaction
		if err := tx.Where("user_id = ?", userID).First(&t, transactionID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if !t.IsTransfer || t.TransferPairID == nil {
			return ErrNotFound
		}
		clearLink := func(id, partner int64) *gorm.DB {
			return tx.Model(&model.Transaction{}).
				Where("user_id = ? AND id = ? AND kind = ? AND is_transfer AND transfer_pair_id = ?", userID, id, model.KindFlow, partner).
				Updates(map[string]any{"is_transfer": false, "transfer_pair_id": nil})
		}
		result := clearLink(t.ID, *t.TransferPairID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrNotFound
		}
		// An older one-sided reference can point into another valid pair.
		// Only release a live partner that still points back to this row.
		return clearLink(*t.TransferPairID, t.ID).Error
	})
}

func (r *transactionRepo) ListUnmatchedTransfers(ctx context.Context, userID, accountID int64, after *time.Time, through time.Time) ([]model.Transaction, error) {
	var out []model.Transaction
	q := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Where(`user_id = ? AND account_id = ? AND hidden_at IS NULL AND transfer_pair_id IS NULL
			AND txn_in_transfer_category(category_id)`, userID, accountID).
		Where("transaction_date <= ?", through.UTC().Format(time.DateOnly))
	if after != nil {
		q = q.Where("transaction_date > ?", after.UTC().Format(time.DateOnly))
	}
	err := q.Where(`NOT EXISTS (
			SELECT 1 FROM transactions other
			WHERE other.user_id = transactions.user_id
			  AND other.account_id <> transactions.account_id
			  AND other.asset_id = transactions.asset_id
			  AND other.amount = -transactions.amount
			  AND other.transfer_pair_id IS NULL
			  AND other.deleted_at IS NULL
			  AND ABS(other.transaction_date - transactions.transaction_date) <= ?
		)`, unmatchedTransferWindowDays).
		Order("transaction_date ASC, id ASC").
		Find(&out).Error
	if err != nil {
		return nil, err
	}
	return out, nil
}
