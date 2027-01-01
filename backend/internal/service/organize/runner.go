package organize

import (
	"context"
	"encoding/json"
	"errors"
	"log"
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
		run = s.everything(uid)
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
	b, err := s.load(ctx, uid, run, false)
	if err != nil {
		return nil, err
	}
	b.count(run)
	if run.ID == 0 {
		run.State = model.RunRunning
		if err := s.runs.CreateRun(ctx, run); err != nil {
			// A second click got there first.
			if other, e := s.Progress(ctx, uid); e == nil && other != nil {
				return other, nil
			}
			return nil, err
		}
	} else if _, err := s.runs.UpdateRun(ctx, run.ID, []string{model.RunPaused, model.RunFailed, model.RunDone}, map[string]any{
		"state": model.RunRunning, "total": run.Total, "remaining": run.Remaining, "failed": run.Failed, "error_code": "",
	}); err != nil {
		return nil, err
	}
	service.NotifyClassificationWork()
	return s.Progress(ctx, uid)
}

// everything is a run that asks about every transaction from now on.
func (s *Service) everything(uid int64) *model.ClassificationRun {
	return &model.ClassificationRun{
		UserID: uid, Trigger: model.ClassifyOwner, Since: new(s.now().UTC().Truncate(time.Microsecond)),
	}
}

// Progress returns the owner's run and how far it is, or nil.
func (s *Service) Progress(ctx context.Context, uid int64) (*model.ClassificationRun, error) {
	run, err := s.runs.OwnerRun(ctx, uid)
	if err != nil || run == nil {
		return nil, err
	}
	b, err := s.load(ctx, uid, run, false)
	if err != nil {
		return nil, err
	}
	b.count(run)
	return run, nil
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
	return s.Progress(ctx, uid)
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
			if err != nil {
				return err
			}
			if err := s.nameCSV(ctx); err != nil && ctx.Err() == nil {
				log.Printf("[job] csv display names: %v", err)
			}
			return nil
		}
	}
}

func (s *Service) ownerRun(ctx context.Context, run *model.ClassificationRun) error {
	err := s.askAll(ctx, run, func() (*book, error) { return s.load(ctx, run.UserID, run, false) }, nil)
	if err == nil && run.Since != nil && run.Suggestions == nil {
		if err := s.review(ctx, run); err != nil {
			// The transactions are done; suggestions for the category list
			// itself are a bonus.
			log.Printf("[job] classification: category review run=%d: %v", run.ID, err)
		}
	}
	return s.finish(ctx, run, err)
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
// each request, so a category created, a transaction settled or an
// account hidden meanwhile counts, and so does a changed AI connection. before runs ahead of every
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
		b.count(run)
		progress := map[string]any{"remaining": run.Remaining, "failed": run.Failed, "total": run.Total}
		if len(pending) == 0 {
			_, err := s.runs.UpdateRun(ctx, run.ID, []string{model.RunRunning}, progress)
			return err
		}
		// One request never needs more than the first account's questions.
		next := pending[:min(len(pending), size)]
		if err := s.prepare(ctx, b, next); err != nil {
			if errors.Is(s.stillHidden(ctx, b.hidden), errHiddenChanged) {
				continue
			}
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
			sent = nil
			var single bool
			size, single = cutOffBatch(len(next))
			if single {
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
		if sent != nil && !errors.Is(sent, errHiddenChanged) {
			return sent
		}
	}
}

// auto classifies what nobody looked at yet while automatic classification is
// on. An entry counts as looked at by what filed it, never by its date.
func (s *Service) auto(ctx context.Context) error {
	target, err := s.target(ctx)
	if err != nil || target == nil || target.Since == nil {
		return err
	}
	users, err := s.runs.UsersToFile(ctx)
	if err != nil {
		return err
	}
	for _, uid := range users {
		if err := s.autoUser(ctx, uid); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) autoUser(ctx context.Context, uid int64) error {
	// Automatic runs share the answers of the owner's current run.
	owner, err := s.runs.OwnerRun(ctx, uid)
	if err != nil {
		return err
	}
	load := func() (*book, error) {
		b, err := s.load(ctx, uid, owner, true)
		if err != nil {
			return nil, err
		}
		return b, s.settle(ctx, b)
	}
	b, err := load()
	if err != nil || b.target == nil || len(b.pending()) == 0 {
		return err
	}
	// What the ledger itself knows is saved by now, also while the model cannot
	// be asked.
	last, err := s.runs.LastAutoRun(ctx, uid)
	if err != nil {
		return err
	}
	if last != nil && last.State == model.RunFailed && s.now().Before(last.UpdatedAt.Add(retryAfter(last.ErrorCode))) {
		return nil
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
	b, err := s.load(ctx, uid, s.everything(uid), false)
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
	input, err := s.reviewInput(ctx, b)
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
	b, err := s.load(ctx, run.UserID, run, false)
	if err != nil {
		return err
	}
	raw, err := s.reviewCategories(ctx, b)
	if errors.Is(err, errHiddenChanged) {
		return s.review(ctx, run)
	}
	if err != nil || raw == nil {
		return err
	}
	_, err = s.runs.UpdateRun(ctx, run.ID, []string{model.RunRunning}, map[string]any{"suggestions": string(raw), "calls": run.Calls + 1})
	return err
}

// reviewCategories asks the model about the category list. It returns nil
// when this model has no answer to that.
func (s *Service) reviewCategories(ctx context.Context, b *book) (json.RawMessage, error) {
	if b.target == nil {
		return nil, service.AnalysisSettings
	}
	client, err := s.client(b)
	if err != nil {
		return nil, err
	}
	reviewer, ok := client.(categorization.CategoryReviewer)
	if !ok {
		return nil, nil
	}
	input, err := s.reviewInput(ctx, b)
	if err != nil {
		return nil, err
	}
	var found []categorization.CategoryReviewSuggestion
	if err := s.retry(ctx, b.hidden, func() (err error) {
		found, err = reviewer.ReviewCategories(ctx, input)
		return err
	}); err != nil {
		return nil, err
	}
	out := make([]proposal, len(found))
	for i, f := range found {
		out[i] = proposal{f, b.hidden}
	}
	return json.Marshal(out)
}
