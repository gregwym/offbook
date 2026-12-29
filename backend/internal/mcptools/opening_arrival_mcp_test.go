package mcptools_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

func TestOpeningArrivalMCPViewsAgree(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("opening-arrival")
	checking := w.account(user, "Bank", "checking")
	item, plaidAccount := w.unique("item"), w.unique("plaid-account")
	broker := add(w, model.Account{
		UserID: user, Name: "Broker", InstitutionSlug: "test", AccountType: "investment",
		PrimaryQuoteAssetID: w.usd, IsActive: true, PlaidItemID: &item, PlaidAccountID: &plaidAccount,
	})
	symbol := w.unique("MCPF")
	fund := add(w, model.Asset{Symbol: symbol, Kind: model.AssetKindFund, DisplayName: &symbol})

	base := today().AddDate(0, 0, -120)
	day := func(n int) time.Time { return base.AddDate(0, 0, n-1) }
	add(w, model.Price{AssetID: fund.ID, QuoteAssetID: w.usd, Price: decimal.NewFromInt(10), AsOf: day(1), Source: "test"})
	add(w, model.Price{AssetID: fund.ID, QuoteAssetID: w.usd, Price: decimal.NewFromInt(10), AsOf: day(200), Source: "test"})
	add(w, model.Transaction{
		UserID: user, AccountID: checking.ID, AssetID: w.usd, Kind: model.KindOpeningBalance,
		Amount: decimal.NewFromInt(100000), TransactionDate: day(1), Source: "manual",
	})
	report := add(w, model.AccountBalanceObservation{
		UserID: user, AccountID: broker.ID, AssetID: w.usd, ObservedQuantity: decimal.NewFromInt(50000),
		AsOf: day(1).Add(15 * time.Hour), Source: "plaid",
	})
	add(w, model.Transaction{
		UserID: user, AccountID: broker.ID, AssetID: w.usd, Kind: model.KindOpeningBalance,
		Amount: decimal.NewFromInt(50000), TransactionDate: day(1), Source: "system",
		CausedByObservationID: &report.ID,
	})
	buy := func(n int, quantity, cash string) {
		sec := add(w, model.Transaction{
			UserID: user, AccountID: broker.ID, AssetID: fund.ID, Kind: model.KindTradeLeg,
			Amount: decimal.RequireFromString(quantity), TransactionDate: day(n), Source: "plaid",
		})
		cashLeg := add(w, model.Transaction{
			UserID: user, AccountID: broker.ID, AssetID: w.usd, Kind: model.KindTradeLeg,
			Amount: decimal.RequireFromString(cash), TransactionDate: day(n), Source: "plaid",
		})
		w.ok(w.db.Model(sec).Update("transfer_pair_id", cashLeg.ID).Error)
		w.ok(w.db.Model(cashLeg).Update("transfer_pair_id", sec.ID).Error)
	}
	buy(10, "3000", "-30000")
	transfer := categoryID(t, w, model.TransferCategorySlug)
	add(w, model.Transaction{
		UserID: user, AccountID: checking.ID, AssetID: w.usd, Kind: model.KindFlow, CategoryID: &transfer,
		Amount: decimal.NewFromInt(-30000), TransactionDate: day(11), Source: "plaid",
	})
	buy(100, "2000", "-20000")

	c := w.connect(user)
	balanceAt := func(n int) string {
		return c.read("balance_at", obj{"account_id": broker.ID, "on": day(n).Format(time.DateOnly)})
	}
	contains(t, balanceAt(9), `"balance":"0"`)
	contains(t, balanceAt(10), `"balance":"0"`, `"quantity":"-30000"`)
	contains(t, balanceAt(11), `"balance":"30000"`, `"quantity":"3000"`)
	contains(t, balanceAt(100), `"balance":"50000"`, `"quantity":"5000"`)

	netWorth := c.read("reports.net_worth", obj{"months": 12})
	contains(t, netWorth, `"total":`)
	lacks(t, netWorth, `"total":"150000"`)

	portfolio := c.read("reports.portfolio", obj{
		"from": day(1).Format(time.DateOnly), "to": day(105).Format(time.DateOnly), "account_id": broker.ID,
	})
	contains(t, portfolio, `"net_deposits":{"total":"50000"`, `"gain":{"total":"0"`, `"end":"50000"`)

	activity := c.read("reports.portfolio_activity", obj{
		"from": day(1).Format(time.DateOnly), "to": day(105).Format(time.DateOnly),
		"account_id": broker.ID, "kind": "deposits", "limit": 50,
	})
	contains(t, activity,
		fmt.Sprintf(`"date":"%s"`, day(11).Format(time.DateOnly)),
		fmt.Sprintf(`"date":"%s"`, day(100).Format(time.DateOnly)),
		`"kind":"added"`, `"net_deposit":"30000"`, `"net_deposit":"20000"`)
}
