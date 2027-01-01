package service_test

import (
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// linkedBrokerage is an investment account of one bank connection.
func linkedBrokerage(t *testing.T, g *gorm.DB, userID int64, name, item string) int64 {
	t.Helper()
	bankID := item + " " + name
	a := &model.Account{
		UserID: userID, Name: name, InstitutionSlug: "fixture", AccountType: "investment", Currency: "USD",
		PlaidItemID: &item, PlaidAccountID: &bankID,
	}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed brokerage: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", a.ID).Delete(&model.Transaction{})
		g.Where("account_id = ?", a.ID).Delete(&model.AccountBalanceObservation{})
		g.Unscoped().Delete(a)
	})
	return a.ID
}

// reportedOpening is an opening that the sync wrote from a holdings report.
func reportedOpening(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, quantity string, day, reported time.Time, kind string) *model.Transaction {
	t.Helper()
	report := &model.AccountBalanceObservation{
		UserID: userID, AccountID: accountID, AssetID: assetID, ObservedQuantity: decimal.RequireFromString(quantity),
		AsOf: reported, Source: "plaid", ReportKind: kind,
	}
	if err := g.Create(report).Error; err != nil {
		t.Fatal(err)
	}
	row := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: assetID, Kind: model.KindOpeningBalance, Source: "system",
		Amount: report.ObservedQuantity, TransactionDate: day, CausedByObservationID: &report.ID,
	}
	if err := g.Create(row).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func fundAsset(t *testing.T, g *gorm.DB, symbol string) int64 {
	t.Helper()
	a := &model.Asset{Symbol: symbol, Kind: model.AssetKindFund, DisplayName: &symbol}
	if err := g.Create(a).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(a) })
	return a.ID
}

// A brokerage connected in May reports its holdings and the trades since April.
// What it held all along is there from April, in every account of the
// connection, and none of it is a rise in net worth.
func TestDashboard_NetWorth_ConnectingABrokerageIsNoChange(t *testing.T) {
	svc, userID, checking, g := newDashboardSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	on := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	book := repository.PersonalBook(userID)
	seedNetWorthTxn(t, g, userID, checking, usd, model.KindOpeningBalance, on(3, 1), "1000")

	quiet, traded, arrived := fundAsset(t, g, "OPENQUIET"), fundAsset(t, g, "OPENTRADED"), fundAsset(t, g, "OPENARRIVED")
	for _, asset := range []int64{quiet, traded, arrived} {
		insertNetWorthPrice(t, g, asset, usd, "10", on(3, 2))
		insertNetWorthPrice(t, g, asset, usd, "12", on(5, 1))
	}
	first, second := linkedBrokerage(t, g, userID, "First", "openings-item"), linkedBrokerage(t, g, userID, "Second", "openings-item")
	connected := on(5, 10).Add(15 * time.Hour)
	reportedOpening(t, g, userID, first, traded, "3", on(4, 6), connected, "")
	reportedOpening(t, g, userID, first, usd, "50", on(4, 6), connected, "")
	reportedOpening(t, g, userID, first, quiet, "20", on(5, 10), connected, service.ReportKindHolding)
	noTrades := reportedOpening(t, g, userID, second, quiet, "5", on(5, 10), connected, service.ReportKindHolding)
	reportedOpening(t, g, userID, first, arrived, "2", on(5, 13), on(5, 13).Add(15*time.Hour), service.ReportKindHolding)
	for _, leg := range []struct {
		asset  int64
		amount string
	}{{traded, "1"}, {usd, "-10"}} {
		row := &model.Transaction{UserID: userID, AccountID: first, AssetID: leg.asset, Kind: model.KindTradeLeg, Source: "plaid", Amount: decimal.RequireFromString(leg.amount), TransactionDate: on(4, 6)}
		if err := g.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	type joined struct{ name, date, kind, value string }
	series := func(from time.Time) (totals []string, joins [][]joined) {
		t.Helper()
		points, err := svc.NetWorth(t.Context(), book, service.Span{From: from, To: on(5, 16), Every: "day"})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range points {
			totals = append(totals, p.Total)
			var row []joined
			for _, j := range p.Joined {
				row = append(row, joined{j.Name, j.Date, j.Kind, j.Value})
			}
			joins = append(joins, row)
		}
		return totals, joins
	}
	totals, joins := series(on(4, 5))
	// Points: Apr 4, 5, 6 … 30, May 1 … 15.
	for i, want := range map[int]string{1: "1000", 2: "1330", 27: "1388", 35: "1388", 40: "1412", 41: "1412"} {
		if i >= len(totals) || !decimal.RequireFromString(totals[i]).Equal(decimal.RequireFromString(want)) {
			t.Errorf("point %d of %v, want %s", i, totals, want)
		}
	}
	want := []joined{{"First", "2026-04-06", "fiat", "50"}, {"First", "2026-04-06", "fund", "230"}, {"Second", "2026-04-06", "fund", "50"}}
	got := slices.Clone(joins[2])
	slices.SortFunc(got, func(a, b joined) int { return slices.Compare([]string{a.name, a.kind}, []string{b.name, b.kind}) })
	if !slices.Equal(got, want) {
		t.Errorf("joined on Apr 6 = %v, want %v", got, want)
	}
	if want := []joined{{"First", "2026-05-13", "fund", "24"}}; !slices.Equal(joins[39], want) {
		t.Errorf("joined on May 13 = %v, want %v", joins[39], want)
	}
	for i, j := range joins {
		if i != 2 && i != 39 && len(j) > 0 {
			t.Errorf("point %d joined %v", i, j)
		}
	}
	// What was there before the first point is where it starts from.
	if _, joins = series(on(4, 7)); len(joins[0]) > 0 {
		t.Errorf("the first point joined %v", joins[0])
	}

	// Both accounts have the same history, also for the change of a balance.
	held := repository.NewDashboardRepository(g)
	if start, err := held.EarliestEntryDate(t.Context(), repository.Book{Balances: repository.Accounts(second)}); err != nil || start == nil || !start.Equal(on(4, 6)) {
		t.Errorf("second account starts %v (%v), want Apr 6", start, err)
	}
	// Prices are fetched for the days a holding now covers.
	assets, err := repository.NewPositionRepository(g).HeldAssets(t.Context(), repository.ShownAccounts(userID))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range assets {
		if want := map[int64]time.Time{quiet: on(4, 6), arrived: on(5, 13)}[a.AssetID]; !want.IsZero() && !a.First.Equal(want) {
			t.Errorf("asset %d first held %s, want %s", a.AssetID, a.First, want)
		}
	}

	// A day the owner set stays.
	if err := g.Model(noTrades).Update("acknowledged_at", on(5, 14)).Error; err != nil {
		t.Fatal(err)
	}
	if start, err := held.EarliestEntryDate(t.Context(), repository.Book{Balances: repository.Accounts(second)}); err != nil || start == nil || !start.Equal(on(5, 10)) {
		t.Errorf("second account starts %v (%v), want the owner's May 10", start, err)
	}
}

// An imported history starts with holdings whose prices start later, or never.
// None of what they were worth is a gain, and a household sees whose it was
// whether or not the transactions are shared.
func TestDashboard_NetWorth_JoinedWithoutAPriceAndShared(t *testing.T) {
	svc, userID, _, g := newDashboardSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	on := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	late, never := fundAsset(t, g, "JOINLATE"), fundAsset(t, g, "JOINNEVER")
	insertNetWorthPrice(t, g, late, usd, "10", on(4, 20))
	insertNetWorthPrice(t, g, late, usd, "12", on(4, 25))
	own, partner := linkedBrokerage(t, g, userID, "Own", "join-own"), linkedBrokerage(t, g, userID, "Partner", "join-partner")
	for _, e := range []struct {
		account, asset int64
		day            time.Time
		amount, kind   string
	}{
		{own, usd, on(3, 1), "100", model.KindOpeningBalance},
		{own, late, on(4, 6), "5", model.KindOpeningBalance},
		{partner, late, on(4, 7), "2", model.KindOpeningBalance},
		{partner, usd, on(4, 8), "40", model.KindOpeningBalance},
		{own, never, on(5, 2), "3", model.KindOpeningBalance},
		{own, never, on(5, 3), "-3", model.KindTradeLeg},
		{own, usd, on(5, 3), "900", model.KindTradeLeg},
	} {
		seedNetWorthTxn(t, g, userID, e.account, e.asset, e.kind, e.day, e.amount)
	}

	book := repository.Book{CurrencyOf: userID, Balances: repository.Accounts(own, partner), Listed: repository.Accounts(own)}
	points, err := svc.NetWorth(t.Context(), book, service.Span{From: on(4, 1), To: on(5, 16), Every: "month"})
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 3 || points[1].Total != "224" || !points[1].Complete || !points[2].Complete {
		t.Fatalf("points %+v", points)
	}
	byKind := func(a, b service.JoinedValue) int {
		return slices.Compare([]string{a.Name, a.Kind}, []string{b.Name, b.Kind})
	}
	slices.SortFunc(points[1].Joined, byKind)
	if want := []service.JoinedValue{
		{AccountID: own, Name: "Own", Date: "2026-04-06", Kind: "fund", Value: "50"},
		{AccountID: partner, Name: "Partner", Date: "2026-04-08", Kind: "fiat", Value: "40"},
		{AccountID: partner, Name: "Partner", Date: "2026-04-07", Kind: "fund", Value: "20"},
	}; !slices.Equal(points[1].Joined, want) {
		t.Errorf("joined in April = %+v, want %+v", points[1].Joined, want)
	}
	if want := []service.JoinedValue{{AccountID: own, Name: "Own", Date: "2026-05-02", Kind: "fund"}}; !slices.Equal(points[2].Joined, want) {
		t.Errorf("joined in May = %+v, want %+v", points[2].Joined, want)
	}
}

// The report starts after the holding was recorded, before its first price.
func TestDashboard_NetWorth_FirstPriceDuringReport(t *testing.T) {
	svc, userID, _, g := newDashboardSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	on := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	asset := fundAsset(t, g, "EARLY")
	own := linkedBrokerage(t, g, userID, "Own", "early")
	seedNetWorthTxn(t, g, userID, own, asset, model.KindOpeningBalance, on(3, 1), "5")
	insertNetWorthPrice(t, g, asset, usd, "10", on(4, 3))
	insertNetWorthPrice(t, g, asset, usd, "12", on(4, 4))
	book := repository.Book{CurrencyOf: userID, Balances: repository.Accounts(own), Listed: repository.Accounts(own)}
	points, err := svc.NetWorth(t.Context(), book, service.Span{From: on(4, 1), To: on(4, 5), Every: "day"})
	if err != nil {
		t.Fatal(err)
	}
	want := service.JoinedValue{AccountID: own, Name: "Own", Date: "2026-03-01", Kind: "fund", Value: "50"}
	if len(points) != 5 || points[0].Complete || len(points[2].Joined) != 0 ||
		!slices.Equal(points[3].Joined, []service.JoinedValue{want}) || points[4].Total != "60" || len(points[4].Joined) != 0 {
		t.Fatalf("first quote counted as growth: %+v", points)
	}
}

// Two accounts held the same fund. One sold all its units before the report,
// the other sold some before the first price. A later sale inside the same
// chart step must not change what first became visible.
func TestDashboard_NetWorth_OnlyUnitsStillHeldAtFirstPriceJoin(t *testing.T) {
	svc, userID, checking, g := newDashboardSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	on := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	asset := fundAsset(t, g, "AFTERSALE")
	sold := linkedBrokerage(t, g, userID, "Sold", "sold")
	kept := linkedBrokerage(t, g, userID, "Kept", "kept")
	seedNetWorthTxn(t, g, userID, checking, usd, model.KindOpeningBalance, on(3, 1), "100")
	for _, account := range []int64{sold, kept} {
		seedNetWorthTxn(t, g, userID, account, asset, model.KindOpeningBalance, on(3, 1), "5")
	}
	seedNetWorthTxn(t, g, userID, sold, asset, model.KindTradeLeg, on(3, 20), "-5")
	seedNetWorthTxn(t, g, userID, kept, asset, model.KindTradeLeg, on(4, 2), "-2")
	insertNetWorthPrice(t, g, asset, usd, "10", on(4, 3))
	seedNetWorthTxn(t, g, userID, kept, asset, model.KindTradeLeg, on(4, 4), "-3")
	seedNetWorthTxn(t, g, userID, kept, usd, model.KindTradeLeg, on(4, 4), "30")
	read := func(ids ...int64) []service.NetWorthPoint {
		t.Helper()
		book := repository.Book{CurrencyOf: userID, Balances: repository.Accounts(ids...), Listed: repository.Accounts(ids...)}
		points, err := svc.NetWorth(t.Context(), book, service.Span{From: on(4, 1), To: on(5, 1), Every: "month"})
		if err != nil || len(points) != 2 {
			t.Fatalf("net worth: %v, %v", points, err)
		}
		return points
	}
	if p := read(checking, sold); p[0].Total != "100" || p[1].Total != "100" || len(p[1].Joined) != 0 {
		t.Errorf("a price after liquidation should change nothing: %+v", p)
	}
	want := service.JoinedValue{AccountID: kept, Name: "Kept", Date: "2026-03-01", Kind: "fund", Value: "30"}
	if p := read(checking, sold, kept); p[1].Total != "130" || !slices.Equal(p[1].Joined, []service.JoinedValue{want}) {
		t.Errorf("only three units acquired a price: %+v", p)
	}
}
