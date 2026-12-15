package service_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestOrganize_ImportAndRepeat(t *testing.T) {
	svc, uid, account, g := newImportSvc(t)
	ctx := context.Background()
	svc.WithRuleRepo(repository.NewCategorizationRuleRepository(g)).WithStatementPositions(g, repository.NewAssetRepository(g))
	groceries := categorySlugID(t, g, "groceries")
	dining := categorySlugID(t, g, "food-and-dining")
	for _, name := range []string{"Flower", "Tulip", "Market", "Market"} {
		mkTxn(t, g, uid, account, withDescription(name), withManualCategory(dining), func(row *model.Transaction) { row.Tags = model.Tags{"family"} })
	}
	mkTxn(t, g, uid, account, withDescription("Tulip"), withManualCategory(groceries))
	rule := model.CategorizationRule{UserID: uid, Pattern: "Flower", MatchType: "contains", CategoryID: &groceries, AddTags: model.Tags{"home"}, IsActive: true}
	if err := g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	// Legacy merchant-only answers cannot distinguish a purchase from a refund.
	for _, key := range []string{"MARKET", "COFFEE", "TULIP", "LOW"} {
		confidence := .8
		if key == "LOW" {
			confidence = .4
		}
		if err := repository.NewAICategorizationVerdictRepository(g).Upsert(ctx, &model.AICategorizationVerdict{UserID: uid, MerchantKey: key, CategoryID: groceries, Confidence: confidence, Provider: "fake"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Create(&model.UserSettings{UserID: uid, AutoCategorize: true}).Error; err != nil {
		t.Fatal(err)
	}
	csv := "Date,Description,Amount\n2026-05-16,Flower,-2\n2026-05-17,SQ *MARKET #22,-5\n2026-05-18,Coffee,-4\n2026-05-19,Tulip,-6\n2026-05-20,Low,-3\n"
	for i, want := range []int{5, 0} {
		res, err := svc.ImportDocument(ctx, uid, account, csvDoc("fixture.csv", csv), mustExtract(t, csv), true)
		if err != nil || res.InsertedCount != want || res.AdjustmentsWritten != 0 {
			t.Fatalf("import %d: %+v %v", i, res, err)
		}
	}
	var rows []model.Transaction
	if err := g.Where("account_id=? AND source='csv'", account).Order("transaction_date").Find(&rows).Error; err != nil || len(rows) != 5 {
		t.Fatalf("rows: %d %v", len(rows), err)
	}
	for i, want := range []struct {
		method   string
		category int64
		tags     []string
	}{
		{"rule", groceries, []string{"home"}}, {"history", dining, []string{"family"}}, {"", 0, nil}, {"", 0, nil}, {"", 0, nil},
	} {
		row := rows[i]
		if want.category == 0 {
			if row.ReviewedAt != nil || row.CategoryID != nil {
				t.Errorf("unresolved row %d: %+v", i, row)
			}
		} else if row.ReviewedAt == nil || row.CategoryID == nil || *row.CategoryID != want.category || row.CategorizationMethod == nil || *row.CategorizationMethod != want.method || !slices.Equal(row.Tags, want.tags) {
			t.Errorf("row %d: %+v", i, row)
		}
	}
}

func TestOrganize_ExistingCorrectRepeatUndo(t *testing.T) {
	svc, uid, acct, _, g := newRuleApplySvc(t)
	ctx := context.Background()
	svc.WithVerdictThreshold(.6)
	food := categorySlugID(t, g, "groceries")
	other := categorySlugID(t, g, "shopping")
	txs := repository.NewTransactionRepository(g)
	manual := mkTxn(t, g, uid, acct, withDescription("Mart"), withManualCategory(food))
	bank := func(row *model.Transaction) { row.Source = "plaid"; row.Tags = model.Tags{"Mine"} }
	wrong := mkTxn(t, g, uid, acct, bank, withDescription("Mart"), withPlaidDefaultCategory(other))
	split := mkTxn(t, g, uid, acct, bank, withDescription("Mart"), withPlaidDefaultCategory(other))
	if err := txs.ReplaceSplits(ctx, uid, split.ID, []model.TransactionSplit{{CategoryID: &food, Amount: decimal.NewFromInt(-4)}, {CategoryID: &other, Amount: decimal.NewFromInt(-6)}}); err != nil {
		t.Fatal(err)
	}
	rule := model.CategorizationRule{UserID: uid, CategoryID: &food, Pattern: "FARM", MatchType: "contains", IsActive: true, AddTags: model.Tags{"mine", "food"}, HideMatches: true, RenameMerchant: new("Renamed")}
	if err := g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	priorAI := mkTxn(t, g, uid, acct, bank, withDescription("Farm"), func(row *model.Transaction) {
		row.CategoryID = &other
		row.CategorizationMethod = new("ai")
		row.ReviewedAt = new(time.Now().UTC())
	})
	foreign := seedTestUser(t, g)
	foreignRow := mkTxn(t, g, foreign, seedAccount(t, g, foreign), bank, withDescription("Farm"), withPlaidDefaultCategory(other))
	t.Cleanup(func() { g.Unscoped().Delete(foreignRow) })
	read := func(tx *model.Transaction) *model.Transaction {
		row, err := txs.GetByID(ctx, tx.UserID, tx.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	before, err := txs.FoldQuantity(ctx, uid, acct, wrong.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, uid, "organize")
	// The owner's own category only has its review settled (#939).
	if err != nil || preview.Recategorized != 2 || preview.Tagged != 1 || preview.MarkedReviewed != 2 || preview.RunID != nil || *read(wrong).CategoryID != other {
		t.Fatalf("preview %+v %v", preview, err)
	}
	res, err := svc.Apply(ctx, uid, "organize")
	if err != nil || res.Updated != 3 || res.RunID == nil {
		t.Fatalf("commit %+v %v", res, err)
	}
	retry, err := svc.Apply(ctx, uid, "organize")
	if err != nil || retry.Updated != 0 {
		t.Fatalf("retry %+v %v", retry, err)
	}
	if v := read(wrong); *v.CategoryID != food || v.ReviewedAt == nil || !slices.Equal(v.Tags, model.Tags{"Mine"}) {
		t.Fatalf("bank: %+v", v)
	}
	if v := read(priorAI); *v.CategoryID != food || !slices.Equal(v.Tags, model.Tags{"Mine", "food"}) || v.HiddenAt != nil || v.MerchantName != nil {
		t.Fatalf("rule: %+v", v)
	}
	if v := read(split); *v.CategoryID != other || v.ReviewedAt != nil || len(v.Splits) != 2 {
		t.Fatalf("split: %+v", v)
	}
	if v := read(manual); *v.CategorizationMethod != "manual" || *v.CategoryID != food || v.ReviewedAt == nil || *read(foreignRow).CategoryID != other {
		t.Fatal("manual or foreign changed")
	}
	after, err := txs.FoldQuantity(ctx, uid, acct, wrong.AssetID)
	if err != nil || !before.Equal(after) || liveTxnCount(t, g, acct) != 4 {
		t.Fatalf("ledger before=%v after=%v err=%v", before, after, err)
	}
	undo, err := svc.UndoApply(ctx, uid, *res.RunID)
	if err != nil || *read(wrong).CategoryID != other || read(wrong).ReviewedAt != nil || len(read(priorAI).Tags) != 1 {
		t.Fatalf("undo %+v %v", undo, err)
	}
}

func TestOrganize_NoRuleAndOptOut(t *testing.T) {
	svc, uid, acct, _, g := newRuleApplySvc(t)
	svc.WithVerdictThreshold(.6)
	ctx := context.Background()
	food := categorySlugID(t, g, "groceries")
	other := categorySlugID(t, g, "shopping")
	mkTxn(t, g, uid, acct, withManualCategory(food), withDescription("Store"))
	foreign := seedTestUser(t, g)
	another := mkTxn(t, g, foreign, seedAccount(t, g, foreign), withManualCategory(other), withDescription("Store"))
	t.Cleanup(func() { g.Unscoped().Delete(another) })
	mkTxn(t, g, uid, acct, withDescription("Store"), withPlaidDefaultCategory(other))
	mkTxn(t, g, uid, acct, withDescription("Store"), func(t *model.Transaction) { t.Amount = decimal.NewFromInt(45) })
	mkTxn(t, g, uid, acct, withDescription("Cafe"))
	otherAcct := mkTxn(t, g, uid, seedAccount(t, g, uid), withDescription("Store"))
	t.Cleanup(func() { g.Unscoped().Delete(otherAcct) })
	if err := repository.NewAICategorizationVerdictRepository(g).Upsert(ctx, &model.AICategorizationVerdict{UserID: uid, MerchantKey: "CAFE", CategoryID: food, Confidence: .99, Provider: "fake"}); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Apply(ctx, uid, "organize")
	if err != nil || res.Updated != 2 || res.Recategorized != 1 || res.MarkedReviewed != 2 {
		t.Fatalf("no rules: %+v %v", res, err)
	}
}

func TestOrganize_DailyVerdictCannotOverwriteEdits(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	ctx := context.Background()
	txs := repository.NewTransactionRepository(g)
	row := mkTxn(t, g, uid, acct, merchant("Flower"))
	sourceFor(t, g, row, "bank", mediumBank)
	food := categorySlugID(t, g, "groceries")
	fake := &fakeCategorizer{respond: func(_ []categorization.Candidate) []categorization.Verdict {
		if err := g.Model(row).Updates(map[string]any{"category_id": food, "categorization_method": "manual", "tags": model.Tags{"keep"}}).Error; err != nil {
			t.Fatal(err)
		}
		return []categorization.Verdict{{Ref: 0, CategorySlug: "groceries", Confidence: .99}}
	}}
	budget := 1
	svc, _ := patternsForTest(t, g, uid, fake)
	if err := g.Model(row).Update("created_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	res, err := svc.Daily(ctx, uid, &budget)
	if err != nil || res.Updated != 0 || budget != 0 {
		t.Fatalf("pass: %+v %v", res, err)
	}
	got, err := txs.GetByID(ctx, uid, row.ID)
	if err != nil || got.CategoryID == nil || *got.CategoryID != food || !slices.Equal(got.Tags, model.Tags{"keep"}) {
		t.Fatalf("manual edit %+v %v", got, err)
	}
}

func TestOrganize_InboxGroupsBeforePagination(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	a := mkTxn(t, g, uid, acct, withDescription("Flower"))
	mkTxn(t, g, uid, acct, withDescription("Tulip"))
	b := mkTxn(t, g, uid, acct, withDescription("FLOWER"))
	rows, total, err := repository.NewTransactionRepository(g).List(context.Background(), uid, repository.TransactionFilter{Reviewed: new(false), GroupTrades: true, Limit: 2})
	if err != nil || total != 3 || len(rows) != 2 || rows[0].ID != b.ID || rows[1].ID != a.ID {
		t.Fatalf("inbox: %+v %d %v", rows, total, err)
	}
}

func TestOrganize_ManualClear(t *testing.T) {
	svc, uid, acct, cat, g := newRuleApplySvc(t)
	ctx := t.Context()
	repo := repository.NewTransactionRepository(g)
	edit := service.NewTransactionService(repo, repository.NewAccountRepository(g), repository.NewCategoryRepository(g))
	makeRow := func() int64 {
		v, err := edit.Create(ctx, uid, service.CreateTransactionInput{AccountID: acct, Description: new("Market"), CategoryID: &cat, Amount: decimal.NewFromInt(-9), TransactionDate: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return v.ID
	}
	makeRow()
	single, bulk := makeRow(), makeRow()
	if _, err := edit.Update(ctx, uid, single, service.UpdateTransactionInput{ClearCategory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := edit.BulkEdit(ctx, uid, []int64{bulk}, service.BulkEditInput{ClearCategory: true}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := svc.Apply(ctx, uid, "organize"); err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{single, bulk} {
			v, err := repo.GetByID(ctx, uid, id)
			if err != nil {
				t.Fatal(err)
			}
			if v.CategoryID != nil || v.CategorizationMethod == nil || *v.CategorizationMethod != "manual" || v.CategorizationRuleID != nil {
				t.Errorf("clear lost on row %d, category=%v method=%v", id, v.CategoryID, v.CategorizationMethod)
			}
		}
	}
}

func TestOrganize_KeepOwnerTags(t *testing.T) {
	svc, uid, acct, cat, g := newRuleApplySvc(t)
	ctx := t.Context()
	row := mkTxn(t, g, uid, acct, withDescription("Coffee"))
	repo := repository.NewTransactionRepository(g)
	edit := service.NewTransactionService(repo, repository.NewAccountRepository(g), repository.NewCategoryRepository(g))
	setTags := func(tags ...string) {
		if _, err := edit.Update(ctx, uid, row.ID, service.UpdateTransactionInput{Tags: &tags}); err != nil {
			t.Fatal(err)
		}
	}
	setTags("Mine")
	rule := model.CategorizationRule{UserID: uid, Pattern: "Coffee", MatchType: "contains", CategoryID: &cat, AddTags: model.Tags{"old"}, IsActive: true}
	if err := g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&rule) })
	if _, err := svc.Apply(ctx, uid, "organize"); err != nil {
		t.Fatal(err)
	}
	if err := g.Model(&rule).Update("add_tags", model.Tags{"new"}).Error; err != nil {
		t.Fatal(err)
	}
	check := func(tags ...string) {
		t.Helper()
		got, err := repo.GetByID(ctx, uid, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Tags, tags) {
			t.Errorf("got %v want %v", got.Tags, tags)
		}
	}
	check("Mine", "old")
	if _, err := svc.Apply(ctx, uid, "organize"); err != nil {
		t.Fatal(err)
	}
	check("Mine", "new")
	setTags("Mine")
	if _, err := svc.Apply(ctx, uid, "organize"); err != nil {
		t.Fatal(err)
	}
	check("Mine", "new")
	if err := g.Model(&rule).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if r, err := svc.Preview(ctx, uid, "organize"); err != nil || r.Tagged != 1 || r.Updated != 1 {
		t.Fatalf("preview obsolete tag removal: %+v %v", r, err)
	}
	check("Mine", "new")
	if r, err := svc.Apply(ctx, uid, "organize"); err != nil || r.Tagged != 1 {
		t.Fatalf("remove obsolete tag: %+v %v", r, err)
	}
	check("Mine")
}

func TestOrganize_TagOrigin(t *testing.T) {
	svc, uid, acct, g := newImportSvc(t)
	ctx := t.Context()
	rules := repository.NewCategorizationRuleRepository(g)
	svc.WithRuleRepo(rules).WithStatementPositions(g, repository.NewAssetRepository(g))
	repo := repository.NewTransactionRepository(g)
	organize := service.NewCategorizationRuleService(rules, repository.NewCategoryRepository(g)).WithBulkApply(repo, g)
	rule := model.CategorizationRule{UserID: uid, Pattern: "Flower", MatchType: "contains", AddTags: model.Tags{"work"}, IsActive: true}
	if err := g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", acct).Delete(&model.Transaction{})
		g.Unscoped().Where("account_id = ?", acct).Delete(&model.Position{})
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.IngestionJob{})
	})
	csv := "Date,Description,Amount\n2026-05-16,Flower,-2\n2026-05-17,Flower,-2\n2026-05-18,Flower,-2\n"
	importRows := func(want int) {
		r, err := svc.ImportDocument(ctx, uid, acct, csvDoc("flowers.csv", csv), mustExtract(t, csv), true)
		if err != nil || r.InsertedCount != want || r.AdjustmentsWritten != 0 {
			t.Fatalf("import %+v %v", r, err)
		}
	}
	importRows(3)
	var rows []model.Transaction
	if err := g.Where("account_id=? AND source='csv'", acct).Order("transaction_date").Find(&rows).Error; err != nil || len(rows) != 3 {
		t.Fatalf("rows %d %v", len(rows), err)
	}
	set := func(i int, tags ...string) {
		if _, err := svc.Update(ctx, uid, rows[i].ID, service.UpdateTransactionInput{Tags: &tags}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(i int, tags ...string) {
		t.Helper()
		v, err := repo.GetByID(ctx, uid, rows[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(v.Tags, tags) || !v.Amount.Equal(rows[i].Amount) {
			t.Errorf("row %d got %v want %v, amount %v", i, v.Tags, tags, v.Amount)
		}
	}
	set(1)
	set(1, "work")
	set(2, "work", "Mine")
	for i := range rows {
		note := "Keep"
		if _, err := svc.Update(ctx, uid, rows[i].ID, service.UpdateTransactionInput{Notes: &note}); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Model(&rule).Update("add_tags", model.Tags{"home"}).Error; err != nil {
		t.Fatal(err)
	}
	preview, err := organize.Preview(ctx, uid, "organize")
	if err != nil || preview.Tagged != 3 || preview.RunID != nil {
		t.Errorf("preview %+v %v", preview, err)
	}
	check(0, "work")
	check(1, "work")
	check(2, "work", "Mine")
	res, err := organize.Apply(ctx, uid, "organize")
	if err != nil || res.RunID == nil {
		t.Fatalf("run %+v %v", res, err)
	}
	importRows(0)
	if r, err := organize.Apply(ctx, uid, "organize"); err != nil || r.Updated != 0 {
		t.Errorf("repeat %+v %v", r, err)
	}
	check(0, "home")
	check(1, "work", "home")
	check(2, "Mine", "home")
	if _, err := organize.UndoApply(ctx, uid, *res.RunID); err != nil {
		t.Fatal(err)
	}
	check(0, "work")
	check(1, "work")
	check(2, "work", "Mine")
	if _, err := organize.Apply(ctx, uid, "organize"); err != nil {
		t.Fatal(err)
	}
	check(0, "home")
	check(1, "work", "home")
	check(2, "Mine", "home")
}
