package organize

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const (
	// settleDelay lets the change that woke the worker commit, and lets the
	// rest of an import arrive.
	settleDelay = 5 * time.Second
	lookAgain   = 10 * time.Minute
)

// Start begins or continues the owner's run. With everything it asks again
// about every transaction and replaces the run before it. Otherwise it continues where the last run stopped, including
// answers that could not be read.
func (s *Service) Start(ctx context.Context, uid int64, everything bool) (*model.ClassificationRun, error) {
	target, err := s.target(ctx)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, service.ErrCategorizationSettings
	}
	run, err := s.runs.OwnerRun(ctx, uid)
	if err != nil {
		return nil, err
	}
	switch {
	case everything:
		declined := dismissed(savedSuggestions(run))
		run = s.everything(uid)
		if len(declined) > 0 {
			for i := range declined {
				declined[i].Carried = true
			}
			raw, err := json.Marshal(declined)
			if err != nil {
				return nil, err
			}
			run.Suggestions = new(string(raw))
		}
		if err := s.runs.DeleteOwnerRun(ctx, uid); err != nil {
			return nil, err
		}
	case run == nil:
		run = &model.ClassificationRun{UserID: uid, Trigger: model.ClassifyOwner}
	default:
		if err := s.runs.ForgetUnusable(ctx, run.ID); err != nil {
			return nil, err
		}
	}
	b, err := s.load(ctx, uid, run, nil)
	if err != nil {
		return nil, err
	}
	pending := len(b.pending())
	if run.ID == 0 {
		run.State, run.Total, run.Remaining = model.RunRunning, pending, pending
		if err := s.runs.CreateRun(ctx, run); err != nil {
			// A second click got there first.
			if other, e := s.runs.OwnerRun(ctx, uid); e == nil && other != nil {
				return other, nil
			}
			return nil, err
		}
	} else if _, err := s.runs.UpdateRun(ctx, run.ID, []string{model.RunPaused, model.RunFailed, model.RunDone}, map[string]any{
		"state": model.RunRunning, "total": pending, "remaining": pending, "failed": 0, "error_code": "",
	}); err != nil {
		return nil, err
	}
	service.NotifyClassificationWork()
	return s.runs.OwnerRun(ctx, uid)
}

// everything is a run that asks about every transaction from now on.
func (s *Service) everything(uid int64) *model.ClassificationRun {
	return &model.ClassificationRun{
		UserID: uid, Trigger: model.ClassifyOwner, Since: new(s.now().UTC().Truncate(time.Microsecond)),
	}
}

// Progress returns the owner's run, or nil.
func (s *Service) Progress(ctx context.Context, uid int64) (*model.ClassificationRun, error) {
	return s.runs.OwnerRun(ctx, uid)
}

// Pause stops the owner's run after the request in flight.
func (s *Service) Pause(ctx context.Context, uid int64) (*model.ClassificationRun, error) {
	run, err := s.runs.OwnerRun(ctx, uid)
	if err != nil || run == nil {
		return nil, err
	}
	if _, err := s.runs.UpdateRun(ctx, run.ID, []string{model.RunRunning}, map[string]any{"state": model.RunPaused}); err != nil {
		return nil, err
	}
	return s.runs.OwnerRun(ctx, uid)
}

// Discard forgets the owner's run and its suggestions. Categories already
// applied stay.
func (s *Service) Discard(ctx context.Context, uid int64) error {
	return s.runs.DeleteOwnerRun(ctx, uid)
}

// Work runs until ctx ends. It is the only place that asks the model about
// the ledger. All state lives in the database, so a restart continues where
// it stopped.
func (s *Service) Work(ctx context.Context) {
	if err := s.runs.StopAutoRuns(ctx); err != nil {
		log.Printf("[job] classification: %v", err)
	}
	ticker := time.NewTicker(lookAgain)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.Pass(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[job] classification: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		case <-service.ClassificationWake():
		}
	}
}

// errYield hands the worker from automatic work to a run the owner waits for.
var errYield = errors.New("the owner started a run")

// Pass does all the work there is right now: what the owner started first,
// then new transactions.
func (s *Service) Pass(ctx context.Context) error {
	for {
		runs, err := s.runs.RunningOwnerRuns(ctx)
		if err != nil {
			return err
		}
		for i := range runs {
			if err := s.ownerRun(ctx, &runs[i]); err != nil {
				return err
			}
		}
		s.pause(ctx, settleDelay)
		if err := s.auto(ctx); !errors.Is(err, errYield) {
			return err
		}
	}
}

func (s *Service) ownerRun(ctx context.Context, run *model.ClassificationRun) error {
	err := s.askAll(ctx, run, func() (*book, error) { return s.load(ctx, run.UserID, run, nil) }, nil)
	if err == nil && run.Since != nil && !reviewed(run) {
		if err := s.review(ctx, run); err != nil {
			// The transactions are done; suggestions for the category list
			// itself are a bonus.
			log.Printf("[job] classification: category review run=%d: %v", run.ID, err)
		}
	}
	return s.finish(ctx, run, err)
}

// reviewed reports whether the run already asked about the category list.
func reviewed(run *model.ClassificationRun) bool {
	return run.Suggestions != nil && !slices.ContainsFunc(savedSuggestions(run), func(f savedSuggestion) bool { return f.Carried })
}

func (s *Service) finish(ctx context.Context, run *model.ClassificationRun, err error) error {
	if ctx.Err() != nil {
		// Shutting down. An owner's run stays running and continues later.
		return ctx.Err()
	}
	if errors.Is(err, errStopped) {
		return nil
	}
	changes := map[string]any{"state": model.RunDone}
	if err != nil {
		log.Printf("[job] classification: run=%d stopped: %v", run.ID, err)
		changes = map[string]any{"state": model.RunFailed, "error_code": failure(err)}
	}
	_, err = s.runs.UpdateRun(ctx, run.ID, []string{model.RunRunning}, changes)
	return err
}

// errStopped means the run was paused or discarded.
var errStopped = errors.New("run stopped")

// askAll sends every open question of a run. The ledger is read again before
// each request, so a category created or a transaction settled meanwhile
// counts, and so does a changed AI connection. before runs ahead of every
// request, repeated ones included, and may stop the run.
func (s *Service) askAll(ctx context.Context, run *model.ClassificationRun, load func() (*book, error), before func() error) error {
	size := max(s.Batch, 1)
	for {
		b, err := load()
		if err != nil {
			return err
		}
		if b.target == nil {
			return service.AnalysisSettings
		}
		pending := b.pending()
		run.Remaining, run.Failed, run.Total = len(pending), b.failed(), max(run.Total, len(pending))
		progress := map[string]any{"remaining": run.Remaining, "failed": run.Failed, "total": run.Total}
		if len(pending) == 0 {
			_, err := s.runs.UpdateRun(ctx, run.ID, []string{model.RunRunning}, progress)
			return err
		}
		// One request never needs more than the first account's questions.
		next := pending[:min(len(pending), size)]
		if err := s.prepare(ctx, b, next); err != nil {
			return err
		}
		next = b.batch(next, size)
		claim := func() error {
			if before != nil {
				if err := before(); err != nil {
					return err
				}
			}
			run.Calls++
			progress["calls"] = run.Calls
			ok, err := s.runs.UpdateRun(ctx, run.ID, []string{model.RunRunning}, progress)
			if err != nil || !ok {
				return errors.Join(err, errStopped)
			}
			return nil
		}
		asked := categorization.WithAnalysisBatch(ctx, categorization.AnalysisBatchInfo{JobID: run.ID, Sequence: run.Calls + 1})
		answers, sent := s.send(asked, b, next, claim)
		if errors.Is(sent, service.AnalysisTruncated) {
			// The reply did not fit. Ask for less at a time.
			sent, size = nil, max(len(next)/2, 1)
			if len(next) == 1 {
				unreadable := b.answer(next[0].question, categorization.Verdict{Reason: categorization.NoSuggestionReason}, s.now())
				unreadable.Unusable = true
				answers = []model.ClassificationAnswer{unreadable}
			}
		}
		for i := range answers {
			answers[i].RunID = run.ID
		}
		if ok, err := s.runs.SaveAnswers(ctx, run.ID, answers); err != nil || !ok {
			return errors.Join(err, errStopped)
		}
		if sent != nil {
			return sent
		}
	}
}

// auto classifies transactions added since automatic classification was
// switched on.
func (s *Service) auto(ctx context.Context) error {
	target, err := s.target(ctx)
	if err != nil || target == nil || target.Since == nil {
		return err
	}
	users, err := s.runs.UsersWithNewRows(ctx, *target.Since)
	if err != nil {
		return err
	}
	for _, uid := range users {
		if err := s.autoUser(ctx, uid, *target.Since); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) autoUser(ctx context.Context, uid int64, since time.Time) error {
	last, err := s.runs.LastAutoRun(ctx, uid)
	if err != nil {
		return err
	}
	if last != nil && last.State == model.RunFailed && s.now().Before(last.UpdatedAt.Add(retryAfter(last.ErrorCode))) {
		return nil
	}
	// Automatic runs share the answers of the owner's current run.
	owner, err := s.runs.OwnerRun(ctx, uid)
	if err != nil {
		return err
	}
	load := func() (*book, error) {
		rows, err := s.runs.NewRows(ctx, uid, since)
		if err != nil {
			return nil, err
		}
		if rows == nil {
			rows = []model.Transaction{}
		}
		b, err := s.load(ctx, uid, owner, rows)
		if err != nil {
			return nil, err
		}
		return b, s.settle(ctx, b)
	}
	b, err := load()
	if err != nil || b.target == nil || len(b.pending()) == 0 {
		return err
	}
	// Calls count for the day their run began, so no run outlives its day.
	day := s.now().UTC().Truncate(24 * time.Hour)
	before := func() error {
		used, err := s.runs.AutoCallsSince(ctx, day)
		if err != nil {
			return err
		}
		if used >= s.DailyCalls || !s.now().UTC().Before(day.Add(24*time.Hour)) {
			return errStopped
		}
		waiting, err := s.runs.RunningOwnerRuns(ctx)
		if err == nil && len(waiting) > 0 {
			err = errYield
		}
		return err
	}
	if err := before(); err != nil {
		if errors.Is(err, errStopped) {
			return nil
		}
		return err
	}
	run := &model.ClassificationRun{UserID: uid, Trigger: model.ClassifyAuto, State: model.RunRunning}
	if err := s.runs.CreateRun(ctx, run); err != nil {
		return err
	}
	err = s.askAll(ctx, run, load, before)
	if errors.Is(err, errStopped) || errors.Is(err, errYield) {
		// The rest waits for tomorrow, or for the owner's run.
		stopped := s.finish(ctx, run, nil)
		if errors.Is(err, errYield) {
			return errors.Join(stopped, err)
		}
		return stopped
	}
	return s.finish(ctx, run, err)
}

// retryAfter is how long automatic runs wait after a failure. Trouble at the
// provider passes; a refused key or an empty balance needs the owner.
func retryAfter(code string) time.Duration {
	if temporary(service.AnalysisFailure(code)) {
		return 30 * time.Minute
	}
	return 24 * time.Hour
}

// Estimate is the expected size of a run that asks about everything. Tokens
// are approximate, about four characters each.
type Estimate struct {
	Questions    int    `json:"questions"`
	Calls        int    `json:"calls"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	Effort       string `json:"effort"`
}

func (s *Service) Estimate(ctx context.Context, uid int64) (*Estimate, error) {
	b, err := s.load(ctx, uid, s.everything(uid), nil)
	if err != nil {
		return nil, err
	}
	if b.target == nil {
		return nil, service.ErrCategorizationSettings
	}
	asks := b.pending()
	if err := s.prepare(ctx, b, asks); err != nil {
		return nil, err
	}
	input, _, err := s.reviewInput(ctx, b)
	if err != nil {
		return nil, err
	}
	out := &Estimate{Questions: len(asks), Effort: b.target.Effort, Calls: 1}
	chars := len(categorization.CategoryReviewSystemPrompt) + len(categorization.BuildCategoryReviewPrompt(input))
	system := len(categorization.SystemPrompt(b.preferences))
	for rest := asks; len(rest) > 0; out.Calls++ {
		next := b.batch(rest, max(s.Batch, 1))
		candidates := make([]categorization.Candidate, len(next))
		for i, a := range next {
			candidates[i] = a.candidate
		}
		chars += system + len(categorization.BuildCompactPrompt(candidates, b.options))
		rest = rest[len(next):]
	}
	out.InputTokens = chars / 4
	out.OutputTokens = categorization.EstimatedCategoryReviewOutput + out.Questions*categorization.EstimatedOutputPerPattern +
		out.Calls*categorization.ReasoningAllowance(b.target.Effort)
	return out, nil
}

// review asks once, after a run over everything, whether the category list
// itself should change.
func (s *Service) review(ctx context.Context, run *model.ClassificationRun) error {
	b, err := s.load(ctx, run.UserID, run, nil)
	if err != nil {
		return err
	}
	if b.target == nil {
		return service.AnalysisSettings
	}
	client, err := s.client(b)
	if err != nil {
		return err
	}
	reviewer, ok := client.(categorization.CategoryReviewer)
	if !ok {
		return nil
	}
	input, _, err := s.reviewInput(ctx, b)
	if err != nil {
		return err
	}
	var found []categorization.CategoryReviewSuggestion
	if err := s.retry(ctx, func() (err error) {
		found, err = reviewer.ReviewCategories(ctx, input)
		return err
	}); err != nil {
		return err
	}
	all := dismissed(savedSuggestions(run))
	for i := range all {
		all[i].Carried = false
	}
	for _, f := range found {
		all = append(all, savedSuggestion{CategoryReviewSuggestion: f})
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	_, err = s.runs.UpdateRun(ctx, run.ID, []string{model.RunRunning}, map[string]any{"suggestions": string(raw), "calls": run.Calls + 1})
	return err
}
