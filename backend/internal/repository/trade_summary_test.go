package repository_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestTradeSummaryCountsExplicitUnpairedBuysOnce(t *testing.T) {
	g := openTestDB(t)
	user := seedTestUser(t, g)
	otherUser := seedTestUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)

	account := &model.Account{UserID: user, Name: "Synthetic broker", InstitutionSlug: "fixture", AccountType: "investment", PrimaryQuoteAssetID: usd}
	hidden := &model.Account{UserID: user, Name: "Outside book", InstitutionSlug: "fixture", AccountType: "investment", PrimaryQuoteAssetID: usd}
	foreign := &model.Account{UserID: otherUser, Name: "Another user", InstitutionSlug: "fixture", AccountType: "investment", PrimaryQuoteAssetID: usd}
	for _, a := range []*model.Account{account, hidden, foreign} {
		if err := g.Create(a).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id IN ?", []int64{account.ID, hidden.ID, foreign.ID}).Delete(&model.Transaction{})
	})

	var buy, transfer, rewards model.Category
	for slug, out := range map[string]*model.Category{model.InvestmentBuysCategorySlug: &buy, model.TransferCategorySlug: &transfer, model.RewardsCategorySlug: &rewards} {
		if err := g.Where("slug = ? AND deleted_at IS NULL", slug).First(out).Error; err != nil {
			t.Fatalf("category %s: %v", slug, err)
		}
	}
	child := &model.Category{UserID: &user, Name: "Employer shares", Slug: "trade-summary-child-" + time.Now().Format("150405.000000000"), ParentID: &buy.ID}
	if err := g.Create(child).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(child) })

	asset := func(symbol, kind string, price string) int64 {
		a := &model.Asset{Symbol: symbol + "-" + time.Now().Format("150405.000000000"), Kind: kind}
		if err := g.Create(a).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(a) })
		if price != "" {
			p := &model.Price{AssetID: a.ID, QuoteAssetID: usd, Price: decimal.RequireFromString(price), AsOf: time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), Source: "test"}
			if err := g.Create(p).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { g.Unscoped().Delete(p) })
		}
		return a.ID
	}
	stock1, stock2 := asset("TSONE", model.AssetKindEquity, "30"), asset("TSTWO", model.AssetKindEquity, "30")
	stock3, stock4 := asset("TSTHREE", model.AssetKindEquity, "25"), asset("TSFOUR", model.AssetKindEquity, "")

	var usdt model.Asset
	if err := g.Where("symbol = ? AND kind = ?", "USDT", model.AssetKindCrypto).FirstOrCreate(&usdt, model.Asset{Symbol: "USDT", Kind: model.AssetKindCrypto}).Error; err != nil {
		t.Fatal(err)
	}

	day := time.Date(2026, 5, 12, 0, 0, 0, 0, time.UTC)
	tx := func(accountID, assetID int64, categoryID *int64, kind, amount string, on time.Time) *model.Transaction {
		row := &model.Transaction{UserID: user, AccountID: accountID, AssetID: assetID, CategoryID: categoryID, Kind: kind,
			Amount: decimal.RequireFromString(amount), TransactionDate: on, Source: "manual"}
		if accountID == foreign.ID {
			row.UserID = otherUser
		}
		if err := g.Create(row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}

	// One unpaired explicit buy, one paired trade, a child buy category and one
	// explicit buy without a price count. Everything else is not a trade.
	tx(account.ID, stock1, &buy.ID, model.KindFlow, "20", day)
	pairedStock := tx(account.ID, stock2, &buy.ID, model.KindTradeLeg, "2", day)
	pairedCash := tx(account.ID, usd, &buy.ID, model.KindTradeLeg, "-60", day)
	if err := g.Model(pairedStock).Update("transfer_pair_id", pairedCash.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Model(pairedCash).Update("transfer_pair_id", pairedStock.ID).Error; err != nil {
		t.Fatal(err)
	}
	tx(account.ID, stock3, &child.ID, model.KindFlow, "4", day)
	tx(account.ID, stock4, &buy.ID, model.KindFlow, "6", day)

	tx(account.ID, stock1, &transfer.ID, model.KindFlow, "5", day)
	tx(account.ID, stock1, &rewards.ID, model.KindFlow, "3", day)
	tx(account.ID, usd, &buy.ID, model.KindFlow, "100", day)
	tx(account.ID, usdt.ID, &buy.ID, model.KindFlow, "10", day)
	tx(account.ID, stock1, &buy.ID, model.KindFlow, "-1", day)
	tx(account.ID, stock1, &buy.ID, model.KindTradeLeg, "1", day)
	tx(account.ID, stock1, &buy.ID, model.KindFlow, "7", day.AddDate(0, 0, -2))
	tx(hidden.ID, stock1, &buy.ID, model.KindFlow, "8", day)
	tx(foreign.ID, stock1, &buy.ID, model.KindFlow, "9", day)

	book := repository.Book{CurrencyOf: user, Balances: repository.Accounts(account.ID)}
	rows, err := repository.NewDashboardRepository(g).TradeSummaryByKind(t.Context(), book, day.AddDate(0, 0, -1), day.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Kind != model.AssetKindEquity || rows[0].LegCount != 4 || !rows[0].GrossValue.Equal(decimal.NewFromInt(760)) {
		t.Fatalf("trade summary = %+v, want equity count 4 gross 760", rows)
	}
}
