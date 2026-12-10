package household_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestSpendingReports_RefundInForeignCurrency(t *testing.T) {
	agg, db := newAggregator(t)
	owner := seedUser(t, db, "spend-owner")
	member := seedUser(t, db, "spend-member")
	outsider := seedUser(t, db, "spend-outsider")
	family := seedHouseholdRow(t, db, owner, "Travel", 30)
	addMember(t, db, family.ID, owner, model.RoleOwner, nil)
	addMember(t, db, family.ID, member, model.RoleContributor, nil)

	usd := testutil.LookupUSDAssetID(t, db)
	jpy := testutil.LookupAssetID(t, db, "JPY", "fiat")
	dollars := seedAccount(t, db, owner, "USD checking")
	yen := seedAccount(t, db, member, "JPY checking")
	if err := db.Model(yen).Update("primary_quote_asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}
	balanceOnly := seedAccount(t, db, owner, "Show balance")
	private := seedAccount(t, db, owner, "Private")
	setShare(t, db, dollars.ID, family.ID, model.VisibilityBalanceAndTxns)
	setShare(t, db, yen.ID, family.ID, model.VisibilityBalanceAndTxns)
	setShare(t, db, balanceOnly.ID, family.ID, model.VisibilityBalanceOnly)

	day := time.Date(2001, 1, 15, 0, 0, 0, 0, time.UTC)
	insertPrice(t, db, jpy, usd, "0.07", day.Add(time.Hour))
	category := model.Category{Name: "Travel food", Slug: "foreign-travel-food"}
	if err := db.Create(&category).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&category) })
	budget := model.Budget{HouseholdID: &family.ID, CategoryID: category.ID, Period: "monthly", Amount: decimal.NewFromInt(100), IsActive: true}
	if err := db.Create(&budget).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&budget) })
	personalBudget := model.Budget{UserID: &member, CategoryID: category.ID, Period: "monthly", Amount: decimal.NewFromInt(100), IsActive: true}
	if err := db.Create(&personalBudget).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&personalBudget) })
	book := func(date time.Time, account *model.Account, asset, quantity int64) int64 {
		t.Helper()
		row := model.Transaction{UserID: account.UserID, AccountID: account.ID, AssetID: asset, CategoryID: &category.ID,
			TransactionDate: date, Source: "manual", Amount: decimal.NewFromInt(quantity)}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(&row) })
		return row.ID
	}
	dollarPurchase := book(day, dollars, usd, -20)
	purchase := book(day, yen, jpy, -1000)
	for _, q := range []int64{-600, -400} {
		split := model.TransactionSplit{TransactionID: purchase, UserID: member, CategoryID: &category.ID, Amount: decimal.NewFromInt(q)}
		if err := db.Create(&split).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Delete(&split) })
	}
	book(day, yen, jpy, 200)
	book(day, balanceOnly, usd, -500)
	book(day, private, usd, -900)

	clock := func() time.Time { return day.Add(12 * time.Hour) }
	agg.SetClock(clock)
	value := valuation.NewService(repository.NewPositionRepository(db), repository.NewPriceRepository(db),
		repository.NewAssetRepository(db), repository.NewAccountRepository(db))
	personal := service.NewDashboardService(repository.NewDashboardRepository(db),
		repository.NewTransactionRepository(db), repository.NewUserRepository(db), value).WithAssetRepo(repository.NewAssetRepository(db))
	personal.SetClock(clock)
	router := gin.New()
	api := router.Group("/api/v1")
	handler.NewDashboardHandler(personal, nil).Register(api)
	handler.NewBudgetHandler(service.NewBudgetService(repository.NewBudgetRepository(db), repository.NewCategoryRepository(db))).Register(api)
	handler.NewHouseholdAggregatorHandler(agg, repository.NewHouseholdMemberRepository(db)).Register(api)

	reader := member
	read := func(t *testing.T, path string, list bool) map[string]json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), reader)))
		var response struct{ Data json.RawMessage }
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
		var row map[string]json.RawMessage
		if list {
			var rows []map[string]json.RawMessage
			if err := json.Unmarshal(response.Data, &rows); err != nil || len(rows) != 1 {
				t.Fatalf("expected one row, got %s", response.Data)
			}
			row = rows[0]
		} else if err := json.Unmarshal(response.Data, &row); err != nil {
			t.Fatal(err)
		}
		return row
	}

	check := func(t *testing.T, priced bool) {
		for _, tc := range []struct {
			path, field, want, partialWant, flag string
			list                                 bool
		}{
			{"/dashboard/category-trend?months=1", "this_month", "8", "0", "complete", true},
			{"/dashboard/top-merchants", "amount", "8", "0", "complete", true},
			{"/h/insights/category-trend?months=1", "this_month", "28", "20", "complete", true},
			{"/h/insights/top-merchants", "amount", "28", "20", "complete", true},
			{"/dashboard/spend-by-category", "amount", "8", "0", "complete", true},
			{"/dashboard/cash-flow?months=1", "outflow", "8", "0", "complete", true},
			{"/dashboard/summary", "spending", "8", "0", "flow_complete", false},
			{"/h/dashboard", "spending", "28", "20", "flow_complete", false},
			{"/h/insights/spend-by-category", "amount", "28", "20", "complete", true},
			{"/h/insights/cash-flow?months=1", "outflow", "28", "20", "complete", true},
			{"/h/budgets/summary", "spent_in_budgets", "28", "20", "spending_complete", false},
			{"/h/budgets/pace", "spent", "28", "20", "spending_complete", true},
			{"/budgets/summary?month=2001-01", "spent_in_budgets", "8", "0", "spending_complete", false},
			{fmt.Sprintf("/budgets/%d/spend?on=2001-01-15", personalBudget.ID), "spent", "8", "0", "spending_complete", false},
		} {
			t.Run(tc.path, func(t *testing.T) {
				row := read(t, tc.path, tc.list)
				if tc.path == "/dashboard/top-merchants" && string(row["count"]) != "2" ||
					tc.path == "/h/insights/top-merchants" && string(row["count"]) != "3" {
					t.Errorf("split transaction counted incorrectly: %s", row["count"])
				}
				var got decimal.Decimal
				raw, present := row[tc.field]
				if !present {
					t.Fatalf("missing %s: %s", tc.field, row)
				}
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
				want := tc.want
				if !priced {
					want = tc.partialWant
				}
				if !got.Equal(decimal.RequireFromString(want)) {
					t.Errorf("%s = %s; expected %s USD", tc.field, got, want)
				}
				flag := tc.flag
				if flag == "spending_complete" && string(row["currency"]) != `"USD"` {
					t.Errorf("budget currency = %s, want USD", row["currency"])
				}
				var complete bool
				if err := json.Unmarshal(row[flag], &complete); err != nil || complete != priced {
					t.Errorf("%s = %s, want %t", flag, row[flag], priced)
				}
				t.Logf("%s = %s USD, %s = %t", tc.field, got, flag, complete)
			})
		}
		t.Run("rank a USD merchant ahead of the yen purchase after conversion", func(t *testing.T) {
			tx := db.Model(&model.Transaction{}).Where("id = ?", dollarPurchase)
			if err := tx.Update("merchant_name", "Dollar market").Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := tx.Update("merchant_name", nil).Error; err != nil {
					t.Error(err)
				}
			})
			top := read(t, "/h/insights/top-merchants?limit=1", true)
			if string(top["merchant"]) != `"Dollar market"` || string(top["amount"]) != `"20"` || string(top["complete"]) != fmt.Sprint(priced) {
				t.Fatalf("rank 1: %v; want Dollar market at 20 USD, complete=%t", top, priced)
			}
		})
	}
	t.Run("only later same-day quote", func(t *testing.T) { check(t, false) })
	insertPrice(t, db, jpy, usd, "0.01", day.Add(-time.Hour))
	t.Run("historical quote with split purchase", func(t *testing.T) { check(t, true) })
	t.Run("visibility by reader", func(t *testing.T) {
		for _, id := range []int64{owner, member} {
			reader = id
			for _, path := range []string{"/h/dashboard", "/h/budgets/summary"} {
				data := read(t, path, false)
				field := "spending"
				if path == "/h/budgets/summary" {
					field = "total_spending"
				}
				if string(data[field]) != `"28"` {
					t.Fatalf("reader %d %s: %s", id, path, data[field])
				}
				t.Logf("reader %d %s: %s", id, path, data[field])
			}
		}
		reader = member
		for _, path := range []string{"/h/dashboard", "/h/budgets/summary", "/h/budgets/pace", "/h/insights/cash-flow"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req.WithContext(auth.WithUser(req.Context(), outsider)))
			if res.Code != http.StatusForbidden {
				t.Errorf("outsider %s: HTTP %d %s", path, res.Code, res.Body.String())
			}
		}
	})
	setCurrency := func(user, assetID int64) {
		t.Helper()
		if err := db.Model(&model.User{}).Where("id = ?", user).Update("primary_currency_asset_id", assetID).Error; err != nil {
			t.Fatal(err)
		}
	}
	checkLimit := func(t *testing.T, currency, budgeted, spent, remaining string) {
		t.Helper()
		for _, id := range []int64{owner, member} {
			reader = id
			summary := read(t, "/h/budgets/summary", false)
			card := read(t, "/h/budgets/pace", true)
			for field, want := range map[string]string{"currency": currency, "budgeted": budgeted, "available": budgeted, "spent_in_budgets": spent, "remaining": remaining} {
				if string(summary[field]) != fmt.Sprintf("%q", want) {
					t.Errorf("reader %d summary %s: got %s, want %s", id, field, summary[field], want)
				}
			}
			for field, want := range map[string]string{"currency": currency, "budget": budgeted, "available": budgeted, "spent": spent, "remaining": remaining, "pace": "0.28"} {
				if string(card[field]) != fmt.Sprintf("%q", want) {
					t.Errorf("reader %d card %s: got %s, want %s", id, field, card[field], want)
				}
			}
			if string(summary["spending_complete"]) != "true" || string(card["spending_complete"]) != "true" {
				t.Errorf("reader %d: expected complete budget", id)
			}
			t.Logf("reader %d: limit %s, spent %s, remaining %s %s, pace %s", id, card["budget"], card["spent"], card["remaining"], card["currency"], card["pace"])
		}
	}
	checkLimit(t, "USD", "100", "28", "72")
	setCurrency(owner, jpy)
	insertPrice(t, db, usd, jpy, "200", day.AddDate(0, 1, 0))
	t.Run("only future limit quote keeps the whole budget in USD", func(t *testing.T) {
		checkLimit(t, "USD", "100", "28", "72")
	})
	insertPrice(t, db, usd, jpy, "100", day.Add(-time.Hour))
	t.Run("existing limit after reporting currency switch", func(t *testing.T) {
		checkLimit(t, "JPY", "10000", "2800", "7200")
	})
	t.Run("household insight details use the household currency", func(t *testing.T) {
		for _, id := range []int64{owner, member} {
			reader = id
			for path, field := range map[string]string{"/h/insights/category-trend?months=1": "this_month", "/h/insights/top-merchants": "amount"} {
				row := read(t, path, true)
				if string(row[field]) != `"2800"` || string(row["complete"]) != "true" {
					t.Errorf("%s: %s=%s, complete=%s; want 2800 JPY and complete", path, field, row[field], row["complete"])
				}
			}
		}
	})
	setCurrency(owner, usd)
	t.Run("personal limit and alerts use the same reporting unit as spending", func(t *testing.T) {
		setCurrency(member, jpy)
		t.Cleanup(func() { setCurrency(member, usd) })
		reader = member
		summary := read(t, "/budgets/summary?month=2001-01", false)
		card := read(t, fmt.Sprintf("/budgets/%d/spend?on=2001-01-15", personalBudget.ID), false)
		if string(summary["currency"]) != `"JPY"` || string(summary["budgeted"]) != `"10000"` || string(summary["remaining"]) != `"9200"` ||
			string(card["limit"]) != `"10000"` || string(card["spent"]) != `"800"` || string(card["pct"]) != "0.08" {
			t.Fatalf("personal JPY budget: summary %+v card %+v", summary, card)
		}
		alerts, err := service.NewBudgetService(repository.NewBudgetRepository(db), repository.NewCategoryRepository(db)).
			WithNow(clock).Alerts(t.Context(), member)
		if err != nil || len(alerts) != 0 {
			t.Fatalf("8%% used must not trigger an alert: %+v, %v", alerts, err)
		}
	})
	t.Run("a missing rate from a prior month marks the carried balance partial", func(t *testing.T) {
		prior := day.AddDate(0, -1, 0)
		book(prior, yen, jpy, -300)
		if err := db.Model(&model.Budget{}).Where("id IN ?", []int64{budget.ID, personalBudget.ID}).
			Updates(map[string]any{"created_at": prior, "rollover": true}).Error; err != nil {
			t.Fatal(err)
		}
		checkCarry := func(want string, complete bool) {
			t.Helper()
			for _, tc := range []struct {
				path string
				list bool
			}{
				{"/h/budgets/pace", true}, {"/h/budgets/summary", false},
				{fmt.Sprintf("/budgets/%d/spend?on=2001-01-15", personalBudget.ID), false},
				{"/budgets/summary?month=2001-01", false},
			} {
				row := read(t, tc.path, tc.list)
				var carry decimal.Decimal
				if err := json.Unmarshal(row["carryover"], &carry); err != nil || !carry.Equal(decimal.RequireFromString(want)) || string(row["spending_complete"]) != fmt.Sprint(complete) {
					t.Errorf("%s: carryover=%s complete=%s, want %s and %t", tc.path, row["carryover"], row["spending_complete"], want, complete)
				}
			}
		}
		checkCarry("100", false)
		trend := read(t, "/h/insights/category-trend?months=2", true)
		if string(trend["this_month"]) != `"28"` || string(trend["complete"]) != "false" {
			t.Fatalf("historical gap must mark the comparison partial: %v", trend)
		}
		insertPrice(t, db, jpy, usd, "0.02", prior.Add(-time.Hour))
		checkCarry("94", true)
		trend = read(t, "/h/insights/category-trend?months=2", true)
		if string(trend["trailing_average"]) != `"6"` || string(trend["complete"]) != "true" {
			t.Fatalf("prior month should now contribute 6 USD: %v", trend)
		}
		setCurrency(owner, jpy)
		setCurrency(member, jpy)
		t.Cleanup(func() { setCurrency(owner, usd); setCurrency(member, usd) })
		checkCarry("9400", true)
	})
	t.Run("household and personal budgets use their own currency", func(t *testing.T) {
		if err := db.Model(&model.User{}).Where("id = ?", owner).Update("primary_currency_asset_id", jpy).Error; err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			path, field, amount, currency string
			list                          bool
		}{
			{"/h/budgets/pace", "spent", "2800", "JPY", true},
			{"/h/budgets/summary", "spent_in_budgets", "2800", "JPY", false},
			{"/budgets/summary?month=2001-01", "spent_in_budgets", "8", "USD", false},
		} {
			row := read(t, tc.path, tc.list)
			var amount decimal.Decimal
			if err := json.Unmarshal(row[tc.field], &amount); err != nil || !amount.Equal(decimal.RequireFromString(tc.amount)) || string(row["currency"]) != fmt.Sprintf("%q", tc.currency) {
				t.Fatalf("%s: expected %s %s, got %v", tc.path, tc.amount, tc.currency, row)
			}
			t.Logf("%s = %s %s", tc.path, amount, tc.currency)
		}
	})
}
