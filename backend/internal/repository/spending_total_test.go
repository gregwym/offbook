package repository_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func day(s string) time.Time {
	v, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return v
}

func seedSpendAccount(t *testing.T, g *gorm.DB, userID int64, name, accountType string, quoteID int64) int64 {
	t.Helper()
	a := &model.Account{UserID: userID, Name: name, InstitutionSlug: "fixture", AccountType: accountType, PrimaryQuoteAssetID: quoteID, IsActive: true}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed account %s: %v", name, err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", a.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, a.ID)
	})
	return a.ID
}

func seedSpendCategory(t *testing.T, g *gorm.DB, userID int64, name string) int64 {
	t.Helper()
	c := &model.Category{UserID: &userID, Name: name, Slug: fmt.Sprintf("spend-%d-%d", time.Now().UnixNano(), len(name)), IsSystem: false}
	if err := g.Create(c).Error; err != nil {
		t.Fatalf("seed category %s: %v", name, err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, c.ID) })
	return c.ID
}

func seedSpendTx(t *testing.T, g *gorm.DB, tx *model.Transaction) *model.Transaction {
	t.Helper()
	if tx.Kind == "" {
		tx.Kind = model.KindFlow
	}
	if tx.Source == "" {
		tx.Source = "manual"
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed transaction: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Transaction{}, tx.ID) })
	return tx
}

func seedSpendPrice(t *testing.T, g *gorm.DB, assetID, quoteID int64, price string, asOf time.Time) {
	t.Helper()
	p := &model.Price{AssetID: assetID, QuoteAssetID: quoteID, Price: decimal.RequireFromString(price), AsOf: asOf, Source: "test"}
	if err := g.Create(p).Error; err != nil {
		t.Fatalf("seed price: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Price{}, p.ID) })
}

func seedSpendAsset(t *testing.T, g *gorm.DB, symbol, kind string) int64 {
	t.Helper()
	name := symbol
	a := &model.Asset{Symbol: symbol, Kind: kind, DisplayName: &name}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed asset %s: %v", symbol, err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, a.ID) })
	return a.ID
}

func wantSpending(t *testing.T, got repository.SpendingTotal, amount, currency string, complete bool) {
	t.Helper()
	if !got.Amount.Equal(decimal.RequireFromString(amount)) || got.Currency != currency || got.Complete != complete {
		t.Fatalf("SpendTotal = %s %s complete=%v, want %s %s complete=%v", got.Amount, got.Currency, got.Complete, amount, currency, complete)
	}
}

func TestTransactionRepository_SpendTotal_ConvertsAssetUnits(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID := seedTestUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	cashAcc := seedSpendAccount(t, g, userID, "Cash", "checking", usd)
	brokerageAcc := seedSpendAccount(t, g, userID, "Brokerage", "investment", usd)
	cat := seedSpendCategory(t, g, userID, "Equity tax")
	stock := seedSpendAsset(t, g, fmt.Sprintf("SPT%d", time.Now().UnixNano()), model.AssetKindEquity)

	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: brokerageAcc, AssetID: stock, CategoryID: &cat,
		Amount: decimal.RequireFromString("-3"), TransactionDate: day("2026-05-10")})
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: cashAcc, AssetID: usd, CategoryID: &cat,
		Amount: decimal.RequireFromString("-5"), TransactionDate: day("2026-05-10")})
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: cashAcc, AssetID: usd, CategoryID: &cat,
		Amount: decimal.RequireFromString("2"), TransactionDate: day("2026-05-12")})
	seedSpendPrice(t, g, stock, usd, "10", day("2026-05-01"))
	seedSpendPrice(t, g, stock, usd, "20", day("2026-05-10"))
	seedSpendPrice(t, g, stock, usd, "80", day("2026-06-01"))

	from, to := day("2026-05-01"), day("2026-05-31")
	base := repository.TransactionFilter{Spending: true, CategoryID: &cat, From: &from, To: &to}
	got, err := repo.SpendTotal(ctx, userID, base)
	if err != nil {
		t.Fatalf("SpendTotal: %v", err)
	}
	wantSpending(t, got, "63", "USD", true)

	t.Run("all matching pages, not just the requested page", func(t *testing.T) {
		f := base
		f.Limit, f.Offset = 1, 1
		got, err := repo.SpendTotal(ctx, userID, f)
		if err != nil {
			t.Fatal(err)
		}
		wantSpending(t, got, "63", "USD", true)
	})

	t.Run("account filter keeps only that account", func(t *testing.T) {
		f := base
		f.AccountID = &brokerageAcc
		got, err := repo.SpendTotal(ctx, userID, f)
		if err != nil {
			t.Fatal(err)
		}
		wantSpending(t, got, "60", "USD", true)
	})

	t.Run("a later market price does not change the historical amount", func(t *testing.T) {
		seedSpendPrice(t, g, stock, usd, "100", day("2026-06-02"))
		got, err := repo.SpendTotal(ctx, userID, base)
		if err != nil {
			t.Fatal(err)
		}
		wantSpending(t, got, "63", "USD", true)
	})

	t.Run("mapped asset uses the chosen asset's price", func(t *testing.T) {
		oldStock := seedSpendAsset(t, g, fmt.Sprintf("OLD%d", time.Now().UnixNano()), model.AssetKindEquity)
		if err := g.Exec(`INSERT INTO activity_asset_choices(user_id, account_id, asset_id, chosen_asset_id) VALUES (?, ?, ?, ?)`,
			userID, brokerageAcc, oldStock, stock).Error; err != nil {
			t.Fatalf("seed asset match: %v", err)
		}
		t.Cleanup(func() {
			g.Exec(`DELETE FROM activity_asset_choices WHERE user_id = ? AND account_id = ? AND asset_id = ?`, userID, brokerageAcc, oldStock)
		})
		seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: brokerageAcc, AssetID: oldStock, CategoryID: &cat,
			Amount: decimal.RequireFromString("-2"), TransactionDate: day("2026-05-14")})
		got, err := repo.SpendTotal(ctx, userID, base)
		if err != nil {
			t.Fatal(err)
		}
		wantSpending(t, got, "103", "USD", true)
	})
}

func TestTransactionRepository_SpendTotal_SplitLines(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID := seedTestUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	brokerageAcc := seedSpendAccount(t, g, userID, "Brokerage splits", "investment", usd)
	catX := seedSpendCategory(t, g, userID, "Split X")
	catY := seedSpendCategory(t, g, userID, "Split Y")
	stock := seedSpendAsset(t, g, fmt.Sprintf("SPL%d", time.Now().UnixNano()), model.AssetKindEquity)
	seedSpendPrice(t, g, stock, usd, "50", day("2026-05-10"))
	tx := seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: brokerageAcc, AssetID: stock, CategoryID: &catX,
		Amount: decimal.RequireFromString("-10"), TransactionDate: day("2026-05-10")})
	if err := repo.ReplaceSplits(ctx, userID, tx.ID, []model.TransactionSplit{
		{CategoryID: &catX, Amount: decimal.RequireFromString("-4")},
		{CategoryID: &catY, Amount: decimal.RequireFromString("-6")},
	}); err != nil {
		t.Fatalf("ReplaceSplits: %v", err)
	}
	from, to := day("2026-05-01"), day("2026-05-31")
	for _, tc := range []struct {
		name string
		cat  *int64
		want string
	}{
		{"category X counts only its line", &catX, "200"},
		{"category Y counts only its line", &catY, "300"},
		{"whole transaction counts both lines once", nil, "500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := repo.SpendTotal(ctx, userID, repository.TransactionFilter{Spending: true, CategoryID: tc.cat, From: &from, To: &to})
			if err != nil {
				t.Fatal(err)
			}
			wantSpending(t, got, tc.want, "USD", true)
		})
	}
}

func TestTransactionRepository_SpendTotal_MissingPriceIsIncomplete(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID := seedTestUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	cashAcc := seedSpendAccount(t, g, userID, "Cash missing", "checking", usd)
	brokerageAcc := seedSpendAccount(t, g, userID, "Brokerage missing", "investment", usd)
	cat := seedSpendCategory(t, g, userID, "Missing price")
	stock := seedSpendAsset(t, g, fmt.Sprintf("NOP%d", time.Now().UnixNano()), model.AssetKindEquity)
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: brokerageAcc, AssetID: stock, CategoryID: &cat,
		Amount: decimal.RequireFromString("-10"), TransactionDate: day("2026-05-10")})
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: cashAcc, AssetID: usd, CategoryID: &cat,
		Amount: decimal.RequireFromString("-20"), TransactionDate: day("2026-05-10")})
	from, to := day("2026-05-01"), day("2026-05-31")
	f := repository.TransactionFilter{Spending: true, CategoryID: &cat, From: &from, To: &to}
	got, err := repo.SpendTotal(ctx, userID, f)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "20", "USD", false)

	seedSpendPrice(t, g, stock, usd, "50", day("2026-05-10"))
	got, err = repo.SpendTotal(ctx, userID, f)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "520", "USD", true)
}

func TestTransactionRepository_SpendTotal_HonoursReportingCurrency(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID := seedTestUser(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", model.AssetKindFiat)
	usd := testutil.LookupUSDAssetID(t, g)
	if err := g.Model(&model.User{}).Where("id = ?", userID).Update("primary_currency_asset_id", eur).Error; err != nil {
		t.Fatal(err)
	}
	eurAcc := seedSpendAccount(t, g, userID, "Euro cash", "checking", eur)
	usdAcc := seedSpendAccount(t, g, userID, "Dollar cash", "checking", usd)
	cat := seedSpendCategory(t, g, userID, "Travel")
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: eurAcc, AssetID: eur, CategoryID: &cat,
		Amount: decimal.RequireFromString("-30"), TransactionDate: day("2026-05-10")})
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: usdAcc, AssetID: usd, CategoryID: &cat,
		Amount: decimal.RequireFromString("-20"), TransactionDate: day("2026-05-10")})
	from, to := day("2026-05-01"), day("2026-05-31")
	f := repository.TransactionFilter{Spending: true, CategoryID: &cat, From: &from, To: &to}

	got, err := repo.SpendTotal(ctx, userID, f)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "30", "EUR", false)

	usdFilter := f
	usdFilter.Currency = "usd"
	got, err = repo.SpendTotal(ctx, userID, usdFilter)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "20", "USD", false)

	// With USD->EUR on the day, the EUR book converts the dollar line. A budget
	// that fell back to USD still reports only its USD line, not a relabelled EUR sum.
	seedSpendPrice(t, g, usd, eur, "1.25", day("2026-05-10"))
	got, err = repo.SpendTotal(ctx, userID, f)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "55", "EUR", true)
	got, err = repo.SpendTotal(ctx, userID, usdFilter)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "20", "USD", false)

	seedSpendPrice(t, g, eur, usd, "0.8", day("2026-05-10"))
	got, err = repo.SpendTotal(ctx, userID, usdFilter)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "44", "USD", true)

	unknown := f
	unknown.Currency = "ZZZ"
	got, err = repo.SpendTotal(ctx, userID, unknown)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "55", "EUR", true)
}

func TestTransactionRepository_SpendTotal_FiltersScopeAndChanges(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID := seedTestUser(t, g)
	otherUser := seedTestUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	cashAcc := seedSpendAccount(t, g, userID, "Visible cash", "checking", usd)
	hiddenAcc := seedSpendAccount(t, g, userID, "Hidden cash", "checking", usd)
	if err := g.Model(&model.Account{}).Where("id = ?", hiddenAcc).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	catX := seedSpendCategory(t, g, userID, "Filter X")
	catY := seedSpendCategory(t, g, userID, "Filter Y")
	desc := func(s string) *string { return &s }
	first := seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: cashAcc, AssetID: usd, CategoryID: &catX,
		Amount: decimal.RequireFromString("-10"), TransactionDate: day("2026-05-01"), Description: desc("Coffee one"), Tags: model.Tags{"trip"}})
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: cashAcc, AssetID: usd, CategoryID: &catX,
		Amount: decimal.RequireFromString("-20"), TransactionDate: day("2026-05-02"), Description: desc("Tea two"), Tags: model.Tags{"home"}})
	third := seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: cashAcc, AssetID: usd, CategoryID: &catX,
		Amount: decimal.RequireFromString("-30"), TransactionDate: day("2026-05-03"), Description: desc("Coffee three"), Tags: model.Tags{"trip"}})
	hiddenAt := time.Now()
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: cashAcc, AssetID: usd, CategoryID: &catX,
		Amount: decimal.RequireFromString("-99"), TransactionDate: day("2026-05-04"), HiddenAt: &hiddenAt})
	seedSpendTx(t, g, &model.Transaction{UserID: userID, AccountID: hiddenAcc, AssetID: usd, CategoryID: &catX,
		Amount: decimal.RequireFromString("-77"), TransactionDate: day("2026-05-04")})
	seedSpendTx(t, g, &model.Transaction{UserID: otherUser, AccountID: seedSpendAccount(t, g, otherUser, "Other cash", "checking", usd), AssetID: usd, CategoryID: &catX,
		Amount: decimal.RequireFromString("-55"), TransactionDate: day("2026-05-04")})

	from, to := day("2026-05-01"), day("2026-05-31")
	base := repository.TransactionFilter{Spending: true, CategoryID: &catX, From: &from, To: &to}
	got, err := repo.SpendTotal(ctx, userID, base)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "60", "USD", true)

	search := base
	search.Search = "coffee"
	got, err = repo.SpendTotal(ctx, userID, search)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "40", "USD", true)

	tagged := base
	tagged.Tag = "trip"
	got, err = repo.SpendTotal(ctx, userID, tagged)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "40", "USD", true)

	paged := base
	paged.Limit, paged.Offset = 1, 1
	got, err = repo.SpendTotal(ctx, userID, paged)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "60", "USD", true)

	other, err := repo.SpendTotal(ctx, otherUser, base)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, other, "55", "USD", true)

	// Moving a date and categorizing a row again change the next read.
	if err := g.Model(&model.Transaction{}).Where("id = ?", first.ID).Update("transaction_date", day("2026-06-01")).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Model(&model.Transaction{}).Where("id = ?", third.ID).Update("category_id", catY).Error; err != nil {
		t.Fatal(err)
	}
	got, err = repo.SpendTotal(ctx, userID, base)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "20", "USD", true)
	yFilter := base
	yFilter.CategoryID = &catY
	got, err = repo.SpendTotal(ctx, userID, yFilter)
	if err != nil {
		t.Fatal(err)
	}
	wantSpending(t, got, "30", "USD", true)
}
