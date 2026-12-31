package household_test

import (
	"encoding/json"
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
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func householdBook(t *testing.T, a *app, reader int64) repository.Book {
	t.Helper()
	book, err := a.households.Book(t.Context(), reader)
	if err != nil {
		t.Fatal(err)
	}
	return book
}

func householdGroups(s *service.ReportSummary) map[string]service.ReportGroup {
	out := make(map[string]service.ReportGroup, len(s.Groups))
	for _, g := range s.Groups {
		out[g.Key] = g
	}
	return out
}

func wantDecimal(t *testing.T, what, got, want string) {
	t.Helper()
	g, err := decimal.NewFromString(got)
	if err != nil {
		t.Errorf("%s = %q, not a decimal", what, got)
		return
	}
	if w := decimal.RequireFromString(want); !g.Equal(w) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

func seedSharedTxn(t *testing.T, db *gorm.DB, acct *model.Account, category *model.Category, merchant string, day time.Time, amount string) *model.Transaction {
	t.Helper()
	tx := &model.Transaction{
		UserID: acct.UserID, AccountID: acct.ID, CategoryID: &category.ID, MerchantName: &merchant,
		Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString(amount), TransactionDate: day,
	}
	create(t, db, tx)
	t.Cleanup(func() { db.Unscoped().Delete(&model.Transaction{}, tx.ID) })
	return tx
}

// TestHouseholdReports_OnlySharedCategoryTotals checks that a household
// summary adds up every shared account, including one shared for reports
// only, and has category names and amounts only: no counts, merchant, account,
// tag, original-currency or private details, and a forged grouping or filter is
// refused. Names of merchants come only from fully readable accounts. Changing
// what is shared changes the next summary at once.
func TestHouseholdReports_OnlySharedCategoryTotals(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner, partner, stranger := seedUser(t, db, "rep-owner"), seedUser(t, db, "rep-partner"), seedUser(t, db, "rep-stranger")
	home := a.family(t, owner, partner)
	a.family(t, stranger)
	food := seedCategory(t, db, "Groceries")
	childcare := seedCategory(t, db, "Childcare")
	travel := seedCategory(t, db, "Travel")
	salary := seedCategory(t, db, "Salary")
	savings := seedCategory(t, db, "Savings")
	var incomeID int64
	if err := db.Raw(`SELECT id FROM categories WHERE slug = 'income' AND deleted_at IS NULL`).Scan(&incomeID).Error; err != nil || incomeID == 0 {
		t.Fatalf("income category: id %d, err %v", incomeID, err)
	}
	if err := db.Model(&model.Category{}).Where("id = ?", salary.ID).Update("parent_id", incomeID).Error; err != nil {
		t.Fatal(err)
	}
	secret := seedCategory(t, db, "SECRET category")

	checking := seedAccount(t, db, owner, "Joint checking")
	partnerCard := seedAccount(t, db, partner, "Partner card")
	partnerSavings := seedAccount(t, db, partner, "Reports-only savings")
	private := seedAccount(t, db, partner, "SECRET private")
	outside := seedAccount(t, db, stranger, "Outside checking")
	a.share(t, checking, model.VisibilityFullRead)
	a.share(t, partnerCard, model.VisibilityFullRead)
	a.share(t, partnerSavings, model.VisibilityReportsOnly)

	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	seedSharedTxn(t, db, checking, salary, "Tide Design", day(1), "3200")
	seedSharedTxn(t, db, checking, food, "Town Market", day(15), "-465")
	seedSharedTxn(t, db, checking, childcare, "Clover Club", day(19), "-1120")
	seedSharedTxn(t, db, partnerCard, salary, "Partner Studio", day(2), "8300")
	seedSharedTxn(t, db, partnerCard, travel, "Partner travel", day(12), "-3080")
	seedSharedTxn(t, db, partnerSavings, savings, "Savings shop", day(10), "-111")
	seedSharedTxn(t, db, private, secret, "SECRET private shop", day(10), "-222")
	seedSharedTxn(t, db, outside, secret, "SECRET outside shop", day(10), "-333")
	// A hidden shared row before December must not start the coverage dates.
	hiddenEarly := seedSharedTxn(t, db, checking, food, "Hidden early", time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), "-999")
	if err := db.Model(&model.Transaction{}).Where("id = ?", hiddenEarly.ID).Update("hidden_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}

	from, to := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	q := service.ReportQuery{From: from, To: to, Every: service.EveryMonth}

	for _, reader := range []int64{owner, partner} {
		book := householdBook(t, a, reader)
		if !book.Shared {
			t.Fatalf("household book is not marked shared")
		}
		sum, err := a.reports.ReportsSummary(ctx, book, q)
		if err != nil {
			t.Fatalf("reader %d: %v", reader, err)
		}
		wantDecimal(t, "shared income", sum.Income, "11500")
		wantDecimal(t, "shared spending", sum.Spending, "4776")
		wantDecimal(t, "shared net", sum.Net, "6724")
		if !sum.Complete || !sum.IncomeComplete || !sum.SpendingComplete || sum.Currency != "USD" ||
			sum.From != "2026-12-01" || sum.To != "2027-01-01" || sum.Count != 0 || len(sum.Missing) != 0 {
			t.Errorf("reader %d summary header = %+v", reader, sum)
		}
		if sum.HistoryFrom == nil || *sum.HistoryFrom != "2026-12-01" || sum.FlowsFrom == nil || *sum.FlowsFrom != "2026-12-01" {
			t.Errorf("reader %d coverage = %v / %v, want the first shared flow day", reader, sum.HistoryFrom, sum.FlowsFrom)
		}
		groups := householdGroups(sum)
		if len(groups) != 5 {
			t.Errorf("reader %d groups = %+v, want 5 shared categories", reader, sum.Groups)
		}
		for _, g := range sum.Groups {
			if g.Count != 0 {
				t.Errorf("reader %d group %s carries count %d", reader, g.Name, g.Count)
			}
			if g.Key == fmt.Sprintf("category:%d", salary.ID) {
				wantDecimal(t, "Salary income", g.Income, "11500")
				wantDecimal(t, "Salary spending", g.Spending, "0")
			}
		}
		wantDecimal(t, "Groceries", groups[fmt.Sprintf("category:%d", food.ID)].Spending, "465")
		wantDecimal(t, "Childcare", groups[fmt.Sprintf("category:%d", childcare.ID)].Spending, "1120")
		wantDecimal(t, "Travel", groups[fmt.Sprintf("category:%d", travel.ID)].Spending, "3080")
		wantDecimal(t, "reports-only Savings", groups[fmt.Sprintf("category:%d", savings.ID)].Spending, "111")
		if len(sum.Trend) != 1 || len(sum.Trend[0].Parts) != 5 {
			t.Fatalf("reader %d trend = %+v, want one month with 5 category parts", reader, sum.Trend)
		}
		wantDecimal(t, "trend spending", sum.Trend[0].Spending, "4776")

		raw, err := json.Marshal(sum)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, forbidden := range []string{"SECRET", "Savings shop", "Town Market", `"count"`, `"missing"`, `"222"`, `"333"`} {
			if strings.Contains(text, forbidden) {
				t.Errorf("reader %d JSON leaks %q: %s", reader, forbidden, text)
			}
		}
	}

	// A hand-built grouping or filter other than category is refused.
	book := householdBook(t, a, owner)
	for _, bad := range []service.ReportQuery{
		{From: from, To: to, Every: service.EveryMonth, GroupBy: service.ReportByMerchant},
		{From: from, To: to, Every: service.EveryMonth, GroupBy: service.ReportByAccount},
		{From: from, To: to, Every: service.EveryMonth, Filter: service.ReportFilter{AccountIDs: []int64{checking.ID}}},
		{From: from, To: to, Every: service.EveryMonth, Filter: service.ReportFilter{Merchants: []string{"Town Market"}}},
		{From: from, To: to, Every: service.EveryMonth, Filter: service.ReportFilter{Tags: []string{"home"}}},
	} {
		if _, err := a.reports.ReportsSummary(ctx, book, bad); err == nil {
			t.Errorf("shared query %+v was allowed", bad)
		} else if _, ok := errors.AsType[*service.InputError](err); !ok {
			t.Errorf("shared query %+v: err = %v, want InputError", bad, err)
		}
	}

	// Filtering by a category is allowed and covers every shared account.
	onlyFood, err := a.reports.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth,
		Filter: service.ReportFilter{CategoryIDs: []int64{food.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	wantDecimal(t, "Groceries filter spending", onlyFood.Spending, "465")
	if len(onlyFood.Groups) != 1 || onlyFood.Groups[0].Name != "Groceries" {
		t.Errorf("Groceries filter groups = %+v", onlyFood.Groups)
	}
	onlySavings, err := a.reports.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth,
		Filter: service.ReportFilter{CategoryIDs: []int64{savings.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	wantDecimal(t, "reports-only filter spending", onlySavings.Spending, "111")
	for _, filter := range []service.ReportFilter{{CategoryIDs: []int64{secret.ID}}, {Uncategorized: true}} {
		empty, err := a.reports.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, Filter: filter})
		if err != nil {
			t.Fatal(err)
		}
		if len(empty.Groups) != 0 || empty.Count != 0 {
			t.Errorf("filter %+v on shared book revealed %+v", filter, empty.Groups)
		}
		wantDecimal(t, "filtered shared spending", empty.Spending, "0")
	}

	// Merchant names come only from fully readable accounts: the reports-only
	// savings merchant is one total row and its name never appears.
	namedMerchants := func(reader int64) []service.MerchantSpendItem {
		t.Helper()
		rows, err := a.reports.TopMerchants(ctx, householdBook(t, a, reader), from, to, 10)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before := namedMerchants(partner)
	if len(before) != 4 || before[3].Merchant != service.ReportsOnlyMerchant || before[3].Amount != "111" || !before[3].ReportsOnly {
		t.Fatalf("merchant ranking = %+v, want three named merchants and the reports-only total row", before)
	}
	for _, row := range before {
		if row.Merchant == "Savings shop" {
			t.Errorf("merchant ranking names a reports-only merchant: %+v", before)
		}
	}

	// Hiding the joint account takes it out of the shared numbers at once.
	if err := db.Model(&model.Account{}).Where("id = ?", checking.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	hidden, err := a.reports.ReportsSummary(ctx, householdBook(t, a, owner), q)
	if err != nil {
		t.Fatal(err)
	}
	wantDecimal(t, "hidden joint income", hidden.Income, "8300")
	wantDecimal(t, "hidden joint spending", hidden.Spending, "3191")
	wantDecimal(t, "hidden joint net", hidden.Net, "5109")
	if err := db.Model(&model.Account{}).Where("id = ?", checking.ID).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}

	// Lowering the partner's card to reports only keeps its numbers in every
	// total but drops its merchants from the named ranking.
	if _, err := a.households.SetShare(ctx, partner, partnerCard.ID, home.ID, model.VisibilityReportsOnly); err != nil {
		t.Fatal(err)
	}
	lowered, err := a.reports.ReportsSummary(ctx, householdBook(t, a, owner), q)
	if err != nil {
		t.Fatal(err)
	}
	wantDecimal(t, "reports-only card income", lowered.Income, "11500")
	wantDecimal(t, "reports-only card spending", lowered.Spending, "4776")
	wantDecimal(t, "reports-only card net", lowered.Net, "6724")
	if len(lowered.Groups) != 5 {
		t.Errorf("reports-only card groups = %d, want 5", len(lowered.Groups))
	}
	afterLower := namedMerchants(owner)
	if len(afterLower) != 3 || afterLower[2].Merchant != service.ReportsOnlyMerchant || afterLower[2].Amount != "3191" || !afterLower[2].ReportsOnly {
		t.Errorf("merchant ranking after lowering = %+v, want two named merchants and a 3191 reports-only row", afterLower)
	}
	for _, row := range afterLower {
		if row.Merchant == "Partner travel" {
			t.Errorf("merchant ranking still names a lowered merchant: %+v", afterLower)
		}
	}

	// Making the card private removes it from every total.
	if _, err := a.households.SetShare(ctx, partner, partnerCard.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	privateCard, err := a.reports.ReportsSummary(ctx, householdBook(t, a, owner), q)
	if err != nil {
		t.Fatal(err)
	}
	wantDecimal(t, "private card income", privateCard.Income, "3200")
	wantDecimal(t, "private card spending", privateCard.Spending, "1696")
	wantDecimal(t, "private card net", privateCard.Net, "1504")
	if len(privateCard.Groups) != 4 {
		t.Errorf("private card groups = %d, want 4", len(privateCard.Groups))
	}

	// With only reports-only accounts left, totals still cover them, no
	// merchant is named, and coverage dates still follow those accounts.
	if _, err := a.households.SetShare(ctx, owner, checking.ID, home.ID, model.VisibilityReportsOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := a.households.SetShare(ctx, partner, partnerSavings.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	reportsOnly, err := a.reports.ReportsSummary(ctx, householdBook(t, a, owner), q)
	if err != nil {
		t.Fatal(err)
	}
	wantDecimal(t, "reports-only income", reportsOnly.Income, "3200")
	wantDecimal(t, "reports-only spending", reportsOnly.Spending, "1585")
	if len(reportsOnly.Groups) != 3 || reportsOnly.HistoryFrom == nil || *reportsOnly.HistoryFrom != "2026-12-01" || reportsOnly.FlowsFrom == nil || *reportsOnly.FlowsFrom != "2026-12-01" {
		t.Errorf("reports-only-only book = %+v", reportsOnly)
	}
	onlyRest := namedMerchants(owner)
	if len(onlyRest) != 1 || onlyRest[0].Merchant != service.ReportsOnlyMerchant || onlyRest[0].Amount != "1585" || !onlyRest[0].ReportsOnly {
		t.Errorf("reports-only-only merchant ranking = %+v, want the single total row", onlyRest)
	}
	var options service.ReportOptions
	a.get(t, owner, "/reports/options?scope=household", &options)
	if len(options.Categories) != 3 || len(options.Merchants) != 0 || len(options.Accounts) != 0 {
		t.Errorf("reports-only-only options = %+v, want three categories and no names", options)
	}
	var recurring []service.RecurringItem
	recBody := a.get(t, owner, "/dashboard/recurring?scope=household", &recurring)
	if len(recurring) != 0 || strings.Contains(recBody, "Savings shop") || strings.Contains(recBody, "Town Market") {
		t.Errorf("reports-only-only recurring = %s", recBody)
	}

	// Once every share is gone the book is empty, with no coverage.
	if _, err := a.households.SetShare(ctx, owner, checking.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	empty, err := a.reports.ReportsSummary(ctx, householdBook(t, a, owner), q)
	if err != nil {
		t.Fatal(err)
	}
	if empty.HistoryFrom != nil || empty.FlowsFrom != nil || len(empty.Groups) != 0 || !empty.Complete || len(empty.Trend[0].Parts) != 0 {
		t.Errorf("empty book = %+v, want no coverage and no groups", empty)
	}
	wantDecimal(t, "empty income", empty.Income, "0")
	wantDecimal(t, "empty spending", empty.Spending, "0")
	raw, _ := json.Marshal(empty)
	if strings.Contains(string(raw), `"count"`) || strings.Contains(string(raw), `"missing"`) {
		t.Errorf("empty JSON = %s", raw)
	}
}

// TestHouseholdReports_MissingRateIsPartialWithoutCurrencyDetail checks that
// a shared book says its totals are partial when a rate is missing, without
// naming the original currency, the transaction or how many.
func TestHouseholdReports_MissingRateIsPartialWithoutCurrencyDetail(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, partner := seedUser(t, db, "miss-owner"), seedUser(t, db, "miss-partner")
	a.family(t, owner, partner)
	eur := testutil.LookupAssetID(t, db, "EUR", "fiat")
	u := testutil.LookupUSDAssetID(t, db)
	acct := seedAccount(t, db, owner, "Shared euro")
	if err := db.Model(&model.Account{}).Where("id = ?", acct.ID).Update("primary_quote_asset_id", eur).Error; err != nil {
		t.Fatal(err)
	}
	a.share(t, acct, model.VisibilityFullRead)
	dining := seedCategory(t, db, "Shared dining")
	day := time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC)
	tx := seedSharedTxn(t, db, acct, dining, "Le Jardin", day, "-68")
	if tx.AssetID != eur {
		t.Fatalf("shared euro transaction asset = %d, want %d", tx.AssetID, eur)
	}
	// A rate that exists only after the trade day does not convert it.
	insertPrice(t, db, eur, u, "1.2", day.AddDate(0, 0, 5))

	sum, err := a.reports.ReportsSummary(t.Context(), householdBook(t, a, owner), service.ReportQuery{
		From: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), Every: service.EveryMonth,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Complete || !sum.IncomeComplete || sum.SpendingComplete {
		t.Errorf("complete flags = %v/%v/%v, want income true and the rest false", sum.Complete, sum.IncomeComplete, sum.SpendingComplete)
	}
	wantDecimal(t, "unconverted shared spending", sum.Spending, "0")
	if len(sum.Missing) != 0 || sum.Count != 0 {
		t.Errorf("shared summary carried missing %+v or count %d", sum.Missing, sum.Count)
	}
	if len(sum.Groups) != 1 || sum.Groups[0].Name != "Shared dining" || sum.Groups[0].SpendingComplete || sum.Groups[0].Count != 0 {
		t.Errorf("shared groups = %+v, want one partial category without count", sum.Groups)
	}
	if len(sum.Trend) != 1 || sum.Trend[0].SpendingComplete || len(sum.Trend[0].Parts) != 1 || sum.Trend[0].Parts[0].SpendingComplete {
		t.Errorf("shared trend = %+v, want partial spending without parts detail", sum.Trend)
	}
	raw, _ := json.Marshal(sum)
	for _, forbidden := range []string{`"missing"`, `"count"`, "EUR", "68", "Le Jardin"} {
		if strings.Contains(string(raw), forbidden) {
			t.Errorf("shared missing-rate JSON leaks %q: %s", forbidden, raw)
		}
	}
}

func TestHouseholdReports_HistoryFollowsSharingOnOneConnection(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, reader := seedUser(t, db, "history-owner"), seedUser(t, db, "history-reader")
	a.family(t, owner, reader)
	shared := seedAccount(t, db, owner, "Shared portfolio")
	other := seedAccount(t, db, owner, "Other portfolio")
	for _, acct := range []*model.Account{shared, other} {
		if err := db.Model(acct).Updates(map[string]any{
			"account_type": "investment", "plaid_item_id": fmt.Sprintf("history-%d", owner),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	a.share(t, shared, model.VisibilityFullRead)
	usd := testutil.LookupUSDAssetID(t, db)
	early := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	later := early.AddDate(0, 1, 0)
	report := &model.AccountBalanceObservation{
		UserID: owner, AccountID: shared.ID, AssetID: usd, Source: "plaid", AsOf: later, ObservedQuantity: decimal.NewFromInt(100),
	}
	create(t, db, report)
	t.Cleanup(func() { db.Delete(report) })
	opening := &model.Transaction{
		UserID: owner, AccountID: shared.ID, AssetID: usd, TransactionDate: later, Amount: report.ObservedQuantity,
		Kind: model.KindOpeningBalance, Source: "system", CausedByObservationID: &report.ID,
	}
	activity := &model.Transaction{
		UserID: owner, AccountID: other.ID, AssetID: usd, TransactionDate: early, Amount: decimal.NewFromInt(10),
		Kind: model.KindFlow, Source: "plaid",
	}
	for _, tx := range []*model.Transaction{opening, activity} {
		create(t, db, tx)
		t.Cleanup(func() { db.Unscoped().Delete(tx) })
	}

	q := service.ReportQuery{From: early, To: later.AddDate(0, 1, 0), Every: service.EveryMonth}
	for _, step := range []struct {
		visibility string
		want       time.Time
	}{
		{model.VisibilityPrivate, later},
		{model.VisibilityFullRead, early},
		{model.VisibilityReportsOnly, early},
	} {
		t.Run(step.visibility, func(t *testing.T) {
			a.share(t, other, step.visibility)
			sum, err := a.reports.ReportsSummary(t.Context(), householdBook(t, a, reader), q)
			if err != nil {
				t.Fatal(err)
			}
			if sum.HistoryFrom == nil {
				t.Fatal("missing history_from for the shared opening")
			}
			if want := step.want.Format(time.DateOnly); *sum.HistoryFrom != want {
				t.Errorf("history_from = %s, want %s", *sum.HistoryFrom, want)
			}
		})
	}
}
