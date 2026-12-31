package repository

import (
	"context"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
)

// unmatchedTransferWindowDays is how far apart two opposite legs of the same
// transfer may be dated and still count as matching.
const unmatchedTransferWindowDays = 5

func (r *transactionRepo) ListUnmatchedTransfers(ctx context.Context, userID, accountID, assetID int64, after *time.Time, through time.Time) ([]model.Transaction, error) {
	var out []model.Transaction
	q := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Where(`user_id = ? AND account_id = ? AND asset_id = ? AND hidden_at IS NULL AND transfer_pair_id IS NULL
			AND category_id IN (SELECT id FROM categories WHERE txn_in_transfer_category(id))`, userID, accountID, assetID).
		Where("transaction_date <= ?", through.UTC().Format(time.DateOnly))
	if after != nil {
		q = q.Where("transaction_date > ?", after.UTC().Format(time.DateOnly))
	}
	err := q.Where(noMatchingTransferSQL("transactions"), unmatchedTransferWindowDays).
		Order("transaction_date ASC, id ASC").
		Find(&out).Error
	if err != nil {
		return nil, err
	}
	return out, nil
}

// noMatchingTransferSQL is the condition that a transfer row `alias` has no
// opposite, unpaired row in another shown account of the same person within
// unmatchedTransferWindowDays.
func noMatchingTransferSQL(alias string) string {
	return `NOT EXISTS (
			SELECT 1 FROM transactions other
			WHERE other.user_id = ` + alias + `.user_id
			  AND other.account_id <> ` + alias + `.account_id
			  AND other.asset_id = ` + alias + `.asset_id
			  AND other.amount = -` + alias + `.amount
			  AND other.transfer_pair_id IS NULL
			  AND other.deleted_at IS NULL
			  AND ` + Shown("other.account_id") + `
			  AND ABS(other.transaction_date - ` + alias + `.transaction_date) <= ?
		)`
}
