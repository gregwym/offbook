package household_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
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
// only, groups and filters them by category, merchant and account like a
// personal one, and shows nothing of a private or outside account. Changing what
// is shared changes the next summary at once.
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
			sum.From != "2026-12-01" || sum.To != "2027-01-01" || sum.Count != 6 || len(sum.Missing) != 0 {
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
		for _, forbidden := range []string{"SECRET", `"missing"`, `"222"`, `"333"`} {
			if strings.Contains(text, forbidden) {
				t.Errorf("reader %d JSON leaks %q: %s", reader, forbidden, text)
			}
		}
	}

	// Merchants and accounts group and filter every shared account.
	book := householdBook(t, a, owner)
	grouped := func(groupBy string, filter service.ReportFilter) map[string]string {
		t.Helper()
		sum, err := a.reports.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, GroupBy: groupBy, Filter: filter})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, g := range sum.Groups {
			out[g.Name] = g.Spending
		}
		return out
	}
	if got, want := grouped(service.ReportByMerchant, service.ReportFilter{}), map[string]string{
		"Tide Design": "0", "Partner Studio": "0", "Town Market": "465", "Clover Club": "1120", "Partner travel": "3080", "Savings shop": "111",
	}; !maps.Equal(got, want) {
		t.Errorf("by merchant = %v, want %v", got, want)
	}
	if got, want := grouped(service.ReportByAccount, service.ReportFilter{}), map[string]string{
		"Joint checking": "1585", "Partner card": "3080", "Reports-only savings": "111",
	}; !maps.Equal(got, want) {
		t.Errorf("by account = %v, want %v", got, want)
	}
	if got, want := grouped(service.ReportByMerchant, service.ReportFilter{AccountIDs: []int64{partnerSavings.ID}}), map[string]string{"Savings shop": "111"}; !maps.Equal(got, want) {
		t.Errorf("reports-only account filter = %v, want %v", got, want)
	}
	for _, filter := range []service.ReportFilter{{AccountIDs: []int64{private.ID, outside.ID}}, {Merchants: []string{"SECRET private shop"}}} {
		if got := grouped(service.ReportByMerchant, filter); len(got) != 0 {
			t.Errorf("filter %+v reached a private account: %v", filter, got)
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

	// The merchant ranking names every shared merchant, whatever its level.
	merchants := func(reader int64) map[string]string {
		t.Helper()
		rows, err := a.reports.TopMerchants(ctx, householdBook(t, a, reader), from, to, 10)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, r := range rows {
			out[r.Merchant] = r.Amount
		}
		return out
	}
	ranking := map[string]string{"Partner travel": "3080", "Clover Club": "1120", "Town Market": "465", "Savings shop": "111"}
	for _, reader := range []int64{owner, partner} {
		if got := merchants(reader); !maps.Equal(got, ranking) {
			t.Errorf("merchant ranking for %d = %v, want %v", reader, got, ranking)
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

	// Lowering the partner's card to reports only changes no number and no
	// name of a summary.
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
	if got := merchants(owner); !maps.Equal(got, ranking) {
		t.Errorf("merchant ranking after lowering = %v, want %v", got, ranking)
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

	// With only reports-only accounts left, totals, merchants and coverage
	// dates still follow those accounts.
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
	if got, want := merchants(partner), map[string]string{"Clover Club": "1120", "Town Market": "465"}; !maps.Equal(got, want) {
		t.Errorf("merchant ranking with reports-only accounts = %v, want %v", got, want)
	}
	var options service.ReportOptions
	a.get(t, partner, "/reports/options?scope=household", &options)
	if len(options.Categories) != 3 || !slices.Equal(options.Merchants, []string{"Clover Club", "Tide Design", "Town Market"}) ||
		len(options.Accounts) != 1 || options.Accounts[0].Name != "Joint checking" {
		t.Errorf("options with reports-only accounts = %+v", options)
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
}

// TestHouseholdReports_MissingRateIsPartialAndNamed checks that
// a shared book says its totals are partial when a rate is missing, and how
// much is missing in which currency.
func TestHouseholdReports_MissingRateIsPartialAndNamed(t *testing.T) {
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
	if len(sum.Missing) != 1 || sum.Missing[0].Currency != "EUR" || sum.Missing[0].Spending != "68" {
		t.Errorf("shared summary missing = %+v, want 68 EUR", sum.Missing)
	}
	if len(sum.Groups) != 1 || sum.Groups[0].Name != "Shared dining" || sum.Groups[0].SpendingComplete {
		t.Errorf("shared groups = %+v, want one partial category without count", sum.Groups)
	}
	if len(sum.Trend) != 1 || sum.Trend[0].SpendingComplete || len(sum.Trend[0].Parts) != 1 || sum.Trend[0].Parts[0].SpendingComplete {
		t.Errorf("shared trend = %+v, want partial spending without parts detail", sum.Trend)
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
