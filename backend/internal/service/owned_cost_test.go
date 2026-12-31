package service_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// ownedVesting builds a stock plan whose bank report holds 100 shares: 40
// vested in two releases of 20 at a close of 10, and 60 still unvested. The
// ledger holds only the released batches, and the current price is 12.
func ownedVesting(t *testing.T, p *portfolio, symbol string) (plan, stock int64) {
	t.Helper()
	stock = stockAsset(t, p.g, symbol)
	p.prices(stock, on(5, 1), "10", on(5, 8), "10", on(5, 14), "12")
	plan = p.account("Equity plan", "investment")
	p.entry(plan, stock, on(5, 1), "20", model.IncomeCategorySlug)
	p.entry(plan, stock, on(5, 8), "20", model.IncomeCategorySlug)
	p.settle()
	if err := p.g.Exec("UPDATE positions SET quantity = 100, cost_basis = NULL WHERE account_id = ? AND asset_id = ?", plan, stock).Error; err != nil {
		t.Fatal(err)
	}
	seedVestComplete(t, p.g, p.user, plan, stock, on(5, 14).Add(12*time.Hour), "100", "40")
	t.Cleanup(func() { p.g.Unscoped().Where("account_id = ?", plan).Delete(&model.HoldingVestingEvidence{}) })
	return plan, stock
}

func accountPage(t *testing.T, p *portfolio, account int64) *service.AccountResponse {
	t.Helper()
	current := repository.NewCurrentPositionRepository(p.g)
	assets, accounts := repository.NewAssetRepository(p.g), repository.NewAccountRepository(p.g)
	svc := service.NewAccountService(p.g, accounts, assets, current).
		WithValuation(valuation.NewService(current, repository.NewPriceRepository(p.g), assets, accounts))
	resp, err := svc.GetResponse(t.Context(), p.user, account)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func wantCost(t *testing.T, what string, got *decimal.Decimal, want string) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Errorf("%s cost = %s, want unknown", what, got)
		}
		return
	}
	if got == nil || !got.Equal(decimal.RequireFromString(want)) {
		t.Errorf("%s cost = %v, want %s", what, got, want)
	}
}

// checkOwnedCosts reads the three service surfaces: Investments, the account
// page and the after-tax detail.
func checkOwnedCosts(t *testing.T, p *portfolio, plan, stock int64, wantCostValue, wantGain string) {
	t.Helper()
	report := p.read(service.PortfolioQuery{Span: year()})
	h := holdingOf(t, report, stock)
	wantCost(t, "Investments", h.Cost, wantCostValue)
	if h.Value == nil || !h.Value.Equal(decimal.RequireFromString("480")) {
		t.Errorf("Investments value = %v, want 480", h.Value)
	}

	page := accountPage(t, p, plan)
	if page.Positions == nil || len(*page.Positions) != 1 {
		t.Fatalf("account positions = %+v, want one", page.Positions)
	}
	pos := (*page.Positions)[0]
	wantCost(t, "account page", pos.Cost, wantCostValue)
	if wantGain == "" {
		if pos.Gain != nil {
			t.Errorf("account page gain = %s, want unknown", pos.Gain)
		}
		if page.HoldingsGain != nil {
			t.Errorf("account holdings gain = %+v, want unknown", page.HoldingsGain)
		}
	} else {
		if pos.Gain == nil || !pos.Gain.Equal(decimal.RequireFromString(wantGain)) {
			t.Errorf("account page gain = %v, want %s", pos.Gain, wantGain)
		}
		if page.HoldingsGain == nil || !page.HoldingsGain.Cost.Equal(*pos.Cost) ||
			!page.HoldingsGain.Gain.Equal(decimal.RequireFromString(wantGain)) || page.HoldingsGain.Unknown != 0 {
			t.Errorf("account holdings gain = %+v, want cost %s gain %s", page.HoldingsGain, wantCostValue, wantGain)
		}
	}
	if !page.Balance.Equal(decimal.NewFromInt(480)) {
		t.Errorf("account balance = %s, want 480", page.Balance)
	}

	setRates(t, p, "20", "35")
	summary := summarize(t, p)
	if summary.NetWorth != "480" {
		t.Errorf("net worth = %s, want 480", summary.NetWorth)
	}
	if summary.AfterTax == nil {
		t.Fatal("after tax summary missing")
	}
	if wantCostValue == "" {
		if len(summary.AfterTax.Holdings) != 0 || len(summary.AfterTax.UnknownCost) != 1 || summary.AfterTax.Complete {
			t.Errorf("after tax = holdings %+v unknown %+v complete %t, want unknown cost", summary.AfterTax.Holdings, summary.AfterTax.UnknownCost, summary.AfterTax.Complete)
		}
		return
	}
	if !summary.AfterTax.Complete || len(summary.AfterTax.Holdings) != 1 {
		t.Fatalf("after tax = %+v, want one complete holding", summary.AfterTax)
	}
	row := summary.AfterTax.Holdings[0]
	wantCost(t, "after tax", row.Cost, wantCostValue)
	if !row.Value.Equal(decimal.RequireFromString("480")) {
		t.Errorf("after tax value = %s, want 480", row.Value)
	}
	if !row.Quantity.Equal(decimal.NewFromInt(40)) {
		t.Errorf("after tax quantity = %s, want 40", row.Quantity)
	}
	if row.Gain == nil || !row.Gain.Equal(decimal.RequireFromString(wantGain)) {
		t.Errorf("after tax gain = %v, want %s", row.Gain, wantGain)
	}
}

func TestOwnedCost_VestedPartShowsOnEveryServiceSurface(t *testing.T) {
	p := newPortfolio(t)
	plan, stock := ownedVesting(t, p, "DOWNED1")
	checkOwnedCosts(t, p, plan, stock, "400", "80")
}

func TestOwnedCost_BankCostOnlyWhenItCoversOwnedShares(t *testing.T) {
	for _, tc := range []struct {
		name, bankQuantity, bankCost, wantCost, wantGain string
	}{
		{"bank reports the whole grant", "100", "1000", "400", "80"},
		{"bank reports only the owned shares", "40", "390", "390", "90"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPortfolio(t)
			plan, stock := ownedVesting(t, p, "DOWNED2")
			seedBankCost(t, p.g, p.user, plan, stock, tc.bankQuantity, tc.bankCost)
			checkOwnedCosts(t, p, plan, stock, tc.wantCost, tc.wantGain)
		})
	}
}

func TestOwnedCost_LedgerShortOfOwnedSharesStaysUnknown(t *testing.T) {
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "DOWNED3")
	p.prices(stock, on(5, 1), "10", on(5, 8), "10", on(5, 14), "12")
	plan := p.account("Equity plan", "investment")
	p.entry(plan, stock, on(5, 1), "15", model.IncomeCategorySlug)
	p.entry(plan, stock, on(5, 8), "15", model.IncomeCategorySlug)
	p.settle()
	if err := p.g.Exec("UPDATE positions SET quantity = 100, cost_basis = NULL WHERE account_id = ? AND asset_id = ?", plan, stock).Error; err != nil {
		t.Fatal(err)
	}
	seedVestComplete(t, p.g, p.user, plan, stock, on(5, 14).Add(12*time.Hour), "100", "40")
	t.Cleanup(func() { p.g.Unscoped().Where("account_id = ?", plan).Delete(&model.HoldingVestingEvidence{}) })
	checkOwnedCosts(t, p, plan, stock, "", "")
}

func TestOwnedCost_UnclearVestingIsUnknownAndOrdinaryHoldingUnchanged(t *testing.T) {
	t.Run("partial vesting is unknown", func(t *testing.T) {
		p := newPortfolio(t)
		plan, stock := ownedVesting(t, p, "DOWNED4")
		seedVestUnknown(t, p.g, p.user, plan, stock, on(5, 14).Add(13*time.Hour), "100", "Vesting details missing from this report", true)
		checkOwnedCosts(t, p, plan, stock, "", "")
	})
	t.Run("ordinary holding keeps its cost", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "DOWNED5")
		p.prices(stock, on(5, 1), "10", on(5, 14), "12")
		broker := p.account("Broker", "investment")
		p.entry(broker, p.usd, on(5, 1), "1000", model.KindOpeningBalance)
		p.trade(broker, on(5, 1), stock, "40", p.usd, "400")
		p.settle()
		report := p.read(service.PortfolioQuery{Span: year()})
		h := holdingOf(t, report, stock)
		wantCost(t, "Investments", h.Cost, "400")
		page := accountPage(t, p, broker)
		if page.Positions == nil {
			t.Fatal("account positions missing")
		}
		for _, pos := range *page.Positions {
			if pos.Symbol == "DOWNED5" {
				wantCost(t, "account page", pos.Cost, "400")
			}
		}
		setRates(t, p, "20", "35")
		summary := summarize(t, p)
		if summary.AfterTax == nil || len(summary.AfterTax.Holdings) != 1 {
			t.Fatalf("after tax = %+v, want one holding", summary.AfterTax)
		}
		wantCost(t, "after tax", summary.AfterTax.Holdings[0].Cost, "400")
	})
}

func TestOwnedCost_MoreVestingAddsCostAndUndoRestores(t *testing.T) {
	p := newPortfolio(t)
	plan, stock := ownedVesting(t, p, "DOWNED6")
	p.prices(stock, on(5, 12), "11")
	batch := p.entry(plan, stock, on(5, 12), "10", model.IncomeCategorySlug)
	seedVestComplete(t, p.g, p.user, plan, stock, on(5, 14).Add(13*time.Hour), "100", "50")
	wantCost(t, "Investments after vesting", holdingOf(t, p.read(service.PortfolioQuery{Span: year()}), stock).Cost, "510")
	page := accountPage(t, p, plan)
	if page.Positions == nil || len(*page.Positions) != 1 {
		t.Fatalf("account positions = %+v, want one", page.Positions)
	}
	pos := (*page.Positions)[0]
	wantCost(t, "account after vesting", pos.Cost, "510")
	if pos.Gain == nil || !pos.Gain.Equal(decimal.NewFromInt(90)) {
		t.Errorf("account gain after vesting = %v, want 90", pos.Gain)
	}

	if err := p.g.Delete(batch).Error; err != nil {
		t.Fatal(err)
	}
	if err := p.g.Unscoped().Where("account_id = ? AND asset_id = ? AND as_of = ?", plan, stock, on(5, 14).Add(13*time.Hour)).Delete(&model.HoldingVestingEvidence{}).Error; err != nil {
		t.Fatal(err)
	}
	wantCost(t, "Investments after undo", holdingOf(t, p.read(service.PortfolioQuery{Span: year()}), stock).Cost, "400")
	page = accountPage(t, p, plan)
	pos = (*page.Positions)[0]
	wantCost(t, "account after undo", pos.Cost, "400")
	if pos.Gain == nil || !pos.Gain.Equal(decimal.NewFromInt(80)) {
		t.Errorf("account gain after undo = %v, want 80", pos.Gain)
	}
}

func TestOwnedCost_HouseholdSharedLedgerUsesSameRule(t *testing.T) {
	ctx := t.Context()
	p := newPortfolio(t)
	plan, stock := ownedVesting(t, p, "DOWNED7")
	member := seedTestUser(t, p.g)
	home := &model.Household{Name: "Owned cost home"}
	if err := p.g.Create(home).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.g.Unscoped().Where("account_id = ?", plan).Delete(&model.AccountShare{})
		p.g.Unscoped().Where("household_id = ?", home.ID).Delete(&model.HouseholdMember{})
		p.g.Unscoped().Where("household_id = ?", home.ID).Delete(&model.AccountShare{})
		p.g.Unscoped().Delete(&model.Household{}, home.ID)
	})
	for _, m := range []*model.HouseholdMember{
		{HouseholdID: home.ID, UserID: p.user, Role: model.RoleOwner, JoinedAt: time.Now()},
		{HouseholdID: home.ID, UserID: member, Role: model.RoleViewOnly, JoinedAt: time.Now()},
	} {
		if err := p.g.Create(m).Error; err != nil {
			t.Fatal(err)
		}
	}
	share := &model.AccountShare{AccountID: plan, HouseholdID: home.ID, Visibility: model.VisibilityBalanceAndTxns}
	if err := p.g.Create(share).Error; err != nil {
		t.Fatal(err)
	}
	homeSvc := household.NewService(p.g, "secret")
	sharedBook, err := homeSvc.Book(ctx, member)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := p.svc.Portfolio(ctx, sharedBook, service.PortfolioQuery{Span: year()})
	if err != nil {
		t.Fatal(err)
	}
	h := holdingOf(t, shared, stock)
	wantCost(t, "household shared ledger", h.Cost, "400")
	if !h.Value.Equal(decimal.NewFromInt(480)) {
		t.Errorf("household shared value = %s, want 480", h.Value)
	}

	if err := p.g.Model(share).Update("visibility", model.VisibilityBalanceOnly).Error; err != nil {
		t.Fatal(err)
	}
	sharedBook, err = homeSvc.Book(ctx, member)
	if err != nil {
		t.Fatal(err)
	}
	balanceOnly, err := p.svc.Portfolio(ctx, sharedBook, service.PortfolioQuery{Span: year()})
	if err != nil {
		t.Fatal(err)
	}
	if len(balanceOnly.Holdings) != 0 {
		t.Errorf("balance-only shared holdings = %+v, want none", balanceOnly.Holdings)
	}
	if balanceOnly.Shared == nil || balanceOnly.Shared.Value != "480" {
		t.Errorf("balance-only shared = %+v, want value 480", balanceOnly.Shared)
	}
	raw, err := json.Marshal(balanceOnly)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"cost"`) {
		t.Errorf("balance-only portfolio exposes cost: %s", raw)
	}
}

// Vested shares moved to a broker leave only unvested ones in the stock plan.
// Those have no cost and do not hide the cost of the shares owned elsewhere.
func TestOwnedCost_AccountWithOnlyUnvestedSharesDoesNotHideTheRest(t *testing.T) {
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "DOWNED8")
	p.prices(stock, on(5, 1), "10", on(5, 14), "12")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(5, 1), "1000", model.KindOpeningBalance)
	p.trade(broker, on(5, 1), stock, "40", p.usd, "400")
	plan := p.account("Equity plan", "investment")
	p.entry(plan, stock, on(5, 1), "60", model.IncomeCategorySlug)
	other := stockAsset(t, p.g, "DOWNED9")
	p.prices(other, on(5, 1), "5", on(5, 14), "6")
	p.entry(plan, other, on(5, 1), "10", model.IncomeCategorySlug)
	p.settle()
	seedVestComplete(t, p.g, p.user, plan, stock, on(5, 14).Add(12*time.Hour), "60", "0")
	t.Cleanup(func() { p.g.Unscoped().Where("account_id = ?", plan).Delete(&model.HoldingVestingEvidence{}) })

	cost := func() *decimal.Decimal {
		return holdingOf(t, p.read(service.PortfolioQuery{Span: year()}), stock).Cost
	}
	wantCost(t, "shares owned at the broker", cost(), "400")
	seedVestComplete(t, p.g, p.user, plan, other, on(5, 14).Add(12*time.Hour), "10", "10")
	if gain := accountPage(t, p, plan).HoldingsGain; gain == nil || gain.Unknown != 0 || !gain.Cost.Equal(decimal.NewFromInt(50)) {
		t.Errorf("plan account holdings gain = %+v, want cost 50 and none unknown", gain)
	}

	seedVestUnknown(t, p.g, p.user, plan, stock, on(5, 14).Add(13*time.Hour), "60", "Vesting details missing from this report", true)
	wantCost(t, "unclear vesting in the plan", cost(), "")

	if err := p.g.Unscoped().Where("account_id = ? AND as_of = ?", plan, on(5, 14).Add(13*time.Hour)).Delete(&model.HoldingVestingEvidence{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := p.g.Where("account_id = ? AND asset_id = ?", broker, stock).Delete(&model.Position{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := p.g.Where("account_id = ?", broker).Delete(&model.Transaction{}).Error; err != nil {
		t.Fatal(err)
	}
	wantCost(t, "nothing owned anywhere", cost(), "")
}
