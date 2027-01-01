package prices_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/prices"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// fakeMarket has a close of 10 for every weekday, except holidays.
type fakeMarket struct {
	asked    []string
	holidays []string
	err      error
	broken   map[int64]bool
	splits   []prices.Split
}

func (m *fakeMarket) Name() string                { return "market" }
func (m *fakeMarket) Supports(a model.Asset) bool { return a.Kind == model.AssetKindEquity }
func (m *fakeMarket) Closes(_ context.Context, a model.Asset, from, until time.Time) ([]prices.Close, []prices.Split, error) {
	m.asked = append(m.asked, from.Format(time.DateOnly)+" "+until.Format(time.DateOnly))
	if m.err != nil {
		return nil, nil, m.err
	}
	if m.broken[a.ID] {
		return nil, nil, errors.New("broken")
	}
	var out []prices.Close
	for d := from; d.Before(until); d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday && !slices.Contains(m.holidays, d.Format(time.DateOnly)) {
			out = append(out, prices.Close{Day: d, Price: decimal.NewFromInt(10)})
		}
	}
	return out, m.splits, nil
}

// The ledger decides which closes are saved: every trading day from the first
// entry until the asset is sold, whenever that entry is added.
func TestScheduler_SavesClosesTheLedgerNeeds(t *testing.T) {
	g := openTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	user := seedUser(t, g)
	account := seedAccount(t, g, user)
	stock := seedEquityAsset(t, g, usd)
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", user).Delete(&model.Transaction{})
		g.Where("asset_id = ?", stock).Delete(&model.Price{})
	})
	trade := func(date, shares string) {
		t.Helper()
		on, _ := time.Parse(time.DateOnly, date)
		if err := g.Create(&model.Transaction{UserID: user, AccountID: account.ID, AssetID: stock, Amount: decimal.RequireFromString(shares),
			TransactionDate: on, Kind: model.KindTradeLeg, Source: "manual"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := repository.NewPriceRepository(g)
	price := func(at time.Time, amount int64, source string) {
		t.Helper()
		if err := repo.Insert(t.Context(), &model.Price{AssetID: stock, QuoteAssetID: usd, AsOf: at, Price: decimal.NewFromInt(amount), Source: source}); err != nil {
			t.Fatal(err)
		}
	}
	worth := func(date string) string {
		t.Helper()
		on, _ := time.Parse(time.DateOnly, date)
		p, err := repo.LatestPriceAt(t.Context(), stock, usd, on.Add(24*time.Hour-time.Second))
		if err != nil {
			return "none"
		}
		return p.AsOf.UTC().Format(time.DateOnly) + " " + p.Price.String()
	}
	splits := func(want ...string) {
		t.Helper()
		var got []string
		if err := g.Raw("SELECT effective_on || ' ' || trim_scale(units_after) || ':' || trim_scale(units_before) FROM stock_splits WHERE asset_id = ? ORDER BY 1", stock).Scan(&got).Error; err != nil || !slices.Equal(got, want) {
			t.Errorf("splits %v, want %v (%v)", got, want, err)
		}
	}

	market := &fakeMarket{holidays: []string{"2026-12-08", "2026-12-09", "2026-12-25"}}
	svc := prices.NewService(repository.NewUserRepository(g), repository.NewPositionRepository(g), repository.NewAssetRepository(g), repo).WithHistory(market)
	scheduler := prices.NewScheduler(svc, func(context.Context) ([]int64, error) { return []int64{user}, nil })
	run := func(now string, want ...string) {
		t.Helper()
		at, err := time.Parse("2006-01-02 15:04", now)
		if err != nil {
			t.Fatal(err)
		}
		svc.SetClock(func() time.Time { return at })
		market.asked = nil
		scheduler.RunOnce(t.Context())
		if !slices.Equal(market.asked, want) {
			t.Fatalf("%s: asked for %v, want %v", now, market.asked, want)
		}
	}

	trade("2026-12-13", "2") // A Sunday.
	price(time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC), 7, "plaid")
	run("2026-12-18 08:50", "2026-11-01 2026-12-17")
	run("2026-12-18 08:55")
	for date, want := range map[string]string{
		"2026-12-13": "2026-12-11 10", // The last close before a weekend purchase.
		"2026-12-15": "2026-12-15 10", // The close outranks the bank's price.
	} {
		if got := worth(date); got != want {
			t.Errorf("%s: %s, want %s", date, got, want)
		}
	}

	market.err = errors.New("limited")
	run("2026-12-18 09:00", "2026-11-01 2026-12-18")
	market.err = nil
	run("2026-12-18 09:10", "2026-11-01 2026-12-18")

	trade("2025-03-03", "1") // An older purchase added later.
	run("2026-12-18 09:20", "2025-02-01 2026-12-18")
	if got := worth("2025-03-03"); got != "2025-03-03 10" {
		t.Errorf("older purchase: %s", got)
	}

	run("2026-12-26 09:00", "2025-02-01 2026-12-26")
	run("2026-12-26 09:10") // Yesterday was a holiday. It is not asked again.
	splits()
	market.holidays = []string{"2026-12-09", "2026-12-25"} // The 8th was only published late.
	// Assets that already have their closes get their splits too, also one of
	// today, which has no close yet.
	// A row from before the ratio was kept gets it now.
	if err := g.Exec("INSERT INTO stock_splits (asset_id, effective_on) VALUES (?, '2026-12-08')", stock).Error; err != nil {
		t.Fatal(err)
	}
	eight, one := decimal.NewFromInt(8), decimal.NewFromInt(1)
	market.splits = []prices.Split{
		{Day: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), UnitsAfter: eight, UnitsBefore: one},
		{Day: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), UnitsAfter: one, UnitsBefore: eight},
	}
	run("2026-12-29 09:00", "2025-02-01 2026-12-29")
	if got := worth("2026-12-08"); got != "2026-12-08 10" {
		t.Errorf("late close: %s", got)
	}
	splits("2026-12-08 8:1", "2026-12-29 1:8")
	trade("2026-12-28", "-3")
	run("2027-01-05 09:00", "2025-02-01 2027-01-01") // The whole month, not the day of the sale.
	market.holidays = []string{"2026-12-25"}         // The 9th only after the sale.
	run("2027-01-06 09:00", "2025-02-01 2027-01-01")
	run("2027-01-06 09:10")
	if got := worth("2026-12-09"); got != "2026-12-09 10" {
		t.Errorf("late close of a sold stock: %s", got)
	}
	splits("2026-12-08 8:1", "2026-12-29 1:8") // Read again, saved once.
}

// The refresh that saves a split also adds it to the ledgers whose bank already
// counted it, without waiting for their next sync.
func TestRefreshForUser_AddsTheSplitThatTheBankReported(t *testing.T) {
	g := openTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	user := seedUser(t, g)
	account, stock := seedAccount(t, g, user), seedEquityAsset(t, g, usd)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", user).Delete(&model.Transaction{})
		g.Where("user_id = ?", user).Delete(&model.AccountBalanceObservation{})
		g.Where("asset_id = ?", stock).Delete(&model.Price{})
	})
	if err := g.Create(&model.Transaction{UserID: user, AccountID: account.ID, AssetID: stock, Amount: decimal.NewFromInt(21),
		TransactionDate: day(7), Kind: model.KindOpeningBalance, Source: "system"}).Error; err != nil {
		t.Fatal(err)
	}
	for d, units := range map[int]int64{7: 21, 16: 168} {
		if err := g.Create(&model.AccountBalanceObservation{UserID: user, AccountID: account.ID, AssetID: stock,
			ObservedQuantity: decimal.NewFromInt(units), AsOf: day(d).Add(15 * time.Hour), Source: "plaid"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	seedPosition(t, g, user, account.ID, stock, "21")

	market := &fakeMarket{}
	svc := prices.NewService(repository.NewUserRepository(g), repository.NewPositionRepository(g), repository.NewAssetRepository(g), repository.NewPriceRepository(g)).
		WithHistory(market).WithSplits(func(ctx context.Context) error { return service.SettleAllSplits(ctx, g) })
	held := func(now int) string {
		t.Helper()
		svc.SetClock(func() time.Time { return day(now).Add(12 * time.Hour) })
		if _, err := svc.RefreshForUser(t.Context(), user); err != nil {
			t.Fatal(err)
		}
		var p model.Position
		if err := g.Where("account_id = ? AND asset_id = ?", account.ID, stock).First(&p).Error; err != nil {
			t.Fatal(err)
		}
		return p.Quantity.String()
	}
	if got := held(17); got != "21" {
		t.Errorf("before the market names it: %s units, want 21", got)
	}
	market.splits = []prices.Split{{Day: day(15), UnitsAfter: decimal.NewFromInt(8), UnitsBefore: decimal.NewFromInt(1)}}
	for _, now := range []int{18, 19} {
		if got := held(now); got != "168" {
			t.Errorf("after the refresh on day %d: %s units, want 168", now, got)
		}
	}
}

// Assets a source always fails on cannot keep the others from their prices.
func TestScheduler_BrokenAssetsDoNotBlockTheRest(t *testing.T) {
	g := openTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	user := seedUser(t, g)
	account := seedAccount(t, g, user)
	market := &fakeMarket{broken: map[int64]bool{}}
	var stocks []int64
	for i := range 5 {
		stock := seedEquityAsset(t, g, usd)
		stocks = append(stocks, stock)
		market.broken[stock] = i < 4
		if err := g.Create(&model.Transaction{UserID: user, AccountID: account.ID, AssetID: stock, Amount: decimal.NewFromInt(1),
			TransactionDate: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Kind: model.KindTradeLeg, Source: "manual"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", user).Delete(&model.Transaction{})
		g.Where("asset_id IN ?", stocks).Delete(&model.Price{})
	})
	repo := repository.NewPriceRepository(g)
	svc := prices.NewService(repository.NewUserRepository(g), repository.NewPositionRepository(g), repository.NewAssetRepository(g), repo).WithHistory(market)
	svc.SetClock(func() time.Time { return time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC) })
	scheduler := prices.NewScheduler(svc, func(context.Context) ([]int64, error) { return []int64{user}, nil })
	market.err = prices.ErrRefused
	scheduler.RunOnce(t.Context())
	if len(market.asked) != 1 {
		t.Errorf("asked a source that refuses us %d times, want once", len(market.asked))
	}
	market.err, market.asked = nil, nil
	scheduler.RunOnce(t.Context())
	if _, err := repo.LatestPriceAt(t.Context(), stocks[4], usd, time.Now().AddDate(1, 0, 0)); err != nil || len(market.asked) != 5 {
		t.Errorf("asked %d times, want all 5; the last stock: %v", len(market.asked), err)
	}
}

// A hidden account keeps getting prices, and the answer does not count them.
func TestRefreshForUser_HiddenAccount(t *testing.T) {
	g := openTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	user := seedUser(t, g)
	shown, hidden := seedAccount(t, g, user), seedAccount(t, g, user)
	both, alone, unpriced := seedEquityAsset(t, g, usd), seedEquityAsset(t, g, usd), testutil.LookupAssetID(t, g, "EUR", "fiat")
	btc, eth := testutil.LookupAssetID(t, g, "BTC", "crypto"), testutil.LookupAssetID(t, g, "ETH", "crypto")
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", user).Delete(&model.Transaction{})
		g.Where("asset_id IN ? OR source = 'fake'", []int64{both, alone}).Delete(&model.Price{})
	})
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	trade := func(account, asset int64, on time.Time) {
		t.Helper()
		if err := g.Create(&model.Transaction{UserID: user, AccountID: account, AssetID: asset, Amount: decimal.NewFromInt(1),
			TransactionDate: on, Kind: model.KindTradeLeg, Source: "manual"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	trade(shown.ID, both, now.AddDate(0, 0, -5))
	trade(hidden.ID, both, now.AddDate(0, -6, 0))
	trade(hidden.ID, alone, now.AddDate(0, 0, -5))
	seedPosition(t, g, user, shown.ID, btc, "1")
	for _, asset := range []int64{btc, eth, unpriced} {
		seedPosition(t, g, user, hidden.ID, asset, "1")
	}
	if err := g.Exec("UPDATE accounts SET is_active = FALSE WHERE id = ?", hidden.ID).Error; err != nil {
		t.Fatal(err)
	}

	market := &fakeMarket{broken: map[int64]bool{alone: true}}
	quotes := &fakeProvider{price: decimal.NewFromInt(7), asOf: now}
	svc := prices.NewService(repository.NewUserRepository(g), repository.NewPositionRepository(g), repository.NewAssetRepository(g), repository.NewPriceRepository(g), quotes).WithHistory(market)
	svc.SetClock(func() time.Time { return now })
	got, err := svc.RefreshForUser(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	var days int64
	first := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if err := g.Model(&model.Price{}).Where("asset_id = ? AND as_of >= ?", both, first).Count(&days).Error; err != nil {
		t.Fatal(err)
	}
	if got.Refreshed != 1 || got.Historical != days || days == 0 || got.HistoryIncomplete || len(got.Skipped) != 0 {
		t.Errorf("answer %+v, want 1 price and %d days", got, days)
	}
	if len(quotes.requested) != 2 {
		t.Errorf("asked for %d prices, want BTC and ETH once", len(quotes.requested))
	}
	if want := []string{"2026-11-01 2026-12-18", "2026-05-01 2026-12-18", "2026-11-01 2026-12-18"}; !slices.Equal(market.asked, want) {
		t.Errorf("asked for %v, want %v", market.asked, want)
	}
}

// Reports of a household count what its members share, so the one whose prices
// are refreshed also fills in the prices of a member whose prices are not. An
// account that is not shared stays out.
func TestRefreshForUser_PricesWhatTheHouseholdShares(t *testing.T) {
	g := openTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	owner, member := seedUser(t, g), seedUser(t, g)
	reports, private := seedAccount(t, g, member), seedAccount(t, g, member)
	shared, unshared := seedEquityAsset(t, g, usd), seedEquityAsset(t, g, usd)
	home := &model.Household{Name: "Home"}
	if err := g.Create(home).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Where("household_id = ?", home.ID).Delete(&model.AccountShare{})
		g.Unscoped().Where("household_id = ?", home.ID).Delete(&model.HouseholdMember{})
		g.Unscoped().Delete(home)
		g.Unscoped().Where("user_id = ?", member).Delete(&model.Transaction{})
		g.Where("asset_id IN ?", []int64{shared, unshared}).Delete(&model.Price{})
	})
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	for _, row := range []any{
		&model.HouseholdMember{HouseholdID: home.ID, UserID: owner, Role: model.RoleOwner, JoinedAt: now},
		&model.HouseholdMember{HouseholdID: home.ID, UserID: member, Role: model.RoleContributor, JoinedAt: now},
		&model.AccountShare{HouseholdID: home.ID, AccountID: reports.ID, Visibility: model.VisibilityReportsOnly},
		&model.Transaction{UserID: member, AccountID: reports.ID, AssetID: shared, Amount: decimal.NewFromInt(1), TransactionDate: now.AddDate(0, 0, -5), Kind: model.KindFlow, Source: "manual"},
		&model.Transaction{UserID: member, AccountID: private.ID, AssetID: unshared, Amount: decimal.NewFromInt(1), TransactionDate: now.AddDate(0, 0, -5), Kind: model.KindFlow, Source: "manual"},
	} {
		if err := g.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	seedPosition(t, g, member, reports.ID, shared, "1")
	seedPosition(t, g, member, private.ID, unshared, "1")

	market, quotes := &fakeMarket{}, &fakeProvider{price: decimal.NewFromInt(7), asOf: now}
	svc := prices.NewService(repository.NewUserRepository(g), repository.NewPositionRepository(g), repository.NewAssetRepository(g), repository.NewPriceRepository(g), quotes).
		WithHistory(market).WithHousehold(repository.NewHouseholdRepository(g).SharedWith)
	svc.SetClock(func() time.Time { return now })
	got, err := svc.RefreshForUser(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if got.Refreshed != 0 || got.Historical != 0 || len(got.Skipped) != 0 {
		t.Errorf("the answer names what another member holds: %+v", got)
	}
	var priced []int64
	if err := g.Raw("SELECT DISTINCT asset_id FROM prices WHERE asset_id IN ? AND as_of < ?", []int64{shared, unshared}, now.AddDate(0, 0, -1)).Scan(&priced).Error; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(priced, []int64{shared}) {
		t.Errorf("closes of %v, want only the shared %d", priced, shared)
	}
	if _, err := svc.RefreshForUser(t.Context(), seedUser(t, g)); err != nil {
		t.Errorf("without a household: %v", err)
	}

	// Two members and a stranger refreshed together: one lookup, each account once.
	lookups := 0
	svc.WithHousehold(func(ctx context.Context, userIDs []int64) ([]int64, error) {
		lookups++
		accounts, err := repository.NewHouseholdRepository(g).SharedWith(ctx, userIDs)
		if !slices.Equal(accounts, []int64{reports.ID}) {
			t.Errorf("shared accounts %v, want %d once", accounts, reports.ID)
		}
		return accounts, err
	})
	stranger := seedUser(t, g)
	prices.NewScheduler(svc, func(context.Context) ([]int64, error) { return []int64{owner, member, stranger}, nil }).RunOnce(t.Context())
	if lookups != 1 {
		t.Errorf("%d household lookups for three people, want 1", lookups)
	}
}
