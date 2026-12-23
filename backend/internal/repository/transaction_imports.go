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

func (r *transactionRepo) SoftDeleteByImportJob(ctx context.Context, userID, jobID int64) (int64, error) {
	res := softDeleteWhere(r.db.WithContext(ctx), model.DeletedByImportUndo, "user_id = ? AND import_job_id = ?", userID, jobID)
	return res.RowsAffected, res.Error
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
	if err := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Select("import_job_id, COUNT(*) AS n").
		Where("user_id = ? AND import_job_id IN ?", userID, jobIDs).
		Where(`NOT EXISTS (SELECT FROM source_records s
        WHERE s.transaction_id=transactions.id AND s.current AND s.job_id IS DISTINCT FROM transactions.import_job_id)`).
		Group("import_job_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ImportJobID] = r.N
	}
	return out, nil
}
