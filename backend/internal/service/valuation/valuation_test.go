package valuation_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestMain(m *testing.M) {
	os.Exit(testutil.RunWithTestDB(m))
}

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.OpenTestDB(t)
}

func newSvc(t *testing.T) (*valuation.Service, *gorm.DB) {
	t.Helper()
	g := openTestDB(t)
	svc := valuation.NewService(
		repository.NewPositionRepository(g),
		repository.NewPriceRepository(g),
		repository.NewAssetRepository(g),
		repository.NewAccountRepository(g),
	)
	return svc, g
}

func seedUser(t *testing.T, g *gorm.DB, label string) int64 {
	t.Helper()
	u := &model.User{
		Email:                  fmt.Sprintf("val-%s-%d@example.test", label, time.Now().UnixNano()),
		PasswordHash:           "x",
		LastScope:              model.ScopePersonal,
		DefaultScope:           model.ScopePersonal,
		PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, g),
	}
	if err := g.Create(u).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Position{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Account{})
		g.Unscoped().Delete(&model.User{}, u.ID)
	})
	return u.ID
}

func seedAccount(t *testing.T, g *gorm.DB, userID int64, label string, currency string) *model.Account {
	t.Helper()
	a := &model.Account{
		UserID:              userID,
		Name:                "val-" + label + "-" + fmt.Sprintf("%d", time.Now().UnixNano()),
		InstitutionSlug:     "fixture",
		AccountType:         "checking",
		Currency:            currency,
		PrimaryQuoteAssetID: testutil.LookupAssetID(t, g, currency, "fiat"),
		IsActive:            true,
	}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Account{}, a.ID) })
	return a
}

func upsertPosition(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, quantity string) *model.Position {
	t.Helper()
	q, _ := decimal.NewFromString(quantity)
	p := &model.Position{UserID: userID, AccountID: accountID, AssetID: assetID, Quantity: q}
	if err := g.Create(p).Error; err != nil {
		t.Fatalf("seed position: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Position{}, p.ID) })
	return p
}

func insertPrice(t *testing.T, g *gorm.DB, assetID, quoteAssetID int64, price string, asOf time.Time) {
	t.Helper()
	pr, _ := decimal.NewFromString(price)
	p := &model.Price{AssetID: assetID, QuoteAssetID: quoteAssetID, Price: pr, AsOf: asOf, Source: "test"}
	if err := g.Create(p).Error; err != nil {
		t.Fatalf("seed price: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Price{}, p.ID) })
}

// TestValue_SameAsset returns quantity directly — the cheapest hop, with no
// price lookup.
func TestValue_SameAsset(t *testing.T) {
	svc, g := newSvc(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	userID := seedUser(t, g, "same")
	acct := seedAccount(t, g, userID, "chk", "USD")

	pos := upsertPosition(t, g, userID, acct.ID, usd, "1234.56")
	got, err := svc.Value(ctx, *pos, time.Now(), usd)
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if got.Value.String() != "1234.56" {
		t.Errorf("Value = %q, want 1234.56", got.Value.String())
	}
}

// TestValue_DirectPrice takes the asset → quote price as-is.
func TestValue_DirectPrice(t *testing.T) {
	svc, g := newSvc(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	userID := seedUser(t, g, "direct")
	acct := seedAccount(t, g, userID, "eur", "EUR")

	pos := upsertPosition(t, g, userID, acct.ID, eur, "100")
	insertPrice(t, g, eur, usd, "1.10", time.Now().Add(-time.Hour))

	got, err := svc.Value(ctx, *pos, time.Now(), usd)
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if got.Value.String() != "110" {
		t.Errorf("Value = %q, want 110 (100 EUR × 1.10)", got.Value.String())
	}
}

// TestValue_TwoHopFX walks asset → native quote → user quote when no direct
// price exists. AAPL is quoted natively in USD; we ask for the value in EUR.
func TestValue_TwoHopFX(t *testing.T) {
	svc, g := newSvc(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	// AAPL with native quote USD.
	aapl := &model.Asset{Symbol: "AAPL-VAL", Kind: model.AssetKindEquity, QuoteCurrencyAssetID: &usd, Precision: 8}
	if err := g.Create(aapl).Error; err != nil {
		t.Fatalf("seed AAPL: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, aapl.ID) })

	userID := seedUser(t, g, "twohop")
	acct := seedAccount(t, g, userID, "brk", "EUR")

	pos := upsertPosition(t, g, userID, acct.ID, aapl.ID, "10")
	asOf := time.Now()
	// AAPL → USD = 200; USD → EUR = 0.9. Value in EUR = 10 × 200 × 0.9 = 1800.
	insertPrice(t, g, aapl.ID, usd, "200", asOf.Add(-time.Hour))
	insertPrice(t, g, usd, eur, "0.9", asOf.Add(-time.Hour))

	got, err := svc.Value(ctx, *pos, asOf, eur)
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if got.Value.String() != "1800" {
		t.Errorf("Value = %q, want 1800", got.Value.String())
	}
}

// TestValue_OldPriceStillCounts: age never removes a price. The date it is
// from travels with the value; across two hops it is the older one.
func TestValue_OldPriceStillCounts(t *testing.T) {
	svc, g := newSvc(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	stock := &model.Asset{Symbol: "OLD-VAL", Kind: model.AssetKindEquity, QuoteCurrencyAssetID: &usd, Precision: 8}
	if err := g.Create(stock).Error; err != nil {
		t.Fatalf("seed stock: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, stock.ID) })
	userID := seedUser(t, g, "old")
	acct := seedAccount(t, g, userID, "brk", "USD")
	pos := upsertPosition(t, g, userID, acct.ID, stock.ID, "10")

	now := time.Now().UTC().Truncate(time.Second)
	priced := now.AddDate(0, 0, -400)
	insertPrice(t, g, stock.ID, usd, "20", priced)
	insertPrice(t, g, usd, eur, "0.9", now.Add(-time.Hour))

	for _, tc := range []struct {
		quote int64
		want  string
	}{{usd, "200"}, {eur, "180"}} {
		got, err := svc.Value(ctx, *pos, now, tc.quote)
		if err != nil {
			t.Fatalf("Value: %v", err)
		}
		if got.Value.String() != tc.want || got.AsOf == nil || !got.AsOf.Equal(priced) {
			t.Errorf("Value = %s from %v, want %s from %s", got.Value, got.AsOf, tc.want, priced)
		}
	}
}

// TestValue_NoPriceChain returns ErrNoPrice when neither direct nor
// two-hop pricing yields any observation.
func TestValue_NoPriceChain(t *testing.T) {
	svc, g := newSvc(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	// Asset with no quote currency and no prices anywhere.
	tk := &model.Asset{Symbol: "ZZZ-VAL", Kind: model.AssetKindOther, Precision: 8}
	if err := g.Create(tk).Error; err != nil {
		t.Fatalf("seed ZZZ: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, tk.ID) })

	userID := seedUser(t, g, "nochain")
	acct := seedAccount(t, g, userID, "any", "USD")
	pos := upsertPosition(t, g, userID, acct.ID, tk.ID, "5")

	_, err := svc.Value(ctx, *pos, time.Now(), usd)
	if !errors.Is(err, valuation.ErrNoPrice) {
		t.Fatalf("Value err = %v, want ErrNoPrice", err)
	}
}

// TestAccountBalance_SumsPositions sums all positions in an account, with
// prices returning a clean total and no unpriced list.
func TestAccountBalance_SumsPositions(t *testing.T) {
	svc, g := newSvc(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	userID := seedUser(t, g, "balance-sum")
	acct := seedAccount(t, g, userID, "mixed", "USD")

	upsertPosition(t, g, userID, acct.ID, usd, "500.00")
	upsertPosition(t, g, userID, acct.ID, eur, "100")
	insertPrice(t, g, eur, usd, "1.20", time.Now().Add(-time.Hour))

	total, stale, err := svc.AccountBalance(ctx, userID, acct.ID, time.Now())
	if err != nil {
		t.Fatalf("AccountBalance: %v", err)
	}
	if total.String() != "620" {
		t.Errorf("total = %q, want 620 (500 USD + 100 EUR × 1.20)", total.String())
	}
	if len(stale) != 0 {
		t.Errorf("stale = %v, want empty", stale)
	}
}

// TestAccountBalance_NamesUnpriced: a position that never had a price is left
// out of the total and listed, so the UI can ask for one.
func TestAccountBalance_NamesUnpriced(t *testing.T) {
	svc, g := newSvc(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	stock := &model.Asset{Symbol: "NEVER-VAL", Kind: model.AssetKindEquity, QuoteCurrencyAssetID: &usd, Precision: 8}
	if err := g.Create(stock).Error; err != nil {
		t.Fatalf("seed stock: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, stock.ID) })
	userID := seedUser(t, g, "balance-unpriced")
	acct := seedAccount(t, g, userID, "mixed", "USD")

	upsertPosition(t, g, userID, acct.ID, usd, "500.00")
	upsertPosition(t, g, userID, acct.ID, stock.ID, "100")

	total, unpriced, err := svc.AccountBalance(ctx, userID, acct.ID, time.Now())
	if err != nil {
		t.Fatalf("AccountBalance: %v", err)
	}
	if total.String() != "500" {
		t.Errorf("total = %q, want 500 (cash only)", total.String())
	}
	if len(unpriced) != 1 || unpriced[0] != stock.ID {
		t.Errorf("unpriced = %v, want [%d]", unpriced, stock.ID)
	}
}
