package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

var ErrNoClassificationWork = errors.New("no classification work")

type ClassificationAccountClaim struct {
	UserID    int64
	AccountID int64
	OldestID  int64
}

type ClassificationAccountKey struct {
	UserID    int64
	AccountID int64
}

type ClassificationQueueRepository interface {
	EnqueueTransactions(ctx context.Context, userID int64, ids []int64, now time.Time) (int, error)
	EnqueuePlaidTransactions(ctx context.Context, userID, accountID int64, plaidIDs []string, now time.Time) (int, error)
	RemoveTransactions(ctx context.Context, userID int64, ids []int64) error
	RemovePlaidTransactions(ctx context.Context, userID, accountID int64, plaidIDs []string) error
	NextDueAccount(ctx context.Context, now time.Time, exclude []ClassificationAccountKey) (*ClassificationAccountClaim, error)
	ClaimAccount(ctx context.Context, userID, accountID int64, now time.Time, lease time.Duration, limit int) ([]model.ClassificationWorkItem, error)
	RecordGuidance(ctx context.Context, items []model.ClassificationWorkItem, guidance, digest string, now time.Time) error
	Complete(ctx context.Context, items []model.ClassificationWorkItem) (int, error)
	Defer(ctx context.Context, items []model.ClassificationWorkItem, availableAt time.Time, code string, now time.Time) error
	LoadTransactions(ctx context.Context, userID, accountID int64, ids []int64) ([]model.Transaction, error)
	RecoverAll(ctx context.Context, now time.Time) (int64, error)
	ResetExpired(ctx context.Context, now time.Time) (int64, error)
	CleanupOrphans(ctx context.Context) (int64, error)
	ReserveCall(ctx context.Context, day string, limit int, now time.Time) (bool, error)
	RemainingCalls(ctx context.Context, day string, limit int) (int, error)
	PendingCount(ctx context.Context, now time.Time) (int64, error)
	LegacyHandoffCandidates(ctx context.Context) ([]int64, error)
	AdoptLegacyUser(ctx context.Context, userID int64, since *time.Time, now time.Time) (int64, error)

	CreateAnalysisJob(ctx context.Context, userID int64, spec AnalysisJobSpec, tasks []AnalysisJobTask, now time.Time) (*model.ClassificationAnalysisJob, bool, error)
	LatestAnalysisJob(ctx context.Context, userID int64) (*model.ClassificationAnalysisJob, error)
	ActiveAnalysisJob(ctx context.Context, userID int64) (*model.ClassificationAnalysisJob, error)
	GetAnalysisJob(ctx context.Context, id int64) (*model.ClassificationAnalysisJob, error)
	PauseAnalysisJob(ctx context.Context, userID int64, now time.Time) (*model.ClassificationAnalysisJob, error)
	ResumeAnalysisJob(ctx context.Context, userID int64, retry bool, now time.Time) (*model.ClassificationAnalysisJob, error)
	DiscardAnalysisJob(ctx context.Context, userID, jobID int64, now time.Time) (*model.ClassificationAnalysisJob, error)
	UpsertAnalysisVerdict(ctx context.Context, jobID, userID int64, verdict *model.ClassificationAnalysisVerdict) error
	ClaimAnalysisJob(ctx context.Context, now time.Time, lease time.Duration) (*model.ClassificationAnalysisJob, error)
	UpdateAnalysisJobProgress(ctx context.Context, id int64, analysisKey string, completed, remaining, failed, batches int, now time.Time, leaseUntil *time.Time) (*model.ClassificationAnalysisJob, error)
	SetAnalysisJobWaiting(ctx context.Context, id int64, code string, now time.Time) error
	ReleaseAnalysisJobLease(ctx context.Context, id int64, now time.Time) error
	FinishAnalysisJob(ctx context.Context, id int64, state, lastError, analysisKey string, completed, remaining, failed, batches int, now time.Time) (*model.ClassificationAnalysisJob, error)
	BeginAnalysisJobSummary(ctx context.Context, id int64, now time.Time, lease time.Duration) (*model.ClassificationAnalysisJob, error)
	SetAnalysisJobSummaryWaiting(ctx context.Context, id int64, code string, now time.Time) error
	CompleteAnalysisJobSummary(ctx context.Context, id int64, result string, batches int, now time.Time) (*model.ClassificationAnalysisJob, error)
	FailAnalysisJobSummary(ctx context.Context, id int64, code string, batches int, now time.Time) (*model.ClassificationAnalysisJob, error)
	LoadAnalysisJobItems(ctx context.Context, jobID, userID int64) ([]model.ClassificationWorkItem, error)
	MarkAnalysisTasksProcessing(ctx context.Context, jobID int64, taskIDs []string, now time.Time, lease time.Duration) error
	CompleteAnalysisTasks(ctx context.Context, jobID int64, taskIDs []string, now time.Time) (int64, error)
	FailAnalysisTasks(ctx context.Context, userID, jobID int64, tasks []AnalysisJobTask, code string, now time.Time) error
	RecoverAnalysisJobs(ctx context.Context, now time.Time) (int64, error)
}

type classificationQueueRepo struct {
	db *gorm.DB
}

func NewClassificationQueueRepository(db *gorm.DB) ClassificationQueueRepository {
	return &classificationQueueRepo{db: db}
}

// Free functions keep commit paths concise without changing existing repository
// interfaces. The caller passes the transaction-bound *gorm.DB when the ledger
// write is inside a transaction.
func EnqueueClassificationTransactions(ctx context.Context, db *gorm.DB, userID int64, ids []int64, now time.Time) (int, error) {
	return NewClassificationQueueRepository(db).EnqueueTransactions(ctx, userID, ids, now)
}

func EnqueueClassificationPlaidTransactions(ctx context.Context, db *gorm.DB, userID, accountID int64, plaidIDs []string, now time.Time) (int, error) {
	return NewClassificationQueueRepository(db).EnqueuePlaidTransactions(ctx, userID, accountID, plaidIDs, now)
}

func RemoveClassificationTransactions(ctx context.Context, db *gorm.DB, userID int64, ids []int64) error {
	return NewClassificationQueueRepository(db).RemoveTransactions(ctx, userID, ids)
}

func RemoveClassificationPlaidTransactions(ctx context.Context, db *gorm.DB, userID, accountID int64, plaidIDs []string) error {
	return NewClassificationQueueRepository(db).RemovePlaidTransactions(ctx, userID, accountID, plaidIDs)
}

func (r *classificationQueueRepo) EnqueueTransactions(ctx context.Context, userID int64, ids []int64, now time.Time) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var total int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, chunk := range slicesChunk(ids, 500) {
			var rows []struct {
				UserID    int64
				AccountID int64
				ID        int64
				UpdatedAt time.Time
			}
			if err := tx.Model(&model.Transaction{}).
				Select("user_id, account_id, id, updated_at").
				Where("user_id = ? AND deleted_at IS NULL AND id IN ?", userID, chunk).
				Find(&rows).Error; err != nil {
				return err
			}
			for _, row := range rows {
				res := tx.Exec(`
					INSERT INTO classification_work_items
						(user_id, account_id, transaction_id, transaction_updated_at, state, available_at, locked_until, attempts, guidance, guidance_digest, last_error, created_at, updated_at)
					VALUES (?, ?, ?, ?, 'pending', ?, NULL, 0, NULL, NULL, NULL, ?, ?)
					ON CONFLICT (user_id, transaction_id) WHERE kind = 'auto' DO UPDATE SET
						account_id = EXCLUDED.account_id,
						transaction_updated_at = EXCLUDED.transaction_updated_at,
						state = 'pending',
						available_at = EXCLUDED.available_at,
						locked_until = NULL,
						attempts = 0,
						guidance = NULL,
						guidance_digest = NULL,
						last_error = NULL,
						updated_at = EXCLUDED.updated_at`,
					row.UserID, row.AccountID, row.ID, row.UpdatedAt, now, now, now)
				if res.Error != nil {
					return res.Error
				}
				total += res.RowsAffected
			}
		}
		return nil
	})
	return int(total), err
}

func (r *classificationQueueRepo) EnqueuePlaidTransactions(ctx context.Context, userID, accountID int64, plaidIDs []string, now time.Time) (int, error) {
	if len(plaidIDs) == 0 {
		return 0, nil
	}
	var total int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, chunk := range slicesChunk(plaidIDs, 500) {
			var ids []int64
			if err := tx.Model(&model.Transaction{}).
				Where("user_id = ? AND account_id = ? AND deleted_at IS NULL AND plaid_transaction_id IN ?", userID, accountID, chunk).
				Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				continue
			}
			res := tx.Exec(`
				INSERT INTO classification_work_items
					(user_id, account_id, transaction_id, transaction_updated_at, state, available_at, locked_until, attempts, guidance, guidance_digest, last_error, created_at, updated_at)
				SELECT t.user_id, t.account_id, t.id, t.updated_at, 'pending', ?, NULL, 0, NULL, NULL, NULL, ?, ?
				FROM transactions t
				WHERE t.user_id = ? AND t.account_id = ? AND t.deleted_at IS NULL AND t.id IN ?
				ON CONFLICT (user_id, transaction_id) WHERE kind = 'auto' DO UPDATE SET
					account_id = EXCLUDED.account_id,
					transaction_updated_at = EXCLUDED.transaction_updated_at,
					state = 'pending',
					available_at = EXCLUDED.available_at,
					locked_until = NULL,
					attempts = 0,
					guidance = NULL,
					guidance_digest = NULL,
					last_error = NULL,
					updated_at = EXCLUDED.updated_at`,
				now, now, now, userID, accountID, ids)
			if res.Error != nil {
				return res.Error
			}
			total += res.RowsAffected
		}
		return nil
	})
	return int(total), err
}

func (r *classificationQueueRepo) RemoveTransactions(ctx context.Context, userID int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	for _, chunk := range slicesChunk(ids, 1000) {
		if err := r.db.WithContext(ctx).
			Where("user_id = ? AND transaction_id IN ? AND kind = 'auto'", userID, chunk).
			Delete(&model.ClassificationWorkItem{}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *classificationQueueRepo) RemovePlaidTransactions(ctx context.Context, userID, accountID int64, plaidIDs []string) error {
	if len(plaidIDs) == 0 {
		return nil
	}
	for _, chunk := range slicesChunk(plaidIDs, 500) {
		if err := r.db.WithContext(ctx).Exec(`
			DELETE FROM classification_work_items w
			USING transactions t
			WHERE w.transaction_id = t.id AND w.user_id = t.user_id
			  AND t.user_id = ? AND t.account_id = ? AND t.plaid_transaction_id IN ?`,
			userID, accountID, chunk).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *classificationQueueRepo) NextDueAccount(ctx context.Context, now time.Time, exclude []ClassificationAccountKey) (*ClassificationAccountClaim, error) {
	var row struct {
		UserID    int64
		AccountID int64
		OldestID  int64
	}
	query := `
		SELECT w.user_id, w.account_id, MIN(w.id) AS oldest_id
		FROM classification_work_items w
		JOIN transactions t ON t.id = w.transaction_id AND t.user_id = w.user_id AND t.deleted_at IS NULL
		WHERE w.kind = 'auto' AND w.state = 'pending' AND w.available_at <= ?`
	args := []any{now}
	for _, key := range exclude {
		query += " AND NOT (w.user_id = ? AND w.account_id = ?)"
		args = append(args, key.UserID, key.AccountID)
	}
	query += `
		GROUP BY w.user_id, w.account_id
		ORDER BY MAX(w.updated_at), MIN(w.available_at), MIN(w.id)
		LIMIT 1`
	err := r.db.WithContext(ctx).Raw(query, args...).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.UserID == 0 {
		return nil, ErrNoClassificationWork
	}
	return &ClassificationAccountClaim{UserID: row.UserID, AccountID: row.AccountID, OldestID: row.OldestID}, nil
}

func (r *classificationQueueRepo) ClaimAccount(ctx context.Context, userID, accountID int64, now time.Time, lease time.Duration, limit int) ([]model.ClassificationWorkItem, error) {
	if limit <= 0 {
		limit = 500
	}
	if lease <= 0 {
		lease = time.Minute
	}
	var out []model.ClassificationWorkItem
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []model.ClassificationWorkItem
		if err := tx.Raw(`
			SELECT w.id, w.user_id, w.account_id, w.transaction_id,
			       w.transaction_updated_at, w.state, w.available_at, w.locked_until,
			       w.attempts, w.guidance, w.guidance_digest, w.last_error,
			       w.created_at, w.updated_at
			FROM classification_work_items w
			JOIN transactions t ON t.id = w.transaction_id AND t.user_id = w.user_id AND t.deleted_at IS NULL
			WHERE w.kind = 'auto' AND w.user_id = ? AND w.account_id = ? AND w.state = 'pending' AND w.available_at <= ?
			ORDER BY t.transaction_date DESC, t.id DESC, w.id DESC
			LIMIT ?
			FOR UPDATE OF w SKIP LOCKED`, userID, accountID, now, limit).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrNoClassificationWork
		}
		until := now.Add(lease)
		ids := make([]int64, 0, len(rows))
		for i := range rows {
			ids = append(ids, rows[i].ID)
		}
		if err := tx.Model(&model.ClassificationWorkItem{}).
			Where("id IN ? AND state = 'pending'", ids).
			Updates(map[string]any{
				"state":        "processing",
				"locked_until": until,
				"attempts":     gorm.Expr("attempts + 1"),
				"updated_at":   now,
			}).Error; err != nil {
			return err
		}
		for i := range rows {
			rows[i].State = "processing"
			rows[i].LockedUntil = &until
			rows[i].Attempts++
			rows[i].UpdatedAt = now
		}
		out = rows
		return nil
	})
	return out, err
}

func (r *classificationQueueRepo) RecordGuidance(ctx context.Context, items []model.ClassificationWorkItem, guidance, digest string, now time.Time) error {
	if len(items) == 0 {
		return nil
	}
	for i := range items {
		if err := r.db.WithContext(ctx).Model(&model.ClassificationWorkItem{}).
			Where("id = ? AND user_id = ? AND kind = 'auto' AND state = 'processing' AND transaction_updated_at = ?",
				items[i].ID, items[i].UserID, items[i].TransactionUpdatedAt).
			Updates(map[string]any{
				"guidance":        guidance,
				"guidance_digest": digest,
				"updated_at":      now,
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *classificationQueueRepo) Complete(ctx context.Context, items []model.ClassificationWorkItem) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	var total int64
	for i := range items {
		res := r.db.WithContext(ctx).
			Where("id = ? AND user_id = ? AND kind = 'auto' AND state = 'processing' AND transaction_updated_at = ?",
				items[i].ID, items[i].UserID, items[i].TransactionUpdatedAt).
			Delete(&model.ClassificationWorkItem{})
		if res.Error != nil {
			return 0, res.Error
		}
		total += res.RowsAffected
	}
	return int(total), nil
}

func (r *classificationQueueRepo) Defer(ctx context.Context, items []model.ClassificationWorkItem, availableAt time.Time, code string, now time.Time) error {
	if len(items) == 0 {
		return nil
	}
	for i := range items {
		updates := map[string]any{
			"state":        "pending",
			"available_at": availableAt,
			"locked_until": nil,
			"last_error":   code,
			"updated_at":   now,
		}
		if err := r.db.WithContext(ctx).Model(&model.ClassificationWorkItem{}).
			Where("id = ? AND user_id = ? AND kind = 'auto' AND state = 'processing' AND transaction_updated_at = ?",
				items[i].ID, items[i].UserID, items[i].TransactionUpdatedAt).
			Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *classificationQueueRepo) LoadTransactions(ctx context.Context, userID, accountID int64, ids []int64) ([]model.Transaction, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []model.Transaction
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND deleted_at IS NULL AND id IN ?", userID, accountID, ids).
		Order("transaction_date DESC, id DESC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *classificationQueueRepo) RecoverAll(ctx context.Context, now time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Model(&model.ClassificationWorkItem{}).
		Where("kind = 'auto' AND state = 'processing'").
		Updates(map[string]any{"state": "pending", "locked_until": nil, "updated_at": now})
	return res.RowsAffected, res.Error
}

func (r *classificationQueueRepo) ResetExpired(ctx context.Context, now time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Model(&model.ClassificationWorkItem{}).
		Where("kind = 'auto' AND state = 'processing' AND (locked_until IS NULL OR locked_until < ?)", now).
		Updates(map[string]any{"state": "pending", "locked_until": nil, "updated_at": now})
	return res.RowsAffected, res.Error
}

func (r *classificationQueueRepo) CleanupOrphans(ctx context.Context) (int64, error) {
	res := r.db.WithContext(ctx).Exec(`
		DELETE FROM classification_work_items w
		WHERE w.kind = 'auto' AND NOT EXISTS (
			SELECT 1 FROM transactions t
			WHERE t.id = w.transaction_id AND t.user_id = w.user_id AND t.deleted_at IS NULL
		)`)
	return res.RowsAffected, res.Error
}

func (r *classificationQueueRepo) RemainingCalls(ctx context.Context, day string, limit int) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	var calls int
	if err := r.db.WithContext(ctx).Raw(`SELECT COALESCE((SELECT calls FROM classification_budget_days WHERE day = ?::date), 0)`, day).Scan(&calls).Error; err != nil {
		return 0, err
	}
	if calls >= limit {
		return 0, nil
	}
	return limit - calls, nil
}

func (r *classificationQueueRepo) ReserveCall(ctx context.Context, day string, limit int, now time.Time) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	var calls int
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO classification_budget_days (day, calls, updated_at)
		VALUES (?::date, 1, ?)
		ON CONFLICT (day) DO UPDATE SET calls = classification_budget_days.calls + 1, updated_at = EXCLUDED.updated_at
		WHERE classification_budget_days.calls < ?
		RETURNING calls`, day, now, limit).Scan(&calls).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return calls > 0, nil
}

func (r *classificationQueueRepo) PendingCount(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM classification_work_items w
		JOIN transactions t ON t.id = w.transaction_id AND t.user_id = w.user_id AND t.deleted_at IS NULL
		WHERE w.kind = 'auto' AND w.state = 'pending' AND w.available_at <= ?`, now).Scan(&n).Error
	return n, err
}

// LegacyHandoffCandidates returns users whose old cached classification
// result is evidence that the retired daily pass ran for them. Users already
// handed off, or with no old verdict evidence, are never scanned.
func (r *classificationQueueRepo) LegacyHandoffCandidates(ctx context.Context) ([]int64, error) {
	var ids []int64
	err := r.db.WithContext(ctx).Raw(`
		SELECT DISTINCT v.user_id
		FROM ai_categorization_verdicts v
		WHERE v.pattern IS NOT NULL
		  AND v.merchant_key NOT LIKE 'draft:%'
		  AND v.merchant_key NOT LIKE 'skip:%'
		  AND NOT EXISTS (
		      SELECT 1 FROM classification_legacy_handoffs h WHERE h.user_id = v.user_id
		  )
		ORDER BY v.user_id`).Scan(&ids).Error
	return ids, err
}

// AdoptLegacyUser performs the one-time handoff from the retired daily pass.
// The old job kept no run log, so its latest cached verdict update is the
// available "last processing" boundary. Only unreviewed ordinary flows first
// committed after both that boundary and the user's effective old enable
// start, and before this handoff, are queued. A nil since (or missing
// evidence) records the handoff without selecting anything. The marker makes
// restarts and later enable/model changes idempotent and never rescans the
// old ledger.
func (r *classificationQueueRepo) AdoptLegacyUser(ctx context.Context, userID int64, since *time.Time, now time.Time) (int64, error) {
	var inserted int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		marker := tx.Exec(`
			INSERT INTO classification_legacy_handoffs (user_id, completed_at)
			VALUES (?, ?)
			ON CONFLICT (user_id) DO NOTHING`, userID, now)
		if marker.Error != nil {
			return marker.Error
		}
		if marker.RowsAffected == 0 || since == nil {
			return nil
		}
		res := tx.Exec(`
			WITH evidence AS (
			    SELECT MAX(v.updated_at) AS processed_at
			    FROM ai_categorization_verdicts v
			    WHERE v.user_id = ? AND v.pattern IS NOT NULL
			      AND v.merchant_key NOT LIKE 'draft:%'
			      AND v.merchant_key NOT LIKE 'skip:%'
			)
			INSERT INTO classification_work_items
			    (user_id, account_id, transaction_id, transaction_updated_at, state,
			     available_at, locked_until, attempts, guidance, guidance_digest,
			     last_error, created_at, updated_at)
			SELECT t.user_id, t.account_id, t.id, t.updated_at, 'pending',
			       ?, NULL, 0, NULL, NULL, NULL, ?, ?
			FROM transactions t
			CROSS JOIN evidence e
			WHERE t.user_id = ?
			  AND e.processed_at IS NOT NULL
			  AND t.deleted_at IS NULL
			  AND t.created_at >= ?
			  AND t.transaction_date >= (?::timestamptz AT TIME ZONE 'UTC')::date
			  AND t.created_at > e.processed_at
			  AND t.kind = 'flow'
			  AND t.restored_after_user_delete_at IS NULL
			  AND NOT EXISTS (
			      SELECT 1 FROM transaction_splits sp WHERE sp.transaction_id = t.id
			  )
			  AND t.pending = FALSE
			  AND t.hidden_at IS NULL
			  AND NOT txn_in_transfer_category(t.category_id)
			  AND t.reviewed_at IS NULL
			  AND ((t.category_id IS NULL AND t.categorization_method IS NULL)
			       OR t.categorization_method = 'plaid_default')
			ON CONFLICT (user_id, transaction_id) WHERE kind = 'auto' DO NOTHING`,
			userID, now, now, now, userID, *since, *since)
		if res.Error != nil {
			return res.Error
		}
		inserted = res.RowsAffected
		return nil
	})
	return inserted, err
}

// slicesChunk is a tiny local chunker that avoids importing slices just for
// one loop in this repository file.
func slicesChunk[T any](in []T, size int) [][]T {
	if size <= 0 || len(in) == 0 {
		return nil
	}
	var out [][]T
	for len(in) > 0 {
		n := min(size, len(in))
		out = append(out, in[:n])
		in = in[n:]
	}
	return out
}

// Ensure the repo implements the interface at compile time.
var _ ClassificationQueueRepository = (*classificationQueueRepo)(nil)
