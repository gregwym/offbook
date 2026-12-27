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
			AND txn_in_transfer_category(category_id)`, userID, accountID, assetID).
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
			  AND `+Shown("other.account_id")+`
			  AND ABS(other.transaction_date - transactions.transaction_date) <= ?
		)`, unmatchedTransferWindowDays).
		Order("transaction_date ASC, id ASC").
		Find(&out).Error
	if err != nil {
		return nil, err
	}
	return out, nil
}
