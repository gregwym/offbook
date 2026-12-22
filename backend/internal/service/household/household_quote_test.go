package household_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestHouseholdDashboard_MemberCurrency(t *testing.T) {
	ctx := context.Background()
	agg, db := newAggregator(t)
	owner := seedUser(t, db, "currency-owner")
	member := seedUser(t, db, "currency-member")
	family := seedHouseholdRow(t, db, owner, "Two currencies", 30)
	addMember(t, db, family.ID, owner, model.RoleOwner, nil)
	addMember(t, db, family.ID, member, model.RoleContributor, nil)
	usd := testutil.LookupUSDAssetID(t, db)
	var jpy model.Asset
	if err := db.Where("symbol = ? AND kind = ?", "JPY", model.AssetKindFiat).First(&jpy).Error; err != nil {
		t.Fatal(err)
	}
	setCurrency := func(user, assetID int64) {
		t.Helper()
		if err := db.Model(&model.User{}).Where("id = ?", user).Update("primary_currency_asset_id", assetID).Error; err != nil {
			t.Fatal(err)
		}
	}
	setCurrency(member, jpy.ID)
	dollars := seedAccount(t, db, owner, "USD")
	yen := seedAccount(t, db, member, "JPY")
	if err := db.Model(yen).Update("primary_quote_asset_id", jpy.ID).Error; err != nil {
		t.Fatal(err)
	}
	upsertPosition(t, db, owner, dollars.ID, usd, "100")
	upsertPosition(t, db, member, yen.ID, jpy.ID, "1000")
	setShare(t, db, dollars.ID, family.ID, model.VisibilityBalanceOnly)
	setShare(t, db, yen.ID, family.ID, model.VisibilityBalanceOnly)
	private := seedAccount(t, db, member, "private")
	upsertPosition(t, db, member, private.ID, usd, "9000")
	now := time.Date(2001, 2, 1, 15, 0, 0, 0, time.UTC)
	agg.SetClock(func() time.Time { return now })

	router := gin.New()
	handler.NewHouseholdAggregatorHandler(agg, repository.NewHouseholdMemberRepository(db)).Register(router.Group("/api/v1"))
	read := func(reader int64, path string, out any) {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil)
		router.ServeHTTP(res, req.WithContext(auth.WithUser(ctx, reader)))
		if err := json.Unmarshal(res.Body.Bytes(), out); err != nil || res.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s %v", path, res.Code, res.Body.String(), err)
		}
	}
	check := func(label, total, currency, contribution string, complete bool) {
		t.Helper()
		for _, reader := range []int64{owner, member} {
			var dashboard struct{ Data household.HouseholdDashboard }
			var allocation struct {
				Data []household.AssetClassAllocation
			}
			var accounts struct{ Data []household.AccountSummary }
			read(reader, "/h/dashboard", &dashboard)
			read(reader, "/h/insights/allocation", &allocation)
			read(reader, "/h/insights/accounts", &accounts)
			summary := dashboard.Data
			if summary.NetWorth != total || summary.NetWorthCurrency != currency || summary.NetWorthComplete != complete ||
				summary.AccountCount != 2 || len(summary.Members) != 2 || summary.Members[1].UserID != member || summary.Members[1].NetWorthContribution != contribution {
				t.Errorf("%s reader %d: unexpected dashboard %+v", label, reader, summary)
			}
			if !complete && (len(summary.NetWorthUnpriced) != 1 || summary.NetWorthUnpriced[0].Symbol != "JPY" || summary.NetWorthUnpriced[0].Quote != "USD") {
				t.Errorf("%s reader %d: unexpected missing rate %+v", label, reader, summary.NetWorthUnpriced)
			}
			if len(allocation.Data) != 1 || allocation.Data[0].Kind != "fiat" || allocation.Data[0].Value != total || allocation.Data[0].Complete != complete {
				t.Errorf("%s reader %d: unexpected allocation %+v", label, reader, allocation.Data)
			}
			if len(accounts.Data) != 2 || accounts.Data[0].AccountID != dollars.ID || accounts.Data[1].AccountID != yen.ID {
				t.Fatalf("%s reader %d: unexpected visible accounts %+v", label, reader, accounts.Data)
			}
			dollarRow, yenRow := accounts.Data[0], accounts.Data[1]
			t.Logf("%s reader %d: total %s %s complete=%t; allocation %+v; account rows %s %s; %s %s",
				label, reader, summary.NetWorth, summary.NetWorthCurrency, summary.NetWorthComplete, allocation.Data,
				dollarRow.Balance, dollarRow.Currency, yenRow.Balance, yenRow.Currency)
			if dollarRow.Balance != "100" || dollarRow.Currency != "USD" || !dollarRow.Complete ||
				yenRow.Balance != "1000" || yenRow.Currency != "JPY" || !yenRow.Complete {
				t.Errorf("%s reader %d: account rows must remain complete at 100 USD and 1000 JPY", label, reader)
			}
		}
	}
	check("no quote", "100", "USD", "0", false)
	insertPrice(t, db, jpy.ID, usd, "0.03", now.Add(24*time.Hour))
	check("future quote only", "100", "USD", "0", false)
	insertPrice(t, db, jpy.ID, usd, "0.02", now.Add(-30*24*time.Hour))
	check("month-old quote", "120", "USD", "20", true)
	insertPrice(t, db, jpy.ID, usd, "0.01", now.Add(-time.Minute))
	check("USD reporting", "110", "USD", "10", true)
	setCurrency(owner, jpy.ID)
	insertPrice(t, db, usd, jpy.ID, "100", now.Add(-time.Minute))
	check("JPY reporting", "11000", "JPY", "1000", true)

	// The USD account also holds yen. Its row uses the current JPY/USD rate,
	// even though the household now reports in JPY and has a future JPY/USD quote.
	upsertPosition(t, db, owner, dollars.ID, jpy.ID, "200")
	for _, reader := range []int64{owner, member} {
		var accounts struct{ Data []household.AccountSummary }
		read(reader, "/h/insights/accounts", &accounts)
		if len(accounts.Data) != 2 {
			t.Fatalf("reader %d: unexpected accounts %+v", reader, accounts.Data)
		}
		row := accounts.Data[0]
		if row.AccountID != dollars.ID || row.Balance != "102" || row.Currency != "USD" || !row.Complete {
			t.Fatalf("reader %d: expected 102 USD for the mixed account, got %+v", reader, row)
		}
	}
}

func TestHouseholdDashboard_PriceVisibility(t *testing.T) {
	agg, db := newAggregator(t)
	owner := seedUser(t, db, "price-owner")
	reader := seedUser(t, db, "price-reader")
	family := seedHouseholdRow(t, db, owner, "Prices", 30)
	addMember(t, db, family.ID, owner, model.RoleOwner, nil)
	addMember(t, db, family.ID, reader, model.RoleContributor, nil)
	broker := seedAccount(t, db, owner, "broker")
	usd := broker.PrimaryQuoteAssetID
	stock := seedAsset(t, db, "SHAREDTEST", model.AssetKindEquity, usd)
	currency := seedAsset(t, db, "TESTFX", model.AssetKindFiat, usd)
	upsertPosition(t, db, owner, broker.ID, usd, "100")
	upsertPosition(t, db, owner, broker.ID, stock, "3")
	upsertPosition(t, db, owner, broker.ID, currency, "2")
	setShare(t, db, broker.ID, family.ID, model.VisibilityBalanceOnly)

	router := gin.New()
	handler.NewHouseholdAggregatorHandler(agg, repository.NewHouseholdMemberRepository(db)).Register(router.Group("/api/v1"))
	check := func(total string, complete bool, notices ...household.UnpricedAsset) {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/h/dashboard", nil)
		router.ServeHTTP(res, req.WithContext(auth.WithUser(t.Context(), reader)))
		var body struct{ Data household.HouseholdDashboard }
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || res.Code != http.StatusOK {
			t.Fatalf("dashboard: HTTP %d, %v", res.Code, err)
		}
		got := body.Data
		if got.NetWorth != total || got.NetWorthComplete != complete || got.NetWorthUnpriced == nil || !slices.Equal(got.NetWorthUnpriced, notices) {
			t.Errorf("want %s complete=%t notices=%v, got %s complete=%t notices=%v", total, complete, notices, got.NetWorth, got.NetWorthComplete, got.NetWorthUnpriced)
		}
		if strings.Contains(res.Body.String(), "TESTFX") || (len(notices) == 0 && strings.Contains(res.Body.String(), "SHAREDTEST")) {
			t.Error("dashboard exposed a holding from a balance-only account")
		}
	}
	check("100", false)
	// The same security may also be visible in a different account.
	full := seedAccount(t, db, reader, "shared")
	setShare(t, db, full.ID, family.ID, model.VisibilityBalanceAndTxns)
	upsertPosition(t, db, reader, full.ID, stock, "1")
	check("100", false, household.UnpricedAsset{AssetID: stock, Symbol: "SHAREDTEST", Kind: model.AssetKindEquity, Quote: "USD", QuoteAssetID: usd})
	if err := db.Model(&model.AccountShare{}).Where("account_id = ?", full.ID).Update("visibility", model.VisibilityBalanceOnly).Error; err != nil {
		t.Fatal(err)
	}
	check("100", false)
	insertPrice(t, db, stock, usd, "10", time.Now())
	check("140", false)
	insertPrice(t, db, currency, usd, "2", time.Now())
	check("144", true)
}

func TestHouseholdDashboard_StockNeedsBalanceCurrencyRate(t *testing.T) {
	agg, db := newAggregator(t)
	owner := seedUser(t, db, "yen-owner")
	reader := seedUser(t, db, "yen-reader")
	family := seedHouseholdRow(t, db, owner, "Rates", 30)
	addMember(t, db, family.ID, owner, model.RoleOwner, nil)
	addMember(t, db, family.ID, reader, model.RoleContributor, nil)
	cash := seedAccount(t, db, reader, "USD")
	broker := seedAccount(t, db, owner, "JPY")
	usd := cash.PrimaryQuoteAssetID
	jpy := testutil.LookupAssetID(t, db, "JPY", model.AssetKindFiat)
	if err := db.Model(broker).Update("primary_quote_asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}
	stock := seedAsset(t, db, "HIDDENJPY", model.AssetKindEquity, jpy)
	upsertPosition(t, db, reader, cash.ID, usd, "100")
	upsertPosition(t, db, owner, broker.ID, stock, "3")
	setShare(t, db, cash.ID, family.ID, model.VisibilityBalanceOnly)
	setShare(t, db, broker.ID, family.ID, model.VisibilityBalanceOnly)
	now := time.Date(2002, 2, 1, 12, 0, 0, 0, time.UTC)
	agg.SetClock(func() time.Time { return now })

	router := gin.New()
	handler.NewHouseholdAggregatorHandler(agg, repository.NewHouseholdMemberRepository(db)).Register(router.Group("/api/v1"))
	read := func(path string, out any) {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/h/"+path, nil)
		router.ServeHTTP(res, req.WithContext(auth.WithUser(t.Context(), reader)))
		if err := json.Unmarshal(res.Body.Bytes(), out); err != nil || res.Code != http.StatusOK || strings.Contains(res.Body.String(), "HIDDENJPY") {
			t.Fatalf("%s: unexpected response %s", path, res.Body.String())
		}
	}
	var dashboard struct{ Data household.HouseholdDashboard }
	read("dashboard", &dashboard)
	if dashboard.Data.NetWorthComplete || len(dashboard.Data.NetWorthUnpriced) != 0 {
		t.Fatalf("no local price yet: %+v", dashboard.Data)
	}

	insertPrice(t, db, stock, jpy, "200", now)
	var accounts struct{ Data []household.AccountSummary }
	read("insights/accounts", &accounts)
	if len(accounts.Data) != 2 || accounts.Data[1].Balance != "600" || accounts.Data[1].Currency != "JPY" || !accounts.Data[1].Complete {
		t.Fatalf("expected a complete 600 JPY balance: %+v", accounts.Data)
	}
	read("dashboard", &dashboard)
	want := household.UnpricedAsset{AssetID: jpy, Symbol: "JPY", Kind: model.AssetKindFiat, Quote: "USD", QuoteAssetID: usd}
	if d := dashboard.Data; d.NetWorth != "100" || d.NetWorthComplete || !slices.Equal(d.NetWorthUnpriced, []household.UnpricedAsset{want}) {
		t.Errorf("want partial 100 USD and only JPY → USD, got %s %v %v", d.NetWorth, d.NetWorthComplete, d.NetWorthUnpriced)
	}

	insertPrice(t, db, jpy, usd, "0.01", now)
	read("dashboard", &dashboard)
	if d := dashboard.Data; d.NetWorth != "106" || !d.NetWorthComplete || len(d.NetWorthUnpriced) != 0 {
		t.Errorf("after FX: %+v", d)
	}
}
