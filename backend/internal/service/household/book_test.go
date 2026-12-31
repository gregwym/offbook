package household_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// reportPaths is every report of a book. A report added to DashboardHandler
// belongs here too.
var reportPaths = []string{
	"/dashboard/summary", "/dashboard/accounts", "/dashboard/account-changes?from=2026-01-01", "/dashboard/allocation", "/dashboard/net-worth?" + testutil.LastMonths(3),
	"/dashboard/cash-flow?" + testutil.LastMonths(3), "/dashboard/spend-by-category",
	"/dashboard/top-merchants", "/dashboard/recurring", "/budgets/spend", "/budgets/summary",
}

func shared(path string) string {
	if strings.Contains(path, "?") {
		return path + "&scope=household"
	}
	return path + "?scope=household"
}

// Every report of a household counts every shared account and no private
// one. An account shared for reports only counts its numbers, while its
// merchants, merchants' names, holdings and line detail stay with its owner;
// only a fully readable account names them.
func TestHouseholdReportsShowOnlyWhatIsShared(t *testing.T) {
	a, db := newApp(t), testutil.OpenTestDB(t)
	owner, partner, stranger := seedUser(t, db, "owner"), seedUser(t, db, "partner"), seedUser(t, db, "stranger")
	home := a.family(t, owner, partner)
	a.family(t, stranger)
	usd := testutil.LookupUSDAssetID(t, db)
	food, savings, secret := seedCategory(t, db, "Shared food"), seedCategory(t, db, "Savings"), seedCategory(t, db, "SECRET category")

	account := func(userID int64, name, visibility, balance string) *model.Account {
		acct := seedAccount(t, db, userID, name)
		hold(t, db, acct, usd, balance)
		if visibility != "" {
			a.share(t, acct, visibility)
		}
		return acct
	}
	full := account(owner, "Joint", model.VisibilityFullRead, "1000")
	partnerFull := account(partner, "Partner card", model.VisibilityFullRead, "200")
	balanceOnly := account(partner, "Partner savings", model.VisibilityReportsOnly, "30")
	private := account(partner, "SECRET private", "", "7777")
	outside := seedAccount(t, db, stranger, "SECRET outside")
	hold(t, db, outside, usd, "8888")
	a.share(t, outside, model.VisibilityFullRead)

	// The balance-only account holds a stock without a price.
	hold(t, db, balanceOnly, seedAsset(t, db, "SECRETSTOCK", model.AssetKindEquity, usd), "3")

	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	spend := func(acct *model.Account, merchant string, category *model.Category, amount int64) {
		for back := range 4 { // four months, so the charge counts as recurring
			create(t, db, &model.Transaction{UserID: acct.UserID, AccountID: acct.ID, AssetID: usd, CategoryID: &category.ID,
				MerchantName: &merchant, Kind: model.KindFlow, Source: "manual",
				Amount: decimal.NewFromInt(-amount), TransactionDate: month.AddDate(0, -back, 0)})
		}
	}
	spend(full, "Joint market", food, 10)
	spend(partnerFull, "Partner market", food, 5)
	spend(balanceOnly, "Savings shop", savings, 111)
	spend(private, "SECRET private shop", secret, 222)
	create(t, db, &model.Transaction{UserID: partner, AccountID: balanceOnly.ID, AssetID: usd, Kind: model.KindFlow, Source: "manual",
		Amount: decimal.NewFromInt(-111), TransactionDate: month.AddDate(-1, 0, 0)})
	spend(outside, "SECRET outside shop", secret, 333)

	limit := func(plans repository.PlanOwner, category *model.Category) {
		if _, err := a.budgets.Create(t.Context(), plans, service.CreateBudgetInput{CategoryID: category.ID, Period: "monthly", Amount: decimal.NewFromInt(50)}); err != nil {
			t.Fatal(err)
		}
	}
	limit(repository.HouseholdOwner(home.ID), food)
	limit(repository.UserOwner(partner), secret)

	for _, reader := range []int64{owner, partner} {
		for _, path := range reportPaths {
			var ignored any
			body := a.get(t, reader, shared(path), &ignored)
			for _, forbidden := range []string{"SECRET", "Savings shop"} {
				if strings.Contains(body, forbidden) {
					t.Errorf("%s names %q, which is not shared by name: %s", path, forbidden, body)
				}
			}
			for _, amount := range []int64{222, 333, 7777, 8888} {
				if strings.Contains(body, fmt.Sprintf("%q", fmt.Sprint(amount))) {
					t.Errorf("%s includes the amount %d, which is not shared: %s", path, amount, body)
				}
			}
		}
		var merchants []service.MerchantSpendItem
		body := a.get(t, reader, "/dashboard/top-merchants?scope=household", &merchants)
		if len(merchants) != 3 || merchants[0].Merchant != "Joint market" || merchants[2].Merchant != service.ReportsOnlyMerchant ||
			merchants[2].Amount != "111" || !merchants[2].ReportsOnly {
			t.Errorf("top merchants for %d = %+v", reader, merchants)
		}
		if strings.Contains(body, "Savings shop") {
			t.Errorf("top merchants name a reports-only merchant: %s", body)
		}
		var summary service.DashboardSummary
		a.get(t, reader, "/dashboard/summary?scope=household", &summary)
		if summary.NetWorth != "1230" || summary.NetWorthComplete || len(summary.NetWorthUnpriced) != 0 ||
			summary.Spending != "126" || summary.AccountCount != 3 || summary.TransactionCount != 2 {
			t.Errorf("summary for %d: %+v", reader, summary)
		}
		// A reports-only account counts in coverage too: its year-old row
		// starts both the ledger history and the flow history.
		if first := month.AddDate(-1, 0, 0).Format(time.DateOnly); summary.HistoryFrom == nil || *summary.HistoryFrom != first ||
			summary.FlowsFrom == nil || *summary.FlowsFrom != first {
			t.Errorf("coverage for %d starts %v / %v, want %s", reader, summary.HistoryFrom, summary.FlowsFrom, first)
		}
		var accounts []service.AccountBalance
		a.get(t, reader, "/dashboard/accounts?scope=household", &accounts)
		if len(accounts) != 3 || accounts[0].OwnerUserID != owner || accounts[0].Visibility != model.VisibilityFullRead ||
			accounts[2].AccountID != balanceOnly.ID || accounts[2].Visibility != model.VisibilityReportsOnly || accounts[2].Balance != "30" || accounts[2].Complete {
			t.Errorf("accounts for %d: %+v", reader, accounts)
		}
		var budgets []service.BudgetSpend
		a.get(t, reader, "/budgets/spend?scope=household", &budgets)
		if len(budgets) != 1 || !budgets[0].Spent.Equal(decimal.NewFromInt(15)) {
			t.Errorf("budgets for %d: %+v", reader, budgets)
		}
	}

	// Each member's own reports still cover all of their accounts.
	var own service.DashboardSummary
	a.get(t, partner, "/dashboard/summary", &own)
	if own.AccountCount != 3 || own.Spending != "338" {
		t.Errorf("own summary: %+v", own)
	}

	loner := seedUser(t, db, "loner")
	for _, path := range reportPaths {
		if res := a.send(t, loner, http.MethodGet, shared(path), ""); res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "NO_HOUSEHOLD") {
			t.Errorf("%s without a household: HTTP %d %s", path, res.Code, res.Body)
		}
	}
	if res := a.send(t, owner, http.MethodGet, "/dashboard/summary?scope=everyone", ""); res.Code != http.StatusBadRequest {
		t.Errorf("unknown scope: HTTP %d", res.Code)
	}
}

// Contributors edit the household's budgets and goals, viewers only read them,
// and neither mix with personal plans or another household's.
func TestHouseholdPlans(t *testing.T) {
	a := newApp(t)
	owner, viewer, stranger := seedUser(t, a.db, "owner"), seedUser(t, a.db, "viewer"), seedUser(t, a.db, "stranger")
	a.family(t, owner)
	a.join(t, owner, viewer, model.RoleViewOnly)
	a.family(t, stranger)
	food := seedCategory(t, a.db, "Food")

	for _, plan := range []struct{ path, create, update string }{
		{"/budgets", fmt.Sprintf(`{"category_id":%d,"period":"weekly","amount":"80"}`, food.ID), `{"amount":"90"}`},
		{"/savings-goals", `{"name":"Trip","target_amount":"900"}`, `{"name":"Long trip"}`},
	} {
		do := func(userID int64, method, path, scope, body string, want int) string {
			t.Helper()
			res := a.send(t, userID, method, path+scope, body)
			if res.Code != want {
				t.Errorf("%s %s%s by %d: HTTP %d, want %d: %s", method, path, scope, userID, res.Code, want, res.Body)
			}
			return res.Body.String()
		}
		const shared = "?scope=household"
		do(viewer, http.MethodPost, plan.path, shared, plan.create, http.StatusForbidden)
		do(owner, http.MethodPost, plan.path, shared, plan.create, http.StatusCreated)
		var rows []struct{ ID int64 }
		a.get(t, viewer, plan.path+shared, &rows)
		if len(rows) != 1 {
			t.Fatalf("%s: a viewer should read it, got %+v", plan.path, rows)
		}
		one := fmt.Sprintf("%s/%d", plan.path, rows[0].ID)
		do(viewer, http.MethodPatch, one, shared, plan.update, http.StatusForbidden)
		do(viewer, http.MethodDelete, one, shared, "", http.StatusForbidden)
		do(stranger, http.MethodGet, one, shared, "", http.StatusNotFound)
		do(stranger, http.MethodPatch, one, shared, plan.update, http.StatusNotFound)
		do(owner, http.MethodGet, one, "", "", http.StatusNotFound)
		do(owner, http.MethodPatch, one, shared, plan.update, http.StatusOK)
		if plan.path == "/savings-goals" {
			do(viewer, http.MethodPost, one+"/contributions", shared, `{"amount":"5"}`, http.StatusForbidden)
			do(owner, http.MethodPost, one+"/contributions", shared, `{"amount":"5"}`, http.StatusOK)
			if body := do(viewer, http.MethodGet, one+"/contributions", shared, "", http.StatusOK); !strings.Contains(body, `"5"`) {
				t.Errorf("contributions: %s", body)
			}
		}
		do(owner, http.MethodDelete, one, shared, "", http.StatusNoContent)
		do(owner, http.MethodGet, one, shared, "", http.StatusNotFound)
	}
}
