package repository

import (
	"context"

	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

func (r *transactionRepo) ExistingExternalIDs(ctx context.Context, userID, accountID int64, externalIDs []string) (map[string]struct{}, error) {
	out := make(map[string]struct{})
	if len(externalIDs) == 0 {
		return out, nil
	}
	// GORM's soft-delete scope adds `deleted_at IS NULL`, matching the partial
	// index predicate — so this counts only live duplicates.
	var found []string
	if err := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Where("user_id = ? AND account_id = ? AND external_id IN ?", userID, accountID, externalIDs).
		Pluck("external_id", &found).Error; err != nil {
		return nil, err
	}
	for _, id := range found {
		out[id] = struct{}{}
	}
	return out, nil
}

func (r *transactionRepo) ImportBatch(ctx context.Context, txns []model.Transaction) (int64, error) {
	if len(txns) == 0 {
		return 0, nil
	}
	res := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "account_id"}, {Name: "external_id"}},
		TargetWhere: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "deleted_at IS NULL AND external_id IS NOT NULL"},
		}},
		DoNothing: true,
	}).Create(&txns)
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}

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
		Where(`NOT EXISTS (SELECT FROM activity_evidence e
        WHERE e.user_id=transactions.user_id AND e.account_id=transactions.account_id
          AND e.transaction_id=transactions.id AND e.withdrawn_at IS NULL
          AND e.job_id IS DISTINCT FROM transactions.import_job_id)`).
		Group("import_job_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ImportJobID] = r.N
	}
	return out, nil
}
