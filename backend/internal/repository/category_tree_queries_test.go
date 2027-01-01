package repository_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

type queryLog struct {
	mu   sync.Mutex
	sqls []string
}

func (q *queryLog) LogMode(logger.LogLevel) logger.Interface { return q }
func (q *queryLog) Info(context.Context, string, ...any)     {}
func (q *queryLog) Warn(context.Context, string, ...any)     {}
func (q *queryLog) Error(context.Context, string, ...any)    {}
func (q *queryLog) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	q.mu.Lock()
	q.sqls = append(q.sqls, sql)
	q.mu.Unlock()
}
func (q *queryLog) reset() { q.mu.Lock(); q.sqls = nil; q.mu.Unlock() }
func (q *queryLog) snapshot() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]string(nil), q.sqls...)
}

type categoryFixture struct {
	g                             *gorm.DB
	uid, account, asset           int64
	spend, transferChild          int64
	deletedSpend, deletedTransfer int64
	income                        int64
	loanPayment                   int64
}

func newCategoryFixture(t *testing.T) *categoryFixture {
	t.Helper()
	g := openTestDB(t)
	uid := seedTestUser(t, g)
	usd := lookupUSDAssetID(t, g)
	acct := &model.Account{UserID: uid, Name: "category-tree-fixture", InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := g.Create(acct).Error; err != nil {
		t.Fatal(err)
	}
	f := &categoryFixture{g: g, uid: uid, account: acct.ID, asset: usd}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.LoanPayment{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	var transferRoot, incomeRoot int64
	if err := g.Raw("SELECT id FROM categories WHERE slug = 'transfer' AND deleted_at IS NULL LIMIT 1").Scan(&transferRoot).Error; err != nil || transferRoot == 0 {
		t.Fatalf("transfer category: id=%d err=%v", transferRoot, err)
	}
	if err := g.Raw("SELECT id FROM categories WHERE slug = 'income' AND deleted_at IS NULL LIMIT 1").Scan(&incomeRoot).Error; err != nil || incomeRoot == 0 {
		t.Fatalf("income category: id=%d err=%v", incomeRoot, err)
	}
	f.income = incomeRoot
	mk := func(name, slug string, parent *int64) int64 {
		c := &model.Category{Name: name, Slug: slug, ParentID: parent}
		if err := g.Create(c).Error; err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	tag := time.Now().UnixNano()
	f.spend = mk("Fixture Spend", fmt.Sprintf("fixture-spend-%d", tag), nil)
	f.transferChild = mk("Fixture Transfer Child", fmt.Sprintf("fixture-transfer-child-%d", tag), &transferRoot)
	f.deletedSpend = mk("Fixture Deleted Spend", fmt.Sprintf("fixture-deleted-spend-%d", tag), nil)
	f.deletedTransfer = mk("Fixture Deleted Transfer", fmt.Sprintf("fixture-deleted-transfer-%d", tag), &transferRoot)
	if err := g.Delete(&model.Category{}, f.deletedSpend).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Delete(&model.Category{}, f.deletedTransfer).Error; err != nil {
		t.Fatal(err)
	}
	// Clean up only the categories this test created (the deleted ones stay soft-deleted).
	t.Cleanup(func() {
		for _, id := range []int64{f.spend, f.transferChild, f.deletedSpend, f.deletedTransfer} {
			g.Unscoped().Delete(&model.Category{}, id)
		}
	})

	payment := &model.LoanPayment{UserID: uid, AccountID: acct.ID, PaymentDate: time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC), Source: "manual"}
	if err := g.Create(payment).Error; err != nil {
		t.Fatal(err)
	}
	f.loanPayment = payment.ID
	return f
}

func (f *categoryFixture) txn(t *testing.T, day, amount, merchant, description string, categoryID *int64, method string, loan bool) *model.Transaction {
	t.Helper()
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		t.Fatal(err)
	}
	tx := &model.Transaction{
		UserID: f.uid, AccountID: f.account, AssetID: f.asset, Kind: model.KindFlow, Amount: decimal.RequireFromString(amount),
		TransactionDate: d, Source: "manual", MerchantName: new(merchant), Description: new(description), DescriptionClean: new(description),
		CategoryID: categoryID, Tags: model.Tags{"tag1"}, AutoTags: model.Tags{"auto1"},
	}
	if loan {
		tx.LoanPaymentID = &f.loanPayment
	}
	if method != "" {
		tx.CategorizationMethod = &method
	}
	if err := f.g.Create(tx).Error; err != nil {
		t.Fatal(err)
	}
	return tx
}

// Every query that used to call the category SQL function once per transaction
// returns the same rows, in the same order, for a Transfer subcategory, an
// uncategorized row and a deleted category, and checks the category tree once
// instead of once per ledger row.
func TestCategoryFunctionQueriesMatchAndCheckTreeOnce(t *testing.T) {
	f := newCategoryFixture(t)
	ctx := context.Background()

	spend := f.spend
	transferChild := f.transferChild
	deletedSpend := f.deletedSpend
	deletedTransfer := f.deletedTransfer
	income := f.income

	spendLive := f.txn(t, "2026-05-10", "-10", "Alpha Spend", "spend live", &spend, "manual", false)
	transferLive := f.txn(t, "2026-05-11", "-20", "Beta Transfer", "transfer child", &transferChild, "manual", false)
	noCategory := f.txn(t, "2026-05-12", "-30", "Gamma Uncategorized", "no category", nil, "", false)
	deletedSpendRow := f.txn(t, "2026-05-13", "-40", "Delta Deleted Spend", "deleted spend", &deletedSpend, "plaid_default", false)
	deletedTransferRow := f.txn(t, "2026-05-14", "-50", "Epsilon Deleted Transfer", "deleted transfer", &deletedTransfer, "plaid_default", false)
	transferAuto := f.txn(t, "2026-05-15", "-60", "Zeta Transfer Auto", "transfer auto", &transferChild, "plaid_default", false)
	spendAuto := f.txn(t, "2026-05-16", "-70", "Eta Spend Auto", "spend auto", &spend, "plaid_default", false)
	_, _ = deletedTransferRow, transferAuto

	rec := &queryLog{}
	g := f.g.Session(&gorm.Session{Logger: rec})
	accounts := repository.Accounts(f.account)

	// ManualChoices: the live manual rows, a Transfer like any other. A missing
	// category and deleted categories are left out.
	rec.reset()
	rows, err := repository.ManualChoices(ctx, g, accounts)
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(rows); !slices.Equal(got, []int64{spendLive.ID, transferLive.ID}) {
		t.Fatalf("ManualChoices ids = %+v, want %d and %d", got, spendLive.ID, transferLive.ID)
	}
	got := rows[0]
	if got.Source != spendLive.Source || !got.TransactionDate.Equal(spendLive.TransactionDate) || got.AccountID != spendLive.AccountID ||
		got.AssetID != spendLive.AssetID || !got.Amount.Equal(spendLive.Amount) || *got.MerchantName != *spendLive.MerchantName ||
		*got.DescriptionClean != *spendLive.DescriptionClean || got.CategoryID == nil || *got.CategoryID != spend ||
		len(got.Tags) != 1 || got.Tags[0] != "tag1" || len(got.AutoTags) != 1 || got.AutoTags[0] != "auto1" {
		t.Errorf("ManualChoices row = %+v, want fields of %+v", got, spendLive)
	}
	manualSQL := rec.snapshot()

	// Classification Rows(everything): uncategorized, deleted spend and live
	// spending rows; Transfer child and deleted Transfer child are left out.
	rec.reset()
	classified, err := repository.NewClassificationRepository(g).Rows(ctx, f.uid, true)
	if err != nil {
		t.Fatal(err)
	}
	wantClassified := []*model.Transaction{noCategory, deletedSpendRow, spendAuto}
	if fmt.Sprint(idsOf(classified)) != fmt.Sprint(idsOf([]model.Transaction{*noCategory, *deletedSpendRow, *spendAuto})) {
		t.Errorf("Classification Rows ids = %v, want %v", idsOf(classified), []int64{noCategory.ID, deletedSpendRow.ID, spendAuto.ID})
	} else {
		for i, want := range wantClassified {
			got := classified[i]
			if got.UserID != want.UserID || got.AccountID != want.AccountID || got.AssetID != want.AssetID ||
				!got.Amount.Equal(want.Amount) || got.Kind != want.Kind || got.Source != want.Source ||
				*got.Description != *want.Description || *got.DescriptionClean != *want.DescriptionClean || *got.MerchantName != *want.MerchantName ||
				!got.TransactionDate.Equal(want.TransactionDate) || !sameInt64Ptr(got.CategoryID, want.CategoryID) ||
				!sameStringPtr(got.CategorizationMethod, want.CategorizationMethod) || fmt.Sprint(got.Tags) != fmt.Sprint(want.Tags) {
				t.Errorf("Classification Rows[%d] = %+v, want fields of %+v", i, got, want)
			}
		}
	}
	rowsSQL := rec.snapshot()

	// RecurringCandidates: spending rows including the uncategorized and the
	// deleted spending category; Transfer rows and the deleted Transfer child
	// are left out. Ordered by merchant.
	rec.reset()
	dash := repository.NewDashboardRepository(g)
	recurring, err := dash.RecurringCandidates(ctx, repository.PersonalBook(f.uid))
	if err != nil {
		t.Fatal(err)
	}
	wantRecurring := []struct {
		id       int64
		merchant string
		amount   string
		day      string
	}{
		{spendLive.ID, "Alpha Spend", "-10", "2026-05-10"},
		{deletedSpendRow.ID, "Delta Deleted Spend", "-40", "2026-05-13"},
		{spendAuto.ID, "Eta Spend Auto", "-70", "2026-05-16"},
		{noCategory.ID, "Gamma Uncategorized", "-30", "2026-05-12"},
	}
	if len(recurring) != len(wantRecurring) {
		t.Fatalf("RecurringCandidates = %+v, want %d rows", recurring, len(wantRecurring))
	}
	for i, want := range wantRecurring {
		r := recurring[i]
		if r.Merchant != want.merchant || !r.Amount.Equal(decimal.RequireFromString(want.amount)) ||
			r.Date.Format(time.DateOnly) != want.day || r.Currency != "USD" || !r.Rate.Valid || !r.Rate.Decimal.Equal(decimal.NewFromInt(1)) {
			t.Errorf("RecurringCandidates[%d] = %+v, want %+v USD 1", i, r, want)
		}
	}
	recurringSQL := rec.snapshot()

	// PrincipalPaidTransactions refund flag: only positive rows in spending
	// categories (live or deleted) count; Transfer child, uncategorized,
	// deleted Transfer child and Income rows do not.
	var loanRows []model.Transaction
	for i, spec := range []struct {
		cat    *int64
		amount string
		want   bool
	}{
		{&spend, "10", true},
		{&transferChild, "20", false},
		{nil, "30", false},
		{&deletedSpend, "40", true},
		{&deletedTransfer, "50", false},
		{&income, "60", false},
	} {
		row := f.txn(t, fmt.Sprintf("2026-05-2%d", i), spec.amount, fmt.Sprintf("Loan Row %d", i), "loan payment", spec.cat, "manual", true)
		loanRows = append(loanRows, *row)
	}
	rec.reset()
	from, to := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	paid, total, sum, err := dash.PrincipalPaidTransactions(ctx, repository.PersonalBook(f.uid), from, to, repository.LoanFilter{}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != int64(len(loanRows)) || !sum.Equal(decimal.RequireFromString("210")) {
		t.Errorf("PrincipalPaidTransactions total=%d sum=%s, want %d and 210", total, sum, len(loanRows))
	}
	type loanWant struct {
		refund   bool
		name     string
		amount   string
		merchant string
	}
	wantLoan := map[int64]loanWant{
		loanRows[0].ID: {true, "Fixture Spend", "10", "Loan Row 0"},
		loanRows[1].ID: {false, "Fixture Transfer Child", "20", "Loan Row 1"},
		loanRows[2].ID: {false, "Uncategorized", "30", "Loan Row 2"},
		loanRows[3].ID: {true, "Fixture Deleted Spend", "40", "Loan Row 3"},
		loanRows[4].ID: {false, "Fixture Deleted Transfer", "50", "Loan Row 4"},
		loanRows[5].ID: {false, "Income", "60", "Loan Row 5"},
	}
	if len(paid) != len(loanRows) {
		t.Fatalf("PrincipalPaidTransactions rows = %d, want %d", len(paid), len(loanRows))
	}
	for _, row := range paid {
		want, ok := wantLoan[row.TransactionID]
		if !ok {
			t.Errorf("unexpected row %d", row.TransactionID)
			continue
		}
		if row.Refund != want.refund || !row.Amount.Equal(decimal.RequireFromString(want.amount)) || row.Merchant != want.merchant ||
			row.AccountID != f.account || row.AccountName != "category-tree-fixture" || row.LoanPart != "" ||
			len(row.Categories) != 1 || row.Categories[0] != want.name {
			t.Errorf("row %d = %+v, want refund=%v amount=%s merchant=%s category=%s", row.TransactionID, row, want.refund, want.amount, want.merchant, want.name)
		}
	}
	paidSQL := rec.snapshot()

	checkOncePerCategory(t, "ManualChoices", manualSQL, "txn_in_uncounted_category")
	checkOncePerCategory(t, "Classification Rows", rowsSQL, "txn_in_uncounted_category")
	checkOncePerCategory(t, "RecurringCandidates", recurringSQL, "txn_in_uncounted_category")
	checkOncePerCategory(t, "PrincipalPaidTransactions", paidSQL, "txn_in_uncounted_category")
	checkOncePerCategory(t, "PrincipalPaidTransactions", paidSQL, "txn_in_income_category")
}

func idsOf(rows []model.Transaction) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

func checkOncePerCategory(t *testing.T, name string, sqls []string, fn string) {
	t.Helper()
	perCategory := "SELECT id FROM categories WHERE " + fn + "(id)"
	found := 0
	for _, q := range sqls {
		if !strings.Contains(q, fn) {
			continue
		}
		if !strings.Contains(q, perCategory) {
			t.Errorf("%s: query does not check %s once per category: %s", name, fn, q)
		}
		if strings.Contains(q, fn+"(transactions.") || strings.Contains(q, fn+"(tx.") || strings.Contains(q, fn+"(t.") || strings.Contains(q, fn+"(category_id)") {
			t.Errorf("%s: query still calls %s per ledger row: %s", name, fn, q)
		}
		found++
	}
	if found == 0 {
		t.Errorf("%s: no query found calling %s", name, fn)
	}
}

func sameInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameStringPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
