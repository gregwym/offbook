package household_test

import (
	"context"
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
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestHouseholdSharedBalanceDate(t *testing.T) {
	agg, db := newAggregator(t)
	owner := seedUser(t, db, "dated-owner")
	reader := seedUser(t, db, "dated-reader")
	family := seedHouseholdRow(t, db, owner, "Checked balances", 30)
	addMember(t, db, family.ID, owner, model.RoleOwner, nil)
	addMember(t, db, family.ID, reader, model.RoleContributor, nil)

	account := seedAccount(t, db, owner, "Shared savings")
	usd := testutil.LookupUSDAssetID(t, db)
	upsertPosition(t, db, owner, account.ID, usd, "200")
	setShare(t, db, account.ID, family.ID, model.VisibilityBalanceOnly)
	observe := func(asset int64, day int, quantity int64, source string) {
		t.Helper()
		row := model.AccountBalanceObservation{
			UserID: owner, AccountID: account.ID, AssetID: asset, Source: source,
			AsOf: time.Date(2026, 11, day, 18, 0, 0, 0, time.UTC), ObservedQuantity: decimal.NewFromInt(quantity),
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Delete(&row) })
	}
	router := gin.New()
	handler.NewHouseholdAggregatorHandler(agg, repository.NewHouseholdMemberRepository(db)).Register(router.Group("/api/v1"))
	type summary struct {
		ID        int64  `json:"account_id"`
		CheckedOn string `json:"balance_checked_on"`
	}
	read := func() []summary {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/h/insights/accounts", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(auth.WithUser(context.Background(), reader)))
		var result struct {
			Data []summary `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK {
			t.Fatalf("read shared accounts: status %d, error %v", w.Code, err)
		}
		return result.Data
	}
	checkDate := func(want string) {
		t.Helper()
		rows := read()
		if len(rows) != 1 || rows[0].ID != account.ID || rows[0].CheckedOn != want {
			t.Fatalf("got %+v, want account %d and date %q", rows, account.ID, want)
		}
	}
	checkDate("")
	observe(usd, 3, 200, "manual")
	checkDate("2026-11-03")

	stock := seedAsset(t, db, "DATE736", model.AssetKindEquity, usd)
	upsertPosition(t, db, owner, account.ID, stock, "9")
	checkDate("")
	observe(stock, 5, 9, "plaid")
	checkDate("")
	observe(usd, 5, 200, "statement")
	checkDate("2026-11-05")

	if err := db.Where("account_id = ? AND household_id = ?", account.ID, family.ID).Delete(&model.AccountShare{}).Error; err != nil {
		t.Fatal(err)
	}
	if rows := read(); len(rows) != 0 {
		t.Fatalf("account is now private, got %+v", rows)
	}
}
