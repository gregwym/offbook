package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func newCardImportSvc(t *testing.T, accountType string) (*service.TransactionService, int64, int64, *gorm.DB) {
	t.Helper()
	svc, uid, _, g := newImportSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	acct := &model.Account{
		UserID:              uid,
		Name:                "card-credit-" + time.Now().Format("150405.000000000"),
		InstitutionSlug:     "fixture",
		AccountType:         accountType,
		Currency:            "USD",
		PrimaryQuoteAssetID: usd,
		IsActive:            true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed %s account: %v", accountType, err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Account{}, acct.ID) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.Transaction{}) })
	t.Cleanup(func() {
		g.Where("account_id = ?", acct.ID).Delete(&model.Position{})
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.IngestionJob{})
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&service.ActivityEvidence{})
	})
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.IngestionJob{})
		g.Unscoped().Where("user_id = ?", uid).Delete(&service.ActivityEvidence{})
	})
	svc.WithRuleRepo(repository.NewCategorizationRuleRepository(g)).WithStatementPositions(g, repository.NewAssetRepository(g))
	return svc, uid, acct.ID, g
}

func rowCredit(t *testing.T, res *service.ImportResult, line int) service.ImportRowResult {
	t.Helper()
	for _, r := range res.Rows {
		if r.Line == line {
			return r
		}
	}
	t.Fatalf("row line %d not in %+v", line, res.Rows)
	return service.ImportRowResult{}
}

func categoryIDBySlug(t *testing.T, g *gorm.DB, slug string) int64 {
	t.Helper()
	return categorySlugID(t, g, slug)
}

func TestCardCredit_OriginalSamplePreviewCommitUndo(t *testing.T) {
	svc, uid, acct, g := newCardImportSvc(t, "credit_card")
	ctx := context.Background()
	shopping := categoryIDBySlug(t, g, "shopping")
	transfer := categoryIDBySlug(t, g, "transfer")
	csv := "Date,Description,Amount\n2026-05-15,Coffee,-4.50\n2026-05-15,Shop refund,20\n2026-05-15,Payment received,500\n"
	doc := csvDoc("card.csv", csv)
	ext := mustExtract(t, csv)

	preview, err := svc.ImportDocument(ctx, uid, acct, doc, ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.NewCount != 3 || preview.InsertedCount != 0 || preview.RowSum != "515.5" {
		t.Fatalf("preview = %+v", preview)
	}
	if n := liveTxnCount(t, g, acct); n != 0 {
		t.Fatalf("preview wrote %d rows", n)
	}
	coffee, refund, payment := rowCredit(t, preview, 2), rowCredit(t, preview, 3), rowCredit(t, preview, 4)
	if coffee.CardCredit != nil {
		t.Fatalf("purchase got credit treatment: %+v", coffee.CardCredit)
	}
	if refund.CardCredit == nil || refund.CardCredit.Nature != "refund" || refund.CardCredit.Treatment != "needs_category" || !refund.CardCredit.NeedsCategory || refund.CardCredit.CategoryID != nil {
		t.Fatalf("refund preview = %+v", refund.CardCredit)
	}
	if payment.CardCredit == nil || payment.CardCredit.Nature != "repayment" || payment.CardCredit.Treatment != "transfer" || payment.CategoryID == nil || *payment.CategoryID != transfer || payment.CardCredit.NeedsCategory {
		t.Fatalf("payment preview = %+v / %+v", payment.CategoryID, payment.CardCredit)
	}

	// A clear refund without a reliable category cannot silently become income.
	if _, err := svc.Reviewing(service.ImportReview{Version: preview.Version}).ImportDocumentWithChoices(ctx, uid, acct, doc, mustExtract(t, csv), true, nil); !errors.Is(err, service.ErrImportCategoryRequired) {
		t.Fatalf("commit without refund category err = %v, want ErrImportCategoryRequired", err)
	}
	if n := liveTxnCount(t, g, acct); n != 0 {
		t.Fatalf("refused commit wrote %d rows", n)
	}

	// Preview and commit use the same request-only selection.
	sel := map[string]int64{refund.CardCredit.RowKey: shopping}
	selectedPreview, err := svc.ImportDocumentWithChoices(ctx, uid, acct, doc, mustExtract(t, csv), false, sel)
	if err != nil {
		t.Fatalf("selected preview: %v", err)
	}
	selectedRefund := rowCredit(t, selectedPreview, 3)
	if selectedRefund.CardCredit == nil || selectedRefund.CardCredit.Treatment != "refund" || selectedRefund.CardCredit.NeedsCategory || selectedRefund.CategoryID == nil || *selectedRefund.CategoryID != shopping || selectedRefund.CategorySlug != "shopping" {
		t.Fatalf("selected refund preview = %+v / %+v", selectedRefund.CategoryID, selectedRefund.CardCredit)
	}
	if n := liveTxnCount(t, g, acct); n != 0 {
		t.Fatalf("selected preview wrote %d rows", n)
	}

	committed, err := svc.Reviewing(service.ImportReview{Version: selectedPreview.Version}).ImportDocumentWithChoices(ctx, uid, acct, doc, mustExtract(t, csv), true, sel)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if committed.InsertedCount != 3 {
		t.Fatalf("committed inserted = %d, want 3", committed.InsertedCount)
	}
	var rows []model.Transaction
	if err := g.Where("account_id = ? AND kind = ?", acct, model.KindFlow).Order("id").Find(&rows).Error; err != nil || len(rows) != 3 {
		t.Fatalf("stored rows = %d err=%v", len(rows), err)
	}
	byDesc := map[string]model.Transaction{}
	for _, r := range rows {
		byDesc[*r.Description] = r
	}
	if got := byDesc["Coffee"]; !got.Amount.Equal(decimal.RequireFromString("-4.50")) || got.CategoryID != nil {
		t.Fatalf("coffee = %+v", got)
	}
	if got := byDesc["Shop refund"]; !got.Amount.Equal(decimal.RequireFromString("20")) || got.CategoryID == nil || *got.CategoryID != shopping || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" {
		t.Fatalf("refund = %+v", got)
	}
	if got := byDesc["Payment received"]; !got.Amount.Equal(decimal.RequireFromString("500")) || got.CategoryID == nil || *got.CategoryID != transfer || got.TransferPairID != nil || got.IsTransfer {
		t.Fatalf("payment = %+v", got)
	}

	// Re-upload: every row is a duplicate, so no refund category is requested
	// and nothing is inserted.
	repeat, err := svc.ImportDocument(ctx, uid, acct, doc, mustExtract(t, csv), false)
	if err != nil || repeat.DuplicateCount != 3 || repeat.NewCount != 0 {
		t.Fatalf("repeat preview = %+v err=%v", repeat, err)
	}
	repeatCommitted, err := svc.Reviewing(service.ImportReview{Version: repeat.Version}).ImportDocument(ctx, uid, acct, doc, mustExtract(t, csv), true)
	if err != nil || repeatCommitted.InsertedCount != 0 || repeatCommitted.DuplicateCount != 3 {
		t.Fatalf("repeat commit = %+v err=%v", repeatCommitted, err)
	}
	if n := liveTxnCount(t, g, acct); n != 3 {
		t.Fatalf("repeat added rows: %d", n)
	}

	// Undo removes the first import's rows and restores the empty card.
	_ = committed
	uPreview, err := svc.Reviewing(service.ImportReview{Preview: true}).UndoImport(ctx, uid, acct, *committed.JobID)
	if err != nil {
		t.Fatalf("undo preview: %v", err)
	}
	entry, err := svc.Reviewing(service.ImportReview{Version: uPreview.Version}).UndoImport(ctx, uid, acct, *committed.JobID)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if entry.RowsUndone != 3 {
		t.Fatalf("undo rows = %d, want 3", entry.RowsUndone)
	}
	if n := liveTxnCount(t, g, acct); n != 0 {
		t.Fatalf("undo left %d rows", n)
	}
}

func TestCardCredit_ChoiceIdentityAndRefundMissingCategory(t *testing.T) {
	svc, uid, acct, g := newCardImportSvc(t, "credit_card")
	ctx := context.Background()
	shopping := categoryIDBySlug(t, g, "shopping")
	groceries := categoryIDBySlug(t, g, "groceries")
	csv := "Date,Description,Amount\n2026-05-15,Shop refund,20\n2026-05-15,Shop refund,20\n2026-05-16,Merchant refund,30\n"
	doc := csvDoc("refunds.csv", csv)
	ext := mustExtract(t, csv)
	preview, err := svc.ImportDocument(ctx, uid, acct, doc, ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.NewCount != 3 {
		t.Fatalf("new = %d, want 3 (identical same-day rows survive)", preview.NewCount)
	}
	keys := map[string]bool{}
	for _, r := range preview.Rows {
		if r.CardCredit == nil || !r.CardCredit.NeedsCategory || r.CardCredit.RowKey == "" {
			t.Fatalf("row %d missing refund selection info: %+v", r.Line, r.CardCredit)
		}
		keys[r.CardCredit.RowKey] = true
	}
	if len(keys) != 3 {
		t.Fatalf("row keys are not distinct: %v", keys)
	}
	// Select categories on only two rows: the third blocks commit and nothing
	// from the request is written.
	partial := map[string]int64{
		preview.Rows[0].CardCredit.RowKey: shopping,
		preview.Rows[1].CardCredit.RowKey: groceries,
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: preview.Version}).ImportDocumentWithChoices(ctx, uid, acct, doc, ext, true, partial); !errors.Is(err, service.ErrImportCategoryRequired) {
		t.Fatalf("partial commit err = %v, want ErrImportCategoryRequired", err)
	}
	if n := liveTxnCount(t, g, acct); n != 0 {
		t.Fatalf("partial commit wrote %d rows", n)
	}
	// Same page and same line-number lookups do not collapse rows; each key
	// maps to its own row's chosen category.
	all := map[string]int64{preview.Rows[2].CardCredit.RowKey: groceries}
	for k, v := range partial {
		all[k] = v
	}
	committed, err := svc.Reviewing(service.ImportReview{Version: preview.Version}).ImportDocumentWithChoices(ctx, uid, acct, doc, ext, true, all)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	_ = committed
	var rows []model.Transaction
	if err := g.Where("account_id = ? AND kind = ?", acct, model.KindFlow).Order("id").Find(&rows).Error; err != nil || len(rows) != 3 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	var categories []int64
	for _, r := range rows {
		if r.CategoryID == nil {
			t.Fatalf("row missing chosen category: %+v", r)
		}
		categories = append(categories, *r.CategoryID)
	}
	if !slices.Equal(categories, []int64{shopping, groceries, groceries}) {
		t.Fatalf("categories = %v, want [shopping groceries groceries]", categories)
	}
}

func TestCardCredit_RulesHistoryAndOverridePriority(t *testing.T) {
	svc, uid, acct, g := newCardImportSvc(t, "credit_card")
	ctx := context.Background()
	shopping := categoryIDBySlug(t, g, "shopping")
	groceries := categoryIDBySlug(t, g, "groceries")
	income := categoryIDBySlug(t, g, "income")
	dining := categoryIDBySlug(t, g, "food-and-dining")

	// A prior manual card credit for the same merchant+direction must remain
	// the fallback history when no rule or explicit choice wins.
	mkTxn(t, g, uid, acct, withDescription("Mystery credit"), withManualCategory(shopping), func(tx *model.Transaction) { tx.Amount = decimal.NewFromInt(12) })
	// A prior purchase of the same merchant and amount is not a rule.
	mkTxn(t, g, uid, acct, withDescription("Coffee"), withManualCategory(dining), func(tx *model.Transaction) { tx.Amount = decimal.RequireFromString("-4.50") })

	ruleIncome := model.CategorizationRule{UserID: uid, Pattern: "Payment received", MatchType: "contains", CategoryID: &income, AddTags: model.Tags{"rule-pay"}, IsActive: true}
	ruleRefund := model.CategorizationRule{UserID: uid, Pattern: "Shop refund", MatchType: "contains", CategoryID: &groceries, AddTags: model.Tags{"rule-refund"}, IsActive: true}
	for _, r := range []*model.CategorizationRule{&ruleIncome, &ruleRefund} {
		if err := g.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}

	csv := "Date,Description,Amount\n2026-05-15,Payment received,500\n2026-05-15,Shop refund,20\n2026-05-15,Mystery credit,10\n2026-05-15,Coffee refund,4.50\n"
	doc := csvDoc("rules.csv", csv)
	ext := mustExtract(t, csv)
	preview, err := svc.ImportDocument(ctx, uid, acct, doc, ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	pay, refund, mystery, coffeeRefund := rowCredit(t, preview, 2), rowCredit(t, preview, 3), rowCredit(t, preview, 4), rowCredit(t, preview, 5)
	if pay.CardCredit == nil || pay.CardCredit.Source != "rule" || pay.CardCredit.Treatment != "income" || pay.CategoryID == nil || *pay.CategoryID != income {
		t.Fatalf("rule payment = %+v / %+v", pay.CategoryID, pay.CardCredit)
	}
	if refund.CardCredit == nil || refund.CardCredit.Source != "rule" || refund.CardCredit.Treatment != "refund" || refund.CategoryID == nil || *refund.CategoryID != groceries || refund.CardCredit.NeedsCategory {
		t.Fatalf("rule refund = %+v / %+v", refund.CategoryID, refund.CardCredit)
	}
	if mystery.CardCredit == nil || mystery.CardCredit.Source != "history" || mystery.CategoryID == nil || *mystery.CategoryID != shopping || mystery.CardCredit.Treatment != "refund" {
		t.Fatalf("history credit = %+v / %+v", mystery.CategoryID, mystery.CardCredit)
	}
	if coffeeRefund.CardCredit == nil || coffeeRefund.CardCredit.Nature != "refund" || !coffeeRefund.CardCredit.NeedsCategory || coffeeRefund.CardCredit.Source != "none" {
		t.Fatalf("same-merchant history should not decide a refund category: %+v", coffeeRefund.CardCredit)
	}

	// Explicit choices override a rule category while the rule's other actions
	// (its tag) remain, and the choice is not overwritten by Organizer after posting.
	choices := map[string]int64{
		pay.CardCredit.RowKey:          shopping,
		refund.CardCredit.RowKey:       shopping,
		coffeeRefund.CardCredit.RowKey: dining,
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: preview.Version}).ImportDocumentWithChoices(ctx, uid, acct, doc, ext, true, choices); err != nil {
		t.Fatalf("commit: %v", err)
	}
	var rows []model.Transaction
	if err := g.Where("account_id = ? AND kind = ? AND import_job_id IS NOT NULL AND description IN ?", acct, model.KindFlow, []string{"Payment received", "Shop refund", "Mystery credit", "Coffee refund"}).Order("id").Find(&rows).Error; err != nil || len(rows) != 4 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	byDesc := map[string]model.Transaction{}
	for _, r := range rows {
		byDesc[*r.Description] = r
	}
	if got := byDesc["Payment received"]; got.CategoryID == nil || *got.CategoryID != shopping || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" || got.CategorizationRuleID != nil || !slices.Contains(got.Tags, "rule-pay") {
		t.Fatalf("payment stored = %+v tags=%v", got, got.Tags)
	}
	if got := byDesc["Shop refund"]; got.CategoryID == nil || *got.CategoryID != shopping || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" || got.CategorizationRuleID != nil || !slices.Contains(got.Tags, "rule-refund") {
		t.Fatalf("refund stored = %+v tags=%v", got, got.Tags)
	}
	if got := byDesc["Mystery credit"]; got.CategoryID == nil || *got.CategoryID != shopping || got.CategorizationMethod == nil || *got.CategorizationMethod != "history" {
		t.Fatalf("history stored = %+v", got)
	}
	if got := byDesc["Coffee refund"]; got.CategoryID == nil || *got.CategoryID != dining || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" {
		t.Fatalf("selected refund stored = %+v", got)
	}
}

func TestCardCredit_AmbiguousCreditsAndNonCardUnaffected(t *testing.T) {
	svc, uid, acct, g := newCardImportSvc(t, "credit_card")
	ctx := context.Background()
	shopping := categoryIDBySlug(t, g, "shopping")
	csv := "Date,Description,Amount\n2026-05-15,Tax refund,15\n2026-05-15,Cashback,5\n2026-05-15,Rewards,6\n2026-05-15,Statement credit,7\n2026-05-15,Adjustment,8\n2026-05-15,Payment,9\n2026-05-15,Thank you,10\n2026-05-15,Salary,100\n"
	doc := csvDoc("ambiguous.csv", csv)
	ext := mustExtract(t, csv)
	preview, err := svc.ImportDocument(ctx, uid, acct, doc, ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.NewCount != 8 {
		t.Fatalf("new = %d", preview.NewCount)
	}
	wantNature := map[int]string{2: "tax_refund", 3: "cashback", 4: "rewards", 5: "statement_credit", 6: "ambiguous", 7: "ambiguous", 8: "ambiguous", 9: "ambiguous"}
	for line, nature := range wantNature {
		row := rowCredit(t, preview, line)
		if row.CardCredit == nil || row.CardCredit.Nature != nature || row.CardCredit.Treatment != "income" || row.CardCredit.NeedsCategory || row.CategoryID != nil || row.CardCredit.RowKey == "" {
			t.Errorf("row %d (%s) = %+v / %+v", line, row.Description, row.CardCredit, row.CategoryID)
		}
	}
	// Committing without selections works and leaves every ambiguous credit
	// uncategorized, so it follows the existing income treatment.
	if _, err := svc.Reviewing(service.ImportReview{Version: preview.Version}).ImportDocument(ctx, uid, acct, doc, ext, true); err != nil {
		t.Fatalf("commit ambiguous: %v", err)
	}
	var stored int64
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND category_id IS NOT NULL", acct, model.KindFlow).Count(&stored).Error; err != nil || stored != 0 {
		t.Fatalf("ambiguous rows got categories: %d err=%v", stored, err)
	}
	// Correcting one credit is possible both in preview and on commit.
	one := "Date,Description,Amount\n2026-05-16,Cashback,25\n"
	oneDoc := csvDoc("cashback.csv", one)
	onePrev, err := svc.ImportDocumentWithChoices(ctx, uid, acct, oneDoc, mustExtract(t, one), false, map[string]int64{})
	if err != nil {
		t.Fatalf("one preview: %v", err)
	}
	key := rowCredit(t, onePrev, 2).CardCredit.RowKey
	sel := map[string]int64{key: shopping}
	if _, err := svc.Reviewing(service.ImportReview{Version: onePrev.Version}).ImportDocumentWithChoices(ctx, uid, acct, oneDoc, mustExtract(t, one), true, sel); err != nil {
		t.Fatalf("override cashback commit: %v", err)
	}
	var cashback model.Transaction
	if err := g.Where("account_id = ? AND description = ? AND amount = 25", acct, "Cashback").First(&cashback).Error; err != nil || cashback.CategoryID == nil || *cashback.CategoryID != shopping {
		t.Fatalf("cashback stored = %+v err=%v", cashback, err)
	}

	// Same rows on checking and on a loan account are not card credits and
	// keep the existing behavior.
	for _, kind := range []string{"checking", "loan"} {
		t.Run(kind, func(t *testing.T) {
			otherSvc, otherUID, otherAcct, otherG := newCardImportSvc(t, kind)
			plain := "Date,Description,Amount\n2026-05-15,Payment received,500\n2026-05-15,Shop refund,20\n"
			p, err := otherSvc.ImportDocument(ctx, otherUID, otherAcct, csvDoc("plain.csv", plain), mustExtract(t, plain), false)
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			for _, row := range p.Rows {
				if row.CardCredit != nil || row.CategoryID != nil || row.CategorySlug != "" {
					t.Fatalf("%s row got card treatment: %+v / %+v", kind, row, row.CardCredit)
				}
			}
			if _, err := otherSvc.Reviewing(service.ImportReview{Version: p.Version}).ImportDocument(ctx, otherUID, otherAcct, csvDoc("plain.csv", plain), mustExtract(t, plain), true); err != nil {
				t.Fatalf("commit: %v", err)
			}
			var uncategorized int64
			if err := otherG.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND category_id IS NULL", otherAcct, model.KindFlow).Count(&uncategorized).Error; err != nil || uncategorized != 2 {
				t.Fatalf("%s categories changed: uncategorized=%d err=%v", kind, uncategorized, err)
			}
		})
	}
}

func TestCardCredit_StaleBadScopeRejectedWithoutWrites(t *testing.T) {
	svc, uid, acct, g := newCardImportSvc(t, "credit_card")
	ctx := context.Background()
	shopping := categoryIDBySlug(t, g, "shopping")
	csvA := "Date,Description,Amount\n2026-05-15,Shop refund,20\n"
	docA := csvDoc("a.csv", csvA)
	prevA, err := svc.ImportDocument(ctx, uid, acct, docA, mustExtract(t, csvA), false)
	if err != nil {
		t.Fatalf("preview A: %v", err)
	}
	keyA := rowCredit(t, prevA, 2).CardCredit.RowKey

	// Stale version on commit.
	if _, err := svc.Reviewing(service.ImportReview{Version: "stale"}).ImportDocumentWithChoices(ctx, uid, acct, docA, mustExtract(t, csvA), true, map[string]int64{keyA: shopping}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("stale version err = %v, want ErrDifferenceChanged", err)
	}
	// Key from a different amount in the same line position.
	csvB := "Date,Description,Amount\n2026-05-15,Shop refund,21\n"
	if _, err := svc.Reviewing(service.ImportReview{Version: prevA.Version}).ImportDocumentWithChoices(ctx, uid, acct, csvDoc("b.csv", csvB), mustExtract(t, csvB), true, map[string]int64{keyA: shopping}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("mismatched row key err = %v, want ErrDifferenceChanged", err)
	}
	// Unknown key.
	if _, err := svc.ImportDocumentWithChoices(ctx, uid, acct, docA, mustExtract(t, csvA), false, map[string]int64{"unknown-row-key": shopping}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("unknown key preview err = %v, want ErrDifferenceChanged", err)
	}
	// A deleted category is not selectable even if the id exists.
	foreignUser := seedTestUser(t, g)
	foreignCat := &model.Category{UserID: &foreignUser, Name: "Foreign", Slug: "foreign-" + time.Now().Format("150405.000000000")}
	if err := g.Create(foreignCat).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Delete(foreignCat).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: prevA.Version}).ImportDocumentWithChoices(ctx, uid, acct, docA, mustExtract(t, csvA), true, map[string]int64{keyA: foreignCat.ID}); !errors.Is(err, service.ErrInvalidCategory) {
		t.Fatalf("deleted category err = %v, want ErrInvalidCategory", err)
	}
	// Nonexistent category id.
	if _, err := svc.ImportDocumentWithChoices(ctx, uid, acct, docA, mustExtract(t, csvA), false, map[string]int64{keyA: -1}); !errors.Is(err, service.ErrInvalidCategory) {
		t.Fatalf("negative category err = %v, want ErrInvalidCategory", err)
	}
	if n := liveTxnCount(t, g, acct); n != 0 {
		t.Fatalf("rejected requests wrote %d rows", n)
	}
	// A selection key on a duplicate row is not a new-row selection.
	if _, err := svc.Reviewing(service.ImportReview{Version: prevA.Version}).ImportDocumentWithChoices(ctx, uid, acct, docA, mustExtract(t, csvA), true, map[string]int64{keyA: shopping}); err != nil {
		t.Fatalf("valid commit: %v", err)
	}
	repeat, err := svc.ImportDocument(ctx, uid, acct, docA, mustExtract(t, csvA), false)
	if err != nil {
		t.Fatalf("repeat preview: %v", err)
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: repeat.Version}).ImportDocumentWithChoices(ctx, uid, acct, docA, mustExtract(t, csvA), true, map[string]int64{keyA: shopping}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("duplicate row selection err = %v, want ErrDifferenceChanged", err)
	}
	if n := liveTxnCount(t, g, acct); n != 1 {
		t.Fatalf("duplicate row selection wrote a row: %d", n)
	}
}

func TestCardCreditJob_TwoPathsSamePageLineResumeReceiptAndConstraints(t *testing.T) {
	t.Run("staged_job_and_same_page_line", func(t *testing.T) {
		svc, uid, acct, g := newCardImportSvc(t, "credit_card")
		ctx := context.Background()
		shopping := categoryIDBySlug(t, g, "shopping")
		transfer := categoryIDBySlug(t, g, "transfer")
		now := time.Now()
		// Row identity includes both page and line: the same line number on
		// another page gets a different key even with identical text.
		sameLineA := ingestion.NewRow(1, "2026-05-15", "20", "Shop refund", 1)
		sameLineA.Page = 1
		sameLineB := ingestion.NewRow(1, "2026-05-15", "20", "Shop refund", 1)
		sameLineB.Page = 2
		idFx := &fakeExtractor{ext: &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{sameLineA, sameLineB}}}
		idPreview, err := svc.ExtractAndStage(ctx, uid, acct, ingestion.Document{Filename: "ids.pdf", MIME: "application/pdf", Data: []byte("%PDF-ids")}, idFx, &now)
		if err != nil {
			t.Fatalf("stage identity preview: %v", err)
		}
		if idPreview.JobID != nil {
			if _, err := svc.DiscardImportJob(ctx, uid, *idPreview.JobID); err != nil {
				t.Fatalf("discard identity preview: %v", err)
			}
		}
		if len(idPreview.Rows) != 2 || idPreview.Rows[0].CardCredit == nil || idPreview.Rows[1].CardCredit == nil || idPreview.Rows[0].CardCredit.RowKey == idPreview.Rows[1].CardCredit.RowKey {
			t.Fatalf("page/line identity collision: %+v / %+v", idPreview.Rows[0].CardCredit, idPreview.Rows[1].CardCredit)
		}
		r1 := ingestion.NewRow(1, "2026-05-15", "20", "Shop refund", 1)
		r1.Page = 1
		r2 := ingestion.NewRow(2, "2026-05-16", "25", "Shop refund", 1)
		r2.Page = 1
		r3 := ingestion.NewRow(3, "2026-05-17", "500", "Payment received", 1)
		r3.Page = 2
		fx := &fakeExtractor{ext: &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{r1, r2, r3}}}
		preview, err := svc.ExtractAndStage(ctx, uid, acct, pdfDoc(), fx, &now)
		if err != nil {
			t.Fatalf("stage: %v", err)
		}
		if preview.JobID == nil || preview.NewCount != 3 {
			t.Fatalf("staged preview = %+v", preview)
		}
		page1, page2 := preview.Rows[0], preview.Rows[1]
		if page1.CardCredit == nil || page2.CardCredit == nil || page1.CardCredit.RowKey == page2.CardCredit.RowKey {
			t.Fatalf("same page rows collided: %+v / %+v", page1.CardCredit, page2.CardCredit)
		}
		if page1.CardCredit.NeedsCategory != true || page2.CardCredit.NeedsCategory != true {
			t.Fatalf("refunds should need categories: %+v / %+v", page1.CardCredit, page2.CardCredit)
		}
		choices := map[string]int64{
			page1.CardCredit.RowKey: shopping,
			page2.CardCredit.RowKey: shopping,
		}

		// Resume preview recomputes from staged rows without calling the model
		// and without carrying the request-only choices in storage.
		resumed, err := svc.GetImportJob(ctx, uid, *preview.JobID)
		if err != nil || resumed.Preview == nil || resumed.Preview.NewCount != 3 {
			t.Fatalf("resume preview = %+v err=%v", resumed, err)
		}
		for _, r := range resumed.Preview.Rows {
			if r.CardCredit != nil && r.CardCredit.Selected {
				t.Fatalf("resume preview carried a request-only selection: %+v", r.CardCredit)
			}
		}
		if fx.calls != 1 {
			t.Fatalf("extractor calls = %d, want 1", fx.calls)
		}

		// Preview-with-choices through the same CommitJob endpoint returns the
		// selected treatment without writing or changing the stored extraction.
		selected, err := svc.Reviewing(service.ImportReview{Preview: true, Version: preview.Version}).CommitJobWithChoices(ctx, uid, *preview.JobID, choices)
		if err != nil {
			t.Fatalf("selected preview: %v", err)
		}
		for _, r := range selected.Rows {
			if r.Description == "Shop refund" && (r.CardCredit == nil || r.CardCredit.Treatment != "refund" || r.CategoryID == nil || *r.CategoryID != shopping) {
				t.Fatalf("selected preview row = %+v / %+v", r.CardCredit, r.CategoryID)
			}
			if r.Description == "Payment received" && (r.CategoryID == nil || *r.CategoryID != transfer) {
				t.Fatalf("payment preview row = %+v", r.CategoryID)
			}
		}

		// Version and low-confidence acknowledgement constraints still apply
		// with choices present.
		if _, err := svc.Reviewing(service.ImportReview{Version: "stale"}).CommitJobWithChoices(ctx, uid, *preview.JobID, choices); !errors.Is(err, service.ErrDifferenceChanged) {
			t.Fatalf("stale version err = %v, want ErrDifferenceChanged", err)
		}
		if _, err := svc.Reviewing(service.ImportReview{}).CommitJobWithChoices(ctx, uid, *preview.JobID, choices); !errors.Is(err, service.ErrDifferenceChanged) {
			t.Fatalf("missing version err = %v, want ErrDifferenceChanged", err)
		}
		if n := liveTxnCount(t, g, acct); n != 0 {
			t.Fatalf("failed commit wrote %d rows", n)
		}

		committed, err := svc.Reviewing(service.ImportReview{Version: preview.Version}).CommitJobWithChoices(ctx, uid, *preview.JobID, choices)
		if err != nil {
			t.Fatalf("commit: %v", err)
		}
		if committed.InsertedCount != 3 {
			t.Fatalf("inserted = %d", committed.InsertedCount)
		}
		if fx.calls != 1 {
			t.Fatalf("extractor called again on commit: %d", fx.calls)
		}
		var job model.IngestionJob
		if err := g.First(&job, *preview.JobID).Error; err != nil {
			t.Fatal(err)
		}
		if !json.Valid(job.Extraction) || !json.Valid(job.Reconciliation) {
			t.Fatal("stored job JSON is invalid")
		}
		for _, blob := range []string{string(job.Extraction), string(job.Reconciliation)} {
			if strings.Contains(blob, "row_key") || strings.Contains(blob, "row_categories") || strings.Contains(blob, "selected") {
				t.Fatalf("request-only choice leaked into storage: %s", blob)
			}
		}
		// An old-style receipt (no card-credit or choice fields) still
		// unmarshals and keeps its version for history/undo compatibility.
		var legacy service.ImportReceipt
		if err := json.Unmarshal([]byte(`{"version":"legacy","review":{"version":"legacy"}}`), &legacy); err != nil {
			t.Fatalf("legacy receipt: %v", err)
		}
		if legacy.Version != "legacy" || legacy.Review.Version != "legacy" {
			t.Fatalf("legacy receipt = %+v", legacy)
		}
		var rows []model.Transaction
		if err := g.Where("account_id = ? AND kind = ?", acct, model.KindFlow).Order("transaction_date").Find(&rows).Error; err != nil || len(rows) != 3 {
			t.Fatalf("rows = %d err=%v", len(rows), err)
		}
		if rows[0].CategoryID == nil || *rows[0].CategoryID != shopping || rows[1].CategoryID == nil || *rows[1].CategoryID != shopping {
			t.Fatalf("page-scoped refund categories = %+v %+v", rows[0].CategoryID, rows[1].CategoryID)
		}
		if rows[2].CategoryID == nil || *rows[2].CategoryID != transfer {
			t.Fatalf("payment category = %+v", rows[2].CategoryID)
		}
	})

	t.Run("ack_required_and_csv_path", func(t *testing.T) {
		svc, uid, acct, g := newCardImportSvc(t, "credit_card")
		ctx := context.Background()
		shopping := categoryIDBySlug(t, g, "shopping")
		row := ingestion.NewRow(1, "2026-05-15", "20", "Shop refund", 0.5)
		now := time.Now()
		fx := &fakeExtractor{ext: &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{row}}}
		preview, err := svc.ExtractAndStage(ctx, uid, acct, pdfDoc(), fx, &now)
		if err != nil {
			t.Fatalf("stage: %v", err)
		}
		if preview.ReviewCount != 1 {
			t.Fatalf("review_count = %d, want 1", preview.ReviewCount)
		}
		key := rowCredit(t, preview, 1).CardCredit.RowKey
		choices := map[string]int64{key: shopping}
		if _, err := svc.Reviewing(service.ImportReview{Version: preview.Version}).CommitJobWithChoices(ctx, uid, *preview.JobID, choices); !errors.Is(err, service.ErrImportAckRequired) {
			t.Fatalf("unacknowledged commit err = %v, want ErrImportAckRequired", err)
		}
		if n := liveTxnCount(t, g, acct); n != 0 {
			t.Fatalf("unacknowledged commit wrote %d rows", n)
		}
		if _, err := svc.Reviewing(service.ImportReview{Version: preview.Version, Reviewed: true}).CommitJobWithChoices(ctx, uid, *preview.JobID, choices); err != nil {
			t.Fatalf("acknowledged commit: %v", err)
		}

		// The CSV ImportDocument path uses the same choices and treatment.
		csv := "Date,Description,Amount\n2026-05-16,Shop refund,30\n2026-05-16,Payment received,400\n"
		doc := csvDoc("csv-path.csv", csv)
		ext := mustExtract(t, csv)
		api, err := svc.ImportDocument(ctx, uid, acct, doc, ext, false)
		if err != nil {
			t.Fatalf("csv preview: %v", err)
		}
		refundKey := rowCredit(t, api, 2).CardCredit.RowKey
		if _, err := svc.Reviewing(service.ImportReview{Version: api.Version}).ImportDocumentWithChoices(ctx, uid, acct, doc, ext, true, map[string]int64{refundKey: shopping}); err != nil {
			t.Fatalf("csv commit: %v", err)
		}
		var stored model.Transaction
		if err := g.Where("account_id = ? AND description = ?", acct, "Shop refund").Order("transaction_date desc").First(&stored).Error; err != nil || stored.CategoryID == nil || *stored.CategoryID != shopping {
			t.Fatalf("csv refund stored = %+v err=%v", stored, err)
		}
	})
}
