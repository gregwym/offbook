package service_test

import (
	"errors"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// ownerDecision is one submission the owner makes on one group.
type ownerDecision struct {
	name string
	row  func(t *testing.T, f *mpFixture) *model.Transaction
	// Either a choice of an existing category, a new category, or neither to
	// accept the group as proposed.
	choice func(f *mpFixture) int64
	create func(f *mpFixture) service.PatternCategory
	// wantName is the saved category. Empty means marked reviewed only.
	wantName string
}

func ownerFlow(desc string, amount int64, opts ...func(*model.Transaction)) func(*testing.T, *mpFixture) *model.Transaction {
	return func(t *testing.T, f *mpFixture) *model.Transaction {
		t.Helper()
		usd := testutil.LookupUSDAssetID(t, f.db)
		return mkTxn(t, f.db, f.uid, f.acct, append([]func(*model.Transaction){withDescription(desc), repeatAmount(amount), func(r *model.Transaction) { r.AssetID = usd }}, opts...)...)
	}
}

func ownerInvestment(desc string, amount int64, raw string) func(*testing.T, *mpFixture) *model.Transaction {
	return func(t *testing.T, f *mpFixture) *model.Transaction {
		t.Helper()
		row := ownerFlow(desc, amount, func(r *model.Transaction) {
			r.ReviewedAt = new(time.Date(2026, time.December, 18, 11, 0, 0, 0, time.UTC))
		})(t, f)
		sourceFor(t, f.db, row, "investment", raw)
		return row
	}
}

func ownerSecurityMove(t *testing.T, f *mpFixture) *model.Transaction {
	t.Helper()
	asset, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(t.Context(), "UNITOWN", model.AssetKindCrypto, "Synthetic unit")
	if err != nil {
		t.Fatal(err)
	}
	row := mkTxn(t, f.db, f.uid, f.acct, withDescription("Unit move"), func(r *model.Transaction) { r.AssetID = asset.ID })
	sourceFor(t, f.db, row, "investment", `{"type":"buy","subtype":"buy"}`)
	return row
}

// The owner's reviewed submission is final. What the organizer thinks of a
// group decides its defaults and what may be written unattended, never what
// the owner may save.
func TestOrganizeOwnerDecisionIsFinal(t *testing.T) {
	const wallet = `{"type":"transfer","subtype":"transfer"}`
	slug := func(s string) func(*mpFixture) int64 {
		return func(f *mpFixture) int64 { return categorySlugID(t, f.db, s) }
	}
	under := func(name, parent string) func(*mpFixture) service.PatternCategory {
		return func(f *mpFixture) service.PatternCategory {
			return service.PatternCategory{Name: name, ParentID: new(categorySlugID(t, f.db, parent))}
		}
	}
	pending := func(r *model.Transaction) { r.Pending = true }
	hidden := func(r *model.Transaction) { r.HiddenAt = new(time.Now().UTC()) }
	for _, tc := range []ownerDecision{
		{name: "investment inflow to existing income", row: ownerInvestment("SUBSCRIPTION REBATE", 9, wallet), choice: slug("income"), wantName: "Income"},
		{name: "investment inflow to new income subcategory", row: ownerInvestment("SUBSCRIPTION REBATE", 9, wallet), create: under("Rebates", "income"), wantName: "Rebates"},
		{name: "investment inflow to new income subcategory by parent name", row: ownerInvestment("SUBSCRIPTION REBATE", 9, wallet), create: func(*mpFixture) service.PatternCategory {
			return service.PatternCategory{Name: "Rebates", ParentName: "Income"}
		}, wantName: "Rebates"},
		{name: "investment inflow accepted as proposed", row: ownerInvestment("SUBSCRIPTION REBATE", 9, wallet), wantName: "Income"},
		{name: "investment transfer to spending", row: ownerInvestment("WALLET MOVE", -9, wallet), choice: slug("shopping"), wantName: "Shopping"},
		{name: "investment transfer to new spending", row: ownerInvestment("WALLET MOVE", -9, wallet), create: under("Gadgets", "shopping"), wantName: "Gadgets"},
		{name: "investment inflow to spending", row: ownerInvestment("CREDIT", 9, `{"type":"cash","subtype":"deposit"}`), choice: slug("groceries"), wantName: "Groceries"},
		{name: "security movement to spending", row: ownerSecurityMove, choice: slug("shopping"), wantName: "Shopping"},
		{name: "reliable group to another category", row: ownerFlow("Corner Store", -9), choice: slug("groceries"), wantName: "Groceries"},
		{name: "reliable group to a new category", row: ownerFlow("Corner Store", -9), create: under("Corner", "shopping"), wantName: "Corner"},
		{name: "pending row to existing", row: ownerFlow("Late Cafe", -9, pending), choice: slug("groceries"), wantName: "Groceries"},
		{name: "pending row to new", row: ownerFlow("Late Cafe", -9, pending), create: under("Late", "shopping"), wantName: "Late"},
		{name: "hidden pending row marked reviewed only", row: ownerFlow("Late Cafe", -9, pending, hidden)},
		{name: "hidden pending row to existing", row: ownerFlow("Late Cafe", -9, pending, hidden), choice: slug("groceries"), wantName: "Groceries"},
		{name: "hidden row to existing", row: ownerFlow("Quiet Cafe", -9, hidden), choice: slug("groceries"), wantName: "Groceries"},
		{name: "new category under transfer", row: ownerFlow("Card Move", -9), create: under("Card Payments", "transfer"), wantName: "Card Payments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMPFixture(t)
			ctx := t.Context()
			f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
				out := make([]categorization.Verdict, 0, len(in))
				for _, c := range in {
					out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .97, Reason: "synthetic"})
				}
				return out
			}
			row := tc.row(t, f)
			before := repeatReload(t, f.db, f.uid, row.ID)
			preview, err := f.svc.Preview(ctx, f.uid, "organize")
			if err == nil && preview.PendingPatterns > 0 {
				preview, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
			}
			if err != nil || len(preview.Groups) != 1 {
				t.Fatalf("preview: %+v err=%v", preview, err)
			}
			key := preview.Groups[0].Key
			req := service.PatternRequest{Selected: []string{key}}
			if tc.choice != nil {
				req.Choices = map[string]int64{key: tc.choice(f)}
			}
			if tc.create != nil {
				req.Creates = map[string]service.PatternCategory{key: tc.create(f)}
			}
			res, err := f.svc.Organize(ctx, f.uid, false, req)
			if err != nil || res.Updated != 1 || res.RunID == nil || len(res.Refused) != 0 {
				t.Fatalf("submission not saved: %+v err=%v", res, err)
			}
			got := repeatReload(t, f.db, f.uid, row.ID)
			if tc.wantName == "" {
				if got.CategoryID != nil || got.ReviewedAt == nil {
					t.Fatalf("want marked reviewed only, got %+v", got)
				}
			} else {
				var category model.Category
				if got.CategoryID == nil || f.db.First(&category, *got.CategoryID).Error != nil || category.Name != tc.wantName || got.ReviewedAt == nil {
					t.Fatalf("saved category = %q row=%+v, want %q", category.Name, got, tc.wantName)
				}
			}
			if _, err := f.svc.UndoApply(ctx, f.uid, *res.RunID); err != nil {
				t.Fatal(err)
			}
			undone := repeatReload(t, f.db, f.uid, row.ID)
			if undone.CategoryID != nil || valueStr(undone.CategorizationMethod) != valueStr(before.CategorizationMethod) || (undone.ReviewedAt == nil) != (before.ReviewedAt == nil) {
				t.Fatalf("undo left %+v, want %+v", undone, before)
			}
		})
	}
}

// The organizer and the transactions page save the same owner choice the same
// way, whatever kind of row it lands on.
func TestOrganizeOwnerDecisionMatchesBulkEdit(t *testing.T) {
	f := newMPFixture(t)
	ctx := t.Context()
	txs := repository.NewTransactionRepository(f.db)
	bulk := service.NewTransactionService(txs, repository.NewAccountRepository(f.db), repository.NewCategoryRepository(f.db))
	const wallet = `{"type":"transfer","subtype":"transfer"}`
	pending := func(r *model.Transaction) { r.Pending = true }
	for name, row := range map[string]func(*testing.T, *mpFixture) *model.Transaction{
		"investment": ownerInvestment("SUBSCRIPTION REBATE", 9, wallet),
		"pending":    ownerFlow("Late Cafe", -9, pending),
		"ordinary":   ownerFlow("Corner Store", -9),
	} {
		viaBulk, viaOrganize := row(t, f), row(t, f)
		if _, err := bulk.BulkEdit(ctx, f.uid, []int64{viaBulk.ID}, service.BulkEditInput{CategoryID: &f.shopping}); err != nil {
			t.Fatalf("%s bulk edit: %v", name, err)
		}
		preview, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		key := ""
		for _, g := range preview.Groups {
			for _, tx := range g.Transactions {
				if tx.ID == viaOrganize.ID {
					key = g.Key
				}
			}
		}
		if _, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{key}, Choices: map[string]int64{key: f.shopping}}); err != nil {
			t.Fatalf("%s organize: %v", name, err)
		}
		a, b := repeatReload(t, f.db, f.uid, viaBulk.ID), repeatReload(t, f.db, f.uid, viaOrganize.ID)
		if valueInt64(a.CategoryID) != f.shopping || valueInt64(b.CategoryID) != f.shopping || valueStr(a.CategorizationMethod) != valueStr(b.CategorizationMethod) {
			t.Fatalf("%s: bulk edit saved %+v, organize saved %+v", name, a, b)
		}
	}
}

// Without an owner decision, investment activity whose category would change
// reports is still never written.
func TestOrganizeUnattendedKeepsGuard(t *testing.T) {
	f := newMPFixture(t)
	ctx := t.Context()
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .97, Reason: "synthetic"})
		}
		return out
	}
	row := ownerInvestment("SUBSCRIPTION REBATE", 9, `{"type":"transfer","subtype":"transfer"}`)(t, f)
	p, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatal(err)
	}
	p, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
	if err != nil || len(p.Groups) != 1 || !p.Groups[0].Review || p.Groups[0].Reliable {
		t.Fatalf("preview must wait for the owner: %+v err=%v", p, err)
	}
	if _, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil {
		t.Fatal(err)
	}
	budget := 5
	if _, err := f.svc.Daily(ctx, f.uid, &budget); err != nil {
		t.Fatal(err)
	}
	if got := repeatReload(t, f.db, f.uid, row.ID); got.CategoryID != nil {
		t.Fatalf("unattended pass wrote the row: %+v", got)
	}
}

// One group that cannot be saved never costs the owner the others.
func TestOrganizeAppliesValidGroupsAndReportsRefused(t *testing.T) {
	f := newMPFixture(t)
	ctx := t.Context()
	rows := map[string]*model.Transaction{}
	for _, name := range []string{"First Shop", "Second Shop", "Third Shop"} {
		rows[name] = ownerFlow(name, -9)(t, f)
	}
	p, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for name := range rows {
		keys[name] = investmentCoverageGroup(t, p.Groups, name).Key
	}
	// The category disappears between the choice and the submission.
	if err := f.db.Delete(&model.Category{}, f.child).Error; err != nil {
		t.Fatal(err)
	}
	req := service.PatternRequest{
		Selected: []string{keys["First Shop"], keys["Second Shop"], keys["Third Shop"]},
		Choices:  map[string]int64{keys["First Shop"]: f.shopping, keys["Second Shop"]: f.child},
		Creates:  map[string]service.PatternCategory{keys["Third Shop"]: {Name: "Thirds", ParentID: &f.shopping}},
	}
	res, err := f.svc.Organize(ctx, f.uid, false, req)
	if err != nil || res.Updated != 2 || res.RunID == nil || len(res.Refused) != 1 {
		t.Fatalf("partial save: %+v err=%v", res, err)
	}
	if r := res.Refused[0]; r.Key != keys["Second Shop"] || r.Merchant == "" || r.Reason != "chosen category is not available" {
		t.Fatalf("refused group: %+v", r)
	}
	if got := repeatReload(t, f.db, f.uid, rows["Second Shop"].ID); got.CategoryID != nil || got.ReviewedAt != nil {
		t.Fatalf("refused group changed: %+v", got)
	}
	if got := repeatReload(t, f.db, f.uid, rows["First Shop"].ID); valueInt64(got.CategoryID) != f.shopping {
		t.Fatalf("valid group not saved: %+v", got)
	}
	if _, err := f.svc.UndoApply(ctx, f.uid, *res.RunID); err != nil {
		t.Fatal(err)
	}
	for name, row := range rows {
		if got := repeatReload(t, f.db, f.uid, row.ID); got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("undo kept %s: %+v", name, got)
		}
	}
	var left int64
	if err := f.db.Model(&model.Category{}).Where("user_id=? AND name='Thirds'", f.uid).Count(&left).Error; err != nil || left != 0 {
		t.Fatalf("undo kept the created category: %d %v", left, err)
	}
}

func TestOrganizeAllRefusedWritesNothing(t *testing.T) {
	f := newMPFixture(t)
	ctx := t.Context()
	first, second := ownerFlow("First Shop", -9)(t, f), ownerFlow("Second Shop", -9)(t, f)
	p, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatal(err)
	}
	a, b := investmentCoverageGroup(t, p.Groups, "First Shop").Key, investmentCoverageGroup(t, p.Groups, "Second Shop").Key
	_, err = f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
		Selected: []string{a, b},
		Choices:  map[string]int64{a: -999},
		// The name is taken by a built-in category, which only creation finds.
		Creates: map[string]service.PatternCategory{b: {Name: "Shopping"}},
	})
	var selection *service.OrganizeSelectionError
	if !errors.As(err, &selection) || len(selection.Refused) != 2 {
		t.Fatalf("err=%v, want both groups refused", err)
	}
	for _, row := range []*model.Transaction{first, second} {
		if got := repeatReload(t, f.db, f.uid, row.ID); got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("refused submission changed %+v", got)
		}
	}
	var runs int64
	if err := f.db.Model(&model.RuleApplyRun{}).Where("user_id=? AND created_at > ?", f.uid, time.Now().Add(-time.Hour)).Count(&runs).Error; err != nil || runs != 0 {
		t.Fatalf("refused submission recorded a run: %d %v", runs, err)
	}
}
