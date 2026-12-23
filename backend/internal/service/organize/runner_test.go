package organize

import (
	"fmt"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// automatic switches unattended classification on from yesterday.
func (w *world) automatic() { w.target.Since = new(time.Now().Add(-24 * time.Hour)) }

func TestAutomaticRunsFileOnlyWhatIsSure(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.spend("Known", "-1", filed(w.category("groceries"), "manual"), reviewed)
	sure, unsure, creates, known := w.spend("Sure", "-1"), w.spend("Unsure", "-2"), w.spend("Creates", "-3"), w.spend("Known", "-4")
	moved := w.spend("Moved", "-7")
	bank := w.bank(w.spend("Bank", "-5"), "bank", says("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "VERY_HIGH"))
	guess := w.bank(w.spend("Guess", "-8"), "bank", says("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "LOW"))
	old := w.spend("Sure", "-6", onDay(1))
	w.model.verdicts["SURE"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.9}
	w.model.verdicts["UNSURE"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.3}
	w.model.verdicts["CREATES"] = categorization.Verdict{NewName: "Hobbies", Confidence: 0.9}
	// Leaving income and spending is for the owner to confirm.
	w.model.verdicts["MOVED"] = categorization.Verdict{CategorySlug: "transfer", Confidence: 0.95}
	w.pass()
	if row := w.read(sure.ID); value(row.CategoryID) != w.category("shopping") || value(row.CategorizationMethod) != fromAI || row.ReviewedAt == nil {
		t.Errorf("sure: %+v", row)
	}
	if row := w.read(known.ID); value(row.CategorizationMethod) != fromHistory {
		t.Errorf("known: %+v", row)
	}
	if row := w.read(bank.ID); value(row.CategoryID) != w.category("groceries") || value(row.CategorizationMethod) != service.MethodBank {
		t.Errorf("bank: %+v", row)
	}
	for _, txn := range []*model.Transaction{unsure, creates, moved, guess, old} {
		if row := w.read(txn.ID); row.CategoryID != nil || row.ReviewedAt != nil {
			t.Errorf("%s was filed: %+v", *txn.MerchantName, row)
		}
	}
	// The owner sees what it did not file, without asking again.
	calls := len(w.model.calls)
	if g := w.group(creates); g.Suggestion == nil || g.Suggestion.New == nil || g.Pending {
		t.Errorf("creates: %+v", g)
	}
	w.pass()
	if len(w.model.calls) != calls {
		t.Error("answered questions were asked again")
	}
	// What the owner takes back stays with the owner.
	var last model.RuleApplyRun
	w.ok(w.db.Where("user_id = ?", w.user).Order("id DESC").First(&last).Error)
	w.undo(&last.ID)
	w.pass()
	if w.read(sure.ID).CategoryID != nil || len(w.model.calls) != calls {
		t.Error("an undone decision was made again")
	}
}

// What the owner says about categories holds for new transactions too, also
// for a merchant the model answered before.
func TestPreferencesReachEveryRequest(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.spend("Warehouse", "-1")
	w.model.verdicts["WAREHOUSE"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.3}
	w.pass()
	if w.model.preferences != "" || len(w.model.calls) != 1 {
		t.Fatalf("%d calls with %q", len(w.model.calls), w.model.preferences)
	}
	settings := service.NewUserSettingsService(repository.NewUserSettingsRepository(w.db))
	_, err := settings.Update(w.Context(), w.user, service.UserSettingsChange{ClassificationPreferences: new(" Warehouse is Groceries. ")})
	w.ok(err)
	w.model.verdicts["WAREHOUSE"] = categorization.Verdict{CategorySlug: "groceries", Confidence: 0.9}
	later := w.spend("Warehouse", "-2")
	w.pass()
	if w.model.preferences != "Warehouse is Groceries." || value(w.read(later.ID).CategoryID) != w.category("groceries") {
		t.Errorf("asked with %q, filed %+v", w.model.preferences, w.read(later.ID))
	}
	if v := w.view(); v.Preferences != "Warehouse is Groceries." || v.Rules == "" {
		t.Errorf("view %q %q", v.Preferences, v.Rules)
	}
}

func TestAutomaticRunsStayWithinTheDay(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.svc.Batch, w.svc.DailyCalls = 1, 2
	for _, name := range []string{"Aa", "Bb", "Cc", "Dd"} {
		w.spend(name, "-1")
	}
	w.pass()
	w.pass()
	if len(w.model.calls) != 2 {
		t.Fatalf("%d calls, want 2", len(w.model.calls))
	}
	w.svc.now = func() time.Time { return time.Now().Add(24 * time.Hour) }
	w.pass()
	if len(w.model.calls) != 4 {
		t.Fatalf("%d calls the next day, want 4", len(w.model.calls))
	}
}

func TestAutomaticRunsWaitAfterAFailure(t *testing.T) {
	for failure, wait := range map[service.AnalysisFailure]time.Duration{
		service.AnalysisUnavailable: 31 * time.Minute, service.AnalysisDenied: 25 * time.Hour,
	} {
		w := newWorld(t)
		w.automatic()
		w.spend("Shop", "-1")
		w.model.hook = func(int, []categorization.Candidate) ([]categorization.Verdict, error) { return nil, failure }
		w.pass()
		tried := len(w.model.calls)
		w.pass()
		if len(w.model.calls) != tried {
			t.Errorf("%s: asked again at once", failure)
		}
		w.svc.now = func() time.Time { return time.Now().Add(wait) }
		w.model.hook = nil
		w.pass()
		if len(w.model.calls) != tried+1 {
			t.Errorf("%s: did not continue later", failure)
		}
	}
}

func TestPauseContinueAndDiscard(t *testing.T) {
	w := newWorld(t)
	w.svc.Batch = 1
	for _, name := range []string{"Aa", "Bb", "Cc"} {
		w.spend(name, "-1")
		w.model.verdicts[map[string]string{"Aa": "AA", "Bb": "BB", "Cc": "CC"}[name]] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.9}
	}
	w.model.hook = func(call int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		if call == 2 {
			_, err := w.svc.Pause(w.Context(), w.user)
			w.ok(err)
		}
		return w.model.script(asked), nil
	}
	if run := w.run(false); run.State != model.RunPaused || len(w.model.calls) != 2 {
		t.Fatalf("paused: %+v after %d calls", run, len(w.model.calls))
	}
	// The answer in flight was paid for, so it is kept.
	if v := w.view(); v.Pending != 1 {
		t.Fatalf("pending %d", v.Pending)
	}
	if run := w.run(false); run.State != model.RunDone || len(w.model.calls) != 3 {
		t.Fatalf("continued: %+v after %d calls", run, len(w.model.calls))
	}
	w.ok(w.svc.Discard(w.Context(), w.user))
	if v := w.view(); v.Run != nil || v.Pending != 3 {
		t.Fatalf("discarded: %+v", v)
	}
	// Discarding while a request is on its way drops its answers too.
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		w.ok(w.svc.Discard(w.Context(), w.user))
		return w.model.script(asked), nil
	}
	if run := w.run(false); run != nil || w.view().Pending != 3 {
		t.Fatalf("got %+v", run)
	}
}

func TestAFailedRunContinues(t *testing.T) {
	w := newWorld(t)
	w.svc.Batch = 1
	w.spend("Aa", "-1")
	w.spend("Bb", "-1")
	w.model.hook = func(call int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		if call > 1 {
			return nil, service.AnalysisDenied
		}
		return w.model.script(asked), nil
	}
	if run := w.run(false); run.State != model.RunFailed || run.ErrorCode != string(service.AnalysisDenied) || run.Remaining != 1 {
		t.Fatalf("got %+v", run)
	}
	w.model.hook = nil
	if run := w.run(false); run.State != model.RunDone || run.ErrorCode != "" || len(w.model.calls) != 3 {
		t.Fatalf("got %+v after %d calls", run, len(w.model.calls))
	}
}

// A repeated request costs as much as the first one.
func TestRepeatedRequestsCountTowardsTheDay(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.svc.DailyCalls = 2
	w.spend("Aa", "-1")
	w.spend("Bb", "-1")
	w.model.hook = func(int, []categorization.Candidate) ([]categorization.Verdict, error) {
		return nil, service.AnalysisLimited
	}
	w.pass()
	if len(w.model.calls) != 2 {
		t.Fatalf("%d calls, want 2", len(w.model.calls))
	}
}

// What was answered before the day's limit is kept.
func TestTheDayEndsInTheMiddleOfAQuestion(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.svc.DailyCalls = 1
	w.spend("Aa", "-1")
	w.spend("Bb", "-1")
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		if len(asked) == 1 {
			return []categorization.Verdict{{Ref: asked[0].Ref, CategorySlug: "shopping", Confidence: 0.9}}, nil
		}
		return []categorization.Verdict{{Ref: asked[0].Ref, CategorySlug: "shopping", Confidence: 0.9}}, service.AnalysisInvalid
	}
	w.pass()
	w.svc.now = func() time.Time { return time.Now().Add(24 * time.Hour) }
	w.pass()
	if w.model.questions() != 3 {
		t.Fatalf("%d questions, want both and then only the open one", w.model.questions())
	}
}

// What a batch answered before its second reply was cut off is kept.
func TestACutOffReplyKeepsEarlierAnswers(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.svc.DailyCalls = 2
	w.spend("Aa", "-1")
	w.spend("Bb", "-1")
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		if len(asked) == 1 {
			return nil, service.AnalysisTruncated
		}
		return []categorization.Verdict{{Ref: asked[0].Ref, CategorySlug: "shopping", Confidence: 0.9}}, service.AnalysisInvalid
	}
	w.pass()
	w.svc.now = func() time.Time { return time.Now().Add(24 * time.Hour) }
	w.pass()
	if n := len(w.model.calls); n != 3 || len(w.model.calls[2]) != 1 {
		t.Fatalf("%d calls, want both, the open one, and only that one again the next day", n)
	}
}

func TestAutomaticRunsEndWithTheirDay(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.svc.Batch = 1
	w.spend("Aa", "-1")
	w.spend("Bb", "-1")
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		w.svc.now = func() time.Time { return time.Now().Add(24 * time.Hour) }
		return w.model.script(asked), nil
	}
	w.pass()
	if len(w.model.calls) != 1 {
		t.Fatalf("%d calls, want 1 before midnight", len(w.model.calls))
	}
	w.pass()
	if len(w.model.calls) != 2 {
		t.Fatalf("%d calls, want the rest the next day", len(w.model.calls))
	}
}

// One garbled or oversized reply never holds up the rest.
func TestUnreadableReplies(t *testing.T) {
	w := newWorld(t)
	w.svc.Batch = 4
	for _, name := range []string{"Aa", "Bb", "Cc", "Dd"} {
		w.spend(name, "-1")
	}
	good := func(asked []categorization.Candidate) (out []categorization.Verdict) {
		for _, c := range asked {
			if *c.MerchantName != "Bb" {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "shopping", Confidence: 0.9})
			}
		}
		return out
	}
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		if len(asked) > 2 {
			return nil, service.AnalysisTruncated
		}
		found := good(asked)
		if len(found) < len(asked) {
			return found, service.AnalysisInvalid
		}
		return found, nil
	}
	run := w.run(false)
	if run.State != model.RunDone || run.Failed != 1 || run.Remaining != 0 {
		t.Fatalf("got %+v", run)
	}
	ready := 0
	for _, g := range w.view().Groups {
		if g.Ready {
			ready++
		}
	}
	if ready != 3 {
		t.Fatalf("%d ready", ready)
	}
	// Continuing asks about the unreadable one again.
	w.model.hook = nil
	w.model.verdicts["BB"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.9}
	if run := w.run(false); run.Failed != 0 {
		t.Fatalf("got %+v", run)
	}
}

func TestTheOwnerGoesFirst(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.svc.Batch = 1
	w.spend("Aa", "-1")
	w.spend("Bb", "-1")
	started := false
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		if !started {
			started = true
			_, err := w.svc.Start(w.Context(), w.user, false)
			w.ok(err)
		}
		return nil, nil
	}
	if run := w.pass(); run == nil || run.State != model.RunDone || run.Remaining != 0 {
		t.Fatalf("got %+v", run)
	}
	if len(w.model.calls) != 2 {
		t.Fatalf("%d calls, want no question twice", len(w.model.calls))
	}
}

// A transaction that arrives during a run is picked up by the same run.
func TestARunIncludesNewTransactions(t *testing.T) {
	w := newWorld(t)
	w.spend("First", "-1")
	w.model.hook = func(call int, _ []categorization.Candidate) ([]categorization.Verdict, error) {
		if call == 1 {
			w.spend("Second", "-1")
		}
		return nil, nil
	}
	if run := w.run(false); run.State != model.RunDone || len(w.model.calls) != 2 {
		t.Fatalf("got %+v after %d calls", run, len(w.model.calls))
	}
}

func TestEstimateMatchesTheRun(t *testing.T) {
	w := newWorld(t)
	w.svc.Batch = 2
	for i := range 5 {
		w.spend(fmt.Sprintf("Shop %c", 'A'+i), "-1", filed(w.category("shopping"), "manual"), reviewed)
	}
	e, err := w.svc.Estimate(w.Context(), w.user)
	w.ok(err)
	w.run(true)
	calls := len(w.model.calls) + 1 // the category review
	if e.Questions != 5 || e.Calls != calls || e.InputTokens == 0 || w.model.seen == nil {
		t.Fatalf("estimated %+v, made %d calls", e, calls)
	}
}
