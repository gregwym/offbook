package service_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/records"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// Old positions saved without a cost show the ledger's cost after the upgrade
// without touching their transactions, quantities or value.
func TestPortfolio_OldEmptyCostsFillWithoutChangingLedgerOrValue(t *testing.T) {
	p := newPortfolio(t)
	bought := stockAsset(t, p.g, "POLDCOST")
	vested := stockAsset(t, p.g, "POLDVEST")
	p.prices(bought, on(1, 2), "50", on(5, 1), "60")
	p.prices(vested, on(1, 2), "20", on(2, 2), "50", on(5, 1), "50")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 1), "10000", model.KindOpeningBalance)
	p.trade(broker, on(1, 2), bought, "100", p.usd, "5000")
	p.entry(broker, bought, on(4, 22), "300", model.StockSplitsCategorySlug)
	p.trade(broker, on(1, 2), vested, "10", p.usd, "200")
	p.entry(broker, vested, on(2, 2), "100", model.RewardsCategorySlug)
	p.entry(broker, vested, on(2, 2), "-40", "")
	p.settle()
	// Simulate the pre-upgrade database: costs were empty.
	if err := p.g.Exec("UPDATE positions SET cost_basis = NULL WHERE user_id = ?", p.user).Error; err != nil {
		t.Fatal(err)
	}
	var beforeCount int64
	p.g.Model(&model.Transaction{}).Where("user_id = ? AND deleted_at IS NULL", p.user).Count(&beforeCount)

	r := p.read(service.PortfolioQuery{Span: year()})
	h1 := holdingOf(t, r, bought)
	h2 := holdingOf(t, r, vested)
	want(t, "split holding quantity", h1.Quantity, "400")
	want(t, "split holding cost", *h1.Cost, "5000")
	want(t, "vested holding quantity", h2.Quantity, "70")
	want(t, "vested holding cost", *h2.Cost, "3200")
	var afterCount int64
	p.g.Model(&model.Transaction{}).Where("user_id = ? AND deleted_at IS NULL", p.user).Count(&afterCount)
	if afterCount != beforeCount {
		t.Errorf("transactions = %d, want unchanged %d", afterCount, beforeCount)
	}
}

func TestRecords_TotalCostChangeAndUndo(t *testing.T) {
	p := newPortfolio(t)
	coin := p.coin("PCOSTFILL")
	wallet := p.account("Wallet", "crypto")
	opening := p.entry(wallet, coin, on(1, 2), "5", model.KindOpeningBalance)
	p.entry(wallet, p.usd, on(1, 3), "100", "transfer")
	svc := records.New(p.g, nil)
	change := func(fields map[string]any) (*records.Receipt, error) {
		raw, _ := json.Marshal(fields)
		return svc.Change(t.Context(), p.user, records.Request{Edits: []records.Edit{{Table: "transactions", Action: "update", ID: opening.ID, Fields: raw}}})
	}
	got, err := change(map[string]any{"total_cost": "400"})
	if err != nil {
		t.Fatalf("set total cost: %v", err)
	}
	var saved model.Transaction
	if err := p.g.First(&saved, opening.ID).Error; err != nil || saved.TotalCost == nil || !saved.TotalCost.Equal(decimal.NewFromInt(400)) {
		t.Fatalf("total_cost = %v err %v, want 400", saved.TotalCost, err)
	}
	if _, err := change(map[string]any{"total_cost": "-1"}); err == nil || !strings.Contains(err.Error(), "total cost must be zero or more") {
		t.Fatalf("negative total cost error = %v, want rejection", err)
	}
	if _, err := svc.Undo(t.Context(), p.user, got.ID, false); err != nil {
		t.Fatalf("undo: %v", err)
	}
	var restored model.Transaction
	if err := p.g.First(&restored, opening.ID).Error; err != nil || restored.TotalCost != nil {
		t.Fatalf("after undo total_cost = %v err %v, want nil", restored.TotalCost, err)
	}
}

// A purchase the bank reported a cost for keeps that cost when the ledger is
// rebuilt with the new income and split rules.
func TestRebuildPositions_KeepsBankReportedCost(t *testing.T) {
	p := newPortfolio(t)
	g := p.g
	stock := stockAsset(t, g, "PBANKCOST")
	p.prices(stock, on(1, 2), "100", on(5, 1), "100")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 1), "10000", model.KindOpeningBalance)
	p.trade(broker, on(1, 2), stock, "6", p.usd, "600")
	p.settle()
	// The bank reported a different cost for the same six units.
	bank := decimal.NewFromInt(630)
	if err := g.Exec("UPDATE positions SET cost_basis = ? WHERE account_id = ? AND asset_id = ?", bank, broker, stock).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.RebuildPositions(t.Context(), g, repository.NewPriceRepository(g), repository.NewUserRepository(g), p.user); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	r := p.read(service.PortfolioQuery{Span: year()})
	h := holdingOf(t, r, stock)
	want(t, "bank cost kept", *h.Cost, "630")
	// And reading the account page gives the same figure.
	accounts := service.NewAccountService(g, repository.NewAccountRepository(g), repository.NewAssetRepository(g), repository.NewCurrentPositionRepository(g)).
		WithValuation(valuation.NewService(repository.NewCurrentPositionRepository(g), repository.NewPriceRepository(g), repository.NewAssetRepository(g), repository.NewAccountRepository(g)))
	resp, err := accounts.GetResponse(t.Context(), p.user, broker)
	if err != nil {
		t.Fatalf("account: %v", err)
	}
	if resp.HoldingsGain == nil || !resp.HoldingsGain.Cost.Equal(decimal.NewFromInt(630)) {
		t.Fatalf("account holdings gain = %+v, want cost 630", resp.HoldingsGain)
	}
}
