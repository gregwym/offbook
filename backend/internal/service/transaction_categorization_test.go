package service_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// fakeCategorizer is an in-process categorization.Categorizer double. It
// returns a fixed verdict per candidate ref (by index into the batch it was
// called with), and counts how many times Categorize was invoked so tests
// can assert the AI call count / budget accounting.
type fakeCategorizer struct {
	calls   int
	options []categorization.CategoryOption
	// candidates records each call's exact input slice for request-content
	// assertions without touching production code.
	candidates [][]categorization.Candidate
	// err, when set, is returned alongside respond's verdicts.
	err error
	// verdicts, if set, is returned verbatim for every call (ignoring the
	// candidates); callers can index by Ref.
	respond func(candidates []categorization.Candidate) []categorization.Verdict
	// Optional global category summary double. It uses its own counter so
	// existing candidate-call assertions stay focused on Categorize.
	reviewCalls int
	review      func(categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error)
	reviewErr   error
}

func (f *fakeCategorizer) Categorize(_ context.Context, candidates []categorization.Candidate, options []categorization.CategoryOption) ([]categorization.Verdict, error) {
	f.calls++
	f.options = options
	f.candidates = append(f.candidates, append([]categorization.Candidate(nil), candidates...))
	if f.respond == nil {
		return nil, f.err
	}
	return f.respond(candidates), f.err
}

func (f *fakeCategorizer) Name() string { return "fake" }

func (f *fakeCategorizer) ReviewCategories(_ context.Context, input categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error) {
	f.reviewCalls++
	if f.review != nil {
		return f.review(input)
	}
	return nil, f.reviewErr
}

func categorySlugID(t testing.TB, g *gorm.DB, slug string) int64 {
	t.Helper()
	var c model.Category
	if err := g.Where("slug = ?", slug).First(&c).Error; err != nil {
		t.Fatalf("load category %q: %v", slug, err)
	}
	return c.ID
}

func patternsForTest(t testing.TB, g *gorm.DB, uid int64, fake *fakeCategorizer) (*service.CategorizationRuleService, *service.UserSettingsService) {
	t.Helper()
	box, err := crypto.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	settings := service.NewUserSettingsService(repository.NewUserSettingsRepository(g), box)
	_, err = settings.Update(t.Context(), uid, service.UpdateUserSettingsInput{PreferredProvider: new("openai"), APIToken: new("fixture"), PreferredModel: new("fixture-model"), AutoCategorize: new(true), ConfirmCategorization: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Where("user_id=?", uid).Delete(&model.AICategorizationVerdict{})
		g.Where("user_id=?", uid).Delete(&model.UserSettings{})
	})
	svc := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(g), repository.NewCategoryRepository(g)).WithBulkApply(repository.NewTransactionRepository(g), g).WithVerdictThreshold(.6).WithPatterns(settings, func(*service.ResolvedProvider) (categorization.Categorizer, error) { return fake, nil }, 20)
	return svc, settings
}
func merchant(name string) func(*model.Transaction) {
	return func(t *model.Transaction) { t.MerchantName = &name; t.TransactionDate = time.Now().UTC() }
}
func sourceFor(t *testing.T, g *gorm.DB, row *model.Transaction, product, raw string) {
	t.Helper()
	id := fmt.Sprintf("item-pattern-%d", row.ID)
	item := model.PlaidItem{UserID: row.UserID, PlaidItemID: id, AccessTokenEnc: []byte("fake"), Status: "active"}
	if err := g.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	s := plaidsource.Row{UserID: row.UserID, PlaidItemID: item.ID, TransactionID: &row.ID, Product: product, Event: "added", ProviderID: id, Outcome: "booked", FirstSeenAt: time.Now(), LastSeenAt: time.Now(), AccountID: &row.AccountID}
	if product == "investment" {
		s.Event = "investment"
	}
	if err := plaidsource.New(g).Save(t.Context(), s, raw, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.Model(row).Update("source", "plaid").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = repository.NewPIIRepository(g).DeleteAll(context.Background(), "plaid_source_row", s.ID)
		g.Unscoped().Delete(&item)
	})
}

const mediumBank = `{"personal_finance_category":{"primary":"FOOD_AND_DRINK","detailed":"FOOD_AND_DRINK_GROCERIES","confidence_level":"MEDIUM"}}`
const weakBank = `{"personal_finance_category":{"primary":"FOOD_AND_DRINK","detailed":"FOOD_AND_DRINK_GROCERIES","confidence_level":"LOW"}}`

func groceryAnswer(in []categorization.Candidate) []categorization.Verdict {
	var vs []categorization.Verdict
	for _, p := range in {
		vs = append(vs, categorization.Verdict{Ref: p.Ref, Confidence: .91, CategorySlug: "groceries"})
	}
	return vs
}
func TestRunCategorizationPass_CacheHit_NoAICall(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	f := &fakeCategorizer{respond: groceryAnswer}
	svc, _ := patternsForTest(t, g, uid, f)
	budget := 10
	for i := range 2 {
		tx := mkTxn(t, g, uid, acct, merchant("Store"))
		sourceFor(t, g, tx, "bank", mediumBank)
		res, err := svc.Daily(t.Context(), uid, &budget)
		if err != nil || res.Updated != 1 || res.Calls != 1-i || budget != 9 || f.calls != 1 {
			t.Fatalf("pass %d: %+v %v", i, res, err)
		}
		got, err := repository.NewTransactionRepository(g).GetByID(t.Context(), uid, tx.ID)
		if err != nil || got.CategoryID == nil || *got.CategoryID != categorySlugID(t, g, "groceries") || got.ReviewedAt == nil || *got.CategorizationMethod != "ai" {
			t.Fatalf("decision %+v %v", got, err)
		}
	}
}
func TestRunCategorizationPass_CacheMiss_CallsAIAndPopulatesCache(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	f := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		if len(in) != 2 || in[0].Count != 24 || in[1].Count != 1 || in[0].AmountSign == in[1].AmountSign {
			t.Fatalf("patterns %+v", in)
		}
		return groceryAnswer(in)
	}}
	svc, _ := patternsForTest(t, g, uid, f)
	for range 24 {
		mkTxn(t, g, uid, acct, merchant("Market"))
	}
	mkTxn(t, g, uid, acct, merchant("Market"), func(r *model.Transaction) { r.Amount = r.Amount.Abs() })
	budget := 5
	for range 2 {
		res, err := svc.Daily(t.Context(), uid, &budget)
		if err != nil || res.Updated != 0 || f.calls != 1 || budget != 4 {
			t.Fatalf("model alone cannot commit %+v %v", res, err)
		}
	}
	for _, o := range f.options {
		if o.Slug == "transfer" || o.Slug == model.ReconciliationCategorySlug {
			t.Fatal(o)
		}
	}
	cache, err := repository.PatternVerdicts(t.Context(), g, uid)
	if err != nil || len(cache) != 2 {
		t.Fatal(cache, err)
	}
}
func TestRunCategorizationPass_LowConfidence_NotCommitted(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	f := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		vs := groceryAnswer(in)
		vs[0].Confidence = .1
		return vs[:1]
	}}
	svc, _ := patternsForTest(t, g, uid, f)
	for _, name := range []string{"low", "abstain"} {
		sourceFor(t, g, mkTxn(t, g, uid, acct, merchant(name)), "bank", weakBank)
	}
	budget := 3
	for range 2 {
		res, err := svc.Daily(t.Context(), uid, &budget)
		if err != nil || res.Updated != 0 || f.calls != 1 {
			t.Fatal(res, err)
		}
	}
}
func TestRunCategorizationPass_BudgetExhausted(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	f := &fakeCategorizer{}
	svc, _ := patternsForTest(t, g, uid, f)
	mkTxn(t, g, uid, acct, merchant("Store"))
	res, err := svc.Daily(t.Context(), uid, new(0))
	if err != nil || res.PendingPatterns != 1 || f.calls != 0 || res.Updated != 0 {
		t.Fatal(res, err)
	}
}
func TestRunCategorizationPass_SkipsManualAndRuleRows(t *testing.T) {
	_, uid, acct, c, g := newRuleApplySvc(t)
	mkTxn(t, g, uid, acct, merchant("Before"))
	f := &fakeCategorizer{}
	svc, _ := patternsForTest(t, g, uid, f)
	mkTxn(t, g, uid, acct, merchant("Backfill"), func(r *model.Transaction) { r.TransactionDate = time.Now().AddDate(0, 0, -3) })
	mkTxn(t, g, uid, acct, merchant("Manual"), withManualCategory(c))
	mkTxn(t, g, uid, acct, merchant("Rule"), func(r *model.Transaction) { r.CategorizationMethod = new("rule"); r.CategoryID = &c })
	mkTxn(t, g, uid, acct, withDescription("RAW TEXT"))
	mkTxn(t, g, uid, acct, merchant("Transfer"), withManualCategory(categorySlugID(t, g, "transfer")))
	mkTxn(t, g, uid, acct, merchant("Card"), withPlaidDefaultCategory(categorySlugID(t, g, "transfer")))
	sourceFor(t, g, mkTxn(t, g, uid, acct, merchant("Invest")), "investment", `{"type":"transfer"}`)
	sourceFor(t, g, mkTxn(t, g, uid, acct, merchant("Bank")), "bank", `{"personal_finance_category":{"primary":"TRANSFER_OUT"}}`)
	res, err := svc.Daily(t.Context(), uid, new(3))
	if err != nil || res.Updated != 0 || f.calls != 0 {
		t.Fatal(res, err)
	}
}
func TestPatternHistory_KeepReviewedCategory(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	shopping := categorySlugID(t, db, "shopping")
	row := mkTxn(t, db, uid, acct, merchant("Market"), withPlaidDefaultCategory(shopping), func(tx *model.Transaction) {
		tx.ReviewedAt = new(time.Now().UTC().Truncate(time.Second))
		tx.Tags = model.Tags{"personal"}
	})
	sourceFor(t, db, row, "bank", weakBank)
	fake := &fakeCategorizer{respond: groceryAnswer}
	svc, _ := patternsForTest(t, db, uid, fake)
	preview, err := svc.Preview(ctx, uid, "organize")
	if err != nil || preview.PendingPatterns != 1 || len(preview.Groups) != 0 {
		t.Fatal(preview, err)
	}
	analyze := service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey}
	proposal, err := svc.Organize(ctx, uid, true, analyze)
	if err != nil || len(proposal.Groups) != 1 || !proposal.Groups[0].Review || proposal.Groups[0].To != "Groceries" {
		t.Fatal(proposal, err)
	}
	key := proposal.Groups[0].Key
	result, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}, Choices: map[string]int64{key: shopping}})
	if err != nil || result.Updated != 1 || result.Recategorized != 0 || result.MarkedReviewed != 0 || result.RunID == nil {
		t.Fatalf("keep current category: %+v %v", result, err)
	}
	check := func(method string, want int) {
		t.Helper()
		got, err := repository.NewTransactionRepository(db).GetByID(ctx, uid, row.ID)
		if err != nil || got.CategoryID == nil || *got.CategoryID != shopping || got.CategorizationMethod == nil || *got.CategorizationMethod != method ||
			got.ReviewedAt == nil || !got.ReviewedAt.Equal(*row.ReviewedAt) || len(got.Tags) != 1 || got.Tags[0] != "personal" {
			t.Fatalf("want %s with original review and tags: %+v %v", method, got, err)
		}
		current, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		analyze.AnalysisKey = current.AnalysisKey
		again, err := svc.Organize(ctx, uid, true, analyze)
		if err != nil || len(again.Groups) != want || fake.calls != 1 {
			t.Fatalf("after %s: %+v calls=%d %v", method, again, fake.calls, err)
		}
	}
	check("manual", 0)
	undo, err := svc.UndoApply(ctx, uid, *result.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatal(undo, err)
	}
	check("plaid_default", 1)
}

func TestPatternHistory_PreviewApplyUndo(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	ctx := t.Context()
	food := categorySlugID(t, g, "food-and-dining")
	budget := model.Budget{UserID: &uid, CategoryID: food, Period: "monthly", Amount: decimal.NewFromInt(200), IsActive: true}
	if err := g.Create(&budget).Error; err != nil {
		t.Fatal(err)
	}
	for range 3 {
		mkTxn(t, g, uid, acct, merchant("Cafe"), withPlaidDefaultCategory(food), func(r *model.Transaction) {
			r.ReviewedAt = new(time.Now())
			r.Tags = model.Tags{"work"}
			r.Amount = decimal.NewFromInt(-36)
		})
	}
	mkTxn(t, g, uid, acct, merchant("Skip"))
	f := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		if len(in) != 2 || in[0].Count != 3 || in[0].Current != "food-and-dining" {
			t.Fatalf("%+v", in)
		}
		return []categorization.Verdict{{Ref: 0, CategorySlug: "food-and-dining", NewName: "Coffee", Parent: "food-and-dining", Confidence: .99, Reason: "Repeated cafe"}}
	}}
	svc, _ := patternsForTest(t, g, uid, f)
	preview, err := svc.Preview(ctx, uid, "organize")
	if err != nil || f.calls != 0 || preview.PendingPatterns != 2 {
		t.Fatal(preview, err)
	}
	analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
	if err != nil || len(analyzed.Groups) != 2 || analyzed.RunID != nil || f.calls != 1 {
		t.Fatal(analyzed, err)
	}
	p := analyzed.Groups[0]
	if !p.Create || !p.Review || p.To != "Coffee" || p.BudgetFrom != "Food & Dining" || p.BudgetTo != p.BudgetFrom || p.Count != 3 || p.Amount.String() != "-108" {
		t.Fatalf("%+v", p)
	}
	check := func(want int64) {
		var n int64
		if err := g.Model(&model.Category{}).Where("user_id=? AND name='Coffee' AND parent_id=?", uid, food).Count(&n).Error; err != nil || n != want {
			t.Fatal("coffee", n, err)
		}
		var rows []model.Transaction
		if err := g.Where("user_id=? AND merchant_name='Cafe'", uid).Find(&rows).Error; err != nil || len(rows) != 3 {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.CategoryID == nil || (*r.CategoryID == food) != (want == 0) || r.Amount.String() != "-36" || len(r.Tags) != 1 || r.Tags[0] != "work" {
				t.Fatal(r)
			}
		}
	}
	check(0)
	res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{p.Key}})
	if err != nil || res.RunID == nil || res.Updated != 3 {
		t.Fatal(res, err)
	}
	check(1)
	current, err := svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatal(err)
	}
	// The unselected group stays in the organizer until the owner decides it (#939).
	again, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: current.AnalysisKey})
	if err != nil || len(again.Groups) != 1 || again.Groups[0].Merchant != "SKIP" || !again.Groups[0].Review || f.calls != 1 {
		t.Fatal(again, err)
	}
	undo, err := svc.UndoApply(ctx, uid, *res.RunID)
	if err != nil || *undo.RowsRestored != 3 {
		t.Fatal(undo, err)
	}
	check(0)
}
func TestPatternConsentAndModelSwitch(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	ctx := t.Context()
	f := &fakeCategorizer{respond: groceryAnswer}
	svc, settings := patternsForTest(t, g, uid, f)
	mkTxn(t, g, uid, acct, merchant("Store"))
	if err := g.Model(&model.UserSettings{}).Where("user_id=?", uid).Update("categorize_since", nil).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Daily(ctx, uid, new(2)); err != nil || f.calls != 0 {
		t.Fatal(err)
	}
	if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true}); err == nil || f.calls != 0 {
		t.Fatal("legacy consent")
	}
	if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{AutoCategorize: new(true)}); err == nil {
		t.Fatal("legacy patch")
	}
	var lastKey string
	for _, modelID := range []string{"a", "b"} {
		if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{AutoCategorize: new(true), PreferredModel: &modelID, ConfirmCategorization: true}); err != nil {
			t.Fatal(err)
		}
		preview, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		if lastKey != "" {
			if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: lastKey}); err != service.ErrPatternChanged {
				t.Fatal("stale consent", err)
			}
		}
		lastKey = preview.AnalysisKey
		for i := range 2 {
			r, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: lastKey})
			lastKey = r.AnalysisKey
			if err != nil || r.Calls != 1-i {
				t.Fatal(r, err)
			}
		}
	}
	if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{PreferredProvider: new("claude")}); err != nil {
		t.Fatal(err)
	}
	p, err := settings.Resolve(ctx, uid)
	if err != nil || p.Token != "" || p.Endpoint != "" || p.Model != "" || p.Since != nil {
		t.Fatal("provider settings leaked")
	}
}
func TestPatternPlaid_HistoryConfidenceAndConflict(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	ctx := t.Context()
	f := &fakeCategorizer{respond: groceryAnswer}
	svc, _ := patternsForTest(t, g, uid, f)
	for _, v := range []struct{ merchant, primary, detailed, level string }{
		{"Salary", "INCOME", "INCOME_SALARY", "VERY_HIGH"},
		{"Missing", "FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", ""},
		{"Mixed", "FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "LOW"},
		{"Mixed", "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_ELECTRONICS", "LOW"},
		{"Conflict", "GENERAL_SERVICES", "GENERAL_SERVICES_AUTOMOTIVE", "LOW"},
	} {
		r := mkTxn(t, g, uid, acct, merchant(v.merchant), func(r *model.Transaction) {
			if v.merchant == "Salary" {
				r.Amount = r.Amount.Abs()
			}
		})
		sourceFor(t, g, r, "bank", fmt.Sprintf(`{"personal_finance_category":{"primary":%q,"detailed":%q,"confidence_level":%q}}`, v.primary, v.detailed, v.level))
	}
	sourceFor(t, g, mkTxn(t, g, uid, acct, merchant("Cash")), "investment", `{"type":"transfer"}`)
	preview, err := svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
	if err != nil || len(res.Groups) != 6 || res.Updated != 4 || res.Groups[0].To != "Income" || res.Groups[5].To != "Transfer" {
		t.Fatalf("%+v %v", res, err)
	}
	// #932: a confident verdict that agrees with a weak or missing bank level
	// starts selected for an uncategorized flow. A competing bank category does not.
	for i, p := range res.Groups[1:5] {
		if p.Review != (i >= 2) {
			t.Fatal(p)
		}
	}
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{"stale"}}); err != service.ErrPatternChanged {
		t.Fatal(err)
	}
}

func TestPatternHistory_SecurityMovementKeepsValuation(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	asset, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "UNITPATTERN", model.AssetKindCrypto, "Synthetic unit")
	if err != nil {
		t.Fatal(err)
	}
	row := mkTxn(t, db, uid, acct, merchant("Units"), func(r *model.Transaction) { r.AssetID = asset.ID })
	sourceFor(t, db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
	fake := &fakeCategorizer{respond: groceryAnswer}
	svc, _ := patternsForTest(t, db, uid, fake)
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 1 || p.PendingPatterns != 0 || p.Recategorized != 0 || p.MarkedReviewed != 1 || p.Groups[0].To != p.Groups[0].From {
		t.Fatal(p, err)
	}
	result, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{p.Groups[0].Key}})
	if err != nil || result.Updated != 1 || result.Recategorized != 0 || fake.calls != 0 {
		t.Fatal(result, err)
	}
	got, err := repository.NewTransactionRepository(db).GetByID(ctx, uid, row.ID)
	if err != nil || got.ReviewedAt == nil || got.CategoryID != nil || got.AssetID != asset.ID || !got.Amount.Equal(row.Amount) {
		t.Fatal(got, err)
	}
}

func TestPatternSeparateUses(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	f := &fakeCategorizer{respond: groceryAnswer}
	svc, _ := patternsForTest(t, db, uid, f)
	example := mkTxn(t, db, uid, acct, merchant("Mixed"), withManualCategory(categorySlugID(t, db, "groceries")))
	sourceFor(t, db, example, "bank", weakBank)
	o := service.ImportOrganizer(t.Context(), db, uid)
	row := model.Transaction{AccountID: acct, AssetID: example.AssetID, MerchantName: new("Mixed"), Amount: decimal.NewFromInt(-1), Source: "plaid", CategoryID: new(int64(7))}
	o.FinishBankImport(&row, "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_ELECTRONICS", "")
	if *row.CategoryID != 7 || row.ReviewedAt != nil {
		t.Fatal("inherited a different use")
	}
	o.FinishBankImport(&row, "FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "")
	if *row.CategoryID != *example.CategoryID || row.ReviewedAt == nil {
		t.Fatal("lost matching history")
	}
	sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Low")), "bank", weakBank)
	res, err := svc.Daily(t.Context(), uid, new(1))
	if err != nil || f.calls != 1 || res.Updated != 0 {
		t.Fatal(res, err)
	}
}

func TestPatternEarlierSkipStaysVisible(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	sent := map[string]bool{}
	f := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		for _, c := range in {
			if c.MerchantName != nil {
				sent[*c.MerchantName] = true
			}
		}
		return groceryAnswer(in)
	}}
	svc, _ := patternsForTest(t, db, uid, f)
	// A medium bank purpose leaves the group open; a trusted one settled it
	// until the owner dismissed that mapping.
	sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Store")), "bank", mediumBank)
	sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Market")), "bank", strings.Replace(mediumBank, "MEDIUM", "HIGH", 1))
	sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Corner")), "bank", strings.Replace(mediumBank, "MEDIUM", "VERY_HIGH", 1))
	if err := svc.DismissAllForTest(t.Context(), uid); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Daily(t.Context(), uid, new(2))
	if err != nil || res.PendingPatterns != 0 || f.calls != 0 || res.Updated != 0 {
		t.Fatal("daily pass touched a dismissed group", res, err)
	}
	preview, err := svc.Preview(t.Context(), uid, "organize")
	if err != nil || len(preview.Groups) != 3 {
		t.Fatal("dismissed groups hidden", preview, err)
	}
	for _, g := range preview.Groups {
		if !g.Review {
			t.Fatal("dismissed group preselected", g)
		}
	}
	if preview.PendingPatterns != 3 {
		t.Fatal("Analyze should include every dismissed group without a saved analysis", preview.PendingPatterns)
	}
	analyzed, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
	if err != nil || len(analyzed.Groups) != 3 || analyzed.PendingPatterns != 0 {
		t.Fatal(analyzed, err)
	}
	if !sent["Store"] || !sent["Market"] || !sent["Corner"] {
		t.Fatal("Analyze did not send every dismissed group", sent)
	}
	for _, g := range analyzed.Groups {
		if !g.Review || g.To != "Groceries" || !strings.HasPrefix(g.Reason, "AI ") {
			t.Fatal("analysis should suggest without preselecting", g)
		}
	}
	key := analyzed.Groups[0].Key
	applied, err := svc.Organize(t.Context(), uid, false, service.PatternRequest{Selected: []string{key}, Choices: map[string]int64{key: categorySlugID(t, db, "groceries")}})
	if err != nil || applied.MarkedReviewed != 1 {
		t.Fatal(applied, err)
	}
	res, err = svc.Daily(t.Context(), uid, new(2))
	if err != nil || res.Updated != 0 {
		t.Fatal("daily pass touched a dismissed group after analysis", res, err)
	}
}

func TestPatternConfiguredProvider(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	svc, settings := patternsForTest(t, db, uid, &fakeCategorizer{})
	svc.WithPatterns(settings, ai.NewPatternCategorizer, 20)
	for _, provider := range []string{"openai", "claude"} {
		t.Run(provider, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				body := string(raw)
				if strings.Contains(body, "Wire") || !strings.Contains(body, "Market") || !strings.Contains(body, provider+"-model") {
					t.Error("wire content")
				}
				const answer = `{"verdicts":[{"ref":0,"category_slug":"groceries","confidence":0.95}]}`
				if provider == "openai" {
					if r.Header.Get("Authorization") != "Bearer openai-fixture" || r.Header.Get("x-api-key") != "" {
						t.Error("OpenAI key routing")
					}
					fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, answer)
				} else {
					if r.Header.Get("x-api-key") != "claude-fixture" || r.Header.Get("Authorization") != "" {
						t.Error("Claude key routing")
					}
					fmt.Fprintf(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":%q}]}`, answer)
				}
			}))
			defer server.Close()
			_, err := settings.Update(t.Context(), uid, service.UpdateUserSettingsInput{PreferredProvider: &provider, APIEndpoint: &server.URL, APIToken: new(provider + "-fixture"), PreferredModel: new(provider + "-model"), AutoCategorize: new(true), ConfirmCategorization: true})
			if err != nil {
				t.Fatal(err)
			}
			sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Market"), withDescription("Private")), "bank", mediumBank)
			sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Wire")), "bank", `{"personal_finance_category":{"primary":"TRANSFER_IN"}}`)
			res, err := svc.Daily(t.Context(), uid, new(1))
			if err != nil || res.Calls != 1 || res.Updated != 1 {
				t.Fatal(res, err)
			}
		})
	}
}

func TestPatternHistory_NoSuggestionRequiresExplicitPick(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	groceries := categorySlugID(t, db, "groceries")
	// A low bank purpose does not confirm the current category (#939).
	row := mkTxn(t, db, uid, acct, merchant("Market"), withPlaidDefaultCategory(groceries))
	sourceFor(t, db, row, "bank", weakBank)
	sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Market")), "bank",
		`{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":"GENERAL_MERCHANDISE_ELECTRONICS","confidence_level":"HIGH"}}`)
	blank := mkTxn(t, db, uid, acct, merchant("Unknown"))
	sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Ready")), "bank", strings.Replace(mediumBank, "MEDIUM", "HIGH", 1))
	fake := &fakeCategorizer{}
	svc, _ := patternsForTest(t, db, uid, fake)
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 4 || p.Updated != 2 || p.PendingPatterns != 2 || fake.calls != 0 {
		t.Fatal(p, err)
	}
	// #932: the trusted bank purpose of an uncategorized flow starts selected
	// even though the merchant has another use.
	check := func(groups []service.PatternGroup) {
		t.Helper()
		keep, proposal, blank, ready := groups[0], groups[1], groups[2], groups[3]
		if !keep.Review || !keep.NoSuggestion || keep.FromID != groceries || keep.ChangesCategory ||
			!blank.Review || !blank.NoSuggestion || blank.FromID != 0 || blank.ChangesCategory ||
			proposal.Review || proposal.NoSuggestion || !proposal.ChangesCategory ||
			ready.Review || !ready.MarksReviewed || !ready.ChangesCategory || ready.ChangesTags {
			t.Fatalf("unexpected preview: %+v", groups)
		}
	}
	check(p.Groups)
	keep := p.Groups[0].Key
	var selection *service.OrganizeSelectionError
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{keep}}); !errors.As(err, &selection) {
		t.Fatalf("no manual pick supplied for unchanged mixed use: %v", err)
	}
	analysis := service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey}
	for range 2 {
		next, err := svc.Organize(ctx, uid, true, analysis)
		if err != nil || len(next.Groups) != 4 || next.Updated != 2 || next.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatal(next, err)
		}
		analysis.AnalysisKey = next.AnalysisKey
		check(next.Groups)
	}
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{})
	if err != nil || applied.Updated != 2 || applied.MarkedReviewed != 2 || applied.Recategorized != 2 {
		t.Fatal(applied, err)
	}
	for _, original := range []*model.Transaction{row, blank} {
		got, err := repository.NewTransactionRepository(db).GetByID(ctx, uid, original.ID)
		if err != nil || got.ReviewedAt != nil || !reflect.DeepEqual(got.CategoryID, original.CategoryID) || !reflect.DeepEqual(got.CategorizationMethod, original.CategorizationMethod) {
			t.Fatalf("changed deferred row: %+v %v", got, err)
		}
	}
	p, err = svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 2 || p.Updated != 0 || p.Groups[0].Key != keep {
		t.Fatal(p, err)
	}
	key := p.Groups[1].Key
	picked, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}, Choices: map[string]int64{key: groceries}})
	if err != nil || picked.Updated != 1 || picked.RunID == nil {
		t.Fatal(picked, err)
	}
	undo, err := svc.UndoApply(ctx, uid, *picked.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatal(undo, err)
	}
	got, err := repository.NewTransactionRepository(db).GetByID(ctx, uid, blank.ID)
	if err != nil || got.CategoryID != nil || got.ReviewedAt != nil || got.CategorizationMethod != nil {
		t.Fatal(got, err)
	}
}

func TestPatternHistory_ConflictingChoicesStillVisible(t *testing.T) {
	svc, uid, acct, _, db := newRuleApplySvc(t)
	for _, slug := range []string{"shopping", "groceries"} {
		mkTxn(t, db, uid, acct, merchant("Market"), withManualCategory(categorySlugID(t, db, slug)))
	}
	mkTxn(t, db, uid, acct, merchant("Market"))
	p, err := svc.Preview(t.Context(), uid, "organize")
	// The two owner choices only settle their own review.
	if err != nil || len(p.Groups) != 3 || p.Groups[0].Review || p.Groups[1].Review || !p.Groups[2].Review || p.Groups[2].NoSuggestion || p.Updated != 2 {
		t.Fatal(p, err)
	}
}

func TestPatternWizardSharedCategoryApplyUndo(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	food := categorySlugID(t, db, "food-and-dining")
	shopping := categorySlugID(t, db, "shopping")
	for _, name := range []string{"Cafe", "Bistro", "Shop", "Other"} {
		for range 2 {
			mkTxn(t, db, uid, acct, merchant(name), withPlaidDefaultCategory(food))
		}
	}
	f := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "food-and-dining", NewName: "Coffee", Parent: "food-and-dining", Confidence: .95})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, f)
	preview, err := svc.Preview(ctx, uid, "organize")
	if err != nil || preview.PendingPatterns != 4 {
		t.Fatal(preview, err)
	}
	p, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
	if err != nil || len(p.Groups) != 4 || p.RunID != nil {
		t.Fatal(p, err)
	}
	keys := map[string]string{}
	for _, g := range p.Groups {
		if !g.Create || !g.Reliable || !g.Review || g.To != "Coffee" {
			t.Fatal(g)
		}
		keys[strings.ToLower(g.Merchant)] = g.Key
	}
	check := func(applied bool) {
		t.Helper()
		var cats []model.Category
		if err := db.Where("user_id=? AND name IN ?", uid, []string{"Coffee", "Cafe visits"}).Find(&cats).Error; err != nil || len(cats) != 0 && !applied || applied && (len(cats) != 1 || cats[0].Name != "Cafe visits" || cats[0].ParentID == nil || *cats[0].ParentID != shopping) {
			t.Fatal(cats, err)
		}
		var rows []model.Transaction
		if err := db.Where("user_id=?", uid).Find(&rows).Error; err != nil || len(rows) != 8 {
			t.Fatal(rows, err)
		}
		for _, row := range rows {
			want := food
			if applied {
				switch *row.MerchantName {
				case "Cafe", "Bistro":
					want = cats[0].ID
				case "Shop":
					want = shopping
				}
			}
			if row.CategoryID == nil || *row.CategoryID != want {
				t.Fatal(row)
			}
		}
	}
	check(false)
	draft := service.PatternCategory{Name: "Cafe  visits", ParentID: &shopping}
	req := service.PatternRequest{
		Selected: []string{keys["cafe"], keys["bistro"], keys["shop"]},
		Creates:  map[string]service.PatternCategory{keys["cafe"]: draft, keys["bistro"]: {Name: "Coffee", ParentID: new(int64(-1))}},
		Choices:  map[string]int64{keys["shop"]: shopping},
	}
	// The invalid parent refuses one group; the other two save together.
	partial, err := svc.Organize(ctx, uid, false, req)
	if err != nil || partial.Updated != 4 || partial.RunID == nil || len(partial.Refused) != 1 || partial.Refused[0].Key != keys["bistro"] {
		t.Fatal(partial, err)
	}
	if _, err := svc.UndoApply(ctx, uid, *partial.RunID); err != nil {
		t.Fatal(err)
	}
	check(false)
	p, err = svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range p.Groups {
		keys[strings.ToLower(g.Merchant)] = g.Key
	}
	req = service.PatternRequest{
		Selected: []string{keys["cafe"], keys["bistro"], keys["shop"]},
		Creates:  map[string]service.PatternCategory{keys["cafe"]: draft, keys["bistro"]: draft},
		Choices:  map[string]int64{keys["shop"]: shopping},
	}
	res, err := svc.Organize(ctx, uid, false, req)
	if err != nil || res.Updated != 6 || res.RunID == nil || f.calls != 1 {
		t.Fatal(res, err)
	}
	check(true)
	undo, err := svc.UndoApply(ctx, uid, *res.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 6 {
		t.Fatal(undo, err)
	}
	check(false)
}

// A confident bank purpose that no category maps to is not a bank mapping.
// The group still needs a choice, before and after Skip or an abstention,
// so every row counted in Needs review has a place in the organizer.
func TestOrganizeUnmappedBankPurposeNeedsChoice(t *testing.T) {
	const unmapped = `{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":"GENERAL_MERCHANDISE_CONVENIENCE_STORES","confidence_level":"HIGH"}}`
	_, uid, acct, _, db := newRuleApplySvc(t)
	f := &fakeCategorizer{}
	svc, _ := patternsForTest(t, db, uid, f)
	for range 2 {
		sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Corner Shop")), "bank", unmapped)
	}
	check := func(stage string) service.ApplyResult {
		t.Helper()
		p, err := svc.Preview(t.Context(), uid, "organize")
		if err != nil || len(p.Groups) != 1 || p.Inbox == nil || p.Inbox.Total != 2 || p.Groups[0].Unreviewed != p.Inbox.Total {
			t.Fatalf("%s: every unreviewed row needs a place in the organizer: %+v %v", stage, p, err)
		}
		if g := p.Groups[0]; !g.Review || g.ChangesCategory || !g.NoSuggestion {
			t.Fatalf("%s: an unmapped bank purpose is no suggestion: %+v", stage, g)
		}
		return p
	}
	p := check("new")
	if p.PendingPatterns != 1 {
		t.Fatal("the group should be analyzed", p.PendingPatterns)
	}
	// The model abstains; the saved analysis leaves the choice open.
	if _, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey}); err != nil || f.calls != 1 {
		t.Fatal(err, f.calls)
	}
	check("abstained")
	if err := svc.DismissAllForTest(t.Context(), uid); err != nil {
		t.Fatal(err)
	}
	check("skipped before #939")
}
