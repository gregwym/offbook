package household_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// A household reports in its owner's currency at the rate of the day, and each
// account keeps its own.
func TestHouseholdCurrency(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, member := seedUser(t, db, "currency-owner"), seedUser(t, db, "currency-member")
	home := a.family(t, owner, member)
	usd := testutil.LookupUSDAssetID(t, db)
	jpy := testutil.LookupAssetID(t, db, "JPY", model.AssetKindFiat)
	setCurrency(t, db, member, jpy)
	dollars, yen := seedAccount(t, db, owner, "USD"), seedAccount(t, db, member, "JPY")
	if err := db.Model(yen).Update("primary_quote_asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}
	hold(t, db, dollars, usd, "100")
	hold(t, db, yen, jpy, "1000")
	a.share(t, dollars, home.ID, model.VisibilityBalanceOnly)
	a.share(t, yen, home.ID, model.VisibilityBalanceOnly)
	now := time.Date(2001, 2, 1, 15, 0, 0, 0, time.UTC)
	a.reports.SetClock(func() time.Time { return now })

	check := func(label, total, currency string, complete bool) {
		t.Helper()
		for _, reader := range []int64{owner, member} {
			var summary service.DashboardSummary
			var allocation []service.KindValue
			var accounts []service.AccountBalance
			a.get(t, reader, "/dashboard/summary?scope=household", &summary)
			a.get(t, reader, "/dashboard/allocation?scope=household", &allocation)
			a.get(t, reader, "/dashboard/accounts?scope=household", &accounts)
			if summary.NetWorth != total || summary.NetWorthCurrency != currency || summary.NetWorthComplete != complete {
				t.Errorf("%s: unexpected summary %+v", label, summary)
			}
			if want := (service.UnpricedAsset{AssetID: jpy, Symbol: "JPY", Kind: model.AssetKindFiat, Quote: "USD", QuoteAssetID: usd}); !complete && !slices.Equal(summary.NetWorthUnpriced, []service.UnpricedAsset{want}) {
				t.Errorf("%s: unexpected missing rate %+v", label, summary.NetWorthUnpriced)
			}
			if !slices.Equal(allocation, []service.KindValue{{Kind: "fiat", Value: total, Complete: complete}}) {
				t.Errorf("%s: unexpected allocation %+v", label, allocation)
			}
			if len(accounts) != 2 || accounts[0].Balance != "100" || accounts[0].Currency != "USD" || !accounts[0].Complete ||
				accounts[1].Balance != "1000" || accounts[1].Currency != "JPY" || !accounts[1].Complete {
				t.Errorf("%s: accounts must stay 100 USD and 1000 JPY: %+v", label, accounts)
			}
		}
	}
	check("no rate", "100", "USD", false)
	insertPrice(t, db, jpy, usd, "0.03", now.Add(24*time.Hour))
	check("future rate only", "100", "USD", false)
	insertPrice(t, db, jpy, usd, "0.02", now.Add(-30*24*time.Hour))
	check("month-old rate", "120", "USD", true)
	insertPrice(t, db, jpy, usd, "0.01", now.Add(-time.Minute))
	check("current rate", "110", "USD", true)
	setCurrency(t, db, owner, jpy)
	insertPrice(t, db, usd, jpy, "100", now.Add(-time.Minute))
	check("owner switched to JPY", "11000", "JPY", true)

	// The dollar account also holds yen; its own row stays in dollars.
	hold(t, db, dollars, jpy, "200")
	var accounts []service.AccountBalance
	a.get(t, member, "/dashboard/accounts?scope=household", &accounts)
	if accounts[0].Balance != "102" || accounts[0].Currency != "USD" || !accounts[0].Complete {
		t.Errorf("mixed account: %+v", accounts[0])
	}
}

// A missing price is named only when some member shows the holding.
func TestMissingPriceStaysPrivate(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, reader := seedUser(t, db, "price-owner"), seedUser(t, db, "price-reader")
	home := a.family(t, owner, reader)
	broker := seedAccount(t, db, owner, "broker")
	usd := broker.PrimaryQuoteAssetID
	stock := seedAsset(t, db, "SHAREDTEST", model.AssetKindEquity, usd)
	currency := seedAsset(t, db, "TESTFX", model.AssetKindFiat, usd)
	hold(t, db, broker, usd, "100")
	hold(t, db, broker, stock, "3")
	hold(t, db, broker, currency, "2")
	a.share(t, broker, home.ID, model.VisibilityBalanceOnly)

	check := func(total string, complete bool, notices ...service.UnpricedAsset) {
		t.Helper()
		var got service.DashboardSummary
		body := a.get(t, reader, "/dashboard/summary?scope=household", &got)
		if got.NetWorth != total || got.NetWorthComplete != complete || !slices.Equal(got.NetWorthUnpriced, notices) {
			t.Errorf("want %s complete=%t notices=%v, got %+v", total, complete, notices, got)
		}
		if strings.Contains(body, "TESTFX") || (len(notices) == 0 && strings.Contains(body, "SHAREDTEST")) {
			t.Errorf("the summary names a holding of a balance-only account: %s", body)
		}
	}
	check("100", false)
	// Another member shows the same stock in full.
	full := seedAccount(t, db, reader, "shared")
	hold(t, db, full, stock, "1")
	a.share(t, full, home.ID, model.VisibilityBalanceAndTxns)
	check("100", false, service.UnpricedAsset{AssetID: stock, Symbol: "SHAREDTEST", Kind: model.AssetKindEquity, Quote: "USD", QuoteAssetID: usd})
	a.share(t, full, home.ID, model.VisibilityBalanceOnly)
	check("100", false)
	insertPrice(t, db, stock, usd, "10", time.Now())
	check("140", false)
	insertPrice(t, db, currency, usd, "2", time.Now())
	check("144", true)
}

// A stock priced in the account's own currency only needs that currency's
// exchange rate, which can be named: the account row already shows it.
func TestMissingExchangeRateIsNamed(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, reader := seedUser(t, db, "yen-owner"), seedUser(t, db, "yen-reader")
	home := a.family(t, owner, reader)
	cash, broker := seedAccount(t, db, reader, "USD"), seedAccount(t, db, owner, "JPY")
	usd := cash.PrimaryQuoteAssetID
	jpy := testutil.LookupAssetID(t, db, "JPY", model.AssetKindFiat)
	if err := db.Model(broker).Update("primary_quote_asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}
	stock := seedAsset(t, db, "HIDDENJPY", model.AssetKindEquity, jpy)
	hold(t, db, cash, usd, "100")
	hold(t, db, broker, stock, "3")
	a.share(t, cash, home.ID, model.VisibilityBalanceOnly)
	a.share(t, broker, home.ID, model.VisibilityBalanceOnly)
	now := time.Date(2002, 2, 1, 12, 0, 0, 0, time.UTC)
	a.reports.SetClock(func() time.Time { return now })

	check := func(total string, complete bool, notices ...service.UnpricedAsset) {
		t.Helper()
		var got service.DashboardSummary
		if body := a.get(t, reader, "/dashboard/summary?scope=household", &got); strings.Contains(body, "HIDDENJPY") {
			t.Errorf("the summary names a hidden holding: %s", body)
		}
		if got.NetWorth != total || got.NetWorthComplete != complete || !slices.Equal(got.NetWorthUnpriced, notices) {
			t.Errorf("want %s complete=%t notices=%v, got %+v", total, complete, notices, got)
		}
	}
	check("100", false)
	insertPrice(t, db, stock, jpy, "200", now)
	var accounts []service.AccountBalance
	a.get(t, reader, "/dashboard/accounts?scope=household", &accounts)
	if len(accounts) != 2 || accounts[1].Balance != "600" || accounts[1].Currency != "JPY" || !accounts[1].Complete {
		t.Errorf("want a complete 600 JPY balance: %+v", accounts)
	}
	check("100", false, service.UnpricedAsset{AssetID: jpy, Symbol: "JPY", Kind: model.AssetKindFiat, Quote: "USD", QuoteAssetID: usd})
	insertPrice(t, db, jpy, usd, "0.01", now)
	check("106", true)
}
