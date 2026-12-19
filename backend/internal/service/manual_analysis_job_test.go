package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func manualAnalysisFixture(t *testing.T, batch int) (*gorm.DB, int64, int64, *fakeCategorizer, *service.UserSettingsService, *service.CategorizationRuleService) {
	t.Helper()
	_, uid, acct, _, g := newRuleApplySvc(t)
	g.Exec("DELETE FROM classification_budget_days")
	g.Exec("DELETE FROM classification_work_items WHERE user_id = ?", uid)
	g.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", uid)
	t.Cleanup(func() {
		g.Exec("DELETE FROM classification_budget_days")
		g.Exec("DELETE FROM classification_work_items WHERE user_id = ?", uid)
		g.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", uid)
	})
	fake := &fakeCategorizer{respond: groceryAnswer}
	svc, settings := patternsForTest(t, g, uid, fake)
	svc.WithPatterns(settings, func(*service.ResolvedProvider) (categorization.Categorizer, error) { return fake, nil }, batch)
	return g, uid, acct, fake, settings, svc
}

func manualWorkerFor(g *gorm.DB, fake *fakeCategorizer, settings *service.UserSettingsService, svc *service.CategorizationRuleService, calls int) *service.AutoClassificationWorker {
	return service.NewAutoClassificationWorker(g, func(*service.ResolvedProvider) (categorization.Categorizer, error) {
		return fake, nil
	}, 20, calls, .6).WithSettings(settings).WithAnalysisRules(svc).WithRetryDelay(0)
}

func startOrdinaryJob(t *testing.T, svc *service.CategorizationRuleService, uid int64) service.ApplyResult {
	t.Helper()
	preview, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.PendingPatterns == 0 || preview.AnalysisKey == "" {
		t.Fatalf("preview has no pending analysis: %+v", preview)
	}
	started, err := svc.StartAnalysisJob(t.Context(), uid, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
	if err != nil {
		t.Fatalf("start job: %v", err)
	}
	if started.AnalysisJob == nil {
		t.Fatalf("start returned no job: %+v", started)
	}
	return preview
}

func jobFromDB(t *testing.T, g *gorm.DB, uid int64) *model.ClassificationAnalysisJob {
	t.Helper()
	job, err := repository.NewClassificationQueueRepository(g).LatestAnalysisJob(t.Context(), uid)
	if err != nil || job == nil {
		t.Fatalf("latest job: %+v err=%v", job, err)
	}
	return job
}

func reloadTxn(t *testing.T, g *gorm.DB, uid, id int64) *model.Transaction {
	t.Helper()
	got, err := repository.NewTransactionRepository(g).GetByID(t.Context(), uid, id)
	if err != nil {
		t.Fatalf("reload txn %d: %v", id, err)
	}
	return got
}

func TestManualAnalysisBackgroundContinuesAfterRequestEnds(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	rows := []*model.Transaction{
		mkTxn(t, g, uid, acct, merchant("Nebula Market")),
		mkTxn(t, g, uid, acct, merchant("Orbit Cafe")),
		mkTxn(t, g, uid, acct, merchant("Aster Books")),
	}
	preview := startOrdinaryJob(t, svc, uid)
	job := jobFromDB(t, g, uid)
	if job.State != "running" || job.TotalTasks != 3 || job.RemainingTasks != 3 || job.CompletedTasks != 0 || fake.calls != 0 {
		t.Fatalf("started job=%+v calls=%d", job, fake.calls)
	}
	if started, err := svc.StartAnalysisJob(t.Context(), uid, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey}); err != nil || started.AnalysisJob == nil || started.AnalysisJob.ID != job.ID {
		t.Fatalf("idempotent duplicate start=%+v err=%v", started, err)
	}
	var count int64
	g.Model(&model.ClassificationAnalysisJob{}).Where("user_id = ?", uid).Count(&count)
	if count != 1 || fake.calls != 0 {
		t.Fatalf("duplicate start created jobs=%d calls=%d", count, fake.calls)
	}
	var items int64
	g.Model(&model.ClassificationWorkItem{}).Where("user_id = ? AND kind = 'manual'", uid).Count(&items)
	if items != 3 {
		t.Fatalf("manual queue items=%d want 3", items)
	}

	worker := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := worker.RunOnce(context.Background()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	finished := jobFromDB(t, g, uid)
	if finished.State != "completed" || finished.CompletedTasks != 3 || finished.RemainingTasks != 0 || finished.FailedTasks != 0 || finished.Batches != 3 || fake.calls != 3 {
		t.Fatalf("finished job=%+v calls=%d", finished, fake.calls)
	}
	for _, row := range rows {
		got := reloadTxn(t, g, uid, row.ID)
		if got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("background analysis wrote ledger row: %+v", got)
		}
	}
	after, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
	if err != nil || after.PendingPatterns != 0 || after.AnalysisJob != nil || fake.calls != 3 {
		t.Fatalf("completed preview=%+v err=%v calls=%d", after, err, fake.calls)
	}
	if len(after.Groups) == 0 {
		t.Fatalf("completed preview has no groups")
	}
	if _, err := svc.Organize(t.Context(), uid, false, service.PatternRequest{Selected: []string{after.Groups[0].Key}}); err != nil {
		t.Fatalf("explicit apply: %v", err)
	}
	applied := reloadTxn(t, g, uid, rows[0].ID)
	if applied.CategoryID == nil || *applied.CategoryID != categorySlugID(t, g, "groceries") {
		t.Fatalf("explicit apply did not update selected row: %+v", applied)
	}
}

func TestManualAnalysisBackgroundPauseContinueAndRestart(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Pause Market"))
	mkTxn(t, g, uid, acct, merchant("Pause Cafe"))
	mkTxn(t, g, uid, acct, merchant("Pause Books"))
	preview := startOrdinaryJob(t, svc, uid)
	job := jobFromDB(t, g, uid)

	pausedOnce := false
	fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		if !pausedOnce {
			pausedOnce = true
			if next, err := svc.PauseAnalysisJob(context.Background(), uid); err != nil || next == nil || next.State != "paused" {
				t.Fatalf("pause during batch=%+v err=%v", next, err)
			}
		}
		return groceryAnswer(in)
	}
	worker := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	pausedJob := jobFromDB(t, g, uid)
	if pausedJob.State != "paused" || pausedJob.CompletedTasks != 1 || pausedJob.RemainingTasks != 2 || fake.calls != 1 {
		t.Fatalf("paused job=%+v calls=%d", pausedJob, fake.calls)
	}
	dup, err := svc.StartAnalysisJob(t.Context(), uid, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
	if err != nil || dup.AnalysisJob == nil || dup.AnalysisJob.ID != job.ID || dup.AnalysisJob.State != "paused" || fake.calls != 1 {
		t.Fatalf("duplicate start on paused=%+v err=%v calls=%d", dup, err, fake.calls)
	}
	if _, err := worker.RunOnce(t.Context()); err != nil || fake.calls != 1 {
		t.Fatalf("paused worker ran model err=%v calls=%d", err, fake.calls)
	}
	if next, err := svc.ResumeAnalysisJob(t.Context(), uid, false); err != nil || next == nil || next.State != "running" {
		t.Fatalf("resume=%+v err=%v", next, err)
	}
	restarted := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := restarted.Recover(t.Context()); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if _, err := restarted.RunOnce(t.Context()); err != nil {
		t.Fatalf("restarted worker: %v", err)
	}
	completed := jobFromDB(t, g, uid)
	if completed.State != "completed" || completed.CompletedTasks != 3 || completed.RemainingTasks != 0 || fake.calls != 3 {
		t.Fatalf("resumed job=%+v calls=%d", completed, fake.calls)
	}
}

func TestManualAnalysisBackgroundRestartContinuesUnfinished(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Restart Market"))
	mkTxn(t, g, uid, acct, merchant("Restart Cafe"))
	mkTxn(t, g, uid, acct, merchant("Restart Books"))
	startOrdinaryJob(t, svc, uid)

	var seen []string
	fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		for _, c := range in {
			if c.MerchantName != nil {
				seen = append(seen, *c.MerchantName)
			}
		}
		return groceryAnswer(in)
	}
	// The first process handles one batch, then stops before the rest (here
	// through the same persisted budget wait a shutdown can leave behind).
	first := manualWorkerFor(g, fake, settings, svc, 1)
	if _, err := first.RunOnce(t.Context()); err != nil {
		t.Fatalf("first worker: %v", err)
	}
	interrupted := jobFromDB(t, g, uid)
	if interrupted.State != "running" || interrupted.CompletedTasks != 1 || interrupted.RemainingTasks != 2 || fake.calls != 1 {
		t.Fatalf("interrupted job=%+v calls=%d", interrupted, fake.calls)
	}
	// Simulate the process stopping and starting again: a different worker
	// recovers persisted leases and continues only the unfinished tasks.
	restarted := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := restarted.Recover(t.Context()); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if _, err := restarted.RunOnce(t.Context()); err != nil {
		t.Fatalf("restarted worker: %v", err)
	}
	completed := jobFromDB(t, g, uid)
	if completed.State != "completed" || completed.CompletedTasks != 3 || completed.RemainingTasks != 0 || fake.calls != 3 {
		t.Fatalf("restarted job=%+v calls=%d", completed, fake.calls)
	}
	counts := map[string]int{}
	for _, name := range seen {
		counts[name]++
	}
	for name, n := range counts {
		if n != 1 {
			t.Fatalf("candidate %q sent %d times: %v", name, n, seen)
		}
	}
	if len(seen) != 3 {
		t.Fatalf("candidates sent=%v want 3", seen)
	}
}

func TestManualAnalysisBackgroundPartialInvalidRetriesOnlyRemaining(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 2)
	mkTxn(t, g, uid, acct, merchant("Batch Market"))
	mkTxn(t, g, uid, acct, merchant("Retry Cafe"))
	mkTxn(t, g, uid, acct, merchant("Retry Books"))
	startOrdinaryJob(t, svc, uid)

	call := 0
	var sent [][]string
	fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		call++
		names := make([]string, 0, len(in))
		for _, c := range in {
			if c.MerchantName != nil {
				names = append(names, *c.MerchantName)
			}
		}
		sent = append(sent, names)
		// The unusable row fails again when the job returns to it at the end.
		if call == 1 || call == 3 {
			fake.err = service.AnalysisInvalid
			return groceryAnswer(in)[:len(in)-1]
		}
		fake.err = nil
		return groceryAnswer(in)
	}
	worker := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	failed := jobFromDB(t, g, uid)
	if failed.State != "failed" || failed.LastError == nil || *failed.LastError != string(service.AnalysisInvalid) ||
		failed.CompletedTasks != 2 || failed.RemainingTasks != 1 || failed.FailedTasks != 1 || fake.calls != 3 || len(sent) != 3 {
		t.Fatalf("partial invalid job=%+v calls=%d sent=%v", failed, fake.calls, sent)
	}
	if retried, err := svc.ResumeAnalysisJob(t.Context(), uid, true); err != nil || retried == nil || retried.State != "running" || retried.FailedGroups != 0 {
		t.Fatalf("retry=%+v err=%v", retried, err)
	}
	restarted := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := restarted.RunOnce(t.Context()); err != nil {
		t.Fatalf("retry worker: %v", err)
	}
	completed := jobFromDB(t, g, uid)
	if completed.State != "completed" || completed.CompletedTasks != 3 || completed.RemainingTasks != 0 || completed.FailedTasks != 0 || fake.calls != 4 || len(sent) != 4 {
		t.Fatalf("completed after retry=%+v calls=%d sent=%v", completed, fake.calls, sent)
	}
	if len(sent[3]) != 1 || len(sent[0]) != 2 || sent[3][0] != sent[0][1] || sent[2][0] != sent[0][1] {
		t.Fatalf("retry resent a saved task: %v", sent)
	}
}

func TestManualAnalysisBackgroundProviderTimeoutRetriesOnlyRemaining(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Timeout Market"))
	mkTxn(t, g, uid, acct, merchant("Timeout Cafe"))
	mkTxn(t, g, uid, acct, merchant("Timeout Books"))
	startOrdinaryJob(t, svc, uid)
	call := 0
	var sent [][]string
	fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		call++
		names := make([]string, 0, len(in))
		for _, c := range in {
			if c.MerchantName != nil {
				names = append(names, *c.MerchantName)
			}
		}
		sent = append(sent, names)
		if call >= 2 && call <= 4 {
			fake.err = service.AnalysisTimeout
			return nil
		}
		fake.err = nil
		return groceryAnswer(in)
	}
	worker := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	failed := jobFromDB(t, g, uid)
	if failed.State != "failed" || failed.LastError == nil || *failed.LastError != string(service.AnalysisTimeout) ||
		failed.CompletedTasks != 1 || failed.RemainingTasks != 2 || fake.calls != 4 {
		t.Fatalf("timeout job=%+v calls=%d sent=%v", failed, fake.calls, sent)
	}
	savedFirst := sent[0][0]
	if _, err := svc.ResumeAnalysisJob(t.Context(), uid, true); err != nil {
		t.Fatalf("retry: %v", err)
	}
	restarted := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := restarted.RunOnce(t.Context()); err != nil {
		t.Fatalf("retry worker: %v", err)
	}
	completed := jobFromDB(t, g, uid)
	if completed.State != "completed" || completed.CompletedTasks != 3 || completed.RemainingTasks != 0 || fake.calls != 6 || len(sent) != 6 {
		t.Fatalf("timeout retry completed=%+v calls=%d sent=%v", completed, fake.calls, sent)
	}
	for _, names := range sent[4:] {
		for _, name := range names {
			if name == savedFirst {
				t.Fatalf("retry resent saved task %q: %v", savedFirst, sent)
			}
		}
	}
}

func TestManualAnalysisBackgroundUsesPersistentBudget(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Budget Market"))
	mkTxn(t, g, uid, acct, merchant("Budget Cafe"))
	startOrdinaryJob(t, svc, uid)

	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	worker := manualWorkerFor(g, fake, settings, svc, 1).WithClock(clock)
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("first budget pass: %v", err)
	}
	waiting := jobFromDB(t, g, uid)
	if waiting.State != "running" || waiting.CompletedTasks != 1 || waiting.RemainingTasks != 1 || waiting.LastError == nil || *waiting.LastError != "ANALYSIS_BUDGET" || fake.calls != 1 {
		t.Fatalf("budget pass job=%+v calls=%d", waiting, fake.calls)
	}
	var budgetCalls int
	if err := g.Raw("SELECT calls FROM classification_budget_days WHERE day = ?::date", "2026-12-19").Scan(&budgetCalls).Error; err != nil || budgetCalls != 1 {
		t.Fatalf("budget day calls=%d err=%v", budgetCalls, err)
	}
	mu.Lock()
	now = now.Add(24 * time.Hour)
	mu.Unlock()
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("next budget day: %v", err)
	}
	completed := jobFromDB(t, g, uid)
	if completed.State != "completed" || completed.CompletedTasks != 2 || completed.RemainingTasks != 0 || fake.calls != 2 {
		t.Fatalf("next day job=%+v calls=%d", completed, fake.calls)
	}
	if err := g.Raw("SELECT calls FROM classification_budget_days WHERE day = ?::date", "2026-12-20").Scan(&budgetCalls).Error; err != nil || budgetCalls != 1 {
		t.Fatalf("next budget day calls=%d err=%v", budgetCalls, err)
	}
}

// The number of resends belongs to the task, not to one worker run: neither a
// new budget day nor a restart gives an unusable row extra automatic tries.
func TestManualAnalysisBackgroundResendsUnusableRowOnce(t *testing.T) {
	for _, joined := range []bool{false, true} {
		t.Run(fmt.Sprintf("joined after start=%v", joined), func(t *testing.T) {
			g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
			mkTxn(t, g, uid, acct, merchant("Unusable Market"))
			startOrdinaryJob(t, svc, uid)
			want := 2
			if joined {
				mkTxn(t, g, uid, acct, merchant("Unusable Cafe"))
				want = 4
			}
			fake.respond = func([]categorization.Candidate) []categorization.Verdict { return nil }
			fake.err = service.AnalysisInvalid
			now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
			for day := range want + 1 {
				clock := func() time.Time { return now.Add(time.Duration(day) * 24 * time.Hour) }
				if _, err := manualWorkerFor(g, fake, settings, svc, 1).WithClock(clock).RunOnce(t.Context()); err != nil {
					t.Fatalf("day %d: %v", day, err)
				}
			}
			job := jobFromDB(t, g, uid)
			if job.State != "failed" || job.FailedTasks != want/2 || job.LastError == nil || *job.LastError != string(service.AnalysisInvalid) || fake.calls != want {
				t.Fatalf("job=%+v calls=%d want %d", job, fake.calls, want)
			}
			// The owner's Try again starts over for the same task.
			fake.respond, fake.err = groceryAnswer, nil
			if _, err := svc.ResumeAnalysisJob(t.Context(), uid, true); err != nil {
				t.Fatal(err)
			}
			if _, err := manualWorkerFor(g, fake, settings, svc, 100).RunOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			if job = jobFromDB(t, g, uid); job.State != "completed" || job.RemainingTasks != 0 {
				t.Fatalf("after retry: %+v", job)
			}
		})
	}
}

// Version 0.55.0 counted every dispatch, including timeouts, in attempts. A job
// it left paused still gets the one automatic resend of its unusable rows.
func TestManualAnalysisBackgroundResendsRowsPausedByEarlierVersion(t *testing.T) {
	for _, usable := range []bool{true, false} {
		t.Run(fmt.Sprintf("usable=%v", usable), func(t *testing.T) {
			g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
			mkTxn(t, g, uid, acct, merchant("Upgrade Market"))
			startOrdinaryJob(t, svc, uid)
			if _, err := svc.PauseAnalysisJob(t.Context(), uid); err != nil {
				t.Fatal(err)
			}
			if err := g.Exec("UPDATE classification_work_items SET attempts = 3, last_error = ? WHERE user_id = ? AND kind = 'manual'", string(service.AnalysisInvalid), uid).Error; err != nil {
				t.Fatal(err)
			}
			state := "completed"
			if !usable {
				state = "failed"
				fake.respond, fake.err = nil, service.AnalysisInvalid
			}
			if _, err := svc.ResumeAnalysisJob(t.Context(), uid, false); err != nil {
				t.Fatal(err)
			}
			if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			if job := jobFromDB(t, g, uid); job.State != state || fake.calls != 1 {
				t.Fatalf("job=%+v calls=%d", job, fake.calls)
			}
		})
	}
}

// One usable answer, one explicit "no suggestion" and one unusable row: only
// the unusable row is sent again.
func TestManualAnalysisBackgroundKeepsExplicitNoSuggestion(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 3)
	for _, name := range []string{"Mixed Market", "Mixed Cafe", "Mixed Books"} {
		mkTxn(t, g, uid, acct, merchant(name))
	}
	startOrdinaryJob(t, svc, uid)
	var sent []int
	fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		sent = append(sent, len(in))
		if len(sent) == 1 {
			fake.err = service.AnalysisInvalid
			return append(groceryAnswer(in[:1]), categorization.Verdict{Ref: 1})
		}
		fake.err = nil
		return groceryAnswer(in)
	}
	if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	job := jobFromDB(t, g, uid)
	if job.State != "completed" || job.CompletedTasks != 3 || len(sent) != 2 || sent[0] != 3 || sent[1] != 1 {
		t.Fatalf("job=%+v sent=%v", job, sent)
	}
}

func TestManualAnalysisBackgroundFollowsLedgerChanges(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Ledger Market"))
	mkTxn(t, g, uid, acct, merchant("Ledger Cafe"))
	startOrdinaryJob(t, svc, uid)
	// A sync adds a merchant before the first batch and another one during it.
	mkTxn(t, g, uid, acct, merchant("Ledger Extra"))
	added := false
	fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		if !added {
			added = true
			mkTxn(t, g, uid, acct, merchant("Ledger Late"))
		}
		return groceryAnswer(in)
	}
	if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	job := jobFromDB(t, g, uid)
	if job.State != "completed" || job.TotalTasks != 4 || job.CompletedTasks != 4 || job.RemainingTasks != 0 || fake.calls != 4 {
		t.Fatalf("job=%+v calls=%d", job, fake.calls)
	}
}

func TestManualAnalysisBackgroundStopsAfterSettingsChange(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Settings Market"))
	startOrdinaryJob(t, svc, uid)
	if _, err := settings.Update(t.Context(), uid, service.UpdateUserSettingsInput{PreferredModel: new("other-model"), AutoCategorize: new(true), ConfirmCategorization: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	job := jobFromDB(t, g, uid)
	if job.State != "failed" || job.LastError == nil || *job.LastError != "PATTERN_CHANGED" || fake.calls != 0 {
		t.Fatalf("job=%+v calls=%d", job, fake.calls)
	}
}

func TestManualAnalysisBackgroundRecoversWithoutOwner(t *testing.T) {
	for _, failure := range []service.AnalysisFailure{service.AnalysisTimeout, service.AnalysisLimited, service.AnalysisUnavailable, service.AnalysisInvalid} {
		t.Run(string(failure), func(t *testing.T) {
			g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
			for _, name := range []string{"Recover Market", "Recover Cafe", "Recover Books"} {
				mkTxn(t, g, uid, acct, merchant(name))
			}
			startOrdinaryJob(t, svc, uid)
			call := 0
			fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
				call++
				fake.err = nil
				if call == 2 {
					fake.err = failure
					return nil
				}
				return groceryAnswer(in)
			}
			if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
				t.Fatalf("worker: %v", err)
			}
			job := jobFromDB(t, g, uid)
			if job.State != "completed" || job.CompletedTasks != 3 || job.RemainingTasks != 0 || job.FailedTasks != 0 || fake.calls != 4 {
				t.Fatalf("job=%+v calls=%d", job, fake.calls)
			}
		})
	}
}

// The model names categories that are not in the list, with and without a
// new_name. Every trade group must end with a usable proposal to confirm.
func TestManualAnalysisBackgroundProposesMissingTradeCategories(t *testing.T) {
	for name, row := range map[string]string{
		"blank slug with new name":     "%d,,0.95,Investment %s,Investments,trade",
		"unlisted slug with new name":  "%d,investments,0.95,Investment %s,Investments,trade",
		"unlisted slug without a name": "%d,investment-%s,0.95,,Investments,trade",
		"new top-level category":       "%d,,0.95,Investment %s,,trade",
	} {
		t.Run(name, func(t *testing.T) {
			f := newMPFixture(t)
			cleanup := func() {
				f.db.Exec("DELETE FROM classification_budget_days")
				f.db.Exec("DELETE FROM classification_work_items WHERE user_id = ?", f.uid)
				f.db.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", f.uid)
			}
			cleanup()
			t.Cleanup(cleanup)
			assets := repository.NewAssetRepository(f.db)
			security, err := assets.EnsureBySymbolKind(t.Context(), "SYNTRADE", model.AssetKindCrypto, "Synthetic trade")
			if err != nil {
				t.Fatal(err)
			}
			usd, err := assets.EnsureBySymbolKind(t.Context(), "USD", model.AssetKindFiat, "US Dollar")
			if err != nil {
				t.Fatal(err)
			}
			for i := range int64(2) {
				investmentCoveragePair(t, f.db, f.uid, f.acct, security.ID, usd.ID, fmt.Sprintf("Bought lot %d", i), "buy", "buy", 1+i, -100-i)
				investmentCoveragePair(t, f.db, f.uid, f.acct, security.ID, usd.ID, fmt.Sprintf("Sold lot %d", i), "sell", "sell", -1-i, 100+i)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Messages []struct{ Content string } }
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 {
					t.Error("bad request")
					return
				}
				patterns, _, err := categorization.ParseCompactPrompt(req.Messages[1].Content)
				if err != nil {
					t.Error(err)
				}
				var lines []string
				for i, p := range patterns {
					kind := "Buy"
					if p.MerchantName != nil && strings.Contains(*p.MerchantName, "Sold") || strings.Contains(p.TransactionName, "Sold") {
						kind = "Sell"
					}
					lines = append(lines, fmt.Sprintf(row, i, kind))
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": strings.Join(lines, "\n")}}}})
			}))
			defer srv.Close()
			factory := func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
				q := *p
				q.Endpoint = srv.URL
				return ai.NewPatternCategorizer(&q)
			}
			_, settings := patternsForTest(t, f.db, f.uid, f.fake)
			f.svc.WithPatterns(settings, factory, 3)
			startOrdinaryJob(t, f.svc, f.uid)
			worker := service.NewAutoClassificationWorker(f.db, factory, 20, 10, .6).WithSettings(settings).WithAnalysisRules(f.svc).WithRetryDelay(0)
			if _, err := worker.RunOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			job := jobFromDB(t, f.db, f.uid)
			if job.State != "completed" || job.RemainingTasks != 0 || job.FailedTasks != 0 {
				t.Fatalf("job=%+v", job)
			}
			preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{})
			if err != nil {
				t.Fatal(err)
			}
			proposed := map[string]int{}
			for _, group := range preview.Groups {
				if group.Create {
					proposed[group.To]++
				}
			}
			if len(proposed) != 2 || proposed["Investment Buy"] == 0 || proposed["Investment Sell"] == 0 {
				t.Fatalf("proposals=%v groups=%+v", proposed, preview.Groups)
			}
		})
	}
}

func TestManualAnalysisBackgroundReanalyzePreservesScanPromptAndSince(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Scan Market"))
	own := categorySlugID(t, g, "shopping")
	mkTxn(t, g, uid, acct, merchant("Scan Cafe"), withManualCategory(own), func(r *model.Transaction) { r.ReviewedAt = new(time.Now().UTC()) })
	custom := "Keep refunds in their original category."
	var promptSeen string
	var scanSeen bool
	svc.WithPatterns(settings, func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
		promptSeen, scanSeen = p.ClassificationPrompt, p.ScanAnalysis
		return fake, nil
	}, 1)
	offer, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{Reanalyze: true, ClassificationPrompt: custom})
	if err != nil || offer.ReanalyzeSince == nil || offer.AnalysisKey == "" || offer.Estimate == nil || offer.Estimate.Patterns == 0 || fake.calls != 0 {
		t.Fatalf("offer=%+v err=%v calls=%d", offer, err, fake.calls)
	}
	started, err := svc.StartAnalysisJob(t.Context(), uid, service.PatternRequest{
		Analyze: true, Reanalyze: true, Since: offer.ReanalyzeSince,
		ClassificationPrompt: custom, AnalysisKey: offer.AnalysisKey,
	})
	if err != nil || started.AnalysisJob == nil || !started.AnalysisJob.Reanalyze || started.AnalysisJob.Since == nil ||
		!started.AnalysisJob.Since.Equal(*offer.ReanalyzeSince) || started.AnalysisJob.ClassificationPrompt != custom || fake.calls != 0 {
		t.Fatalf("started=%+v err=%v calls=%d", started, err, fake.calls)
	}
	worker := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	job := jobFromDB(t, g, uid)
	if job.State != "completed" || job.CompletedTasks != offer.Estimate.Patterns || job.RemainingTasks != 0 || fake.calls != offer.Estimate.Calls-1 ||
		fake.reviewCalls != 1 || job.Batches != offer.Estimate.Calls || promptSeen != custom || !scanSeen {
		t.Fatalf("job=%+v err= calls=%d prompt=%q scan=%v estimate=%+v", job, fake.calls, promptSeen, scanSeen, offer.Estimate)
	}
	final, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince, ClassificationPrompt: custom})
	if err != nil || final.PendingPatterns != 0 || len(final.ScanRows) == 0 || final.ClassificationPrompt != custom || fake.calls != offer.Estimate.Calls-1 {
		t.Fatalf("final preview=%+v err=%v calls=%d", final, err, fake.calls)
	}
}

func TestManualAnalysisBackgroundReanalyzeFreshStartRetriesOnlyRemaining(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Retry Scan Market"))
	mkTxn(t, g, uid, acct, merchant("Retry Scan Cafe"))
	offer, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || offer.ReanalyzeSince == nil || offer.AnalysisKey == "" || offer.PendingPatterns != 2 {
		t.Fatalf("offer=%+v err=%v", offer, err)
	}
	call := 0
	var sent []string
	fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		call++
		for _, c := range in {
			if c.MerchantName != nil {
				sent = append(sent, *c.MerchantName)
			}
		}
		if call >= 2 && call <= 4 {
			fake.err = service.AnalysisTimeout
			return nil
		}
		fake.err = nil
		return groceryAnswer(in)
	}
	started, err := svc.StartAnalysisJob(t.Context(), uid, service.PatternRequest{
		Analyze: true, Reanalyze: true, Since: offer.ReanalyzeSince, AnalysisKey: offer.AnalysisKey,
	})
	if err != nil || started.AnalysisJob == nil {
		t.Fatalf("start=%+v err=%v", started, err)
	}
	worker := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	failed := jobFromDB(t, g, uid)
	if failed.State != "failed" || failed.LastError == nil || *failed.LastError != string(service.AnalysisTimeout) || failed.CompletedTasks != 1 || failed.RemainingTasks != 1 || fake.calls != 4 {
		t.Fatalf("failed job=%+v calls=%d sent=%v", failed, fake.calls, sent)
	}
	// A fresh re-analysis preview after failure offers only the remaining task;
	// confirming Start creates a new job discarding the old failed queue rows.
	fresh, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
	if err != nil || fresh.PendingPatterns != 1 || fresh.AnalysisKey == "" || fake.calls != 4 {
		t.Fatalf("fresh=%+v err=%v calls=%d", fresh, err, fake.calls)
	}
	next, err := svc.StartAnalysisJob(t.Context(), uid, service.PatternRequest{
		Analyze: true, Reanalyze: true, Since: offer.ReanalyzeSince, AnalysisKey: fresh.AnalysisKey,
	})
	if err != nil || next.AnalysisJob == nil || next.AnalysisJob.ID == started.AnalysisJob.ID || next.AnalysisJob.TotalGroups != 1 || next.AnalysisJob.RemainingGroups != 1 {
		t.Fatalf("next start=%+v err=%v", next, err)
	}
	var oldItems int64
	g.Model(&model.ClassificationWorkItem{}).Where("job_id = ? AND kind = 'manual'", started.AnalysisJob.ID).Count(&oldItems)
	if oldItems != 0 {
		t.Fatalf("old failed job queue items=%d want 0", oldItems)
	}
	worker2 := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := worker2.RunOnce(t.Context()); err != nil {
		t.Fatalf("worker2: %v", err)
	}
	completed := jobFromDB(t, g, uid)
	if completed.State != "completed" || completed.ID != next.AnalysisJob.ID || completed.CompletedTasks != 1 || completed.RemainingTasks != 0 || fake.calls != 5 {
		t.Fatalf("completed=%+v calls=%d sent=%v", completed, fake.calls, sent)
	}
	if len(sent) != 5 || sent[4] == sent[0] {
		t.Fatalf("retry sent %v; want unfinished task only (first=%q)", sent, sent[0])
	}
}
