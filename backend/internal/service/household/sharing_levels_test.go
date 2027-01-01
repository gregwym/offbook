package household_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func currentMonth() (time.Time, time.Time) {
	now := time.Now().UTC()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return from, from.AddDate(0, 1, 0)
}

// dayInMonth returns the given day of the month, capped at today so seeded
// rows never land after today on the first days of a month.
func dayInMonth(month time.Time, day int) time.Time {
	first := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, 0, min(day, time.Now().UTC().Day())-1)
}

func incomeCategory(t *testing.T, a *app) *model.Category {
	t.Helper()
	var c model.Category
	if err := a.db.Where("slug = ? AND deleted_at IS NULL", "income").First(&c).Error; err != nil {
		t.Fatalf("income category: %v", err)
	}
	return &c
}

// TestHouseholdSharingLevels_DiningSimulation walks the worked example from
// the spec: dining 600 fully readable plus 400 reports-only shows as 1,000 in
// the household report, fully readable lists 1,000 by name, and unsharing
// leaves only 600 with no trace of the private card.
func TestHouseholdSharingLevels_DiningSimulation(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner, partner := seedUser(t, db, "dine-owner"), seedUser(t, db, "dine-partner")
	home := a.family(t, owner, partner)
	dining := seedCategory(t, db, "Dining")
	from, to := currentMonth()
	day := dayInMonth(from, 5)

	read := seedAccount(t, db, owner, "Full card")
	other := seedAccount(t, db, partner, "Reports card")
	a.share(t, read, model.VisibilityFullRead)
	a.share(t, other, model.VisibilityReportsOnly)
	for i := range 4 {
		seedSharedTxn(t, db, read, dining, "Cafe Read", day.AddDate(0, 0, i), "-150")
	}
	seedSharedTxn(t, db, other, dining, "Cafe Quiet", day, "-400")

	sum := func() service.ReportSummary {
		t.Helper()
		var s service.ReportSummary
		a.get(t, owner, fmt.Sprintf("/reports/summary?scope=household&interval=month&from=%s&to=%s", from.Format(time.DateOnly), to.Format(time.DateOnly)), &s)
		return s
	}
	check := func(wantDining string, groups int) service.ReportSummary {
		t.Helper()
		s := sum()
		wantDecimal(t, "household dining", s.Spending, wantDining)
		g := householdGroups(&s)
		if got := g[fmt.Sprintf("category:%d", dining.ID)].Spending; got != wantDining {
			t.Errorf("dining group = %s, want %s", got, wantDining)
		}
		if len(s.Groups) != groups {
			t.Errorf("groups = %+v, want %d", s.Groups, groups)
		}
		return s
	}
	check("1000", 1)

	// Both cards' merchants count by name, whatever level they are shared at.
	merchants := func() []service.MerchantSpendItem {
		t.Helper()
		var rows []service.MerchantSpendItem
		a.get(t, owner, fmt.Sprintf("/dashboard/top-merchants?scope=household&from=%s&to=%s", from.Format(time.DateOnly), to.Format(time.DateOnly)), &rows)
		return rows
	}
	named := merchants()
	if len(named) != 2 || named[0].Merchant != "Cafe Read" || named[0].Amount != "600" || named[1].Merchant != "Cafe Quiet" || named[1].Amount != "400" {
		t.Errorf("merchants before change = %+v", named)
	}
	if _, err := a.households.SetShare(ctx, partner, other.ID, home.ID, model.VisibilityFullRead); err != nil {
		t.Fatal(err)
	}
	check("1000", 1)
	named = merchants()
	if len(named) != 2 || named[0].Merchant != "Cafe Read" || named[0].Amount != "600" || named[1].Merchant != "Cafe Quiet" || named[1].Amount != "400" {
		t.Errorf("merchants after full read = %+v", named)
	}
	// Unsharing the second card drops its 400 and every trace of its name.
	if _, err := a.households.SetShare(ctx, partner, other.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	s := check("600", 1)
	raw, _ := json.Marshal(s)
	if strings.Contains(string(raw), "Cafe Quiet") || strings.Contains(string(raw), "400") {
		t.Errorf("private card left a trace: %s", raw)
	}
	named = merchants()
	if len(named) != 1 || named[0].Merchant != "Cafe Read" || named[0].Amount != "600" {
		t.Errorf("merchants after unshare = %+v", named)
	}
}

// TestHouseholdSharingLevels_TotalsBoundariesAndWriteRejection checks every
// cell of the sharing table for the two shared levels and private, plus the
// household totals over all shared accounts.
func TestHouseholdSharingLevels_TotalsAndBoundaries(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner, partner := seedUser(t, db, "lv-owner"), seedUser(t, db, "lv-partner")
	home := a.family(t, owner, partner)
	usd := testutil.LookupUSDAssetID(t, db)
	income := incomeCategory(t, a)
	dining := seedCategory(t, db, "Dining")
	groceries := seedCategory(t, db, "Groceries")
	privateCat := seedCategory(t, db, "SECRET category")
	from, to := currentMonth()
	day := dayInMonth(from, 5)

	acct := func(user int64, name, balance, visibility string) *model.Account {
		x := seedAccount(t, db, user, name)
		hold(t, db, x, usd, balance)
		if visibility != "" {
			a.share(t, x, visibility)
		}
		return x
	}
	ownerChecking := acct(owner, "Owner Checking", "1000", model.VisibilityFullRead)
	ownerCard := acct(owner, "Owner Reports Card", "500", model.VisibilityReportsOnly)
	ownerPrivate := acct(owner, "SECRET Owner Private", "9000", "")
	partnerChecking := acct(partner, "Partner Checking", "300", model.VisibilityFullRead)
	partnerReports := acct(partner, "Partner Reports Savings", "200", model.VisibilityReportsOnly)

	seedSharedTxn(t, db, ownerChecking, income, "Owner Payroll", day, "2000")
	seedSharedTxn(t, db, ownerChecking, groceries, "Owner Grocer", day, "-300")
	seedSharedTxn(t, db, ownerCard, dining, "Hidden Bistro", day, "-200")
	seedSharedTxn(t, db, ownerPrivate, privateCat, "SECRET private shop", day, "-9999")
	seedSharedTxn(t, db, partnerChecking, income, "Partner Payroll", day, "1000")
	seedSharedTxn(t, db, partnerChecking, dining, "Partner Bistro", day, "-300")
	seedSharedTxn(t, db, partnerReports, dining, "Quiet Cafe", day, "-400")

	budget := model.Budget{HouseholdID: &home.ID, CategoryID: dining.ID, Period: "monthly", Amount: decimal.NewFromInt(500), IsActive: true}
	if err := db.Create(&budget).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&budget) })

	// Book itself: shared accounts count; only fully readable ones and
	// the reader's own list transactions.
	book := householdBook(t, a, partner)
	for _, tc := range []struct {
		acct          *model.Account
		counts, lists bool
	}{
		{ownerChecking, true, true}, {ownerCard, true, false}, {ownerPrivate, false, false},
		{partnerChecking, true, true}, {partnerReports, true, true},
	} {
		if book.Counts(tc.acct.ID) != tc.counts || book.Lists(tc.acct.ID) != tc.lists {
			t.Errorf("book levels for %s: counts %t lists %t, want %t %t", tc.acct.Name, book.Counts(tc.acct.ID), book.Lists(tc.acct.ID), tc.counts, tc.lists)
		}
	}
	// Accounts: names, balances and levels for every shared account; private gone.
	for _, reader := range []int64{owner, partner} {
		var accounts []service.AccountBalance
		accountsBody := a.get(t, reader, "/dashboard/accounts?scope=household", &accounts)
		if len(accounts) != 4 || strings.Contains(accountsBody, "SECRET") || strings.Contains(accountsBody, "Owner Private") {
			t.Fatalf("reader %d accounts = %s", reader, accountsBody)
		}
		byID := map[int64]service.AccountBalance{}
		for _, x := range accounts {
			byID[x.AccountID] = x
		}
		if x := byID[ownerChecking.ID]; x.Balance != "1000" || x.Visibility != model.VisibilityFullRead || x.Name != "Owner Checking" {
			t.Errorf("reader %d owner checking = %+v", reader, x)
		}
		// Each reader may open their own account, whatever its level.
		level := map[bool]string{true: model.VisibilityFullRead, false: model.VisibilityReportsOnly}
		if x := byID[ownerCard.ID]; x.Balance != "500" || x.Visibility != level[reader == owner] || x.Name != "Owner Reports Card" {
			t.Errorf("reader %d reports card = %+v", reader, x)
		}
		if x := byID[partnerReports.ID]; x.Balance != "200" || x.Visibility != level[reader == partner] {
			t.Errorf("reader %d partner reports = %+v", reader, x)
		}

		// Summary: net worth, income and spending include both shared levels.
		var summary service.DashboardSummary
		summaryBody := a.get(t, reader, "/dashboard/summary?scope=household", &summary)
		if summary.NetWorth != "2000" || summary.Income != "3000" || summary.Spending != "1200" ||
			summary.AccountCount != 4 || summary.TransactionCount != 6 || !summary.NetWorthComplete {
			t.Errorf("reader %d household summary = %+v", reader, summary)
		}
		for _, forbidden := range []string{"Hidden Bistro", "Quiet Cafe", "SECRET", "Owner Private", "Owner Grocer"} {
			if strings.Contains(summaryBody, forbidden) {
				t.Errorf("reader %d summary leaks %q: %s", reader, forbidden, summaryBody)
			}
		}
		var byCategory []service.SpendByCategoryItem
		a.get(t, reader, "/dashboard/spend-by-category?scope=household", &byCategory)
		gotAmounts := map[string]string{}
		for _, row := range byCategory {
			gotAmounts[row.Name] = row.Amount
		}
		if gotAmounts["Dining"] != "900" || gotAmounts["Groceries"] != "300" || len(byCategory) != 2 {
			t.Errorf("reader %d spend by category = %+v", reader, byCategory)
		}
		var flow []service.CashFlowStep
		a.get(t, reader, fmt.Sprintf("/dashboard/cash-flow?scope=household&from=%s&to=%s&interval=month", from.Format(time.DateOnly), to.Format(time.DateOnly)), &flow)
		if len(flow) != 1 || flow[0].Outflow != "1200" || flow[0].Inflow != "3000" {
			t.Errorf("reader %d cash flow = %+v", reader, flow)
		}

		// Merchant ranking: every shared merchant, and nothing else.
		var merchants []service.MerchantSpendItem
		a.get(t, reader, fmt.Sprintf("/dashboard/top-merchants?scope=household&from=%s&to=%s", from.Format(time.DateOnly), to.Format(time.DateOnly)), &merchants)
		ranking := map[string]string{}
		for _, m := range merchants {
			ranking[m.Merchant] = m.Amount
		}
		if want := map[string]string{"Quiet Cafe": "400", "Owner Grocer": "300", "Partner Bistro": "300", "Hidden Bistro": "200"}; !maps.Equal(ranking, want) {
			t.Errorf("reader %d merchant ranking = %v, want %v", reader, ranking, want)
		}

		// Budgets count spending on every shared account.
		var budgetSpend []service.BudgetSpend
		a.get(t, reader, fmt.Sprintf("/budgets/spend?scope=household&on=%s", day.Format(time.DateOnly)), &budgetSpend)
		totalSpent := decimal.Zero
		for _, b := range budgetSpend {
			totalSpent = totalSpent.Add(b.Spent)
		}
		if len(budgetSpend) != 1 || !totalSpent.Equal(decimal.NewFromInt(900)) {
			t.Errorf("reader %d household budget spend = %+v, want 900", reader, budgetSpend)
		}

		// Reports: category totals over both levels.
		var rep service.ReportSummary
		repBody := a.get(t, reader, fmt.Sprintf("/reports/summary?scope=household&interval=month&from=%s&to=%s", from.Format(time.DateOnly), to.Format(time.DateOnly)), &rep)
		wantDecimal(t, "reports income", rep.Income, "3000")
		wantDecimal(t, "reports spending", rep.Spending, "1200")
		groups := householdGroups(&rep)
		wantDecimal(t, "reports dining", groups[fmt.Sprintf("category:%d", dining.ID)].Spending, "900")
		wantDecimal(t, "reports groceries", groups[fmt.Sprintf("category:%d", groceries.ID)].Spending, "300")
		if len(groups) != 3 || groups[fmt.Sprintf("category:%d", privateCat.ID)].Name != "" {
			t.Errorf("reader %d reports groups = %+v", reader, rep.Groups)
		}
		if strings.Contains(repBody, "SECRET") {
			t.Errorf("reader %d report leaks a private account: %s", reader, repBody)
		}
		var options service.ReportOptions
		optionsBody := a.get(t, reader, "/reports/options?scope=household", &options)
		if len(options.Categories) != 3 || len(options.Accounts) != 4 || len(options.Merchants) != 6 || len(options.Tags) != 0 {
			t.Errorf("reader %d options = %+v", reader, options)
		}
		if strings.Contains(optionsBody, "SECRET") {
			t.Errorf("reader %d options leak a private account: %s", reader, optionsBody)
		}
	}

	// The dining detail equals the summary dining total. The partner reads the
	// rows of both of their own accounts, and the other member's reports-only
	// card adds one unlisted amount.
	detailPath := fmt.Sprintf("/reports/transactions?scope=household&from=%s&to=%s&direction=spending", from.Format(time.DateOnly), to.Format(time.DateOnly))
	read := func(query string) service.ReportDetails {
		t.Helper()
		var out service.ReportDetails
		res := a.send(t, partner, http.MethodGet, detailPath+query, "")
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &out) != nil {
			t.Fatalf("shared detail %s: HTTP %d %s", query, res.Code, res.Body)
		}
		return out
	}
	diningDetail := read(fmt.Sprintf("&group_key=category:%d", dining.ID))
	if diningDetail.Total != 2 || len(diningDetail.Data) != 2 || diningDetail.AmountTotal != "900" ||
		diningDetail.ReportsOnlyAmount == nil || *diningDetail.ReportsOnlyAmount != "200" {
		t.Errorf("shared dining detail = %+v", diningDetail)
	}
	for _, row := range diningDetail.Data {
		if row.Merchant != "Partner Bistro" && row.Merchant != "Quiet Cafe" {
			t.Errorf("shared dining detail lists another member's reports-only row: %+v", row)
		}
	}
	// The same merchant behind its ranking row: an amount, and no row.
	bistro := read("&group_by=merchant&group_key=merchant:Hidden+Bistro")
	if bistro.Total != 0 || len(bistro.Data) != 0 || bistro.AmountTotal != "200" || bistro.ReportsOnlyAmount == nil || *bistro.ReportsOnlyAmount != "200" {
		t.Errorf("reports-only merchant detail = %+v, want 200 without rows", bistro)
	}

	// Data unchanged: no member write changed anything.
	_ = ctx
	_ = home
	var reloaded model.Account
	if err := db.First(&reloaded, ownerCard.ID).Error; err != nil || reloaded.Name != "Owner Reports Card" {
		t.Errorf("account changed: %+v %v", reloaded, err)
	}
}

// TestHouseholdSharingLevels_OldValuesAndNextReadChanges covers the old
// values from a pre-upgrade page, changing levels, hiding and leaving.
func TestHouseholdSharingLevels_OldValuesAndNextReadChanges(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner, partner := seedUser(t, db, "chg-owner"), seedUser(t, db, "chg-partner")
	home := a.family(t, owner, partner)
	dining := seedCategory(t, db, "Dining")
	from, to := currentMonth()
	day := dayInMonth(from, 5)

	card := seedAccount(t, db, partner, "Partner Card")
	a.share(t, card, model.VisibilityFullRead)
	seedSharedTxn(t, db, card, dining, "Partner Cafe", day, "-50")

	// Old values from an open page are refused, the share keeps its level,
	// and the message asks to refresh.
	for _, old := range []string{"balance_only", "balance_and_txns"} {
		res := a.send(t, partner, http.MethodPut, fmt.Sprintf("/accounts/%d/shares", card.ID), fmt.Sprintf(`{"household_id":%d,"visibility":%q}`, home.ID, old))
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "refresh") {
			t.Errorf("old value %s: HTTP %d %s, want 400 asking to refresh", old, res.Code, res.Body)
		}
		var shares []model.AccountShare
		if err := db.Where("account_id = ?", card.ID).Find(&shares).Error; err != nil || len(shares) != 1 || shares[0].Visibility != model.VisibilityFullRead {
			t.Errorf("after old value %s shares = %+v err %v, want still full_read", old, shares, err)
		}
	}
	// An old value on a private account also stores nothing.
	privateAcct := seedAccount(t, db, partner, "Partner Private")
	res := a.send(t, partner, http.MethodPut, fmt.Sprintf("/accounts/%d/shares", privateAcct.ID), fmt.Sprintf(`{"household_id":%d,"visibility":"balance_only"}`, home.ID))
	if res.Code != http.StatusBadRequest {
		t.Errorf("old value on private account: HTTP %d %s", res.Code, res.Body)
	}
	var count int64
	if err := db.Model(&model.AccountShare{}).Where("account_id = ?", privateAcct.ID).Count(&count).Error; err != nil || count != 0 {
		t.Errorf("old value stored a share: count %d err %v", count, err)
	}

	// Full read: the merchant is named.
	var merchants []service.MerchantSpendItem
	merchantPath := fmt.Sprintf("/dashboard/top-merchants?scope=household&from=%s&to=%s", from.Format(time.DateOnly), to.Format(time.DateOnly))
	a.get(t, owner, merchantPath, &merchants)
	if len(merchants) != 1 || merchants[0].Merchant != "Partner Cafe" || merchants[0].Amount != "50" {
		t.Fatalf("merchants while full read = %+v", merchants)
	}

	// Lowering to reports only keeps the merchant: only single entries go.
	if _, err := a.households.SetShare(ctx, partner, card.ID, home.ID, model.VisibilityReportsOnly); err != nil {
		t.Fatal(err)
	}
	a.get(t, owner, merchantPath, &merchants)
	if len(merchants) != 1 || merchants[0].Merchant != "Partner Cafe" || merchants[0].Amount != "50" {
		t.Errorf("merchants after lowering = %+v", merchants)
	}
	var summary service.DashboardSummary
	a.get(t, owner, "/dashboard/summary?scope=household", &summary)
	if summary.Spending != "50" {
		t.Errorf("spending after lowering = %s, want 50", summary.Spending)
	}

	// Raising back to full read brings the name back on the next read.
	if _, err := a.households.SetShare(ctx, partner, card.ID, home.ID, model.VisibilityFullRead); err != nil {
		t.Fatal(err)
	}
	a.get(t, owner, merchantPath, &merchants)
	if len(merchants) != 1 || merchants[0].Merchant != "Partner Cafe" {
		t.Errorf("merchants after raising = %+v", merchants)
	}

	// Hiding the account removes it and its spending on the next read.
	if err := db.Model(&model.Account{}).Where("id = ?", card.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	a.get(t, owner, merchantPath, &merchants)
	if len(merchants) != 0 {
		t.Errorf("merchants after hiding = %+v, want none", merchants)
	}
	a.get(t, owner, "/dashboard/summary?scope=household", &summary)
	if summary.Spending != "0" || summary.AccountCount != 0 {
		t.Errorf("summary after hiding = %+v, want empty", summary)
	}
	if err := db.Model(&model.Account{}).Where("id = ?", card.ID).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}

	// Leaving removes the member's accounts from every household page at once.
	if err := a.households.Leave(ctx, partner, home.ID); err != nil {
		t.Fatal(err)
	}
	a.get(t, owner, merchantPath, &merchants)
	if len(merchants) != 0 {
		t.Errorf("merchants after leaving = %+v, want none", merchants)
	}
	var accounts []service.AccountBalance
	accountsBody := a.get(t, owner, "/dashboard/accounts?scope=household", &accounts)
	if len(accounts) != 0 || strings.Contains(accountsBody, "Partner Card") {
		t.Errorf("accounts after leaving = %s", accountsBody)
	}
	a.get(t, owner, "/dashboard/summary?scope=household", &summary)
	if summary.Spending != "0" || summary.NetWorth != "0" {
		t.Errorf("summary after leaving = %+v, want empty", summary)
	}
}

// TestHouseholdSharingLevels_RecurringAndMerchantBoundary checks that recurring
// charges and merchant ranks cover every shared account, whatever its level, and
// drop an account that stops being shared.
func TestHouseholdSharingLevels_RecurringAndMerchantBoundary(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner := seedUser(t, db, "rec-owner")
	reader := seedUser(t, db, "rec-reader")
	home := a.family(t, owner, reader)
	dining := seedCategory(t, db, "Dining")
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	from, to := currentMonth()

	full := seedAccount(t, db, owner, "Full checking")
	quiet := seedAccount(t, db, owner, "Reports card")
	a.share(t, full, model.VisibilityFullRead)
	a.share(t, quiet, model.VisibilityReportsOnly)
	for back := range 4 {
		seedSharedTxn(t, db, full, dining, "Visible Gym", dayInMonth(month.AddDate(0, -back, 0), 5), "-20")
		seedSharedTxn(t, db, quiet, dining, "Hidden Sub", dayInMonth(month.AddDate(0, -back, 0), 9), "-30")
	}
	var items []service.RecurringItem
	a.get(t, reader, "/dashboard/recurring?scope=household", &items)
	if len(items) != 2 || items[0].Occurrences != 4 || items[1].Occurrences != 4 {
		t.Errorf("recurring = %+v, want Visible Gym and Hidden Sub", items)
	}
	var merchants []service.MerchantSpendItem

	// The same merchant on both levels is one row.
	same := seedAccount(t, db, reader, "Reader card")
	a.share(t, same, model.VisibilityReportsOnly)
	seedSharedTxn(t, db, full, dining, "Corner Cafe", dayInMonth(from, 10), "-80")
	seedSharedTxn(t, db, same, dining, "Corner Cafe", dayInMonth(from, 10), "-40")
	a.get(t, reader, fmt.Sprintf("/dashboard/top-merchants?scope=household&from=%s&to=%s", from.Format(time.DateOnly), to.Format(time.DateOnly)), &merchants)
	total, rows := decimal.Zero, map[string]string{}
	for _, m := range merchants {
		total = total.Add(decimal.RequireFromString(m.Amount))
		rows[m.Merchant] = m.Amount
	}
	if want := map[string]string{"Corner Cafe": "120", "Hidden Sub": "30", "Visible Gym": "20"}; !maps.Equal(rows, want) {
		t.Errorf("merchant rows = %v, want %v", rows, want)
	}
	var summary service.DashboardSummary
	a.get(t, reader, "/dashboard/summary?scope=household", &summary)
	if total.String() != summary.Spending {
		t.Errorf("merchant rows sum to %s, spending is %s", total, summary.Spending)
	}

	// Only reports-only spending left.
	if _, err := a.households.SetShare(ctx, owner, full.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	a.get(t, reader, fmt.Sprintf("/dashboard/top-merchants?scope=household&from=%s&to=%s", from.Format(time.DateOnly), to.Format(time.DateOnly)), &merchants)
	if len(merchants) != 2 || merchants[0].Merchant != "Corner Cafe" || merchants[0].Amount != "40" || merchants[1].Merchant != "Hidden Sub" {
		t.Errorf("reports-only merchant rank = %+v, want Corner Cafe 40 and Hidden Sub 30", merchants)
	}
	a.get(t, reader, "/dashboard/summary?scope=household", &summary)
	if summary.Spending != "70" {
		t.Errorf("reports-only-only spending = %s, want 70", summary.Spending)
	}
	a.get(t, reader, "/dashboard/recurring?scope=household", &items)
	if len(items) != 1 || items[0].Merchant != "Hidden Sub" {
		t.Errorf("reports-only recurring = %+v, want Hidden Sub", items)
	}
}

// TestHouseholdInvestments_Levels checks that investment totals cover every
// holdings and returns
// cover every shared account, while activity lists only the reader's own accounts
// and fully visible ones.
func TestHouseholdInvestments_Levels(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner, partner := seedUser(t, db, "inv-owner"), seedUser(t, db, "inv-partner")
	home := a.family(t, owner, partner)
	usd := testutil.LookupUSDAssetID(t, db)
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day0 := today.AddDate(0, 0, -20)
	day1 := today.AddDate(0, 0, -1)
	query := fmt.Sprintf("from=%s&to=%s&interval=day", day0.Format(time.DateOnly), day1.AddDate(0, 0, 1).Format(time.DateOnly))

	aaa := seedAsset(t, db, "FULLAAA", model.AssetKindEquity, usd)
	bbb := seedAsset(t, db, "REPORTBBB", model.AssetKindEquity, usd)
	ccc := seedAsset(t, db, "SECRETCCC", model.AssetKindEquity, usd)
	insertPrice(t, db, aaa, usd, "10", day0.Add(-time.Hour))
	insertPrice(t, db, aaa, usd, "12", day1)
	insertPrice(t, db, bbb, usd, "20", day0.Add(-time.Hour))
	insertPrice(t, db, bbb, usd, "22", day1)
	insertPrice(t, db, ccc, usd, "5", day0.Add(-time.Hour))

	invest := func(user int64, name, visibility string) *model.Account {
		x := seedAccount(t, db, user, name)
		if err := db.Model(x).Updates(map[string]any{"account_type": "investment", "primary_quote_asset_id": usd}).Error; err != nil {
			t.Fatal(err)
		}
		if visibility != "" {
			a.share(t, x, visibility)
		}
		return x
	}
	ledgerOpening := func(x *model.Account, asset int64, qty string, day time.Time) {
		tx := &model.Transaction{UserID: x.UserID, AccountID: x.ID, AssetID: asset, Amount: decimal.RequireFromString(qty),
			Kind: model.KindOpeningBalance, Source: "manual", TransactionDate: day}
		create(t, db, tx)
		t.Cleanup(func() { db.Unscoped().Delete(&model.Transaction{}, tx.ID) })
	}

	fullBroker := invest(owner, "Full Broker", model.VisibilityFullRead)
	ledgerOpening(fullBroker, usd, "100", day0)
	ledgerOpening(fullBroker, aaa, "10", day0)
	hold(t, db, fullBroker, usd, "100")
	hold(t, db, fullBroker, aaa, "10")

	reportBroker := invest(partner, "Report Broker", model.VisibilityReportsOnly)
	ledgerOpening(reportBroker, usd, "50", day0)
	ledgerOpening(reportBroker, bbb, "5", day0)
	hold(t, db, reportBroker, usd, "50")
	hold(t, db, reportBroker, bbb, "5")
	// Money that came and left the same day: entries without a change in value.
	var transfer model.Category
	if err := db.First(&transfer, "slug = 'transfer'").Error; err != nil {
		t.Fatal(err)
	}
	for _, broker := range []*model.Account{fullBroker, reportBroker} {
		seedSharedTxn(t, db, broker, &transfer, "Cash in", day1, "1")
		seedSharedTxn(t, db, broker, &transfer, "Cash out", day1, "-1")
	}

	privateBroker := invest(owner, "SECRET Broker", "")
	ledgerOpening(privateBroker, ccc, "7", day0)
	hold(t, db, privateBroker, ccc, "7")

	read := func(reader int64) (service.Portfolio, string) {
		t.Helper()
		var p service.Portfolio
		body := a.get(t, reader, "/dashboard/portfolio?scope=household&"+query, &p)
		return p, body
	}
	for _, reader := range []int64{owner, partner} {
		p, body := read(reader)
		// Totals: Full Broker 100+120 plus Report Broker 50+110 = 380;
		// gain: AAA 10*(12-10)=20 plus BBB 5*(22-20)=10 = 30.
		if p.End.String() != "380" || p.Gain.Total.String() != "30" || p.Return == nil {
			t.Errorf("reader %d portfolio totals end=%s gain=%s return=%v, want 380 / 30 / rate", reader, p.End, p.Gain.Total, p.Return)
		}
		hasSymbol := map[string]service.PortfolioHolding{}
		for _, h := range p.Holdings {
			hasSymbol[h.Symbol] = h
		}
		if len(p.Accounts) != 2 || hasSymbol["FULLAAA"].Symbol != "FULLAAA" || hasSymbol["REPORTBBB"].Quantity.String() != "5" || hasSymbol["SECRETCCC"].Symbol != "" {
			t.Errorf("reader %d accounts/holdings = %+v / %+v", reader, p.Accounts, p.Holdings)
		}
		for _, bad := range []string{"SECRETCCC", "SECRET Broker"} {
			if strings.Contains(body, bad) {
				t.Errorf("reader %d portfolio names %q: %s", reader, bad, body)
			}
		}
		var fullRow, reportRow *service.PortfolioAccount
		for i := range p.Accounts {
			switch p.Accounts[i].AccountID {
			case fullBroker.ID:
				fullRow = &p.Accounts[i]
			case reportBroker.ID:
				reportRow = &p.Accounts[i]
			}
		}
		if fullRow == nil || !fullRow.Selected || fullRow.Visibility != model.VisibilityFullRead || fullRow.Value.String() != "220" || fullRow.End.String() != "220" || fullRow.RecordsFrom == nil {
			t.Errorf("reader %d full broker row = %+v", reader, fullRow)
		}
		if reportRow == nil || !reportRow.Selected || reportRow.Visibility != map[bool]string{true: model.VisibilityFullRead, false: model.VisibilityReportsOnly}[reader == partner] ||
			reportRow.Value.String() != "160" || reportRow.End.String() != "160" || reportRow.RecordsFrom == nil || !reportRow.StartsWith {
			t.Errorf("reader %d reports-only broker row = %+v", reader, reportRow)
		}
		listed := map[int64]bool{}
		for _, a := range p.Activity {
			listed[a.AccountID] = true
		}
		if !listed[fullBroker.ID] || listed[reportBroker.ID] != (reader == partner) {
			t.Errorf("reader %d activity = %+v", reader, p.Activity)
		}
		// One reports-only account can be chosen like any other.
		var one service.Portfolio
		a.get(t, reader, fmt.Sprintf("/dashboard/portfolio?scope=household&account_id=%d&%s", reportBroker.ID, query), &one)
		if one.End.String() != "160" || len(one.Holdings) != 2 || (one.Activities > 0) != (reader == partner) {
			t.Errorf("reader %d, reports-only account alone: %+v", reader, one)
		}
		if res := a.send(t, reader, http.MethodGet, fmt.Sprintf("/dashboard/portfolio?scope=household&account_id=%d&%s", privateBroker.ID, query), ""); res.Code != http.StatusBadRequest {
			t.Errorf("reader %d asked for a private account: HTTP %d %s", reader, res.Code, res.Body)
		}
	}

	// Days that are over end with what the ledger held then: 100 + 10*10 of 100+100 and 50+100.
	var past service.Portfolio
	a.get(t, owner, fmt.Sprintf("/dashboard/portfolio?scope=household&from=%s&to=%s&interval=day", day0.Format(time.DateOnly), day1.Format(time.DateOnly)), &past)
	pastEnd, pastHeld := "", ""
	for _, row := range past.Accounts {
		if row.AccountID == fullBroker.ID {
			pastEnd = row.End.String()
		}
	}
	for _, h := range past.Holdings {
		if h.Symbol == "FULLAAA" {
			pastHeld = h.Quantity.String()
		}
	}
	if past.Current || past.End.String() != "350" || pastEnd != "200" || pastHeld != "10" {
		t.Errorf("past days: current=%t end=%s, full broker end=%s holds %s, want false / 350 / 200 / 10", past.Current, past.End, pastEnd, pastHeld)
	}

	// A missing price makes the totals incomplete and is named.
	if err := db.Where("asset_id = ? AND quote_asset_id = ?", bbb, usd).Delete(&model.Price{}).Error; err != nil {
		t.Fatal(err)
	}
	p, _ := read(owner)
	if p.Complete || len(p.Unpriced) != 1 || p.Unpriced[0].Symbol != "REPORTBBB" {
		t.Errorf("unpriced holding: complete=%t unpriced=%+v", p.Complete, p.Unpriced)
	}
	var summary service.DashboardSummary
	a.get(t, owner, "/dashboard/summary?scope=household", &summary)
	if summary.NetWorthComplete || len(summary.NetWorthUnpriced) != 1 || summary.NetWorthUnpriced[0].Symbol != "REPORTBBB" {
		t.Errorf("unpriced summary = %+v", summary)
	}

	// Unsharing the reports-only broker removes its value and account at once.
	if _, err := a.households.SetShare(ctx, partner, reportBroker.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	p, _ = read(owner)
	if p.End.String() != "220" || len(p.Accounts) != 1 || p.Accounts[0].AccountID != fullBroker.ID {
		t.Errorf("after unshare: end=%s accounts=%+v", p.End, p.Accounts)
	}
}

// TestHouseholdSharingLevels_ReportsOnlyCoverageDates keeps Insights cash flow,
// category trends and Reports All time covering reports-only accounts: their
// dates count like their numbers, while private accounts stay out. It is the
// regression case for a household whose shares are all reports-only.
func TestHouseholdSharingLevels_ReportsOnlyCoverageDates(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, partner := seedUser(t, db, "cov-owner"), seedUser(t, db, "cov-partner")
	_ = a.family(t, owner, partner)
	a.reports.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	income := incomeCategory(t, a)
	groceries := seedCategory(t, db, "Coverage Groceries")
	reports := seedAccount(t, db, partner, "Partner Reports Card")
	a.share(t, reports, model.VisibilityReportsOnly)
	private := seedAccount(t, db, owner, "Owner Private")
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }

	// The earliest rows are reports-only; a private account is older still and
	// must neither start nor supply any coverage.
	seedSharedTxn(t, db, reports, income, "Quiet Payroll", day(2, 27), "2500")
	seedSharedTxn(t, db, reports, groceries, "Quiet Market", day(3, 10), "-90")
	seedSharedTxn(t, db, reports, groceries, "Quiet Market", day(4, 10), "-120")
	seedSharedTxn(t, db, reports, groceries, "Quiet Market", day(5, 10), "-70")
	seedSharedTxn(t, db, private, groceries, "SECRET Private Market", day(1, 5), "-999")

	var summary service.DashboardSummary
	summaryBody := a.get(t, owner, "/dashboard/summary?scope=household", &summary)
	if summary.FlowsFrom == nil || *summary.FlowsFrom != "2026-02-27" || summary.HistoryFrom == nil || *summary.HistoryFrom != "2026-02-27" {
		t.Errorf("reports-only summary coverage = %v / %v, want 2026-02-27", summary.HistoryFrom, summary.FlowsFrom)
	}
	for _, forbidden := range []string{"Quiet Payroll", "Quiet Market", "SECRET"} {
		if strings.Contains(summaryBody, forbidden) {
			t.Errorf("reports-only summary names %q: %s", forbidden, summaryBody)
		}
	}

	var options service.ReportOptions
	optionsBody := a.get(t, owner, "/reports/options?scope=household", &options)
	if options.HistoryFrom == nil || *options.HistoryFrom != "2026-02-27" || options.FlowsFrom == nil || *options.FlowsFrom != "2026-02-27" {
		t.Errorf("reports-only options coverage = %v / %v, want 2026-02-27", options.HistoryFrom, options.FlowsFrom)
	}
	if !strings.Contains(optionsBody, "Quiet Market") || strings.Contains(optionsBody, "SECRET") {
		t.Errorf("options = %s, want the merchants of the reports-only account and nothing private", optionsBody)
	}

	// All time starts at history_from; the February income and March–May
	// spending are all inside it.
	var all service.ReportSummary
	allBody := a.get(t, owner, "/reports/summary?scope=household&interval=month&from=2026-02-01&to=2026-06-01", &all)
	wantDecimal(t, "reports-only all-time income", all.Income, "2500")
	wantDecimal(t, "reports-only all-time spending", all.Spending, "280")
	if all.HistoryFrom == nil || *all.HistoryFrom != "2026-02-27" || all.FlowsFrom == nil || *all.FlowsFrom != "2026-02-27" {
		t.Errorf("reports-only reports coverage = %v / %v, want 2026-02-27", all.HistoryFrom, all.FlowsFrom)
	}
	if strings.Contains(allBody, "Quiet") || strings.Contains(allBody, "SECRET") {
		t.Errorf("reports-only report names a merchant: %s", allBody)
	}

	var flow []service.CashFlowStep
	a.get(t, owner, "/dashboard/cash-flow?scope=household&from=2026-02-01&to=2026-06-01&interval=month", &flow)
	if len(flow) != 4 || flow[0].Inflow != "2500" || flow[0].Outflow != "0" ||
		flow[1].Outflow != "90" || flow[2].Outflow != "120" || flow[3].Outflow != "70" {
		t.Errorf("reports-only cash flow = %+v", flow)
	}

	// Feb–Apr are the history months: (0 + 90 + 120) / 3 = 70. With no
	// reports-only flow start, the average would have no earlier months.
	trend, err := a.reports.CategoryTrend(t.Context(), householdBook(t, a, owner), time.Time{}, 6)
	if err != nil {
		t.Fatal(err)
	}
	var groceriesTrend *service.CategoryTrendItem
	for i := range trend {
		if trend[i].CategoryID != nil && *trend[i].CategoryID == groceries.ID {
			groceriesTrend = &trend[i]
		}
	}
	if groceriesTrend == nil {
		t.Fatalf("groceries missing from category trend: %+v", trend)
	}
	if groceriesTrend.TrailingMonths != 3 || groceriesTrend.TrailingAverage != "70" {
		t.Errorf("reports-only category trend trailing = %s over %d months, want 70 over 3", groceriesTrend.TrailingAverage, groceriesTrend.TrailingMonths)
	}
}
