package service_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func followupPairFixture(t *testing.T) (*mpFixture, int64, *model.Transaction, *model.Transaction) {
	t.Helper()
	f, usdID, _ := reviewedInvestmentFlowFixture(t)
	ctx := t.Context()
	crypto, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(
		ctx, fmt.Sprintf("PV%d", time.Now().UnixNano()%1_000_000_000), model.AssetKindCrypto, "Synthetic followup pair unit")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Unscoped().Delete(&model.Asset{}, crypto.ID) })
	sec, cash := investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, usdID, "DEBIT", "buy", "buy", 3, -1500)
	return f, usdID, sec, cash
}

func TestOrganizePreviewPairedTradeOneRow(t *testing.T) {
	f, _, sec, cash := followupPairFixture(t)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .95, Reason: "Synthetic pair target."})
		}
		return out
	}
	preview := reviewAnalyzeAll(t, f.svc, f.uid)
	if len(preview.Groups) != 1 {
		t.Fatalf("paired trade groups = %+v", preview.Groups)
	}
	g := preview.Groups[0]
	if g.Count != 1 || !g.Amount.Equal(cash.Amount) {
		t.Fatalf("paired group count/amount = %d/%s, want 1/%s", g.Count, g.Amount, cash.Amount)
	}
	if len(g.Transactions) != g.Count {
		t.Fatalf("preview transactions = %d, want group count %d: %+v", len(g.Transactions), g.Count, g.Transactions)
	}
	tx := g.Transactions[0]
	if tx.ID != cash.ID || tx.ID == sec.ID {
		t.Fatalf("preview trade row id = %d, want cash leg %d (security leg %d)", tx.ID, cash.ID, sec.ID)
	}
	if !tx.Amount.Equal(cash.Amount) || !tx.Amount.Equal(g.Amount) {
		t.Fatalf("preview trade amount = %s, want cash/group %s", tx.Amount, g.Amount)
	}
	if tx.Currency != "USD" {
		t.Fatalf("preview trade currency = %q, want cash leg asset USD", tx.Currency)
	}
}

func TestOrganizeExcludedPairedTradeLegUnchanged(t *testing.T) {
	for _, exclude := range []string{"security", "cash"} {
		t.Run(exclude, func(t *testing.T) {
			ctx := t.Context()
			f, _, sec1, cash1 := followupPairFixture(t)
			crypto2, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(
				ctx, fmt.Sprintf("PZ%d", time.Now().UnixNano()%1_000_000_000), model.AssetKindCrypto, "Synthetic followup pair unit two")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.db.Unscoped().Delete(&model.Asset{}, crypto2.ID) })
			usdID := testutil.LookupUSDAssetID(t, f.db)
			sec2, cash2 := investmentCoveragePair(t, f.db, f.uid, f.acct, crypto2.ID, usdID, "DEBIT", "buy", "buy", 2, -900)
			f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
				out := make([]categorization.Verdict, 0, len(in))
				for _, c := range in {
					out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .95, Reason: "Synthetic pair target."})
				}
				return out
			}
			preview := reviewAnalyzeAll(t, f.svc, f.uid)
			if len(preview.Groups) != 1 || preview.Groups[0].Count != 2 || len(preview.Groups[0].Transactions) != 2 {
				t.Fatalf("two paired trades should merge into one group with two preview rows: %+v", preview.Groups)
			}
			key := preview.Groups[0].Key
			excludedID := cash1.ID
			if exclude == "security" {
				excludedID = sec1.ID
			}
			applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{key}, Excluded: []int64{excludedID}})
			if err != nil || applied.Updated != 2 || applied.Recategorized != 2 {
				t.Fatalf("apply excluding %s leg: %+v err=%v", exclude, applied, err)
			}
			for _, row := range []*model.Transaction{sec1, cash1} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID != nil || got.CategorizationMethod != nil || got.ReviewedAt != nil {
					t.Fatalf("excluded pair leg %d changed: %+v", row.ID, got)
				}
			}
			for _, row := range []*model.Transaction{sec2, cash2} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != categorySlugID(t, f.db, "groceries") || got.ReviewedAt == nil {
					t.Fatalf("other pair leg %d not updated: %+v", row.ID, got)
				}
			}
		})
	}
}

func TestOrganizePreviewTransactionCurrencyPerAsset(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	usdID := testutil.LookupUSDAssetID(t, db)
	cadID := testutil.LookupAssetID(t, db, "CAD", model.AssetKindFiat)
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .94, Reason: "Synthetic currency target."})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	usdRow := mkTxn(t, db, uid, acct, merchant("Currency Shop"), withDescription("Currency one"), func(r *model.Transaction) {
		r.AssetID = usdID
		r.Amount = decimalNew(-10)
	})
	cadRow := mkTxn(t, db, uid, acct, merchant("Currency Shop"), withDescription("Currency two"), func(r *model.Transaction) {
		r.AssetID = cadID
		r.Amount = decimalNew(-20)
	})
	preview := reviewAnalyzeAll(t, svc, uid)
	if len(preview.Groups) != 1 || len(preview.Groups[0].Transactions) != 2 {
		t.Fatalf("multi-currency group = %+v", preview.Groups)
	}
	currencies := map[int64]string{}
	for _, tx := range preview.Groups[0].Transactions {
		currencies[tx.ID] = tx.Currency
	}
	if currencies[usdRow.ID] != "USD" || currencies[cadRow.ID] != "CAD" {
		t.Fatalf("row currencies = %v, want USD for %d and CAD for %d", currencies, usdRow.ID, cadRow.ID)
	}
}

func TestOrganizeConflictOnlyDifferentSuggestedTargets(t *testing.T) {
	t.Run("suggestion and no-suggestion for one merchant are not a conflict", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		usdID := testutil.LookupUSDAssetID(t, db)
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				if c.TransactionName == "Unclear row" {
					out = append(out, categorization.Verdict{Ref: c.Ref, Confidence: .9, Reason: "No matching category."})
					continue
				}
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .93, Reason: "Synthetic suggestion."})
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		mkTxn(t, db, uid, acct, merchant("Mixed Advice Shop"), withDescription("Clear row"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimalNew(-10)
		})
		mkTxn(t, db, uid, acct, merchant("Mixed Advice Shop"), withDescription("Unclear row"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimalNew(-12)
		})
		preview := reviewAnalyzeAll(t, svc, uid)
		if len(preview.Groups) != 2 {
			t.Fatalf("expected suggestion and no-suggestion groups, got %+v", preview.Groups)
		}
		for _, g := range preview.Groups {
			if g.Conflict {
				t.Fatalf("same merchant with one suggestion and one no-suggestion must not conflict: %+v", g)
			}
		}
	})

	t.Run("two different targets for one merchant conflict", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		usdID := testutil.LookupUSDAssetID(t, db)
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				slug := "groceries"
				if c.TransactionName == "Second row" {
					slug = "shopping"
				}
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .93, Reason: "Synthetic target."})
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		mkTxn(t, db, uid, acct, merchant("Split Advice Shop"), withDescription("First row"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimalNew(-10)
		})
		mkTxn(t, db, uid, acct, merchant("Split Advice Shop"), withDescription("Second row"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimalNew(-12)
		})
		preview := reviewAnalyzeAll(t, svc, uid)
		if len(preview.Groups) != 2 {
			t.Fatalf("expected two target groups, got %+v", preview.Groups)
		}
		for _, g := range preview.Groups {
			if !g.Conflict {
				t.Fatalf("different suggestion targets must conflict: %+v", g)
			}
		}
	})
}

func TestPreviewCategorySuggestionsFiltersApplied(t *testing.T) {
	ctx := t.Context()
	t.Run("applied and missing-source suggestions are hidden while pending ones remain", func(t *testing.T) {
		f := newGlobalSuggestionFixture(t)
		f.fake.review = f.categorySuggestionReview
		offer, _ := f.startGlobal(t)
		if _, err := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10).RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		preview := func(label string, want int) []service.CategorySuggestion {
			t.Helper()
			res, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
			if err != nil || len(res.CategorySuggestions) != want {
				t.Fatalf("%s suggestions=%+v err=%v, want %d", label, res.CategorySuggestions, err, want)
			}
			return res.CategorySuggestions
		}
		_ = offer
		initial := preview("initial", 3)
		if len(initial) != 3 {
			t.Fatal(initial)
		}
		// Change the live tree directly so the stored analysis summary stays
		// intact, as it does for older jobs or changes made outside the
		// category API; the preview must filter it against the current tree.
		if err := f.db.Model(&model.Category{}).Where("id = ?", f.coffee.ID).Update("name", "Synthetic Cafes").Error; err != nil {
			t.Fatal(err)
		}
		afterRename := preview("after rename", 2)
		for _, s := range afterRename {
			if s.Action == "rename" {
				t.Fatalf("applied rename still returned: %+v", s)
			}
		}
		if err := f.db.Model(&model.Category{}).Where("id = ?", f.outings.ID).Update("parent_id", f.root.ID).Error; err != nil {
			t.Fatal(err)
		}
		afterMove := preview("after move", 1)
		if afterMove[0].Action != "merge" {
			t.Fatalf("only pending merge should remain after applied rename and move: %+v", afterMove)
		}
		if err := f.db.Model(&model.Category{}).Where("id = ?", f.snacks.ID).Update("deleted_at", time.Now().UTC()).Error; err != nil {
			t.Fatal(err)
		}
		preview("after source delete", 0)
	})

	t.Run("merge whose target no longer exists is hidden", func(t *testing.T) {
		f := newGlobalSuggestionFixture(t)
		f.fake.review = f.categorySuggestionReview
		offer, _ := f.startGlobal(t)
		if _, err := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10).RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if err := f.db.Model(&model.Category{}).Where("id = ?", f.coffee.ID).Update("deleted_at", time.Now().UTC()).Error; err != nil {
			t.Fatal(err)
		}
		res, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range res.CategorySuggestions {
			if s.Action == "rename" || s.Action == "merge" {
				t.Fatalf("suggestion with missing source or target returned: %+v", s)
			}
		}
		foundMove := false
		for _, s := range res.CategorySuggestions {
			if s.Action == "move" && strings.TrimSpace(s.Category) != "" {
				foundMove = true
			}
		}
		if !foundMove {
			t.Fatalf("pending move lost: %+v", res.CategorySuggestions)
		}
	})
}

func decimalNew(n int64) decimal.Decimal { return decimal.NewFromInt(n) }

// Two categories may share a name under different parents. They are different
// targets, so one merchant keeps one row for each.
func TestOrganizeSameNamedTargetsStaySeparate(t *testing.T) {
	ctx := t.Context()
	_, uid, acct, _, db := newRuleApplySvc(t)
	usdID := testutil.LookupUSDAssetID(t, db)
	suffix := time.Now().UnixNano()
	parentA := reviewCategory(t, db, uid, fmt.Sprintf("Synthetic Home %d", suffix), nil)
	parentB := reviewCategory(t, db, uid, fmt.Sprintf("Synthetic Work %d", suffix), nil)
	name := fmt.Sprintf("Supplies %d", suffix)
	targetA := reviewCategory(t, db, uid, name, &parentA.ID)
	targetB := reviewCategory(t, db, uid, name, &parentB.ID)
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			slug := targetA.Slug
			if c.TransactionName == "Work order" {
				slug = targetB.Slug
			}
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .93, Reason: "Synthetic same-name target."})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	want := map[int64]int64{}
	for description, target := range map[string]int64{"Home order": targetA.ID, "Work order": targetB.ID} {
		row := mkTxn(t, db, uid, acct, merchant("Same Name Shop"), withDescription(description), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimalNew(-10)
		})
		want[row.ID] = target
	}
	preview := reviewAnalyzeAll(t, svc, uid)
	if len(preview.Groups) != 2 {
		t.Fatalf("same-named targets must be two rows, got %+v", preview.Groups)
	}
	keys := make([]string, 0, 2)
	for _, g := range preview.Groups {
		if len(g.Transactions) != 1 || g.To != name || g.ToID != want[g.Transactions[0].ID] || !g.Conflict {
			t.Fatalf("group must name its own target and be marked conflicting: %+v", g)
		}
		keys = append(keys, g.Key)
	}
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: keys}); err != nil {
		t.Fatal(err)
	}
	for id, target := range want {
		if got := repeatReload(t, db, uid, id); got.CategoryID == nil || *got.CategoryID != target {
			t.Fatalf("row %d category = %v, want %d", id, got.CategoryID, target)
		}
	}
}

// The page restores picks by transaction after a category suggestion is
// applied, so a rename must keep the same transactions and target together.
func TestOrganizeRenamedTargetKeepsTransactions(t *testing.T) {
	ctx := t.Context()
	_, uid, acct, _, db := newRuleApplySvc(t)
	usdID := testutil.LookupUSDAssetID(t, db)
	suffix := time.Now().UnixNano()
	target := reviewCategory(t, db, uid, fmt.Sprintf("Before Rename %d", suffix), nil)
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: target.Slug, Confidence: .93, Reason: "Synthetic rename target."})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	row := mkTxn(t, db, uid, acct, merchant("Rename Shop"), withDescription("Rename order"), func(r *model.Transaction) {
		r.AssetID = usdID
		r.Amount = decimalNew(-10)
	})
	before := reviewAnalyzeAll(t, svc, uid)
	if len(before.Groups) != 1 || before.Groups[0].ToID != target.ID {
		t.Fatalf("preview before rename: %+v", before.Groups)
	}
	renamed := fmt.Sprintf("After Rename %d", suffix)
	if _, err := service.NewCategoryService(repository.NewCategoryRepository(db)).Update(ctx, uid, target.ID, service.UpdateCategoryInput{Name: &renamed}); err != nil {
		t.Fatal(err)
	}
	after, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(after.Groups) != 1 {
		t.Fatalf("preview after rename: %+v err=%v", after.Groups, err)
	}
	g := after.Groups[0]
	if g.To != renamed || g.ToID != target.ID || len(g.Transactions) != 1 || g.Transactions[0].ID != row.ID {
		t.Fatalf("rename lost the target or its transactions: %+v", g)
	}
}
