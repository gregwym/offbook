package household_test

import (
	"encoding/json"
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
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestSpendingReports_RefundInForeignCurrency(t *testing.T) {
	agg, db := newAggregator(t)
	owner := seedUser(t, db, "spend-owner")
	member := seedUser(t, db, "spend-member")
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
	insertPrice(t, db, jpy, usd, "0.07", day.Add(24*time.Hour))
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
	book := func(account *model.Account, asset, quantity int64) {
		t.Helper()
		row := model.Transaction{UserID: account.UserID, AccountID: account.ID, AssetID: asset, CategoryID: &category.ID,
			TransactionDate: day, Source: "manual", Amount: decimal.NewFromInt(quantity)}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(&row) })
	}
	book(dollars, usd, -20)
	book(yen, jpy, -1000)
	book(yen, jpy, 200)
	book(balanceOnly, usd, -500)
	book(private, usd, -900)

	clock := func() time.Time { return day.Add(12 * time.Hour) }
	agg.SetClock(clock)
	personal := service.NewDashboardService(repository.NewDashboardRepository(db),
		repository.NewTransactionRepository(db), repository.NewUserRepository(db), nil)
	personal.SetClock(clock)
	router := gin.New()
	api := router.Group("/api/v1")
	handler.NewDashboardHandler(personal, nil).Register(api)
	handler.NewHouseholdAggregatorHandler(agg, repository.NewHouseholdMemberRepository(db)).Register(api)

	check := func(t *testing.T, priced bool) {
		for _, tc := range []struct {
			path, field, want, partialWant string
			list                           bool
		}{
			{"/dashboard/spend-by-category", "amount", "8", "0", true},
			{"/dashboard/cash-flow?months=1", "outflow", "8", "0", true},
			{"/h/insights/spend-by-category", "amount", "28", "20", true},
			{"/h/insights/cash-flow?months=1", "outflow", "28", "20", true},
			{"/h/budgets/summary", "spent_in_budgets", "28", "20", false},
		} {
			t.Run(tc.path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/api/v1"+tc.path, nil)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), member)))
				var response struct{ Data json.RawMessage }
				if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK {
					t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
				}
				var row map[string]json.RawMessage
				if tc.list {
					var rows []map[string]json.RawMessage
					if err := json.Unmarshal(response.Data, &rows); err != nil || len(rows) != 1 {
						t.Fatalf("expected one row, got %s", response.Data)
					}
					row = rows[0]
				} else if err := json.Unmarshal(response.Data, &row); err != nil {
					t.Fatal(err)
				}
				var got decimal.Decimal
				raw, present := row[tc.field]
				if !present {
					t.Fatalf("missing %s: %s", tc.field, response.Data)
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
				flag := "complete"
				if !tc.list {
					flag = "spending_complete"
				}
				var complete bool
				if err := json.Unmarshal(row[flag], &complete); err != nil || complete != priced {
					t.Errorf("%s = %s, want %t", flag, row[flag], priced)
				}
				t.Logf("%s = %s USD, %s = %t", tc.field, got, flag, complete)
			})
		}
	}
	t.Run("future quote only", func(t *testing.T) { check(t, false) })
	insertPrice(t, db, jpy, usd, "0.01", day.Add(-time.Hour))
	t.Run("historical quote", func(t *testing.T) { check(t, true) })
}
