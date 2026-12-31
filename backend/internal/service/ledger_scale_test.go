package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// scaleLedger is one deterministic synthetic book large enough to show whether
// a report repeats ledger-day work per account or per query.
type scaleLedger struct {
	t        *testing.T
	g        *gorm.DB
	svc      *service.DashboardService
	user     int64
	usd, eur int64
	assets   map[string]int64
	accounts map[string]int64
	txns     []*model.Transaction
	// firstEntry and lastEntry bound the seeded ledger days.
	firstEntry, lastEntry time.Time
	// count of rows written
	txnCount int
}

func scaleDate(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func makeScaleLedger(t *testing.T) *scaleLedger {
	t.Helper()
	svc, userID, _, g := newDashboardSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	s := &scaleLedger{t: t, g: g, svc: svc, user: userID, usd: usd, eur: eur, assets: map[string]int64{}, accounts: map[string]int64{}}

	// Unique assets, cleaned up with the test.
	for _, a := range []struct{ symbol, kind string }{
		{"LGRFUND", model.AssetKindFund}, {"LGRETF", model.AssetKindFund}, {"LGRSTK", model.AssetKindEquity},
	} {
		asset := &model.Asset{Symbol: a.symbol, Kind: a.kind, DisplayName: new(a.symbol), Precision: 8, QuoteCurrencyAssetID: &usd}
		if err := g.Create(asset).Error; err != nil {
			t.Fatal(err)
		}
		s.assets[a.symbol] = asset.ID
	}
	t.Cleanup(func() {
		ids := make([]int64, 0, len(s.assets))
		for _, id := range s.assets {
			ids = append(ids, id)
		}
		g.Unscoped().Where("asset_id IN ?", ids).Delete(&model.StockSplit{})
		g.Unscoped().Where("asset_id IN ?", ids).Delete(&model.Price{})
		g.Unscoped().Delete(&model.Asset{}, ids)
	})

	// Monthly closes from 2024-12 through 2026-06 for the priced assets.
	for symbol, id := range s.assets {
		base := map[string]string{"LGRFUND": "20.00", "LGRETF": "35.00", "LGRSTK": "50.00"}[symbol]
		price := decimal.RequireFromString(base)
		var prices []model.Price
		for i := 0; i < 19; i++ {
			at := scaleDate(2024, time.December, 1).AddDate(0, i, 0)
			prices = append(prices, model.Price{AssetID: id, QuoteAssetID: usd, AsOf: at, Price: price, Source: "test"})
			price = price.Add(decimal.RequireFromString("0.25"))
		}
		if err := g.CreateInBatches(&prices, 100).Error; err != nil {
			t.Fatal(err)
		}
	}
	// EUR closes to USD.
	var rates []model.Price
	for i := 0; i < 19; i++ {
		at := scaleDate(2024, time.December, 1).AddDate(0, i, 0)
		rates = append(rates, model.Price{AssetID: eur, QuoteAssetID: usd, AsOf: at, Price: decimal.RequireFromString("1.10"), Source: "test"})
	}
	if err := g.CreateInBatches(&rates, 100).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Where("asset_id = ? AND quote_asset_id = ?", eur, usd).Delete(&model.Price{}) })

	account := func(name, accountType, currency string, active bool) int64 {
		a := &model.Account{UserID: userID, Name: name, InstitutionSlug: "fixture", AccountType: accountType, Currency: currency, IsActive: active}
		if err := g.Create(a).Error; err != nil {
			t.Fatalf("seed account %s: %v", name, err)
		}
		return a.ID
	}
	for i := 0; i < 9; i++ {
		name := fmt.Sprintf("LGR Checking %d", i)
		s.accounts[name] = account(name, "checking", "USD", true)
	}
	s.accounts["EUR Savings"] = account("EUR Savings", "savings", "EUR", true)
	s.accounts["Card"] = account("Card", "credit_card", "USD", true)
	s.accounts["Hidden"] = account("Hidden", "checking", "USD", false)
	s.accounts["Broker A"] = linkedBrokerage(t, g, userID, "Broker A", "scale-item-a")
	s.accounts["Broker B"] = linkedBrokerage(t, g, userID, "Broker B", "scale-item-b")

	category := func(slug string) *int64 {
		id := categorySlugID(t, g, slug)
		return &id
	}
	groceries, shopping, income := category("groceries"), category("shopping"), category("income")
	transferCat := categorySlugID(t, g, model.TransferCategorySlug)
	splitCat := categorySlugID(t, g, model.StockSplitsCategorySlug)
	dividends := categorySlugID(t, g, "dividends")

	// Manual cash openings for bank accounts. Hidden has its own rows too.
	for i := 0; i < 9; i++ {
		name := fmt.Sprintf("LGR Checking %d", i)
		s.txns = append(s.txns, &model.Transaction{
			UserID: userID, AccountID: s.accounts[name], AssetID: usd, Kind: model.KindOpeningBalance,
			Amount: decimal.RequireFromString(fmt.Sprintf("%d", 10000+i*500)), TransactionDate: scaleDate(2024, time.December, 1), Source: "manual",
		})
	}
	s.txns = append(s.txns, &model.Transaction{
		UserID: userID, AccountID: s.accounts["EUR Savings"], AssetID: eur, Kind: model.KindOpeningBalance,
		Amount: decimal.RequireFromString("4000"), TransactionDate: scaleDate(2024, time.December, 1), Source: "manual",
	})
	s.txns = append(s.txns, &model.Transaction{
		UserID: userID, AccountID: s.accounts["Card"], AssetID: usd, Kind: model.KindOpeningBalance,
		Amount: decimal.RequireFromString("-250"), TransactionDate: scaleDate(2024, time.December, 1), Source: "manual",
	})
	s.txns = append(s.txns, &model.Transaction{
		UserID: userID, AccountID: s.accounts["Hidden"], AssetID: usd, Kind: model.KindOpeningBalance,
		Amount: decimal.RequireFromString("900"), TransactionDate: scaleDate(2024, time.December, 1), Source: "manual",
	})

	// 16 full months (2025-01 through 2026-04) plus half of May 2026 of bank
	// activity, 28 rows per account per month.
	cashAccounts := []struct {
		name   string
		asset  int64
		credit bool
	}{}
	for i := 0; i < 9; i++ {
		cashAccounts = append(cashAccounts, struct {
			name   string
			asset  int64
			credit bool
		}{fmt.Sprintf("LGR Checking %d", i), usd, false})
	}
	cashAccounts = append(cashAccounts,
		struct {
			name   string
			asset  int64
			credit bool
		}{"EUR Savings", eur, false},
		struct {
			name   string
			asset  int64
			credit bool
		}{"Card", usd, true},
	)
	for _, a := range cashAccounts {
		acct := s.accounts[a.name]
		for m := 0; m < 17; m++ {
			start := scaleDate(2025, time.January, 1).AddDate(0, m, 0)
			days := 28
			if m == 16 {
				days = 14 // 2026-05-01 .. 2026-05-14, before the 2026-05-15 clock
			}
			for k := 0; k < days; k++ {
				at := start.AddDate(0, 0, k)
				var amount decimal.Decimal
				var cat *int64
				if a.credit {
					if k == 0 {
						amount = decimal.RequireFromString("200")
						cat = nil // payment
					} else {
						amount = decimal.RequireFromString(fmt.Sprintf("-%d.%02d", 10+k%9+m%3, (k*7)%100))
						cat = shopping
					}
				} else if k%3 == 0 {
					amount = decimal.RequireFromString(fmt.Sprintf("%d.%02d", 50+k+m, (k*3)%100))
					cat = income
				} else {
					amount = decimal.RequireFromString(fmt.Sprintf("-%d.%02d", 5+(k+m)%40, (k*11)%100))
					cat = groceries
					if k%2 == 0 {
						cat = shopping
					}
				}
				row := &model.Transaction{
					UserID: userID, AccountID: acct, AssetID: a.asset, CategoryID: cat, Kind: model.KindFlow,
					Amount: amount, TransactionDate: at, Source: "manual",
					Description: new(fmt.Sprintf("%s %s %02d", a.name, start.Format("2006-01"), k)),
				}
				if a.credit && m == 16 && k >= days-2 {
					row.Pending = true
				}
				s.txns = append(s.txns, row)
			}
		}
	}
	// Hidden account activity, excluded from every personal report.
	for k := 0; k < 64; k++ {
		s.txns = append(s.txns, &model.Transaction{
			UserID: userID, AccountID: s.accounts["Hidden"], AssetID: usd, Kind: model.KindFlow,
			Amount: decimal.RequireFromString("-12.34"), TransactionDate: scaleDate(2025, time.January, 2).AddDate(0, 0, k*7), Source: "manual",
		})
	}
	// Hidden account is a non-investment account so rule A skips it like the old code.

	// 520 transfer rows: 514 unmatched ones stress the no-match rule, and 6
	// are the bank-side transfers that paid brokerage buys.
	var transferRows []*model.Transaction
	for k := 0; k < 514; k++ {
		name := fmt.Sprintf("LGR Checking %d", k%9)
		amount := decimal.RequireFromString("3000").Add(decimal.New(int64(k), -2))
		transferRows = append(transferRows, &model.Transaction{
			UserID: userID, AccountID: s.accounts[name], AssetID: usd, CategoryID: &transferCat, Kind: model.KindFlow,
			Amount: amount.Neg(), TransactionDate: scaleDate(2025, time.January, 1).AddDate(0, 0, k%480), Source: "manual",
			Description: new(fmt.Sprintf("scale transfer %03d", k)),
		})
	}
	// Broker A: cash opening 50000, 3 buys paid from the bank, one split.
	reportedOpening(t, g, userID, s.accounts["Broker A"], usd, "50000", scaleDate(2025, time.February, 1), scaleDate(2025, time.February, 1).Add(15*time.Hour), "")
	stock := s.assets["LGRSTK"]
	buyDays := []time.Time{scaleDate(2025, time.February, 10), scaleDate(2025, time.March, 10), scaleDate(2025, time.April, 10)}
	quantities := []string{"250", "220", "240"}
	costs := []string{"-10000", "-11000", "-12000"}
	transferAmounts := []string{"-10000", "-11000", "-12000"}
	for i := range buyDays {
		sec := &model.Transaction{
			UserID: userID, AccountID: s.accounts["Broker A"], AssetID: stock, Kind: model.KindTradeLeg, Source: "plaid",
			Amount: decimal.RequireFromString(quantities[i]), TransactionDate: buyDays[i],
		}
		cash := &model.Transaction{
			UserID: userID, AccountID: s.accounts["Broker A"], AssetID: usd, Kind: model.KindTradeLeg, Source: "plaid",
			Amount: decimal.RequireFromString(costs[i]), TransactionDate: buyDays[i],
		}
		if err := g.Create(sec).Error; err != nil {
			t.Fatal(err)
		}
		if err := g.Create(cash).Error; err != nil {
			t.Fatal(err)
		}
		for _, pair := range [][2]*model.Transaction{{sec, cash}, {cash, sec}} {
			if err := g.Model(pair[0]).Update("transfer_pair_id", pair[1].ID).Error; err != nil {
				t.Fatal(err)
			}
		}
		transferRows = append(transferRows, &model.Transaction{
			UserID: userID, AccountID: s.accounts[fmt.Sprintf("LGR Checking %d", i)], AssetID: usd, CategoryID: &transferCat, Kind: model.KindFlow,
			Amount: decimal.RequireFromString(transferAmounts[i]), TransactionDate: buyDays[i].AddDate(0, 0, 1), Source: "plaid",
			Description: new(fmt.Sprintf("paid broker a buy %d", i)),
		})
	}
	// Split entry booked a few days before its market day.
	if err := g.Create(&model.StockSplit{AssetID: stock, EffectiveOn: scaleDate(2025, time.June, 1)}).Error; err != nil {
		t.Fatal(err)
	}
	s.txns = append(s.txns, &model.Transaction{
		UserID: userID, AccountID: s.accounts["Broker A"], AssetID: stock, CategoryID: &splitCat, Kind: model.KindFlow,
		Amount: decimal.RequireFromString("355"), TransactionDate: scaleDate(2025, time.May, 29), Source: "manual",
		Description: new("scale split"),
	})
	s.txns = append(s.txns, &model.Transaction{
		UserID: userID, AccountID: s.accounts["Broker A"], AssetID: usd, CategoryID: &dividends, Kind: model.KindFlow,
		Amount: decimal.RequireFromString("125"), TransactionDate: scaleDate(2025, time.July, 15), Source: "manual",
		Description: new("broker a dividend"),
	})

	// Broker B: cash opening 30000, 3 buys paid from the bank.
	reportedOpening(t, g, userID, s.accounts["Broker B"], usd, "30000", scaleDate(2025, time.March, 1), scaleDate(2025, time.March, 1).Add(15*time.Hour), "")
	etf := s.assets["LGRETF"]
	buyDaysB := []time.Time{scaleDate(2025, time.March, 10), scaleDate(2025, time.April, 10), scaleDate(2025, time.May, 10)}
	quantitiesB := []string{"70", "80", "90"}
	costsB := []string{"-7000", "-8000", "-9000"}
	for i := range buyDaysB {
		sec := &model.Transaction{
			UserID: userID, AccountID: s.accounts["Broker B"], AssetID: etf, Kind: model.KindTradeLeg, Source: "plaid",
			Amount: decimal.RequireFromString(quantitiesB[i]), TransactionDate: buyDaysB[i],
		}
		cash := &model.Transaction{
			UserID: userID, AccountID: s.accounts["Broker B"], AssetID: usd, Kind: model.KindTradeLeg, Source: "plaid",
			Amount: decimal.RequireFromString(costsB[i]), TransactionDate: buyDaysB[i],
		}
		if err := g.Create(sec).Error; err != nil {
			t.Fatal(err)
		}
		if err := g.Create(cash).Error; err != nil {
			t.Fatal(err)
		}
		for _, pair := range [][2]*model.Transaction{{sec, cash}, {cash, sec}} {
			if err := g.Model(pair[0]).Update("transfer_pair_id", pair[1].ID).Error; err != nil {
				t.Fatal(err)
			}
		}
		transferRows = append(transferRows, &model.Transaction{
			UserID: userID, AccountID: s.accounts[fmt.Sprintf("LGR Checking %d", 3+i)], AssetID: usd, CategoryID: &transferCat, Kind: model.KindFlow,
			Amount: decimal.RequireFromString(costsB[i]), TransactionDate: buyDaysB[i].AddDate(0, 0, 1), Source: "plaid",
			Description: new(fmt.Sprintf("paid broker b buy %d", i)),
		})
	}
	s.txns = append(s.txns, &model.Transaction{
		UserID: userID, AccountID: s.accounts["Broker B"], AssetID: usd, CategoryID: &dividends, Kind: model.KindFlow,
		Amount: decimal.RequireFromString("60"), TransactionDate: scaleDate(2025, time.August, 15), Source: "manual",
		Description: new("broker b dividend"),
	})

	all := append(transferRows, s.txns...)
	if err := g.CreateInBatches(&all, 400).Error; err != nil {
		t.Fatalf("seed scale transactions: %v", err)
	}

	// Current positions folded from the ledger, like a sync would keep them.
	settleArrivalPositions(t, g, userID)

	// Tax rates, so after-tax computes an estimate instead of asking.
	settings := service.NewUserSettingsService(repository.NewUserSettingsRepository(g))
	long, short := decimal.RequireFromString("20"), decimal.RequireFromString("30")
	if _, err := settings.Update(context.Background(), userID, service.UserSettingsChange{LongTermTaxRate: &long, ShortTermTaxRate: &short}); err != nil {
		t.Fatalf("set tax rates: %v", err)
	}

	var counts struct{ Count int64 }
	if err := g.Model(&model.Transaction{}).Where("user_id = ?", userID).Count(&counts.Count).Error; err != nil {
		t.Fatal(err)
	}
	s.txnCount = int(counts.Count)
	s.firstEntry = scaleDate(2024, time.December, 1)
	s.lastEntry = scaleDate(2026, time.May, 15)
	return s
}

// dashboardServiceWithDB builds a DashboardService over a specific DB handle
// (used to attach a recording logger).
func dashboardServiceWithDB(g *gorm.DB) *service.DashboardService {
	svc := service.NewDashboardService(
		repository.NewDashboardRepository(g),
		valuation.NewService(
			repository.NewPositionRepository(g),
			repository.NewPriceRepository(g),
			repository.NewAssetRepository(g),
			repository.NewAccountRepository(g),
		),
	)
	svc.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	return svc
}

// sqlRecorder keeps every statement GORM sends through it.
type sqlRecorder struct {
	mu      sync.Mutex
	queries []string
}

func (r *sqlRecorder) reset() {
	r.mu.Lock()
	r.queries = nil
	r.mu.Unlock()
}

func (r *sqlRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.queries...)
}

func (r *sqlRecorder) LogMode(logger.LogLevel) logger.Interface { return r }
func (r *sqlRecorder) Info(context.Context, string, ...any)     {}
func (r *sqlRecorder) Warn(context.Context, string, ...any)     {}
func (r *sqlRecorder) Error(context.Context, string, ...any)    {}
func (r *sqlRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	r.mu.Lock()
	r.queries = append(r.queries, sql)
	r.mu.Unlock()
}

func recordedService(s *scaleLedger) (*service.DashboardService, *sqlRecorder) {
	rec := &sqlRecorder{}
	db := s.g.Session(&gorm.Session{Logger: rec})
	return dashboardServiceWithDB(db), rec
}

func countContaining(queries []string, part string) int {
	n := 0
	for _, q := range queries {
		if strings.Contains(q, part) {
			n++
		}
	}
	return n
}

// A report must work out where the ledger's rows count from once per request,
// not once per query or per account (#1287).
func TestLedgerScale_LedgerDaysComputedOncePerRequest(t *testing.T) {
	s := makeScaleLedger(t)
	svc, rec := recordedService(s)
	ctx := context.Background()
	book := repository.PersonalBook(s.user)

	rec.reset()
	if _, err := svc.Summarize(ctx, book, service.PeriodCurrentMonth); err != nil {
		t.Fatal(err)
	}
	summary := rec.snapshot()
	if got := countContaining(summary, "AS counts_from"); got != 1 {
		t.Errorf("summary ledger-day reads = %d, want 1 (%d SQL statements)", got, len(summary))
	}
	if got := countContaining(summary, "AS base_day"); got != 1 {
		t.Errorf("summary rule A scope reads = %d, want 1", got)
	}

	rec.reset()
	if _, err := svc.NetWorth(ctx, book, service.Span{From: scaleDate(2026, time.April, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryDay}); err != nil {
		t.Fatal(err)
	}
	worth := rec.snapshot()
	if got := countContaining(worth, "AS counts_from"); got != 1 {
		t.Errorf("net-worth ledger-day reads = %d, want 1 (%d SQL statements)", got, len(worth))
	}
	if got := countContaining(worth, "AS base_day"); got != 1 {
		t.Errorf("net-worth rule A scope reads = %d, want 1", got)
	}

	// Changing the number of accounts must not add statements to
	// account-changes: it reads every account in the same fixed set of queries.
	cash := []string{"LGR Checking 0", "LGR Checking 1", "LGR Checking 2", "LGR Checking 3"}
	var small, large []int64
	for _, name := range cash {
		small = append(small, s.accounts[name])
	}
	for i := 0; i < 9; i++ {
		large = append(large, s.accounts[fmt.Sprintf("LGR Checking %d", i)])
	}
	large = append(large, s.accounts["Card"])
	bookOf := func(ids []int64) repository.Book {
		return repository.Book{Plans: repository.UserOwner(s.user), CurrencyOf: s.user, Balances: repository.Accounts(ids...), Flows: repository.Accounts(ids...)}
	}
	rec.reset()
	if _, err := svc.AccountChanges(ctx, bookOf(small), scaleDate(2026, time.May, 1)); err != nil {
		t.Fatal(err)
	}
	few := len(rec.snapshot())
	rec.reset()
	if _, err := svc.AccountChanges(ctx, bookOf(large), scaleDate(2026, time.May, 1)); err != nil {
		t.Fatal(err)
	}
	many := len(rec.snapshot())
	if few != many {
		t.Errorf("account-changes statements changed with account count: 4 accounts %d, 10 accounts %d", few, many)
	}
}

// scaleIDs normalizes every fixture id to a stable name so the golden output
// can be compared across test runs and worktrees.
type scaleIDs struct {
	accounts, assets, categories, txns, users map[int64]string
}

func makeScaleIDs(t *testing.T, s *scaleLedger) scaleIDs {
	t.Helper()
	ids := scaleIDs{
		accounts: map[int64]string{}, assets: map[int64]string{}, categories: map[int64]string{},
		txns: map[int64]string{}, users: map[int64]string{s.user: "user:owner"},
	}
	for name, id := range s.accounts {
		ids.accounts[id] = "account:" + strings.ReplaceAll(name, " ", "-")
	}
	ids.assets[s.usd], ids.assets[s.eur] = "asset:USD", "asset:EUR"
	for symbol, id := range s.assets {
		ids.assets[id] = "asset:" + symbol
	}
	var cats []struct {
		ID   int64
		Slug string
	}
	if err := s.g.Raw(`SELECT id, slug FROM categories ORDER BY id`).Scan(&cats).Error; err != nil {
		t.Fatal(err)
	}
	for _, c := range cats {
		if c.Slug != "" {
			ids.categories[c.ID] = "category:" + c.Slug
		}
	}
	var txnIDs []int64
	if err := s.g.Raw(`SELECT id FROM transactions WHERE user_id = ? ORDER BY id`, s.user).Scan(&txnIDs).Error; err != nil {
		t.Fatal(err)
	}
	for i, id := range txnIDs {
		ids.txns[id] = fmt.Sprintf("txn:%04d", i)
	}
	return ids
}

func (ids scaleIDs) normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, value := range x {
			var table map[int64]string
			switch k {
			case "account_id", "limited_by":
				table = ids.accounts
			case "asset_id":
				table = ids.assets
			case "category_id":
				table = ids.categories
			case "transaction_id", "id":
				table = ids.txns
			case "owner_user_id", "user_id":
				table = ids.users
			}
			if table != nil {
				if n, ok := value.(json.Number); ok {
					if id, err := n.Int64(); err == nil {
						if label, ok := table[id]; ok {
							x[k] = label
							continue
						}
					}
				}
				if list, ok := value.([]any); ok {
					mapped := make([]any, 0, len(list))
					for _, item := range list {
						if n, ok := item.(json.Number); ok {
							if id, err := n.Int64(); err == nil {
								if label, ok := table[id]; ok {
									mapped = append(mapped, label)
									continue
								}
							}
						}
						mapped = append(mapped, ids.normalize(item))
					}
					x[k] = mapped
					continue
				}
			}
			x[k] = ids.normalize(value)
		}
		return x
	case []any:
		for i := range x {
			x[i] = ids.normalize(x[i])
		}
		return x
	default:
		return v
	}
}

func (s *scaleLedger) householdBook() repository.Book {
	var balances, flows []int64
	for name, id := range s.accounts {
		if name == "Hidden" {
			continue
		}
		balances = append(balances, id)
		if name != "LGR Checking 8" {
			flows = append(flows, id)
		}
	}
	slices.Sort(balances)
	slices.Sort(flows)
	return repository.Book{Plans: repository.UserOwner(s.user), CurrencyOf: s.user, Balances: repository.Accounts(balances...), Flows: repository.Accounts(flows...), Shared: true}
}

func scaleOutputs(t *testing.T, s *scaleLedger) map[string]any {
	t.Helper()
	ctx := context.Background()
	personal, household := repository.PersonalBook(s.user), s.householdBook()
	out := map[string]any{}
	record := func(key string, v any, err error) {
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		out[key] = v
	}
	for name, book := range map[string]repository.Book{"personal": personal, "household": household} {
		summary, err := s.svc.Summarize(ctx, book, service.PeriodCurrentMonth)
		record("summary."+name, summary, err)
		allocation, err := s.svc.Allocation(ctx, book)
		record("allocation."+name, allocation, err)
		changes, err := s.svc.AccountChanges(ctx, book, scaleDate(2026, time.May, 1))
		record("account-changes."+name, changes, err)
		portfolio, err := s.svc.Portfolio(ctx, book, service.PortfolioQuery{Span: service.Span{
			From: scaleDate(2025, time.January, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryMonth,
		}})
		record("portfolio."+name, portfolio, err)
	}
	for name, span := range map[string]service.Span{
		"daily":     {From: scaleDate(2026, time.April, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryDay},
		"monthly":   {From: scaleDate(2025, time.January, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryMonth},
		"quarterly": {From: scaleDate(2025, time.January, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryQuarter},
	} {
		points, err := s.svc.NetWorth(ctx, personal, span)
		record("net-worth.personal."+name, points, err)
	}
	points, err := s.svc.NetWorth(ctx, household, service.Span{From: scaleDate(2025, time.January, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryMonth})
	record("net-worth.household.monthly", points, err)
	return out
}

func normalizedScaleOutputs(t *testing.T, s *scaleLedger) []byte {
	t.Helper()
	raw, err := json.Marshal(scaleOutputs(t, s))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	normalized, err := json.MarshalIndent(makeScaleIDs(t, s).normalize(decoded), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(normalized, '\n')
}

// seedScaleEdgeHoldings adds the holdings the cost and valuation rules have
// to keep treating the same way: no price, a native quote that needs an
// exchange rate, no cost, a merged code and shares not yet vested.
func seedScaleEdgeHoldings(t *testing.T, s *scaleLedger) {
	t.Helper()
	addAsset := func(symbol, kind string, native *int64) int64 {
		asset := &model.Asset{Symbol: symbol, Kind: kind, DisplayName: new(symbol), Precision: 8, QuoteCurrencyAssetID: native}
		if err := s.g.Create(asset).Error; err != nil {
			t.Fatal(err)
		}
		s.assets[symbol] = asset.ID
		return asset.ID
	}
	monthly := func(asset, quote int64, base string) {
		price := decimal.RequireFromString(base)
		var rows []model.Price
		for i := 0; i < 19; i++ {
			at := scaleDate(2024, time.December, 1).AddDate(0, i, 0)
			rows = append(rows, model.Price{AssetID: asset, QuoteAssetID: quote, AsOf: at, Price: price, Source: "test"})
			price = price.Add(decimal.RequireFromString("0.25"))
		}
		if err := s.g.CreateInBatches(&rows, 100).Error; err != nil {
			t.Fatal(err)
		}
	}
	noPrice := addAsset("LGRNOPRC", model.AssetKindEquity, &s.usd)
	fxQuoted := addAsset("LGRFXQ", model.AssetKindEquity, &s.eur)
	noCost := addAsset("LGRFREE", model.AssetKindEquity, &s.usd)
	merged := addAsset("LGRMERGE", model.AssetKindEquity, &s.usd)
	oldCode := addAsset("LGRMERGEOLD", model.AssetKindEquity, &s.usd)
	vested := addAsset("LGRVEST", model.AssetKindEquity, &s.usd)
	monthly(fxQuoted, s.eur, "40.00")
	monthly(noCost, s.usd, "12.00")
	monthly(merged, s.usd, "100.00")
	monthly(vested, s.usd, "50.00")

	broker := s.accounts["Broker B"]
	trade := func(asset int64, day time.Time, qty, cash string) {
		sec := &model.Transaction{UserID: s.user, AccountID: broker, AssetID: asset, Kind: model.KindTradeLeg, Source: "plaid",
			Amount: decimal.RequireFromString(qty), TransactionDate: day}
		leg := &model.Transaction{UserID: s.user, AccountID: broker, AssetID: s.usd, Kind: model.KindTradeLeg, Source: "plaid",
			Amount: decimal.RequireFromString(cash), TransactionDate: day}
		for _, row := range []*model.Transaction{sec, leg} {
			if err := s.g.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		for _, pair := range [][2]*model.Transaction{{sec, leg}, {leg, sec}} {
			if err := s.g.Model(pair[0]).Update("transfer_pair_id", pair[1].ID).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	trade(noPrice, scaleDate(2025, time.July, 1), "2", "-20")
	trade(fxQuoted, scaleDate(2025, time.May, 10), "5", "-500")
	rows := []*model.Transaction{
		{UserID: s.user, AccountID: broker, AssetID: noCost, Kind: model.KindFlow, Source: "manual",
			Amount: decimal.RequireFromString("3"), TransactionDate: scaleDate(2025, time.September, 1), Description: new("free shares")},
		{UserID: s.user, AccountID: broker, AssetID: vested, Kind: model.KindOpeningBalance, Source: "manual",
			Amount: decimal.RequireFromString("10"), TransactionDate: scaleDate(2025, time.February, 1)},
	}
	for _, row := range rows {
		if err := s.g.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := s.g.Create(&model.HoldingVestingEvidence{
		UserID: s.user, AccountID: broker, AssetID: vested, AsOf: scaleDate(2026, time.May, 14).Add(12 * time.Hour), Source: "plaid",
		Quantity: decp("10"), VestedQuantity: decp("4"), UnvestedQuantity: decp("6"), UnknownQuantity: decp("0"),
		Currency: "USD", State: model.VestingComplete, StockPlan: true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.g.Unscoped().Where("user_id = ?", s.user).Delete(&model.HoldingVestingEvidence{}) })

	item := &model.PlaidItem{UserID: s.user, PlaidItemID: "scale-merge-item", AccessTokenEnc: []byte("fixture")}
	if err := s.g.Create(item).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.g.Unscoped().Where("user_id = ? AND plaid_item_id = ?", s.user, item.PlaidItemID).Delete(&model.PlaidItem{})
	})
	mergeAccount := linkedBrokerage(t, s.g, s.user, "Broker Merge", item.PlaidItemID)
	s.accounts["Broker Merge"] = mergeAccount
	mergeSec := &model.Transaction{UserID: s.user, AccountID: mergeAccount, AssetID: merged, Kind: model.KindTradeLeg, Source: "plaid",
		Amount: decimal.RequireFromString("4"), TransactionDate: scaleDate(2025, time.June, 10)}
	mergeCash := &model.Transaction{UserID: s.user, AccountID: mergeAccount, AssetID: s.usd, Kind: model.KindTradeLeg, Source: "plaid",
		Amount: decimal.RequireFromString("-400"), TransactionDate: scaleDate(2025, time.June, 10)}
	for _, row := range []*model.Transaction{mergeSec, mergeCash} {
		if err := s.g.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]*model.Transaction{{mergeSec, mergeCash}, {mergeCash, mergeSec}} {
		if err := s.g.Model(pair[0]).Update("transfer_pair_id", pair[1].ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	settleArrivalPositions(t, s.g, s.user)
	if err := s.g.Exec(`DELETE FROM positions WHERE user_id = ? AND account_id = ? AND asset_id = ?`, s.user, mergeAccount, merged).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.g.Exec(`INSERT INTO plaid_holding_links
		(account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, chosen_asset_id, as_of, present, quantity, parts)
		VALUES (?, ?, 'SCALEMERGE', 'LGRMERGE', 'LGRMERGE', ?, false, ?, ?, true, 4, '[{"quantity":"4"}]'::jsonb)`,
		mergeAccount, item.ID, oldCode, merged, scaleDate(2026, time.May, 14)).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.g.Unscoped().Exec(`DELETE FROM plaid_holding_links WHERE account_id = ?`, mergeAccount) })
}

// The same synthetic ledger must give field-for-field the same answers after
// the ledger-day work is shared and account-changes reads all accounts at
// once (#1287), including the edge-case holdings of #1294.
func TestLedgerScale_Golden(t *testing.T) {
	s := makeScaleLedger(t)
	seedScaleEdgeHoldings(t, s)
	got := normalizedScaleOutputs(t, s)
	golden := filepath.Join("testdata", "ledger_scale_golden.json")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%d bytes)", golden, len(got))
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("scaled report output changed\n got: %s\nwant: %s", ledgerFirstDifference(string(got), string(want)), golden)
	}
}

func ledgerFirstDifference(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) && i < len(w); i++ {
		if g[i] != w[i] {
			lo := max(0, i-4)
			return fmt.Sprintf("line %d:\n  got  %s\n  want %s\n  context got: %s", i+1, g[i], w[i], strings.Join(g[lo:min(len(g), i+3)], "\n"))
		}
	}
	return fmt.Sprintf("lengths differ: got %d bytes, want %d bytes", len(got), len(want))
}

// Ledger-day dates are memoized only inside one request: changing how a
// transfer is categorized, or removing a ledger row, must show on the next
// request with no stale dates.
func TestLedgerScale_NextRequestReadsChangedLedger(t *testing.T) {
	s := makeScaleLedger(t)
	ctx := context.Background()
	book := repository.PersonalBook(s.user)
	span := service.Span{From: scaleDate(2025, time.February, 1), To: scaleDate(2025, time.March, 20), Every: service.EveryDay}
	before, err := s.svc.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	// Recategorize the bank transfer that paid the first Broker A buy. It is
	// no longer a transfer, so the split opening piece must disappear.
	groceries := categorySlugID(t, s.g, "groceries")
	if err := s.g.Model(&model.Transaction{}).Where("user_id = ? AND description = ?", s.user, "paid broker a buy 0").Update("category_id", groceries).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := s.svc.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(changed)
	if string(a) == string(b) {
		t.Fatal("changing the transfer's category did not change the next net-worth request")
	}
	fresh, err := dashboardServiceWithDB(s.g).NetWorth(context.Background(), book, span)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := json.Marshal(fresh)
	if string(b) != string(c) {
		t.Errorf("reused-request result differs from a fresh request after ledger change")
	}

	// Deleting the second matched transfer is seen on the following request too.
	if err := s.g.Where("user_id = ? AND description = ?", s.user, "paid broker a buy 1").Delete(&model.Transaction{}).Error; err != nil {
		t.Fatal(err)
	}
	deleted, err := s.svc.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := json.Marshal(deleted)
	if string(d) == string(b) {
		t.Error("deleting a transfer did not change the next net-worth request")
	}
}

// A hidden account's dates are only computed for a scope that names it, and
// never leak into the personal scope (or the other way around) when both run
// in one request.
func TestLedgerScale_HiddenScopeDatesDoNotLeak(t *testing.T) {
	s := makeScaleLedger(t)
	hidden := s.accounts["Hidden"]
	ctx := repository.WithLedgerDays(context.Background())
	repo := repository.NewDashboardRepository(s.g)
	day := scaleDate(2026, time.April, 30)
	gotHidden, err := repo.HoldingsAt(ctx, repository.Accounts(hidden), day)
	if err != nil {
		t.Fatal(err)
	}
	personal, err := s.svc.NetWorth(ctx, repository.PersonalBook(s.user), service.Span{From: scaleDate(2026, time.April, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryDay})
	if err != nil {
		t.Fatal(err)
	}
	// Compare each with a fresh request (fresh context, no shared memo).
	wantHidden, err := repository.NewDashboardRepository(s.g).HoldingsAt(context.Background(), repository.Accounts(hidden), day)
	if err != nil {
		t.Fatal(err)
	}
	wantPersonal, err := dashboardServiceWithDB(s.g).NetWorth(context.Background(), repository.PersonalBook(s.user), service.Span{From: scaleDate(2026, time.April, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryDay})
	if err != nil {
		t.Fatal(err)
	}
	hide, _ := json.Marshal(gotHidden)
	hideWant, _ := json.Marshal(wantHidden)
	if string(hide) != string(hideWant) {
		t.Errorf("hidden scope holdings = %s, want %s", hide, hideWant)
	}
	pers, _ := json.Marshal(personal)
	persWant, _ := json.Marshal(wantPersonal)
	if string(pers) != string(persWant) {
		t.Errorf("personal net worth with hidden scope read in the same request differs from a fresh request")
	}
}

// addScaleHoldings adds n priced equity holdings, each with a daily price
// history and a few ledger rows, to the synthetic scale ledger.
func addScaleHoldings(t *testing.T, s *scaleLedger, n int) {
	t.Helper()
	account := s.accounts["Broker B"]
	for i := 0; i < n; i++ {
		sym := fmt.Sprintf("LGRX%02d", i)
		a := &model.Asset{Symbol: sym, Kind: model.AssetKindEquity, DisplayName: new(sym), Precision: 8, QuoteCurrencyAssetID: &s.usd}
		if err := s.g.Create(a).Error; err != nil {
			t.Fatal(err)
		}
		s.assets[sym] = a.ID
		var prices []model.Price
		for d := scaleDate(2023, time.January, 1); d.Before(scaleDate(2026, time.May, 15)); d = d.AddDate(0, 0, 1) {
			prices = append(prices, model.Price{AssetID: a.ID, QuoteAssetID: s.usd, AsOf: d.Add(23 * time.Hour), Price: decimal.NewFromInt(int64(10 + i)), Source: "test"})
		}
		if err := s.g.CreateInBatches(&prices, 1000).Error; err != nil {
			t.Fatal(err)
		}
		for k := 0; k < 3; k++ {
			if err := s.g.Create(&model.Transaction{UserID: s.user, AccountID: account, AssetID: a.ID, Kind: model.KindFlow, Source: "manual",
				Amount: decimal.NewFromInt(2), TransactionDate: scaleDate(2025, time.April, 1+k)}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	settleArrivalPositions(t, s.g, s.user)
	s.g.Exec("ANALYZE")
}

// Same ledger, 3 or 43 priced holdings: summary (with after tax) and net worth
// must read prices, assets, cost rows and reported costs a fixed number of
// times, so their SQL statement counts do not change with the number of
// holdings (#1294).
func TestLedgerScale_QueryCountsDoNotGrowWithHoldings(t *testing.T) {
	s := makeScaleLedger(t)
	ctx := context.Background()
	book := repository.PersonalBook(s.user)
	measure := func() (summary, netWorth int) {
		svc, rec := recordedService(s)
		rec.reset()
		if _, err := svc.Summarize(ctx, book, service.PeriodCurrentMonth); err != nil {
			t.Fatal(err)
		}
		summary = len(rec.snapshot())
		rec.reset()
		if _, err := svc.NetWorth(ctx, book, service.Span{From: scaleDate(2026, time.May, 1), To: scaleDate(2026, time.June, 1), Every: service.EveryDay}); err != nil {
			t.Fatal(err)
		}
		netWorth = len(rec.snapshot())
		return summary, netWorth
	}
	baseSummary, baseNetWorth := measure()
	addScaleHoldings(t, s, 40)
	withHoldingsSummary, withHoldingsNetWorth := measure()
	if withHoldingsSummary != baseSummary {
		t.Errorf("summary SQL statements grew with holdings: 3 priced assets %d, 43 priced assets %d", baseSummary, withHoldingsSummary)
	}
	if withHoldingsNetWorth != baseNetWorth {
		t.Errorf("net-worth SQL statements grew with holdings: 3 priced assets %d, 43 priced assets %d", baseNetWorth, withHoldingsNetWorth)
	}
	t.Logf("QUERYCOUNT summary 3=%d 43=%d; net-worth 3=%d 43=%d", baseSummary, withHoldingsSummary, baseNetWorth, withHoldingsNetWorth)
}

// rowCounter adds up the rows that every statement returns.
type rowCounter struct {
	sqlRecorder
	rows atomic.Int64
}

func (r *rowCounter) LogMode(logger.LogLevel) logger.Interface { return r }
func (r *rowCounter) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	_, rows := fc()
	r.rows.Add(max(rows, 0))
}

// The after-tax estimate needs the ledger rows of the holdings it taxes, so
// more bank and card purchases must not make the summary read more rows.
func TestLedgerScale_SummaryRowsDoNotGrowWithPurchases(t *testing.T) {
	s := makeScaleLedger(t)
	seedScaleEdgeHoldings(t, s)
	read := func() int64 {
		rec := &rowCounter{}
		svc := dashboardServiceWithDB(s.g.Session(&gorm.Session{Logger: rec}))
		if _, err := svc.Summarize(context.Background(), repository.PersonalBook(s.user), service.PeriodCurrentMonth); err != nil {
			t.Fatal(err)
		}
		return rec.rows.Load()
	}
	before := read()
	groceries := categorySlugID(t, s.g, "groceries")
	purchases := make([]*model.Transaction, 500)
	for i := range purchases {
		purchases[i] = &model.Transaction{
			UserID: s.user, AccountID: s.accounts["LGR Checking 0"], AssetID: s.usd, CategoryID: &groceries, Kind: model.KindFlow,
			Amount: decimal.NewFromInt(-7), TransactionDate: scaleDate(2026, time.March, 1+i%28), Source: "manual",
		}
	}
	if err := s.g.CreateInBatches(&purchases, 500).Error; err != nil {
		t.Fatal(err)
	}
	if after := read(); after != before {
		t.Errorf("summary read %d rows, and %d after 500 more purchases", before, after)
	}
}

// One read of many days adds the ledger up in steps between them. Every day
// must hold what a read of that day alone finds, whatever the gaps between the
// days: around a split, a split-up cash opening and the first entries.
func TestLedgerScale_ManyDaysHoldWhatEachDayHolds(t *testing.T) {
	s := makeScaleLedger(t)
	seedScaleEdgeHoldings(t, s)
	repo := repository.NewDashboardRepository(s.g)
	accounts := repository.PersonalBook(s.user).Balances
	var instants []time.Time
	for _, day := range []time.Time{
		scaleDate(2024, time.November, 30), scaleDate(2024, time.December, 1), scaleDate(2025, time.February, 9),
		scaleDate(2025, time.February, 10), scaleDate(2025, time.February, 11), scaleDate(2025, time.April, 11),
		scaleDate(2025, time.May, 29), scaleDate(2025, time.June, 1), scaleDate(2025, time.December, 31), scaleDate(2026, time.May, 14),
	} {
		instants = append(instants, day.AddDate(0, 0, 1).Add(-time.Nanosecond))
	}
	together, err := repo.HoldingsOn(t.Context(), accounts, instants)
	if err != nil {
		t.Fatal(err)
	}
	for i, at := range instants {
		alone, err := repo.HoldingsAt(t.Context(), accounts, at)
		if err != nil {
			t.Fatal(err)
		}
		got, want := fmt.Sprintf("%+v", together[i]), fmt.Sprintf("%+v", alone)
		if got != want {
			t.Errorf("%s: read with other days\n got %s\nwant %s", at.Format(time.DateOnly), got, want)
		}
	}
	if len(together[0]) != 0 || len(together[len(together)-1]) < 5 {
		t.Errorf("holdings before the first entry = %d, on the last day = %d", len(together[0]), len(together[len(together)-1]))
	}
}

// TestLedgerScale_MeasureHoldings records the five-run medians for the 43
// holding synthetic ledger used in the before/after evidence of #1294.
func TestLedgerScale_MeasureHoldings(t *testing.T) {
	s := makeScaleLedger(t)
	addScaleHoldings(t, s, 40)
	svc, rec := recordedService(s)
	ctx := context.Background()
	book := repository.PersonalBook(s.user)
	for _, run := range []struct {
		name string
		fn   func() error
	}{
		{"summary", func() error { _, err := svc.Summarize(ctx, book, service.PeriodCurrentMonth); return err }},
		{"net-worth.daily", func() error {
			_, err := svc.NetWorth(ctx, book, service.Span{From: scaleDate(2026, time.May, 1), To: scaleDate(2026, time.June, 1), Every: service.EveryDay})
			return err
		}},
	} {
		if err := run.fn(); err != nil {
			t.Fatal(err)
		}
		var times []time.Duration
		var statements int
		for i := 0; i < 5; i++ {
			rec.reset()
			start := time.Now()
			if err := run.fn(); err != nil {
				t.Fatal(err)
			}
			times = append(times, time.Since(start))
			statements = len(rec.snapshot())
		}
		t.Logf("HOLDINGS %s median=%s samples=%v statements=%d", run.name, medianDuration(times), times, statements)
	}
}

// A one-day report reads only that day's closes and the one close before,
// never the asset's whole price history (#1294).
func TestLedgerScale_OneDayReadsOnlyItsPrices(t *testing.T) {
	s := makeScaleLedger(t)
	addScaleHoldings(t, s, 1)
	from := scaleDate(2026, time.May, 1).Add(-time.Nanosecond)
	to := scaleDate(2026, time.May, 2).Add(-time.Nanosecond)
	rows, err := repository.PricesForRange(context.Background(), s.g, []repository.PricePair{{AssetID: s.assets["LGRX00"], QuoteAssetID: s.usd}}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Errorf("one-day price read loaded %d rows, want 2 (the close before and the day's close)", len(rows))
	}
	for _, row := range rows {
		if row.AsOf.Before(scaleDate(2026, time.April, 30).Add(23 * time.Hour)) {
			t.Errorf("one-day read loaded an old price from %s", row.AsOf)
		}
	}
}

// Prices added and costs changed after one request show on the next one: no
// request keeps prices or costs (#1294).
func TestLedgerScale_NextRequestUsesAddedPriceAndChangedCost(t *testing.T) {
	s := makeScaleLedger(t)
	seedScaleEdgeHoldings(t, s)
	ctx := context.Background()
	book := repository.PersonalBook(s.user)
	before, err := s.svc.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	price := &model.Price{
		AssetID: s.assets["LGRSTK"], QuoteAssetID: s.usd, AsOf: scaleDate(2026, time.May, 15).Add(10 * time.Hour),
		Price: decimal.RequireFromString("5000"), Source: "test",
	}
	if err := s.g.Create(price).Error; err != nil {
		t.Fatal(err)
	}
	afterPrice, err := s.svc.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	if afterPrice.NetWorth == before.NetWorth {
		t.Fatal("adding a newer price did not change the next summary")
	}
	freshPrice, err := dashboardServiceWithDB(s.g).Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(afterPrice)
	b, _ := json.Marshal(freshPrice)
	if string(a) != string(b) {
		t.Errorf("summary after added price differs from a fresh request")
	}

	// Give the previously costless holding a total cost; the next request
	// clears its unknown-cost row and reports the filled cost.
	if err := s.g.Model(&model.Transaction{}).Where("user_id = ? AND asset_id = ? AND amount > 0", s.user, s.assets["LGRFREE"]).
		Update("total_cost", decimal.RequireFromString("42")).Error; err != nil {
		t.Fatal(err)
	}
	afterCost, err := s.svc.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	if afterCost.AfterTax == nil {
		t.Fatal("after tax summary missing")
	}
	found := false
	for _, row := range afterCost.AfterTax.Holdings {
		if row.AssetID == s.assets["LGRFREE"] {
			found = row.Cost != nil && row.Cost.Equal(decimal.RequireFromString("42"))
		}
	}
	if !found {
		t.Errorf("changed total cost did not show on the next summary: %+v", afterCost.AfterTax.Holdings)
	}
}

// Transfer membership is worked out once per category, not once per ledger
// row, in both the opening-day split and the unmatched-transfers list (#1294).
func TestLedgerScale_TransferCategoryCheckedOncePerCategory(t *testing.T) {
	s := makeScaleLedger(t)
	ctx := context.Background()
	rec := &sqlRecorder{}
	db := s.g.Session(&gorm.Session{Logger: rec})
	svc := dashboardServiceWithDB(db)
	rec.reset()
	if _, err := svc.Summarize(ctx, repository.PersonalBook(s.user), service.PeriodCurrentMonth); err != nil {
		t.Fatal(err)
	}
	summary := rec.snapshot()
	if got := countContaining(summary, "SELECT id FROM categories WHERE txn_in_transfer_category(id)"); got == 0 {
		t.Errorf("summary never checked transfer categories per category (%d statements)", len(summary))
	}
	if got := countContaining(summary, "txn_in_transfer_category(t.category_id)"); got != 0 {
		t.Errorf("summary still called txn_in_transfer_category for each transfer row (%d times)", got)
	}

	rec.reset()
	repo := repository.NewTransactionRepository(db)
	if _, err := repo.ListUnmatchedTransfers(ctx, s.user, s.accounts["LGR Checking 0"], s.usd, nil, scaleDate(2026, time.May, 1)); err != nil {
		t.Fatal(err)
	}
	list := rec.snapshot()
	if got := countContaining(list, "category_id IN (SELECT id FROM categories WHERE txn_in_transfer_category(id))"); got == 0 {
		t.Errorf("ListUnmatchedTransfers never checked transfer categories per category (%d statements)", len(list))
	}
	if got := countContaining(list, "txn_in_transfer_category(category_id)"); got != 0 {
		t.Errorf("ListUnmatchedTransfers still called txn_in_transfer_category for each row (%d times)", got)
	}
}

func TestLedgerScale_HistoryBoundsMatchSummary(t *testing.T) {
	s := makeScaleLedger(t)
	ctx := context.Background()
	book := repository.PersonalBook(s.user)
	bounds, err := s.svc.HistoryBounds(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := s.svc.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	if bounds.HistoryFrom == nil || summary.HistoryFrom == nil || *bounds.HistoryFrom != *summary.HistoryFrom {
		t.Errorf("history_from = %v, summary %v", bounds.HistoryFrom, summary.HistoryFrom)
	}
	if bounds.FlowsFrom == nil || summary.FlowsFrom == nil || *bounds.FlowsFrom != *summary.FlowsFrom {
		t.Errorf("flows_from = %v, summary %v", bounds.FlowsFrom, summary.FlowsFrom)
	}
}

func medianDuration(d []time.Duration) time.Duration {
	cp := slices.Clone(d)
	slices.Sort(cp)
	return cp[len(cp)/2]
}

// TestLedgerScale_Measure records the end-to-end times and query plans used as
// the before/after evidence for #1287.
func TestLedgerScale_Measure(t *testing.T) {
	s := makeScaleLedger(t)
	if _, err := s.g.DB(); err != nil {
		t.Fatal(err)
	}
	svc, rec := recordedService(s)
	ctx := context.Background()
	book := repository.PersonalBook(s.user)
	runs := []struct {
		name string
		fn   func() error
	}{
		{"summary", func() error { _, err := svc.Summarize(ctx, book, service.PeriodCurrentMonth); return err }},
		{"account-changes", func() error { _, err := svc.AccountChanges(ctx, book, scaleDate(2026, time.May, 1)); return err }},
		{"net-worth.daily", func() error {
			_, err := svc.NetWorth(ctx, book, service.Span{From: scaleDate(2026, time.April, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryDay})
			return err
		}},
		{"net-worth.monthly", func() error {
			_, err := svc.NetWorth(ctx, book, service.Span{From: scaleDate(2024, time.December, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryMonth})
			return err
		}},
		{"net-worth.quarterly", func() error {
			_, err := svc.NetWorth(ctx, book, service.Span{From: scaleDate(2024, time.December, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryQuarter})
			return err
		}},
		{"allocation", func() error { _, err := svc.Allocation(ctx, book); return err }},
		{"portfolio", func() error {
			_, err := svc.Portfolio(ctx, book, service.PortfolioQuery{Span: service.Span{From: scaleDate(2025, time.January, 1), To: scaleDate(2026, time.May, 1), Every: service.EveryMonth}})
			return err
		}},
	}
	for _, r := range runs {
		// One warm-up keeps first-call compilation/plans out of the five samples.
		if err := r.fn(); err != nil {
			t.Fatalf("%s warm-up: %v", r.name, err)
		}
		var times []time.Duration
		var statements int
		for i := 0; i < 5; i++ {
			rec.reset()
			start := time.Now()
			if err := r.fn(); err != nil {
				t.Fatalf("%s: %v", r.name, err)
			}
			times = append(times, time.Since(start))
			statements = len(rec.snapshot())
		}
		t.Logf("MEASURE %s median=%s samples=%v statements=%d", r.name, medianDuration(times), times, statements)
	}
	// Plans for the ledger-day queries after the change.
	brokerA := s.accounts["Broker A"]
	plan := func(name, sql string, args ...any) {
		var lines []string
		if err := s.g.Raw("EXPLAIN (ANALYZE, BUFFERS) "+sql, args...).Scan(&lines).Error; err != nil {
			t.Logf("PLAN %s: %v", name, err)
			return
		}
		for _, line := range lines {
			if strings.Contains(line, "Execution Time") || strings.Contains(line, "Planning Time") {
				t.Logf("PLAN %s: %s", name, strings.TrimSpace(line))
			}
		}
	}
	plan("ruleA-negative-transfers", `
		SELECT t.id, t.account_id, t.amount::text AS amount, t.transaction_date AS day
		FROM transactions t
		JOIN accounts ta ON ta.id=t.account_id AND ta.user_id=? AND ta.is_active AND ta.deleted_at IS NULL
		WHERE t.asset_id = ? AND t.deleted_at IS NULL AND t.hidden_at IS NULL
		  AND t.transfer_pair_id IS NULL AND t.amount < 0 AND t.category_id IN (SELECT id FROM categories WHERE txn_in_transfer_category(id))
		ORDER BY t.transaction_date, t.id
	`, s.user, s.usd)
	plan("ruleA-positive-others", `
		SELECT account_id, amount::text AS amount, transaction_date AS day
		FROM transactions
		WHERE user_id = ? AND asset_id = ? AND amount > 0
		  AND transfer_pair_id IS NULL AND deleted_at IS NULL
		  AND account_id NOT IN (SELECT id FROM accounts WHERE NOT is_active)
	`, s.user, s.usd)
	_ = brokerA
}
