package service_test

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func newDashboardSvc(t *testing.T) (svc *service.DashboardService, userID, accountID int64, g *gorm.DB) {
	t.Helper()
	g = openTestDB(t)
	userID = seedTestUser(t, g)
	acc := &model.Account{
		UserID: userID, Name: "DashAcct-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(acc).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acc.ID)
	})
	svc = service.NewDashboardService(
		repository.NewDashboardRepository(g),
		valuation.NewService(
			repository.NewPositionRepository(g),
			repository.NewPriceRepository(g),
			repository.NewAssetRepository(g),
			repository.NewAccountRepository(g),
		),
	)
	svc.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	return svc, userID, acc.ID, g
}

// seedNetWorthTxn seeds a ledger transaction carrying an explicit asset + kind,
// so the unified net-worth trend can fold quantity per asset over time.
func seedNetWorthTxn(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, kind string, date time.Time, amount string) {
	t.Helper()
	tx := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: assetID,
		Kind:            kind,
		Amount:          decimal.RequireFromString(amount),
		TransactionDate: date,
		Source:          "manual",
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed net-worth txn: %v", err)
	}
}

func insertNetWorthPrice(t *testing.T, g *gorm.DB, assetID, quoteAssetID int64, price string, asOf time.Time) {
	t.Helper()
	p := &model.Price{
		AssetID: assetID, QuoteAssetID: quoteAssetID,
		Price: decimal.RequireFromString(price), AsOf: asOf, Source: "test",
	}
	if err := g.Create(p).Error; err != nil {
		t.Fatalf("seed price: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Price{}, p.ID) })
}

// seedChartTxn seeds a flow row. isTransfer seeds a confirmed transfer: the
// flag plus the Transfer category, the only signal reports exclude (#814).
func seedChartTxn(t *testing.T, g *gorm.DB, userID, accountID int64, categoryID *int64, date time.Time, amt decimal.Decimal, isTransfer bool) {
	t.Helper()
	if isTransfer {
		transfer := categorySlugID(t, g, "transfer")
		categoryID = &transfer
	}
	tx := &model.Transaction{
		UserID: userID, AccountID: accountID, CategoryID: categoryID,
		Amount:          amt,
		TransactionDate: date, Source: "manual",
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
}

// TestDashboard_SpendByCategory_OutflowsOnlyAndTransfersExcluded.
func TestDashboard_SpendByCategory_OutflowsOnlyAndTransfersExcluded(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()

	suffix := time.Now().Format("150405.000000")
	groceries := &model.Category{Name: "ChartGroceries-" + suffix, Slug: "chart-g-" + suffix, Color: ptrStr("#84CC16")}
	dining := &model.Category{Name: "ChartDining-" + suffix, Slug: "chart-d-" + suffix, Color: ptrStr("#F59E0B")}
	for _, c := range []*model.Category{groceries, dining} {
		if err := g.Create(c).Error; err != nil {
			t.Fatalf("seed cat: %v", err)
		}
	}
	t.Cleanup(func() {
		g.Unscoped().Delete(&model.Category{}, groceries.ID)
		g.Unscoped().Delete(&model.Category{}, dining.ID)
	})

	d1 := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	seedChartTxn(t, g, userID, accountID, &groceries.ID, d1, decimal.NewFromInt(-50), false) // outflow → counts
	seedChartTxn(t, g, userID, accountID, &groceries.ID, d1, decimal.NewFromInt(-25), false) // outflow → counts
	seedChartTxn(t, g, userID, accountID, nil, d1, decimal.NewFromInt(200), false)           // uncategorized inflow → excluded (categorized inflow is a refund, #444)
	seedChartTxn(t, g, userID, accountID, &dining.ID, d1, decimal.NewFromInt(-30), false)    // outflow → counts
	seedChartTxn(t, g, userID, accountID, &dining.ID, d1, decimal.NewFromInt(-999), true)    // transfer → excluded

	items, err := svc.SpendByCategory(ctx, repository.PersonalBook(userID), time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("SpendByCategory: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	// Ordered DESC by amount → groceries (75) first, dining (30) second.
	if items[0].Name != groceries.Name {
		t.Errorf("first item = %q, want %q (largest)", items[0].Name, groceries.Name)
	}
	if items[0].Amount != "75" {
		t.Errorf("groceries amount = %s, want 75", items[0].Amount)
	}
	if items[1].Amount != "30" {
		t.Errorf("dining amount = %s, want 30", items[1].Amount)
	}
	if items[0].Color != "#84CC16" {
		t.Errorf("groceries color = %s, want #84CC16", items[0].Color)
	}
}

// TestDashboard_Summarize_ConfirmedTransferExcludedFromIncomeAndSpending is
// the #371 regression: a user moving money between two of their own
// accounts must not see it as income on one side and spending on the
// other. Reports only leave out the Transfer category (#814), so a pair
// not yet filed under Transfer still counts in the headline totals and the
// SpendByCategory chart; filing both sides under Transfer drops them to
// zero/empty.
func TestDashboard_Summarize_ConfirmedTransferExcludedFromIncomeAndSpending(t *testing.T) {
	svc, userID, accountA, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := ptrAssetID(t, g, accountA)

	accB := &model.Account{
		UserID: userID, Name: "DashAcct2-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "savings", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed account B: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})

	d := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	out := &model.Transaction{UserID: userID, AccountID: accountA, AssetID: usdID, Amount: decimal.NewFromInt(-400), TransactionDate: d, Source: "manual"}
	in := &model.Transaction{UserID: userID, AccountID: accB.ID, AssetID: usdID, Amount: decimal.NewFromInt(400), TransactionDate: d, Source: "manual"}
	if err := g.Create(out).Error; err != nil {
		t.Fatalf("seed outflow: %v", err)
	}
	if err := g.Create(in).Error; err != nil {
		t.Fatalf("seed inflow: %v", err)
	}

	before, err := svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize (before confirm): %v", err)
	}
	if before.Income != "400" || before.Spending != "400" {
		t.Fatalf("before confirm: income=%s spending=%s, want 400/400 (unconfirmed pair counts)", before.Income, before.Spending)
	}
	spendBefore, err := svc.SpendByCategory(ctx, repository.PersonalBook(userID), time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("SpendByCategory (before confirm): %v", err)
	}
	if len(spendBefore) != 1 || spendBefore[0].Amount != "400" {
		t.Fatalf("SpendByCategory (before confirm) = %+v, want one 400 row (unconfirmed pair counts)", spendBefore)
	}

	fileAsTransfer(t, g, out.ID, in.ID)

	after, err := svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize (after confirm): %v", err)
	}
	if after.Income != "0" || after.Spending != "0" {
		t.Errorf("after confirm: income=%s spending=%s, want 0/0 (confirmed transfer must drop out of both)", after.Income, after.Spending)
	}
	if len(after.ByCategory) != 0 {
		t.Errorf("after confirm: by_category = %+v, want empty", after.ByCategory)
	}
	spendAfter, err := svc.SpendByCategory(ctx, repository.PersonalBook(userID), time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("SpendByCategory (after confirm): %v", err)
	}
	if len(spendAfter) != 0 {
		t.Errorf("SpendByCategory (after confirm) = %+v, want empty", spendAfter)
	}
}

func fileAsTransfer(t *testing.T, g *gorm.DB, ids ...int64) {
	t.Helper()
	var transfer model.Category
	if err := g.Where("slug = ?", model.TransferCategorySlug).Take(&transfer).Error; err != nil {
		t.Fatalf("load transfer category: %v", err)
	}
	if err := g.Model(&model.Transaction{}).Where("id IN ?", ids).Update("category_id", transfer.ID).Error; err != nil {
		t.Fatalf("file rows under Transfer: %v", err)
	}
}

// ptrAssetID returns accountID's primary_quote_asset_id — a tiny raw lookup
// so the regression test above can give both legs the same asset without
// duplicating newDashboardSvc's account-creation hook logic.
func ptrAssetID(t *testing.T, g *gorm.DB, accountID int64) int64 {
	t.Helper()
	var id int64
	if err := g.Raw(`SELECT primary_quote_asset_id FROM accounts WHERE id = ?`, accountID).Scan(&id).Error; err != nil {
		t.Fatalf("lookup primary_quote_asset_id: %v", err)
	}
	return id
}

// TestDashboard_SpendByCategory_TenantIsolation.
func TestDashboard_SpendByCategory_TenantIsolation(t *testing.T) {
	svc, userA, _, g := newDashboardSvc(t)
	ctx := context.Background()

	userB := seedTestUser(t, g)
	accB := &model.Account{
		UserID: userB, Name: "B-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed B account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})
	cat := &model.Category{Name: "BCat-" + time.Now().Format("150405.000000"), Slug: "b-cat-" + time.Now().Format("150405.000000")}
	if err := g.Create(cat).Error; err != nil {
		t.Fatalf("seed cat: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, cat.ID) })

	seedChartTxn(t, g, userB, accB.ID, &cat.ID, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-9999), false)

	items, err := svc.SpendByCategory(ctx, repository.PersonalBook(userA), time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("SpendByCategory: %v", err)
	}
	if len(items) != 0 {
		t.Errorf("user A got %d items, want 0 — user B's spend leaked", len(items))
	}
}

// TestDashboard_CashFlow_EmptyMonthsPaddedZeros: a quiet month still
// appears as a zero row so the chart doesn't drop the gap.
func TestDashboard_CashFlow_EmptyMonthsPaddedZeros(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()

	// 12 months trailing May 2026 → window starts June 2025.
	// Put one txn in May 2026, one in March 2026; April 2026 must come out
	// as a zero row.
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-50), false)
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-30), false)
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(500), false)
	// Transfer in May must NOT count.
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2026, 5, 7, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-9999), true)

	rows, err := svc.CashFlow(ctx, repository.PersonalBook(userID), svc.LastMonths(time.Time{}, 12))
	if err != nil {
		t.Fatalf("CashFlow: %v", err)
	}
	if len(rows) != 12 {
		t.Fatalf("got %d rows, want 12", len(rows))
	}
	// Find the rows by month.
	byMonth := map[string]service.CashFlowStep{}
	for _, r := range rows {
		byMonth[r.From] = r
	}
	may := byMonth["2026-05-01"]
	if may.Inflow != "500" || may.Outflow != "50" || may.Net != "450" {
		t.Errorf("May 2026 = %+v, want inflow=500, outflow=50, net=450 (transfer must be excluded)", may)
	}
	apr := byMonth["2026-04-01"]
	if apr.Inflow != "0" || apr.Outflow != "0" {
		t.Errorf("April 2026 should be zero-padded, got %+v", apr)
	}
	mar := byMonth["2026-03-01"]
	if mar.Outflow != "30" {
		t.Errorf("March 2026 outflow = %s, want 30", mar.Outflow)
	}
}

// TestDashboard_CashFlowThrough_AnchorsWindow: the month-end review (#609)
// asks for one arbitrary earlier month. The window ends with the anchor's
// month, not the current one, and another user's rows never leak in.
func TestDashboard_CashFlowThrough_AnchorsWindow(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()

	seedChartTxn(t, g, userID, accountID, nil, time.Date(2025, 9, 3, 0, 0, 0, 0, time.UTC), decimal.RequireFromString("2400.10"), false)
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2025, 9, 14, 0, 0, 0, 0, time.UTC), decimal.RequireFromString("-120.45"), false)
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2025, 9, 30, 0, 0, 0, 0, time.UTC), decimal.RequireFromString("-80.05"), false)
	// Transfer in the same month must not count.
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2025, 9, 20, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-500), true)
	// Neighbouring months stay outside a one-month window.
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2025, 8, 31, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-7), false)
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-9), false)

	userB := seedTestUser(t, g)
	accB := &model.Account{
		UserID: userB, Name: "B-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed B account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})
	seedChartTxn(t, g, userB, accB.ID, nil, time.Date(2025, 9, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-9999), false)

	tests := []struct {
		name    string
		through time.Time
	}{
		{"first of month", time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC)},
		{"mid month", time.Date(2025, 9, 17, 12, 0, 0, 0, time.UTC)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := svc.CashFlow(ctx, repository.PersonalBook(userID), svc.LastMonths(tc.through, 1))
			if err != nil {
				t.Fatalf("CashFlowThrough: %v", err)
			}
			if len(rows) != 1 {
				t.Fatalf("got %d rows, want 1", len(rows))
			}
			got := rows[0]
			if got.From != "2025-09-01" || got.To != "2025-10-01" || got.Inflow != "2400.1" || got.Outflow != "200.5" || got.Net != "2199.6" {
				t.Errorf("Sep 2025 = %+v, want from=2025-09-01 inflow=2400.1 outflow=200.5 net=2199.6", got)
			}
		})
	}
}

// TestDashboard_NetWorth_BackDerives: today's balance is $1000. Two
// outflows ($-100 each) happened on May 5 and May 10. The month-end
// rows for April and earlier should back-derive to $1200 (current +
// undone $200 of spending).
// TestDashboard_NetWorth_TradeStepsWithFlatPrices: with prices flat (USD cash,
// quote == asset), the trend steps only when the quantity fold changes. An
// opening balance plus a later inflow produce a step at the inflow's month.
func TestDashboard_NetWorth_TradeStepsWithFlatPrices(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)

	// Opening balance of 1000 in February (before the window), then +500 in
	// April. Fold: Mar-end 1000, Apr-end 1500, May-end 1500.
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindOpeningBalance, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), "1000")
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindFlow, time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC), "500")

	rows, err := svc.NetWorth(ctx, repository.PersonalBook(userID), svc.LastMonths(time.Time{}, 2)) // March, April, May
	if err != nil {
		t.Fatalf("NetWorth: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3", len(rows))
	}
	want := []string{"1000", "1500", "1500"}
	for i, w := range want {
		if rows[i].Total != w {
			t.Errorf("row[%d] (%s) total = %s, want %s", i, rows[i].Date, rows[i].Total, w)
		}
		if !rows[i].Complete {
			t.Errorf("row[%d] expected complete (USD == primary, always priced)", i)
		}
	}
}

// TestDashboard_NetWorth_OpeningBalanceAnchorsDayZero (#528): a bank linked
// (or statement imported) on May 10 brings in March and April history. The
// opening_balance is written on May 10 as balance − Σ flows, but it is the
// day-0 anchor, so earlier month-ends must include it — not just the flows.
// An adjustment keeps its own date, and an account whose only row is its
// anchor counts from that date.
func TestDashboard_NetWorth_OpeningBalanceAnchorsDayZero(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)

	// Reported balance on May 10 is 5,000.00 after −400.25 in March and
	// −799.75 in April, so the anchor is 6,200.00.
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindFlow, time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC), "-400.25")
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindFlow, time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC), "-799.75")
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindOpeningBalance, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), "6200.00")
	// A later observation drifted +100.10; the adjustment stays in May.
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindAdjustment, time.Date(2026, 5, 12, 0, 0, 0, 0, time.UTC), "100.10")

	// A manual account opened in April with no older rows starts in April.
	other := &model.Account{
		UserID: userID, Name: "DashOther-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "manual", AccountType: "savings", Currency: "USD",
	}
	if err := g.Create(other).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", other.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, other.ID)
	})
	seedNetWorthTxn(t, g, userID, other.ID, usdID, model.KindOpeningBalance, time.Date(2026, 4, 20, 0, 0, 0, 0, time.UTC), "250.50")

	rows, err := svc.NetWorth(ctx, repository.PersonalBook(userID), svc.LastMonths(time.Time{}, 3)) // Feb, Mar, Apr, May
	if err != nil {
		t.Fatalf("NetWorth: %v", err)
	}
	// Feb: before any row, so unknown and omitted (#618). Mar: 6200 − 400.25.
	// Apr: + other's 250.50 − 799.75. May: + 100.10 adjustment = 5,000.00 +
	// 100.10 + 250.50.
	if len(rows) != 3 || rows[0].Date != "2026-03-31" {
		t.Fatalf("got %d rows starting %v, want 3 starting 2026-03-31", len(rows), rows)
	}
	want := []string{"5799.75", "5250.5", "5350.6"}
	for i, w := range want {
		got := decimal.RequireFromString(rows[i].Total)
		if !got.Equal(decimal.RequireFromString(w)) {
			t.Errorf("row[%d] (%s) total = %s, want %s", i, rows[i].Date, rows[i].Total, w)
		}
	}
}

// TestDashboard_NetWorth_PriceMovesWithNoTrades: holding a constant quantity of
// a non-primary asset, the trend moves purely with that asset's price — and a
// month-end before any price exists is reported incomplete, not silently $0.
func TestDashboard_NetWorth_PriceMovesWithNoTrades(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)
	eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")

	// Hold 100 EUR from January on — quantity never changes.
	seedNetWorthTxn(t, g, userID, accountID, eurID, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "100")
	// No EUR price in March; price appears in April and rises in May.
	insertNetWorthPrice(t, g, eurID, usdID, "1.20", time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC))
	insertNetWorthPrice(t, g, eurID, usdID, "1.50", time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC))

	rows, err := svc.NetWorth(ctx, repository.PersonalBook(userID), svc.LastMonths(time.Time{}, 2)) // March, April, May
	if err != nil {
		t.Fatalf("NetWorth: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3", len(rows))
	}
	// March: no EUR price → unpriced → incomplete, partial total 0.
	if rows[0].Complete || rows[0].Total != "0" {
		t.Errorf("March row = {total:%s complete:%v}, want {0 false} (EUR unpriced)", rows[0].Total, rows[0].Complete)
	}
	// April: 100 × 1.20 = 120; May: 100 × 1.50 = 150 — moving with price.
	if rows[1].Total != "120" || !rows[1].Complete {
		t.Errorf("April row = {total:%s complete:%v}, want {120 true}", rows[1].Total, rows[1].Complete)
	}
	if rows[2].Total != "150" || !rows[2].Complete {
		t.Errorf("May row = {total:%s complete:%v}, want {150 true}", rows[2].Total, rows[2].Complete)
	}
}

// TestDashboard_OverTime_Steps: a shorter range has a real point per day or week, each from that day's ledger and close, and agrees with the month-end
// report on the days both show.
func TestDashboard_OverTime_Steps(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	usdID := testutil.LookupUSDAssetID(t, g)
	eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")
	on := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindOpeningBalance, on(4, 28), "1000")
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindFlow, on(5, 2), "-40")
	seedNetWorthTxn(t, g, userID, accountID, eurID, model.KindOpeningBalance, on(4, 29), "100")
	insertNetWorthPrice(t, g, eurID, usdID, "1.10", on(4, 29))
	insertNetWorthPrice(t, g, eurID, usdID, "1.20", on(4, 30))
	insertNetWorthPrice(t, g, eurID, usdID, "1.30", on(5, 3))

	span := func(every string) service.Span { return service.Span{From: on(4, 15), To: on(7, 1), Every: every} }
	points := func(every string) map[string]string {
		t.Helper()
		rows, err := svc.NetWorth(ctx, book, span(every))
		if err != nil {
			t.Fatalf("NetWorth by %s: %v", every, err)
		}
		out := map[string]string{}
		for i, row := range rows {
			out[row.Date] = decimal.RequireFromString(row.Total).String()
			if !row.Complete || (i > 0 && row.Date <= rows[i-1].Date) {
				t.Errorf("%s point %+v is partial or out of order", every, row)
			}
		}
		return out
	}
	daily := points(service.EveryDay)
	for date, want := range map[string]string{
		"2026-04-28": "1000", "2026-04-29": "1110", "2026-04-30": "1120",
		"2026-05-01": "1120", "2026-05-02": "1080", "2026-05-03": "1090", "2026-05-15": "1090",
	} {
		if daily[date] != want {
			t.Errorf("%s = %q, want %s", date, daily[date], want)
		}
	}
	if len(daily) != 18 {
		t.Errorf("got %d daily points, want every day from Apr 28 to May 15", len(daily))
	}
	// Saturdays, then today.
	weekly := points(service.EveryWeek)
	if want := map[string]string{"2026-05-02": "1080", "2026-05-09": "1090", "2026-05-15": "1090"}; !maps.Equal(weekly, want) {
		t.Errorf("weekly = %v, want %v", weekly, want)
	}
	if quarterly, want := points(service.EveryQuarter), map[string]string{"2026-05-15": "1090"}; !maps.Equal(quarterly, want) {
		t.Errorf("quarterly = %v, want %v", quarterly, want)
	}
	// A past span ends with its own last day, not today.
	past, err := svc.NetWorth(ctx, book, service.Span{From: on(4, 30), To: on(5, 2), Every: service.EveryMonth})
	if err != nil || len(past) != 3 || past[0].Date != "2026-04-29" || past[1].Date != "2026-04-30" || past[2].Date != "2026-05-01" || past[2].Total != "1120" {
		t.Errorf("past = %+v, %v; want Apr 29, which it starts from, Apr 30 and May 1", past, err)
	}

	// Income and spending fall in the same steps, cut where the span ends.
	flow := func(from, to time.Time, every string) string {
		t.Helper()
		rows, err := svc.CashFlow(ctx, book, service.Span{From: from, To: to, Every: every})
		if err != nil {
			t.Fatalf("CashFlow by %s: %v", every, err)
		}
		var out []string
		for _, row := range rows {
			out = append(out, row.From[5:]+" "+row.To[5:]+" "+row.Outflow)
		}
		return strings.Join(out, ", ")
	}
	for _, tc := range []struct {
		from, to    time.Time
		every, want string
	}{
		{on(5, 1), on(5, 4), service.EveryDay, "05-01 05-02 0, 05-02 05-03 40, 05-03 05-04 0"},
		{on(4, 30), on(5, 5), service.EveryWeek, "04-30 05-03 40, 05-03 05-05 0"},
		{on(4, 15), on(6, 1), service.EveryMonth, "04-15 05-01 0, 05-01 06-01 40"},
		{on(2, 10), on(8, 1), service.EveryQuarter, "02-10 04-01 0, 04-01 07-01 40, 07-01 08-01 0"},
	} {
		if got := flow(tc.from, tc.to, tc.every); got != tc.want {
			t.Errorf("by %s = %s, want %s", tc.every, got, tc.want)
		}
	}

	for name, bad := range map[string]service.Span{
		"an unknown interval": span("hour"),
		"an empty span":       {From: on(5, 1), To: on(5, 1), Every: service.EveryDay},
		"too many steps":      {From: on(1, 1).AddDate(-9, 0, 0), To: on(5, 1), Every: service.EveryDay},
	} {
		if _, err := svc.CashFlow(ctx, book, bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	summary, err := svc.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil || summary.HistoryFrom == nil || *summary.HistoryFrom != "2026-04-28" || summary.FlowsFrom == nil || *summary.FlowsFrom != "2026-05-02" {
		t.Errorf("summary = %+v, %v; want history from Apr 28 and flows from May 2", summary, err)
	}
}

// TestDashboard_NetWorth_TenantIsolation: user B's balance and txns
// don't appear in user A's net-worth trend.
func TestDashboard_NetWorth_TenantIsolation(t *testing.T) {
	svc, userA, _, g := newDashboardSvc(t)
	ctx := context.Background()
	userB := seedTestUser(t, g)
	accB := &model.Account{
		UserID: userB, Name: "B-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed B: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})
	// User B has real money; the fold must stay user-scoped.
	usdID := testutil.LookupUSDAssetID(t, g)
	seedNetWorthTxn(t, g, userB, accB.ID, usdID, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "9999")

	rows, err := svc.NetWorth(ctx, repository.PersonalBook(userA), svc.LastMonths(time.Time{}, 2))
	if err != nil {
		t.Fatalf("NetWorth: %v", err)
	}
	for _, r := range rows {
		if r.Total != "0" {
			t.Errorf("user A net worth row = %s, want 0 (user B's $9999 must not leak)", r.Total)
		}
	}
}

// TestDashboard_NetWorth_StartsAtFirstKnownMonth (#618): month-ends before the
// user's first ledger row are unknown history and are omitted, not plotted as
// $0. Another user's earlier row does not move the start (tenancy), and a
// later month where the balance is drawn to zero is a known zero and stays.
func TestDashboard_NetWorth_StartsAtFirstKnownMonth(t *testing.T) {
	svc, userA, accountA, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)
	userB := seedTestUser(t, g)
	accB := &model.Account{
		UserID: userB, Name: "B-start-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed B: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})
	seedNetWorthTxn(t, g, userB, accB.ID, usdID, model.KindOpeningBalance, time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), "500")

	tests := []struct {
		name  string
		seed  func()
		dates []string
		want  []string
	}{
		{"no rows", func() {}, nil, nil},
		{"first row in April", func() {
			seedNetWorthTxn(t, g, userA, accountA, usdID, model.KindOpeningBalance, time.Date(2026, 4, 20, 0, 0, 0, 0, time.UTC), "2600.10")
		}, []string{"2026-04-30", "2026-05-15"}, []string{"2600.1", "2600.1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.seed()
			rows, err := svc.NetWorth(ctx, repository.PersonalBook(userA), svc.LastMonths(time.Time{}, 4)) // Jan … May
			if err != nil {
				t.Fatalf("NetWorth: %v", err)
			}
			if len(rows) != len(tc.dates) {
				t.Fatalf("got %d rows %+v, want %d", len(rows), rows, len(tc.dates))
			}
			for i := range rows {
				if rows[i].Date != tc.dates[i] || rows[i].Total != tc.want[i] || !rows[i].Complete {
					t.Errorf("row[%d] = {%s %s %v}, want {%s %s true}", i, rows[i].Date, rows[i].Total, rows[i].Complete, tc.dates[i], tc.want[i])
				}
			}
		})
	}
}

func ptrStr(s string) *string { return &s }

// seedAllocationPosition inserts a live position row (with cleanup) for
// allocation tests — allocation reads current positions, not the fold.
func seedAllocationPosition(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, quantity string) {
	t.Helper()
	p := &model.Position{
		UserID: userID, AccountID: accountID, AssetID: assetID,
		Quantity: decimal.RequireFromString(quantity),
	}
	if err := g.Create(p).Error; err != nil {
		t.Fatalf("seed position: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Position{}, p.ID) })
}

// TestDashboard_Allocation_BucketsByKindAndFlagsUnpriced: positions roll up
// by asset kind in the user's primary currency; a kind containing an unpriced
// asset is flagged incomplete instead of silently summing to a partial value
// (#341, #282 contract).
func TestDashboard_Allocation_BucketsByKindAndFlagsUnpriced(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)
	eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")
	btcID := testutil.LookupAssetID(t, g, "BTC", "crypto")
	coin := model.Asset{Symbol: "usdc", Kind: model.AssetKindCrypto}
	stock := model.Asset{Symbol: "usdc", Kind: model.AssetKindEquity}
	for _, asset := range []*model.Asset{&coin, &stock} {
		if err := g.Create(asset).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { g.Delete(asset) })
	}

	seedAllocationPosition(t, g, userID, accountID, usdID, "1000")
	seedAllocationPosition(t, g, userID, accountID, eurID, "100")
	seedAllocationPosition(t, g, userID, accountID, coin.ID, "10")
	seedAllocationPosition(t, g, userID, accountID, stock.ID, "2")
	asOf := time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC)
	insertNetWorthPrice(t, g, eurID, usdID, "1.20", asOf)
	insertNetWorthPrice(t, g, coin.ID, usdID, "0.98", asOf)
	insertNetWorthPrice(t, g, stock.ID, usdID, "12", asOf)
	// crypto: 0.5 BTC with NO price → bucket present but incomplete, value 0.
	seedAllocationPosition(t, g, userID, accountID, btcID, "0.5")

	rows, err := svc.Allocation(ctx, repository.PersonalBook(userID))
	if err != nil {
		t.Fatalf("Allocation: %v", err)
	}
	byKind := map[string]service.KindValue{}
	for _, r := range rows {
		byKind[r.Kind] = r
	}
	fiat, ok := byKind["fiat"]
	if !ok {
		t.Fatal("no fiat bucket")
	}
	if fiat.Value != "1129.8" || !fiat.Complete {
		t.Errorf("cash = %+v, want 1129.8 complete (USDC at 0.98)", fiat)
	}
	if stock := byKind[model.AssetKindEquity]; stock.Value != "24" || !stock.Complete {
		t.Errorf("equity = %+v, want 24 complete (same symbol, different asset kind)", stock)
	}
	crypto, ok := byKind["crypto"]
	if !ok {
		t.Fatal("no crypto bucket (unpriced asset must still surface its kind)")
	}
	if crypto.Complete {
		t.Error("crypto.Complete = true, want false (BTC has no price chain)")
	}
	if crypto.Value != "0" {
		t.Errorf("crypto.Value = %s, want 0 (unpriced excluded, not coerced)", crypto.Value)
	}
}

// TestDashboard_Allocation_TenantIsolation: user B's positions never appear
// in user A's allocation (new repository read path → multi-tenant test rule).
func TestDashboard_Allocation_TenantIsolation(t *testing.T) {
	svc, userA, _, g := newDashboardSvc(t)
	ctx := context.Background()
	userB := seedTestUser(t, g)
	accB := &model.Account{
		UserID: userB, Name: "AllocB-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed B account: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Account{}, accB.ID) })
	usdID := testutil.LookupUSDAssetID(t, g)
	seedAllocationPosition(t, g, userB, accB.ID, usdID, "9999")

	rows, err := svc.Allocation(ctx, repository.PersonalBook(userA))
	if err != nil {
		t.Fatalf("Allocation: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("user A allocation has %d rows, want 0 (user B's positions must not leak)", len(rows))
	}
}

// TestDashboard_Summarize_NetWorthCompleteness: the headline net worth goes
// through the valuation derivation (#344) — a fresh-priced portfolio reports
// complete; adding an unpriced asset flips the flag and the unpriced value
// is excluded, never coerced to $0-and-counted-as-fine.
func TestDashboard_Summarize_NetWorthCompleteness(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)

	seedAllocationPosition(t, g, userID, accountID, usdID, "1000")

	summary, err := svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if summary.NetWorth != "1000" || !summary.NetWorthComplete {
		t.Errorf("summary = {net_worth:%s complete:%v}, want {1000 true}", summary.NetWorth, summary.NetWorthComplete)
	}

	// An unpriced asset joins the book → headline flips to partial and the
	// priced portion still sums.
	btcID := testutil.LookupAssetID(t, g, "BTC", "crypto")
	seedAllocationPosition(t, g, userID, accountID, btcID, "0.5")

	summary, err = svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize (with unpriced): %v", err)
	}
	if summary.NetWorth != "1000" {
		t.Errorf("net_worth = %s, want 1000 (unpriced BTC excluded from the sum)", summary.NetWorth)
	}
	if summary.NetWorthComplete {
		t.Error("net_worth_complete = true, want false (BTC has no price chain)")
	}
}

// TestDashboard_Summarize_NamesUnpricedAssets: a partial headline names each
// asset it left out, once, with its kind and the quote currency (#599), so
// the UI can ask for "an exchange rate for EUR → USD" rather than a generic
// price. Once the rate exists the list empties and the EUR balance counts.
func TestDashboard_Summarize_NamesUnpricedAssets(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)
	eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")
	btcID := testutil.LookupAssetID(t, g, "BTC", "crypto")

	seedAllocationPosition(t, g, userID, accountID, usdID, "1000")
	summary, err := svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if len(summary.NetWorthUnpriced) != 0 || summary.NetWorthCurrency != "USD" {
		t.Errorf("complete headline: unpriced=%v currency=%q, want [] USD", summary.NetWorthUnpriced, summary.NetWorthCurrency)
	}

	// A second account holding EUR too, so the same asset appears twice.
	acc2 := &model.Account{
		UserID: userID, Name: "DashAcct2-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "EUR",
	}
	if err := g.Create(acc2).Error; err != nil {
		t.Fatalf("seed account 2: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Account{}, acc2.ID) })
	seedAllocationPosition(t, g, userID, accountID, eurID, "100")
	seedAllocationPosition(t, g, userID, acc2.ID, eurID, "50")
	seedAllocationPosition(t, g, userID, accountID, btcID, "0.5")

	summary, err = svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize (partial): %v", err)
	}
	if summary.NetWorthComplete || summary.NetWorth != "1000" {
		t.Errorf("partial headline = {%s %v}, want {1000 false}", summary.NetWorth, summary.NetWorthComplete)
	}
	got := map[string]string{}
	for _, u := range summary.NetWorthUnpriced {
		if _, dup := got[u.Symbol]; dup {
			t.Errorf("%s listed twice", u.Symbol)
		}
		got[u.Symbol] = u.Kind
	}
	if len(got) != 2 || got["EUR"] != "fiat" || got["BTC"] != "crypto" {
		t.Errorf("unpriced = %v, want EUR (fiat) and BTC (crypto)", summary.NetWorthUnpriced)
	}

	// The user enters the EUR rate: EUR counts (150 × 1.08 = 162), BTC remains.
	insertNetWorthPrice(t, g, eurID, usdID, "1.08", time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC))
	summary, err = svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize (rate set): %v", err)
	}
	if summary.NetWorth != "1162" {
		t.Errorf("net_worth = %s, want 1162", summary.NetWorth)
	}
	if len(summary.NetWorthUnpriced) != 1 || summary.NetWorthUnpriced[0].Symbol != "BTC" {
		t.Errorf("unpriced = %v, want only BTC", summary.NetWorthUnpriced)
	}
}

// TestDashboard_Summarize_ByCategoryExcludesNonFlowKinds: a user whose only
// transactions are an opening balance and a paired trade (both non-'flow'
// kinds) must see an EMPTY by-category breakdown and income=spending=0 —
// not a bogus "Uncategorized" bucket summing the opening balance + trade
// legs. Regression for #351: the by-category query was missing the
// `kind = 'flow'` predicate that the income/spending query and
// SpendByCategory already had.
func TestDashboard_Summarize_ByCategoryExcludesNonFlowKinds(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)
	btcID := testutil.LookupAssetID(t, g, "BTC", "crypto")

	may := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	// Opening balance: not spending activity.
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindOpeningBalance, may, "12000")
	// Paired trade legs: buying BTC with USD. Neither leg is a flow.
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindTradeLeg, may, "-309.77")
	seedNetWorthTxn(t, g, userID, accountID, btcID, model.KindTradeLeg, may, "0.01")

	summary, err := svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if summary.Income != "0" {
		t.Errorf("income = %s, want 0 (no flow transactions)", summary.Income)
	}
	if summary.Spending != "0" {
		t.Errorf("spending = %s, want 0 (no flow transactions)", summary.Spending)
	}
	if len(summary.ByCategory) != 0 {
		t.Errorf("by_category = %+v, want empty (opening_balance + trade_leg rows must not leak in as bogus spending)", summary.ByCategory)
	}
}

// seedMerchantTxn seeds a transaction with the merchant/description fields
// TopMerchants groups by, plus an explicit kind (empty string → DB default
// 'flow') — for CategoryTrend/TopMerchants coverage. isTransfer seeds a
// confirmed transfer, filed under the Transfer category like seedChartTxn.
func seedMerchantTxn(
	t *testing.T, g *gorm.DB, userID, accountID int64, kind string,
	merchant, descClean, desc *string, categoryID *int64,
	date time.Time, amt decimal.Decimal, isTransfer bool,
) {
	t.Helper()
	if isTransfer {
		transfer := categorySlugID(t, g, "transfer")
		categoryID = &transfer
	}
	tx := &model.Transaction{
		UserID: userID, AccountID: accountID, CategoryID: categoryID,
		Kind:             kind,
		MerchantName:     merchant,
		DescriptionClean: descClean,
		Description:      desc,
		Amount:           amt,
		TransactionDate:  date,
		Source:           "manual",
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed merchant txn: %v", err)
	}
}

// TestDashboard_CategoryTrend_ThisMonthVsTrailingAverage: three months of
// groceries spend (100, 100, 300) — the trailing average over the first two
// months (100) is compared against the current month (300). A quiet month
// zero-fills instead of dropping out of the series.
func TestDashboard_CategoryTrend_ThisMonthVsTrailingAverage(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()

	suffix := time.Now().Format("150405.000000")
	groceries := &model.Category{Name: "TrendGroceries-" + suffix, Slug: "trend-g-" + suffix}
	if err := g.Create(groceries).Error; err != nil {
		t.Fatalf("seed cat: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, groceries.ID) })

	// Clock is fixed at 2026-05-15 (see newDashboardSvc). 3-month window:
	// March, April, May.
	seedChartTxn(t, g, userID, accountID, &groceries.ID, time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-100), false)
	seedChartTxn(t, g, userID, accountID, &groceries.ID, time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-100), false)
	seedChartTxn(t, g, userID, accountID, &groceries.ID, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-300), false)
	// Inflow + transfer + non-flow kind must not pollute the trend.
	seedChartTxn(t, g, userID, accountID, nil, time.Date(2026, 5, 11, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(200), false)
	seedChartTxn(t, g, userID, accountID, &groceries.ID, time.Date(2026, 5, 12, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-9999), true)

	items, err := svc.CategoryTrend(ctx, repository.PersonalBook(userID), time.Time{}, 3)
	if err != nil {
		t.Fatalf("CategoryTrend: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d categories, want 1", len(items))
	}
	item := items[0]
	if item.Name != groceries.Name {
		t.Errorf("Name = %q, want %q", item.Name, groceries.Name)
	}
	if len(item.Months) != 3 {
		t.Fatalf("got %d months, want 3", len(item.Months))
	}
	if item.Months[0].Month != "2026-03-01" || item.Months[0].Amount != "100" {
		t.Errorf("March = %+v, want {2026-03-01 100}", item.Months[0])
	}
	if item.Months[2].Month != "2026-05-01" || item.Months[2].Amount != "300" {
		t.Errorf("May = %+v, want {2026-05-01 300}", item.Months[2])
	}
	if item.ThisMonth != "300" {
		t.Errorf("ThisMonth = %s, want 300", item.ThisMonth)
	}
	if item.TrailingAverage != "100" {
		t.Errorf("TrailingAverage = %s, want 100 (avg of Mar+Apr)", item.TrailingAverage)
	}
	// May 15 of 31 days: May is month-to-date, compared with 100 × 15/31 (#695).
	if !item.PartialMonth || item.ElapsedDays != 15 || item.DaysInMonth != 31 {
		t.Errorf("partial = %v %d/%d, want true 15/31", item.PartialMonth, item.ElapsedDays, item.DaysInMonth)
	}
	if want := decimal.NewFromInt(1500).Div(decimal.NewFromInt(31)).String(); item.ExpectedByNow != want {
		t.Errorf("ExpectedByNow = %s, want %s", item.ExpectedByNow, want)
	}
}

// TestDashboard_CategoryTrendThrough_AnchorsWindow: the month-end review
// (#611) steps back to an earlier month. ThisMonth is that month and
// TrailingAverage the months before it; later months, transfers and another
// user's rows stay out.
func TestDashboard_CategoryTrendThrough_AnchorsWindow(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()

	suffix := time.Now().Format("150405.000000")
	dining := &model.Category{Name: "TrendDining-" + suffix, Slug: "trend-d-" + suffix}
	if err := g.Create(dining).Error; err != nil {
		t.Fatalf("seed cat: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, dining.ID) })

	// Window through Jan 2026 crosses the year boundary: Nov, Dec, Jan.
	seedChartTxn(t, g, userID, accountID, &dining.ID, time.Date(2025, 10, 31, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-1000), false)
	seedChartTxn(t, g, userID, accountID, &dining.ID, time.Date(2025, 11, 1, 0, 0, 0, 0, time.UTC), decimal.RequireFromString("-40.10"), false)
	seedChartTxn(t, g, userID, accountID, &dining.ID, time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), decimal.RequireFromString("-19.90"), false)
	seedChartTxn(t, g, userID, accountID, &dining.ID, time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC), decimal.RequireFromString("-90.25"), false)
	seedChartTxn(t, g, userID, accountID, &dining.ID, time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-500), true)
	// After the anchor: the clock's own month (May 2026) must not count.
	seedChartTxn(t, g, userID, accountID, &dining.ID, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-777), false)

	userB := seedTestUser(t, g)
	accB := &model.Account{
		UserID: userB, Name: "TrendB-" + suffix,
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed B account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})
	seedChartTxn(t, g, userB, accB.ID, &dining.ID, time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-9999), false)

	tests := []struct {
		name    string
		through time.Time
	}{
		{"first of month", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"mid month", time.Date(2026, 1, 17, 12, 0, 0, 0, time.UTC)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items, err := svc.CategoryTrend(ctx, repository.PersonalBook(userID), tc.through, 3)
			if err != nil {
				t.Fatalf("CategoryTrendThrough: %v", err)
			}
			if len(items) != 1 {
				t.Fatalf("got %d categories, want 1: %+v", len(items), items)
			}
			item := items[0]
			want := []service.CategoryTrendMonth{{Month: "2025-11-01", Amount: "40.1"}, {Month: "2025-12-01", Amount: "19.9"}, {Month: "2026-01-01", Amount: "90.25"}}
			if len(item.Months) != len(want) {
				t.Fatalf("months = %+v, want %+v", item.Months, want)
			}
			for i := range want {
				if item.Months[i] != want[i] {
					t.Errorf("months[%d] = %+v, want %+v", i, item.Months[i], want[i])
				}
			}
			if item.ThisMonth != "90.25" {
				t.Errorf("ThisMonth = %s, want 90.25 (January, transfer excluded)", item.ThisMonth)
			}
			if item.TrailingAverage != "30" {
				t.Errorf("TrailingAverage = %s, want 30 (avg of Nov 40.10 + Dec 19.90)", item.TrailingAverage)
			}
			// A stepped-back month is complete: full-month comparison (#695).
			if item.PartialMonth || item.ExpectedByNow != "30" {
				t.Errorf("partial = %v, ExpectedByNow = %s; want false, 30", item.PartialMonth, item.ExpectedByNow)
			}
		})
	}
}

// TestDashboard_CategoryTrend_TenantIsolation: user B's spend must never
// appear in user A's category trend.
func TestDashboard_CategoryTrend_TenantIsolation(t *testing.T) {
	svc, userA, _, g := newDashboardSvc(t)
	ctx := context.Background()
	userB := seedTestUser(t, g)
	accB := &model.Account{
		UserID: userB, Name: "TrendB-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed B account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})
	seedChartTxn(t, g, userB, accB.ID, nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-9999), false)

	items, err := svc.CategoryTrend(ctx, repository.PersonalBook(userA), time.Time{}, 3)
	if err != nil {
		t.Fatalf("CategoryTrend: %v", err)
	}
	if len(items) != 0 {
		t.Errorf("user A got %d categories, want 0 — user B's spend leaked", len(items))
	}
}

// TestDashboard_TopMerchants_GroupsAndExcludesTransfersAndNonFlow: outflows
// group by merchant_name (falling back to description_clean), inflows and
// transfers are excluded, and a non-'flow' kind (trade leg) never counts as
// spend — the same #351 regression class covered for by-category.
func TestDashboard_TopMerchants_GroupsAndExcludesTransfersAndNonFlow(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)

	whole := "WHOLEFDS"
	target := "TARGET"
	targetClean := "Target"
	d := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	seedMerchantTxn(t, g, userID, accountID, "", &whole, nil, nil, nil, d, decimal.NewFromInt(-50), false)
	seedMerchantTxn(t, g, userID, accountID, "", &whole, nil, nil, nil, d, decimal.NewFromInt(-25), false)
	// No merchant_name → falls back to description_clean.
	seedMerchantTxn(t, g, userID, accountID, "", nil, &targetClean, &target, nil, d, decimal.NewFromInt(-40), false)
	// Inflow must not count.
	seedMerchantTxn(t, g, userID, accountID, "", &whole, nil, nil, nil, d, decimal.NewFromInt(500), false)
	// Transfer must not count.
	seedMerchantTxn(t, g, userID, accountID, "", &whole, nil, nil, nil, d, decimal.NewFromInt(-999), true)
	// Non-flow kind (trade leg) must not count even though it carries a
	// merchant-shaped description and a negative amount.
	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindTradeLeg, d, "-777")

	items, err := svc.TopMerchants(ctx, repository.PersonalBook(userID), time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatalf("TopMerchants: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d merchants, want 2; items=%+v", len(items), items)
	}
	if items[0].Merchant != whole || items[0].Amount != "75" || items[0].Count != 2 {
		t.Errorf("first merchant = %+v, want {%s 75 2}", items[0], whole)
	}
	if items[1].Merchant != targetClean || items[1].Amount != "40" || items[1].Count != 1 {
		t.Errorf("second merchant = %+v, want {%s 40 1}", items[1], targetClean)
	}
}

// TestDashboard_TopMerchants_NetsRefundsLikeCategories (#532): a refund nets
// against its merchant exactly as it nets against its category, a merchant
// that was fully refunded drops off the list, a split purchase counts once at
// its full amount, and a hidden row never counts.
func TestDashboard_TopMerchants_NetsRefundsLikeCategories(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()

	suffix := time.Now().Format("150405.000000")
	shopping := &model.Category{Name: "MerchShop-" + suffix, Slug: "merch-shop-" + suffix}
	home := &model.Category{Name: "MerchHome-" + suffix, Slug: "merch-home-" + suffix}
	for _, c := range []*model.Category{shopping, home} {
		if err := g.Create(c).Error; err != nil {
			t.Fatalf("seed cat: %v", err)
		}
		c := c
		t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, c.ID) })
	}
	d := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	dec := decimal.RequireFromString
	seed := func(merchant string, cat *int64, amt string, hidden bool) *model.Transaction {
		t.Helper()
		m := merchant
		tx := &model.Transaction{
			UserID: userID, AccountID: accountID, CategoryID: cat, MerchantName: &m,
			Amount: dec(amt), TransactionDate: d, Source: "manual",
		}
		if hidden {
			tx.HiddenAt = &d
		}
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
		return tx
	}

	seed("OUTDOORCO", &shopping.ID, "-120.00", false)
	seed("OUTDOORCO", &shopping.ID, "20.00", false) // partial refund
	seed("RETURNSHOP", &shopping.ID, "-30.00", false)
	seed("RETURNSHOP", &shopping.ID, "30.00", false)  // fully refunded
	seed("RETURNSHOP", &shopping.ID, "-500.00", true) // hidden: never counts
	split := seed("HOMEMART", &shopping.ID, "-90.00", false)
	if err := repository.NewTransactionRepository(g).ReplaceSplits(ctx, userID, split.ID, []model.TransactionSplit{
		{CategoryID: &shopping.ID, Amount: dec("-60.00")},
		{CategoryID: &home.ID, Amount: dec("-30.00")},
	}); err != nil {
		t.Fatalf("split: %v", err)
	}

	items, err := svc.TopMerchants(ctx, repository.PersonalBook(userID), time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatalf("TopMerchants: %v", err)
	}
	want := []service.MerchantSpendItem{
		{Merchant: "OUTDOORCO", Amount: "100", Count: 2, Complete: true},
		{Merchant: "HOMEMART", Amount: "90", Count: 1, Complete: true},
	}
	if len(items) != len(want) {
		t.Fatalf("items = %+v, want %+v", items, want)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("item %d = %+v, want %+v", i, items[i], want[i])
		}
	}
}

// TestDashboard_TopMerchants_TenantIsolation: user B's merchant spend must
// never appear in user A's top-merchants view.
func TestDashboard_TopMerchants_TenantIsolation(t *testing.T) {
	svc, userA, _, g := newDashboardSvc(t)
	ctx := context.Background()
	userB := seedTestUser(t, g)
	accB := &model.Account{
		UserID: userB, Name: "MerchB-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := g.Create(accB).Error; err != nil {
		t.Fatalf("seed B account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})
	merchant := "SNEAKY-CORP"
	seedMerchantTxn(t, g, userB, accB.ID, "", &merchant, nil, nil, nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-9999), false)

	items, err := svc.TopMerchants(ctx, repository.PersonalBook(userA), time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatalf("TopMerchants: %v", err)
	}
	if len(items) != 0 {
		t.Errorf("user A got %d merchants, want 0 — user B's spend leaked", len(items))
	}
}

// TestDashboard_NetWorth_ByKindSumsToTotal: with the asset repo wired, each
// point splits by asset kind (#374 drill-in) and the slices sum to the total;
// an unpriced kind is flagged incomplete without hiding the priced kind.
func TestDashboard_NetWorth_ByKindSumsToTotal(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)
	eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")

	seedNetWorthTxn(t, g, userID, accountID, usdID, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "1000")
	seedNetWorthTxn(t, g, userID, accountID, eurID, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "100")
	insertNetWorthPrice(t, g, eurID, usdID, "1.50", time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC))

	rows, err := svc.NetWorth(ctx, repository.PersonalBook(userID), svc.LastMonths(time.Time{}, 2)) // March, April, May
	if err != nil {
		t.Fatalf("NetWorth: %v", err)
	}
	for i, r := range rows {
		if len(r.ByKind) == 0 {
			t.Fatalf("row[%d] has no by_kind", i)
		}
		sum := decimal.Zero
		for _, k := range r.ByKind {
			sum = sum.Add(decimal.RequireFromString(k.Value))
		}
		if !sum.Equal(decimal.RequireFromString(r.Total)) {
			t.Errorf("row[%d] by_kind sums to %s, total %s", i, sum, r.Total)
		}
	}
	if rows[0].Complete {
		t.Errorf("March should be incomplete (EUR unpriced)")
	}
	if !rows[1].Complete || rows[1].Total != "1150" {
		t.Errorf("April = {%s %v}, want {1150 true}", rows[1].Total, rows[1].Complete)
	}
}

// TestDashboard_CardPayment_NotSpendingAndNetWorthUnchanged is the TX-04
// consistency check: paying a credit card from checking is a confirmed
// transfer, so it must not count as spending (the card purchase already did),
// and it must not move net worth (checking falls by what the card debt falls).
func TestDashboard_CardPayment_NotSpendingAndNetWorthUnchanged(t *testing.T) {
	svc, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	usdID := testutil.LookupUSDAssetID(t, g)

	card := &model.Account{
		UserID: userID, Name: "DashCard-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "credit_card", Currency: "USD",
	}
	if err := g.Create(card).Error; err != nil {
		t.Fatalf("seed card: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", card.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, card.ID)
	})

	feb := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	seedNetWorthTxn(t, g, userID, checkingID, usdID, model.KindOpeningBalance, feb, "1000")
	seedNetWorthTxn(t, g, userID, card.ID, usdID, model.KindOpeningBalance, feb, "-300")
	// A $50 purchase on the card in May is the only real spending.
	seedNetWorthTxn(t, g, userID, card.ID, usdID, model.KindFlow, time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC), "-50")

	payDate := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	out := &model.Transaction{UserID: userID, AccountID: checkingID, AssetID: usdID, Kind: model.KindFlow, Amount: decimal.NewFromInt(-300), TransactionDate: payDate, Source: "manual"}
	in := &model.Transaction{UserID: userID, AccountID: card.ID, AssetID: usdID, Kind: model.KindFlow, Amount: decimal.NewFromInt(300), TransactionDate: payDate, Source: "manual"}
	for _, tx := range []*model.Transaction{out, in} {
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed payment leg: %v", err)
		}
	}
	fileAsTransfer(t, g, out.ID, in.ID)

	sum, err := svc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if sum.Spending != "50" || sum.Income != "0" {
		t.Errorf("spending=%s income=%s, want 50/0 (card payment is not spending or income)", sum.Spending, sum.Income)
	}

	rows, err := svc.NetWorth(ctx, repository.PersonalBook(userID), svc.LastMonths(time.Time{}, 2)) // March, April, May
	if err != nil {
		t.Fatalf("NetWorth: %v", err)
	}
	want := []string{"700", "700", "650"} // 1000-300; unchanged; minus the $50 purchase only
	for i, w := range want {
		if rows[i].Total != w || !rows[i].Complete {
			t.Errorf("row[%d] (%s) = {%s %v}, want {%s true}", i, rows[i].Date, rows[i].Total, rows[i].Complete, w)
		}
	}
}

// TestDashboard_CategoryTrend_AveragesOnlyBookHistory (#692): the trailing
// average spans only months on or after the book's first flow row. Months
// before the user had any data are unknown, not zero spending — counting
// them turned steady spending into a ▲ spike for every new book. A quiet
// month inside the history still counts as 0, and another user's older
// rows never move this user's start.
func TestDashboard_CategoryTrend_AveragesOnlyBookHistory(t *testing.T) {
	ctx := context.Background()
	suffix := time.Now().Format("150405.000000")
	newCat := func(t *testing.T, g *gorm.DB, name string) *model.Category {
		t.Helper()
		c := &model.Category{Name: name + "-" + suffix, Slug: "bh-" + name + "-" + suffix}
		if err := g.Create(c).Error; err != nil {
			t.Fatalf("seed cat: %v", err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, c.ID) })
		return c
	}
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }
	byName := func(items []service.CategoryTrendItem) map[string]service.CategoryTrendItem {
		out := map[string]service.CategoryTrendItem{}
		for _, it := range items {
			out[it.Name] = it
		}
		return out
	}

	t.Run("book starts mid-window", func(t *testing.T) {
		svc, userID, accountID, g := newDashboardSvc(t)
		groceries := newCat(t, g, "BHGroceries")
		fresh := newCat(t, g, "BHFresh")
		// Clock is 2026-05-15; the default window is Dec 2025 … May 2026.
		// The book starts in February with a paycheck only (no spend), so
		// Feb, Mar and Apr are the earlier months in its history.
		seedChartTxn(t, g, userID, accountID, nil, day(2, 27), decimal.NewFromInt(2500), false)
		seedChartTxn(t, g, userID, accountID, &groceries.ID, day(3, 10), decimal.RequireFromString("-90.00"), false)
		seedChartTxn(t, g, userID, accountID, &groceries.ID, day(4, 10), decimal.RequireFromString("-120.00"), false)
		seedChartTxn(t, g, userID, accountID, &groceries.ID, day(5, 10), decimal.RequireFromString("-70.00"), false)
		// A category first spent in this month: history exists, no prior spend.
		seedChartTxn(t, g, userID, accountID, &fresh.ID, day(5, 11), decimal.RequireFromString("-12.34"), false)

		// Another user's January rows must not pull this book's start back.
		userB := seedTestUser(t, g)
		accB := &model.Account{UserID: userB, Name: "BHB-" + suffix, InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD"}
		if err := g.Create(accB).Error; err != nil {
			t.Fatalf("seed B account: %v", err)
		}
		t.Cleanup(func() {
			g.Unscoped().Where("account_id = ?", accB.ID).Delete(&model.Transaction{})
			g.Unscoped().Delete(&model.Account{}, accB.ID)
		})
		seedChartTxn(t, g, userB, accB.ID, &groceries.ID, day(1, 5), decimal.NewFromInt(-500), false)

		items, err := svc.CategoryTrend(ctx, repository.PersonalBook(userID), time.Time{}, 6)
		if err != nil {
			t.Fatalf("CategoryTrend: %v", err)
		}
		got := byName(items)
		g1, ok := got[groceries.Name]
		if !ok {
			t.Fatalf("groceries missing: %+v", items)
		}
		// (0 + 90 + 120) / 3 = 70 — not (90 + 120) / 5 = 42.
		if g1.TrailingAverage != "70" || g1.TrailingMonths != 3 {
			t.Errorf("groceries trailing = %s over %d months, want 70 over 3 (Feb–Apr)", g1.TrailingAverage, g1.TrailingMonths)
		}
		if g1.ThisMonth != "70" {
			t.Errorf("groceries this month = %s, want 70", g1.ThisMonth)
		}
		if len(g1.Months) != 6 {
			t.Errorf("groceries months = %d, want the full 6-month series", len(g1.Months))
		}
		f, ok := got[fresh.Name]
		if !ok {
			t.Fatalf("fresh category missing: %+v", items)
		}
		if f.TrailingAverage != "0" || f.TrailingMonths != 3 {
			t.Errorf("fresh trailing = %s over %d months, want 0 over 3 (history, no prior spend)", f.TrailingAverage, f.TrailingMonths)
		}
	})

	t.Run("book starts this month", func(t *testing.T) {
		svc, userID, accountID, g := newDashboardSvc(t)
		groceries := newCat(t, g, "BHNew")
		seedChartTxn(t, g, userID, accountID, &groceries.ID, day(5, 2), decimal.RequireFromString("-45.10"), false)

		items, err := svc.CategoryTrend(ctx, repository.PersonalBook(userID), time.Time{}, 6)
		if err != nil {
			t.Fatalf("CategoryTrend: %v", err)
		}
		if len(items) != 1 {
			t.Fatalf("got %d items, want 1: %+v", len(items), items)
		}
		if items[0].TrailingMonths != 0 || items[0].TrailingAverage != "0" {
			t.Errorf("trailing = %s over %d months, want 0 over 0 (nothing earlier to compare)", items[0].TrailingAverage, items[0].TrailingMonths)
		}
	})

	t.Run("stepped back before a later start", func(t *testing.T) {
		// Through March with history from February: one earlier month.
		svc, userID, accountID, g := newDashboardSvc(t)
		groceries := newCat(t, g, "BHStep")
		seedChartTxn(t, g, userID, accountID, &groceries.ID, day(2, 3), decimal.RequireFromString("-30.00"), false)
		seedChartTxn(t, g, userID, accountID, &groceries.ID, day(3, 3), decimal.RequireFromString("-60.00"), false)

		items, err := svc.CategoryTrend(ctx, repository.PersonalBook(userID), day(3, 20), 6)
		if err != nil {
			t.Fatalf("CategoryTrendThrough: %v", err)
		}
		if len(items) != 1 || items[0].TrailingAverage != "30" || items[0].TrailingMonths != 1 {
			t.Errorf("items = %+v, want trailing 30 over 1 month (February)", items)
		}
	})
}

// TestDashboard_CategoryTrend_PartialMonthProrated (#695): on the 3rd of a
// 30-day month, month-to-date 30 against a 300 average is on pace, not a
// 90% drop: the average is pro-rated to 300 × 3/30 = 30, exactly.
func TestDashboard_CategoryTrend_PartialMonthProrated(t *testing.T) {
	svc, userID, accountID, g := newDashboardSvc(t)
	svc.SetClock(func() time.Time { return time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC) })
	ctx := context.Background()

	suffix := time.Now().Format("150405.000000")
	cat := &model.Category{Name: "TrendPartial-" + suffix, Slug: "trend-p-" + suffix}
	if err := g.Create(cat).Error; err != nil {
		t.Fatalf("seed cat: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, cat.ID) })
	seedChartTxn(t, g, userID, accountID, &cat.ID, time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-300), false)
	seedChartTxn(t, g, userID, accountID, &cat.ID, time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-300), false)
	seedChartTxn(t, g, userID, accountID, &cat.ID, time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(-30), false)

	items, err := svc.CategoryTrend(ctx, repository.PersonalBook(userID), time.Time{}, 3)
	if err != nil {
		t.Fatalf("CategoryTrend: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d categories, want 1", len(items))
	}
	it := items[0]
	if it.ThisMonth != "30" || it.TrailingAverage != "300" {
		t.Fatalf("this/avg = %s/%s, want 30/300", it.ThisMonth, it.TrailingAverage)
	}
	if !it.PartialMonth || it.ElapsedDays != 3 || it.DaysInMonth != 30 {
		t.Errorf("partial = %v %d/%d, want true 3/30", it.PartialMonth, it.ElapsedDays, it.DaysInMonth)
	}
	if it.ExpectedByNow != "30" {
		t.Errorf("ExpectedByNow = %s, want 30 (300 × 3/30): month-to-date is on pace", it.ExpectedByNow)
	}

	// Stepping back to October (complete) keeps the full-month comparison.
	oct, err := svc.CategoryTrend(ctx, repository.PersonalBook(userID), time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), 3)
	if err != nil {
		t.Fatalf("CategoryTrendThrough: %v", err)
	}
	if len(oct) != 1 || oct[0].PartialMonth || oct[0].ExpectedByNow != oct[0].TrailingAverage {
		t.Errorf("October = %+v, want complete month with ExpectedByNow = TrailingAverage", oct)
	}
}

// Each account's change is in its own currency, at that day's prices, and is
// left out when either end is not known.
func TestDashboard_AccountChanges(t *testing.T) {
	svc, userID, checking, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	usdID := testutil.LookupUSDAssetID(t, g)
	eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")
	on := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	account := func(name string) int64 {
		a := &model.Account{UserID: userID, Name: name, InstitutionSlug: "manual", AccountType: "savings", Currency: "USD"}
		if err := g.Create(a).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			g.Unscoped().Where("account_id = ?", a.ID).Delete(&model.Transaction{})
			g.Unscoped().Delete(a)
		})
		return a.ID
	}
	seedNetWorthTxn(t, g, userID, checking, usdID, model.KindOpeningBalance, on(3, 1), "1000")
	seedNetWorthTxn(t, g, userID, checking, usdID, model.KindFlow, on(4, 15), "-100") // the day before, so not part of it
	seedNetWorthTxn(t, g, userID, checking, usdID, model.KindFlow, on(4, 16), "-40")
	seedNetWorthTxn(t, g, userID, checking, usdID, model.KindFlow, on(5, 10), "15.50")
	quiet, opened, foreign, unknown := account("Quiet"), account("Opened"), account("Foreign"), account("Unknown")
	seedNetWorthTxn(t, g, userID, quiet, usdID, model.KindOpeningBalance, on(3, 1), "70")
	seedNetWorthTxn(t, g, userID, opened, usdID, model.KindOpeningBalance, on(4, 20), "250")
	seedNetWorthTxn(t, g, userID, foreign, eurID, model.KindOpeningBalance, on(3, 1), "100")
	insertNetWorthPrice(t, g, eurID, usdID, "1.10", on(4, 10))
	insertNetWorthPrice(t, g, eurID, usdID, "1.25", on(5, 12))
	gbpID := testutil.LookupAssetID(t, g, "GBP", "fiat")
	seedNetWorthTxn(t, g, userID, unknown, gbpID, model.KindOpeningBalance, on(3, 1), "9")
	seedAllocationPosition(t, g, userID, checking, usdID, "875.50")
	seedAllocationPosition(t, g, userID, quiet, usdID, "70")
	seedAllocationPosition(t, g, userID, opened, usdID, "250")
	seedAllocationPosition(t, g, userID, foreign, eurID, "100")
	seedAllocationPosition(t, g, userID, unknown, gbpID, "9")

	rows, err := svc.AccountChanges(ctx, book, on(4, 16))
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, row := range rows {
		got[row.AccountID] = decimal.RequireFromString(row.Change).String()
	}
	if want := map[int64]string{checking: "-24.5", quiet: "0", foreign: "15"}; !maps.Equal(got, want) {
		t.Errorf("changes = %v, want %v", got, want)
	}
	// A linked card shows what has posted, so what is pending is no change yet:
	// not a new purchase, and not one that was pending on both days.
	card := account("Card")
	if err := g.Model(&model.Account{}).Where("id = ?", card).Updates(map[string]any{"account_type": "credit_card", "plaid_account_id": "card"}).Error; err != nil {
		t.Fatal(err)
	}
	seedNetWorthTxn(t, g, userID, card, usdID, model.KindOpeningBalance, on(3, 1), "-200")
	seedNetWorthTxn(t, g, userID, card, usdID, model.KindFlow, on(4, 10), "-7")
	seedNetWorthTxn(t, g, userID, card, usdID, model.KindFlow, on(5, 2), "-30")
	seedNetWorthTxn(t, g, userID, card, usdID, model.KindFlow, on(5, 14), "-55")
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND amount IN (-7, -55)", card).Update("pending", true).Error; err != nil {
		t.Fatal(err)
	}
	seedAllocationPosition(t, g, userID, card, usdID, "-292")
	if rows, err = svc.AccountChanges(ctx, book, on(4, 16)); err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(rows, func(r service.AccountChange) bool { return r.AccountID == card }); i < 0 || decimal.RequireFromString(rows[i].Change).String() != "-30" {
		t.Errorf("changes = %v, want -30 on the card", rows)
	}

	if _, err := svc.AccountChanges(ctx, book, on(5, 16)); err == nil {
		t.Error("a day that has not begun was accepted")
	}
}
