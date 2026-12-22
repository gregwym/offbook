package service_test

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

type autoFixture struct {
	db        *gorm.DB
	uid, acct int64
	fake      *fakeCategorizer
	settings  *service.UserSettingsService
	worker    *service.AutoClassificationWorker
	txSvc     *service.TransactionService
	organizer *service.CategorizationRuleService
	now       time.Time
	mu        sync.Mutex
	providers []service.ResolvedProvider
}

func newAutoFixture(t *testing.T) *autoFixture {
	t.Helper()
	_, uid, acct, db := newImportSvc(t)
	// The worker is instance-wide in production. These synthetic tests run
	// against a shared local database, so clear any work left by earlier
	// fixtures before starting this isolated worker pass.
	db.Exec("DELETE FROM classification_work_items")
	db.Exec("DELETE FROM classification_budget_days")
	// Only this fixture user takes part in legacy handoff checks.
	db.Exec("INSERT INTO classification_legacy_handoffs (user_id, completed_at) SELECT id, NOW() FROM users WHERE id <> ? ON CONFLICT DO NOTHING", uid)
	db.Exec("DELETE FROM classification_legacy_handoffs WHERE user_id = ?", uid)
	t.Cleanup(func() {
		db.Exec("DELETE FROM classification_budget_days")
		db.Exec("DELETE FROM classification_legacy_handoffs WHERE user_id = ?", uid)
		db.Exec("DELETE FROM rule_apply_changes WHERE run_id IN (SELECT id FROM rule_apply_runs WHERE user_id = ?)", uid)
		db.Unscoped().Where("user_id = ?", uid).Delete(&model.ClassificationWorkItem{})
		db.Unscoped().Where("user_id = ?", uid).Delete(&model.RuleApplyRun{})
		db.Unscoped().Where("user_id = ?", uid).Delete(&model.AICategorizationVerdict{})
	})
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			name := ""
			if c.MerchantName != nil {
				name = strings.ToLower(*c.MerchantName)
			}
			slug := "groceries"
			if strings.Contains(name, "refund") || strings.Contains(name, "credit") || strings.Contains(name, "book") {
				slug = "shopping"
			}
			if strings.Contains(name, "unclear") {
				continue
			}
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .96, Reason: "synthetic auto"})
		}
		return out
	}}
	organizer, settings := patternsForTest(t, db, uid, fake)
	f := &autoFixture{db: db, uid: uid, acct: acct, fake: fake, settings: settings, organizer: organizer, now: time.Now().UTC()}
	f.worker = service.NewAutoClassificationWorker(db, func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
		f.mu.Lock()
		f.providers = append(f.providers, *p)
		f.mu.Unlock()
		return fake, nil
	}, 20, 50, .6).WithSettings(settings).WithRetryDelay(0)
	f.worker.WithClock(f.clock)
	f.txSvc = service.NewTransactionService(repository.NewTransactionRepository(db), repository.NewAccountRepository(db), repository.NewCategoryRepository(db)).
		WithRuleRepo(repository.NewCategorizationRuleRepository(db)).
		WithJobRepo(repository.NewIngestionJobRepository(db)).
		WithStatementPositions(db, repository.NewAssetRepository(db))
	return f
}

func (f *autoFixture) clock() time.Time {
	f.mu.Lock()
	now := f.now
	f.mu.Unlock()
	if real := time.Now().UTC(); now.Before(real) {
		return real
	}
	return now
}

func (f *autoFixture) run(t *testing.T) service.AutoClassificationResult {
	t.Helper()
	if real := time.Now().UTC(); f.now.Before(real) {
		f.now = real
	}
	res, err := f.worker.RunOnce(t.Context())
	if err != nil {
		t.Fatalf("worker: %v", err)
	}
	return res
}

func (f *autoFixture) reload(t *testing.T, id int64) *model.Transaction {
	t.Helper()
	row, err := repository.NewTransactionRepository(f.db).GetByID(t.Context(), f.uid, id)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (f *autoFixture) categoryID(t *testing.T, slug string) int64 {
	t.Helper()
	return categorySlugID(t, f.db, slug)
}

func (f *autoFixture) queueCount(t *testing.T) int64 {
	t.Helper()
	var n int64
	if err := f.db.Model(&model.ClassificationWorkItem{}).Where("user_id = ?", f.uid).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *autoFixture) inboxTotal(t *testing.T) int64 {
	t.Helper()
	_, total, err := repository.NewTransactionRepository(f.db).List(t.Context(), f.uid, repository.TransactionFilter{Reviewed: new(false), Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

// TestAutoClassificationAfterCommit covers manual entry, direct CSV import,
// staged AI statement commit, explicit user choices, ambiguous proposals and
// undo without any daily job.
func TestAutoClassificationAfterCommit(t *testing.T) {
	ctx := context.Background()
	f := newAutoFixture(t)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			name := strings.ToLower(c.TransactionName)
			if c.MerchantName != nil {
				name += " " + strings.ToLower(*c.MerchantName)
			}
			if strings.Contains(name, "unclear") {
				continue
			}
			slug := "groceries"
			if strings.Contains(name, "book") {
				slug = "shopping"
			}
			v := categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .96, Reason: "synthetic auto"}
			if strings.Contains(name, "proposal") {
				v.NewName, v.Parent = "Synthetic Rewards", "Uncategorized"
			}
			out = append(out, v)
		}
		return out
	}

	// Manual entry with no explicit category commits a work item and is then
	// classified by the background worker, marking it reviewed.
	manual, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-17), MerchantName: new("Nebula Market"),
		Description: new("Nebula Market order"), TransactionDate: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.queueCount(t) != 1 {
		t.Fatalf("manual create did not persist work: %d", f.queueCount(t))
	}
	res := f.run(t)
	if res.Calls != 1 || res.Applied != 1 || f.fake.calls != 1 {
		t.Fatalf("manual auto result=%+v calls=%d", res, f.fake.calls)
	}
	got := f.reload(t, manual.ID)
	if got.CategoryID == nil || *got.CategoryID != f.categoryID(t, "groceries") || valueStr(got.CategorizationMethod) != "ai" || got.ReviewedAt == nil {
		t.Fatalf("manual row not classified: %+v", got)
	}
	if f.inboxTotal(t) != 0 {
		t.Fatalf("clear new transaction remains in inbox: %d", f.inboxTotal(t))
	}
	run, err := f.organizer.LatestApplyRun(ctx, f.uid)
	if err != nil || run.Scope != "auto" {
		t.Fatalf("auto run=%+v err=%v", run, err)
	}
	if _, err := f.organizer.UndoApply(ctx, f.uid, run.ID); err != nil {
		t.Fatal(err)
	}
	got = f.reload(t, manual.ID)
	if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
		t.Fatalf("undo did not restore manual row: %+v", got)
	}

	// Explicit category choices and matching rules never queue a model call.
	shopping := f.categoryID(t, "shopping")
	explicit, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-12), CategoryID: &shopping,
		MerchantName: new("Chosen Shop"), TransactionDate: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	rule := &model.CategorizationRule{UserID: f.uid, Pattern: "Rule Shop", MatchType: "contains", CategoryID: &shopping, Priority: 50, IsActive: true}
	if err := f.db.Create(rule).Error; err != nil {
		t.Fatal(err)
	}
	ruleRow, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-13), MerchantName: new("Rule Shop"), TransactionDate: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.queueCount(t) != 0 {
		t.Fatalf("explicit/rule rows queued: %d", f.queueCount(t))
	}
	callsBefore := f.fake.calls
	res = f.run(t)
	if res.Calls != 0 || f.fake.calls != callsBefore {
		t.Fatalf("explicit choices caused model calls: %+v", res)
	}
	for _, row := range []*model.Transaction{explicit, ruleRow} {
		got := f.reload(t, row.ID)
		if got.CategoryID == nil || *got.CategoryID != shopping || got.CategorizationMethod == nil {
			t.Fatalf("explicit/rule row changed: %+v", got)
		}
	}

	// A preview import writes no work and costs no call. Committing the same
	// rows queues them once; a duplicate import is a no-op.
	csv := "Date,Description,Amount\n2026-12-18,Cinder Books,-24.50\n"
	ext := mustExtract(t, csv)
	preview, err := f.txSvc.ImportStatement(ctx, f.uid, f.acct, ext, false)
	if err != nil || preview.NewCount != 1 {
		t.Fatalf("preview import: %+v %v", preview, err)
	}
	if f.queueCount(t) != 0 || f.fake.calls != callsBefore {
		t.Fatalf("preview queued work: %d calls=%d", f.queueCount(t), f.fake.calls)
	}
	committed, err := f.txSvc.ImportStatement(ctx, f.uid, f.acct, &ingestion.Extraction{Source: "csv", Rows: ext.Rows}, true)
	if err != nil || committed.InsertedCount != 1 {
		t.Fatalf("commit import: %+v %v", committed, err)
	}
	if f.queueCount(t) != 1 {
		t.Fatalf("import work=%d want 1", f.queueCount(t))
	}
	res = f.run(t)
	if res.Calls != 1 || res.Applied != 1 {
		t.Fatalf("import auto result=%+v", res)
	}
	var imported model.Transaction
	if err := f.db.Where("user_id = ? AND description = ?", f.uid, "Cinder Books").First(&imported).Error; err != nil {
		t.Fatal(err)
	}
	if imported.CategoryID == nil || *imported.CategoryID != shopping || imported.ReviewedAt == nil || valueStr(imported.CategorizationMethod) != "ai" {
		t.Fatalf("imported row not classified: %+v", imported)
	}
	// Duplicate import is ignored and creates no new work or call.
	again, err := f.txSvc.ImportStatement(ctx, f.uid, f.acct, &ingestion.Extraction{Source: "csv", Rows: ext.Rows}, true)
	if err != nil || again.InsertedCount != 0 {
		t.Fatalf("duplicate import: %+v %v", again, err)
	}
	if res = f.run(t); res.Calls != 0 || f.fake.calls != callsBefore+1 {
		t.Fatalf("duplicate import called model: %+v calls=%d", res, f.fake.calls)
	}

	// Staged AI statement commit follows the shared commit path and enqueues
	// without a second extractor call.
	stagedExt := mustExtract(t, "Date,Description,Amount\n2026-12-18,Amber Market,-8.25\n")
	staged, err := f.txSvc.ExtractAndStage(ctx, f.uid, f.acct, ingestion.Document{Filename: "synthetic.csv", MIME: "text/csv"}, &fakeExtractor{ext: stagedExt}, nil)
	if err != nil || staged.JobID == nil {
		t.Fatalf("stage: %+v %v", staged, err)
	}
	if _, err := f.txSvc.Reviewing(service.ImportReview{Version: staged.Version, Reviewed: true}).CommitJobWithChoices(ctx, f.uid, *staged.JobID, nil); err != nil {
		t.Fatal(err)
	}
	if f.queueCount(t) != 1 {
		t.Fatalf("staged commit work=%d", f.queueCount(t))
	}
	res = f.run(t)
	if res.Calls != 1 || res.Applied != 1 {
		t.Fatalf("staged auto result=%+v", res)
	}

	// Ambiguous results stay in the inbox and are never silently reviewed;
	// duplicate work for the same resolved row does not call again.
	unclear, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-6), MerchantName: new("Unclear Market"), TransactionDate: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Manual source starts reviewed in the legacy model; make this row
	// unreviewed to represent a newly arrived bank/import ambiguous row.
	if err := f.db.Model(&model.Transaction{}).Where("id = ?", unclear.ID).Update("reviewed_at", nil).Error; err != nil {
		t.Fatal(err)
	}
	// Re-enqueue at the unreviewed snapshot (the test changed the row after
	// create to model a committed import-like unreviewed entry).
	if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{unclear.ID}, f.now); err != nil {
		t.Fatal(err)
	}
	callsBefore = f.fake.calls
	res = f.run(t)
	if res.Calls != 1 || res.Applied != 0 || f.fake.calls != callsBefore+1 {
		t.Fatalf("ambiguous auto result=%+v", res)
	}
	got = f.reload(t, unclear.ID)
	if got.CategoryID != nil || got.ReviewedAt != nil || got.CategorizationMethod != nil {
		t.Fatalf("ambiguous row changed: %+v", got)
	}
	if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{unclear.ID}, f.now); err != nil {
		t.Fatal(err)
	}
	res = f.run(t)
	if res.Calls != 0 || f.fake.calls != callsBefore+1 {
		t.Fatalf("duplicate ambiguous event called model: %+v calls=%d", res, f.fake.calls)
	}

	// A new-category proposal is cached as a suggestion but never created or
	// auto-applied; the row stays for explicit confirmation.
	proposal, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-7), MerchantName: new("Proposal Market"), TransactionDate: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&model.Transaction{}).Where("id = ?", proposal.ID).Update("reviewed_at", nil).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{proposal.ID}, f.now); err != nil {
		t.Fatal(err)
	}
	callsBefore = f.fake.calls
	res = f.run(t)
	if res.Calls != 1 || res.Applied != 0 || f.fake.calls != callsBefore+1 {
		t.Fatalf("proposal auto result=%+v", res)
	}
	got = f.reload(t, proposal.ID)
	if got.CategoryID != nil || got.ReviewedAt != nil || got.CategorizationMethod != nil {
		t.Fatalf("proposal row applied: %+v", got)
	}
	var created int64
	if err := f.db.Model(&model.Category{}).Where("name = ?", "Synthetic Rewards").Count(&created).Error; err != nil || created != 0 {
		t.Fatalf("proposal created category: %d err=%v", created, err)
	}
}

func valueStr(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

var _ = fmt.Sprintf

func (f *autoFixture) newFakeFactory() service.CategorizerFactory {
	return func(*service.ResolvedProvider) (categorization.Categorizer, error) { return f.fake, nil }
}

func (f *autoFixture) newWorker(factory service.CategorizerFactory, batch, budget int) *service.AutoClassificationWorker {
	w := service.NewAutoClassificationWorker(f.db, factory, batch, budget, .6).WithSettings(f.settings).WithRetryDelay(0)
	w.WithClock(f.clock)
	return w
}

func TestAutoClassificationResume(t *testing.T) {
	ctx := context.Background()

	t.Run("empty queue restart and duplicate event", func(t *testing.T) {
		f := newAutoFixture(t)
		if res := f.run(t); res.Calls != 0 || res.Accounts != 0 || res.Pending != 0 {
			t.Fatalf("empty pass = %+v", res)
		}
		// A committed row survives without an in-memory wake-up; a fresh
		// worker with a new process lifetime still finds it in storage.
		row, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-9), MerchantName: new("Stored Market"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		// Simulate a crash after claiming the item by leaving it processing.
		queue := repository.NewClassificationQueueRepository(f.db)
		claim, err := queue.NextDueAccount(ctx, time.Now().UTC().Add(time.Hour), nil)
		if err != nil || claim == nil {
			t.Fatalf("claim lookup: %+v %v", claim, err)
		}
		f.now = time.Now().UTC()
		if real := time.Now().UTC(); f.now.Before(real) {
			f.now = real
		}
		items, err := queue.ClaimAccount(ctx, claim.UserID, claim.AccountID, time.Now().UTC().Add(time.Minute), time.Hour, 10)
		if err != nil || len(items) != 1 {
			t.Fatalf("claim items: %+v %v", items, err)
		}
		restarted := f.newWorker(func(*service.ResolvedProvider) (categorization.Categorizer, error) { return f.fake, nil }, 20, 50)
		if recovered, err := restarted.Recover(ctx); err != nil || recovered != 1 {
			t.Fatalf("recover=%d err=%v", recovered, err)
		}
		f.now = time.Now().UTC()
		res, err := restarted.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 1 || f.fake.calls != 1 {
			t.Fatalf("restart resume=%+v err=%v calls=%d", res, err, f.fake.calls)
		}
		got := f.reload(t, row.ID)
		if got.CategoryID == nil || got.ReviewedAt == nil || valueStr(got.CategorizationMethod) != "ai" {
			t.Fatalf("restart row not classified: %+v", got)
		}
		// Replaying the same event after completion does not pay again.
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{row.ID}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if res = f.run(t); res.Calls != 0 || f.fake.calls != 1 || f.queueCount(t) != 0 {
			t.Fatalf("duplicate event=%+v calls=%d queue=%d", res, f.fake.calls, f.queueCount(t))
		}
	})

	t.Run("manual edit beats old response", func(t *testing.T) {
		f := newAutoFixture(t)
		started := make(chan struct{})
		release := make(chan struct{})
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			close(started)
			<-release
			var out []categorization.Verdict
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .97, Reason: "synthetic"})
			}
			return out
		}
		row, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-11), MerchantName: new("Race Market"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, runErr := f.worker.RunOnce(ctx)
			done <- runErr
		}()
		<-started
		shopping := f.categoryID(t, "shopping")
		if _, err := f.txSvc.Update(ctx, f.uid, row.ID, service.UpdateTransactionInput{CategoryID: &shopping}); err != nil {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		got := f.reload(t, row.ID)
		if got.CategoryID == nil || *got.CategoryID != shopping || valueStr(got.CategorizationMethod) != "manual" || f.fake.calls != 1 {
			t.Fatalf("stale response overwrote manual edit: %+v calls=%d", got, f.fake.calls)
		}
		if f.queueCount(t) != 0 {
			t.Fatalf("resolved edit left queue: %d", f.queueCount(t))
		}
	})

	t.Run("model switch and disable retain pending work", func(t *testing.T) {
		f := newAutoFixture(t)
		// Disabled target leaves the committed item pending rather than dropping it.
		if _, err := f.settings.Update(ctx, f.uid, service.UpdateUserSettingsInput{AutoCategorize: new(false)}); err != nil {
			t.Fatal(err)
		}
		row, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-14), MerchantName: new("Pending Disabled"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		res := f.run(t)
		if res.Calls != 0 || f.queueCount(t) != 1 {
			t.Fatalf("disabled worker=%+v queue=%d", res, f.queueCount(t))
		}
		if got := f.reload(t, row.ID); got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("disabled row changed: %+v", got)
		}
		if _, err := f.settings.Update(ctx, f.uid, service.UpdateUserSettingsInput{PreferredModel: new("fixture-model"), AutoCategorize: new(true), ConfirmCategorization: true}); err != nil {
			t.Fatal(err)
		}
		res = f.run(t)
		if res.Calls != 1 || res.Applied != 1 || f.queueCount(t) != 0 {
			t.Fatalf("reenabled worker=%+v queue=%d", res, f.queueCount(t))
		}

		// Switch the chosen model while a response is in flight: the old
		// answer is discarded, the row stays pending and the new target runs.
		started := make(chan struct{})
		release := make(chan struct{})
		f.fake.calls = 0
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			close(started)
			<-release
			var out []categorization.Verdict
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "shopping", Confidence: .95, Reason: "old target"})
			}
			return out
		}
		second, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-15), MerchantName: new("Switch Market"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, runErr := f.worker.RunOnce(ctx)
			done <- runErr
		}()
		<-started
		if _, err := f.settings.Update(ctx, f.uid, service.UpdateUserSettingsInput{PreferredModel: new("fixture-model-2"), AutoCategorize: new(true), ConfirmCategorization: true}); err != nil {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		got := f.reload(t, second.ID)
		if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("old target response applied after model switch: %+v", got)
		}
		if f.queueCount(t) != 1 {
			t.Fatalf("model switch lost pending item: %d", f.queueCount(t))
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			var out []categorization.Verdict
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .96, Reason: "new target"})
			}
			return out
		}
		res = f.run(t)
		if res.Calls != 1 || res.Applied != 1 || f.queueCount(t) != 0 {
			t.Fatalf("new target resume=%+v queue=%d", res, f.queueCount(t))
		}
		got = f.reload(t, second.ID)
		if got.CategoryID == nil || *got.CategoryID != f.categoryID(t, "groceries") {
			t.Fatalf("new target did not classify: %+v", got)
		}
	})

	t.Run("budget persists across restart and restores next day", func(t *testing.T) {
		f := newAutoFixture(t)
		// One account, two distinct rows, batch size 1 and one call budget.
		budgetWorker := f.newWorker(func(*service.ResolvedProvider) (categorization.Categorizer, error) { return f.fake, nil }, 1, 1)
		var rows []*model.Transaction
		for i := range 2 {
			row, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(int64(-20 - i)), MerchantName: new(fmt.Sprintf("Budget Market %d", i)), TransactionDate: f.now})
			if err != nil {
				t.Fatal(err)
			}
			rows = append(rows, row)
		}
		f.now = time.Now().UTC()
		res, err := budgetWorker.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 1 || f.fake.calls != 1 || f.queueCount(t) != 1 {
			t.Fatalf("first budget pass=%+v err=%v calls=%d queue=%d", res, err, f.fake.calls, f.queueCount(t))
		}
		// Same UTC day after restart: persistent budget is still used.
		restarted := f.newWorker(func(*service.ResolvedProvider) (categorization.Categorizer, error) { return f.fake, nil }, 1, 1)
		res, err = restarted.RunOnce(ctx)
		if err != nil || res.Calls != 0 || f.fake.calls != 1 || f.queueCount(t) != 1 {
			t.Fatalf("same-day restart reset budget: %+v err=%v calls=%d queue=%d", res, err, f.fake.calls, f.queueCount(t))
		}
		// Next UTC day has a fresh budget and resumes only the pending item.
		f.now = f.now.Add(24 * time.Hour)
		nextWorker := f.newWorker(func(*service.ResolvedProvider) (categorization.Categorizer, error) { return f.fake, nil }, 1, 1)
		res, err = nextWorker.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 1 || f.fake.calls != 2 || f.queueCount(t) != 0 {
			t.Fatalf("next-day budget pass=%+v err=%v calls=%d queue=%d", res, err, f.fake.calls, f.queueCount(t))
		}
		for _, row := range rows {
			got := f.reload(t, row.ID)
			if got.CategoryID == nil || got.ReviewedAt == nil {
				t.Fatalf("budget row left unprocessed: %+v", got)
			}
		}
	})
	t.Run("context cancellation retains pending row", func(t *testing.T) {
		f := newAutoFixture(t)
		started := make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			close(started)
			<-ctx.Done()
			return nil
		}
		row, err := f.txSvc.Create(context.Background(), f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-16), MerchantName: new("Cancel Worker Market"), TransactionDate: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, runErr := f.worker.RunOnce(ctx)
			done <- runErr
		}()
		<-started
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := f.reload(t, row.ID); got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("cancelled response applied: %+v", got)
		}
		if f.queueCount(t) != 1 {
			t.Fatalf("cancelled work lost: queue=%d", f.queueCount(t))
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			var out []categorization.Verdict
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .95, Reason: "resumed"})
			}
			return out
		}
		if res := f.run(t); res.Calls != 1 || res.Applied != 1 || f.queueCount(t) != 0 {
			t.Fatalf("resume after cancel=%+v queue=%d", res, f.queueCount(t))
		}
	})

	t.Run("legacy daily handoff adopts only waiting new activity", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Second)
		since := now.Add(-10 * 24 * time.Hour)
		lastProcessed := now.Add(-8 * 24 * time.Hour)
		oldCreated := now.Add(-9 * 24 * time.Hour)
		waitingCreated := now.Add(-7 * 24 * time.Hour)
		if err := f.db.Model(&model.UserSettings{}).Where("user_id = ?", f.uid).Update("categorize_since", since).Error; err != nil {
			t.Fatal(err)
		}
		verdict := &model.AICategorizationVerdict{
			UserID: f.uid, MerchantKey: "legacy-daily-pattern",
			Pattern:    new(`{"category_slug":"groceries","confidence":0.9}`),
			CategoryID: f.categoryID(t, "groceries"), Confidence: .9, Provider: "fixture",
		}
		if err := f.db.Create(verdict).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Exec("UPDATE ai_categorization_verdicts SET created_at = ?, updated_at = ? WHERE id = ?", lastProcessed, lastProcessed, verdict.ID).Error; err != nil {
			t.Fatal(err)
		}
		setTimes := func(id int64, created time.Time) {
			t.Helper()
			if err := f.db.Exec("UPDATE transactions SET created_at = ?, updated_at = ? WHERE id = ?", created, created, id).Error; err != nil {
				t.Fatal(err)
			}
		}
		oldBacklog := mkTxn(t, f.db, f.uid, f.acct, merchant("Legacy Backlog Market"), withDescription("Legacy Backlog Market"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-71)
			r.TransactionDate = oldCreated
		})
		setTimes(oldBacklog.ID, oldCreated)
		waiting := mkTxn(t, f.db, f.uid, f.acct, merchant("Legacy Waiting Market"), withDescription("Legacy Waiting Market"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-72)
			r.TransactionDate = waitingCreated
		})
		setTimes(waiting.ID, waitingCreated)
		reviewedAt := waitingCreated.Add(time.Minute)
		decided := mkTxn(t, f.db, f.uid, f.acct, merchant("Legacy Decided Market"), withDescription("Legacy Decided Market"), withManualCategory(f.categoryID(t, "shopping")), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-73)
			r.TransactionDate = waitingCreated
			r.ReviewedAt = &reviewedAt
		})
		setTimes(decided.ID, waitingCreated)
		pendingRow := mkTxn(t, f.db, f.uid, f.acct, merchant("Legacy Pending Market"), withDescription("Legacy Pending Market"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-74)
			r.TransactionDate = waitingCreated
			r.Pending = true
		})
		setTimes(pendingRow.ID, waitingCreated)
		if err := f.db.Exec("DELETE FROM classification_work_items WHERE user_id = ?", f.uid).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := f.worker.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		if f.queueCount(t) != 1 {
			t.Fatalf("handoff queue=%d want 1", f.queueCount(t))
		}
		var work model.ClassificationWorkItem
		if err := f.db.Where("user_id = ?", f.uid).First(&work).Error; err != nil || work.TransactionID != waiting.ID || work.State != "pending" || work.Attempts != 0 {
			t.Fatalf("handoff work=%+v err=%v waiting=%d", work, err, waiting.ID)
		}
		if _, err := f.worker.Recover(ctx); err != nil || f.queueCount(t) != 1 {
			t.Fatalf("second recover err=%v queue=%d", err, f.queueCount(t))
		}
		res := f.run(t)
		if res.Calls != 1 || res.Applied != 1 || f.fake.calls != 1 || f.queueCount(t) != 0 {
			t.Fatalf("handoff pass=%+v calls=%d queue=%d", res, f.fake.calls, f.queueCount(t))
		}
		got := f.reload(t, waiting.ID)
		if got.CategoryID == nil || *got.CategoryID != f.categoryID(t, "groceries") || got.ReviewedAt == nil || valueStr(got.CategorizationMethod) != "ai" {
			t.Fatalf("waiting legacy row not classified: %+v", got)
		}
		for _, id := range []int64{oldBacklog.ID, pendingRow.ID} {
			still := f.reload(t, id)
			if still.CategoryID != nil || still.ReviewedAt != nil || valueStr(still.CategorizationMethod) != "" {
				t.Fatalf("old or out-of-scope legacy row rewritten: %+v", still)
			}
		}
		kept := f.reload(t, decided.ID)
		if kept.CategoryID == nil || *kept.CategoryID != f.categoryID(t, "shopping") || valueStr(kept.CategorizationMethod) != "manual" || kept.ReviewedAt == nil {
			t.Fatalf("decided legacy row changed: %+v", kept)
		}
		if res = f.run(t); res.Calls != 0 || res.Applied != 0 || f.fake.calls != 1 {
			t.Fatalf("handoff repeated=%+v calls=%d", res, f.fake.calls)
		}
	})

	t.Run("category rename invalidates stale response and cache", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := context.Background()
		catSvc := service.NewCategoryService(repository.NewCategoryRepository(f.db))
		created, err := catSvc.Create(ctx, f.uid, service.CreateCategoryInput{Name: "Nebula Custom"})
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan struct{})
		release := make(chan struct{})
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			close(started)
			<-release
			return []categorization.Verdict{{Ref: in[0].Ref, CategorySlug: created.Slug, Confidence: .97, Reason: "stale old category name"}}
		}
		row := mkTxn(t, f.db, f.uid, f.acct, merchant("Rename Market"), withDescription("Rename Market"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-76)
			r.TransactionDate = f.now
			r.CategoryID = nil
			r.ReviewedAt = nil
		})
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{row.ID}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, runErr := f.worker.RunOnce(ctx)
			done <- runErr
		}()
		<-started
		if _, err := catSvc.Rename(ctx, f.uid, created.ID, "Nebula Renamed"); err != nil {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		got := f.reload(t, row.ID)
		if got.CategoryID != nil || got.ReviewedAt != nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("stale rename response applied: %+v", got)
		}
		if f.queueCount(t) != 1 {
			t.Fatalf("rename response lost work: queue=%d", f.queueCount(t))
		}
		var staleCache int64
		if err := f.db.Model(&model.AICategorizationVerdict{}).Where("user_id = ?", f.uid).Count(&staleCache).Error; err != nil || staleCache != 0 {
			t.Fatalf("stale taxonomy verdict cached: %d err=%v", staleCache, err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			return []categorization.Verdict{{Ref: in[0].Ref, CategorySlug: created.Slug, Confidence: .97, Reason: "latest category name"}}
		}
		res := f.run(t)
		if res.Calls != 1 || res.Applied != 1 || f.queueCount(t) != 0 {
			t.Fatalf("rename retry=%+v queue=%d", res, f.queueCount(t))
		}
		got = f.reload(t, row.ID)
		if got.CategoryID == nil || *got.CategoryID != created.ID || got.ReviewedAt == nil || valueStr(got.CategorizationMethod) != "ai" {
			t.Fatalf("renamed category not applied on retry: %+v", got)
		}
		foundRenamed := false
		for _, opt := range f.fake.options {
			if opt.Slug == created.Slug && opt.Name == "Nebula Renamed" {
				foundRenamed = true
			}
			if opt.Slug == created.Slug && opt.Name == "Nebula Custom" {
				t.Fatalf("retry used old category name: %+v", opt)
			}
		}
		if !foundRenamed {
			t.Fatalf("retry options missing renamed category: %+v", f.fake.options)
		}
		run, err := f.organizer.LatestApplyRun(ctx, f.uid)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, run.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := catSvc.Rename(ctx, f.uid, created.ID, "Nebula Final"); err != nil {
			t.Fatal(err)
		}
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{row.ID}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		f.fake.calls = 0
		f.fake.options = nil
		res = f.run(t)
		if res.Calls != 1 || res.Applied != 1 || f.fake.calls != 1 || f.queueCount(t) != 0 {
			t.Fatalf("renamed cache path=%+v calls=%d queue=%d", res, f.fake.calls, f.queueCount(t))
		}
		foundFinal := false
		for _, opt := range f.fake.options {
			if opt.Slug == created.Slug && opt.Name == "Nebula Final" {
				foundFinal = true
			}
		}
		if !foundFinal {
			t.Fatalf("cache path did not rejudge under final name: %+v", f.fake.options)
		}
	})

	t.Run("tight budget rotates accounts and resumes remaining", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := context.Background()
		account1, err := repository.NewAccountRepository(f.db).GetByID(ctx, f.uid, f.acct)
		if err != nil {
			t.Fatal(err)
		}
		second := &model.Account{UserID: f.uid, Name: "Rotation Savings", InstitutionSlug: "rotate-bank", AccountType: "savings", PrimaryQuoteAssetID: account1.PrimaryQuoteAssetID, IsActive: true}
		if err := f.db.Create(second).Error; err != nil {
			t.Fatal(err)
		}
		rowA1, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-81), MerchantName: new("Rotate Alpha One"), Description: new("Rotate Alpha One"), TransactionDate: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		rowA2, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-82), MerchantName: new("Rotate Alpha Two"), Description: new("Rotate Alpha Two"), TransactionDate: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		rowB, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: second.ID, Amount: decimal.NewFromInt(-83), MerchantName: new("Rotate Beta One"), Description: new("Rotate Beta One"), TransactionDate: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		base := time.Now().UTC().Add(-time.Minute)
		setWork := func(txID int64, at time.Time) {
			t.Helper()
			if err := f.db.Exec("UPDATE classification_work_items SET created_at = ?, updated_at = ?, available_at = ? WHERE user_id = ? AND transaction_id = ?", at, at, at, f.uid, txID).Error; err != nil {
				t.Fatal(err)
			}
		}
		setWork(rowA1.ID, base)
		setWork(rowA2.ID, base.Add(time.Second))
		setWork(rowB.ID, base.Add(2*time.Second))
		f.now = time.Now().UTC()
		worker := f.newWorker(f.newFakeFactory(), 1, 2)
		res, err := worker.RunOnce(ctx)
		if err != nil || res.Calls != 2 || res.Applied != 2 || res.Accounts != 2 || f.queueCount(t) != 1 {
			t.Fatalf("rotation pass=%+v err=%v queue=%d", res, err, f.queueCount(t))
		}
		gotA1, gotA2, gotB := f.reload(t, rowA1.ID), f.reload(t, rowA2.ID), f.reload(t, rowB.ID)
		if gotB.CategoryID == nil || gotB.ReviewedAt == nil {
			t.Fatalf("second account got no batch: %+v", gotB)
		}
		appliedA := 0
		if gotA1.CategoryID != nil {
			appliedA++
		}
		if gotA2.CategoryID != nil {
			appliedA++
		}
		if appliedA != 1 {
			t.Fatalf("first account did not share budget once: %+v %+v", gotA1, gotA2)
		}
		if res, err = worker.RunOnce(ctx); err != nil || res.Calls != 0 || res.Applied != 0 || f.queueCount(t) != 1 || f.fake.calls != 2 {
			t.Fatalf("same-day repeat=%+v err=%v queue=%d calls=%d", res, err, f.queueCount(t), f.fake.calls)
		}
		f.now = time.Now().UTC().Add(24 * time.Hour)
		next := f.newWorker(f.newFakeFactory(), 1, 2)
		res, err = next.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 1 || f.queueCount(t) != 0 || f.fake.calls != 3 {
			t.Fatalf("rotation resume=%+v err=%v queue=%d calls=%d", res, err, f.queueCount(t), f.fake.calls)
		}
		gotA1, gotA2 = f.reload(t, rowA1.ID), f.reload(t, rowA2.ID)
		if gotA1.CategoryID == nil || gotA2.CategoryID == nil {
			t.Fatalf("remaining first-account row not resumed: %+v %+v", gotA1, gotA2)
		}
	})

	t.Run("disabled account keeps work and does not block enabled account", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := context.Background()
		rowA := mkTxn(t, f.db, f.uid, f.acct, merchant("Disabled Origin Market"), withDescription("Disabled Origin Market"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-84)
			r.TransactionDate = time.Now().UTC()
			r.CategoryID = nil
			r.ReviewedAt = nil
		})
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{rowA.ID}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if _, err := f.settings.Update(ctx, f.uid, service.UpdateUserSettingsInput{AutoCategorize: new(false)}); err != nil {
			t.Fatal(err)
		}
		user2 := seedTestUser(t, f.db)
		account1, err := repository.NewAccountRepository(f.db).GetByID(ctx, f.uid, f.acct)
		if err != nil {
			t.Fatal(err)
		}
		account2 := &model.Account{UserID: user2, Name: "Enabled Neighbor", InstitutionSlug: "neighbor-bank", AccountType: "checking", PrimaryQuoteAssetID: account1.PrimaryQuoteAssetID, IsActive: true}
		if err := f.db.Create(account2).Error; err != nil {
			t.Fatal(err)
		}
		patternsForTest(t, f.db, user2, f.fake)
		rowB := mkTxn(t, f.db, user2, account2.ID, merchant("Enabled Neighbor Market"), withDescription("Enabled Neighbor Market"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-85)
			r.TransactionDate = time.Now().UTC()
		})
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, user2, []int64{rowB.ID}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		base := time.Now().UTC().Add(-time.Minute)
		if err := f.db.Exec("UPDATE classification_work_items SET created_at = ?, updated_at = ?, available_at = ? WHERE user_id = ? AND transaction_id = ?", base, base, base, f.uid, rowA.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Exec("UPDATE classification_work_items SET created_at = ?, updated_at = ?, available_at = ? WHERE user_id = ? AND transaction_id = ?", base.Add(time.Second), base.Add(time.Second), base.Add(time.Second), user2, rowB.ID).Error; err != nil {
			t.Fatal(err)
		}
		res := f.run(t)
		if res.Calls != 1 || res.Applied != 1 || f.queueCount(t) != 1 {
			t.Fatalf("disabled rotation pass=%+v queue=%d", res, f.queueCount(t))
		}
		gotA := f.reload(t, rowA.ID)
		gotB, err := repository.NewTransactionRepository(f.db).GetByID(ctx, user2, rowB.ID)
		if err != nil {
			t.Fatal(err)
		}
		if gotA.CategoryID != nil || gotA.ReviewedAt != nil {
			t.Fatalf("disabled account changed: %+v", gotA)
		}
		if gotB.CategoryID == nil || gotB.ReviewedAt == nil {
			t.Fatalf("enabled account blocked by disabled account: %+v", gotB)
		}
		var neighborWork int64
		if err := f.db.Model(&model.ClassificationWorkItem{}).Where("user_id = ?", user2).Count(&neighborWork).Error; err != nil || neighborWork != 0 {
			t.Fatalf("enabled neighbor queue=%d err=%v", neighborWork, err)
		}
		if _, err := f.settings.Update(ctx, f.uid, service.UpdateUserSettingsInput{PreferredModel: new("fixture-model"), AutoCategorize: new(true), ConfirmCategorization: true}); err != nil {
			t.Fatal(err)
		}
		res = f.run(t)
		if res.Calls != 1 || res.Applied != 1 || f.queueCount(t) != 0 {
			t.Fatalf("reenabled account resume=%+v queue=%d", res, f.queueCount(t))
		}
		gotA = f.reload(t, rowA.ID)
		if gotA.CategoryID == nil || gotA.ReviewedAt == nil {
			t.Fatalf("reenabled account not classified: %+v", gotA)
		}
	})

}

type autoWireRequest struct {
	system, user string
	candidates   []categorization.Candidate
	options      []categorization.CategoryOption
}

type autoWire struct {
	mu       sync.Mutex
	calls    int
	requests []autoWireRequest
	respond  func(autoWireRequest) string
}

func (w *autoWire) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	var body struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, err
	}
	req := autoWireRequest{}
	for _, m := range body.Messages {
		if m.Role == "system" {
			req.system = m.Content
		}
		if m.Role == "user" {
			req.user = m.Content
			cands, opts, err := categorization.ParseCompactPrompt(m.Content)
			if err != nil {
				return nil, err
			}
			req.candidates, req.options = cands, opts
		}
	}
	w.mu.Lock()
	w.calls++
	w.requests = append(w.requests, req)
	respond := w.respond
	w.mu.Unlock()
	content := ""
	if respond != nil {
		content = respond(req)
	} else {
		var b strings.Builder
		cw := csv.NewWriter(&b)
		for _, c := range req.candidates {
			_ = cw.Write([]string{strconv.Itoa(c.Ref), "groceries", "0.96", "", "", "synthetic, with comma\nnewline"})
		}
		cw.Flush()
		content = b.String()
	}
	raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"finish_reason": "stop",
		"message":       map[string]any{"role": "assistant", "content": content},
	}}})
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
}

func (f *autoFixture) wireWorker(w *autoWire, batch, budget int) *service.AutoClassificationWorker {
	return f.newWorker(func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
		return ai.NewPatternCategorizerWithTransport(p, w)
	}, batch, budget)
}

func compactSectionDataRows(user, section string) int {
	lines := strings.Split(user, "\n")
	in, rows := false, 0
	for _, line := range lines {
		if line == "ACCOUNT" || line == "CATEGORIES" || line == "STATS" || line == "EXAMPLES" || line == "PRIOR" || line == "TRANSACTIONS" {
			if in {
				break
			}
			in = line == section
			rows = 0
			continue
		}
		if in && strings.TrimSpace(line) != "" {
			rows++
		}
	}
	if rows > 0 {
		rows--
	}
	return rows
}

func TestClassificationAccountBatches(t *testing.T) {
	ctx := context.Background()

	t.Run("same merchant across accounts stays separate", func(t *testing.T) {
		f := newAutoFixture(t)
		account1, err := repository.NewAccountRepository(f.db).GetByID(ctx, f.uid, f.acct)
		if err != nil {
			t.Fatal(err)
		}
		second := &model.Account{UserID: f.uid, Name: "Second Savings", InstitutionSlug: "second-bank", AccountType: "savings", PrimaryQuoteAssetID: account1.PrimaryQuoteAssetID, IsActive: true}
		if err := f.db.Create(second).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			f.db.Unscoped().Where("account_id = ?", second.ID).Delete(&model.Transaction{})
			f.db.Delete(&model.Account{}, second.ID)
		})
		row1, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-21), MerchantName: new("Shared Merchant"), Description: new("Shared Merchant one"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		row2, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: second.ID, Amount: decimal.NewFromInt(-22), MerchantName: new("Shared Merchant"), Description: new("Shared Merchant two"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		w := &autoWire{respond: func(req autoWireRequest) string {
			var b strings.Builder
			cw := csv.NewWriter(&b)
			slug := "groceries"
			if len(req.candidates) > 0 && req.candidates[0].AccountType == "savings" {
				slug = "shopping"
			}
			for _, c := range req.candidates {
				_ = cw.Write([]string{strconv.Itoa(c.Ref), slug, "0.96", "", "", "synthetic"})
			}
			cw.Flush()
			return b.String()
		}}
		worker := f.wireWorker(w, 20, 50)
		f.now = time.Now().UTC()
		res, err := worker.RunOnce(ctx)
		if err != nil || res.Calls != 2 || res.Applied != 2 || w.calls != 2 {
			t.Fatalf("account batches=%+v err=%v wireCalls=%d", res, err, w.calls)
		}
		seenAccounts := map[string]bool{}
		for _, req := range w.requests {
			if len(req.candidates) != 1 {
				t.Fatalf("request mixed candidates/accounts: %+v", req.candidates)
			}
			c := req.candidates[0]
			seenAccounts[c.AccountType+"/"+c.Institution] = true
			if c.AccountType == "checking" && c.Institution != "fixture" || c.AccountType == "savings" && c.Institution != "second-bank" {
				t.Fatalf("wrong account context: %+v", c)
			}
			if strings.Contains(req.user, "user_id") || strings.Contains(req.user, "account_id") || strings.Contains(req.user, "transaction_id") {
				t.Fatalf("internal identifiers sent: %s", req.user)
			}
		}
		if !seenAccounts["checking/fixture"] || !seenAccounts["savings/second-bank"] {
			t.Fatalf("accounts not separated: %v", seenAccounts)
		}
		got1, _ := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, row1.ID)
		got2, _ := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, row2.ID)
		if got1.CategoryID == nil || *got1.CategoryID != f.categoryID(t, "groceries") || got2.CategoryID == nil || *got2.CategoryID != f.categoryID(t, "shopping") {
			t.Fatalf("account verdicts wrong: %+v %+v", got1, got2)
		}
	})

	t.Run("same store distinct purposes quotes and no history", func(t *testing.T) {
		f := newAutoFixture(t)
		// Two purposes for one merchant in the same account remain two candidates.
		rowA, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-31), MerchantName: new("Nebula Store"), Description: new("Nebula Store online"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		rowB, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-32), MerchantName: new("Nebula Store"), Description: new("Nebula Store food"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		sourceFor(t, f.db, rowA, "bank", mpOnlineBank)
		sourceFor(t, f.db, rowB, "bank", `{"personal_finance_category":{"primary":"FOOD_AND_DRINK","detailed":"FOOD_AND_DRINK_GROCERIES","confidence_level":"LOW"}}`)
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{rowA.ID, rowB.ID}, f.now); err != nil {
			t.Fatal(err)
		}
		w := &autoWire{respond: func(req autoWireRequest) string {
			var b strings.Builder
			cw := csv.NewWriter(&b)
			for _, c := range req.candidates {
				slug := "groceries"
				if c.BankPrimary == "GENERAL_MERCHANDISE" {
					slug = "shopping"
				}
				_ = cw.Write([]string{strconv.Itoa(c.Ref), slug, "0.95", "", "", "reason, with comma\nand newline"})
			}
			cw.Flush()
			return b.String()
		}}
		worker := f.wireWorker(w, 20, 50)
		res, err := worker.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 2 || w.calls != 1 {
			t.Fatalf("purposes result=%+v err=%v calls=%d", res, err, w.calls)
		}
		if len(w.requests[0].candidates) != 2 {
			t.Fatalf("same store purposes merged: %+v", w.requests[0].candidates)
		}
		purposes := []string{w.requests[0].candidates[0].BankPrimary, w.requests[0].candidates[1].BankPrimary}
		if !strings.Contains(strings.Join(purposes, ","), "GENERAL_MERCHANDISE") || !strings.Contains(strings.Join(purposes, ","), "FOOD_AND_DRINK") {
			t.Fatalf("distinct uses missing: %v", purposes)
		}
		if compactSectionDataRows(w.requests[0].user, "STATS") != 0 || compactSectionDataRows(w.requests[0].user, "EXAMPLES") != 0 {
			t.Fatalf("no-history request carried history: %s", w.requests[0].user)
		}
		gotA, _ := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, rowA.ID)
		gotB, _ := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, rowB.ID)
		if gotA.CategoryID == nil || *gotA.CategoryID != f.categoryID(t, "shopping") || gotB.CategoryID == nil || *gotB.CategoryID != f.categoryID(t, "groceries") {
			t.Fatalf("purpose verdicts wrong: %+v %+v", gotA, gotB)
		}
		var saved model.AICategorizationVerdict
		if err := f.db.Where("user_id = ? AND pattern IS NOT NULL", f.uid).First(&saved).Error; err != nil || saved.Pattern == nil {
			t.Fatal(err)
		}
		if !strings.Contains(*saved.Pattern, `"guidance_digest"`) || !strings.Contains(*saved.Pattern, "reason, with comma") {
			t.Fatalf("verdict provenance missing: %s", *saved.Pattern)
		}
	})

	t.Run("same store descriptions without bank hints stay separate in automatic writeback", func(t *testing.T) {
		f := newAutoFixture(t)
		rowA, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-61), MerchantName: new("Orbit Market"), Description: new("Orbit Market Pharmacy"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		rowB, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-62), MerchantName: new("Orbit Market"), Description: new("Orbit Market Groceries"), TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		w := &autoWire{respond: func(req autoWireRequest) string {
			var b strings.Builder
			cw := csv.NewWriter(&b)
			_ = cw.Write([]string{"ref", "category_slug", "confidence", "new_name", "parent", "reason"})
			for _, c := range req.candidates {
				slug := "groceries"
				if strings.Contains(c.TransactionName, "Pharmacy") {
					slug = "shopping"
				}
				_ = cw.Write([]string{strconv.Itoa(c.Ref), slug, "0.96", "", "", "description purpose"})
			}
			cw.Flush()
			return b.String()
		}}
		worker := f.wireWorker(w, 20, 50)
		res, err := worker.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 2 || w.calls != 1 {
			t.Fatalf("description purposes=%+v err=%v calls=%d", res, err, w.calls)
		}
		if len(w.requests) != 1 || len(w.requests[0].candidates) != 2 {
			t.Fatalf("same store descriptions merged: %+v", w.requests)
		}
		seenNames := map[string]bool{}
		for _, c := range w.requests[0].candidates {
			seenNames[c.TransactionName] = true
			if c.BankPrimary != "" || c.Bank != "" {
				t.Fatalf("test expected empty bank hint: %+v", c)
			}
			if c.MerchantName == nil || *c.MerchantName != "Orbit Market" || c.Count != 1 {
				t.Fatalf("wrong automatic candidate: %+v", c)
			}
		}
		if !seenNames["Orbit Market Pharmacy"] || !seenNames["Orbit Market Groceries"] {
			t.Fatalf("description clues missing: %v", seenNames)
		}
		gotA, _ := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, rowA.ID)
		gotB, _ := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, rowB.ID)
		if gotA.CategoryID == nil || *gotA.CategoryID != f.categoryID(t, "shopping") || gotA.ReviewedAt == nil || valueStr(gotA.CategorizationMethod) != "ai" {
			t.Fatalf("pharmacy writeback wrong: %+v", gotA)
		}
		if gotB.CategoryID == nil || *gotB.CategoryID != f.categoryID(t, "groceries") || gotB.ReviewedAt == nil || valueStr(gotB.CategorizationMethod) != "ai" {
			t.Fatalf("groceries writeback wrong: %+v", gotB)
		}
	})

	t.Run("same store descriptions separate in organize preview estimate export and apply", func(t *testing.T) {
		f := newAutoFixture(t)
		day := time.Now().UTC()
		rowA := mkTxn(t, f.db, f.uid, f.acct, merchant("Orbit Market"), withDescription("Orbit Market Pharmacy"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-63)
			r.TransactionDate = day
			r.CategoryID = nil
			r.ReviewedAt = nil
		})
		rowB := mkTxn(t, f.db, f.uid, f.acct, merchant("Orbit Market"), withDescription("Orbit Market Groceries"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-64)
			r.TransactionDate = day
			r.CategoryID = nil
			r.ReviewedAt = nil
		})
		w := &autoWire{respond: func(req autoWireRequest) string {
			var b strings.Builder
			cw := csv.NewWriter(&b)
			_ = cw.Write([]string{"ref", "category_slug", "confidence", "new_name", "parent", "reason"})
			for _, c := range req.candidates {
				slug := "groceries"
				if strings.Contains(c.TransactionName, "Pharmacy") {
					slug = "shopping"
				}
				_ = cw.Write([]string{strconv.Itoa(c.Ref), slug, "0.96", "", "", "organize description purpose"})
			}
			cw.Flush()
			return b.String()
		}}
		f.organizer.WithPatterns(f.settings, func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
			return ai.NewPatternCategorizerWithTransport(p, w)
		}, 20)
		preview, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || preview.PendingPatterns != 2 || len(preview.Groups) != 1 || w.calls != 0 {
			t.Fatalf("organize preview=%+v err=%v calls=%d", preview, err, w.calls)
		}
		seenKeys := map[string]bool{}
		for _, g := range preview.Groups {
			if g.Count != 2 {
				t.Fatalf("same store same result should merge despite descriptions: %+v", g)
			}
			seenKeys[g.Key] = true
		}
		if len(seenKeys) != 1 {
			t.Fatalf("preview keys not merged: %+v", preview.Groups)
		}
		start, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.PendingPatterns != 2 || start.Estimate == nil || start.Estimate.Patterns != 2 || start.Estimate.Calls != 2 || start.ReanalyzeSince == nil || w.calls != 0 {
			t.Fatalf("organize estimate=%+v err=%v calls=%d", start, err, w.calls)
		}
		analyzed, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey})
		if err != nil || analyzed.PendingPatterns != 0 || analyzed.SavedPatterns != 2 || w.calls != 1 || start.Estimate.Calls != w.calls+1 {
			t.Fatalf("organize analyze=%+v err=%v calls=%d estimate=%+v", analyzed, err, w.calls, start.Estimate)
		}
		if len(w.requests) != 1 || len(w.requests[0].candidates) != 2 {
			t.Fatalf("organize request candidates=%+v", w.requests)
		}
		seenNames := map[string]bool{}
		for _, c := range w.requests[0].candidates {
			seenNames[c.TransactionName] = true
			if c.BankPrimary != "" || c.Bank != "" {
				t.Fatalf("organize test expected empty bank hint: %+v", c)
			}
		}
		if !seenNames["Orbit Market Pharmacy"] || !seenNames["Orbit Market Groceries"] {
			t.Fatalf("organize description clues missing: %v", seenNames)
		}
		final, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || final.PendingPatterns != 0 || len(final.Groups) != 2 || len(final.ScanRows) != 2 || w.calls != 1 {
			t.Fatalf("organize export=%+v err=%v calls=%d", final, err, w.calls)
		}
		var shoppingName, groceriesName string
		if err := f.db.Model(&model.Category{}).Where("slug = ?", "shopping").Select("name").Scan(&shoppingName).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Model(&model.Category{}).Where("slug = ?", "groceries").Select("name").Scan(&groceriesName).Error; err != nil {
			t.Fatal(err)
		}
		exported := map[int64]service.ScanRow{}
		for _, row := range final.ScanRows {
			exported[row.ID] = row
		}
		if exported[rowA.ID].Proposed != shoppingName || exported[rowB.ID].Proposed != groceriesName {
			t.Fatalf("export proposals wrong: pharmacy=%+v groceries=%+v want %q/%q", exported[rowA.ID], exported[rowB.ID], shoppingName, groceriesName)
		}
		applied, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil {
			t.Fatalf("organize apply err=%v result=%+v", err, applied)
		}
		gotA, _ := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, rowA.ID)
		gotB, _ := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, rowB.ID)
		if gotA.CategoryID == nil || *gotA.CategoryID != f.categoryID(t, "shopping") || gotB.CategoryID == nil || *gotB.CategoryID != f.categoryID(t, "groceries") {
			t.Fatalf("organize writeback wrong: %+v %+v", gotA, gotB)
		}
	})

	t.Run("quoted csv fields and omitted or reordered refs", func(t *testing.T) {
		f := newAutoFixture(t)
		rawMerchant := `Quoted, "Shop"`
		rawDescription := "Line one,\n\"quoted\" value"
		row, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{AccountID: f.acct, Amount: decimal.NewFromInt(-44), MerchantName: &rawMerchant, Description: &rawDescription, TransactionDate: f.now})
		if err != nil {
			t.Fatal(err)
		}
		w := &autoWire{respond: func(req autoWireRequest) string {
			c := req.candidates[0]
			if c.MerchantName == nil || *c.MerchantName != rawMerchant || c.TransactionName != "Line one, \"quoted\" value" {
				t.Errorf("csv fields did not roundtrip: %+v", c)
			}
			var b strings.Builder
			cw := csv.NewWriter(&b)
			_ = cw.Write([]string{"ref", "category_slug", "confidence", "new_name", "parent", "reason"})
			_ = cw.Write([]string{"0", "shopping", "0.94", "", "", "quoted, reason\nline"})
			cw.Flush()
			return b.String()
		}}
		worker := f.wireWorker(w, 20, 50)
		res, err := worker.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 1 {
			t.Fatalf("quoted response=%+v err=%v", res, err)
		}
		got := f.reload(t, row.ID)
		if got.CategoryID == nil || *got.CategoryID != f.categoryID(t, "shopping") {
			t.Fatalf("quoted row not classified: %+v", got)
		}

		// Reordered refs map by ref, and an omitted ref stays unclassified.
		f2 := newAutoFixture(t)
		r0, _ := f2.txSvc.Create(ctx, f2.uid, service.CreateTransactionInput{AccountID: f2.acct, Amount: decimal.NewFromInt(-51), MerchantName: new("Ref Zero"), TransactionDate: f2.now})
		r1, _ := f2.txSvc.Create(ctx, f2.uid, service.CreateTransactionInput{AccountID: f2.acct, Amount: decimal.NewFromInt(-52), MerchantName: new("Ref Omitted"), TransactionDate: f2.now})
		r2, _ := f2.txSvc.Create(ctx, f2.uid, service.CreateTransactionInput{AccountID: f2.acct, Amount: decimal.NewFromInt(-53), MerchantName: new("Ref Two"), TransactionDate: f2.now})
		w2 := &autoWire{respond: func(req autoWireRequest) string {
			var b strings.Builder
			cw := csv.NewWriter(&b)
			// Reverse order and omit one ref; each verdict maps by ref, not
			// by positional guess.
			for i := len(req.candidates) - 1; i >= 0; i-- {
				c := req.candidates[i]
				name := ""
				if c.MerchantName != nil {
					name = *c.MerchantName
				}
				if name == "Ref Omitted" {
					continue
				}
				slug := "groceries"
				if name == "Ref Two" {
					slug = "shopping"
				}
				_ = cw.Write([]string{strconv.Itoa(c.Ref), slug, "0.95", "", "", "by ref"})
			}
			cw.Flush()
			return b.String()
		}}
		worker2 := f2.wireWorker(w2, 20, 50)
		res, err = worker2.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 2 || w2.calls != 1 {
			t.Fatalf("reordered refs=%+v err=%v", res, err)
		}
		got0, _ := repository.NewTransactionRepository(f2.db).GetByID(ctx, f2.uid, r0.ID)
		got1, _ := repository.NewTransactionRepository(f2.db).GetByID(ctx, f2.uid, r1.ID)
		got2, _ := repository.NewTransactionRepository(f2.db).GetByID(ctx, f2.uid, r2.ID)
		if got0.CategoryID == nil || *got0.CategoryID != f2.categoryID(t, "groceries") ||
			got2.CategoryID == nil || *got2.CategoryID != f2.categoryID(t, "shopping") || got1.CategoryID != nil {
			t.Fatalf("ref mapping wrong: %+v %+v %+v", got0, got1, got2)
		}

		// Malformed duplicate response never applies partial results.
		f3 := newAutoFixture(t)
		r3, _ := f3.txSvc.Create(ctx, f3.uid, service.CreateTransactionInput{AccountID: f3.acct, Amount: decimal.NewFromInt(-60), MerchantName: new("Bad Ref"), TransactionDate: f3.now})
		w3 := &autoWire{respond: func(req autoWireRequest) string {
			var b strings.Builder
			cw := csv.NewWriter(&b)
			_ = cw.Write([]string{"0", "groceries", "0.95", "", "", "first"})
			_ = cw.Write([]string{"0", "shopping", "0.95", "", "", "duplicate"})
			cw.Flush()
			return b.String()
		}}
		worker3 := f3.wireWorker(w3, 20, 50)
		res, err = worker3.RunOnce(ctx)
		if err != nil || res.Calls != 1 || res.Applied != 0 || f3.queueCount(t) != 1 {
			t.Fatalf("duplicate ref response=%+v err=%v queue=%d", res, err, f3.queueCount(t))
		}
		if got := f3.reload(t, r3.ID); got.CategoryID != nil {
			t.Fatalf("malformed response applied partial result: %+v", got)
		}
	})

	t.Run("long account batches match full analysis estimate", func(t *testing.T) {
		f := newAutoFixture(t)
		for i := range 140 {
			name := fmt.Sprintf("Long Vendor %03d %s", i, strings.Repeat("q", 55))
			mkTxn(t, f.db, f.uid, f.acct, merchant(name), withDescription("Synthetic long description "+name), func(r *model.Transaction) {
				r.Amount = decimal.NewFromInt(int64(-100 - i))
				r.TransactionDate = time.Date(2026, 6, 1+(i%20), 0, 0, 0, 0, time.UTC)
				r.CategoryID = nil
				r.ReviewedAt = nil
			})
		}
		w := &autoWire{}
		f.organizer.WithPatterns(f.settings, func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
			return ai.NewPatternCategorizerWithTransport(p, w)
		}, 140)
		start, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.PendingPatterns != 140 || start.Estimate == nil || start.Estimate.Calls < 2 {
			t.Fatalf("full estimate start=%+v err=%v calls=%d", start, err, w.calls)
		}
		wantCalls := start.Estimate.Calls - 1
		res := start
		for res.PendingPatterns > 0 {
			req := service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: res.AnalysisKey}
			res, err = f.organizer.Organize(ctx, f.uid, true, req)
			if err != nil {
				t.Fatalf("batch analyze: %+v err=%v", res, err)
			}
		}
		if w.calls != wantCalls {
			t.Fatalf("estimate calls=%d actual=%d", wantCalls, w.calls)
		}
		for i, req := range w.requests {
			if len(req.candidates) == 0 || len(req.candidates) > 140 {
				t.Fatalf("request %d candidates=%d", i, len(req.candidates))
			}
			accountKeys := map[string]bool{}
			for _, c := range req.candidates {
				accountKeys[c.AccountType+"/"+c.Institution+"/"+c.AccountCurrency] = true
			}
			if len(accountKeys) != 1 || !strings.Contains(req.user, "ACCOUNT\nchecking,fixture,USD\n") {
				t.Fatalf("request %d mixed or lost account context: %v", i, accountKeys)
			}
			if strings.Contains(req.user, "user_id") || strings.Contains(req.user, "transaction_id") || strings.Contains(req.user, "account_id") {
				t.Fatalf("request %d leaked internal id", i)
			}
		}
	})
}

func TestClassificationHistoryReplay(t *testing.T) {
	ctx := context.Background()
	f := newAutoFixture(t)
	groceries, shopping := f.categoryID(t, "groceries"), f.categoryID(t, "shopping")
	now := time.Now().UTC()

	// A second account's history must never enter this account's request.
	account1, err := repository.NewAccountRepository(f.db).GetByID(ctx, f.uid, f.acct)
	if err != nil {
		t.Fatal(err)
	}
	other := &model.Account{UserID: f.uid, Name: "History Other", InstitutionSlug: "other-bank", AccountType: "checking", PrimaryQuoteAssetID: account1.PrimaryQuoteAssetID, IsActive: true}
	if err := f.db.Create(other).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.db.Unscoped().Where("account_id = ?", other.ID).Delete(&model.Transaction{})
		f.db.Delete(&model.Account{}, other.ID)
	})
	if _, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: other.ID, Amount: decimal.NewFromInt(-19), MerchantName: new("Other Account Shop"),
		CategoryID: &shopping, TransactionDate: now.Add(-72 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	// Same-account confirmed example for this merchant.
	if _, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-30), MerchantName: new("Orbit Corner"),
		Description: new("Orbit Corner monthly"), CategoryID: &groceries, TransactionDate: now.Add(-72 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	// First run the full analysis before any chronological auto entry.
	fullStart, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || fullStart.ReanalyzeSince == nil {
		t.Fatal(err, fullStart)
	}
	if _, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: fullStart.ReanalyzeSince, Analyze: true, AnalysisKey: fullStart.AnalysisKey}); err != nil {
		t.Fatalf("full scan before replay: %v", err)
	}
	f.fake.calls = 0
	f.fake.candidates = nil

	// Chronological automatic entry sees only earlier same-account confirmed
	// evidence, never the other account or its own future row.
	first, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-18), MerchantName: new("Orbit Corner"),
		Description: new("Orbit Corner monthly"), TransactionDate: now.Add(-48 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.run(t)
	if len(f.fake.candidates) != 1 || len(f.fake.candidates[0]) != 1 {
		t.Fatalf("first history calls: %+v", f.fake.candidates)
	}
	cand := f.fake.candidates[0][0]
	if len(cand.History) == 0 || len(cand.Examples) == 0 {
		t.Fatalf("first row did not receive same-account history: %+v", cand)
	}
	foundConfirmed := false
	for _, h := range cand.History {
		if h.Category == "Groceries" && h.Source == "user" && h.Direction == categorization.AmountSignDebit {
			foundConfirmed = true
		}
		if h.Category == "Shopping" && h.Source == "user" {
			t.Fatalf("other account history leaked: %+v", h)
		}
	}
	if !foundConfirmed {
		t.Fatalf("confirmed history missing: %+v", cand.History)
	}
	for _, ex := range cand.Examples {
		if ex.MerchantName == "Other Account Shop" {
			t.Fatalf("other account example leaked: %+v", ex)
		}
		if ex.MerchantName == "Orbit Corner" && ex.Category == "Groceries" && ex.Source == "user" {
			continue
		}
	}
	// Preview must not have changed the selected manual row, and the auto row
	// itself is now a model prediction, not a confirmed example.
	reloadedFirst := f.reload(t, first.ID)
	if reloadedFirst.CategoryID == nil || *reloadedFirst.CategoryID != groceries || valueStr(reloadedFirst.CategorizationMethod) != "ai" {
		t.Fatalf("first auto row: %+v", reloadedFirst)
	}

	// User correction immediately changes later extraction and is labelled.
	if _, err := f.txSvc.Update(ctx, f.uid, first.ID, service.UpdateTransactionInput{CategoryID: &shopping}); err != nil {
		t.Fatal(err)
	}
	second, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-22), MerchantName: new("Orbit Corner"),
		Description: new("Orbit Corner second"), TransactionDate: now.Add(-36 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.fake.candidates = nil
	f.run(t)
	if len(f.fake.candidates) != 1 || len(f.fake.candidates[0]) != 1 {
		t.Fatalf("correction call candidates: %+v", f.fake.candidates)
	}
	correctionCand := f.fake.candidates[0][0]
	foundCorrection := false
	for _, h := range correctionCand.History {
		if h.Category == "Shopping" && h.Source == "user" && h.Correction {
			foundCorrection = true
		}
	}
	if !foundCorrection {
		t.Fatalf("user correction missing from history stats: %+v", correctionCand.History)
	}
	foundCorrectionExample := false
	for _, ex := range correctionCand.Examples {
		if ex.MerchantName == "Orbit Corner" && ex.Category == "Shopping" && ex.Correction && ex.Source == "user" {
			foundCorrectionExample = true
		}
	}
	if !foundCorrectionExample {
		t.Fatalf("user correction missing from examples: %+v", correctionCand.Examples)
	}
	_ = second

	// Undo removes an applied prediction from subsequent history.
	undoRow, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-25), MerchantName: new("Undo Orbit"),
		Description: new("Undo Orbit"), TransactionDate: now.Add(-24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.fake.candidates = nil
	f.run(t)
	run, err := f.organizer.LatestApplyRun(ctx, f.uid)
	if err != nil || run.Scope != "auto" || run.RowsChanged != 1 {
		t.Fatalf("undo row auto run=%+v err=%v", run, err)
	}
	if _, err := f.organizer.UndoApply(ctx, f.uid, run.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.reload(t, undoRow.ID); got.CategoryID != nil {
		t.Fatalf("undo row not restored: %+v", got)
	}
	afterUndo, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-26), MerchantName: new("After Undo Orbit"),
		Description: new("After Undo Orbit"), TransactionDate: now.Add(-18 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.fake.candidates = nil
	f.run(t)
	if len(f.fake.candidates) != 1 || len(f.fake.candidates[0]) != 1 {
		t.Fatalf("after undo call candidates: %+v", f.fake.candidates)
	}
	for _, ex := range f.fake.candidates[0][0].Examples {
		if ex.MerchantName == "Undo Orbit" {
			t.Fatalf("undone prediction stayed in history: %+v", ex)
		}
	}
	_ = afterUndo

	// Deleting a corrected row removes it from later examples.
	if err := f.txSvc.DeleteFlow(ctx, f.uid, first.ID); err != nil {
		t.Fatal(err)
	}
	afterDelete, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-27), MerchantName: new("After Delete Orbit"),
		Description: new("After Delete Orbit"), TransactionDate: now.Add(-12 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.fake.candidates = nil
	f.run(t)
	if len(f.fake.candidates) != 1 || len(f.fake.candidates[0]) != 1 {
		t.Fatalf("after delete call candidates: %+v", f.fake.candidates)
	}
	for _, ex := range f.fake.candidates[0][0].Examples {
		if ex.MerchantName == "Orbit Corner" {
			t.Fatalf("deleted row stayed in examples: %+v", ex)
		}
	}
	_ = afterDelete

	// A trial custom Organize guidance never changes the default automatic
	// guidance or leaks its unapplied proposal into confirmed examples.
	if _, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true}); err != nil {
		t.Fatal(err)
	}
	trialPrompt := "Trial prompt: prefer experimental categories for this scan only."
	start, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, ClassificationPrompt: trialPrompt})
	if err != nil {
		t.Fatal(err)
	}
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "shopping", Confidence: .98, Reason: "trial"})
		}
		return out
	}
	if _, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince, ClassificationPrompt: trialPrompt, Analyze: true, AnalysisKey: start.AnalysisKey}); err != nil {
		t.Fatal(err)
	}
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .96, Reason: "synthetic auto"})
		}
		return out
	}
	lastRow, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
		AccountID: f.acct, Amount: decimal.NewFromInt(-28), MerchantName: new("Final Replay Market"),
		Description: new("Final Replay Market"), TransactionDate: now.Add(-1 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.fake.candidates = nil
	f.run(t)
	if len(f.providers) == 0 {
		t.Fatal("auto provider was not captured")
	}
	lastProvider := f.providers[len(f.providers)-1]
	if !lastProvider.ScanAnalysis || lastProvider.ClassificationPrompt != "" {
		t.Fatalf("automatic guidance not isolated from trial prompt: %+v", lastProvider)
	}
	if got := f.reload(t, lastRow.ID); got.CategoryID == nil || *got.CategoryID != groceries || valueStr(got.CategorizationMethod) != "ai" {
		t.Fatalf("final replay row not classified with default guidance: %+v", got)
	}
}

// A proposed missing category waits for the owner: automatic classification
// neither files the row nor asks again about the same purchase.
func TestAutoClassificationLeavesMissingCategoryToOwner(t *testing.T) {
	f := newAutoFixture(t)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, NewName: "Stock Purchases", Parent: "Investments", Confidence: .99})
		}
		return out
	}
	row := mkTxn(t, f.db, f.uid, f.acct, merchant("Synthetic Broker"))
	if _, err := repository.EnqueueClassificationTransactions(t.Context(), f.db, f.uid, []int64{row.ID}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if res := f.run(t); res.Calls != 1 || res.Applied != 0 {
		t.Fatalf("result=%+v", res)
	}
	if got := f.reload(t, row.ID); got.CategoryID != nil || got.ReviewedAt != nil {
		t.Fatalf("proposal was filed automatically: %+v", got)
	}
	if res := f.run(t); res.Calls != 0 || f.fake.calls != 1 || f.queueCount(t) != 0 {
		t.Fatalf("proposal was asked again: %+v calls=%d queue=%d", res, f.fake.calls, f.queueCount(t))
	}
}

func TestAutoClassificationPassUndo(t *testing.T) {
	ctx := context.Background()
	f := newAutoFixture(t)
	var rows []*model.Transaction
	for i := range 2 {
		row, err := f.txSvc.Create(ctx, f.uid, service.CreateTransactionInput{
			AccountID: f.acct, Amount: decimal.NewFromInt(int64(-41 - i)),
			MerchantName: new(fmt.Sprintf("Pass Undo Market %d", i)), TransactionDate: f.now,
		})
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	res := f.run(t)
	if res.Calls != 1 || res.Applied != 2 {
		t.Fatalf("pass result=%+v", res)
	}
	run, err := f.organizer.LatestApplyRun(ctx, f.uid)
	if err != nil || run.Scope != "auto" || run.RowsChanged != 2 {
		t.Fatalf("shared pass run=%+v err=%v", run, err)
	}
	if _, err := f.organizer.UndoApply(ctx, f.uid, run.ID); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		got := f.reload(t, row.ID)
		if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("pass row not restored: %+v", got)
		}
	}
}
