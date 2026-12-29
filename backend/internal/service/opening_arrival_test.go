package service_test

import (
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

var arrivalAssetSeq atomic.Int64

func uniqueArrivalAsset(t *testing.T, g *gorm.DB, kind string) int64 {
	t.Helper()
	if kind == model.AssetKindEquity {
		return stockAsset(t, g, fmt.Sprintf("ARV%d", arrivalAssetSeq.Add(1)))
	}
	return fundAsset(t, g, fmt.Sprintf("ARVF%d", arrivalAssetSeq.Add(1)))
}

// arrivalDay returns a UTC day n days after 2026-01-01.
func arrivalDay(n int) time.Time {
	return time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, n-1)
}

func shownAccount(t *testing.T, g *gorm.DB, userID int64, name, accountType string) int64 {
	t.Helper()
	a := &model.Account{UserID: userID, Name: name, InstitutionSlug: "fixture", AccountType: accountType, Currency: "USD", IsActive: true}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", a.ID).Delete(&model.Transaction{})
		g.Where("account_id = ?", a.ID).Delete(&model.AccountBalanceObservation{})
		g.Unscoped().Delete(a)
	})
	return a.ID
}

func plaidTrade(t *testing.T, g *gorm.DB, userID, accountID, securityID, cashID int64, quantity, cash string, day time.Time) (*model.Transaction, *model.Transaction) {
	t.Helper()
	sec := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: securityID, Kind: model.KindTradeLeg, Source: "plaid",
		Amount: decimal.RequireFromString(quantity), TransactionDate: day,
	}
	cashLeg := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: cashID, Kind: model.KindTradeLeg, Source: "plaid",
		Amount: decimal.RequireFromString(cash), TransactionDate: day,
	}
	if err := g.Create(sec).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Create(cashLeg).Error; err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]*model.Transaction{{sec, cashLeg}, {cashLeg, sec}} {
		if err := g.Model(pair[0]).Update("transfer_pair_id", pair[1].ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	return sec, cashLeg
}

func transferRow(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, amount string, day time.Time, source string) *model.Transaction {
	t.Helper()
	cat := categorySlugID(t, g, model.TransferCategorySlug)
	row := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: assetID, Kind: model.KindFlow,
		Amount: decimal.RequireFromString(amount), TransactionDate: day, Source: source, CategoryID: &cat,
	}
	if err := g.Create(row).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func priceIt(t *testing.T, g *gorm.DB, assetID, quoteID int64, price string, day time.Time) {
	t.Helper()
	insertNetWorthPrice(t, g, assetID, quoteID, price, day)
}

func holdingsAt(t *testing.T, g *gorm.DB, accountID int64, day time.Time) map[int64]decimal.Decimal {
	t.Helper()
	rows, err := repository.NewDashboardRepository(g).HoldingsAt(t.Context(), repository.Accounts(accountID), day)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]decimal.Decimal{}
	for _, row := range rows {
		out[row.AssetID] = out[row.AssetID].Add(row.Quantity)
	}
	return out
}

func requireQuantity(t *testing.T, g *gorm.DB, accountID, assetID int64, day time.Time, want string) {
	t.Helper()
	got, ok := holdingsAt(t, g, accountID, day)[assetID]
	if !ok {
		got = decimal.Zero
	}
	if !got.Equal(decimal.RequireFromString(want)) {
		t.Errorf("account %d asset %d on %s = %s, want %s", accountID, assetID, day.Format(time.DateOnly), got, want)
	}
}

// arrivalBroker sets up the shared scenario: a linked brokerage with a cash
// opening from its first report, the bank account that pays its buys, and a
// priced security.
type arrivalBroker struct {
	t        *testing.T
	g        *gorm.DB
	svc      *service.DashboardService
	user     int64
	usd      int64
	checking int64
	broker   int64
	security int64
}

func newArrivalBroker(t *testing.T, opening string, buys [][2]string, protect bool) *arrivalBroker {
	t.Helper()
	svc, user, checking, g := newDashboardSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	seedNetWorthTxn(t, g, user, checking, usd, model.KindOpeningBalance, arrivalDay(1), "100000")
	security := fundAsset(t, g, fmt.Sprintf("ARV%d", arrivalAssetSeq.Add(1)))
	broker := linkedBrokerage(t, g, user, "Broker", "opening-arrival")
	if !protect {
		priceIt(t, g, security, usd, "10", arrivalDay(1))
		priceIt(t, g, security, usd, "10", arrivalDay(200))
		reportedOpening(t, g, user, broker, usd, opening, arrivalDay(1), arrivalDay(1).Add(15*time.Hour), "")
	}
	return &arrivalBroker{t: t, g: g, svc: svc, user: user, usd: usd, checking: checking, broker: broker, security: security}
}

// settleArrivalPositions materializes what the ledger now folds to, as a
// sync would, so current balances can be read.
func settleArrivalPositions(t *testing.T, g *gorm.DB, user int64) {
	t.Helper()
	if err := g.Exec(`DELETE FROM positions WHERE user_id = ?`, user).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Exec(`INSERT INTO positions (user_id, account_id, asset_id, quantity)
		SELECT user_id, account_id, asset_id, SUM(amount) FROM transactions WHERE user_id = ? AND deleted_at IS NULL GROUP BY 1, 2, 3`, user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Where("user_id = ?", user).Delete(&model.Position{}) })
}

func (b *arrivalBroker) buy(day int, quantity, cash string) {
	plaidTrade(b.t, b.g, b.user, b.broker, b.security, b.usd, quantity, cash, arrivalDay(day))
}

func (b *arrivalBroker) transferOut(accountID, assetID int64, amount string, day time.Time) *model.Transaction {
	return transferRow(b.t, b.g, b.user, accountID, assetID, amount, day, "plaid")
}

func (b *arrivalBroker) series(from, to int) map[string]service.NetWorthPoint {
	b.t.Helper()
	points, err := b.svc.NetWorth(b.t.Context(), repository.PersonalBook(b.user), service.Span{
		From: arrivalDay(from), To: arrivalDay(to + 1), Every: service.EveryDay,
	})
	if err != nil {
		b.t.Fatal(err)
	}
	out := map[string]service.NetWorthPoint{}
	for _, p := range points {
		out[p.Date] = p
	}
	return out
}

func TestOpeningArrival_CashSplitByBankTransferAndShortfall(t *testing.T) {
	b := newArrivalBroker(t, "50000", nil, false)
	b.buy(10, "3000", "-30000")
	b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
	b.buy(100, "2000", "-20000")

	requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "0")
	requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(10), "-30000")
	requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(11), "0")
	requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(100), "0")

	series := b.series(9, 12)
	for _, n := range []int{9, 10, 11, 12} {
		point, ok := series[arrivalDay(n).Format(time.DateOnly)]
		if !ok || !decimal.RequireFromString(point.Total).Equal(decimal.RequireFromString("100000")) {
			t.Errorf("total on day %d = %+v, want 100000", n, point)
		}
	}
	last := b.series(110, 110)[arrivalDay(110).Format(time.DateOnly)]
	if !decimal.RequireFromString(last.Total).Equal(decimal.RequireFromString("120000")) {
		t.Errorf("final total = %s, want 120000", last.Total)
	}

	// Reports read the ledger; no row moved or appeared.
	var before, after int64
	if err := b.g.Model(&model.Transaction{}).Where("user_id = ?", b.user).Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	_, _ = b.svc.NetWorth(t.Context(), repository.PersonalBook(b.user), service.Span{From: arrivalDay(1), To: arrivalDay(111), Every: "month"})
	if err := b.g.Model(&model.Transaction{}).Where("user_id = ?", b.user).Count(&after).Error; err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("reading reports changed ledger row count %d -> %d", before, after)
	}
	settleArrivalPositions(t, b.g, b.user)
	accounts, err := b.svc.Accounts(t.Context(), repository.PersonalBook(b.user))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accounts {
		switch a.AccountID {
		case b.broker:
			if a.Balance != "50000" {
				t.Errorf("current broker balance = %s, want 50000", a.Balance)
			}
		case b.checking:
			if a.Balance != "70000" {
				t.Errorf("current checking balance = %s, want 70000", a.Balance)
			}
		}
	}
}

func TestOpeningArrival_NoEvidenceKeepsHistoryStart(t *testing.T) {
	t.Run("transfer has matching inflow", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		other := shownAccount(t, b.g, b.user, "Other Bank", "checking")
		transferRow(t, b.g, b.user, other, b.usd, "30000", arrivalDay(11), "plaid")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "50000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(10), "20000")
	})
	t.Run("transfer amount differs", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-29000", arrivalDay(11))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "50000")
	})
	t.Run("transfer currency differs", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		b.buy(10, "3000", "-30000")
		eur := &model.Asset{Symbol: fmt.Sprintf("E%d", arrivalAssetSeq.Add(1)), Kind: model.AssetKindFiat, DisplayName: new("E"), Precision: 2}
		if err := b.g.Create(eur).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { b.g.Unscoped().Delete(eur) })
		b.transferOut(b.checking, eur.ID, "-30000", arrivalDay(11))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "50000")
	})
	t.Run("transfer is outside the window", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(16))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "50000")
	})
	t.Run("buy paid from account cash keeps the old rule", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		seedNetWorthTxn(t, b.g, b.user, b.broker, b.usd, model.KindFlow, arrivalDay(5), "30000")
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "80000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(10), "50000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(11), "50000")
		entries, err := repository.NewDashboardRepository(b.g).PortfolioEntries(t.Context(), repository.Accounts(b.broker), arrivalDay(20))
		if err != nil {
			t.Fatal(err)
		}
		var openingRows []repository.PortfolioEntry
		for _, e := range entries {
			if e.Kind == model.KindOpeningBalance && e.AssetID == b.usd {
				openingRows = append(openingRows, e)
			}
		}
		if len(openingRows) != 1 || openingRows[0].Amount.String() != "50000" || openingRows[0].Day != arrivalDay(1) {
			t.Errorf("opening rows without evidence = %+v, want one 50000 from day 1", openingRows)
		}
	})
	t.Run("arrived matched part counts for a later buy", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		seedNetWorthTxn(t, b.g, b.user, b.broker, b.usd, model.KindFlow, arrivalDay(12), "35000")
		b.buy(14, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(15))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "20000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(10), "-10000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(11), "20000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(14), "25000")
	})
}

func TestOpeningArrival_MatchesSamePersonAcrossAccountViews(t *testing.T) {
	svc, userID, checking, g := newDashboardSvc(t)
	_ = svc
	usd := testutil.LookupUSDAssetID(t, g)
	seedNetWorthTxn(t, g, userID, checking, usd, model.KindOpeningBalance, arrivalDay(1), "100000")
	secA, secB := uniqueArrivalAsset(t, g, model.AssetKindFund), uniqueArrivalAsset(t, g, model.AssetKindFund)
	priceIt(t, g, secA, usd, "10", arrivalDay(1))
	priceIt(t, g, secB, usd, "10", arrivalDay(1))
	first := linkedBrokerage(t, g, userID, "First", "shared-transfer")
	second := linkedBrokerage(t, g, userID, "Second", "shared-transfer")
	for _, account := range []struct {
		id, security int64
	}{{first, secA}, {second, secB}} {
		reportedOpening(t, g, userID, account.id, usd, "30000", arrivalDay(1), arrivalDay(1).Add(15*time.Hour), "")
		plaidTrade(t, g, userID, account.id, account.security, usd, "3000", "-30000", arrivalDay(10))
	}
	transferRow(t, g, userID, checking, usd, "-30000", arrivalDay(11), "plaid")

	requireQuantity(t, g, first, usd, arrivalDay(9), "0")
	requireQuantity(t, g, second, usd, arrivalDay(9), "30000")
	combined, err := repository.NewDashboardRepository(g).HoldingsAt(t.Context(), repository.Accounts(first, second), arrivalDay(9))
	if err != nil {
		t.Fatal(err)
	}
	cash := decimal.Zero
	for _, row := range combined {
		if row.AssetID == usd {
			cash = cash.Add(row.Quantity)
		}
	}
	if !cash.Equal(decimal.RequireFromString("30000")) {
		t.Errorf("combined view cash = %s, want 30000", cash)
	}
}

func TestOpeningArrival_LeftoverStartsAtHistoryAndReportsCountArrivalAsDeposit(t *testing.T) {
	b := newArrivalBroker(t, "55000", nil, false)
	b.buy(10, "3000", "-30000")
	b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
	b.buy(100, "2000", "-20000")

	requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "5000")
	requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(10), "-25000")
	requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(11), "5000")
	requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(100), "5000")

	report, err := b.svc.Portfolio(t.Context(), repository.PersonalBook(b.user), service.PortfolioQuery{
		Span: service.Span{From: arrivalDay(1), To: arrivalDay(111), Every: service.EveryDay},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.NetDeposits.Total.Equal(decimal.RequireFromString("50000")) || !report.Gain.Total.IsZero() || !report.End.Equal(decimal.RequireFromString("55000")) {
		t.Errorf("portfolio net deposits %s gain %s end %s, want 50000, 0, 55000", report.NetDeposits.Total, report.Gain.Total, report.End)
	}

	points := b.series(9, 105)
	for _, n := range []int{11, 100} {
		point := points[arrivalDay(n).Format(time.DateOnly)]
		for _, j := range point.Joined {
			if j.AccountID == b.broker {
				t.Errorf("joined on arrival day %d lists broker piece %+v", n, j)
			}
		}
	}

	activity, total, err := b.svc.PortfolioActivity(t.Context(), repository.PersonalBook(b.user), service.PortfolioActivityQuery{
		PortfolioQuery: service.PortfolioQuery{Span: service.Span{From: arrivalDay(10), To: arrivalDay(101), Every: service.EveryDay}},
		AssetID:        b.usd, Kind: "deposits", Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range activity {
		if row.AccountID == b.broker && (row.Date == arrivalDay(11).Format(time.DateOnly) || row.Date == arrivalDay(100).Format(time.DateOnly)) {
			got[row.Date] = row.NetDeposit.String()
		}
	}
	if total == 0 || got[arrivalDay(11).Format(time.DateOnly)] != "30000" || got[arrivalDay(100).Format(time.DateOnly)] != "20000" {
		t.Errorf("arrival deposits = %v (total %d), want 30000 on day 11 and 20000 on day 100", got, total)
	}
}

func TestOpeningArrival_OneTransferMatchesOneBuy(t *testing.T) {
	t.Run("two buys match two transfers", func(t *testing.T) {
		b := newArrivalBroker(t, "60000", nil, false)
		b.buy(10, "3000", "-30000")
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "0")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(10), "-60000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(11), "0")
	})
	t.Run("one transfer cannot prove two buys", func(t *testing.T) {
		b := newArrivalBroker(t, "60000", nil, false)
		b.buy(10, "3000", "-30000")
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "0")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(10), "-30000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(11), "0")
		entries, err := repository.NewDashboardRepository(b.g).PortfolioEntries(t.Context(), repository.Accounts(b.broker), arrivalDay(20))
		if err != nil {
			t.Fatal(err)
		}
		var days []string
		for _, e := range entries {
			if e.Kind == model.KindOpeningBalance && e.AssetID == b.usd {
				days = append(days, e.Day.Format(time.DateOnly)+" "+e.Amount.String())
			}
		}
		slices.Sort(days)
		want := []string{arrivalDay(10).Format(time.DateOnly) + " 30000", arrivalDay(11).Format(time.DateOnly) + " 30000"}
		if !slices.Equal(days, want) {
			t.Errorf("opening pieces = %v, want %v", days, want)
		}
	})
}

func TestOpeningArrival_ImportedHistoryMovesStartForItsOwnAccount(t *testing.T) {
	svc, userID, _, g := newDashboardSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	_ = svc
	secA, secB := uniqueArrivalAsset(t, g, model.AssetKindFund), uniqueArrivalAsset(t, g, model.AssetKindFund)
	first := linkedBrokerage(t, g, userID, "Imported", "imported-history")
	second := linkedBrokerage(t, g, userID, "Other", "imported-history")
	priceIt(t, g, secA, usd, "10", time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	priceIt(t, g, secB, usd, "10", time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))

	// Both holdings were reported in May; each had a March plaid sale.
	reportedOpening(t, g, userID, first, secA, "100", time.Date(2026, time.May, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, time.May, 10, 15, 0, 0, 0, time.UTC), "")
	plaidTrade(t, g, userID, first, secA, usd, "-10", "1000", time.Date(2026, time.March, 4, 0, 0, 0, 0, time.UTC))
	reportedOpening(t, g, userID, second, secB, "100", time.Date(2026, time.May, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, time.May, 10, 15, 0, 0, 0, time.UTC), "")

	// A manual row does not move the start, an imported file row does.
	seedNetWorthTxn(t, g, userID, first, usd, model.KindFlow, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC), "1")
	imported := &model.Transaction{
		UserID: userID, AccountID: first, AssetID: usd, Kind: model.KindFlow, Source: "csv",
		Amount: decimal.NewFromInt(1000), TransactionDate: time.Date(2026, time.January, 8, 0, 0, 0, 0, time.UTC),
	}
	if err := g.Create(imported).Error; err != nil {
		t.Fatal(err)
	}

	requireQuantity(t, g, first, secA, time.Date(2026, time.January, 7, 0, 0, 0, 0, time.UTC), "0")
	requireQuantity(t, g, first, secA, time.Date(2026, time.January, 8, 0, 0, 0, 0, time.UTC), "100")
	requireQuantity(t, g, second, secB, time.Date(2026, time.January, 8, 0, 0, 0, 0, time.UTC), "0")
	requireQuantity(t, g, second, secB, time.Date(2026, time.March, 4, 0, 0, 0, 0, time.UTC), "100")

	held, err := repository.NewPositionRepository(g).HeldAssets(t.Context(), repository.Accounts(first))
	if err != nil {
		t.Fatal(err)
	}
	if len(held) == 0 || !heldDate(held, secA).Equal(time.Date(2026, time.January, 8, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("first account held assets = %+v, want asset %d from Jan 8", held, secA)
	}
	otherHeld, err := repository.NewPositionRepository(g).HeldAssets(t.Context(), repository.Accounts(second))
	if err != nil {
		t.Fatal(err)
	}
	if len(otherHeld) == 0 || !heldDate(otherHeld, secB).Equal(time.Date(2026, time.March, 4, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("second account held assets = %+v, want asset %d from Mar 4", otherHeld, secB)
	}
}

func heldDate(rows []repository.HeldAsset, assetID int64) time.Time {
	for _, row := range rows {
		if row.AssetID == assetID {
			return row.First
		}
	}
	return time.Time{}
}

func TestOpeningArrival_RecomputesWhenFactsChange(t *testing.T) {
	t.Run("matching inflow arrives later", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "20000")
		other := shownAccount(t, b.g, b.user, "Matched Inflow", "checking")
		transferRow(t, b.g, b.user, other, b.usd, "30000", arrivalDay(11), "plaid")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "50000")
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(10), "20000")
		entries, err := repository.NewDashboardRepository(b.g).PortfolioEntries(t.Context(), repository.Accounts(b.broker), arrivalDay(20))
		if err != nil {
			t.Fatal(err)
		}
		var openingRows []repository.PortfolioEntry
		for _, e := range entries {
			if e.Kind == model.KindOpeningBalance && e.AssetID == b.usd {
				openingRows = append(openingRows, e)
			}
		}
		if len(openingRows) != 1 || openingRows[0].Amount.String() != "50000" || openingRows[0].Day != arrivalDay(1) {
			t.Errorf("opening rows after inflow = %+v, want one 50000 from day 1", openingRows)
		}
	})
	t.Run("transfer account hidden", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "20000")
		if err := b.g.Model(&model.Account{}).Where("id = ?", b.checking).Update("is_active", false).Error; err != nil {
			t.Fatal(err)
		}
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "50000")
	})
	t.Run("owner confirms opening", func(t *testing.T) {
		b := newArrivalBroker(t, "50000", nil, false)
		b.buy(10, "3000", "-30000")
		b.transferOut(b.checking, b.usd, "-30000", arrivalDay(11))
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "20000")
		if err := b.g.Model(&model.Transaction{}).
			Where("user_id = ? AND account_id = ? AND kind = ? AND source = 'system' AND acknowledged_at IS NULL", b.user, b.broker, model.KindOpeningBalance).
			Updates(map[string]any{"acknowledged_at": arrivalDay(1)}).Error; err != nil {
			t.Fatal(err)
		}
		requireQuantity(t, b.g, b.broker, b.usd, arrivalDay(9), "50000")
	})
}
