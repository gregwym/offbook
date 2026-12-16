package service_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func groupFor(res service.ApplyResult, merchant string) *service.PatternGroup {
	for i := range res.Groups {
		if res.Groups[i].Merchant == merchant {
			return &res.Groups[i]
		}
	}
	return nil
}

// TestReanalyzeSuggestsForOwnCategories covers #954: a re-analysis asks
// again about every merchant, including ones the owner categorized and ones
// with a cached verdict, and an owner category only changes when the owner
// picks the suggestion.
func TestReanalyzeSuggestsForOwnCategories(t *testing.T) {
	_, uid, acct, own, g := newRuleApplySvc(t)
	ctx := t.Context()
	f := &fakeCategorizer{respond: groceryAnswer}
	svc, _ := patternsForTest(t, g, uid, f)
	groceries := categorySlugID(t, g, "groceries")
	if own == groceries {
		t.Fatal("fixture category must differ from the suggestion")
	}
	store := mkTxn(t, g, uid, acct, merchant("Store"), withManualCategory(own), func(r *model.Transaction) { r.ReviewedAt = new(time.Now().UTC()) })
	cafe := mkTxn(t, g, uid, acct, merchant("Cafe"))

	// The normal organizer leaves the owner's category alone and caches Cafe.
	normal, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
	if err != nil || normal.PendingPatterns != 1 || normal.ReanalyzeSince != nil || normal.Estimate != nil {
		t.Fatal(normal, err)
	}
	if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: normal.AnalysisKey}); err != nil || f.calls != 1 {
		t.Fatal(err, f.calls)
	}

	// A pass cannot be analyzed or applied without its start.
	if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Analyze: true, AnalysisKey: normal.AnalysisKey}); !errors.Is(err, service.ErrPatternChanged) {
		t.Fatal("analyze without since", err)
	}
	if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: new(time.Now().Add(time.Hour))}); !errors.Is(err, service.ErrPatternChanged) {
		t.Fatal("future since", err)
	}

	time.Sleep(1100 * time.Millisecond) // since is truncated to the second
	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 2 {
		t.Fatal(start, err)
	}
	if e := start.Estimate; e == nil || e.Patterns != 2 || e.Calls != 1 || e.Effort != categorization.EffortNone || e.InputTokens <= categorization.EstimatedPromptTokens || e.OutputTokens != 2*categorization.EstimatedOutputPerPattern || e.USD != nil {
		t.Fatalf("estimate %+v", start.Estimate)
	}
	since := start.ReanalyzeSince
	r, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since, Analyze: true, AnalysisKey: start.AnalysisKey})
	if err != nil || r.Calls != 1 || r.PendingPatterns != 0 || f.calls != 2 {
		t.Fatal(r, err, f.calls)
	}

	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil || preview.PendingPatterns != 0 {
		t.Fatal(preview, err)
	}
	s := groupFor(preview, "STORE")
	if s == nil || !s.Review || !s.ChangesCategory || s.To != "Groceries" || s.Create || s.Reliable || !strings.HasPrefix(s.Reason, "AI suggests Groceries instead of ") {
		t.Fatalf("own category %+v", s)
	}

	// Applying without a selection leaves the owner's category.
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Reanalyze: true, Since: since}); err != nil {
		t.Fatal(err)
	}
	txRepo := repository.NewTransactionRepository(g)
	if got, _ := txRepo.GetByID(ctx, uid, store.ID); *got.CategoryID != own || *got.CategorizationMethod != "manual" {
		t.Fatalf("owner category changed: %+v", got)
	}
	if got, _ := txRepo.GetByID(ctx, uid, cafe.ID); got.CategoryID == nil || *got.CategoryID != groceries {
		t.Fatalf("uncategorized flow: %+v", got)
	}

	// Picking the suggestion makes it the owner's category.
	preview, err = svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if s = groupFor(preview, "STORE"); err != nil || s == nil {
		t.Fatal(preview, err)
	}
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Reanalyze: true, Since: since, Selected: []string{s.Key}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := txRepo.GetByID(ctx, uid, store.ID); *got.CategoryID != groceries || *got.CategorizationMethod != "manual" {
		t.Fatalf("picked suggestion: %+v", got)
	}

	// The normal organizer still never asks about the owner's category.
	after, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
	if err != nil || after.PendingPatterns != 0 || groupFor(after, "STORE") != nil {
		t.Fatal(after, err)
	}
}

// TestReanalyzeEstimateUsesThinkingDepth checks the depth setting, its
// validation and the priced estimate for a known model.
func TestReanalyzeEstimateUsesThinkingDepth(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	ctx := t.Context()
	f := &fakeCategorizer{respond: groceryAnswer}
	svc, settings := patternsForTest(t, g, uid, f)
	mkTxn(t, g, uid, acct, merchant("Cafe"))

	view, err := settings.Get(ctx, uid)
	if err != nil || view.ReasoningEffort != categorization.EffortNone || view.ReasoningEfforts == nil || len(view.ReasoningEfforts) != 0 {
		t.Fatalf("unknown model %+v %v", view, err)
	}
	if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{ReasoningEffort: new("high")}); !errors.Is(err, service.ErrReasoningEffort) {
		t.Fatal("unknown model accepted a depth", err)
	}
	view, err = settings.Update(ctx, uid, service.UpdateUserSettingsInput{PreferredModel: new("gpt-6-luna"), AutoCategorize: new(true), ConfirmCategorization: true, ReasoningEffort: new("high")})
	if err != nil || view.ReasoningEffort != "high" || !slices.Equal(view.ReasoningEfforts, []string{"none", "low", "medium", "high"}) {
		t.Fatalf("luna %+v %v", view, err)
	}
	if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{ReasoningEffort: new("xhigh")}); !errors.Is(err, service.ErrReasoningEffort) {
		t.Fatal("unsupported depth accepted", err)
	}
	p, err := settings.Resolve(ctx, uid)
	if err != nil || p.Effort != "high" {
		t.Fatal(p, err)
	}

	res, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	e := res.Estimate
	if err != nil || e == nil || e.Effort != "high" || e.Calls != 1 || e.OutputTokens != categorization.EstimatedOutputPerPattern+categorization.ReasoningAllowance("high") || e.USD == nil || *e.USD <= 0 {
		t.Fatalf("estimate %+v %v", e, err)
	}

	// Switching to a model without a known parameter drops the depth.
	view, err = settings.Update(ctx, uid, service.UpdateUserSettingsInput{PreferredModel: new("fixture-model"), AutoCategorize: new(true), ConfirmCategorization: true})
	if err != nil || view.ReasoningEffort != categorization.EffortNone {
		t.Fatalf("model switch %+v %v", view, err)
	}
	if p, err = settings.Resolve(ctx, uid); err != nil || p.Effort != "" {
		t.Fatal(p, err)
	}
}
