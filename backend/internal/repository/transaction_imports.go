package repository

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/model"
)

func (r *transactionRepo) ImportJobAssetIDs(ctx context.Context, userID, jobID int64) ([]int64, error) {
	// Serialize undo with confirmation before listing rows. A statement
	// may report an asset without importing any transactions for it.
	var reported []model.AccountBalanceObservation
	if err := r.db.WithContext(ctx).Distinct("account_id", "asset_id").
		Where("user_id = ? AND import_job_id = ?", userID, jobID).
		Order("asset_id").Find(&reported).Error; err != nil {
		return nil, err
	}
	for _, o := range reported {
		if err := r.lockPosition(ctx, o.AccountID, o.AssetID); err != nil {
			return nil, err
		}
	}
	var ids []int64
	err := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Where("user_id = ? AND import_job_id = ?", userID, jobID).
		Distinct().
		Pluck("asset_id", &ids).Error
	return ids, err
}

func (r *transactionRepo) CountLiveByImportJobs(ctx context.Context, userID int64, jobIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(jobIDs))
	if len(jobIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ImportJobID int64
		N           int64
	}
	// total_of lists the entries a day-total record stands for. Expand those
	// lists once and anti-join them, instead of testing the jsonb array against
	// every candidate transaction; the correlated @> check scanned the user's
	// current source records for every row.
	if err := r.db.WithContext(ctx).Raw(`
		WITH total_refs AS (
			SELECT s.job_id, (e.value)::bigint AS transaction_id
			FROM source_records s
			CROSS JOIN LATERAL jsonb_array_elements_text(
				CASE WHEN jsonb_typeof(s.total_of) = 'array' THEN s.total_of ELSE '[]'::jsonb END
			) AS e(value)
			WHERE s.user_id = ? AND s.current AND s.total_of IS NOT NULL
		)
		SELECT transactions.import_job_id, COUNT(*) AS n
		FROM transactions
		WHERE transactions.user_id = ?
		  AND transactions.import_job_id IN ?
		  AND transactions.deleted_at IS NULL
		  AND NOT EXISTS (
			SELECT FROM source_records s
			WHERE s.transaction_id = transactions.id AND s.current
			  AND s.job_id IS DISTINCT FROM transactions.import_job_id
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM total_refs r
			WHERE r.transaction_id = transactions.id
			  AND r.job_id IS DISTINCT FROM transactions.import_job_id
		  )
		GROUP BY transactions.import_job_id
	`, userID, userID, jobIDs).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ImportJobID] = r.N
	}
	return out, nil
}
