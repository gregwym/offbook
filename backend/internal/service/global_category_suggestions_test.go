package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

type globalSuggestionFixture struct {
	db        *gorm.DB
	uid       int64
	acct      int64
	fake      *fakeCategorizer
	settings  *testTarget
	svc       *service.CategorizationRuleService
	root      model.Category
	lifestyle model.Category
	coffee    model.Category
	snacks    model.Category
	outings   model.Category
	empty     model.Category
}

func newGlobalSuggestionFixture(t *testing.T) *globalSuggestionFixture {
	t.Helper()
	_, uid, acct, _, db := newRuleApplySvc(t)
	db.Exec("DELETE FROM classification_budget_days")
	db.Exec("DELETE FROM classification_work_items WHERE user_id = ?", uid)
	db.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", uid)
	t.Cleanup(func() {
		db.Exec("DELETE FROM classification_budget_days")
		db.Exec("DELETE FROM classification_work_items WHERE user_id = ?", uid)
		db.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", uid)
	})
	fake := &fakeCategorizer{respond: groceryAnswer}
	svc, settings := patternsForTest(t, db, uid, fake)
	catSvc := service.NewCategoryService(db)
	root, err := catSvc.Create(t.Context(), uid, service.CreateCategoryInput{Name: "Synthetic Dining"})
	if err != nil {
		t.Fatal(err)
	}
	lifestyle, err := catSvc.Create(t.Context(), uid, service.CreateCategoryInput{Name: "Synthetic Lifestyle"})
	if err != nil {
		t.Fatal(err)
	}
	coffee, err := catSvc.Create(t.Context(), uid, service.CreateCategoryInput{Name: "Synthetic Coffee", ParentID: &root.ID})
	if err != nil {
		t.Fatal(err)
	}
	snacks, err := catSvc.Create(t.Context(), uid, service.CreateCategoryInput{Name: "Synthetic Snacks", ParentID: &root.ID})
	if err != nil {
		t.Fatal(err)
	}
	outings, err := catSvc.Create(t.Context(), uid, service.CreateCategoryInput{Name: "Synthetic Outings", ParentID: &lifestyle.ID})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := catSvc.Create(t.Context(), uid, service.CreateCategoryInput{Name: "Synthetic Empty"})
	if err != nil {
		t.Fatal(err)
	}
	f := &globalSuggestionFixture{db: db, uid: uid, acct: acct, fake: fake, settings: settings, svc: svc,
		root: *root, lifestyle: *lifestyle, coffee: *coffee, snacks: *snacks, outings: *outings, empty: *empty}
	day := time.Date(2026, time.December, 10, 0, 0, 0, 0, time.UTC)
	add := func(desc string, cat int64, amount int64, days int) *model.Transaction {
		opts := []func(*model.Transaction){withDescription(desc), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(amount)
			r.TransactionDate = day.AddDate(0, 0, days)
		}}
		if cat != 0 {
			opts = append(opts, withManualCategory(cat), func(r *model.Transaction) {
				r.ReviewedAt = new(day.AddDate(0, 0, days))
			})
		}
		return mkTxn(t, db, uid, acct, opts...)
	}
	add("Synthetic Coffee Morning contact@example.test", coffee.ID, -7, 0)
	add("Synthetic Coffee Afternoon", coffee.ID, -8, 1)
	add("Synthetic Snacks Box", snacks.ID, -9, 2)
	add("Synthetic Outings Ticket", outings.ID, -15, 3)
	// A split line also references coffee for CategoryUsage.
	splitTx := mkTxn(t, db, uid, acct, withDescription("Synthetic Split Purchase"), withManualCategory(root.ID), func(r *model.Transaction) {
		r.Amount = decimal.NewFromInt(-20)
		r.TransactionDate = day.AddDate(0, 0, 4)
		r.ReviewedAt = new(day.AddDate(0, 0, 4))
	})
	if err := repository.NewTransactionRepository(db).ReplaceSplits(t.Context(), uid, splitTx.ID, []model.TransactionSplit{
		{CategoryID: &coffee.ID, Amount: decimal.NewFromInt(-10)},
		{CategoryID: &snacks.ID, Amount: decimal.NewFromInt(-10)},
	}); err != nil {
		t.Fatal(err)
	}
	rule := model.CategorizationRule{UserID: uid, Pattern: "Synthetic Coffee", MatchType: "contains", CategoryID: &coffee.ID, IsActive: true}
	if err := db.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&rule) })
	budget := model.Budget{UserID: &uid, CategoryID: coffee.ID, Period: "monthly", Amount: decimal.NewFromInt(50), IsActive: true}
	if err := db.Create(&budget).Error; err != nil {
		t.Fatal(err)
	}
	// One uncategorized row gives the global pass a normal candidate task too.
	add("Synthetic New Merchant", 0, -11, 5)
	return f
}

func (f *globalSuggestionFixture) categorySuggestionReview(input categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error) {
	if len(input.Categories) == 0 {
		return nil, errors.New("no categories")
	}
	foundCoffee := false
	for _, c := range input.Categories {
		if c.Slug == f.coffee.Slug && c.Usage.Transactions >= 2 {
			foundCoffee = true
		}
	}
	if !foundCoffee {
		return nil, errors.New("owner-visible usage missing")
	}
	return []categorization.CategoryReviewSuggestion{
		{Action: "rename", CategorySlug: f.coffee.Slug, NewName: "Synthetic Cafes", Reason: "Most synthetic visits are cafe stops.", Examples: []string{"ignored model example"}, Confidence: .92},
		{Action: "merge", CategorySlug: f.snacks.Slug, TargetSlug: f.coffee.Slug, Reason: "Snack boxes fit the coffee category.", Confidence: .9},
		{Action: "move", CategorySlug: f.outings.Slug, NewParentSlug: f.root.Slug, Reason: "Outings belong with the dining group.", Confidence: .9},
		// No-op, unknown target, zero-usage category and an unsupported action
		// are filtered instead of adding filler.
		{Action: "rename", CategorySlug: f.coffee.Slug, NewName: "Synthetic Coffee", Reason: "No change.", Confidence: .99},
		{Action: "rename", CategorySlug: "missing-slug", NewName: "Ghost", Reason: "Missing.", Confidence: .99},
		{Action: "rename", CategorySlug: f.empty.Slug, NewName: "Unused Rename", Reason: "No usage.", Confidence: .99},
		{Action: "delete", CategorySlug: f.root.Slug, Reason: "Unsupported.", Confidence: .99},
	}, nil
}

func (f *globalSuggestionFixture) startGlobal(t *testing.T) (service.ApplyResult, service.ApplyResult) {
	t.Helper()
	offer, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || offer.ReanalyzeSince == nil || offer.AnalysisKey == "" || offer.Estimate == nil {
		t.Fatalf("offer=%+v err=%v", offer, err)
	}
	started, err := f.svc.StartAnalysisJob(t.Context(), f.uid, service.PatternRequest{
		Analyze: true, Reanalyze: true, Since: offer.ReanalyzeSince, AnalysisKey: offer.AnalysisKey,
	})
	if err != nil || started.AnalysisJob == nil || started.AnalysisJob.State != "running" {
		t.Fatalf("started=%+v err=%v", started, err)
	}
	return offer, started
}

func categorySnapshot(t *testing.T, db *gorm.DB, uid int64) string {
	t.Helper()
	var rows []model.Category
	if err := db.Where("user_id = ? OR user_id IS NULL", uid).Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(rows)
	return string(data)
}

func TestGlobalCategorySuggestions(t *testing.T) {
	t.Run("global analysis shows evidence-backed existing category suggestions without changing them", func(t *testing.T) {
		f := newGlobalSuggestionFixture(t)
		f.fake.review = f.categorySuggestionReview
		offer, _ := f.startGlobal(t)
		if offer.Estimate.Calls != 2 || offer.Estimate.Patterns == 0 {
			t.Fatalf("estimate must include candidate and summary requests: %+v", offer.Estimate)
		}
		beforeCategories := categorySnapshot(t, f.db, f.uid)
		coffeeUsage, err := repository.NewCategoryRepository(f.db).Usage(t.Context(), f.uid, f.coffee.ID)
		if err != nil || coffeeUsage.Transactions != 2 || coffeeUsage.Splits != 1 || coffeeUsage.Rules != 1 || coffeeUsage.Budgets != 1 {
			t.Fatalf("coffee usage=%+v err=%v", coffeeUsage, err)
		}
		worker := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10)
		if _, err := worker.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		job := jobFromDB(t, f.db, f.uid)
		if job.State != "completed" || job.SummaryState != "completed" || job.RemainingTasks != 0 || job.FailedTasks != 0 ||
			job.Batches != f.fake.calls+1 || f.fake.reviewCalls != 1 {
			t.Fatalf("job=%+v candidate calls=%d review calls=%d", job, f.fake.calls, f.fake.reviewCalls)
		}
		if after := categorySnapshot(t, f.db, f.uid); after != beforeCategories {
			t.Fatalf("global summary changed user categories")
		}
		preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
		if err != nil || preview.PendingPatterns != 0 || len(preview.CategorySuggestions) != 3 {
			t.Fatalf("preview suggestions=%+v err=%v", preview.CategorySuggestions, err)
		}
		byAction := map[string]service.CategorySuggestion{}
		for _, s := range preview.CategorySuggestions {
			byAction[s.Action] = s
		}
		rename := byAction["rename"]
		examples := strings.Join(rename.Examples, " | ")
		if rename.CategoryID != f.coffee.ID || rename.Before != "Synthetic Dining › Synthetic Coffee" ||
			rename.After != "Synthetic Dining › Synthetic Cafes" || rename.ProposedName != "Synthetic Cafes" ||
			rename.Reason == "" || rename.Usage != coffeeUsage || len(rename.Examples) == 0 ||
			!strings.Contains(examples, "Synthetic Coffee") || strings.Contains(examples, "contact@") {
			t.Fatalf("rename suggestion=%+v examples=%q usage=%+v", rename, examples, coffeeUsage)
		}
		merge := byAction["merge"]
		if merge.CategoryID != f.snacks.ID || merge.TargetID != f.coffee.ID || merge.Before != "Synthetic Dining › Synthetic Snacks" ||
			merge.After != "Synthetic Dining › Synthetic Coffee" || merge.Reason == "" || merge.Usage.Transactions == 0 {
			t.Fatalf("merge suggestion=%+v", merge)
		}
		move := byAction["move"]
		if move.CategoryID != f.outings.ID || move.Before != "Synthetic Lifestyle › Synthetic Outings" ||
			move.After != "Synthetic Dining › Synthetic Outings" || move.ProposedParentID == nil || *move.ProposedParentID != f.root.ID {
			t.Fatalf("move suggestion=%+v", move)
		}
		// Applying transaction groups is unrelated to existing category
		// suggestions and must never rename, move or merge a category.
		if _, err := f.svc.Organize(t.Context(), f.uid, false, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince}); err != nil {
			t.Fatal(err)
		}
		if after := categorySnapshot(t, f.db, f.uid); after != beforeCategories {
			t.Fatalf("apply changed existing categories implicitly")
		}
		// A normal reopen can still see the persisted latest suggestions.
		reopened, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{})
		if err != nil || len(reopened.CategorySuggestions) != 3 {
			t.Fatalf("reopened suggestions=%+v err=%v", reopened.CategorySuggestions, err)
		}
	})

	t.Run("empty suggestions stay hidden", func(t *testing.T) {
		f := newGlobalSuggestionFixture(t)
		f.fake.review = func(categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error) {
			return nil, nil
		}
		offer, _ := f.startGlobal(t)
		if _, err := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10).RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		job := jobFromDB(t, f.db, f.uid)
		if job.State != "completed" || job.SummaryState != "completed" || f.fake.reviewCalls != 1 {
			t.Fatalf("job=%+v reviews=%d", job, f.fake.reviewCalls)
		}
		preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
		if err != nil || len(preview.CategorySuggestions) != 0 {
			t.Fatalf("empty suggestions not hidden: %+v err=%v", preview.CategorySuggestions, err)
		}
	})

	t.Run("summary failure keeps completed analysis and retry only reruns summary", func(t *testing.T) {
		f := newGlobalSuggestionFixture(t)
		f.fake.review = func(categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error) {
			return nil, service.AnalysisInvalid
		}
		offer, _ := f.startGlobal(t)
		beforeCategories := categorySnapshot(t, f.db, f.uid)
		worker := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10)
		if _, err := worker.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		failed := jobFromDB(t, f.db, f.uid)
		if failed.State != "failed" || failed.SummaryState != "failed" || failed.LastError == nil || *failed.LastError != string(service.AnalysisInvalid) ||
			failed.RemainingTasks != 0 || failed.FailedTasks != 0 || failed.CompletedTasks != failed.TotalTasks || f.fake.reviewCalls != 1 {
			t.Fatalf("failed summary job=%+v reviews=%d", failed, f.fake.reviewCalls)
		}
		callsAfterFail := f.fake.calls
		cacheAfterFail, err := repository.PatternVerdicts(t.Context(), f.db, f.uid)
		if err != nil || len(cacheAfterFail) == 0 {
			t.Fatalf("completed analysis cache lost: %d err=%v", len(cacheAfterFail), err)
		}
		preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
		if err != nil || preview.PendingPatterns != 0 || len(preview.Groups) == 0 || len(preview.CategorySuggestions) != 0 {
			t.Fatalf("saved groups after summary failure=%+v suggestions=%+v err=%v", preview.Groups, preview.CategorySuggestions, err)
		}
		if after := categorySnapshot(t, f.db, f.uid); after != beforeCategories {
			t.Fatalf("failed summary changed categories")
		}
		// Recover by retrying only the summary request; candidate answers stay
		// untouched and are not requested again.
		f.fake.review = f.categorySuggestionReview
		if retried, err := f.svc.ResumeAnalysisJob(t.Context(), f.uid, true); err != nil || retried == nil || retried.State != "running" || retried.SummaryState != "pending" {
			t.Fatalf("retry summary=%+v err=%v", retried, err)
		}
		if _, err := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10).RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		completed := jobFromDB(t, f.db, f.uid)
		if completed.State != "completed" || completed.SummaryState != "completed" || f.fake.calls != callsAfterFail || f.fake.reviewCalls != 2 {
			t.Fatalf("completed retry=%+v candidate calls=%d want=%d reviews=%d", completed, f.fake.calls, callsAfterFail, f.fake.reviewCalls)
		}
		afterCache, err := repository.PatternVerdicts(t.Context(), f.db, f.uid)
		if err != nil || len(afterCache) != len(cacheAfterFail) {
			t.Fatalf("summary retry changed saved candidate answers: %d vs %d err=%v", len(afterCache), len(cacheAfterFail), err)
		}
		recovered, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
		if err != nil || len(recovered.CategorySuggestions) != 3 {
			t.Fatalf("recovered suggestions=%+v err=%v", recovered.CategorySuggestions, err)
		}
		if after := categorySnapshot(t, f.db, f.uid); after != beforeCategories {
			t.Fatalf("recovered summary changed categories")
		}
	})
	// "" is a job row from before the summary columns were added.
	for _, state := range []string{"pending", ""} {
		t.Run("summary resumes alone after a restart, summary state "+strconv.Quote(state), func(t *testing.T) {
			f := newGlobalSuggestionFixture(t)
			f.fake.review = f.categorySuggestionReview
			offer, _ := f.startGlobal(t)
			runBatches(t, f.db, f.fake, f.settings, f.svc, 1)
			waiting := jobFromDB(t, f.db, f.uid)
			if waiting.State != "running" || waiting.SummaryState != "pending" || f.fake.reviewCalls != 0 || f.fake.calls != 1 {
				t.Fatalf("waiting summary=%+v reviews=%d calls=%d", waiting, f.fake.reviewCalls, f.fake.calls)
			}
			preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
			if err != nil || preview.PendingPatterns != 0 || preview.Estimate == nil || preview.Estimate.Patterns != 0 ||
				preview.Estimate.Calls != 1 || len(preview.Groups) == 0 || len(preview.CategorySuggestions) != 0 {
				t.Fatalf("waiting preview=%+v estimate=%+v err=%v", preview, preview.Estimate, err)
			}
			if err := f.db.Model(&model.ClassificationAnalysisJob{}).Where("id = ?", waiting.ID).Update("summary_state", state).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10).RunOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			completed := jobFromDB(t, f.db, f.uid)
			if completed.State != "completed" || completed.SummaryState != "completed" || f.fake.calls != 1 || f.fake.reviewCalls != 1 {
				t.Fatalf("resumed summary=%+v candidate calls=%d reviews=%d", completed, f.fake.calls, f.fake.reviewCalls)
			}
			final, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
			if err != nil || len(final.CategorySuggestions) != 3 {
				t.Fatalf("final suggestions=%+v err=%v", final.CategorySuggestions, err)
			}
		})
	}
}

// A suggestion is shown exactly when accepting it would save in Settings.
func TestCategorySuggestionsMatchSettingsRules(t *testing.T) {
	for name, tc := range map[string]struct {
		suggest func(f *globalSuggestionFixture) categorization.CategoryReviewSuggestion
		save    func(ctx context.Context, svc *service.CategoryService, f *globalSuggestionFixture) error
		ok      bool
	}{
		"rename": {
			func(f *globalSuggestionFixture) categorization.CategoryReviewSuggestion {
				return categorization.CategoryReviewSuggestion{Action: "rename", CategorySlug: f.coffee.Slug, NewName: "Synthetic Cafes"}
			},
			func(ctx context.Context, svc *service.CategoryService, f *globalSuggestionFixture) error {
				_, err := svc.Rename(ctx, f.uid, f.coffee.ID, "Synthetic Cafes")
				return err
			}, true,
		},
		"rename to a sibling's name": {
			func(f *globalSuggestionFixture) categorization.CategoryReviewSuggestion {
				return categorization.CategoryReviewSuggestion{Action: "rename", CategorySlug: f.coffee.Slug, NewName: "synthetic  snacks"}
			},
			func(ctx context.Context, svc *service.CategoryService, f *globalSuggestionFixture) error {
				_, err := svc.Rename(ctx, f.uid, f.coffee.ID, "synthetic  snacks")
				return err
			}, false,
		},
		"move": {
			func(f *globalSuggestionFixture) categorization.CategoryReviewSuggestion {
				return categorization.CategoryReviewSuggestion{Action: "move", CategorySlug: f.coffee.Slug, NewParentSlug: f.lifestyle.Slug}
			},
			func(ctx context.Context, svc *service.CategoryService, f *globalSuggestionFixture) error {
				_, err := svc.Update(ctx, f.uid, f.coffee.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &f.lifestyle.ID})
				return err
			}, true,
		},
		"move under a subcategory": {
			func(f *globalSuggestionFixture) categorization.CategoryReviewSuggestion {
				return categorization.CategoryReviewSuggestion{Action: "move", CategorySlug: f.coffee.Slug, NewParentSlug: f.outings.Slug}
			},
			func(ctx context.Context, svc *service.CategoryService, f *globalSuggestionFixture) error {
				_, err := svc.Update(ctx, f.uid, f.coffee.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &f.outings.ID})
				return err
			}, false,
		},
		"merge": {
			func(f *globalSuggestionFixture) categorization.CategoryReviewSuggestion {
				return categorization.CategoryReviewSuggestion{Action: "merge", CategorySlug: f.snacks.Slug, TargetSlug: f.coffee.Slug}
			},
			func(ctx context.Context, svc *service.CategoryService, f *globalSuggestionFixture) error {
				_, err := svc.Delete(ctx, f.uid, f.snacks.ID, &f.coffee.ID)
				return err
			}, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newGlobalSuggestionFixture(t)
			f.fake.review = func(categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error) {
				s := tc.suggest(f)
				s.Reason, s.Confidence = "Synthetic reason.", .95
				return []categorization.CategoryReviewSuggestion{s}, nil
			}
			offer, _ := f.startGlobal(t)
			if _, err := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10).RunOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
			if err != nil {
				t.Fatal(err)
			}
			saveErr := tc.save(t.Context(), service.NewCategoryService(f.db), f)
			if (len(preview.CategorySuggestions) == 1) != tc.ok || (saveErr == nil) != tc.ok {
				t.Fatalf("suggestions=%+v save err=%v, want ok=%v", preview.CategorySuggestions, saveErr, tc.ok)
			}
		})
	}
}
