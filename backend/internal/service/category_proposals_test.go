package service_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestPatternDiscovery_BankHistory(t *testing.T) {
	svc, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	t.Cleanup(func() { db.Where("user_id=?", uid).Delete(&model.AICategorizationVerdict{}) })
	travel := categorySlugID(t, db, "travel")
	add := func(name, detail string, opts ...func(*model.Transaction)) *model.Transaction {
		row := mkTxn(t, db, uid, account, merchant(name), withPlaidDefaultCategory(travel), func(r *model.Transaction) {
			r.ReviewedAt = new(time.Now().UTC().Truncate(time.Second))
			for _, opt := range opts {
				opt(r)
			}
		})
		sourceFor(t, db, row, "bank", fmt.Sprintf(`{"personal_finance_category":{"primary":"TRAVEL","detailed":"TRAVEL_%s","confidence_level":"HIGH"}}`, detail))
		return row
	}
	add("Oak", "LODGING")
	second := seedAccount(t, db, uid)
	add("Elm", "LODGING", func(r *model.Transaction) { r.AccountID = second })
	add("Both", "LODGING")
	add("Both", "FLIGHTS")
	add("Generic", "OTHER_TRAVEL")
	add("Generic", "OTHER_TRAVEL")
	add("Personal", "LODGING", withManualCategory(travel))
	add("Refund", "LODGING", func(r *model.Transaction) { r.Amount = decimal.NewFromInt(4) })
	add("Transfer", "LODGING", func(r *model.Transaction) { r.CategoryID = new(categorySlugID(t, db, "transfer")) })
	split := add("Split", "LODGING")
	if err := repository.NewTransactionRepository(db).ReplaceSplits(ctx, uid, split.ID, []model.TransactionSplit{{CategoryID: &travel, Amount: decimal.NewFromInt(-4)}, {CategoryID: &travel, Amount: decimal.NewFromInt(-6)}}); err != nil {
		t.Fatal(err)
	}
	preview := func() []service.PatternGroup {
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.Calls != 0 || p.Updated != 0 {
			t.Fatal(p, err)
		}
		return p.Groups
	}
	groups := preview()
	if len(groups) != 3 || !reflect.DeepEqual(groups, preview()) {
		t.Fatalf("expected the same three lodging groups on reopen, got %+v", groups)
	}
	var keys []string
	for _, g := range groups {
		if !g.Create || !g.Review || g.Parent != "Travel" || g.To != "Lodging" || g.Count != 1 || !strings.Contains(g.Reason, "Lodging") {
			t.Fatal(g)
		}
		switch g.Merchant {
		case "OAK", "ELM":
			if !g.Reliable {
				t.Fatal(g)
			}
			keys = append(keys, g.Key)
		case "BOTH":
			// #932: the bank purpose separates lodging from the merchant's flights.
			if !g.Reliable {
				t.Fatal("bank purpose in a mixed merchant not selected", g)
			}
		default:
			t.Fatal("protected row", g)
		}
	}
	if got, err := svc.Apply(ctx, uid, "organize"); err != nil || got.Updated != 0 {
		t.Fatal(got, err)
	}
	result, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: keys})
	if err != nil || result.Updated != 2 || result.RunID == nil {
		t.Fatal(result, err)
	}
	var c model.Category
	if err := db.Where("user_id=? AND name=?", uid, "Lodging").First(&c).Error; err != nil || c.ParentID == nil || *c.ParentID != travel {
		t.Fatal(c, err)
	}
	if got := preview(); len(got) != 0 {
		t.Fatal("repeat proposal", got)
	}
	undo, err := svc.UndoApply(ctx, uid, *result.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 2 {
		t.Fatal(undo, err)
	}
	reopened := preview()
	if len(reopened) != 3 {
		t.Fatal(reopened)
	}
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Skip: []string{reopened[0].Key, reopened[1].Key}}); err != nil {
		t.Fatal(err)
	}
	if got := preview(); len(got) != 0 {
		t.Fatal("dismissed evidence counted", got)
	}
}

func TestPatternDiscovery_CachedSingletons(t *testing.T) {
	_, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	food := categorySlugID(t, db, "food-and-dining")
	seedSummaryCategory(t, db, "Hotel Bakery", &food)
	seedSummaryCategory(t, db, "Bakery Equipment", &food)
	for _, name := range []string{"Oak", "Elm", "Pine", "Fir"} {
		mkTxn(t, db, uid, account, merchant(name), withPlaidDefaultCategory(food))
	}
	f := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for i, c := range in {
			v := categorization.Verdict{Ref: c.Ref, CategorySlug: "food-and-dining", Confidence: .95, NewName: "Bakery", Parent: "food-and-dining"}
			if i == 1 {
				v.NewName = "  bakery  "
			}
			if i == 2 {
				v.NewName = "Desserts"
			}
			if i == 3 {
				v.NewName = "Groceries"
			}
			out = append(out, v)
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, f)
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || p.PendingPatterns != 4 {
		t.Fatal(p, err)
	}
	analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
	if err != nil {
		t.Fatal(err)
	}
	cached, err := svc.Preview(ctx, uid, "organize")
	if err != nil || f.calls != 1 || cached.PendingPatterns != 0 || !reflect.DeepEqual(analyzed.Groups, cached.Groups) {
		t.Fatal(cached, err)
	}
	var proposed []string
	for _, g := range cached.Groups {
		if g.Create {
			if !g.Review || g.To != "Bakery" || g.Parent != "Food & Dining" || !strings.Contains(g.Reason, "95%") {
				t.Fatal(g)
			}
			proposed = append(proposed, g.Merchant)
		}
	}
	if !reflect.DeepEqual(proposed, []string{"OAK", "ELM"}) {
		t.Fatal("expected one shared proposal", cached.Groups)
	}
}

func TestPatternDiscovery_AgreementAndDaily(t *testing.T) {
	_, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	transport := categorySlugID(t, db, "transportation")
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			v := categorization.Verdict{Ref: c.Ref, CategorySlug: "transportation", Confidence: .91}
			switch *c.MerchantName {
			case "Conflict":
				v.CategorySlug = "shopping"
			case "Weak":
				v.Confidence = .1
			}
			out = append(out, v)
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	for _, name := range []string{"North", "South", "Weak", "Conflict"} {
		r := mkTxn(t, db, uid, account, merchant(name), withPlaidDefaultCategory(transport))
		confidence := "MEDIUM"
		if name == "North" {
			confidence = "VERY_HIGH"
		}
		sourceFor(t, db, r, "bank", fmt.Sprintf(`{"personal_finance_category":{"primary":"TRANSPORTATION","detailed":"TRANSPORTATION_PUBLIC_TRANSIT","confidence_level":%q}}`, confidence))
	}
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || p.PendingPatterns != 3 {
		t.Fatal(p, err)
	}
	for _, g := range p.Groups {
		if g.Create {
			t.Fatal("one bank group is insufficient", g)
		}
	}
	if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey}); err != nil {
		t.Fatal(err)
	}
	p, err = svc.Preview(ctx, uid, "organize")
	if err != nil || p.PendingPatterns != 0 || fake.calls != 1 {
		t.Fatal(p, err)
	}
	var eligible []string
	for _, g := range p.Groups {
		if g.Create {
			if !g.Review || !g.Reliable || g.To != "Public Transit" || g.Parent != "Transportation" {
				t.Fatal(g)
			}
			eligible = append(eligible, g.Merchant)
		} else if !g.Review || g.Reliable {
			t.Fatal("unconfirmed group auto-selected", g)
		}
	}
	if !reflect.DeepEqual(eligible, []string{"NORTH", "SOUTH"}) {
		t.Fatal(p.Groups)
	}
	daily, err := svc.Daily(ctx, uid, new(1))
	if err != nil || daily.Updated != 1 || daily.Recategorized != 0 || fake.calls != 1 {
		t.Fatal(daily, err)
	}
	existing, err := service.NewCategoryService(repository.NewCategoryRepository(db)).Create(ctx, uid, service.CreateCategoryInput{Name: "Public transit", ParentID: &transport})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(existing) })
	again, err := svc.Preview(ctx, uid, "organize")
	if err != nil || fake.calls != 1 {
		t.Fatal(err)
	}
	for _, g := range again.Groups {
		if g.Create {
			t.Fatal("duplicate category", g)
		}
	}
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{p.Groups[0].Key}}); err != service.ErrPatternChanged {
		t.Fatal("accepted an outdated proposal", err)
	}
}

func TestPatternDiscovery_SameBranch(t *testing.T) {
	_, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	travel := categorySlugID(t, db, "travel")
	child, err := service.NewCategoryService(repository.NewCategoryRepository(db)).Create(ctx, uid, service.CreateCategoryInput{Name: "Ground Transport", ParentID: &travel})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(child) })
	for _, name := range []string{"North", "South", "East", "East", "West", "West"} {
		mkTxn(t, db, uid, account, merchant(name), withPlaidDefaultCategory(child.ID))
	}
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			v := categorization.Verdict{Ref: c.Ref, CategorySlug: child.Slug, Confidence: .95, Parent: "travel", NewName: "Rail Tickets"}
			switch *c.MerchantName {
			case "East":
				v.NewName = "Coach Tickets"
			case "West":
				v.NewName, v.Parent = "Supplies", "shopping"
			}
			out = append(out, v)
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || p.PendingPatterns != 4 {
		t.Fatal(p, err)
	}
	if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey}); err != nil {
		t.Fatal(err)
	}
	p, err = svc.Preview(ctx, uid, "organize")
	if err != nil || fake.calls != 1 || p.PendingPatterns != 0 {
		t.Fatal(p, err)
	}
	var proposals []string
	for _, g := range p.Groups {
		if g.Create {
			if !g.Review || g.Parent != "Travel" {
				t.Fatal(g)
			}
			proposals = append(proposals, g.Merchant+"/"+g.To)
		}
	}
	if !reflect.DeepEqual(proposals, []string{"NORTH/Rail Tickets", "SOUTH/Rail Tickets", "EAST/Coach Tickets"}) {
		t.Fatal("expected suggestions only within the supported branch", proposals)
	}
}
