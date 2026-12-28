package mcptools_test

import (
	"fmt"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

func categoryID(t *testing.T, w *world, slug string) int64 {
	t.Helper()
	var c model.Category
	if err := w.db.Where("slug = ? AND deleted_at IS NULL", slug).First(&c).Error; err != nil {
		t.Fatalf("category %s: %v", slug, err)
	}
	return c.ID
}

func TestPortfolioActivityUnpairedBuyInMCPReports(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("portfolio-buy")
	account := w.account(user, "Synthetic broker", "investment")
	symbol := w.unique("EMP")
	stock := add(w, model.Asset{Symbol: symbol, Kind: model.AssetKindEquity, DisplayName: &symbol})
	buy, transfer := categoryID(t, w, model.InvestmentBuysCategorySlug), categoryID(t, w, model.TransferCategorySlug)
	day := today().AddDate(0, 0, -2)
	add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, Price: decimal.NewFromInt(50), AsOf: day, Source: "test"})
	row := add(w, model.Transaction{UserID: user, AccountID: account.ID, AssetID: stock.ID, CategoryID: &buy,
		Kind: model.KindFlow, Amount: decimal.NewFromInt(20), TransactionDate: day, Source: "manual"})
	c := w.connect(user)
	period := obj{"from": day.AddDate(0, 0, -1).Format("2006-01-02"), "to": day.Format("2006-01-02")}
	activity := obj{"kind": "buy", "from": period["from"], "to": period["to"], "limit": 50}

	portfolio := c.read("reports.portfolio", obj{"from": period["from"], "to": period["to"]})
	contains(t, portfolio, `"net_deposits":{"total":"1000","deposits":"1000","withdrawals":"0","other":"0"}`,
		fmt.Sprintf(`"transaction_id":%d`, row.ID), `"kind":"buy"`, `"quantity":"20"`, `"value":"-1000"`,
		`"value_estimated":true`, `"net_deposit":"1000"`)
	buys := c.read("reports.portfolio_activity", activity)
	contains(t, buys, `"kind":"buy"`, fmt.Sprintf(`"transaction_id":%d`, row.ID), `"value":"-1000"`, `"value_estimated":true`, `"quantity":"20"`, `"total":1`)
	lacks(t, buys, `"kind":"deposit"`)
	source := c.read("reports.portfolio_activity", obj{"kind": "deposits", "from": period["from"], "to": period["to"], "limit": 50})
	contains(t, source, fmt.Sprintf(`"transaction_id":%d`, row.ID), `"total":1`)
	all := c.read("reports.portfolio_activity", obj{"from": period["from"], "to": period["to"], "limit": 50})
	contains(t, all, `"kind":"buy"`, `"total":1`)
	lacks(t, all, `"kind":"deposit"`)
	trades := c.read("reports.trades", period)
	contains(t, trades, `"total_legs":1`, `"kind":"equity"`, `"leg_count":1`, `"gross_value":"1000"`)

	// The latest valid category decides. Changing it and back changes only how
	// the same row is read; no cash leg is created.
	if err := w.db.Model(&model.Transaction{}).Where("id = ?", row.ID).Update("category_id", transfer).Error; err != nil {
		t.Fatal(err)
	}
	depositPortfolio := c.read("reports.portfolio", obj{"from": period["from"], "to": period["to"]})
	contains(t, depositPortfolio, `"net_deposits":{"total":"1000","deposits":"1000","withdrawals":"0","other":"0"}`, `"kind":"deposit"`)
	lacks(t, depositPortfolio, `"value_estimated"`)
	contains(t, c.read("reports.portfolio_activity", activity), `"total":0`)
	lacks(t, c.read("reports.portfolio_activity", activity), `"kind":"buy"`)
	contains(t, c.read("reports.portfolio_activity", obj{"kind": "deposits", "from": period["from"], "to": period["to"], "limit": 50}),
		fmt.Sprintf(`"transaction_id":%d`, row.ID), `"total":1`)
	contains(t, c.read("reports.trades", period), `"total_legs":0`)

	if err := w.db.Model(&model.Transaction{}).Where("id = ?", row.ID).Update("category_id", buy).Error; err != nil {
		t.Fatal(err)
	}
	contains(t, c.read("reports.trades", period), `"total_legs":1`, `"kind":"equity"`, `"leg_count":1`, `"gross_value":"1000"`)
	contains(t, c.read("reports.portfolio_activity", activity), `"total":1`, `"kind":"buy"`, `"value_estimated":true`)

	// Without a quote the row is still a buy with its units. The summary counts
	// it too and leaves its value out of the gross figure.
	unpricedSymbol := w.unique("NOPRICE")
	unpriced := add(w, model.Asset{Symbol: unpricedSymbol, Kind: model.AssetKindEquity})
	second := add(w, model.Transaction{UserID: user, AccountID: account.ID, AssetID: unpriced.ID, CategoryID: &buy,
		Kind: model.KindFlow, Amount: decimal.NewFromInt(10), TransactionDate: day, Source: "manual"})
	buys = c.read("reports.portfolio_activity", activity)
	contains(t, buys, `"total":2`, `"kind":"buy"`, `"value":null`, `"value_estimated":true`, `"quantity":"10"`,
		fmt.Sprintf(`"transaction_id":%d`, second.ID))
	contains(t, c.read("reports.trades", period), `"total_legs":2`, `"kind":"equity"`, `"leg_count":2`, `"gross_value":"1000"`)
	var count int64
	if err := w.db.Model(&model.Transaction{}).Where("account_id = ?", account.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("reading and recategorizing created ledger rows: %d rows, want 2", count)
	}
}
