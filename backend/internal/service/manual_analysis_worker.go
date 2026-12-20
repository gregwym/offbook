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
// It is stored with the task, so a pause, a restart or a new budget day does not
// add tries; only the owner's Try again clears it.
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
	case errors.Is(err, errAnalysisBudget):
		return "ANALYSIS_BUDGET"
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
		if w.maxCalls > 0 {
			remaining, err := queue.RemainingCalls(ctx, w.now().Format("2006-01-02"), w.maxCalls)
			if err != nil {
				return err
			}
			if remaining <= 0 {
				return nil
			}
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
// restart and budget exhaustion converge on the same stored progress.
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
			remaining := job.RemainingTasks
			finished, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "failed", code, job.AnalysisKey,
				job.CompletedTasks, remaining, remaining, job.Batches, w.now())
			if ferr != nil {
				return true, ferr
			}
			if finished != nil {
				log.Printf("categorization: analysis job id=%d user=%d state=%s completed=%d remaining=%d failed=%d batches=%d error=%s",
					finished.ID, finished.UserID, finished.State, finished.CompletedTasks, finished.RemainingTasks, finished.FailedTasks, finished.Batches, code)
			}
			return true, nil
		}
		// A long job outlives ordinary syncs, so it follows the current ledger.
		// Only AI settings confirmed after the start end it.
		if res.AnalysisKey != job.AnalysisKey && !b.config.CategorizeSince.After(job.CreatedAt) {
			job.AnalysisKey = res.AnalysisKey
			job.RemainingTasks = len(b.pending)
			job.TotalTasks = job.CompletedTasks + job.RemainingTasks
		}
		if res.AnalysisKey != job.AnalysisKey {
			remaining := len(b.pending)
			completed := job.TotalTasks - remaining
			if completed < 0 {
				completed = job.CompletedTasks
			}
			finished, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "failed", "PATTERN_CHANGED", job.AnalysisKey,
				completed, remaining, remaining, job.Batches, w.now())
			if ferr != nil {
				return true, ferr
			}
			if finished != nil {
				log.Printf("categorization: analysis job id=%d user=%d check=analysis_key_mismatch state=%s completed=%d remaining=%d failed=%d batches=%d error=PATTERN_CHANGED",
					finished.ID, finished.UserID, finished.State, finished.CompletedTasks, finished.RemainingTasks, finished.FailedTasks, finished.Batches)
			}
			return true, nil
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
				finished, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "completed", "", job.AnalysisKey,
					job.TotalTasks, 0, 0, job.Batches, w.now())
				if ferr != nil {
					return true, ferr
				}
				if finished != nil {
					log.Printf("categorization: analysis job id=%d user=%d state=%s completed=%d remaining=%d failed=%d batches=%d",
						finished.ID, finished.UserID, finished.State, finished.CompletedTasks, finished.RemainingTasks, finished.FailedTasks, finished.Batches)
				}
				return true, nil
			}
			completed := job.TotalTasks - len(b.pending)
			if completed < 0 {
				completed = job.CompletedTasks
			}
			finished, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "failed", string(AnalysisInvalid), job.AnalysisKey,
				completed, len(b.pending), len(b.pending), job.Batches, w.now())
			if ferr != nil {
				return true, ferr
			}
			if finished != nil {
				log.Printf("categorization: analysis job id=%d user=%d state=%s completed=%d remaining=%d failed=%d batches=%d error=%s",
					finished.ID, finished.UserID, finished.State, finished.CompletedTasks, finished.RemainingTasks, finished.FailedTasks, finished.Batches, AnalysisInvalid)
			}
			return true, nil
		}
		batch := firstAccountBatch(open, b.options, w.analysisRules.batchSize, categorization.MaxCompactPromptChars)
		if len(batch) == 0 {
			_, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "failed", "ANALYSIS_SETTINGS", job.AnalysisKey,
				job.CompletedTasks, job.RemainingTasks, job.RemainingTasks, job.Batches, w.now())
			return true, ferr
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
		reserve := func(callCtx context.Context) error {
			fresh, ferr := queue.GetAnalysisJob(callCtx, job.ID)
			if ferr != nil {
				return ferr
			}
			if fresh == nil || fresh.State != "running" {
				return repository.ErrAnalysisJobInactive
			}
			ok, rerr := queue.ReserveCall(callCtx, w.now().Format("2006-01-02"), w.maxCalls, w.now())
			if rerr != nil {
				return rerr
			}
			if !ok {
				return errAnalysisBudget
			}
			return nil
		}
		aerr := w.analysisRules.analyzeWithHook(ctxBatch, job.UserID, b, &budget, deferred, &resBatch, reserve)
		if aerr != nil {
			if errors.Is(aerr, repository.ErrAnalysisJobInactive) {
				return true, nil
			}
			if ctx.Err() != nil {
				_ = queue.ReleaseAnalysisJobLease(context.WithoutCancel(ctx), job.ID, w.now())
				return false, nil
			}
			if errors.Is(aerr, errAnalysisBudget) {
				_ = queue.SetAnalysisJobWaiting(context.WithoutCancel(ctx), job.ID, "ANALYSIS_BUDGET", w.now())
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
			newKey := b.analysisKey()
			_, _ = queue.CompleteAnalysisTasks(context.WithoutCancel(ctx), job.ID, completedIDs, w.now())
			if ferr := queue.FailAnalysisTasks(context.WithoutCancel(ctx), job.UserID, job.ID, failedTasks, code, w.now()); ferr != nil {
				if errors.Is(ferr, repository.ErrAnalysisJobInactive) {
					return true, nil
				}
				return true, ferr
			}
			remaining := len(b.pending)
			completed := job.TotalTasks - remaining
			if completed < 0 {
				completed = job.CompletedTasks
			}
			finished, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "failed", code, newKey,
				completed, remaining, remaining, job.Batches, w.now())
			if ferr != nil {
				return true, ferr
			}
			if finished != nil {
				log.Printf("categorization: analysis job id=%d user=%d state=%s completed=%d remaining=%d failed=%d batches=%d error=%s",
					finished.ID, finished.UserID, finished.State, finished.CompletedTasks, finished.RemainingTasks, finished.FailedTasks, finished.Batches, code)
			}
			return true, nil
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
	batches := job.Batches
	summaryCtx := categorization.WithAnalysisBatch(ctx, categorization.AnalysisBatchInfo{JobID: job.ID, Sequence: batches + 1})
	reserve := func(callCtx context.Context) error {
		fresh, ferr := queue.GetAnalysisJob(callCtx, job.ID)
		if ferr != nil {
			return ferr
		}
		if fresh == nil || fresh.State != "running" {
			return repository.ErrAnalysisJobInactive
		}
		ok, rerr := queue.ReserveCall(callCtx, w.now().Format("2006-01-02"), w.maxCalls, w.now())
		if rerr != nil {
			return rerr
		}
		if !ok {
			return errAnalysisBudget
		}
		return nil
	}
	suggestions, err := w.analysisRules.reviewGlobalCategories(summaryCtx, job.UserID, b, reserve)
	if err != nil {
		if errors.Is(err, repository.ErrAnalysisJobInactive) {
			return true, nil
		}
		if ctx.Err() != nil {
			_ = queue.SetAnalysisJobSummaryWaiting(context.WithoutCancel(ctx), job.ID, "", w.now())
			_ = queue.ReleaseAnalysisJobLease(context.WithoutCancel(ctx), job.ID, w.now())
			return false, nil
		}
		if errors.Is(err, errAnalysisBudget) {
			_ = queue.SetAnalysisJobSummaryWaiting(context.WithoutCancel(ctx), job.ID, "ANALYSIS_BUDGET", w.now())
			return false, nil
		}
		code := analysisJobErrorCode(err)
		var failure AnalysisFailure
		attempted := errors.As(err, &failure)
		if attempted {
			batches++
		}
		if _, ferr := queue.FailAnalysisJobSummary(context.WithoutCancel(ctx), job.ID, code, batches, w.now()); ferr != nil {
			return true, ferr
		}
		finished, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "failed", code, job.AnalysisKey,
			job.TotalTasks, 0, 0, batches, w.now())
		if ferr != nil {
			return true, ferr
		}
		if finished != nil {
			log.Printf("categorization: analysis job id=%d user=%d state=%s completed=%d remaining=%d failed=%d batches=%d error=%s summary=failed",
				finished.ID, finished.UserID, finished.State, finished.CompletedTasks, finished.RemainingTasks, finished.FailedTasks, finished.Batches, code)
		}
		return true, nil
	}
	batches++
	encoded, err := encodeCategorySuggestions(suggestions)
	if err != nil {
		code := "ANALYSIS_SAVE"
		_, _ = queue.FailAnalysisJobSummary(context.WithoutCancel(ctx), job.ID, code, batches, w.now())
		finished, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "failed", code, job.AnalysisKey,
			job.TotalTasks, 0, 0, batches, w.now())
		if ferr != nil {
			return true, ferr
		}
		_ = finished
		return true, nil
	}
	completed, err := queue.CompleteAnalysisJobSummary(context.WithoutCancel(ctx), job.ID, encoded, batches, w.now())
	if err != nil {
		return true, err
	}
	if completed != nil && (completed.State == "paused" || completed.State == "discarded") {
		return true, nil
	}
	finished, ferr := queue.FinishAnalysisJob(context.WithoutCancel(ctx), job.ID, "completed", "", job.AnalysisKey,
		job.TotalTasks, 0, 0, batches, w.now())
	if ferr != nil {
		return true, ferr
	}
	if finished != nil {
		log.Printf("categorization: analysis job id=%d user=%d state=%s completed=%d remaining=%d failed=%d batches=%d suggestions=%d summary=completed",
			finished.ID, finished.UserID, finished.State, finished.CompletedTasks, finished.RemainingTasks, finished.FailedTasks, finished.Batches, len(suggestions))
	}
	return true, nil
}
