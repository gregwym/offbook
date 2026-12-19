package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

var (
	ErrNoAnalysisJob       = errors.New("no analysis job")
	ErrAnalysisJobNotFound = errors.New("analysis job not found")
	ErrAnalysisJobInactive = errors.New("analysis job inactive")
)

type AnalysisJobSpec struct {
	Reanalyze            bool
	Since                *time.Time
	ClassificationPrompt string
	AnalysisKey          string
}

type AnalysisJobTask struct {
	TaskID               string
	AccountID            int64
	TransactionID        int64
	TransactionUpdatedAt time.Time
}

func (r *classificationQueueRepo) CreateAnalysisJob(ctx context.Context, userID int64, spec AnalysisJobSpec, tasks []AnalysisJobTask, now time.Time) (*model.ClassificationAnalysisJob, bool, error) {
	var job model.ClassificationAnalysisJob
	created := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lockID int64
		if err := tx.Raw("SELECT id FROM users WHERE id = ? FOR UPDATE", userID).Scan(&lockID).Error; err != nil {
			return err
		}
		if lockID == 0 {
			return gorm.ErrRecordNotFound
		}
		err := tx.Where("user_id = ? AND state IN ('running', 'paused')", userID).Order("id DESC").First(&job).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		// A previous failed/completed job keeps its history row, but its
		// unfinished queue rows are replaced by this newly confirmed run.
		if err := tx.Exec("DELETE FROM classification_work_items WHERE user_id = ? AND kind = 'manual'", userID).Error; err != nil {
			return err
		}
		summaryState := ""
		if spec.Reanalyze {
			summaryState = "pending"
		}
		job = model.ClassificationAnalysisJob{
			UserID: userID, State: "running", Reanalyze: spec.Reanalyze,
			Since: spec.Since, ClassificationPrompt: spec.ClassificationPrompt,
			AnalysisKey: spec.AnalysisKey, TotalTasks: len(tasks), RemainingTasks: len(tasks),
			SummaryState: summaryState, RoundTracked: true, CreatedAt: now, UpdatedAt: now,
		}
		if len(tasks) == 0 && !spec.Reanalyze {
			job.State = "completed"
			job.FinishedAt = &now
		}
		if err := tx.Create(&job).Error; err != nil {
			return err
		}
		for start := 0; start < len(tasks); start += 500 {
			end := min(start+500, len(tasks))
			items := make([]model.ClassificationWorkItem, 0, end-start)
			for _, task := range tasks[start:end] {
				jobID, taskID := job.ID, task.TaskID
				items = append(items, model.ClassificationWorkItem{
					UserID: userID, Kind: "manual", JobID: &jobID, TaskID: &taskID,
					AccountID: task.AccountID, TransactionID: task.TransactionID,
					TransactionUpdatedAt: task.TransactionUpdatedAt,
					State:                "pending", AvailableAt: now, CreatedAt: now, UpdatedAt: now,
				})
			}
			if err := tx.CreateInBatches(items, 500).Error; err != nil {
				return err
			}
		}
		created = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &job, created, nil
}

func (r *classificationQueueRepo) LatestAnalysisJob(ctx context.Context, userID int64) (*model.ClassificationAnalysisJob, error) {
	var job model.ClassificationAnalysisJob
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Order("id DESC").First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (r *classificationQueueRepo) ActiveAnalysisJob(ctx context.Context, userID int64) (*model.ClassificationAnalysisJob, error) {
	var job model.ClassificationAnalysisJob
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND state IN ('running', 'paused')", userID).
		Order("id DESC").First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (r *classificationQueueRepo) GetAnalysisJob(ctx context.Context, id int64) (*model.ClassificationAnalysisJob, error) {
	var job model.ClassificationAnalysisJob
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (r *classificationQueueRepo) PauseAnalysisJob(ctx context.Context, userID int64, now time.Time) (*model.ClassificationAnalysisJob, error) {
	var job model.ClassificationAnalysisJob
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Where("user_id = ? AND state IN ('running', 'paused')", userID).Order("id DESC").First(&job).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if job.State == "running" {
			if err := tx.Model(&model.ClassificationAnalysisJob{}).
				Where("id = ? AND state = 'running'", job.ID).
				Updates(map[string]any{"state": "paused", "locked_until": nil, "updated_at": now}).Error; err != nil {
				return err
			}
			job.State = "paused"
			job.LockedUntil = nil
			job.UpdatedAt = now
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if job.ID == 0 {
		return r.LatestAnalysisJob(ctx, userID)
	}
	return &job, nil
}

func (r *classificationQueueRepo) ResumeAnalysisJob(ctx context.Context, userID int64, retry bool, now time.Time) (*model.ClassificationAnalysisJob, error) {
	var job model.ClassificationAnalysisJob
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Where("user_id = ? AND state IN ('paused', 'failed')", userID).Order("id DESC").First(&job).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		updates := map[string]any{
			"state": "running", "last_error": nil, "locked_until": nil,
			"finished_at": nil, "updated_at": now,
		}
		if job.State == "failed" && job.SummaryState == "failed" {
			// A failed global summary keeps all completed group analysis and
			// only retries the summary request.
			updates["summary_state"] = "pending"
			updates["summary_error"] = nil
		}
		if retry && job.State == "failed" {
			updates["failed_tasks"] = 0
			if err := tx.Model(&model.ClassificationWorkItem{}).
				Where("user_id = ? AND job_id = ? AND kind = 'manual' AND state IN ('pending', 'processing')", userID, job.ID).
				Updates(map[string]any{"state": "pending", "locked_until": nil, "last_error": nil, "updated_at": now}).Error; err != nil {
				return err
			}
		} else if job.State == "failed" {
			// A non-retry resume of an exhausted budget from the dedicated
			// budget path still resumes its unfinished tasks.
			if err := tx.Model(&model.ClassificationWorkItem{}).
				Where("user_id = ? AND job_id = ? AND kind = 'manual' AND state IN ('pending', 'processing')", userID, job.ID).
				Updates(map[string]any{"state": "pending", "locked_until": nil, "last_error": nil, "updated_at": now}).Error; err != nil {
				return err
			}
			updates["failed_tasks"] = 0
		}
		if err := tx.Model(&model.ClassificationAnalysisJob{}).
			Where("id = ? AND state IN ('paused', 'failed')", job.ID).
			Updates(updates).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", job.ID).First(&job).Error
	})
	if err != nil {
		return nil, err
	}
	if job.ID == 0 {
		return r.LatestAnalysisJob(ctx, userID)
	}
	return &job, nil
}

// DiscardAnalysisJob abandons one owner-scoped round without touching applied
// ledger decisions, undo history, automatic work or shared legacy caches.
func (r *classificationQueueRepo) DiscardAnalysisJob(ctx context.Context, userID, jobID int64, now time.Time) (*model.ClassificationAnalysisJob, error) {
	var job model.ClassificationAnalysisJob
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ?", jobID, userID).First(&job).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAnalysisJobNotFound
		}
		if err != nil {
			return err
		}
		if job.State == "discarded" {
			return nil
		}
		updates := map[string]any{
			"state": "discarded", "discarded_at": now, "discard_note": nil,
			"locked_until": nil, "finished_at": now, "updated_at": now,
			"last_error": nil, "summary_state": "", "summary_result": nil, "summary_error": nil,
			"remaining_tasks": 0, "failed_tasks": 0,
		}
		if !job.RoundTracked {
			var retained int64
			if err := tx.Raw(`
				SELECT COUNT(*) FROM ai_categorization_verdicts
				WHERE user_id = ? AND pattern IS NOT NULL
				  AND merchant_key NOT LIKE 'auto:v1:%'`, userID).Scan(&retained).Error; err != nil {
				return err
			}
			if retained > 0 {
				updates["discard_note"] = "Older cached suggestions from before this upgrade could not be tied to this analysis and were kept."
			}
		}
		if err := tx.Model(&model.ClassificationAnalysisJob{}).
			Where("id = ? AND user_id = ?", jobID, userID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM classification_work_items WHERE user_id = ? AND job_id = ? AND kind = 'manual'", userID, jobID).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM classification_analysis_verdicts WHERE job_id = ? AND user_id = ?", jobID, userID).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", jobID).First(&job).Error
	})
	if err != nil {
		return nil, err
	}
	return &job, nil
}

// UpsertAnalysisVerdict stores a round-owned answer while holding the job row
// lock, so a discard racing with an in-flight provider call cannot leave a
// late result behind. Paused jobs may finish saving the batch already paid for.
func (r *classificationQueueRepo) UpsertAnalysisVerdict(ctx context.Context, jobID, userID int64, verdict *model.ClassificationAnalysisVerdict) error {
	if verdict == nil {
		return nil
	}
	pattern := ""
	if verdict.Pattern != nil {
		pattern = *verdict.Pattern
	}
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state string
		if err := tx.Raw("SELECT state FROM classification_analysis_jobs WHERE id = ? AND user_id = ? FOR UPDATE", jobID, userID).Scan(&state).Error; err != nil {
			return err
		}
		if state == "" {
			return ErrAnalysisJobNotFound
		}
		if state != "running" && state != "paused" {
			return ErrAnalysisJobInactive
		}
		var categoryID any
		if verdict.CategoryID != 0 {
			categoryID = verdict.CategoryID
		}
		return tx.Exec(`
			INSERT INTO classification_analysis_verdicts
			  (job_id, user_id, merchant_key, pattern, category_id, confidence, provider, created_at, updated_at)
			VALUES (?, ?, ?, ?::jsonb, ?, ?, ?, ?, ?)
			ON CONFLICT (job_id, merchant_key) DO UPDATE SET
			  pattern = EXCLUDED.pattern, category_id = EXCLUDED.category_id,
			  confidence = EXCLUDED.confidence, provider = EXCLUDED.provider,
			  updated_at = EXCLUDED.updated_at`,
			jobID, userID, verdict.MerchantKey, pattern, categoryID, verdict.Confidence, verdict.Provider, now, now).Error
	})
}

func (r *classificationQueueRepo) ClaimAnalysisJob(ctx context.Context, now time.Time, lease time.Duration) (*model.ClassificationAnalysisJob, error) {
	if lease <= 0 {
		lease = time.Minute
	}
	var job model.ClassificationAnalysisJob
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(`
			SELECT id, user_id, state, reanalyze, since, classification_prompt, analysis_key,
			       total_tasks, completed_tasks, remaining_tasks, failed_tasks, batches,
			       summary_state, summary_result, summary_error,
			       last_error, locked_until, created_at, updated_at, finished_at
			FROM classification_analysis_jobs
			WHERE state = 'running' AND (locked_until IS NULL OR locked_until < ?)
			ORDER BY updated_at, id
			LIMIT 1
			FOR UPDATE SKIP LOCKED`, now).Scan(&job).Error; err != nil {
			return err
		}
		if job.ID == 0 {
			return ErrNoAnalysisJob
		}
		until := now.Add(lease)
		if err := tx.Model(&model.ClassificationAnalysisJob{}).
			Where("id = ? AND state = 'running'", job.ID).
			Updates(map[string]any{"locked_until": until, "last_error": nil, "updated_at": now}).Error; err != nil {
			return err
		}
		job.LockedUntil = &until
		job.UpdatedAt = now
		return nil
	})
	if errors.Is(err, ErrNoAnalysisJob) {
		return nil, ErrNoAnalysisJob
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (r *classificationQueueRepo) UpdateAnalysisJobProgress(ctx context.Context, id int64, analysisKey string, completed, remaining, failed, batches int, now time.Time, leaseUntil *time.Time) (*model.ClassificationAnalysisJob, error) {
	if err := r.db.WithContext(ctx).Model(&model.ClassificationAnalysisJob{}).
		Where("id = ? AND state IN ('running', 'paused')", id).
		Updates(map[string]any{
			"analysis_key": analysisKey, "total_tasks": completed + remaining, "completed_tasks": completed, "remaining_tasks": remaining,
			"failed_tasks": failed, "batches": batches, "locked_until": leaseUntil, "last_error": nil, "updated_at": now,
		}).Error; err != nil {
		return nil, err
	}
	return r.GetAnalysisJob(ctx, id)
}

func (r *classificationQueueRepo) SetAnalysisJobWaiting(ctx context.Context, id int64, code string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.ClassificationAnalysisJob{}).
		Where("id = ? AND state = 'running'", id).
		Updates(map[string]any{"last_error": code, "locked_until": nil, "updated_at": now}).Error
}

func (r *classificationQueueRepo) ReleaseAnalysisJobLease(ctx context.Context, id int64, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.ClassificationAnalysisJob{}).
		Where("id = ? AND state IN ('running', 'paused')", id).
		Updates(map[string]any{"locked_until": nil, "updated_at": now}).Error
}

func (r *classificationQueueRepo) FinishAnalysisJob(ctx context.Context, id int64, state, lastError, analysisKey string, completed, remaining, failed, batches int, now time.Time) (*model.ClassificationAnalysisJob, error) {
	updates := map[string]any{
		"state": state, "last_error": nil, "analysis_key": analysisKey, "total_tasks": completed + remaining,
		"completed_tasks": completed, "remaining_tasks": remaining,
		"failed_tasks": failed, "batches": batches, "locked_until": nil,
		"updated_at": now, "finished_at": now,
	}
	if lastError != "" {
		updates["last_error"] = lastError
	}
	if state == "running" || state == "paused" {
		updates["finished_at"] = nil
	}
	if err := r.db.WithContext(ctx).Model(&model.ClassificationAnalysisJob{}).
		Where("id = ? AND state = 'running'", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	return r.GetAnalysisJob(ctx, id)
}

func (r *classificationQueueRepo) LoadAnalysisJobItems(ctx context.Context, jobID, userID int64) ([]model.ClassificationWorkItem, error) {
	var out []model.ClassificationWorkItem
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND job_id = ? AND kind = 'manual'", userID, jobID).
		Order("id").Find(&out).Error
	return out, err
}

func (r *classificationQueueRepo) MarkAnalysisTasksProcessing(ctx context.Context, jobID int64, taskIDs []string, now time.Time, lease time.Duration) error {
	if len(taskIDs) == 0 {
		return nil
	}
	until := now.Add(lease)
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state string
		if err := tx.Raw("SELECT state FROM classification_analysis_jobs WHERE id = ? FOR UPDATE", jobID).Scan(&state).Error; err != nil {
			return err
		}
		if state != "running" {
			return ErrAnalysisJobInactive
		}
		for _, chunk := range slicesChunk(taskIDs, 500) {
			if err := tx.Model(&model.ClassificationWorkItem{}).
				Where("job_id = ? AND kind = 'manual' AND task_id IN ?", jobID, chunk).
				Updates(map[string]any{"state": "processing", "locked_until": until, "attempts": gorm.Expr("attempts + 1"), "updated_at": now}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *classificationQueueRepo) CompleteAnalysisTasks(ctx context.Context, jobID int64, taskIDs []string, now time.Time) (int64, error) {
	if len(taskIDs) == 0 {
		return 0, nil
	}
	var total int64
	for _, chunk := range slicesChunk(taskIDs, 500) {
		res := r.db.WithContext(ctx).
			Where("job_id = ? AND kind = 'manual' AND task_id IN ?", jobID, chunk).
			Delete(&model.ClassificationWorkItem{})
		if res.Error != nil {
			return total, res.Error
		}
		total += res.RowsAffected
	}
	return total, nil
}

// FailAnalysisTasks keeps tasks pending with their failure. Tasks that joined
// the job after it started have no row yet and get one here.
func (r *classificationQueueRepo) FailAnalysisTasks(ctx context.Context, userID, jobID int64, tasks []AnalysisJobTask, code string, now time.Time) error {
	if len(tasks) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state string
		if err := tx.Raw("SELECT state FROM classification_analysis_jobs WHERE id = ? AND user_id = ? FOR UPDATE", jobID, userID).Scan(&state).Error; err != nil {
			return err
		}
		if state != "running" {
			return ErrAnalysisJobInactive
		}
		items := make([]model.ClassificationWorkItem, len(tasks))
		for i, task := range tasks {
			items[i] = model.ClassificationWorkItem{
				UserID: userID, Kind: "manual", JobID: &jobID, TaskID: &task.TaskID,
				AccountID: task.AccountID, TransactionID: task.TransactionID, TransactionUpdatedAt: task.TransactionUpdatedAt,
				State: "pending", AvailableAt: now, Attempts: 1, LastError: &code, CreatedAt: now, UpdatedAt: now,
			}
		}
		return tx.Clauses(clause.OnConflict{
			Columns:     []clause.Column{{Name: "job_id"}, {Name: "task_id"}},
			TargetWhere: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "kind = 'manual'"}}},
			DoUpdates: clause.Assignments(map[string]any{
				"state": "pending", "locked_until": nil, "last_error": code, "updated_at": now,
			}),
		}).CreateInBatches(items, 500).Error
	})
}

func (r *classificationQueueRepo) BeginAnalysisJobSummary(ctx context.Context, id int64, now time.Time, lease time.Duration) (*model.ClassificationAnalysisJob, error) {
	if lease <= 0 {
		lease = time.Minute
	}
	until := now.Add(lease)
	res := r.db.WithContext(ctx).Model(&model.ClassificationAnalysisJob{}).
		Where("id = ? AND state = 'running' AND summary_state IN ('', 'pending', 'failed')", id).
		Updates(map[string]any{"summary_state": "running", "summary_error": nil, "locked_until": until, "updated_at": now})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	return r.GetAnalysisJob(ctx, id)
}

func (r *classificationQueueRepo) SetAnalysisJobSummaryWaiting(ctx context.Context, id int64, code string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.ClassificationAnalysisJob{}).
		Where("id = ? AND state = 'running'", id).
		Updates(map[string]any{"summary_state": "pending", "last_error": code, "locked_until": nil, "updated_at": now}).Error
}

func (r *classificationQueueRepo) CompleteAnalysisJobSummary(ctx context.Context, id int64, result string, batches int, now time.Time) (*model.ClassificationAnalysisJob, error) {
	if err := r.db.WithContext(ctx).Model(&model.ClassificationAnalysisJob{}).
		Where("id = ? AND state IN ('running', 'paused')", id).
		Updates(map[string]any{
			"summary_state": "completed", "summary_result": result, "summary_error": nil,
			"batches": batches, "locked_until": nil, "updated_at": now,
		}).Error; err != nil {
		return nil, err
	}
	return r.GetAnalysisJob(ctx, id)
}

func (r *classificationQueueRepo) FailAnalysisJobSummary(ctx context.Context, id int64, code string, batches int, now time.Time) (*model.ClassificationAnalysisJob, error) {
	if err := r.db.WithContext(ctx).Model(&model.ClassificationAnalysisJob{}).
		Where("id = ? AND state = 'running'", id).
		Updates(map[string]any{
			"summary_state": "failed", "summary_error": code,
			"batches": batches, "locked_until": nil, "updated_at": now,
		}).Error; err != nil {
		return nil, err
	}
	return r.GetAnalysisJob(ctx, id)
}

// RecoverAnalysisJobs resets unfinished manual work after a process restart.
// Running jobs stay running and are claimed again from their persisted row.
func (r *classificationQueueRepo) RecoverAnalysisJobs(ctx context.Context, now time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Exec(`
		UPDATE classification_work_items w
		SET state = 'pending', locked_until = NULL, updated_at = ?
		WHERE w.kind = 'manual' AND w.state = 'processing'
		  AND EXISTS (
		      SELECT 1 FROM classification_analysis_jobs j
		      WHERE j.id = w.job_id AND j.state IN ('running', 'paused')
		  )`, now)
	if res.Error != nil {
		return 0, res.Error
	}
	jobs := r.db.WithContext(ctx).Exec(`
		UPDATE classification_analysis_jobs
		SET locked_until = NULL,
		    summary_state = CASE WHEN summary_state = 'running' THEN 'pending' ELSE summary_state END
		WHERE state = 'running' AND (locked_until IS NOT NULL OR summary_state = 'running')`)
	if jobs.Error != nil {
		return 0, jobs.Error
	}
	return res.RowsAffected + jobs.RowsAffected, nil
}
