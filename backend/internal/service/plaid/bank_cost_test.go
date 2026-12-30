package plaid_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// The bank's reported cost covers the ledger's units exactly, so neither the
// ledger's own cost nor a positions rebuild replaces it (#1261).
func TestRebuildKeepsBankCostForMatchingUnits(t *testing.T) {
	g := openPlaidTestDB(t)
	ctx := context.Background()
	svc, userID, accountID, aaplID, item := seedHoldingsFixture(t, g, decimal.NewFromInt(6), func(h *plaidsvc.PlaidHolding) {
		h.CostBasis, h.MissingCost = decimal.NewFromInt(630), false
	})
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.AccountBalanceObservation{})
	})
	// Start from a ledger trade of 6 units for 600, not the fixture's opening.
	g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{})
	g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{})
	usd := testutil.LookupUSDAssetID(t, g)
	date := time.Now().UTC().AddDate(0, 0, -2)
	sec := &model.Transaction{UserID: userID, AccountID: accountID, AssetID: aaplID, Amount: decimal.NewFromInt(6), TransactionDate: date, Source: "manual"}
	cash := &model.Transaction{UserID: userID, AccountID: accountID, AssetID: usd, Amount: decimal.NewFromInt(-600), TransactionDate: date, Source: "manual"}
	if err := repository.NewTransactionRepository(g).CreateTradePair(ctx, sec, cash); err != nil {
		t.Fatalf("create pair: %v", err)
	}
	if _, err := svc.SyncHoldings(ctx, userID, item.PlaidItemID); err != nil {
		t.Fatalf("SyncHoldings: %v", err)
	}
	ledger, err := valuation.Recompute(ctx, repository.NewTransactionRepository(g), repository.NewPriceRepository(g), userID, accountID, aaplID, usd)
	if err != nil || !ledger.HasCostBasis || !ledger.CostBasis.Equal(decimal.NewFromInt(600)) {
		t.Fatalf("ledger cost = %+v, %v; want 600 (test setup)", ledger, err)
	}
	if _, err := service.RebuildPositions(ctx, g, repository.NewPriceRepository(g), repository.NewUserRepository(g), userID); err != nil {
		t.Fatalf("RebuildPositions: %v", err)
	}
	var pos model.Position
	if err := g.Where("account_id = ? AND asset_id = ?", accountID, aaplID).First(&pos).Error; err != nil {
		t.Fatalf("load position: %v", err)
	}
	if pos.CostBasis == nil || !pos.CostBasis.Equal(decimal.NewFromInt(630)) {
		t.Fatalf("position cost after rebuild = %v, want bank's 630", pos.CostBasis)
	}
	accounts := repository.NewAccountRepository(g)
	current := repository.NewCurrentPositionRepository(g)
	view := service.NewAccountService(g, accounts, repository.NewAssetRepository(g), current).
		WithValuation(valuation.NewService(current, repository.NewPriceRepository(g), repository.NewAssetRepository(g), accounts))
	resp, err := view.GetResponse(ctx, userID, accountID)
	if err != nil {
		t.Fatalf("GetResponse: %v", err)
	}
	if resp.HoldingsGain == nil || !resp.HoldingsGain.Cost.Equal(decimal.NewFromInt(630)) {
		t.Fatalf("account holdings gain = %+v, want cost 630", resp.HoldingsGain)
	}
}
