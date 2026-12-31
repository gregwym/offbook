package valuation_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func categoryID(t *testing.T, g *gorm.DB, slug string) int64 {
	t.Helper()
	var id int64
	if err := g.Raw("SELECT id FROM categories WHERE slug = ? AND deleted_at IS NULL", slug).Scan(&id).Error; err != nil || id == 0 {
		t.Fatalf("category %q: id %d err %v", slug, id, err)
	}
	return id
}

func seedClose(t *testing.T, g *gorm.DB, asset, quote int64, d time.Time, price string) {
	t.Helper()
	p := &model.Price{
		AssetID: asset, QuoteAssetID: quote,
		AsOf:   d.Add(24*time.Hour - time.Second),
		Price:  decimal.RequireFromString(price),
		Source: "test-close",
	}
	if err := repository.NewPriceRepository(g).Insert(context.Background(), p); err != nil {
		t.Fatalf("seed close: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("asset_id = ? AND quote_asset_id = ? AND source = 'test-close'", asset, quote).Delete(&model.Price{})
	})
}

func seedFlow(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, d time.Time, amount string, category *int64) *model.Transaction {
	t.Helper()
	row := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: assetID, CategoryID: category,
		Kind: model.KindFlow, Amount: decimal.RequireFromString(amount), TransactionDate: d, Source: "manual",
	}
	if err := g.Create(row).Error; err != nil {
		t.Fatalf("seed flow: %v", err)
	}
	return row
}

func recompute(t *testing.T, g *gorm.DB, userID, accountID, assetID, primary int64) valuation.RecomputeResult {
	t.Helper()
	res, err := valuation.Recompute(context.Background(), repository.NewTransactionRepository(g), repository.NewPriceRepository(g), userID, accountID, assetID, primary)
	if err != nil {
		t.Fatalf("recompute: %v", err)
	}
	return res
}

func expectCost(t *testing.T, res valuation.RecomputeResult, qty, cost string) {
	t.Helper()
	if !res.Quantity.Equal(decimal.RequireFromString(qty)) {
		t.Errorf("quantity = %s, want %s", res.Quantity, qty)
	}
	if cost == "" {
		if res.HasCostBasis {
			t.Errorf("cost = %s, want unknown", res.CostBasis)
		}
		return
	}
	if !res.HasCostBasis || !res.CostBasis.Equal(decimal.RequireFromString(cost)) {
		t.Errorf("cost = %s (known %v), want %s", res.CostBasis, res.HasCostBasis, cost)
	}
}

func TestRecompute_SplitKeepsTotalCost(t *testing.T) {
	g := openTestDB(t)
	userID, accountID, usd, asset := seedTradeAccount(t, g)
	createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(100), decimal.NewFromInt(50), day(2026, 1, 5))
	split := categoryID(t, g, model.StockSplitsCategorySlug)
	seedFlow(t, g, userID, accountID, asset, day(2026, 4, 22), "300", &split)
	expectCost(t, recompute(t, g, userID, accountID, asset, usd), "400", "5000")
}

func TestRecompute_VestedSharesWithheldSameDayOrderIndependent(t *testing.T) {
	for _, withholdFirst := range []bool{false, true} {
		name := "vest first"
		if withholdFirst {
			name = "withhold first"
		}
		t.Run(name, func(t *testing.T) {
			g := openTestDB(t)
			userID, accountID, usd, asset := seedTradeAccount(t, g)
			createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(10), decimal.NewFromInt(20), day(2026, 1, 2))
			seedClose(t, g, asset, usd, day(2026, 2, 2), "50")
			reward := categoryID(t, g, model.RewardsCategorySlug)
			if withholdFirst {
				seedFlow(t, g, userID, accountID, asset, day(2026, 2, 2), "-40", nil)
				seedFlow(t, g, userID, accountID, asset, day(2026, 2, 2), "100", &reward)
			} else {
				seedFlow(t, g, userID, accountID, asset, day(2026, 2, 2), "100", &reward)
				seedFlow(t, g, userID, accountID, asset, day(2026, 2, 2), "-40", nil)
			}
			expectCost(t, recompute(t, g, userID, accountID, asset, usd), "70", "3200")
		})
	}
}

func TestRecompute_VestedSharesWithheldAndSoldSameDay(t *testing.T) {
	g := openTestDB(t)
	userID, accountID, usd, asset := seedTradeAccount(t, g)
	createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(10), decimal.NewFromInt(20), day(2026, 1, 2))
	seedClose(t, g, asset, usd, day(2026, 2, 2), "50")
	reward := categoryID(t, g, model.RewardsCategorySlug)
	seedFlow(t, g, userID, accountID, asset, day(2026, 2, 2), "100", &reward)
	seedFlow(t, g, userID, accountID, asset, day(2026, 2, 2), "-60", nil)
	seedFlow(t, g, userID, accountID, asset, day(2026, 2, 2), "-40", nil)
	expectCost(t, recompute(t, g, userID, accountID, asset, usd), "10", "200")
}

func TestRecompute_EmployeePurchaseUsesThatDaysClose(t *testing.T) {
	g := openTestDB(t)
	userID, accountID, usd, asset := seedTradeAccount(t, g)
	seedClose(t, g, asset, usd, day(2026, 3, 3), "30")
	buy := categoryID(t, g, model.InvestmentBuysCategorySlug)
	seedFlow(t, g, userID, accountID, asset, day(2026, 3, 3), "20", &buy)
	expectCost(t, recompute(t, g, userID, accountID, asset, usd), "20", "600")
}

func TestRecompute_CloseUsesPreviousTradingDayWithinWindow(t *testing.T) {
	t.Run("saturday uses friday close", func(t *testing.T) {
		g := openTestDB(t)
		userID, accountID, usd, asset := seedTradeAccount(t, g)
		seedClose(t, g, asset, usd, day(2026, 3, 13), "40") // Friday
		reward := categoryID(t, g, model.RewardsCategorySlug)
		seedFlow(t, g, userID, accountID, asset, day(2026, 3, 14), "5", &reward) // Saturday
		expectCost(t, recompute(t, g, userID, accountID, asset, usd), "5", "200")
	})
	t.Run("too old is unknown not zero", func(t *testing.T) {
		g := openTestDB(t)
		userID, accountID, usd, asset := seedTradeAccount(t, g)
		seedClose(t, g, asset, usd, day(2026, 3, 6), "40") // 8 days before Saturday
		reward := categoryID(t, g, model.RewardsCategorySlug)
		seedFlow(t, g, userID, accountID, asset, day(2026, 3, 14), "5", &reward)
		expectCost(t, recompute(t, g, userID, accountID, asset, usd), "5", "")
	})
	t.Run("close added later updates cost", func(t *testing.T) {
		g := openTestDB(t)
		userID, accountID, usd, asset := seedTradeAccount(t, g)
		reward := categoryID(t, g, model.RewardsCategorySlug)
		seedFlow(t, g, userID, accountID, asset, day(2026, 3, 16), "8", &reward)
		expectCost(t, recompute(t, g, userID, accountID, asset, usd), "8", "")
		seedClose(t, g, asset, usd, day(2026, 3, 16), "12")
		expectCost(t, recompute(t, g, userID, accountID, asset, usd), "8", "96")
	})
}

func TestRecompute_FilledTotalCostOnOpening(t *testing.T) {
	g := openTestDB(t)
	userID, accountID, usd, asset := seedTradeAccount(t, g)
	opening := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: asset, Kind: model.KindOpeningBalance,
		Amount: decimal.NewFromInt(5), TransactionDate: day(2026, 1, 2), Source: "system",
	}
	if err := g.Create(opening).Error; err != nil {
		t.Fatal(err)
	}
	createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(1), decimal.NewFromInt(100), day(2026, 1, 5))
	expectCost(t, recompute(t, g, userID, accountID, asset, usd), "6", "")

	cost := decimal.NewFromInt(400)
	if err := g.Model(&model.Transaction{}).Where("id = ?", opening.ID).Update("total_cost", cost).Error; err != nil {
		t.Fatal(err)
	}
	expectCost(t, recompute(t, g, userID, accountID, asset, usd), "6", "500")

	if err := g.Model(&model.Transaction{}).Where("id = ?", opening.ID).Update("total_cost", nil).Error; err != nil {
		t.Fatal(err)
	}
	expectCost(t, recompute(t, g, userID, accountID, asset, usd), "6", "")
}

func TestRecompute_TransferAndUncategorizedInflowCanBeFilled(t *testing.T) {
	for _, slug := range []string{model.TransferCategorySlug, ""} {
		name := slug
		if name == "" {
			name = "uncategorized"
		}
		t.Run(name, func(t *testing.T) {
			g := openTestDB(t)
			userID, accountID, usd, asset := seedTradeAccount(t, g)
			var cat *int64
			if slug != "" {
				id := categoryID(t, g, slug)
				cat = &id
			}
			row := seedFlow(t, g, userID, accountID, asset, day(2026, 2, 2), "4", cat)
			expectCost(t, recompute(t, g, userID, accountID, asset, usd), "4", "")
			cost := decimal.NewFromInt(160)
			if err := g.Model(&model.Transaction{}).Where("id = ?", row.ID).Update("total_cost", cost).Error; err != nil {
				t.Fatal(err)
			}
			expectCost(t, recompute(t, g, userID, accountID, asset, usd), "4", "160")
		})
	}
}

func TestRecompute_CashLegBeatsFilledTotalCost(t *testing.T) {
	g := openTestDB(t)
	userID, accountID, usd, asset := seedTradeAccount(t, g)
	createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(10), decimal.NewFromInt(100), day(2026, 1, 5))
	if err := g.Model(&model.Transaction{}).Where("user_id = ? AND asset_id = ? AND amount > 0", userID, asset).Update("total_cost", decimal.NewFromInt(123)).Error; err != nil {
		t.Fatal(err)
	}
	expectCost(t, recompute(t, g, userID, accountID, asset, usd), "10", "1000")
}

func TestRecompute_SameDayBuyThenSellKeepsRowOrder(t *testing.T) {
	t.Run("empty then buy and sell", func(t *testing.T) {
		g := openTestDB(t)
		userID, accountID, usd, asset := seedTradeAccount(t, g)
		createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(10), decimal.NewFromInt(100), day(2026, 1, 5))
		createPair(t, g, userID, accountID, asset, usd, "sell", decimal.NewFromInt(5), decimal.NewFromInt(120), day(2026, 1, 5))
		expectCost(t, recompute(t, g, userID, accountID, asset, usd), "5", "500")
	})
	t.Run("existing plus buy then sell", func(t *testing.T) {
		g := openTestDB(t)
		userID, accountID, usd, asset := seedTradeAccount(t, g)
		createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(10), decimal.NewFromInt(100), day(2026, 1, 2))
		createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(10), decimal.NewFromInt(200), day(2026, 1, 5))
		createPair(t, g, userID, accountID, asset, usd, "sell", decimal.NewFromInt(10), decimal.NewFromInt(220), day(2026, 1, 5))
		expectCost(t, recompute(t, g, userID, accountID, asset, usd), "10", "1500")
	})
	t.Run("split then sell", func(t *testing.T) {
		g := openTestDB(t)
		userID, accountID, usd, asset := seedTradeAccount(t, g)
		createPair(t, g, userID, accountID, asset, usd, "buy", decimal.NewFromInt(100), decimal.NewFromInt(50), day(2026, 1, 2))
		split := categoryID(t, g, model.StockSplitsCategorySlug)
		seedFlow(t, g, userID, accountID, asset, day(2026, 4, 22), "300", &split)
		createPair(t, g, userID, accountID, asset, usd, "sell", decimal.NewFromInt(100), decimal.NewFromInt(70), day(2026, 4, 22))
		expectCost(t, recompute(t, g, userID, accountID, asset, usd), "300", "3750")
	})
}
