package mcptools_test

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

func mcpDec(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func TestVestingVisibilityMCP(t *testing.T) {
	w := newWorld(t, config.Config{})
	owner, member := w.user("vest-owner"), w.user("vest-member")
	symbol := w.unique("VESTM")
	stock := add(w, model.Asset{Symbol: symbol, Kind: model.AssetKindEquity, DisplayName: &symbol})
	plan := w.account(owner, "Equity award", "investment")
	base := today().AddDate(0, 0, -2)
	evAt := base.Add(12 * time.Hour)
	entry := add(w, model.Transaction{UserID: owner, AccountID: plan.ID, AssetID: stock.ID, Kind: model.KindOpeningBalance,
		Amount: decimal.NewFromInt(100), TransactionDate: base, Source: "manual"})
	position := add(w, model.Position{UserID: owner, AccountID: plan.ID, AssetID: stock.ID, Quantity: decimal.NewFromInt(100)})
	price := add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, Price: decimal.NewFromInt(10), AsOf: base, Source: "test"})
	evidence := add(w, model.HoldingVestingEvidence{UserID: owner, AccountID: plan.ID, AssetID: stock.ID, AsOf: evAt, Source: "plaid",
		Quantity: mcpDec("100"), VestedQuantity: mcpDec("40"), UnvestedQuantity: mcpDec("60"), UnknownQuantity: mcpDec("0"),
		Currency: "USD", State: model.VestingComplete, StockPlan: true})
	t.Cleanup(func() {
		w.db.Unscoped().Where("account_id = ?", plan.ID).Delete(&model.HoldingVestingEvidence{})
		w.db.Unscoped().Where("account_id = ?", plan.ID).Delete(&model.AccountShare{})
		w.db.Unscoped().Delete(&model.Price{}, price.ID)
		w.db.Unscoped().Delete(&model.Position{}, position.ID)
		w.db.Unscoped().Delete(&model.Transaction{}, entry.ID)
		w.db.Unscoped().Delete(&model.HoldingVestingEvidence{}, evidence.ID)
	})

	c := w.connect(owner)
	summary := c.read("reports.summary", obj{})
	contains(t, summary, `"net_worth":"400"`, `"net_worth_complete":true`)
	accounts := c.read("reports.accounts", obj{})
	contains(t, accounts, `"balance":"400"`, `"complete":true`)
	positions := c.read("positions", obj{})
	contains(t, positions, `"value":"400"`, `"quantity":"100"`, `"vested_quantity":"40"`, `"unvested_quantity":"60"`, `"vesting_state":"complete"`)
	portfolio := c.read("reports.portfolio", obj{})
	contains(t, portfolio, `"end":"400"`, `"vested_quantity":"40"`, `"unvested_quantity":"60"`)
	balanceAt := c.read("balance_at", obj{"account_id": plan.ID, "on": base.Format(time.DateOnly)})
	contains(t, balanceAt, `"balance":"400"`, `"vested_quantity":"40"`, `"unvested_quantity":"60"`, `"prices_complete":true`)

	// Household balance-only share: member sees the same value but no holding
	// detail, source or vesting fields.
	home := add(w, model.Household{Name: "MCP vesting home"})
	add(w, model.HouseholdMember{HouseholdID: home.ID, UserID: owner, Role: model.RoleOwner, JoinedAt: time.Now()})
	add(w, model.HouseholdMember{HouseholdID: home.ID, UserID: member, Role: model.RoleViewOnly, JoinedAt: time.Now()})
	add(w, model.AccountShare{AccountID: plan.ID, HouseholdID: home.ID, Visibility: model.VisibilityBalanceOnly})
	t.Cleanup(func() {
		w.db.Unscoped().Where("household_id = ?", home.ID).Delete(&model.AccountShare{})
		w.db.Unscoped().Where("household_id = ?", home.ID).Delete(&model.HouseholdMember{})
		w.db.Unscoped().Delete(&model.Household{}, home.ID)
	})
	viewer := w.connect(member)
	sharedPortfolio := viewer.read("reports.portfolio", obj{"shared": true})
	contains(t, sharedPortfolio, `"value":"400"`)
	for _, secret := range []string{symbol, "vested", "unvested", "vesting", "holding_sources"} {
		if strings.Contains(strings.ToLower(sharedPortfolio), strings.ToLower(secret)) {
			t.Errorf("balance-only portfolio exposes %q: %s", secret, sharedPortfolio)
		}
	}
	sharedSummary := viewer.read("reports.summary", obj{"shared": true})
	contains(t, sharedSummary, `"net_worth":"400"`)
	if strings.Contains(sharedSummary, symbol) || strings.Contains(sharedSummary, "vested") {
		t.Errorf("balance-only summary exposes holding detail: %s", sharedSummary)
	}
	// A member cannot read the owner's position detail or past balance.
	if got := viewer.read("positions", obj{}); strings.Contains(got, symbol) || strings.Contains(got, `"value":"400"`) {
		t.Errorf("member positions expose owner holding: %s", got)
	}
	viewer.refuses("balance_at", obj{"account_id": plan.ID, "on": base.Format(time.DateOnly)}, "")
}

func TestStatementVestingVisibilityMCP(t *testing.T) {
	w := newWorld(t, config.Config{})
	owner := w.user("statement-vest-owner")
	symbol := w.unique("STVEST")
	stock := add(w, model.Asset{Symbol: symbol, Kind: model.AssetKindEquity, DisplayName: &symbol})
	plan := w.account(owner, "Equity plan", "investment")
	base := today().AddDate(0, 0, -2)
	evAt := base.Add(12 * time.Hour)
	entry := add(w, model.Transaction{UserID: owner, AccountID: plan.ID, AssetID: stock.ID, Kind: model.KindOpeningBalance,
		Amount: decimal.NewFromInt(100), TransactionDate: base, Source: "manual"})
	position := add(w, model.Position{UserID: owner, AccountID: plan.ID, AssetID: stock.ID, Quantity: decimal.NewFromInt(100)})
	price := add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, Price: decimal.NewFromInt(10), AsOf: base, Source: "test"})
	evidence := add(w, model.HoldingVestingEvidence{UserID: owner, AccountID: plan.ID, AssetID: stock.ID, AsOf: evAt,
		Source: model.VestingSourceStatement, Quantity: mcpDec("100"), VestedQuantity: mcpDec("40"),
		UnvestedQuantity: mcpDec("60"), UnknownQuantity: mcpDec("0"), Currency: "USD", State: model.VestingComplete})
	t.Cleanup(func() {
		w.db.Unscoped().Where("account_id = ?", plan.ID).Delete(&model.HoldingVestingEvidence{})
		w.db.Unscoped().Where("account_id = ?", plan.ID).Delete(&model.AccountShare{})
		w.db.Unscoped().Delete(&model.Price{}, price.ID)
		w.db.Unscoped().Delete(&model.Position{}, position.ID)
		w.db.Unscoped().Delete(&model.Transaction{}, entry.ID)
		w.db.Unscoped().Delete(&model.HoldingVestingEvidence{}, evidence.ID)
	})
	c := w.connect(owner)
	summary := c.read("reports.summary", obj{})
	contains(t, summary, `"net_worth":"400"`, `"net_worth_complete":true`)
	accounts := c.read("reports.accounts", obj{})
	contains(t, accounts, `"balance":"400"`, `"complete":true`)
	positions := c.read("positions", obj{})
	contains(t, positions, `"value":"400"`, `"quantity":"100"`, `"vested_quantity":"40"`, `"unvested_quantity":"60"`, `"vesting_state":"complete"`)
	portfolio := c.read("reports.portfolio", obj{})
	contains(t, portfolio, `"end":"400"`, `"vested_quantity":"40"`, `"unvested_quantity":"60"`)
	balanceAt := c.read("balance_at", obj{"account_id": plan.ID, "on": base.Format(time.DateOnly)})
	contains(t, balanceAt, `"balance":"400"`, `"vested_quantity":"40"`, `"unvested_quantity":"60"`, `"prices_complete":true`)
}
