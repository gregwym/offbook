package service

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// analysisAttempts bounds how often one batch is sent when the provider is
// temporarily unreachable, so a single slow reply does not stop a long job.
const analysisAttempts = 3

// analysisResent marks a queued task whose automatic resend was unusable too.
// It is stored with the task, so a pause or a restart does not add tries; only the owner's Try again clears it.
const analysisResent = "ANALYSIS_INVALID_RESENT"

func queueTask(task *analysisTask) repository.AnalysisJobTask {
	return repository.AnalysisJobTask{
		TaskID: task.id(), AccountID: task.candidate.AccountID,
		TransactionID: task.representativeID, TransactionUpdatedAt: task.representativeUpdatedAt,
	}
}

func temporaryAnalysisFailure(err error) bool {
	return errors.Is(err, AnalysisTimeout) || errors.Is(err, AnalysisLimited) || errors.Is(err, AnalysisUnavailable)
}

func analysisJobErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrPatternChanged):
		return "PATTERN_CHANGED"
	case errors.Is(err, ErrCategorizationSettings):
		return "ANALYSIS_SETTINGS"
	case errors.Is(err, ErrAnalysisSave):
		return "ANALYSIS_SAVE"
	}
	var failure AnalysisFailure
	if errors.As(err, &failure) {
		return string(failure)
	}
	return "ANALYSIS_UNAVAILABLE"
}

func (w *AutoClassificationWorker) runAnalysisJobs(ctx context.Context, queue repository.ClassificationQueueRepository) error {
	for i := 0; i < 1000; i++ {
		if ctx.Err() != nil {
			return nil
		}
		lease := 15 * time.Minute
		if w.lease > lease {
			lease = w.lease
		}
		job, err := queue.ClaimAnalysisJob(ctx, w.now(), lease)
		if errors.Is(err, repository.ErrNoAnalysisJob) {
			return nil
		}
		if err != nil {
			return err
		}
		cont, err := w.runAnalysisJob(ctx, queue, job, lease)
		if err != nil {
			return err
		}
		if !cont {
			return nil
		}
	}
	return nil
}

// runAnalysisJob executes persisted batches for one confirmed manual job.
// Every batch re-reads the persisted job and task state, so pause, retry,
// and restart converge on the same stored progress. The owner started this work,
// so the daily limit on unattended requests does not apply.
func (w *AutoClassificationWorker) runAnalysisJob(ctx context.Context, queue repository.ClassificationQueueRepository, job *model.ClassificationAnalysisJob, lease time.Duration) (bool, error) {
	if _, busy := activeAnalyses.LoadOrStore(job.UserID, struct{}{}); busy {
		_ = queue.ReleaseAnalysisJobLease(context.WithoutCancel(ctx), job.ID, w.now())
		return true, nil
	}
	defer activeAnalyses.Delete(job.UserID)
	unusable, resent := map[string]bool{}, map[string]bool{}
	items, err := queue.LoadAnalysisJobItems(ctx, job.ID, job.UserID)
	if err != nil {
		return true, err
	}
	for i := range items {
		if items[i].TaskID == nil || items[i].LastError == nil {
			continue
		}
		switch *items[i].LastError {
		case analysisResent:
			resent[*items[i].TaskID] = true
			fallthrough
		case string(AnalysisInvalid):
			unusable[*items[i].TaskID] = true
		}
	}
	attempts := 0
	for iteration := 0; iteration < 10000; iteration++ {
		if ctx.Err() != nil {
			_ = queue.ReleaseAnalysisJobLease(context.WithoutCancel(ctx), job.ID, w.now())
			return false, nil
		}
		fresh, err := queue.GetAnalysisJob(ctx, job.ID)
		if err != nil {
			return true, err
		}
		if fresh == nil || fresh.State != "running" {
			return true, nil
		}
		job = fresh
		b, res, berr := w.analysisRules.analysisJobBook(ctx, job.UserID, job)
		if berr != nil {
			code := analysisJobErrorCode(berr)
			return true, w.finishAnalysisJob(ctx, queue, job, code, job.CompletedTasks, job.RemainingTasks)
		}
		// A long job outlives syncs and settings changes: it follows the
		// current ledger and the current model.
		if res.AnalysisKey != job.AnalysisKey {
			job.AnalysisKey = res.AnalysisKey
			job.RemainingTasks = len(b.pending)
			job.TotalTasks = job.CompletedTasks + job.RemainingTasks
		}
		// Unusable rows get one more try after everything else is done.
		failure := string(AnalysisInvalid)
		open := slices.DeleteFunc(slices.Clone(b.pending), func(task *analysisTask) bool { return unusable[task.id()] })
		if len(open) == 0 {
			failure = analysisResent
			open = slices.DeleteFunc(slices.Clone(b.pending), func(task *analysisTask) bool { return resent[task.id()] })
		}
		if len(open) == 0 {
			if len(b.pending) == 0 {
				if job.Reanalyze && job.SummaryState != "completed" {
					return w.runAnalysisSummary(ctx, queue, job, b, lease)
				}
				return true, w.finishAnalysisJob(ctx, queue, job, "", job.TotalTasks, 0)
			}
			return true, w.finishAnalysisJob(ctx, queue, job, string(AnalysisInvalid), analysisCompleted(job, len(b.pending)), len(b.pending))
		}
		batch := firstAccountBatch(open, b.options, w.analysisRules.batchSize, categorization.MaxCompactPromptChars)
		if len(batch) == 0 {
			return true, w.finishAnalysisJob(ctx, queue, job, "ANALYSIS_SETTINGS", job.CompletedTasks, job.RemainingTasks)
		}
		batchIDs := make([]string, len(batch))
		for i, task := range batch {
			batchIDs[i] = task.id()
		}
		now := w.now()
		leaseUntil := now.Add(lease)
		if err := queue.MarkAnalysisTasksProcessing(ctx, job.ID, batchIDs, now, lease); err != nil {
			if errors.Is(err, repository.ErrAnalysisJobInactive) {
				return true, nil
			}
			return true, err
		}
		deferred := make(map[string]bool, len(b.pending)-len(open))
		for _, task := range b.pending {
			deferred[task.id()] = true
		}
		for _, task := range open {
			delete(deferred, task.id())
		}
		budget := 1
		resBatch := *res
		ctxBatch := categorization.WithAnalysisBatch(ctx, categorization.AnalysisBatchInfo{JobID: job.ID, Sequence: job.Batches + 1})
		aerr := w.analysisRules.analyzeWithHook(ctxBatch, job.UserID, b, &budget, deferred, &resBatch, stillRunning(queue, job.ID))
		if aerr != nil {
			if errors.Is(aerr, repository.ErrAnalysisJobInactive) {
				return true, nil
			}
			if ctx.Err() != nil {
				_ = queue.ReleaseAnalysisJobLease(context.WithoutCancel(ctx), job.ID, w.now())
				return false, nil
			}
			if attempts++; temporaryAnalysisFailure(aerr) && attempts < analysisAttempts {
				delay := time.Duration(attempts) * w.retryDelay
				until := w.now().Add(delay + lease)
				if _, err := queue.UpdateAnalysisJobProgress(context.WithoutCancel(ctx), job.ID, job.AnalysisKey, job.CompletedTasks, job.RemainingTasks, job.FailedTasks, job.Batches, w.now(), &until); err != nil {
					return true, err
				}
				select {
				case <-ctx.Done():
				case <-time.After(delay):
				}
				continue
			}
			code := analysisJobErrorCode(aerr)
			var completedIDs []string
			var failedTasks []repository.AnalysisJobTask
			for _, task := range batch {
				if _, saved := b.cache[task.cacheKey]; saved {
					completedIDs = append(completedIDs, task.id())
				} else {
					failedTasks = append(failedTasks, queueTask(task))
				}
			}
			b.pending = slices.DeleteFunc(b.pending, func(task *analysisTask) bool {
				_, saved := b.cache[task.cacheKey]
				return saved
			})
			if !b.daily {
				b.refreshPriorProposals()
			}
			_, _ = queue.CompleteAnalysisTasks(context.WithoutCancel(ctx), job.ID, completedIDs, w.now())
			if ferr := queue.FailAnalysisTasks(context.WithoutCancel(ctx), job.UserID, job.ID, failedTasks, code, w.now()); ferr != nil {
				if errors.Is(ferr, repository.ErrAnalysisJobInactive) {
					return true, nil
				}
				return true, ferr
			}
			job.AnalysisKey = b.analysisKey()
			return true, w.finishAnalysisJob(ctx, queue, job, code, analysisCompleted(job, len(b.pending)), len(b.pending))
		}
		attempts = 0
		var completedIDs []string
		var failedTasks []repository.AnalysisJobTask
		for _, task := range batch {
			if _, saved := b.cache[task.cacheKey]; saved {
				completedIDs = append(completedIDs, task.id())
			} else {
				failedTasks = append(failedTasks, queueTask(task))
				unusable[task.id()] = true
				resent[task.id()] = failure == analysisResent
			}
		}
		if _, err := queue.CompleteAnalysisTasks(context.WithoutCancel(ctx), job.ID, completedIDs, w.now()); err != nil {
			return true, err
		}
		if err := queue.FailAnalysisTasks(context.WithoutCancel(ctx), job.UserID, job.ID, failedTasks, failure, w.now()); err != nil {
			if errors.Is(err, repository.ErrAnalysisJobInactive) {
				return true, nil
			}
			return true, err
		}
		newKey := b.analysisKey()
		remaining := len(b.pending)
		completed := job.TotalTasks - remaining
		if completed < 0 {
			completed = job.CompletedTasks + len(completedIDs)
		}
		failedCount := 0
		for _, task := range b.pending {
			if unusable[task.id()] {
				failedCount++
			}
		}
		updated, uerr := queue.UpdateAnalysisJobProgress(context.WithoutCancel(ctx), job.ID, newKey, completed, remaining, failedCount, job.Batches+1, w.now(), &leaseUntil)
		if uerr != nil {
			return true, uerr
		}
		if updated == nil {
			return true, nil
		}
		if updated.State == "paused" {
			_ = queue.ReleaseAnalysisJobLease(context.WithoutCancel(ctx), job.ID, w.now())
			return true, nil
		}
		if updated.State != "running" {
			return true, nil
		}
		job = updated
	}
	return true, nil
}

// stillRunning stops a request when the owner paused or discarded the job.
func stillRunning(queue repository.ClassificationQueueRepository, jobID int64) func(context.Context) error {
	return func(ctx context.Context) error {
		job, err := queue.GetAnalysisJob(ctx, jobID)
		if err != nil {
			return err
		}
		if job == nil || job.State != "running" {
			return repository.ErrAnalysisJobInactive
		}
		return nil
	}
}

func analysisCompleted(job *model.ClassificationAnalysisJob, remaining int) int {
	if done := job.TotalTasks - remaining; done >= 0 {
		return done
	}
	return job.CompletedTasks
}

// finishAnalysisJob ends a job; code is why it failed, or "" when it completed.
func (w *AutoClassificationWorker) finishAnalysisJob(ctx context.Context, queue repository.ClassificationQueueRepository, job *model.ClassificationAnalysisJob, code string, completed, remaining int) error {
	state := "completed"
	if code != "" {
		state = "failed"
	}
	finished, err := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, state, code, job.AnalysisKey,
		completed, remaining, remaining, job.Batches, w.now())
	if err == nil && finished != nil {
		log.Printf("categorization: analysis job id=%d user=%d state=%s completed=%d remaining=%d batches=%d error=%s",
			finished.ID, finished.UserID, finished.State, finished.CompletedTasks, finished.RemainingTasks, finished.Batches, code)
	}
	return err
}

// runAnalysisSummary makes the one additional global category review request
// for a completed re-analysis. Candidate results stay saved if it fails, and
// an owner retry runs only this summary step.
func (w *AutoClassificationWorker) runAnalysisSummary(ctx context.Context, queue repository.ClassificationQueueRepository, job *model.ClassificationAnalysisJob, b *patternBook, lease time.Duration) (bool, error) {
	begun, err := queue.BeginAnalysisJobSummary(ctx, job.ID, w.now(), lease)
	if err != nil {
		return true, err
	}
	if begun == nil {
		return true, nil
	}
	job = begun
	summaryCtx := categorization.WithAnalysisBatch(ctx, categorization.AnalysisBatchInfo{JobID: job.ID, Sequence: job.Batches + 1})
	suggestions, err := w.analysisRules.reviewGlobalCategories(summaryCtx, job.UserID, b, stillRunning(queue, job.ID))
	if err != nil {
		if errors.Is(err, repository.ErrAnalysisJobInactive) {
			return true, nil
		}
		if ctx.Err() != nil {
			_ = queue.SetAnalysisJobSummaryWaiting(context.WithoutCancel(ctx), job.ID, "", w.now())
			_ = queue.ReleaseAnalysisJobLease(context.WithoutCancel(ctx), job.ID, w.now())
			return false, nil
		}
		code := analysisJobErrorCode(err)
		var failure AnalysisFailure
		attempted := errors.As(err, &failure)
		if attempted {
			job.Batches++
		}
		if _, ferr := queue.FailAnalysisJobSummary(context.WithoutCancel(ctx), job.ID, code, job.Batches, w.now()); ferr != nil {
			return true, ferr
		}
		return true, w.finishAnalysisJob(ctx, queue, job, code, job.TotalTasks, 0)
	}
	job.Batches++
	encoded, err := encodeCategorySuggestions(suggestions)
	if err != nil {
		code := "ANALYSIS_SAVE"
		_, _ = queue.FailAnalysisJobSummary(context.WithoutCancel(ctx), job.ID, code, job.Batches, w.now())
		return true, w.finishAnalysisJob(ctx, queue, job, code, job.TotalTasks, 0)
	}
	completed, err := queue.CompleteAnalysisJobSummary(context.WithoutCancel(ctx), job.ID, encoded, job.Batches, w.now())
	if err != nil {
		return true, err
	}
	if completed != nil && (completed.State == "paused" || completed.State == "discarded") {
		return true, nil
	}
	return true, w.finishAnalysisJob(ctx, queue, job, "", job.TotalTasks, 0)
}
