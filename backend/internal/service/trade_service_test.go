package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// seedTradeFixture provisions a user, brokerage account, and AAPL asset
// for trade-service tests. Returns the trade service wired against the
// real DB, plus the ids the tests need.
func seedTradeFixture(t *testing.T) (svc *service.TradeService, userID, accountID, aaplID int64, g *gorm.DB) {
	t.Helper()
	g = openTestDB(t)
	userID = seedTestUser(t, g)
	usdID := testutil.LookupUSDAssetID(t, g)

	displayName := "Apple"
	aapl := &model.Asset{
		Symbol:               "AAPL-" + time.Now().Format("150405.000000000"),
		Kind:                 model.AssetKindEquity,
		DisplayName:          &displayName,
		Precision:            4,
		QuoteCurrencyAssetID: &usdID,
	}
	if err := g.Create(aapl).Error; err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, aapl.ID) })

	acct := &model.Account{
		UserID: userID, Name: "Brokerage-" + time.Now().Format("150405.000000000"),
		InstitutionSlug: "fixture", AccountType: "investment", Currency: "USD",
		PrimaryQuoteAssetID: usdID,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}

	svc = service.NewTradeService(
		g,
		repository.NewAccountRepository(g),
		repository.NewAssetRepository(g),
	)
	return svc, userID, acct.ID, aapl.ID, g
}

func TestTradeService_Record_Buy_WritesPairAndPositions(t *testing.T) {
	svc, userID, accountID, aapl, g := seedTradeFixture(t)
	ctx := context.Background()

	rec, err := svc.Record(ctx, userID, accountID, service.RecordTradeInput{
		Kind:      "buy",
		AssetID:   aapl,
		Quantity:  decimal.NewFromInt(10),
		Price:     decimal.NewFromInt(150),
		TradeDate: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}

	if rec.SecurityLeg.TransferPairID == nil || rec.CashLeg.TransferPairID == nil {
		t.Fatal("legs missing transfer_pair_id")
	}
	if *rec.SecurityLeg.TransferPairID != rec.CashLeg.ID || *rec.CashLeg.TransferPairID != rec.SecurityLeg.ID {
		t.Errorf("legs not cross-linked: sec.pair=%v cash.pair=%v sec.id=%d cash.id=%d",
			rec.SecurityLeg.TransferPairID, rec.CashLeg.TransferPairID, rec.SecurityLeg.ID, rec.CashLeg.ID)
	}

	if !rec.SecurityLeg.Amount.Equal(decimal.NewFromInt(10)) {
		t.Errorf("security amount = %s, want +10", rec.SecurityLeg.Amount)
	}
	if !rec.CashLeg.Amount.Equal(decimal.NewFromInt(-1500)) {
		t.Errorf("cash amount = %s, want -1500", rec.CashLeg.Amount)
	}
	// Both legs are classified trade_leg (ADR-0017) — excluded from flow
	// analytics, included in quantity reconstruction.
	if rec.SecurityLeg.Kind != model.KindTradeLeg || rec.CashLeg.Kind != model.KindTradeLeg {
		t.Errorf("leg kinds = (%q, %q), want both %q", rec.SecurityLeg.Kind, rec.CashLeg.Kind, model.KindTradeLeg)
	}
	buys := systemCategoryID(t, model.InvestmentBuysCategorySlug)
	for _, leg := range []*model.Transaction{rec.SecurityLeg, rec.CashLeg} {
		if leg.CategoryID == nil || *leg.CategoryID != buys {
			t.Errorf("leg category = %v, want Investment Buys", leg.CategoryID)
		}
	}
	if rec.SecurityPosition == nil || !rec.SecurityPosition.Quantity.Equal(decimal.NewFromInt(10)) {
		t.Errorf("security position qty = %v, want 10", rec.SecurityPosition)
	}
	if rec.SecurityPosition.CostBasis == nil || !rec.SecurityPosition.CostBasis.Equal(decimal.NewFromInt(1500)) {
		t.Errorf("security cost basis = %v, want 1500", rec.SecurityPosition.CostBasis)
	}

	// Two transactions written, one per leg.
	var n int64
	g.Model(&model.Transaction{}).
		Where("user_id = ? AND account_id = ?", userID, accountID).Count(&n)
	if n != 2 {
		t.Errorf("got %d transactions, want 2", n)
	}
}

// TestTradeService_Record_WritesTradePriceForValuation is the #352
// regression: a manually recorded equity trade must write its user-entered
// price as a Tier-1 `prices` row (source='trade') so the position values at
// last-trade price instead of being permanently $0/partial (there is no
// equity price provider — ADR-0014 ships only crypto + FX).
func TestTradeService_Record_WritesTradePriceForValuation(t *testing.T) {
	svc, userID, accountID, aapl, g := seedTradeFixture(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)
	tradeDate := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)

	rec, err := svc.Record(ctx, userID, accountID, service.RecordTradeInput{
		Kind: "buy", AssetID: aapl,
		Quantity: decimal.NewFromInt(10), Price: decimal.NewFromInt(150),
		TradeDate: tradeDate,
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}

	// A Tier-1 price observation is written for the security quoted in the
	// account's cash sleeve.
	var p model.Price
	if err := g.Where("asset_id = ? AND quote_asset_id = ? AND source = ?", aapl, usdID, "trade").
		First(&p).Error; err != nil {
		t.Fatalf("expected a source='trade' price row: %v", err)
	}
	if !p.Price.Equal(decimal.NewFromInt(150)) {
		t.Errorf("trade price = %s, want 150", p.Price)
	}
	if !p.AsOf.Equal(tradeDate) {
		t.Errorf("trade price as_of = %s, want %s", p.AsOf, tradeDate)
	}

	// Valuation now prices the equity position fresh at the trade price —
	// never silently $0 for a fully-described manual holding.
	val := valuation.NewService(
		repository.NewPositionRepository(g),
		repository.NewPriceRepository(g),
		repository.NewAssetRepository(g),
		repository.NewAccountRepository(g),
	)
	got, err := val.Value(ctx, *rec.SecurityPosition, tradeDate, usdID)
	if err != nil {
		t.Fatalf("value security position: %v", err)
	}
	if !got.Value.Equal(decimal.NewFromInt(1500)) {
		t.Errorf("security value = %s, want 1500", got.Value)
	}
}

func TestTradeService_Record_RejectsNonBrokerageAccount(t *testing.T) {
	g := openTestDB(t)
	userID := seedTestUser(t, g)
	usdID := testutil.LookupUSDAssetID(t, g)
	displayName := "Apple"
	aapl := &model.Asset{
		Symbol: "AAPL-nb-" + time.Now().Format("150405.000000000"),
		Kind:   model.AssetKindEquity, DisplayName: &displayName, Precision: 4,
		QuoteCurrencyAssetID: &usdID,
	}
	if err := g.Create(aapl).Error; err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, aapl.ID) })

	acct := &model.Account{
		UserID: userID, Name: "Checking-" + time.Now().Format("150405.000000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
		PrimaryQuoteAssetID: usdID,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	svc := service.NewTradeService(g,
		repository.NewAccountRepository(g),
		repository.NewAssetRepository(g),
	)
	_, err := svc.Record(context.Background(), userID, acct.ID, service.RecordTradeInput{
		Kind: "buy", AssetID: aapl.ID,
		Quantity: decimal.NewFromInt(1), Price: decimal.NewFromInt(150),
		TradeDate: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
	})
	if !errors.Is(err, service.ErrUnsupportedAccount) {
		t.Fatalf("err = %v, want ErrUnsupportedAccount", err)
	}
}

// Records arrive in any order, so a sell may exceed what is recorded so far
// (#1044). The negative quantity shows until the missing buy is entered.
func TestTradeSellBeyondRecordedHoldings(t *testing.T) {
	svc, userID, accountID, aapl, _ := seedTradeFixture(t)
	ctx := context.Background()
	for _, step := range []struct {
		kind string
		qty  int64
		day  int
		want int64
	}{
		{"buy", 5, 10, 5},
		{"sell", 8, 12, -3},
		{"buy", 10, 1, 7},
	} {
		rec, err := svc.Record(ctx, userID, accountID, service.RecordTradeInput{
			Kind: step.kind, AssetID: aapl,
			Quantity: decimal.NewFromInt(step.qty), Price: decimal.NewFromInt(100),
			TradeDate: time.Date(2026, 5, step.day, 0, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("%s %d: %v", step.kind, step.qty, err)
		}
		if got := rec.SecurityPosition.Quantity; !got.Equal(decimal.NewFromInt(step.want)) {
			t.Errorf("after %s %d: quantity = %s, want %d", step.kind, step.qty, got, step.want)
		}
	}
}

// A trade in a currency without a rate for its date is saved; only its cost in
// the owner's currency is unknown (#1044).
func TestTradeWithoutExchangeRate(t *testing.T) {
	svc, userID, _, _, g := seedTradeFixture(t)
	suffix := time.Now().Format("150405.000000000")
	cur := &model.Asset{Symbol: "NR-" + suffix, Kind: model.AssetKindFiat, Precision: 2}
	if err := g.Create(cur).Error; err != nil {
		t.Fatalf("seed currency: %v", err)
	}
	stock := &model.Asset{Symbol: "NRSTK-" + suffix, Kind: model.AssetKindEquity, Precision: 4, QuoteCurrencyAssetID: &cur.ID}
	if err := g.Create(stock).Error; err != nil {
		t.Fatalf("seed stock: %v", err)
	}
	acct := &model.Account{
		UserID: userID, Name: "NoRate-" + suffix, InstitutionSlug: "fixture",
		AccountType: "investment", Currency: "USD", PrimaryQuoteAssetID: cur.ID,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.Transaction{})
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.Position{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
		g.Unscoped().Where("asset_id = ?", stock.ID).Delete(&model.Price{})
		g.Unscoped().Delete(&model.Asset{}, stock.ID)
		g.Unscoped().Delete(&model.Asset{}, cur.ID)
	})
	rec, err := svc.Record(context.Background(), userID, acct.ID, service.RecordTradeInput{
		Kind: "buy", AssetID: stock.ID,
		Quantity: decimal.NewFromInt(4), Price: decimal.NewFromInt(25),
		TradeDate: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	if !rec.SecurityPosition.Quantity.Equal(decimal.NewFromInt(4)) || rec.SecurityPosition.CostBasis != nil {
		t.Errorf("position = %s, cost %v; want 4 with an unknown cost", rec.SecurityPosition.Quantity, rec.SecurityPosition.CostBasis)
	}
	if !rec.CashLeg.Amount.Equal(decimal.NewFromInt(-100)) {
		t.Errorf("cash = %s, want -100", rec.CashLeg.Amount)
	}
}

func TestTradeService_Record_TenantIsolation(t *testing.T) {
	svc, userA, accountA, aapl, g := seedTradeFixture(t)
	userB := seedTestUser(t, g)
	ctx := context.Background()

	// User B should not be able to write into user A's account.
	_, err := svc.Record(ctx, userB, accountA, service.RecordTradeInput{
		Kind: "buy", AssetID: aapl,
		Quantity: decimal.NewFromInt(1), Price: decimal.NewFromInt(100),
		TradeDate: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
	})
	if !errors.Is(err, service.ErrAccountNotFound) {
		t.Fatalf("err = %v, want ErrAccountNotFound (cross-tenant attempt)", err)
	}
	_ = userA
}

// TestTradeService_TradeLegsExcludedFromSpending: a buy's cash leg is
// kind=trade_leg, so it must not count as spending in flow analytics (#293
// slice 3 — the flow filter is kind='flow'). Previously trade legs leaked
// into spending because they set transfer_pair_id but not is_transfer.
func TestTradeService_TradeLegsExcludedFromSpending(t *testing.T) {
	svc, userID, accountID, aapl, g := seedTradeFixture(t)
	ctx := context.Background()

	if _, err := svc.Record(ctx, userID, accountID, service.RecordTradeInput{
		Kind: "buy", AssetID: aapl,
		Quantity: decimal.NewFromInt(10), Price: decimal.NewFromInt(150),
		TradeDate: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("record: %v", err)
	}

	dash := repository.NewDashboardRepository(g)
	agg, err := dash.Summarize(ctx, repository.PersonalBook(userID), time.Now().AddDate(0, -1, 0), time.Now().AddDate(0, 0, 1))
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	// The -1500 cash leg is a trade_leg, not a flow → excluded from spending.
	if !agg.Spending.IsZero() {
		t.Errorf("spending = %s, want 0 (trade legs excluded from flow analytics)", agg.Spending)
	}
}

// The transactions list deletes one row at a time. Half a trade is money or
// shares out of nowhere, so the other side goes with it.
func TestTransactionDelete_RemovesBothSidesOfTrade(t *testing.T) {
	for _, side := range []string{"cash", "security"} {
		t.Run(side, func(t *testing.T) {
			svc, uid, account, stock, g := seedTradeFixture(t)
			trade, err := svc.Record(t.Context(), uid, account, service.RecordTradeInput{
				Kind: "buy", AssetID: stock, Quantity: decimal.NewFromInt(10), Price: decimal.NewFromInt(150), TradeDate: time.Now().UTC(),
			})
			if err != nil {
				t.Fatal(err)
			}
			leg := trade.CashLeg.ID
			if side == "security" {
				leg = trade.SecurityLeg.ID
			}
			transactions := service.NewTransactionService(repository.NewTransactionRepository(g), repository.NewAccountRepository(g), repository.NewCategoryRepository(g)).
				WithStatementPositions(g, repository.NewAssetRepository(g))
			if err := transactions.SoftDelete(t.Context(), uid, leg); err != nil {
				t.Fatal(err)
			}
			var left int64
			if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = 'trade_leg'", account).Count(&left).Error; err != nil || left != 0 {
				t.Fatalf("%d sides left, %v", left, err)
			}
			var held []model.Position
			if err := g.Where("account_id = ? AND quantity <> 0", account).Find(&held).Error; err != nil || len(held) != 0 {
				t.Fatalf("still held: %+v, %v", held, err)
			}
		})
	}
}

// A deleted trade takes its price with it. The price of another trade of that
// day comes back, and other quotes stay.
func TestTradeDelete_WithdrawsItsPrice(t *testing.T) {
	svc, uid, account, stock, g := seedTradeFixture(t)
	usd := testutil.LookupUSDAssetID(t, g)
	day := time.Date(2026, 5, 4, 15, 30, 0, 0, time.UTC)
	prices := repository.NewPriceRepository(g)
	if err := prices.Insert(t.Context(), &model.Price{AssetID: stock, QuoteAssetID: usd, AsOf: day.AddDate(0, 0, -3), Price: decimal.NewFromInt(50), Source: "alphavantage"}); err != nil {
		t.Fatal(err)
	}
	latest := func() string {
		t.Helper()
		p, err := prices.LatestPriceAt(t.Context(), stock, usd, day)
		if err != nil {
			t.Fatal(err)
		}
		return p.Price.String()
	}
	record := func(price int64) int64 {
		t.Helper()
		trade, err := svc.Record(t.Context(), uid, account, service.RecordTradeInput{Kind: "buy", AssetID: stock, Quantity: decimal.NewFromInt(3), Price: decimal.NewFromInt(price), TradeDate: day})
		if err != nil {
			t.Fatal(err)
		}
		return trade.CashLeg.ID
	}
	right, wrong := record(52), record(500)
	if got := latest(); got != "500" {
		t.Fatalf("price after the wrong trade = %s", got)
	}
	// Earlier versions kept the time of day on the price, not on the trade.
	if err := g.Model(&model.Price{}).Where("asset_id = ? AND source = 'trade'", stock).Update("as_of", day).Error; err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		trade int64
		want  string
	}{{wrong, "52"}, {right, "50"}} {
		if err := svc.Delete(t.Context(), uid, step.trade); err != nil {
			t.Fatal(err)
		}
		if got := latest(); got != step.want {
			t.Errorf("price = %s, want %s", got, step.want)
		}
	}
}
