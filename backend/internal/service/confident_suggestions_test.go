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

	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || p.PendingPatterns != 4 {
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
			groups[g.Merchant] = g
		}
		return groups
	}
	groups := preview()
	if len(groups) != 4 {
		t.Fatalf("manual and transfer rows must stay out: %+v", groups)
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

	// The wizard sends the ready group selected by default.
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{groups["CLOUD"].Key}})
	if err != nil || applied.Updated != 2 || applied.Recategorized != 2 || applied.RunID == nil {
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
	for _, r := range []*model.Transaction{kiosk, bistro, contest, manual, transfer} {
		got, err := txs.GetByID(ctx, uid, r.ID)
		if err != nil || got.ReviewedAt != nil || id(got.CategoryID) != id(r.CategoryID) {
			t.Fatal("unselected row changed", got, err)
		}
	}
	// Reopening neither asks again nor offers the applied rows for a new analysis.
	groups = preview()
	if _, ok := groups["CLOUD"]; ok || len(groups) != 3 {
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
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 2 {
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
