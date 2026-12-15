package service_test

import (
	"fmt"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// #932: only an override of an existing category or competing evidence needs
// the owner. A confident verdict for an uncategorized flow starts selected,
// and a weak one is no suggestion.
func TestPatternConfidentSuggestions(t *testing.T) {
	_, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	food := categorySlugID(t, db, "food-and-dining")
	shopping := categorySlugID(t, db, "shopping")
	answers := map[string]categorization.Verdict{
		"Cloud":    {CategorySlug: "shopping", Confidence: .9},
		"Kiosk":    {CategorySlug: "shopping", Confidence: .55},
		"Bistro":   {CategorySlug: "shopping", Confidence: .95},
		"Contest":  {CategorySlug: "shopping", Confidence: .9},
		"Manual":   {CategorySlug: "shopping", Confidence: .95},
		"Transfer": {CategorySlug: "shopping", Confidence: .95},
		"Weak":     {CategorySlug: "groceries", Confidence: .55},
	}
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			v := answers[*c.MerchantName]
			v.Ref = c.Ref
			out = append(out, v)
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	cloud := []*model.Transaction{mkTxn(t, db, uid, account, merchant("Cloud")), mkTxn(t, db, uid, account, merchant("Cloud"))}
	kiosk := mkTxn(t, db, uid, account, merchant("Kiosk"))
	bistro := mkTxn(t, db, uid, account, merchant("Bistro"), withPlaidDefaultCategory(food))
	contest := mkTxn(t, db, uid, account, merchant("Contest"))
	sourceFor(t, db, contest, "bank", weakBank)
	manual := mkTxn(t, db, uid, account, merchant("Manual"), withManualCategory(food))
	transfer := mkTxn(t, db, uid, account, merchant("Transfer"), withManualCategory(categorySlugID(t, db, "transfer")))
	// Kuroko's sample: a weak bank mapping and a weak verdict agree.
	weak := mkTxn(t, db, uid, account, merchant("Weak"))
	sourceFor(t, db, weak, "bank", weakBank)
	// Trusted bank purposes in a mixed merchant need no analysis.
	var depot []*model.Transaction
	for _, pfc := range [][2]string{{"FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES"}, {"GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_ELECTRONICS"}} {
		r := mkTxn(t, db, uid, account, merchant("Depot"))
		sourceFor(t, db, r, "bank", fmt.Sprintf(`{"personal_finance_category":{"primary":%q,"detailed":%q,"confidence_level":"HIGH"}}`, pfc[0], pfc[1]))
		depot = append(depot, r)
	}

	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || p.PendingPatterns != 5 {
		t.Fatal(p, err)
	}
	if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey}); err != nil {
		t.Fatal(err)
	}
	preview := func() map[string]service.PatternGroup {
		t.Helper()
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatal(p, err)
		}
		groups := map[string]service.PatternGroup{}
		for _, g := range p.Groups {
			if g.Merchant == "DEPOT" {
				g.Merchant += " " + g.To
			}
			groups[g.Merchant] = g
		}
		return groups
	}
	groups := preview()
	if len(groups) != 9 {
		t.Fatalf("every row awaiting review needs a group: %+v", groups)
	}
	// The owner's own category and a Transfer row only need the review
	// settled, so they start selected without a model call (#939).
	for _, name := range []string{"MANUAL", "TRANSFER"} {
		if g := groups[name]; g.Review || g.ChangesCategory || !g.MarksReviewed || g.Count != 1 {
			t.Fatalf("%s should keep its category and start selected: %+v", name, g)
		}
	}
	if g := groups["WEAK"]; !g.Review || !g.NoSuggestion || g.ChangesCategory {
		t.Fatalf("weak bank and weak verdict should be no suggestion: %+v", g)
	}
	for _, name := range []string{"DEPOT Groceries", "DEPOT Shopping"} {
		if g := groups[name]; g.Review || !g.ChangesCategory || g.Count != 1 {
			t.Fatalf("a trusted bank purpose should start selected: %s %+v", name, groups)
		}
	}
	if g := groups["CLOUD"]; g.Review || !g.ChangesCategory || g.To != "Shopping" || g.Count != 2 {
		t.Fatalf("confident suggestion for an uncategorized flow should start selected: %+v", g)
	}
	if g := groups["KIOSK"]; !g.Review || !g.NoSuggestion || g.ChangesCategory {
		t.Fatalf("weak verdict should be no suggestion: %+v", g)
	}
	if g := groups["BISTRO"]; !g.Review || g.NoSuggestion || !g.ChangesCategory || !g.CanKeep || g.FromID != food {
		t.Fatalf("an override needs a decision: %+v", g)
	}
	if g := groups["CONTEST"]; !g.Review || g.NoSuggestion || !g.ChangesCategory {
		t.Fatalf("bank and model disagree, keep the decision: %+v", g)
	}

	// Apply part of the default selection.
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{groups["CLOUD"].Key, groups["DEPOT Groceries"].Key}})
	if err != nil || applied.Updated != 3 || applied.Recategorized != 3 || applied.RunID == nil {
		t.Fatal(applied, err)
	}
	txs := repository.NewTransactionRepository(db)
	id := func(p *int64) string {
		if p == nil {
			return "none"
		}
		return fmt.Sprint(*p)
	}
	for _, r := range cloud {
		got, err := txs.GetByID(ctx, uid, r.ID)
		if err != nil || got.CategoryID == nil || *got.CategoryID != shopping || got.ReviewedAt == nil || *got.CategorizationMethod != "ai" {
			t.Fatal(got, err)
		}
	}
	if got, err := txs.GetByID(ctx, uid, depot[0].ID); err != nil || id(got.CategoryID) != fmt.Sprint(categorySlugID(t, db, "groceries")) || got.ReviewedAt == nil || *got.CategorizationMethod != "plaid_default" {
		t.Fatal("bank purpose not applied as a bank mapping", got, err)
	}
	for _, r := range []*model.Transaction{kiosk, bistro, contest, manual, transfer, weak, depot[1]} {
		got, err := txs.GetByID(ctx, uid, r.ID)
		if err != nil || got.ReviewedAt != nil || id(got.CategoryID) != id(r.CategoryID) {
			t.Fatal("unselected row changed", got, err)
		}
	}
	// Reopening neither asks again nor offers the applied rows for a new analysis.
	groups = preview()
	if _, ok := groups["CLOUD"]; ok || len(groups) != 7 {
		t.Fatalf("applied suggestion reopened: %+v", groups)
	}
	// A new purchase from the same merchant reuses the saved verdict. The
	// daily job still does not apply a verdict without bank agreement.
	fresh := mkTxn(t, db, uid, account, merchant("Cloud"))
	if daily, err := svc.Daily(ctx, uid, new(1)); err != nil || daily.Updated != 0 {
		t.Fatal(daily, err)
	}
	groups = preview()
	if g := groups["CLOUD"]; g.Review || g.Count != 1 {
		t.Fatalf("new sync should reuse the saved verdict: %+v", g)
	}
	undo, err := svc.UndoApply(ctx, uid, *applied.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 3 {
		t.Fatal(undo, err)
	}
	for _, r := range append(cloud, fresh) {
		got, err := txs.GetByID(ctx, uid, r.ID)
		if err != nil || got.CategoryID != nil || got.ReviewedAt != nil || got.CategorizationMethod != nil {
			t.Fatal(got, err)
		}
	}
	if g := preview()["CLOUD"]; g.Review || g.Count != 3 {
		t.Fatalf("undo should restore one ready group: %+v", g)
	}
}
