package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// AnalysisJobView is the browser-safe progress view of a persisted manual
// analysis job. Group counts track analysis tasks, not ledger rows.
type AnalysisJobView struct {
	ID                   int64      `json:"id"`
	State                string     `json:"state"`
	Reanalyze            bool       `json:"reanalyze,omitempty"`
	Since                *time.Time `json:"since,omitempty"`
	ClassificationPrompt string     `json:"classification_prompt,omitempty"`
	TotalGroups          int        `json:"total_groups"`
	CompletedGroups      int        `json:"completed_groups"`
	RemainingGroups      int        `json:"remaining_groups"`
	FailedGroups         int        `json:"failed_groups"`
	Batches              int        `json:"batches,omitempty"`
	SummaryState         string     `json:"summary_state,omitempty"`
	SummaryError         string     `json:"summary_error,omitempty"`
	DiscardedAt          *time.Time `json:"discarded_at,omitempty"`
	DiscardNote          string     `json:"discard_note,omitempty"`
	ErrorCode            string     `json:"error_code,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

func analysisJobView(job *model.ClassificationAnalysisJob) *AnalysisJobView {
	if job == nil {
		return nil
	}
	view := &AnalysisJobView{
		ID: job.ID, State: job.State, Reanalyze: job.Reanalyze, Since: job.Since,
		ClassificationPrompt: job.ClassificationPrompt,
		TotalGroups:          job.TotalTasks, CompletedGroups: job.CompletedTasks,
		RemainingGroups: job.RemainingTasks, FailedGroups: job.FailedTasks,
		Batches: job.Batches, SummaryState: job.SummaryState,
		DiscardedAt: job.DiscardedAt,
		CreatedAt:   job.CreatedAt, UpdatedAt: job.UpdatedAt,
	}
	if job.DiscardNote != nil {
		view.DiscardNote = *job.DiscardNote
	}
	if job.SummaryError != nil {
		view.SummaryError = *job.SummaryError
	}
	if job.LastError != nil {
		view.ErrorCode = *job.LastError
	}
	return view
}

func (s *CategorizationRuleService) LatestAnalysisJob(ctx context.Context, uid int64) (*AnalysisJobView, error) {
	repo := repository.NewClassificationQueueRepository(s.db)
	job, err := repo.LatestAnalysisJob(ctx, uid)
	if err != nil {
		return nil, err
	}
	return analysisJobView(job), nil
}

func (s *CategorizationRuleService) PauseAnalysisJob(ctx context.Context, uid int64) (*AnalysisJobView, error) {
	repo := repository.NewClassificationQueueRepository(s.db)
	job, err := repo.PauseAnalysisJob(ctx, uid, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return analysisJobView(job), nil
}

func (s *CategorizationRuleService) ResumeAnalysisJob(ctx context.Context, uid int64, retry bool) (*AnalysisJobView, error) {
	repo := repository.NewClassificationQueueRepository(s.db)
	job, err := repo.ResumeAnalysisJob(ctx, uid, retry, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if job != nil && job.State == "running" {
		NotifyClassificationWork()
	}
	return analysisJobView(job), nil
}

// DiscardAnalysisJob abandons one owner-identified manual analysis round:
// future batches stop, only that round's queue and owned cached answers are
// removed, and applied decisions, undo history, budget usage and automatic
// classification stay untouched. Legacy rows without round ownership keep
// shared cached suggestions and carry an explanation.
func (s *CategorizationRuleService) DiscardAnalysisJob(ctx context.Context, uid, jobID int64) (*AnalysisJobView, error) {
	if s.db == nil || jobID <= 0 {
		return nil, ErrAnalysisJobNotFound
	}
	repo := repository.NewClassificationQueueRepository(s.db)
	job, err := repo.DiscardAnalysisJob(ctx, uid, jobID, time.Now().UTC())
	if err != nil {
		if errors.Is(err, repository.ErrAnalysisJobNotFound) {
			return nil, ErrAnalysisJobNotFound
		}
		return nil, err
	}
	return analysisJobView(job), nil
}

// attachAnalysisRound exposes the latest round identity/status for Organize's
// in-place Discard control. A discarded legacy round still surfaces its note
// when old unowned suggestions remain visible.
func (s *CategorizationRuleService) attachAnalysisRound(ctx context.Context, uid int64, res *ApplyResult) {
	if res == nil || s.db == nil {
		return
	}
	latest, err := repository.NewClassificationQueueRepository(s.db).LatestAnalysisJob(ctx, uid)
	if err != nil || latest == nil {
		return
	}
	if latest.State == "discarded" {
		if latest.DiscardNote != nil {
			res.DiscardNote = *latest.DiscardNote
		}
		return
	}
	res.AnalysisRound = analysisJobView(latest)
}

// StartAnalysisJob validates a confirmed Organize analysis preview once,
// persists its pending tasks in the classification queue and wakes the
// background worker. Repeating the start while a job is active returns the
// existing job without adding tasks or paid calls.
func (s *CategorizationRuleService) StartAnalysisJob(ctx context.Context, uid int64, req PatternRequest) (ApplyResult, error) {
	res := ApplyResult{DryRun: true, ReanalyzeSince: req.Since}
	if s.db == nil {
		logPatternChanged(uid, "analysis_missing_database", "selected", 0)
		return res, ErrPatternChanged
	}
	repo := repository.NewClassificationQueueRepository(s.db)
	if active, err := repo.ActiveAnalysisJob(ctx, uid); err != nil {
		return res, err
	} else if active != nil {
		res.AnalysisJob = analysisJobView(active)
		res.AnalysisKey = active.AnalysisKey
		res.ReanalyzeSince = active.Since
		res.ClassificationPrompt = active.ClassificationPrompt
		res.PendingPatterns = active.RemainingTasks
		return res, nil
	}
	if !req.Reanalyze {
		req.Since = nil
	} else if req.Since == nil {
		logPatternChanged(uid, "analysis_missing_since", "selected", 0)
		return res, ErrPatternChanged
	} else if req.Since.IsZero() {
		logPatternChanged(uid, "analysis_since_zero", "selected", 0)
		return res, ErrPatternChanged
	} else if req.Since.After(time.Now().UTC()) {
		logPatternChanged(uid, "analysis_since_future", "selected", 0)
		return res, ErrPatternChanged
	}
	res.ReanalyzeSince = req.Since
	if draft := strings.TrimSpace(req.ClassificationPrompt); draft != "" && draft != categorization.DefaultGuidance {
		if req.Since == nil || !req.Reanalyze || len(draft) > 8192 {
			logPatternChanged(uid, "analysis_prompt_invalid", "prompt_bytes", len(draft), "selected", 0)
			return res, ErrPatternChanged
		}
		res.ClassificationPrompt = draft
	}
	b, err := s.patterns(ctx, uid, false, req.Since, &res)
	if err != nil {
		return res, err
	}
	if b.config == nil || (s.settings == nil && s.globalSettings == nil) || s.batchSize <= 0 {
		return res, ErrCategorizationSettings
	}
	res.AnalysisKey = b.analysisKey()
	if req.AnalysisKey == "" || req.AnalysisKey != res.AnalysisKey {
		logPatternChanged(uid, "analysis_key_mismatch", "pending_patterns", len(b.pending), "selected", 0)
		return res, ErrPatternChanged
	}
	res.PendingPatterns = len(b.pending)
	if b.since != nil && b.config != nil {
		res.Estimate = b.estimate(s.batchSize)
	}
	tasks := make([]repository.AnalysisJobTask, 0, len(b.pending))
	for _, task := range b.pending {
		tasks = append(tasks, queueTask(task))
	}
	spec := repository.AnalysisJobSpec{
		Reanalyze: req.Reanalyze, Since: req.Since,
		ClassificationPrompt: res.ClassificationPrompt, AnalysisKey: res.AnalysisKey,
	}
	job, created, err := repo.CreateAnalysisJob(ctx, uid, spec, tasks, time.Now().UTC())
	if err != nil {
		return res, err
	}
	res.AnalysisJob = analysisJobView(job)
	res.AnalysisKey = job.AnalysisKey
	if job.State == "completed" {
		res.PendingPatterns = 0
	}
	if created && job.State == "running" {
		NotifyClassificationWork()
	}
	return res, nil
}

func (s *CategorizationRuleService) analysisJobBook(ctx context.Context, uid int64, job *model.ClassificationAnalysisJob) (*patternBook, *ApplyResult, error) {
	res := &ApplyResult{DryRun: true, ReanalyzeSince: job.Since}
	if draft := strings.TrimSpace(job.ClassificationPrompt); draft != "" && draft != categorization.DefaultGuidance {
		res.ClassificationPrompt = draft
	}
	b, err := s.patterns(ctx, uid, false, job.Since, res)
	if err != nil {
		return nil, res, err
	}
	if b.config == nil || (s.settings == nil && s.globalSettings == nil) || s.batchSize <= 0 {
		return nil, res, ErrCategorizationSettings
	}
	res.AnalysisKey = b.analysisKey()
	res.PendingPatterns = len(b.pending)
	return b, res, nil
}
