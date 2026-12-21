package service_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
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

	// Immediate rerun: the old verdict must count as stale even in the same
	// second as the cached analysis.
	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 2 {
		t.Fatal(start, err)
	}
	if e := start.Estimate; e == nil || e.Patterns != 2 || e.Calls != 2 || e.Effort != categorization.EffortNone || e.InputTokens <= categorization.EstimatedPromptTokens || e.OutputTokens != 2*categorization.EstimatedOutputPerPattern+categorization.EstimatedCategoryReviewOutput || e.USD != nil {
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
	if err != nil || e == nil || e.Effort != "high" || e.Calls != 2 || e.OutputTokens != categorization.EstimatedOutputPerPattern+2*categorization.ReasoningAllowance("high")+categorization.EstimatedCategoryReviewOutput || e.USD == nil || *e.USD <= 0 {
		t.Fatalf("estimate %+v %v", e, err)
	}

	// Changing the depth after the estimate invalidates its analysis key, so
	// the model is not asked at a cost the owner did not approve.
	staleKey := res.AnalysisKey
	if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{ReasoningEffort: new("low")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: res.ReanalyzeSince, Analyze: true, AnalysisKey: staleKey}); !errors.Is(err, service.ErrPatternChanged) || f.calls != 0 {
		t.Fatalf("stale effort key accepted: calls=%d err=%v", f.calls, err)
	}
	updated, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: res.ReanalyzeSince})
	if err != nil || updated.AnalysisKey == staleKey || updated.Estimate == nil || updated.Estimate.Effort != "low" {
		t.Fatalf("updated estimate %+v %v", updated, err)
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

// A re-analysis may propose a new category for the owner's current category,
// but it stays an AI suggestion: unchecked and explained as X instead of Y.
func TestReanalyzeOwnNewCategoryIsSuggestion(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	ctx := t.Context()
	groceries := categorySlugID(t, g, "groceries")
	f := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .92, Reason: "specialty store", NewName: "Organic", Parent: "groceries"})
		}
		return out
	}}
	svc, _ := patternsForTest(t, g, uid, f)
	for range 2 {
		mkTxn(t, g, uid, acct, merchant("Store"), withManualCategory(groceries), func(r *model.Transaction) { r.ReviewedAt = new(time.Now().UTC()) })
	}
	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 1 {
		t.Fatal(start, err)
	}
	since := start.ReanalyzeSince
	if r, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since, Analyze: true, AnalysisKey: start.AnalysisKey}); err != nil || r.PendingPatterns != 0 || f.calls != 1 {
		t.Fatal(r, err, f.calls)
	}
	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	s := groupFor(preview, "STORE")
	if err != nil || s == nil || !s.Create || !s.Review || s.Reliable || s.To != "Organic" || s.Parent != "Groceries" || s.From != "Groceries" || !s.ChangesCategory || s.Count != 2 ||
		!strings.HasPrefix(s.Reason, "AI suggests Organic instead of Groceries · 92%") {
		t.Fatalf("owner new-category suggestion %+v %v", s, err)
	}
	// Leaving the suggestion unchecked changes nothing and creates nothing.
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Reanalyze: true, Since: since}); err != nil {
		t.Fatal(err)
	}
	var created int64
	if err := g.Model(&model.Category{}).Where("user_id=? AND name='Organic'", uid).Count(&created).Error; err != nil || created != 0 {
		t.Fatal("unselected suggestion created a category", created, err)
	}
	txRepo := repository.NewTransactionRepository(g)
	var rows []model.Transaction
	if err := g.Where("user_id=? AND merchant_name='Store'", uid).Find(&rows).Error; err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.CategoryID == nil || *row.CategoryID != groceries {
			t.Fatalf("owner category changed: %+v", row)
		}
	}
	// Picking it creates the category once and assigns both rows.
	preview, err = svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if s = groupFor(preview, "STORE"); err != nil || s == nil {
		t.Fatal(preview, err)
	}
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{
		Reanalyze: true, Since: since, Selected: []string{s.Key},
		Creates: map[string]service.PatternCategory{s.Key: {Name: "Organic", ParentID: &groceries}},
	})
	if err != nil || applied.Updated != 2 || applied.Recategorized != 2 {
		t.Fatal(applied, err)
	}
	var organic model.Category
	if err := g.Where("user_id=? AND name='Organic'", uid).First(&organic).Error; err != nil || organic.ParentID == nil || *organic.ParentID != groceries {
		t.Fatal(organic, err)
	}
	for _, row := range rows {
		got, err := txRepo.GetByID(ctx, uid, row.ID)
		if err != nil || got.CategoryID == nil || *got.CategoryID != organic.ID || *got.CategorizationMethod != "manual" {
			t.Fatal(got, err)
		}
	}
}

// Re-analysis includes manual, rule and history patterns, leaves transfer and
// security movements out, and keeps ordinary organizer counts and defaults.
func TestReanalyzeEligiblePatterns(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	ctx := t.Context()
	groceries := categorySlugID(t, g, "groceries")
	dining := categorySlugID(t, g, "food-and-dining")
	transfer := categorySlugID(t, g, "transfer")
	rule := model.CategorizationRule{UserID: uid, Pattern: "Ruled", MatchType: "contains", CategoryID: &dining, IsActive: true}
	if err := g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&rule) })
	mkTxn(t, g, uid, acct, merchant("Manual"), withManualCategory(groceries), func(r *model.Transaction) { r.ReviewedAt = new(time.Now().UTC()) })
	mkTxn(t, g, uid, acct, merchant("Ruled"), func(r *model.Transaction) {
		r.CategoryID = &dining
		r.CategorizationMethod = new("rule")
		r.CategorizationRuleID = &rule.ID
		r.ReviewedAt = new(time.Now().UTC())
	})
	// History comes from a prior manual choice for the same merchant key.
	mkTxn(t, g, uid, acct, merchant("History"), withManualCategory(groceries), func(r *model.Transaction) { r.ReviewedAt = new(time.Now().UTC()) })
	mkTxn(t, g, uid, acct, merchant("History"), withManualCategory(groceries), func(r *model.Transaction) {
		r.CategorizationMethod = new("history")
		r.ReviewedAt = new(time.Now().UTC())
	})
	mkTxn(t, g, uid, acct, merchant("Cafe"))
	mkTxn(t, g, uid, acct, merchant("Move"), withManualCategory(transfer), func(r *model.Transaction) { r.ReviewedAt = new(time.Now().UTC()) })
	asset, err := repository.NewAssetRepository(g).EnsureBySymbolKind(ctx, "UNITRESCAN", model.AssetKindCrypto, "Synthetic unit")
	if err != nil {
		t.Fatal(err)
	}
	units := mkTxn(t, g, uid, acct, merchant("Units"), func(r *model.Transaction) {
		r.AssetID = asset.ID
		r.ReviewedAt = new(time.Now().UTC())
	})
	sourceFor(t, g, units, "investment", `{"type":"buy","subtype":"buy"}`)

	f := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			name := ""
			if c.MerchantName != nil {
				name = *c.MerchantName
			}
			slug := "groceries"
			if name != "Cafe" {
				slug = "shopping"
			}
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .91, Reason: "rechecked"})
		}
		return out
	}}
	svc, _ := patternsForTest(t, g, uid, f)
	normal, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
	if err != nil || normal.PendingPatterns != 2 || normal.ReanalyzeSince != nil || normal.Estimate != nil {
		t.Fatalf("ordinary organizer %+v %v", normal, err)
	}
	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 6 || start.Estimate == nil || start.Estimate.Patterns != 6 {
		t.Fatalf("reanalysis start %+v %v", start, err)
	}
	since := start.ReanalyzeSince
	analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since, Analyze: true, AnalysisKey: start.AnalysisKey})
	if err != nil || analyzed.PendingPatterns != 0 || f.calls != 1 {
		t.Fatal(analyzed, err, f.calls)
	}
	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil {
		t.Fatal(err)
	}
	var histories int
	for _, s := range preview.Groups {
		s := s
		switch s.Merchant {
		case "MOVE":
			t.Fatalf("excluded pattern analyzed: %+v", s)
		case "UNITS":
			if !s.Review || !s.ChangesCategory || s.To != "Shopping" || s.Limitation == "" || !strings.Contains(s.Reason, "reports") {
				t.Fatalf("security movement proposal must stay limited: %+v", s)
			}
		case "CAFE":
			if s.Review || !s.ChangesCategory || s.To != "Groceries" {
				t.Fatalf("ordinary confident suggestion %+v", s)
			}
		case "MANUAL", "RULED":
			if !s.Review || !s.ChangesCategory || s.To != "Shopping" || s.Reliable || !strings.HasPrefix(s.Reason, "AI suggests Shopping instead of ") {
				t.Fatalf("owner category %s %+v", s.Merchant, s)
			}
		case "HISTORY":
			histories += s.Count
			if !s.Review || !s.ChangesCategory || s.To != "Shopping" || s.Reliable || !strings.HasPrefix(s.Reason, "AI suggests Shopping instead of ") {
				t.Fatalf("history category %+v", s)
			}
		}
	}
	if histories != 2 {
		t.Fatalf("history rows analyzed = %d, want 2 (%+v)", histories, preview.Groups)
	}
}

// The organizer HTTP handler binds reanalyze/since/prompt to a persisted
// background job instead of running a paid batch inside the request (#977).
func TestReanalyzeHandlerBindsSince(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	g.Exec("DELETE FROM classification_budget_days")
	g.Exec("DELETE FROM classification_work_items WHERE user_id = ?", uid)
	g.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", uid)
	t.Cleanup(func() {
		g.Exec("DELETE FROM classification_budget_days")
		g.Exec("DELETE FROM classification_work_items WHERE user_id = ?", uid)
		g.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", uid)
	})
	f := &fakeCategorizer{respond: groceryAnswer}
	svc, settings := patternsForTest(t, g, uid, f)
	mkTxn(t, g, uid, acct, merchant("Cafe"))
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1", func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), uid))
		c.Next()
	})
	handler.NewCategorizationRuleHandler(svc).Register(api)
	post := func(body string, want int) service.ApplyResult {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/apply", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("status=%d want=%d body=%s", w.Code, want, w.Body)
		}
		var reply struct {
			Data service.ApplyResult `json:"data"`
			Code string              `json:"code"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Data
	}
	getStatus := func() *service.AnalysisJobView {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/categorization-rules/analysis", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body)
		}
		var reply struct {
			Data *service.AnalysisJobView `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Data
	}
	start := post(`{"scope":"organize","dry_run":true,"reanalyze":true}`, http.StatusOK)
	if start.ReanalyzeSince == nil || start.ReanalyzeSince.Nanosecond()%1000 != 0 || start.PendingPatterns != 1 || start.Estimate == nil || start.AnalysisKey == "" {
		t.Fatalf("start %+v", start)
	}
	since := start.ReanalyzeSince.UTC().Format(time.RFC3339Nano)
	// The old synchronous route now persists a job and returns immediately.
	analyzed := post(fmt.Sprintf(`{"scope":"organize","dry_run":true,"reanalyze":true,"since":%q,"analyze":true,"analysis_key":%q}`, since, start.AnalysisKey), http.StatusOK)
	if analyzed.AnalysisJob == nil || analyzed.AnalysisJob.State != "running" || !analyzed.AnalysisJob.Reanalyze ||
		analyzed.AnalysisJob.Since == nil || !analyzed.AnalysisJob.Since.Equal(*start.ReanalyzeSince) ||
		analyzed.AnalysisJob.TotalGroups != 1 || analyzed.AnalysisJob.RemainingGroups != 1 || f.calls != 0 {
		t.Fatalf("started job=%+v calls=%d", analyzed.AnalysisJob, f.calls)
	}
	status := getStatus()
	if status == nil || status.ID != analyzed.AnalysisJob.ID || status.State != "running" || status.TotalGroups != 1 {
		t.Fatalf("status=%+v", status)
	}
	worker := manualWorkerFor(g, f, settings, svc, 10)
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	status = getStatus()
	if status == nil || status.State != "completed" || status.CompletedGroups != 1 || status.RemainingGroups != 0 || status.FailedGroups != 0 || f.calls != 1 {
		t.Fatalf("completed status=%+v calls=%d", status, f.calls)
	}
	post(fmt.Sprintf(`{"scope":"organize","reanalyze":true,"since":%q}`, since), http.StatusOK)
	post(fmt.Sprintf(`{"scope":"organize","dry_run":true,"reanalyze":true,"since":%q,"analyze":true,"analysis_key":%q}`, since, start.AnalysisKey), http.StatusConflict)
}

func TestManualAnalysisHandlerActions(t *testing.T) {
	g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
	mkTxn(t, g, uid, acct, merchant("Handler Market"))
	mkTxn(t, g, uid, acct, merchant("Handler Cafe"))
	preview, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1", func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), uid))
		c.Next()
	})
	handler.NewCategorizationRuleHandler(svc).Register(api)
	postJob := func(body string, want int) *service.AnalysisJobView {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/analysis", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("status=%d want=%d body=%s", w.Code, want, w.Body)
		}
		var reply struct {
			Data *service.AnalysisJobView `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Data
	}
	started := postJob(fmt.Sprintf(`{"action":"start","analysis_key":%q}`, preview.AnalysisKey), http.StatusOK)
	if started == nil || started.State != "running" || started.Reanalyze || started.TotalGroups != 2 || fake.calls != 0 {
		t.Fatalf("started=%+v calls=%d", started, fake.calls)
	}
	dup := postJob(fmt.Sprintf(`{"action":"start","analysis_key":%q}`, preview.AnalysisKey), http.StatusOK)
	if dup == nil || dup.ID != started.ID || fake.calls != 0 {
		t.Fatalf("duplicate=%+v", dup)
	}
	paused := postJob(`{"action":"pause"}`, http.StatusOK)
	if paused == nil || paused.ID != started.ID || paused.State != "paused" {
		t.Fatalf("paused=%+v", paused)
	}
	// A paused job is not claimed until Continue.
	worker := manualWorkerFor(g, fake, settings, svc, 10)
	if _, err := worker.RunOnce(t.Context()); err != nil || fake.calls != 0 {
		t.Fatalf("paused worker err=%v calls=%d", err, fake.calls)
	}
	resumed := postJob(`{"action":"resume"}`, http.StatusOK)
	if resumed == nil || resumed.ID != started.ID || resumed.State != "running" {
		t.Fatalf("resumed=%+v", resumed)
	}
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/categorization-rules/analysis", nil))
	var reply struct {
		Data *service.AnalysisJobView `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != http.StatusOK || reply.Data == nil || reply.Data.State != "completed" || reply.Data.CompletedGroups != 2 || fake.calls != 2 {
		t.Fatalf("status=%d data=%+v err=%v calls=%d", w.Code, reply.Data, err, fake.calls)
	}
	postJob(`{"action":"unknown"}`, http.StatusBadRequest)
}
