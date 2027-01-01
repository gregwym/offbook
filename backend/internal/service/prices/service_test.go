package prices_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/prices"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestMain(m *testing.M) {
	os.Exit(testutil.RunWithTestDB(m))
}

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.OpenTestDB(t)
}

func seedUser(t *testing.T, g *gorm.DB) int64 {
	t.Helper()
	u := &model.User{
		Email:                  fmt.Sprintf("prices-test-%d-%d@example.test", time.Now().UnixNano(), len(t.Name())),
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

func seedAccount(t *testing.T, g *gorm.DB, userID int64) *model.Account {
	t.Helper()
	a := &model.Account{
		UserID: userID, Name: "Prices-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "crypto", Currency: "USD",
		PrimaryQuoteAssetID: testutil.LookupUSDAssetID(t, g), IsActive: true,
	}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	return a
}

func seedPosition(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, qty string) {
	t.Helper()
	p := &model.Position{
		UserID: userID, AccountID: accountID, AssetID: assetID,
		Quantity: decimal.RequireFromString(qty),
	}
	if err := g.Create(p).Error; err != nil {
		t.Fatalf("seed position: %v", err)
	}
}

// fakeProvider quotes every crypto asset at a fixed price and records what
// it was asked for, so tests can assert the egress set.
type fakeProvider struct {
	requested []model.Asset
	price     decimal.Decimal
	asOf      time.Time
}

func (f *fakeProvider) Name() string { return "fake" }

func (f *fakeProvider) Supports(a model.Asset) bool { return a.Kind == model.AssetKindCrypto }

func (f *fakeProvider) Fetch(_ context.Context, assets []model.Asset, quote model.Asset) ([]prices.Quote, error) {
	f.requested = append(f.requested, assets...)
	out := make([]prices.Quote, 0, len(assets))
	for _, a := range assets {
		out = append(out, prices.Quote{AssetID: a.ID, QuoteAssetID: quote.ID, Price: f.price, AsOf: f.asOf})
	}
	return out, nil
}

// TestRefreshForUser_WritesHeldCryptoOnly: refresh prices exactly the
// crypto the user holds — fiat lands in Skipped (FX is Phase 2), the
// primary currency is excluded entirely, and the observation lands in
// `prices` with the provider as source.
func TestRefreshForUser_WritesHeldCryptoOnly(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	userID := seedUser(t, g)
	acct := seedAccount(t, g, userID)

	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	btc := testutil.LookupAssetID(t, g, "BTC", "crypto")

	seedPosition(t, g, userID, acct.ID, usd, "1000") // primary currency → not refreshed, not skipped
	seedPosition(t, g, userID, acct.ID, eur, "100")  // fiat → skipped (Phase 2)
	seedPosition(t, g, userID, acct.ID, btc, "0.5")  // crypto → refreshed

	asOf := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	fake := &fakeProvider{price: decimal.RequireFromString("67000.5"), asOf: asOf}
	svc := prices.NewService(
		repository.NewUserRepository(g),
		repository.NewPositionRepository(g),
		repository.NewAssetRepository(g),
		repository.NewPriceRepository(g),
		fake,
	)
	t.Cleanup(func() {
		g.Unscoped().Where("source = ? AND as_of = ?", "fake", asOf).Delete(&model.Price{})
	})

	result, err := svc.RefreshForUser(ctx, userID)
	if err != nil {
		t.Fatalf("RefreshForUser: %v", err)
	}
	if result.Refreshed != 1 {
		t.Errorf("Refreshed = %d, want 1 (BTC only)", result.Refreshed)
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != "EUR" {
		t.Errorf("Skipped = %v, want [EUR]", result.Skipped)
	}
	if len(fake.requested) != 1 || fake.requested[0].ID != btc {
		t.Errorf("provider asked for %+v, want exactly the held BTC (egress = held symbols only)", fake.requested)
	}

	var row model.Price
	if err := g.Where("asset_id = ? AND quote_asset_id = ? AND source = ?", btc, usd, "fake").
		Order("as_of DESC").First(&row).Error; err != nil {
		t.Fatalf("price row not written: %v", err)
	}
	if row.Price.String() != "67000.5" {
		t.Errorf("stored price = %s, want 67000.5", row.Price)
	}

	// Idempotency: refreshing again with the same as_of upserts in place,
	// not a duplicate row.
	if _, err := svc.RefreshForUser(ctx, userID); err != nil {
		t.Fatalf("second RefreshForUser: %v", err)
	}
	var n int64
	if err := g.Model(&model.Price{}).
		Where("asset_id = ? AND quote_asset_id = ? AND source = ? AND as_of = ?", btc, usd, "fake", asOf).
		Count(&n).Error; err != nil {
		t.Fatalf("count price rows: %v", err)
	}
	if n != 1 {
		t.Errorf("price rows = %d, want 1 (same observation upserts, not duplicates)", n)
	}
}

// TestRefreshForUser_TenantScoped: another user's holdings never leave the
// box — the provider sees only the requesting user's assets.
func TestRefreshForUser_TenantScoped(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	userA := seedUser(t, g)
	userB := seedUser(t, g)
	acctB := seedAccount(t, g, userB)
	btc := testutil.LookupAssetID(t, g, "BTC", "crypto")
	seedPosition(t, g, userB, acctB.ID, btc, "1") // user B holds crypto; A holds nothing

	fake := &fakeProvider{price: decimal.New(1, 0), asOf: time.Now().UTC()}
	svc := prices.NewService(
		repository.NewUserRepository(g),
		repository.NewPositionRepository(g),
		repository.NewAssetRepository(g),
		repository.NewPriceRepository(g),
		fake,
	)

	result, err := svc.RefreshForUser(ctx, userA)
	if err != nil {
		t.Fatalf("RefreshForUser: %v", err)
	}
	if result.Refreshed != 0 || len(result.Skipped) != 0 {
		t.Errorf("result = %+v, want nothing refreshed or skipped (user A holds nothing)", result)
	}
	if len(fake.requested) != 0 {
		t.Errorf("provider was asked for %+v — user B's holdings leaked into user A's refresh", fake.requested)
	}
}

// fiatFakeProvider quotes fiat assets — paired with fakeProvider (crypto)
// to prove the service partitions held assets across providers (Phase 2).
type fiatFakeProvider struct {
	requested []model.Asset
	asOf      time.Time
}

func (f *fiatFakeProvider) Name() string                { return "fiat-fake" }
func (f *fiatFakeProvider) Supports(a model.Asset) bool { return a.Kind == model.AssetKindFiat }
func (f *fiatFakeProvider) Fetch(_ context.Context, assets []model.Asset, quote model.Asset) ([]prices.Quote, error) {
	f.requested = append(f.requested, assets...)
	out := make([]prices.Quote, 0, len(assets))
	for _, a := range assets {
		out = append(out, prices.Quote{AssetID: a.ID, QuoteAssetID: quote.ID, Price: decimal.RequireFromString("1.1"), AsOf: f.asOf})
	}
	return out, nil
}

// TestRefreshForUser_PartitionsAcrossProviders: crypto goes to the crypto
// provider, fiat to the FX provider, nothing is skipped, and each provider
// sees only the assets it supports.
func TestRefreshForUser_PartitionsAcrossProviders(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	userID := seedUser(t, g)
	acct := seedAccount(t, g, userID)

	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	btc := testutil.LookupAssetID(t, g, "BTC", "crypto")
	seedPosition(t, g, userID, acct.ID, eur, "100")
	seedPosition(t, g, userID, acct.ID, btc, "0.5")

	asOf := time.Date(2026, 6, 10, 13, 0, 0, 0, time.UTC)
	crypto := &fakeProvider{price: decimal.New(1, 0), asOf: asOf}
	fx := &fiatFakeProvider{asOf: asOf}
	svc := prices.NewService(
		repository.NewUserRepository(g),
		repository.NewPositionRepository(g),
		repository.NewAssetRepository(g),
		repository.NewPriceRepository(g),
		crypto, fx,
	)
	t.Cleanup(func() {
		g.Unscoped().Where("source IN ? AND as_of = ?", []string{"fake", "fiat-fake"}, asOf).Delete(&model.Price{})
	})

	result, err := svc.RefreshForUser(ctx, userID)
	if err != nil {
		t.Fatalf("RefreshForUser: %v", err)
	}
	if result.Refreshed != 2 || len(result.Skipped) != 0 {
		t.Errorf("result = %+v, want 2 refreshed / 0 skipped", result)
	}
	if len(crypto.requested) != 1 || crypto.requested[0].ID != btc {
		t.Errorf("crypto provider asked for %+v, want exactly BTC", crypto.requested)
	}
	if len(fx.requested) != 1 || fx.requested[0].ID != eur {
		t.Errorf("fx provider asked for %+v, want exactly EUR", fx.requested)
	}
}

// failingProvider always errors — simulates a dead/rate-limited feed.
type failingProvider struct {
	name string
	kind string
}

func (f *failingProvider) Name() string                { return f.name }
func (f *failingProvider) Supports(a model.Asset) bool { return a.Kind == f.kind }
func (f *failingProvider) Fetch(context.Context, []model.Asset, model.Asset) ([]prices.Quote, error) {
	return nil, fmt.Errorf("%s: upstream unreachable", f.name)
}

// TestRefreshForUser_ProviderErrorDegradesRatherThanAborts: a dead/rate-
// limited provider (#372 acceptance criteria) must not take down the rest
// of the refresh — other providers' results still land, and the failed
// provider's assets fall through to Skipped instead of erroring the call.
func TestRefreshForUser_ProviderErrorDegradesRatherThanAborts(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	userID := seedUser(t, g)
	acct := seedAccount(t, g, userID)

	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	btc := testutil.LookupAssetID(t, g, "BTC", "crypto")
	seedPosition(t, g, userID, acct.ID, eur, "100")
	seedPosition(t, g, userID, acct.ID, btc, "0.5")

	asOf := time.Date(2026, 6, 10, 15, 0, 0, 0, time.UTC)
	dead := &failingProvider{name: "dead-crypto", kind: model.AssetKindCrypto}
	fx := &fiatFakeProvider{asOf: asOf}
	svc := prices.NewService(
		repository.NewUserRepository(g),
		repository.NewPositionRepository(g),
		repository.NewAssetRepository(g),
		repository.NewPriceRepository(g),
		dead, fx,
	)
	t.Cleanup(func() {
		g.Unscoped().Where("source = ? AND as_of = ?", "fiat-fake", asOf).Delete(&model.Price{})
	})

	result, err := svc.RefreshForUser(ctx, userID)
	if err != nil {
		t.Fatalf("RefreshForUser: %v, want no error (provider failure must degrade, not abort)", err)
	}
	if result.Refreshed != 1 {
		t.Errorf("Refreshed = %d, want 1 (EUR via the healthy fx provider)", result.Refreshed)
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != "BTC" {
		t.Errorf("Skipped = %v, want [BTC] (the failing provider's asset)", result.Skipped)
	}
}

// limitedProvider quotes the first assets it is given, then runs out.
type limitedProvider struct {
	limit int
	asOf  time.Time
	asked []string
}

func (p *limitedProvider) Name() string                { return "limited-fake" }
func (p *limitedProvider) Supports(a model.Asset) bool { return a.Kind == model.AssetKindEquity }
func (p *limitedProvider) Fetch(_ context.Context, assets []model.Asset, quote model.Asset) ([]prices.Quote, error) {
	var out []prices.Quote
	for i, a := range assets {
		p.asked = append(p.asked, a.Symbol)
		if i == p.limit {
			return out, prices.ErrQuotaReached
		}
		out = append(out, prices.Quote{AssetID: a.ID, QuoteAssetID: quote.ID, Price: decimal.NewFromInt(7), AsOf: p.asOf})
	}
	return out, nil
}

// TestRefreshForUser_DailyLimitRotatesOldestFirst: with a source that can't
// cover the whole portfolio in a day, each run updates the oldest prices, keeps
// what it got before the limit, and names the rest.
func TestRefreshForUser_DailyLimitRotatesOldestFirst(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	userID := seedUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	acct := seedAccount(t, g, userID)
	now := time.Now().UTC().Truncate(time.Second)
	repo := repository.NewPriceRepository(g)
	symbols := map[int]string{}
	for i, age := range []int{1, 3, 0, 2} { // days; 0 = never priced
		id := seedEquityAsset(t, g, usd)
		seedPosition(t, g, userID, acct.ID, id, "1")
		var a model.Asset
		if err := g.First(&a, id).Error; err != nil {
			t.Fatalf("load asset: %v", err)
		}
		symbols[i] = a.Symbol
		if age > 0 {
			if err := repo.Insert(ctx, &model.Price{AssetID: id, QuoteAssetID: usd, AsOf: now.AddDate(0, 0, -age), Price: decimal.NewFromInt(5), Source: "manual"}); err != nil {
				t.Fatalf("insert price: %v", err)
			}
		}
	}
	source := &limitedProvider{limit: 2, asOf: now}
	svc := prices.NewService(repository.NewUserRepository(g), repository.NewPositionRepository(g), repository.NewAssetRepository(g), repo, source)

	for run, want := range [][]string{
		{symbols[2], symbols[1], symbols[3]},
		{symbols[3], symbols[0], symbols[2]},
	} {
		source.asked = nil
		if run == 1 {
			source.asOf = now.Add(time.Second)
		}
		result, err := svc.RefreshForUser(ctx, userID)
		if err != nil {
			t.Fatalf("RefreshForUser: %v", err)
		}
		if result.Refreshed != 2 || len(result.Skipped) != 2 {
			t.Errorf("run %d: refreshed=%d skipped=%v, want 2 and 2", run, result.Refreshed, result.Skipped)
		}
		// Equal ages may swap; the run's updated pair is what matters.
		if len(source.asked) != 3 || !slices.Equal(source.asked[:2], want[:2]) {
			t.Errorf("run %d asked %v, want %v first", run, source.asked, want[:2])
		}
	}
}

// TestScheduler_RunOnce_SharesADailyLimit: two people share what a source
// allows in a day. The oldest prices go first, whoever holds them, so the
// second person's are not left out day after day.
func TestScheduler_RunOnce_SharesADailyLimit(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	first, second := seedUser(t, g), seedUser(t, g)
	repo := repository.NewPriceRepository(g)
	now := time.Now().UTC().Truncate(time.Second)
	hold := func(userID int64, age int) string {
		id := seedEquityAsset(t, g, usd)
		seedPosition(t, g, userID, seedAccount(t, g, userID).ID, id, "1")
		if err := repo.Insert(ctx, &model.Price{AssetID: id, QuoteAssetID: usd, AsOf: now.AddDate(0, 0, -age), Price: decimal.NewFromInt(5), Source: "manual"}); err != nil {
			t.Fatalf("insert price: %v", err)
		}
		var a model.Asset
		if err := g.First(&a, id).Error; err != nil {
			t.Fatalf("load asset: %v", err)
		}
		return a.Symbol
	}
	hold(first, 1)
	hold(first, 2)
	oldest := hold(second, 3)
	source := &limitedProvider{limit: 1, asOf: now}
	svc := prices.NewService(repository.NewUserRepository(g), repository.NewPositionRepository(g), repository.NewAssetRepository(g), repo, source)

	prices.NewScheduler(svc, func(context.Context) ([]int64, error) { return []int64{first, second}, nil }).RunOnce(ctx)

	if len(source.asked) == 0 || source.asked[0] != oldest {
		t.Errorf("asked %v, want %s first", source.asked, oldest)
	}
}

// The background pass covers what everyone holds once the server's setting is
// on, and sends nothing while it is off: consent is stored, not implied
// (ADR-0014 §3).
func TestScheduler_RunOnce_FollowsServerSetting(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	first := seedUser(t, g)
	second := seedUser(t, g)
	acctFirst := seedAccount(t, g, first)
	acctSecond := seedAccount(t, g, second)
	btc := testutil.LookupAssetID(t, g, "BTC", "crypto")
	eth := testutil.LookupAssetID(t, g, "ETH", "crypto")
	seedPosition(t, g, first, acctFirst.ID, btc, "1")
	seedPosition(t, g, second, acctSecond.ID, eth, "1")

	config := repository.NewInstanceConfigRepository(g)
	if err := config.Upsert(ctx, &model.InstanceConfig{SignupMode: model.SignupModeInviteOnly}); err != nil {
		t.Fatalf("seed server settings: %v", err)
	}
	t.Cleanup(func() { g.Delete(&model.InstanceConfig{ID: 1}) })

	asOf := time.Date(2026, 6, 10, 14, 0, 0, 0, time.UTC)
	fake := &fakeProvider{price: decimal.New(1, 0), asOf: asOf}
	svc := prices.NewService(
		repository.NewUserRepository(g),
		repository.NewPositionRepository(g),
		repository.NewAssetRepository(g),
		repository.NewPriceRepository(g),
		fake,
	)
	t.Cleanup(func() {
		g.Unscoped().Where("source = ? AND as_of = ?", "fake", asOf).Delete(&model.Price{})
	})

	scheduler := prices.NewScheduler(svc, config.ListPriceRefreshUserIDs)
	scheduler.RunOnce(ctx)
	if len(fake.requested) != 0 {
		t.Fatalf("provider asked for %+v while updates are off", fake.requested)
	}
	if err := config.Update(ctx, map[string]any{"auto_price_refresh": true}); err != nil {
		t.Fatal(err)
	}
	scheduler.RunOnce(ctx)
	asked := map[int64]bool{}
	for _, a := range fake.requested {
		asked[a.ID] = true
	}
	if !asked[btc] || !asked[eth] {
		t.Errorf("provider asked for %+v, want what both users hold", fake.requested)
	}
}

// seedEquityAsset creates a fresh equity asset (unique symbol per call) so
// tests don't collide with each other or with fixture data.
func seedEquityAsset(t *testing.T, g *gorm.DB, usdID int64) int64 {
	t.Helper()
	displayName := "Fixture Equity"
	a := &model.Asset{
		Symbol:               "MANP-" + time.Now().Format("150405.000000000"),
		Kind:                 model.AssetKindEquity,
		DisplayName:          &displayName,
		Precision:            4,
		QuoteCurrencyAssetID: &usdID,
	}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed equity asset: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, a.ID) })
	return a.ID
}
