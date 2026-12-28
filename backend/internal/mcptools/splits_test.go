package mcptools_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

// A split that a broker booked a day late counts from the day the price changed.
func TestBalanceAt_SplitBookedLate(t *testing.T) {
	w := newWorld(t, config.Config{})
	owner := w.user("split")
	account := w.account(owner, "Broker", "investment")
	symbol := w.unique("SPLIT")
	stock := add(w, model.Asset{Symbol: symbol, Kind: model.AssetKindEquity, QuoteCurrencyAssetID: &w.usd})
	var split model.Category
	w.ok(w.db.Where("slug = ?", model.StockSplitsCategorySlug).First(&split).Error)
	effective := today().AddDate(0, 0, -10)
	day := func(n int) time.Time { return effective.AddDate(0, 0, n) }
	for on, price := range map[time.Time]string{day(-20): "600", effective: "100"} {
		add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, AsOf: on, Price: decimal.RequireFromString(price), Source: "test"})
	}
	w.ok(w.db.Exec("INSERT INTO stock_splits (asset_id, effective_on) VALUES (?, ?)", stock.ID, effective).Error)
	add(w, model.Transaction{UserID: owner, AccountID: account.ID, AssetID: stock.ID, Source: "manual", Kind: model.KindFlow, TransactionDate: day(-20), Amount: decimal.NewFromInt(10)})
	add(w, model.Transaction{UserID: owner, AccountID: account.ID, AssetID: stock.ID, Source: "manual", Kind: model.KindFlow, TransactionDate: day(1), Amount: decimal.NewFromInt(50), CategoryID: &split.ID})
	c := w.connect(owner)
	for n, units := range map[int]string{-1: "10", 0: "60", 1: "60", 2: "60"} {
		contains(t, c.read("balance_at", obj{"account_id": account.ID, "on": day(n).Format(time.DateOnly)}), `"balance":"6000"`, `"quantity":"`+units+`"`)
	}
}
