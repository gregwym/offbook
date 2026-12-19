package plaid_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

type plaidAutoFake struct {
	calls        int
	categorySlug string
}

func (f *plaidAutoFake) Categorize(_ context.Context, candidates []categorization.Candidate, _ []categorization.CategoryOption) ([]categorization.Verdict, error) {
	f.calls++
	slug := f.categorySlug
	if slug == "" {
		slug = "groceries"
	}
	out := make([]categorization.Verdict, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .96, Reason: "synthetic plaid auto"})
	}
	return out, nil
}

func (f *plaidAutoFake) Name() string { return "fake" }

func configurePlaidAutoFor(t *testing.T, db *gorm.DB, uid int64, fake *plaidAutoFake) *service.AutoClassificationWorker {
	t.Helper()
	ctx := context.Background()
	box, err := crypto.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	settings := service.NewUserSettingsService(repository.NewUserSettingsRepository(db), box)
	if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{
		PreferredProvider: new("openai"), APIToken: new("fixture"), PreferredModel: new("fixture-model"),
		AutoCategorize: new(true), ConfirmCategorization: true,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM classification_budget_days")
		db.Exec("DELETE FROM rule_apply_changes WHERE run_id IN (SELECT id FROM rule_apply_runs WHERE user_id = ?)", uid)
		db.Unscoped().Where("user_id = ?", uid).Delete(&model.ClassificationWorkItem{})
		db.Unscoped().Where("user_id = ?", uid).Delete(&model.RuleApplyRun{})
		db.Unscoped().Where("user_id = ?", uid).Delete(&model.AICategorizationVerdict{})
		db.Unscoped().Where("user_id = ?", uid).Delete(&model.UserSettings{})
	})
	return service.NewAutoClassificationWorker(db, func(*service.ResolvedProvider) (categorization.Categorizer, error) {
		return fake, nil
	}, 20, 50, .6).WithSettings(settings).WithRetryDelay(0)
}

func configurePlaidAuto(t *testing.T, env *pendingCategoryEnv, fake *plaidAutoFake) *service.AutoClassificationWorker {
	t.Helper()
	return configurePlaidAutoFor(t, env.g, env.uid, fake)
}

func TestPlaidAutoClassificationTriggers(t *testing.T) {
	ctx := context.Background()
	const acctID, itemID = "pacct-auto-1", "item-auto-1"
	posted := func() map[string]any {
		return pcTxn(acctID, "ptx-auto-pending", 32.00, "2026-06-02", "JUNIPER FERRY", false, "")
	}
	env := newPendingCategoryEnv(t, acctID, itemID, func(n int32) map[string]any {
		switch n {
		case 1:
			return pcResponse("c1", []map[string]any{pcTxn(acctID, "ptx-auto-pending", 31.00, "2026-06-01", "JUNIPER FERRY", true, "")}, nil, nil)
		case 2:
			return pcResponse("c2", nil, []map[string]any{posted()}, nil)
		case 3:
			return pcResponse("c2", nil, nil, nil)
		case 4:
			return pcResponse("c4", []map[string]any{pcTxn(acctID, "ptx-auto-cancel", 18.00, "2026-06-03", "CANCEL ME", true, "")}, nil, nil)
		case 5:
			return pcResponse("c5", nil, nil, []map[string]any{{"transaction_id": "ptx-auto-cancel"}})
		case 6:
			return pcResponse("c6", []map[string]any{pcTxn(acctID, "ptx-linked-old", 27.00, "2026-06-04", "LINKED MARKET", true, "")}, nil, nil)
		case 7:
			linked := pcTxn(acctID, "ptx-linked-new", 28.00, "2026-06-05", "LINKED MARKET", false, "ptx-linked-old")
			return pcResponse("c7", []map[string]any{linked}, nil, []map[string]any{{"transaction_id": "ptx-linked-old"}})
		default:
			return pcResponse("c7", nil, nil, nil)
		}
	})
	fake := &plaidAutoFake{}
	worker := configurePlaidAuto(t, env, fake)
	countWork := func() int64 {
		var n int64
		if err := env.g.Model(&model.ClassificationWorkItem{}).Where("user_id = ?", env.uid).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	run := func() service.AutoClassificationResult {
		res, err := worker.RunOnce(ctx)
		if err != nil {
			t.Fatalf("worker: %v", err)
		}
		return res
	}

	// Sync 1: new pending row persists work in the sync transaction, then the
	// worker classifies it and marks it reviewed without a browser.
	env.sync()
	if countWork() != 1 {
		t.Fatalf("pending sync work=%d want 1", countWork())
	}
	res := run()
	if res.Calls != 1 || res.Applied != 1 || fake.calls != 1 {
		t.Fatalf("pending auto=%+v calls=%d", res, fake.calls)
	}
	pending := env.rowByPlaidID("ptx-auto-pending")
	if !pending.Pending || pending.CategoryID == nil || pending.ReviewedAt == nil || valueStr(pending.CategorizationMethod) != "ai" {
		t.Fatalf("pending row classified=%+v", pending)
	}
	savedCategory := *pending.CategoryID
	savedReviewed := *pending.ReviewedAt

	// Sync 2: same-ID pending→posted keeps the auto category/review and the
	// duplicate follow-up event does not pay for a new model call.
	env.sync()
	if countWork() != 1 {
		t.Fatalf("posted sync work=%d want 1", countWork())
	}
	res = run()
	if res.Calls != 0 || res.Applied != 0 || fake.calls != 1 || countWork() != 0 {
		t.Fatalf("posted no-op=%+v calls=%d work=%d", res, fake.calls, countWork())
	}
	postedRow := env.rowByPlaidID("ptx-auto-pending")
	if postedRow.Pending || postedRow.CategoryID == nil || *postedRow.CategoryID != savedCategory || postedRow.ReviewedAt == nil || !postedRow.ReviewedAt.Equal(savedReviewed) {
		t.Fatalf("posted row changed: %+v", postedRow)
	}
	// Sync 3: empty sync creates no work and no model call.
	env.sync()
	if countWork() != 0 {
		t.Fatalf("empty sync work=%d", countWork())
	}
	res = run()
	if res.Calls != 0 || fake.calls != 1 {
		t.Fatalf("empty sync called model: %+v calls=%d", res, fake.calls)
	}

	// Sync 4/5: a pending row cancelled before processing never reaches the model.
	env.sync()
	if countWork() != 1 {
		t.Fatalf("cancel add work=%d", countWork())
	}
	env.sync()
	if countWork() != 0 {
		t.Fatalf("cancel removal left work=%d", countWork())
	}
	res = run()
	if res.Calls != 0 || fake.calls != 1 {
		t.Fatalf("cancelled row called model: %+v calls=%d", res, fake.calls)
	}
	var cancelled model.Transaction
	if err := env.g.Unscoped().Where("user_id = ? AND plaid_transaction_id = ?", env.uid, "ptx-auto-cancel").First(&cancelled).Error; err != nil || !cancelled.DeletedAt.Valid {
		t.Fatalf("cancelled row state: %+v err=%v", cancelled, err)
	}

	// Sync 6/7: a changed-ID pending replacement adopts the row and keeps one
	// queued item, which the worker classifies once as a posted row.
	env.sync()
	if countWork() != 1 {
		t.Fatalf("linked pending work=%d", countWork())
	}
	env.sync()
	if countWork() != 1 {
		t.Fatalf("linked replacement work=%d want 1", countWork())
	}
	res = run()
	if res.Calls != 1 || res.Applied != 1 || fake.calls != 2 || countWork() != 0 {
		t.Fatalf("linked replacement auto=%+v calls=%d work=%d", res, fake.calls, countWork())
	}
	linked := env.rowByPlaidID("ptx-linked-new")
	if linked.Pending || linked.CategoryID == nil || linked.ReviewedAt == nil || valueStr(linked.CategorizationMethod) != "ai" {
		t.Fatalf("linked replacement not classified: %+v", linked)
	}
	var live int64
	if err := env.g.Model(&model.Transaction{}).Where("user_id = ? AND plaid_transaction_id IN ?", env.uid, []string{"ptx-linked-old", "ptx-linked-new"}).Count(&live).Error; err != nil || live != 1 {
		t.Fatalf("linked replacement duplicated: %d %v", live, err)
	}
}

func TestPlaidInvestmentAutoClassification(t *testing.T) {
	ctx := context.Background()
	db := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("auto-invest-%d", time.Now().UnixNano())
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	stockSec, cashSec := prefix+"-stock", prefix+"-cash"
	stockSym := prefix + "-S"
	securities := []map[string]any{
		portfolioSecurity(stockSec, stockSym, "equity"),
		portfolioSecurity(cashSec, "USD", "cash"),
	}
	f := newPortfolioOpeningFixture(t, db, uid, prefix, now, securities, []map[string]any{
		portfolioHolding(prefix+"-account", stockSec, 10, 10, 100),
		portfolioHolding(prefix+"-account", cashSec, 100, 1, 100),
	})
	if err := f.sync(now); err != nil {
		t.Fatalf("initial investment sync: %v", err)
	}
	fake := &plaidAutoFake{}
	worker := configurePlaidAutoFor(t, db, uid, fake)
	next := now.Add(24 * time.Hour)
	f.setNow(next)
	f.setTransactions(map[string]any{
		"investment_transaction_id": prefix + "-buy", "account_id": f.accountID, "security_id": stockSec,
		"type": "buy", "subtype": "buy", "date": next.Format(time.DateOnly), "quantity": 1,
		"amount": -10, "price": 10, "fees": 0, "name": "Synthetic Buy", "iso_currency_code": "USD",
	})
	if err := f.sync(next); err != nil {
		t.Fatalf("investment buy sync: %v", err)
	}
	var account model.Account
	if err := db.Where("user_id = ? AND plaid_account_id = ?", uid, f.accountID).First(&account).Error; err != nil {
		t.Fatal(err)
	}
	var legs []model.Transaction
	if err := db.Where("user_id = ? AND account_id = ? AND kind = ? AND transfer_pair_id IS NOT NULL", uid, account.ID, model.KindTradeLeg).Order("id").Find(&legs).Error; err != nil || len(legs) != 2 {
		t.Fatalf("trade legs=%d err=%v", len(legs), err)
	}
	var work int64
	if err := db.Model(&model.ClassificationWorkItem{}).Where("user_id = ? AND account_id = ?", uid, account.ID).Count(&work).Error; err != nil || work != 2 {
		t.Fatalf("investment work=%d err=%v", work, err)
	}
	res, err := worker.RunOnce(ctx)
	if err != nil || res.Calls != 1 || res.Applied != 2 || fake.calls != 1 {
		t.Fatalf("investment auto=%+v err=%v calls=%d", res, err, fake.calls)
	}
	var after []model.Transaction
	if err := db.Where("user_id = ? AND id IN ?", uid, []int64{legs[0].ID, legs[1].ID}).Order("id").Find(&after).Error; err != nil {
		t.Fatal(err)
	}
	if len(after) != 2 || after[0].CategoryID == nil || after[1].CategoryID == nil || *after[0].CategoryID != *after[1].CategoryID || valueStr(after[0].CategorizationMethod) != "ai" {
		t.Fatalf("paired legs not updated together: %+v", after)
	}
	var run model.RuleApplyRun
	if err := db.Where("user_id = ? AND scope = ?", uid, "auto").Order("id DESC").First(&run).Error; err != nil || run.RowsChanged != 2 {
		t.Fatalf("investment run=%+v err=%v", run, err)
	}
	organizer := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(db), repository.NewCategoryRepository(db)).WithBulkApply(repository.NewTransactionRepository(db), db)
	if _, err := organizer.UndoApply(ctx, uid, run.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{legs[0].ID, legs[1].ID} {
		got, err := repository.NewTransactionRepository(db).GetByID(ctx, uid, id)
		if err != nil || got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("leg %d not restored: %+v err=%v", id, got, err)
		}
	}
}

// A provider transfer/transfer security movement whose name says reward is
// synced reviewed but uncategorized; the worker applies the report-safe
// top-level Income category and the run undoes back to uncategorized.
func TestPlaidInvestmentAutoClassificationIncome(t *testing.T) {
	ctx := context.Background()
	db := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("auto-invest-income-%d", time.Now().UnixNano())
	now := time.Date(2026, time.December, 18, 12, 0, 0, 0, time.UTC)
	stockSec, cashSec := prefix+"-stock", prefix+"-cash"
	stockSym := prefix + "-S"
	securities := []map[string]any{
		portfolioSecurity(stockSec, stockSym, "equity"),
		portfolioSecurity(cashSec, "USD", "cash"),
	}
	f := newPortfolioOpeningFixture(t, db, uid, prefix, now, securities, []map[string]any{
		portfolioHolding(prefix+"-account", stockSec, 10, 10, 100),
		portfolioHolding(prefix+"-account", cashSec, 100, 1, 100),
	})
	if err := f.sync(now); err != nil {
		t.Fatalf("initial investment sync: %v", err)
	}
	fake := &plaidAutoFake{categorySlug: "income"}
	worker := configurePlaidAutoFor(t, db, uid, fake)
	next := now.Add(24 * time.Hour)
	f.setNow(next)
	f.setTransactions(map[string]any{
		"investment_transaction_id": prefix + "-reward", "account_id": f.accountID, "security_id": stockSec,
		"type": "transfer", "subtype": "transfer", "date": next.Format(time.DateOnly), "quantity": 2,
		"amount": 0, "price": 10, "fees": 0, "name": "Membership reward", "iso_currency_code": "USD",
	})
	if err := f.sync(next); err != nil {
		t.Fatalf("investment reward sync: %v", err)
	}
	var account model.Account
	if err := db.Where("user_id = ? AND plaid_account_id = ?", uid, f.accountID).First(&account).Error; err != nil {
		t.Fatal(err)
	}
	var row model.Transaction
	if err := db.Where("user_id = ? AND plaid_transaction_id = ?", uid, prefix+"-reward").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.ReviewedAt == nil || row.CategoryID != nil || valueStr(row.CategorizationMethod) != "" || row.Kind != model.KindFlow || !row.Amount.IsPositive() {
		t.Fatalf("synced reward should be reviewed but uncategorized: %+v", row)
	}
	var work int64
	if err := db.Model(&model.ClassificationWorkItem{}).Where("user_id = ? AND account_id = ? AND transaction_id = ?", uid, account.ID, row.ID).Count(&work).Error; err != nil || work != 1 {
		t.Fatalf("investment reward work=%d err=%v", work, err)
	}
	res, err := worker.RunOnce(ctx)
	if err != nil || res.Calls != 1 || res.Applied != 1 || fake.calls != 1 {
		t.Fatalf("investment reward auto=%+v err=%v calls=%d", res, err, fake.calls)
	}
	got := repository.NewTransactionRepository(db)
	var income model.Category
	if err := db.Where("slug = ? AND user_id IS NULL", "income").First(&income).Error; err != nil {
		t.Fatal(err)
	}
	loaded, err := got.GetByID(ctx, uid, row.ID)
	if err != nil || loaded.CategoryID == nil || *loaded.CategoryID != income.ID || valueStr(loaded.CategorizationMethod) != "ai" || loaded.ReviewedAt == nil {
		t.Fatalf("synced reward not classified: %+v err=%v", loaded, err)
	}
	organizer := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(db), repository.NewCategoryRepository(db)).WithBulkApply(got, db)
	run, err := organizer.LatestApplyRun(ctx, uid)
	if err != nil || run.Scope != "auto" {
		t.Fatalf("run=%+v err=%v", run, err)
	}
	if _, err := organizer.UndoApply(ctx, uid, run.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := got.GetByID(ctx, uid, row.ID)
	if err != nil || restored.CategoryID != nil || valueStr(restored.CategorizationMethod) != "" || restored.ReviewedAt == nil {
		t.Fatalf("reward undo failed: %+v err=%v", restored, err)
	}
}

// Provider-clear cash income named with ordinary "payment" labels stays
// automatically classifiable as Income after the evidence check.
func TestPlaidInvestmentAutoClassificationExplicitIncome(t *testing.T) {
	ctx := context.Background()
	db := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("auto-invest-payment-%d", time.Now().UnixNano())
	now := time.Date(2026, time.December, 18, 13, 0, 0, 0, time.UTC)
	stockSec, cashSec := prefix+"-stock", prefix+"-cash"
	stockSym := prefix + "-S"
	securities := []map[string]any{
		portfolioSecurity(stockSec, stockSym, "equity"),
		portfolioSecurity(cashSec, "USD", "cash"),
	}
	f := newPortfolioOpeningFixture(t, db, uid, prefix, now, securities, []map[string]any{
		portfolioHolding(prefix+"-account", stockSec, 10, 10, 100),
		portfolioHolding(prefix+"-account", cashSec, 100, 1, 100),
	})
	if err := f.sync(now); err != nil {
		t.Fatalf("initial investment sync: %v", err)
	}
	fake := &plaidAutoFake{categorySlug: "income"}
	worker := configurePlaidAutoFor(t, db, uid, fake)
	next := now.Add(24 * time.Hour)
	f.setNow(next)
	f.setTransactions(
		map[string]any{
			"investment_transaction_id": prefix + "-dividend", "account_id": f.accountID, "security_id": stockSec,
			"type": "cash", "subtype": "dividend", "date": next.Format(time.DateOnly), "quantity": 0,
			"amount": -5, "price": 0, "fees": 0, "name": "Dividend payment", "iso_currency_code": "USD",
		},
		map[string]any{
			"investment_transaction_id": prefix + "-interest", "account_id": f.accountID, "security_id": stockSec,
			"type": "cash", "subtype": "interest", "date": next.Format(time.DateOnly), "quantity": 0,
			"amount": -7, "price": 0, "fees": 0, "name": "Interest payment", "iso_currency_code": "USD",
		},
		map[string]any{
			"investment_transaction_id": prefix + "-deposit", "account_id": f.accountID, "security_id": stockSec,
			"type": "cash", "subtype": "dividend", "date": next.Format(time.DateOnly), "quantity": 0,
			"amount": -3, "price": 0, "fees": 0, "name": "Dividend deposit", "iso_currency_code": "USD",
		},
	)
	if err := f.sync(next); err != nil {
		t.Fatalf("investment income sync: %v", err)
	}
	var rows []model.Transaction
	if err := db.Where("user_id = ? AND plaid_transaction_id LIKE ?", uid, prefix+"-%").Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("synced explicit income rows=%d want 3", len(rows))
	}
	for _, row := range rows {
		if row.CategoryID != nil || valueStr(row.CategorizationMethod) != "" || row.Kind != model.KindFlow || !row.Amount.IsPositive() {
			t.Fatalf("synced income row should be open and uncategorized: %+v", row)
		}
	}
	res, err := worker.RunOnce(ctx)
	if err != nil || res.Calls != 1 || res.Applied != 3 || fake.calls != 1 {
		t.Fatalf("explicit income auto=%+v err=%v calls=%d", res, err, fake.calls)
	}
	var income model.Category
	if err := db.Where("slug = ? AND user_id IS NULL", "income").First(&income).Error; err != nil {
		t.Fatal(err)
	}
	txs := repository.NewTransactionRepository(db)
	for _, row := range rows {
		got, err := txs.GetByID(ctx, uid, row.ID)
		if err != nil || got.CategoryID == nil || *got.CategoryID != income.ID || valueStr(got.CategorizationMethod) != "ai" {
			t.Fatalf("synced %q not classified as income: %+v err=%v", valueStr(row.Description), got, err)
		}
	}
	organizer := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(db), repository.NewCategoryRepository(db)).WithBulkApply(txs, db)
	run, err := organizer.LatestApplyRun(ctx, uid)
	if err != nil || run.Scope != "auto" {
		t.Fatalf("run=%+v err=%v", run, err)
	}
	if _, err := organizer.UndoApply(ctx, uid, run.ID); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		got, err := txs.GetByID(ctx, uid, row.ID)
		if err != nil || got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("explicit income undo failed for %q: %+v err=%v", valueStr(row.Description), got, err)
		}
	}
}

func valueStr(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
