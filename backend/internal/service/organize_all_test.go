package service_test

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// #939: investment cash rows follow the institution's own cash type.
func TestOrganizeInvestmentCash(t *testing.T) {
	svc, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	add := func(name, subtype string, amount int64) {
		r := mkTxn(t, db, uid, acct, withDescription(name), func(r *model.Transaction) { r.Amount = decimal.NewFromInt(amount) })
		sourceFor(t, db, r, "investment", `{"type":"cash","subtype":"`+subtype+`"}`)
	}
	add("Deposit", "deposit", 500)
	add("Payout", "dividend", 12)
	add("Clawback", "dividend", -12)
	add("Fee", "account fee", -3)
	add("Odd", "", -7)
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 5 {
		t.Fatal(p, err)
	}
	want := []struct {
		to     string
		review bool
	}{{"Transfer", false}, {"Income", false}, {"Uncategorized", true}, {"Fees & Charges", false}, {"Uncategorized", true}}
	for i, g := range p.Groups {
		if g.To != want[i].to || g.Review != want[i].review {
			t.Fatalf("group %d: %+v", i, g)
		}
	}
	res, err := svc.Organize(ctx, uid, false, service.PatternRequest{})
	if err != nil || res.MarkedReviewed != 3 || res.Recategorized != 3 {
		t.Fatal(res, err)
	}
}

// #939: support for the current category settles the review and keeps how
// the category was set. Disagreement keeps the decision with the owner.
func TestOrganizeConfirmsCurrentCategory(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	groceries := categorySlugID(t, db, "groceries")
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			slug := "groceries"
			if *c.MerchantName == "Doubt" {
				slug = "shopping"
			}
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .9})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	agree := mkTxn(t, db, uid, acct, merchant("Agree"), withPlaidDefaultCategory(groceries))
	sourceFor(t, db, agree, "bank", weakBank)
	doubt := mkTxn(t, db, uid, acct, merchant("Doubt"), withPlaidDefaultCategory(groceries))
	sourceFor(t, db, doubt, "bank", mediumBank)
	medium := mkTxn(t, db, uid, acct, merchant("Medium"), withPlaidDefaultCategory(groceries))
	sourceFor(t, db, medium, "bank", mediumBank)
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || p.PendingPatterns != 3 {
		t.Fatal(p, err)
	}
	// Before analysis a medium bank purpose already confirms the category; a
	// low one does not.
	for _, g := range p.Groups {
		if g.Review != (g.Merchant == "AGREE") {
			t.Fatalf("support before analysis: %+v", g)
		}
	}
	p, err = svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
	if err != nil || len(p.Groups) != 3 {
		t.Fatal(p, err)
	}
	byName := map[string]service.PatternGroup{}
	for _, g := range p.Groups {
		byName[g.Merchant] = g
	}
	if g := byName["AGREE"]; g.Reason != "Matches the current category" {
		t.Fatalf("%+v", g)
	}
	for _, name := range []string{"AGREE", "MEDIUM"} {
		if g := byName[name]; g.Review || g.ChangesCategory || !g.MarksReviewed {
			t.Fatalf("%s: %+v", name, g)
		}
	}
	if g := byName["DOUBT"]; !g.Review || !g.ChangesCategory || !g.CanKeep {
		t.Fatalf("disagreement must stay a decision: %+v", g)
	}
	res, err := svc.Organize(ctx, uid, false, service.PatternRequest{})
	if err != nil || res.MarkedReviewed != 2 || res.Recategorized != 0 {
		t.Fatal(res, err)
	}
	txs := repository.NewTransactionRepository(db)
	for _, r := range []*model.Transaction{agree, medium} {
		got, err := txs.GetByID(ctx, uid, r.ID)
		if err != nil || got.ReviewedAt == nil || *got.CategoryID != groceries {
			t.Fatal(got, err)
		}
	}
	if got, _ := txs.GetByID(ctx, uid, agree.ID); *got.CategorizationMethod != "plaid_default" {
		t.Fatal("confirming changed how the category was set", got)
	}
	if got, err := txs.GetByID(ctx, uid, doubt.ID); err != nil || got.ReviewedAt != nil {
		t.Fatal("unselected decision applied", got, err)
	}
}

// #939: the owner may file any decision under Transfer. The model never can.
func TestOrganizeOwnerPicksTransfer(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	transfer := categorySlugID(t, db, "transfer")
	svc, _ := patternsForTest(t, db, uid, &fakeCategorizer{})
	row := mkTxn(t, db, uid, acct, merchant("Zelle Friend"))
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 1 || !p.Groups[0].Review {
		t.Fatal(p, err)
	}
	found := false
	for _, o := range p.Options {
		found = found || o.ID == transfer
	}
	if !found {
		t.Fatal("Transfer missing from the owner's choices", p.Options)
	}
	key := p.Groups[0].Key
	res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}, Choices: map[string]int64{key: transfer}})
	if err != nil || res.MarkedReviewed != 1 {
		t.Fatal(res, err)
	}
	got, err := repository.NewTransactionRepository(db).GetByID(ctx, uid, row.ID)
	if err != nil || got.CategoryID == nil || *got.CategoryID != transfer || got.ReviewedAt == nil {
		t.Fatal(got, err)
	}
	if next, err := svc.Preview(ctx, uid, "organize"); err != nil || len(next.Groups) != 0 {
		t.Fatal("reviewed Transfer row reopened", next, err)
	}
}

// #939: an investment deposit the bank filed as Income stays the owner's
// decision. Transfer would drop it from income.
func TestOrganizeKeepsCategoryAgainstTransfer(t *testing.T) {
	svc, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	income := categorySlugID(t, db, "income")
	r := mkTxn(t, db, uid, acct, withDescription("Deposit"), withPlaidDefaultCategory(income), func(r *model.Transaction) { r.Amount = decimal.NewFromInt(500) })
	sourceFor(t, db, r, "investment", `{"type":"cash","subtype":"deposit"}`)
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 1 {
		t.Fatal(p, err)
	}
	if g := p.Groups[0]; !g.Review || !g.ChangesCategory || g.To != "Transfer" || g.FromID != income {
		t.Fatalf("%+v", g)
	}
	res, err := svc.Organize(ctx, uid, false, service.PatternRequest{})
	if err != nil || res.Recategorized != 0 {
		t.Fatal(res, err)
	}
}

// #939: groups merged by bank purpose count every row still awaiting review.
func TestOrganizeMergedGroupCountsUnreviewed(t *testing.T) {
	svc, uid, acct, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	for _, level := range []string{"HIGH", "VERY_HIGH"} {
		sourceFor(t, db, mkTxn(t, db, uid, acct, merchant("Inn")), "bank",
			`{"personal_finance_category":{"primary":"TRAVEL","detailed":"TRAVEL_LODGING","confidence_level":"`+level+`"}}`)
	}
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 1 {
		t.Fatal(p, err)
	}
	if g := p.Groups[0]; g.Count != 2 || g.Unreviewed != 2 {
		t.Fatalf("%+v", g)
	}
	res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{p.Groups[0].Key}})
	if err != nil || res.MarkedReviewed != 2 {
		t.Fatal(res, err)
	}
}
