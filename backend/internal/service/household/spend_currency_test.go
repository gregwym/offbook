package household_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestSpendingReports_RefundInForeignCurrency(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner := seedUser(t, db, "spend-owner")
	member := seedUser(t, db, "spend-member")
	outsider := seedUser(t, db, "spend-outsider")
	family := a.family(t, owner, member)

	usd := testutil.LookupUSDAssetID(t, db)
	jpy := testutil.LookupAssetID(t, db, "JPY", "fiat")
	dollars := seedAccount(t, db, owner, "USD checking")
	yen := seedAccount(t, db, member, "JPY checking")
	if err := db.Model(yen).Update("primary_quote_asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}
	balanceOnly := seedAccount(t, db, owner, "Show balance")
	private := seedAccount(t, db, owner, "Private")
	a.share(t, dollars, model.VisibilityFullRead)
	a.share(t, yen, model.VisibilityFullRead)
	a.share(t, balanceOnly, model.VisibilityReportsOnly)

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
	a.reports.SetClock(clock)

	reader := member
	read := func(t *testing.T, path string, list bool) map[string]json.RawMessage {
		t.Helper()
		var data json.RawMessage
		a.get(t, reader, path, &data)
		var row map[string]json.RawMessage
		if list {
			var rows []map[string]json.RawMessage
			if err := json.Unmarshal(data, &rows); err != nil || len(rows) != 1 {
				t.Fatalf("expected one row, got %s", data)
			}
			row = rows[0]
		} else if err := json.Unmarshal(data, &row); err != nil {
			t.Fatal(err)
		}
		return row
	}

	// trend is the one category of the book the current reader sees.
	trend := func(t *testing.T, of repository.Book, months int) service.CategoryTrendItem {
		t.Helper()
		items, err := a.reports.CategoryTrend(t.Context(), of, time.Time{}, months)
		if err != nil || len(items) != 1 {
			t.Fatalf("category trend: %+v, %v; want one category", items, err)
		}
		return items[0]
	}
	home := func(t *testing.T) repository.Book {
		t.Helper()
		of, err := a.households.Book(t.Context(), reader)
		if err != nil {
			t.Fatal(err)
		}
		return of
	}

	readRows := func(t *testing.T, path string) []map[string]json.RawMessage {
		t.Helper()
		var data json.RawMessage
		a.get(t, reader, path, &data)
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(data, &rows); err != nil {
			t.Fatalf("expected rows, got %s", data)
		}
		return rows
	}
	amountOf := func(t *testing.T, row map[string]json.RawMessage, field string) decimal.Decimal {
		t.Helper()
		var got decimal.Decimal
		raw, present := row[field]
		if !present {
			t.Fatalf("missing %s: %s", field, row)
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	check := func(t *testing.T, priced bool) {
		own, shared := trend(t, repository.PersonalBook(reader), 1), trend(t, home(t), 1)
		wantOwn, wantShared := "8", "528"
		if !priced {
			wantOwn, wantShared = "0", "520"
		}
		if own.ThisMonth != wantOwn || shared.ThisMonth != wantShared || own.Complete != priced || shared.Complete != priced {
			t.Errorf("category trend: own %+v, shared %+v; want %s and %s, complete %t", own, shared, wantOwn, wantShared, priced)
		}
		t.Run("/dashboard/top-merchants", func(t *testing.T) {
			rows := readRows(t, "/dashboard/top-merchants")
			if len(rows) != 1 || string(rows[0]["count"]) != "2" {
				t.Fatalf("personal top merchants = %v, want one row counting 2", rows)
			}
			var complete bool
			_ = json.Unmarshal(rows[0]["complete"], &complete)
			want := "8"
			if !priced {
				want = "0"
			}
			if got := amountOf(t, rows[0], "amount"); !got.Equal(decimal.RequireFromString(want)) || complete != priced {
				t.Errorf("personal top merchant amount %s complete %t, want %s %t", got, complete, want, priced)
			}
		})
		t.Run("/dashboard/top-merchants?scope=household", func(t *testing.T) {
			rows := readRows(t, "/dashboard/top-merchants?scope=household")
			if len(rows) != 2 || string(rows[0]["count"]) != "3" || string(rows[1]["reports_only"]) != "true" || string(rows[1]["count"]) != "0" {
				t.Fatalf("household top merchants = %v, want a named row counting 3 and a reports-only total row", rows)
			}
			var namedComplete, restComplete bool
			_ = json.Unmarshal(rows[0]["complete"], &namedComplete)
			_ = json.Unmarshal(rows[1]["complete"], &restComplete)
			wantNamed, wantRest := "28", "500"
			if !priced {
				wantNamed = "20"
			}
			if got := amountOf(t, rows[0], "amount"); !got.Equal(decimal.RequireFromString(wantNamed)) || namedComplete != priced {
				t.Errorf("named merchant amount %s complete %t, want %s %t", got, namedComplete, wantNamed, priced)
			}
			if got := amountOf(t, rows[1], "amount"); !got.Equal(decimal.RequireFromString(wantRest)) || !restComplete {
				t.Errorf("reports-only total %s complete %t, want 500 true", got, restComplete)
			}
			if string(rows[1]["merchant"]) != fmt.Sprintf("%q", service.ReportsOnlyMerchant) {
				t.Errorf("reports-only label = %s", rows[1]["merchant"])
			}
		})
		for _, tc := range []struct {
			path, field, want, partialWant, flag string
			list                                 bool
		}{
			{"/dashboard/spend-by-category", "amount", "8", "0", "complete", true},
			{"/dashboard/cash-flow?from=2001-01-01&to=2001-02-01&interval=month", "outflow", "8", "0", "complete", true},
			{"/dashboard/summary", "spending", "8", "0", "flow_complete", false},
			{"/dashboard/summary?scope=household", "spending", "528", "520", "flow_complete", false},
			{"/dashboard/spend-by-category?scope=household", "amount", "528", "520", "complete", true},
			{"/dashboard/cash-flow?scope=household&from=2001-01-01&to=2001-02-01&interval=month", "outflow", "528", "520", "complete", true},
			{"/budgets/summary?scope=household&month=2001-01", "spent_in_budgets", "528", "520", "spending_complete", false},
			{"/budgets/spend?scope=household&on=2001-01-15", "spent", "528", "520", "spending_complete", true},
			{"/budgets/summary?month=2001-01", "spent_in_budgets", "8", "0", "spending_complete", false},
			{"/budgets/spend?on=2001-01-15", "spent", "8", "0", "spending_complete", true},
		} {
			t.Run(tc.path, func(t *testing.T) {
				row := read(t, tc.path, tc.list)
				got := amountOf(t, row, tc.field)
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
			rows := readRows(t, "/dashboard/top-merchants?scope=household&limit=1")
			if len(rows) != 2 || string(rows[0]["merchant"]) != `"Dollar market"` || string(rows[0]["amount"]) != `"20"` || string(rows[0]["complete"]) != fmt.Sprint(priced) || string(rows[1]["reports_only"]) != "true" {
				t.Fatalf("rank 1: %v; want Dollar market at 20 USD, complete=%t, then the reports-only total", rows, priced)
			}
		})
	}
	t.Run("only later same-day quote", func(t *testing.T) { check(t, false) })
	insertPrice(t, db, jpy, usd, "0.01", day.Add(-time.Hour))
	t.Run("historical quote with split purchase", func(t *testing.T) { check(t, true) })
	t.Run("visibility by reader", func(t *testing.T) {
		for _, id := range []int64{owner, member} {
			reader = id
			for _, path := range []string{"/dashboard/summary?scope=household", "/budgets/summary?scope=household&month=2001-01"} {
				data := read(t, path, false)
				field := "spending"
				if path == "/budgets/summary?scope=household&month=2001-01" {
					field = "total_spending"
				}
				if string(data[field]) != `"528"` {
					t.Fatalf("reader %d %s: %s", id, path, data[field])
				}
				t.Logf("reader %d %s: %s", id, path, data[field])
			}
		}
		reader = member
		for _, path := range []string{"/dashboard/summary?scope=household", "/budgets/summary?scope=household&month=2001-01", "/budgets/spend?scope=household&on=2001-01-15", "/dashboard/cash-flow?scope=household&from=2001-01-01&to=2001-02-01&interval=month"} {
			res := a.send(t, outsider, http.MethodGet, path, "")
			if res.Code != http.StatusForbidden {
				t.Errorf("outsider %s: HTTP %d %s", path, res.Code, res.Body.String())
			}
		}
	})
	checkLimit := func(t *testing.T, currency, budgeted, spent, remaining string) {
		t.Helper()
		for _, id := range []int64{owner, member} {
			reader = id
			summary := read(t, "/budgets/summary?scope=household&month=2001-01", false)
			card := read(t, "/budgets/spend?scope=household&on=2001-01-15", true)
			for field, want := range map[string]string{"currency": currency, "budgeted": budgeted, "available": budgeted, "spent_in_budgets": spent, "remaining": remaining} {
				if string(summary[field]) != fmt.Sprintf("%q", want) {
					t.Errorf("reader %d summary %s: got %s, want %s", id, field, summary[field], want)
				}
			}
			for field, want := range map[string]string{"currency": currency, "limit": budgeted, "available": budgeted, "spent": spent, "remaining": remaining} {
				if string(card[field]) != fmt.Sprintf("%q", want) {
					t.Errorf("reader %d card %s: got %s, want %s", id, field, card[field], want)
				}
			}
			if string(summary["spending_complete"]) != "true" || string(card["spending_complete"]) != "true" {
				t.Errorf("reader %d: expected complete budget", id)
			}
			t.Logf("reader %d: limit %s, spent %s, remaining %s %s, pace %s", id, card["limit"], card["spent"], card["remaining"], card["currency"], card["pct"])
		}
	}
	checkLimit(t, "USD", "100", "528", "-428")
	setCurrency(t, db, owner, jpy)
	insertPrice(t, db, usd, jpy, "200", day.AddDate(0, 1, 0))
	t.Run("only future limit quote keeps the whole budget in USD", func(t *testing.T) {
		checkLimit(t, "USD", "100", "528", "-428")
	})
	insertPrice(t, db, usd, jpy, "100", day.Add(-time.Hour))
	t.Run("existing limit after reporting currency switch", func(t *testing.T) {
		checkLimit(t, "JPY", "10000", "52800", "-42800")
	})
	t.Run("household insight details use the household currency", func(t *testing.T) {
		for _, id := range []int64{owner, member} {
			reader = id
			rows := readRows(t, "/dashboard/top-merchants?scope=household")
			if len(rows) != 2 || string(rows[0]["amount"]) != `"2800"` || string(rows[0]["complete"]) != "true" ||
				string(rows[1]["amount"]) != `"50000"` || string(rows[1]["reports_only"]) != "true" {
				t.Errorf("top merchants %v; want 2800 JPY named and 50000 JPY reports-only", rows)
			}
			if item := trend(t, home(t), 1); item.ThisMonth != "52800" || !item.Complete {
				t.Errorf("category trend %+v; want 52800 JPY and complete", item)
			}
		}
	})
	setCurrency(t, db, owner, usd)
	t.Run("personal limits use the same reporting unit as spending", func(t *testing.T) {
		setCurrency(t, db, member, jpy)
		t.Cleanup(func() { setCurrency(t, db, member, usd) })
		reader = member
		summary := read(t, "/budgets/summary?month=2001-01", false)
		card := read(t, "/budgets/spend?on=2001-01-15", true)
		if string(summary["currency"]) != `"JPY"` || string(summary["budgeted"]) != `"10000"` || string(summary["remaining"]) != `"9200"` ||
			string(card["limit"]) != `"10000"` || string(card["spent"]) != `"800"` || string(card["pct"]) != "0.08" {
			t.Fatalf("personal JPY budget: summary %+v card %+v", summary, card)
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
				{"/budgets/spend?scope=household&on=2001-01-15", true}, {"/budgets/summary?scope=household&month=2001-01", false},
				{"/budgets/spend?on=2001-01-15", true},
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
		if item := trend(t, home(t), 2); item.ThisMonth != "528" || item.Complete {
			t.Fatalf("historical gap must mark the comparison partial: %+v", item)
		}
		insertPrice(t, db, jpy, usd, "0.02", prior.Add(-time.Hour))
		checkCarry("94", true)
		if item := trend(t, home(t), 2); item.TrailingAverage != "6" || !item.Complete {
			t.Fatalf("prior month should now contribute 6 USD: %+v", item)
		}
		setCurrency(t, db, owner, jpy)
		setCurrency(t, db, member, jpy)
		t.Cleanup(func() { setCurrency(t, db, owner, usd); setCurrency(t, db, member, usd) })
		checkCarry("9400", true)
	})
	t.Run("household and personal budgets use their own currency", func(t *testing.T) {
		setCurrency(t, db, owner, jpy)
		for _, tc := range []struct {
			path, field, amount, currency string
			list                          bool
		}{
			{"/budgets/spend?scope=household&on=2001-01-15", "spent", "52800", "JPY", true},
			{"/budgets/summary?scope=household&month=2001-01", "spent_in_budgets", "52800", "JPY", false},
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
