package household_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestHouseholdSharedBalanceDate(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner := seedUser(t, db, "dated-owner")
	reader := seedUser(t, db, "dated-reader")
	a.family(t, owner, reader)

	account := seedAccount(t, db, owner, "Shared savings")
	usd := testutil.LookupUSDAssetID(t, db)
	hold(t, db, account, usd, "200")
	a.share(t, account, model.VisibilityBalanceOnly)
	observe := func(asset int64, day int, quantity int64, source, kind string) {
		t.Helper()
		row := model.AccountBalanceObservation{
			UserID: owner, AccountID: account.ID, AssetID: asset, Source: source, ReportKind: kind,
			AsOf: time.Date(2026, 11, day, 18, 0, 0, 0, time.UTC), ObservedQuantity: decimal.NewFromInt(quantity),
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Delete(&row) })
	}
	type summary struct {
		ID        int64  `json:"account_id"`
		CheckedOn string `json:"balance_checked_on"`
	}
	read := func() []summary {
		t.Helper()
		var rows []summary
		a.get(t, reader, "/dashboard/accounts?scope=household", &rows)
		return rows
	}
	checkDate := func(want string) {
		t.Helper()
		rows := read()
		if len(rows) != 1 || rows[0].ID != account.ID || rows[0].CheckedOn != want {
			t.Fatalf("got %+v, want account %d and date %q", rows, account.ID, want)
		}
	}
	checkDate("")
	observe(usd, 3, 200, "manual", "")
	checkDate("2026-11-03")

	stock := seedAsset(t, db, "DATE736", model.AssetKindEquity, usd)
	hold(t, db, account, stock, "9")
	checkDate("")
	observe(stock, 5, 9, "plaid", "")
	checkDate("")
	observe(usd, 4, 200, "plaid", "") // may repeat a cached balance
	checkDate("")
	observe(usd, 5, 200, "plaid", service.ReportKindBank)
	checkDate("2026-11-05")

	a.share(t, account, model.VisibilityPrivate)
	if rows := read(); len(rows) != 0 {
		t.Fatalf("account is now private, got %+v", rows)
	}
}
