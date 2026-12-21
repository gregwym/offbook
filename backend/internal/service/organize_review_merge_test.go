package service_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func reviewExtraAccount(t *testing.T, db *gorm.DB, uid, usdID int64, name string) int64 {
	t.Helper()
	acc := &model.Account{
		UserID:              uid,
		Name:                fmt.Sprintf("%s-%d", name, time.Now().UnixNano()),
		InstitutionSlug:     "fixture",
		AccountType:         "checking",
		PrimaryQuoteAssetID: usdID,
		Currency:            "USD",
		IsActive:            true,
	}
	if err := db.Create(acc).Error; err != nil {
		t.Fatalf("seed extra account: %v", err)
	}
	t.Cleanup(func() {
		db.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.Transaction{})
		db.Unscoped().Delete(&model.Account{}, acc.ID)
	})
	return acc.ID
}

func reviewCategory(t *testing.T, db *gorm.DB, uid int64, name string, parentID *int64) *model.Category {
	t.Helper()
	c, err := service.NewCategoryService(repository.NewCategoryRepository(db)).Create(t.Context(), uid, service.CreateCategoryInput{Name: name, ParentID: parentID})
	if err != nil {
		t.Fatalf("create category %q: %v", name, err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&model.Category{}, c.ID) })
	return c
}

func reviewAnalyzeAll(t *testing.T, svc *service.CategorizationRuleService, uid int64) service.ApplyResult {
	t.Helper()
	ctx := t.Context()
	preview, err := svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatalf("preview before analysis: %v", err)
	}
	for preview.PendingPatterns > 0 {
		next, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
		if err != nil {
			t.Fatalf("analyze pending patterns: %v", err)
		}
		if next.PendingPatterns >= preview.PendingPatterns && next.PendingPatterns > 0 {
			t.Fatalf("analysis made no progress: before=%d after=%d", preview.PendingPatterns, next.PendingPatterns)
		}
		preview = next
	}
	return preview
}

func TestOrganizeMergesSameMerchantDecision(t *testing.T) {
	ctx := t.Context()
	_, uid, acct1, _, db := newRuleApplySvc(t)
	usdID := testutil.LookupUSDAssetID(t, db)
	acct2 := reviewExtraAccount(t, db, uid, usdID, "Second checking")
	groceries := categorySlugID(t, db, "groceries")
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			confidence := .92
			if c.AmountSign == categorization.AmountSignCredit {
				confidence = .81
			}
			out = append(out, categorization.Verdict{
				Ref: c.Ref, CategorySlug: "groceries", Confidence: confidence, Reason: "Synthetic shared purchase target.",
			})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	day := time.Date(2026, time.May, 10, 0, 0, 0, 0, time.UTC)
	rows := []*model.Transaction{
		mkTxn(t, db, uid, acct1, merchant("Corner Shop"), withDescription("CORNER SHOP #1"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-10)
			r.TransactionDate = day
		}),
		mkTxn(t, db, uid, acct2, merchant("  corner shop  "), withDescription("Corner Shop Online"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-20)
			r.Pending = true
			r.TransactionDate = day.AddDate(0, 0, 1)
		}),
		mkTxn(t, db, uid, acct1, merchant("CORNER SHOP"), withDescription("Corner Shop Refund"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(30)
			r.TransactionDate = day.AddDate(0, 0, 2)
		}),
		mkTxn(t, db, uid, acct2, merchant("Corner Shop"), withDescription("CS 4"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-5)
			r.TransactionDate = day.AddDate(0, 0, 3)
		}),
	}
	preview := reviewAnalyzeAll(t, svc, uid)
	if len(preview.Groups) != 1 {
		t.Fatalf("same merchant and target should be one group, got %+v", preview.Groups)
	}
	g := preview.Groups[0]
	if g.Count != 4 || g.Unreviewed != 4 || !g.Amount.Equal(decimal.NewFromInt(-5)) {
		t.Fatalf("merged counts/amount wrong: count=%d unreviewed=%d amount=%s group=%+v", g.Count, g.Unreviewed, g.Amount, g)
	}
	if g.To != "Groceries" || g.Confidence != .81 {
		t.Fatalf("merged target/confidence wrong: to=%q confidence=%v group=%+v", g.To, g.Confidence, g)
	}
	if len(g.Transactions) != 4 {
		t.Fatalf("preview transactions = %d, want 4: %+v", len(g.Transactions), g.Transactions)
	}
	byID := map[int64]service.PatternTransaction{}
	for _, tx := range g.Transactions {
		byID[tx.ID] = tx
		if tx.Date == "" || tx.Name == "" || tx.BankDescription == "" || tx.Currency != "USD" || tx.AccountID == 0 {
			t.Fatalf("preview transaction missing display fields: %+v", tx)
		}
		if tx.CategoryID != nil {
			t.Fatalf("preview transaction current category = %v, want nil", *tx.CategoryID)
		}
	}
	first := byID[rows[0].ID]
	if first.Date != "2026-05-10" || first.Name != "Corner Shop" || first.BankDescription != "CORNER SHOP #1" ||
		first.Amount.String() != "-10" || first.AccountID != acct1 {
		t.Fatalf("first preview transaction wrong: %+v", first)
	}
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{g.Key}})
	if err != nil || applied.Updated != 4 || applied.Recategorized != 4 || applied.MarkedReviewed != 4 || applied.RunID == nil {
		t.Fatalf("apply merged group: %+v err=%v", applied, err)
	}
	for _, row := range rows {
		got := repeatReload(t, db, uid, row.ID)
		if got.CategoryID == nil || *got.CategoryID != groceries || got.ReviewedAt == nil {
			t.Fatalf("row %d not updated to target: %+v", row.ID, got)
		}
	}
}

func TestOrganizeMergesInvestmentTradesByNameAndTarget(t *testing.T) {
	ctx := t.Context()
	newFixture := func(t *testing.T) (*mpFixture, int64, *model.Category, *model.Category, *model.Asset) {
		t.Helper()
		f, usdID, _ := reviewedInvestmentFlowFixture(t)
		suffix := time.Now().UnixNano()
		root := reviewCategory(t, f.db, f.uid, fmt.Sprintf("Review Investments %d", suffix), nil)
		buy := reviewCategory(t, f.db, f.uid, fmt.Sprintf("Review Purchases %d", suffix), &root.ID)
		sell := reviewCategory(t, f.db, f.uid, fmt.Sprintf("Review Sales %d", suffix), &root.ID)
		crypto, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, fmt.Sprintf("RVM%d", suffix%1_000_000_000), model.AssetKindCrypto, "Synthetic review merchant trades")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.db.Unscoped().Delete(&model.Asset{}, crypto.ID) })
		return f, usdID, buy, sell, crypto
	}

	t.Run("same merchant name and target merge", func(t *testing.T) {
		f, usdID, buy, _, crypto := newFixture(t)
		for i := range 3 {
			investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, usdID, "DEBIT", "buy", "buy", 1, int64(-100*(i+1)))
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: buy.Slug, Confidence: .95, Reason: "Synthetic buy target."})
			}
			return out
		}
		preview := reviewAnalyzeAll(t, f.svc, f.uid)
		if len(preview.Groups) != 1 {
			t.Fatalf("same DEBIT buys and target should be one group, got %+v", preview.Groups)
		}
		g := preview.Groups[0]
		if !strings.EqualFold(g.Merchant, "DEBIT") || g.To != buy.Name || g.Count != 3 {
			t.Fatalf("merged investment group wrong: %+v", g)
		}
	})

	t.Run("different targets stay separate", func(t *testing.T) {
		f, usdID, buy, sell, crypto := newFixture(t)
		investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, usdID, "DEBIT", "buy", "buy", 1, -100)
		investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, usdID, "DEBIT", "buy", "buy", 1, -200)
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				slug := buy.Slug
				if c.Ref == 1 {
					slug = sell.Slug
				}
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .95, Reason: "Synthetic trade target."})
			}
			return out
		}
		preview := reviewAnalyzeAll(t, f.svc, f.uid)
		if len(preview.Groups) != 2 {
			t.Fatalf("different targets should stay separate, got %+v", preview.Groups)
		}
		targets := map[string]bool{}
		for _, g := range preview.Groups {
			if !strings.EqualFold(g.Merchant, "DEBIT") {
				t.Fatalf("unexpected merchant group: %+v", g)
			}
			targets[g.To] = true
		}
		if !targets[buy.Name] || !targets[sell.Name] {
			t.Fatalf("targets = %v, want %q and %q", targets, buy.Name, sell.Name)
		}
	})
}

func TestOrganizeKeepsDifferentTargetsSeparate(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	usdID := testutil.LookupUSDAssetID(t, db)
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			slug := "groceries"
			if c.AmountSign == categorization.AmountSignCredit {
				slug = "shopping"
			}
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .93, Reason: "Synthetic conflicting merchant suggestion."})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	mkTxn(t, db, uid, acct, merchant("Two Ways"), withDescription("Two Ways Purchase"), func(r *model.Transaction) {
		r.AssetID = usdID
		r.Amount = decimal.NewFromInt(-15)
	})
	mkTxn(t, db, uid, acct, merchant("Two Ways"), withDescription("Two Ways Refund"), func(r *model.Transaction) {
		r.AssetID = usdID
		r.Amount = decimal.NewFromInt(15)
	})
	preview := reviewAnalyzeAll(t, svc, uid)
	if len(preview.Groups) != 2 {
		t.Fatalf("two targets for one merchant should be two groups, got %+v", preview.Groups)
	}
	targets := map[string]bool{}
	for _, g := range preview.Groups {
		if !strings.EqualFold(g.Merchant, "Two Ways") {
			t.Fatalf("unexpected group: %+v", g)
		}
		if !g.Conflict {
			t.Fatalf("same merchant with different targets must be marked conflict: %+v", g)
		}
		targets[g.To] = true
	}
	if !targets["Groceries"] || !targets["Shopping"] {
		t.Fatalf("targets = %v, want Groceries and Shopping", targets)
	}
}

func TestOrganizeMergedGroupSameKeyInReanalyzePass(t *testing.T) {
	ctx := t.Context()
	_, uid, acct1, _, db := newRuleApplySvc(t)
	usdID := testutil.LookupUSDAssetID(t, db)
	acct2 := reviewExtraAccount(t, db, uid, usdID, "Reanalyze checking")
	groceries := categorySlugID(t, db, "groceries")
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .94, Reason: "Synthetic re-analysis target."})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	rows := []*model.Transaction{
		mkTxn(t, db, uid, acct1, merchant("Reanalysis Shop"), withDescription("REANALYSIS ONE"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-11)
		}),
		mkTxn(t, db, uid, acct2, merchant("Reanalysis Shop"), withDescription("Reanalysis two"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-12)
			r.Pending = true
		}),
		mkTxn(t, db, uid, acct1, merchant("REANALYSIS SHOP"), withDescription("Reanalysis refund"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(13)
		}),
	}
	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil {
		t.Fatalf("start re-analysis: %+v err=%v", start, err)
	}
	since := start.ReanalyzeSince
	key := start.AnalysisKey
	last := start
	for last.PendingPatterns > 0 {
		step, stepErr := svc.Organize(ctx, uid, true, service.PatternRequest{
			Reanalyze: true, Since: since, Analyze: true, AnalysisKey: key,
		})
		if stepErr != nil {
			t.Fatalf("analyze re-analysis: %+v err=%v", step, stepErr)
		}
		key = step.AnalysisKey
		last = step
	}
	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil || len(preview.Groups) != 1 {
		t.Fatalf("re-analysis preview groups: %+v err=%v", preview.Groups, err)
	}
	g := preview.Groups[0]
	if g.To != "Groceries" || g.Count != 3 || g.Unreviewed != 3 {
		t.Fatalf("re-analysis merged group wrong: %+v", g)
	}
	again, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil || len(again.Groups) != 1 || again.Groups[0].Key != g.Key {
		t.Fatalf("re-analysis preview key changed: first=%q again=%+v err=%v", g.Key, again.Groups, err)
	}
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Reanalyze: true, Since: since, Selected: []string{g.Key}})
	if err != nil || applied.Updated != 3 || applied.Recategorized != 3 || applied.MarkedReviewed != 3 {
		t.Fatalf("apply with re-analysis merged key: %+v err=%v", applied, err)
	}
	for _, row := range rows {
		got := repeatReload(t, db, uid, row.ID)
		if got.CategoryID == nil || *got.CategoryID != groceries || got.ReviewedAt == nil {
			t.Fatalf("row %d not updated in re-analysis apply: %+v", row.ID, got)
		}
	}
}

func TestOrganizeMergedSkippedMemberIsNotSelectedByDefault(t *testing.T) {
	ctx := t.Context()
	_, uid, acct1, _, db := newRuleApplySvc(t)
	usdID := testutil.LookupUSDAssetID(t, db)
	acct2 := reviewExtraAccount(t, db, uid, usdID, "Skipped checking")
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .93, Reason: "Synthetic skipped target."})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	rows := []*model.Transaction{
		mkTxn(t, db, uid, acct1, merchant("Ignored Shop"), withDescription("Ignored one"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-8)
		}),
		mkTxn(t, db, uid, acct2, merchant("Ignored Shop"), withDescription("Ignored two"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-9)
		}),
	}
	preview := reviewAnalyzeAll(t, svc, uid)
	if len(preview.Groups) != 1 {
		t.Fatalf("expected one merged group before dismissal, got %+v", preview.Groups)
	}
	if err := svc.DismissAllForTest(ctx, uid); err != nil {
		t.Fatalf("dismiss all: %v", err)
	}
	dismissed, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(dismissed.Groups) != 1 {
		t.Fatalf("dismissed merged preview: %+v err=%v", dismissed.Groups, err)
	}
	g := dismissed.Groups[0]
	if !g.Review || g.ChangesCategory != true {
		t.Fatalf("dismissed member must keep the merged group opt-in: %+v", g)
	}
	before := map[int64]string{}
	for _, row := range rows {
		got := repeatReload(t, db, uid, row.ID)
		before[row.ID] = fmt.Sprintf("%v/%v", valueInt64(got.CategoryID), valueStr(got.CategorizationMethod))
	}
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{})
	if err != nil || applied.Updated != 0 || applied.RunID != nil {
		t.Fatalf("default apply must not select dismissed merged group: %+v err=%v", applied, err)
	}
	for _, row := range rows {
		got := repeatReload(t, db, uid, row.ID)
		if now := fmt.Sprintf("%v/%v", valueInt64(got.CategoryID), valueStr(got.CategorizationMethod)); now != before[row.ID] {
			t.Fatalf("default apply changed dismissed row %d: %s -> %s", row.ID, before[row.ID], now)
		}
	}
}

func TestOrganizeMergedFromMixedClearsKeep(t *testing.T) {
	ctx := t.Context()
	t.Run("different FromID merges and clears CanKeep", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		usdID := testutil.LookupUSDAssetID(t, db)
		groceries := categorySlugID(t, db, "groceries")
		shopping := categorySlugID(t, db, "shopping")
		travel := categorySlugID(t, db, "travel")
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "travel", Confidence: .95, Reason: "Synthetic mixed original."})
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		for i, from := range []int64{groceries, shopping} {
			mkTxn(t, db, uid, acct, merchant("Mixed Origin"), withDescription(fmt.Sprintf("Mixed origin %d", i)), withPlaidDefaultCategory(from), func(r *model.Transaction) {
				r.AssetID = usdID
				r.Amount = decimal.NewFromInt(int64(-10 - i))
			})
		}
		preview := reviewAnalyzeAll(t, svc, uid)
		if len(preview.Groups) != 1 {
			t.Fatalf("different original categories should merge by result, got %+v", preview.Groups)
		}
		g := preview.Groups[0]
		if !g.FromMixed || g.CanKeep || g.To != "Travel" {
			t.Fatalf("from mixed group wrong: %+v", g)
		}
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{
			Selected: []string{g.Key}, Choices: map[string]int64{g.Key: travel},
		}); err != nil {
			t.Fatalf("apply mixed original group: %v", err)
		}
	})
	t.Run("same FromID keeps CanKeep", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		usdID := testutil.LookupUSDAssetID(t, db)
		groceries := categorySlugID(t, db, "groceries")
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "travel", Confidence: .95, Reason: "Synthetic shared original."})
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		for i := range 2 {
			mkTxn(t, db, uid, acct, merchant("Same Origin"), withDescription(fmt.Sprintf("Same origin %d", i)), withPlaidDefaultCategory(groceries), func(r *model.Transaction) {
				r.AssetID = usdID
				r.Amount = decimal.NewFromInt(int64(-10 - i))
			})
		}
		preview := reviewAnalyzeAll(t, svc, uid)
		if len(preview.Groups) != 1 {
			t.Fatalf("same original category should merge, got %+v", preview.Groups)
		}
		g := preview.Groups[0]
		if g.FromMixed || !g.CanKeep {
			t.Fatalf("same original group should keep Keep: %+v", g)
		}
	})
}

func TestOrganizeExcludedTransactionsUnchanged(t *testing.T) {
	ctx := t.Context()
	_, uid, acct1, _, db := newRuleApplySvc(t)
	usdID := testutil.LookupUSDAssetID(t, db)
	acct2 := reviewExtraAccount(t, db, uid, usdID, "Excluded checking")
	groceries := categorySlugID(t, db, "groceries")
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .93, Reason: "Synthetic exclusion target."})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	rows := []*model.Transaction{
		mkTxn(t, db, uid, acct1, merchant("Excluded Shop"), withDescription("Excluded one"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-10)
		}),
		mkTxn(t, db, uid, acct2, merchant("Excluded Shop"), withDescription("Excluded two"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(-11)
			r.Pending = true
		}),
		mkTxn(t, db, uid, acct1, merchant("Excluded Shop"), withDescription("Excluded three"), func(r *model.Transaction) {
			r.AssetID = usdID
			r.Amount = decimal.NewFromInt(12)
		}),
	}
	preview := reviewAnalyzeAll(t, svc, uid)
	if len(preview.Groups) != 1 || len(preview.Groups[0].Transactions) != 3 {
		t.Fatalf("expected one merged group with three transactions, got %+v", preview.Groups)
	}
	key := preview.Groups[0].Key
	var selection *service.OrganizeSelectionError
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{
		Selected: []string{key}, Excluded: []int64{999_999_999},
	}); !errors.As(err, &selection) {
		t.Fatalf("excluded id outside selected groups: got %v, want OrganizeSelectionError", err)
	}
	excludedID := rows[1].ID
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{
		Selected: []string{key}, Excluded: []int64{excludedID},
	})
	if err != nil || applied.Updated != 2 || applied.Recategorized != 2 || applied.MarkedReviewed != 2 || applied.RunID == nil {
		t.Fatalf("apply with one excluded row: %+v err=%v", applied, err)
	}
	excluded := repeatReload(t, db, uid, excludedID)
	if excluded.CategoryID != nil || excluded.CategorizationMethod != nil || excluded.ReviewedAt != nil {
		t.Fatalf("excluded row changed: %+v", excluded)
	}
	for _, row := range []*model.Transaction{rows[0], rows[2]} {
		got := repeatReload(t, db, uid, row.ID)
		if got.CategoryID == nil || *got.CategoryID != groceries || got.ReviewedAt == nil {
			t.Fatalf("non-excluded row %d not updated: %+v", row.ID, got)
		}
	}
}
