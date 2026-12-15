// Privacy and behavior coverage for the three /h/insights/* methods added in
// M10a: Allocation, NetWorthTrend, AccountSummaries. The static "no PII"
// guard and the reflection walk over return types live in aggregator_test.go;
// here we cover the three additions against the rules-of-the-road:
//
//	(a) private accounts excluded from aggregates
//	(c) in-grace members excluded from live aggregates
//
// (b) (balance_only excluded from category breakdown), (d) (no raw txn
// rows in return types) and (e) (AI cross-member leak) don't apply to
// these methods or are covered by the existing reflection check in
// TestAggregator_NoRawTransactionRows.
package household_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// seedAsset creates a non-fiat asset with the given native quote, returning
// the new asset id. Used to construct an "equity" class entry for the
// allocation test without colliding with the seeded fiat rows.
func seedAsset(t *testing.T, g *gorm.DB, symbol, kind string, quoteAssetID int64) int64 {
	t.Helper()
	a := &model.Asset{Symbol: symbol, Kind: kind, QuoteCurrencyAssetID: &quoteAssetID, Precision: 8}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed asset %s/%s: %v", symbol, kind, err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, a.ID) })
	return a.ID
}

// upsertPosition writes a (account, asset, quantity) row.
func upsertPosition(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, quantity string) {
	t.Helper()
	q, _ := decimal.NewFromString(quantity)
	p := &model.Position{UserID: userID, AccountID: accountID, AssetID: assetID, Quantity: q}
	if err := g.Create(p).Error; err != nil {
		t.Fatalf("seed position: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Position{}, p.ID) })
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

// seedHoldingTxn seeds a ledger transaction (asset + kind) so the household
// net-worth trend can fold quantity per asset over time (#282).
func seedHoldingTxn(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, kind string, date time.Time, amount string) {
	t.Helper()
	tx := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: assetID,
		Kind:            kind,
		Amount:          decimal.RequireFromString(amount),
		TransactionDate: date,
		Source:          "manual",
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed holding txn: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Transaction{}, tx.ID) })
}

// TestAggregator_Allocation rolls cash + equity into kind buckets and
// verifies private accounts are excluded.
func TestAggregator_Allocation(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	aapl := seedAsset(t, g, "AAPL-AL-"+fmt.Sprintf("%d", time.Now().UnixNano()), model.AssetKindEquity, usd)
	insertPrice(t, g, aapl, usd, "150", time.Now().Add(-time.Hour))

	ownerID := seedUser(t, g, "alloc-owner")
	hh := seedHouseholdRow(t, g, ownerID, "Allocation", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	chk := seedAccount(t, g, ownerID, "chk")
	brk := seedAccount(t, g, ownerID, "brk")
	priv := seedAccount(t, g, ownerID, "private")
	// Shared
	upsertPosition(t, g, ownerID, chk.ID, usd, "1000")
	upsertPosition(t, g, ownerID, brk.ID, aapl, "10") // 10 × 150 = 1500
	// Private — must not show up anywhere
	upsertPosition(t, g, ownerID, priv.ID, usd, "9999")

	setShare(t, g, chk.ID, hh.ID, model.VisibilityBalanceOnly)
	setShare(t, g, brk.ID, hh.ID, model.VisibilityBalanceAndTxns)

	out, err := agg.Allocation(ctx, hh.ID)
	if err != nil {
		t.Fatalf("Allocation: %v", err)
	}
	byKind := map[string]string{}
	for _, b := range out {
		byKind[b.Kind] = b.Value
	}
	if byKind[model.AssetKindFiat] != "1000" {
		t.Errorf("fiat bucket = %q, want 1000", byKind[model.AssetKindFiat])
	}
	if byKind[model.AssetKindEquity] != "1500" {
		t.Errorf("equity bucket = %q, want 1500", byKind[model.AssetKindEquity])
	}
	for _, b := range out {
		if b.Value == "9999" {
			t.Errorf("private account leaked into allocation: %+v", b)
		}
	}
}

// TestAggregator_Allocation_UnpricedAssetIncomplete covers the #282 contract on
// allocation: an asset with no available price marks its kind bucket incomplete
// (value not silently inflated by a $0), while priced kinds stay complete.
func TestAggregator_Allocation_UnpricedAssetIncomplete(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	btc := testutil.LookupAssetID(t, g, "BTC", "crypto")
	ownerID := seedUser(t, g, "alloc-incomplete")
	hh := seedHouseholdRow(t, g, ownerID, "AllocIncomplete", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	acct := seedAccount(t, g, ownerID, "mixed")
	upsertPosition(t, g, ownerID, acct.ID, usd, "1000")
	upsertPosition(t, g, ownerID, acct.ID, btc, "0.5") // no BTC price → unpriced
	setShare(t, g, acct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	out, err := agg.Allocation(ctx, hh.ID)
	if err != nil {
		t.Fatalf("Allocation: %v", err)
	}
	got := map[string]household.AssetClassAllocation{}
	for _, b := range out {
		got[b.Kind] = b
	}
	if fiat := got[model.AssetKindFiat]; fiat.Value != "1000" || !fiat.Complete {
		t.Errorf("fiat bucket = %+v, want {1000 complete}", fiat)
	}
	crypto, ok := got[model.AssetKindCrypto]
	if !ok {
		t.Fatalf("crypto bucket missing — an unpriced asset must still surface as its kind")
	}
	if crypto.Value != "0" || crypto.Complete {
		t.Errorf("crypto bucket = %+v, want {0 incomplete} (BTC unpriced, not silently valued)", crypto)
	}
}

// TestAggregator_Allocation_InGraceExcluded ensures a leaver's shared
// account stops contributing to allocation during grace.
func TestAggregator_Allocation_InGraceExcluded(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	ownerID := seedUser(t, g, "alloc-grace-owner")
	leaverID := seedUser(t, g, "alloc-grace-leaver")

	hh := seedHouseholdRow(t, g, ownerID, "AllocGrace", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)
	leftAt := time.Now().Add(-3 * 24 * time.Hour)
	addMember(t, g, hh.ID, leaverID, model.RoleContributor, &leftAt)

	ownerAcct := seedAccount(t, g, ownerID, "owner-chk")
	leaverAcct := seedAccount(t, g, leaverID, "leaver-chk")
	upsertPosition(t, g, ownerID, ownerAcct.ID, usd, "100")
	upsertPosition(t, g, leaverID, leaverAcct.ID, usd, "9999")
	setShare(t, g, ownerAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, leaverAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	out, err := agg.Allocation(ctx, hh.ID)
	if err != nil {
		t.Fatalf("Allocation: %v", err)
	}
	for _, b := range out {
		if b.Value == "9999" || b.Value == "10099" {
			t.Errorf("in-grace leaver leaked into allocation: %+v", b)
		}
	}
	// Owner's 100 fiat is what we expect.
	var fiat string
	for _, b := range out {
		if b.Kind == model.AssetKindFiat {
			fiat = b.Value
		}
	}
	if fiat != "100" {
		t.Errorf("fiat bucket = %q, want 100 (only owner)", fiat)
	}
}

// TestAggregator_AccountSummaries returns one row per shared account with
// balance + visibility, and excludes private accounts.
func TestAggregator_AccountSummaries(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	ownerID := seedUser(t, g, "summ-owner")
	hh := seedHouseholdRow(t, g, ownerID, "Summaries", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	a1 := seedAccount(t, g, ownerID, "chk")
	a2 := seedAccount(t, g, ownerID, "sav")
	priv := seedAccount(t, g, ownerID, "private")
	upsertPosition(t, g, ownerID, a1.ID, usd, "200")
	upsertPosition(t, g, ownerID, a2.ID, usd, "300")
	upsertPosition(t, g, ownerID, priv.ID, usd, "9999")

	setShare(t, g, a1.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, a2.ID, hh.ID, model.VisibilityBalanceOnly)

	out, err := agg.AccountSummaries(ctx, hh.ID)
	if err != nil {
		t.Fatalf("AccountSummaries: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("len(out) = %d, want 2 (private excluded); got %+v", len(out), out)
	}
	byID := map[int64]household.AccountSummary{}
	for _, s := range out {
		byID[s.AccountID] = s
	}
	if byID[a1.ID].Balance != "200" || byID[a1.ID].Visibility != model.VisibilityBalanceAndTxns {
		t.Errorf("a1 summary = %+v, want balance=200 visibility=balance_and_txns", byID[a1.ID])
	}
	if byID[a2.ID].Balance != "300" || byID[a2.ID].Visibility != model.VisibilityBalanceOnly {
		t.Errorf("a2 summary = %+v, want balance=300 visibility=balance_only", byID[a2.ID])
	}
	if _, leaked := byID[priv.ID]; leaked {
		t.Errorf("private account leaked into summaries")
	}
}

// TestAggregator_AccountSummaries_InGraceExcluded ensures leaver's shared
// account drops off during grace.
func TestAggregator_AccountSummaries_InGraceExcluded(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	ownerID := seedUser(t, g, "summ-grace-owner")
	leaverID := seedUser(t, g, "summ-grace-leaver")
	hh := seedHouseholdRow(t, g, ownerID, "SummGrace", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)
	leftAt := time.Now().Add(-3 * 24 * time.Hour)
	addMember(t, g, hh.ID, leaverID, model.RoleContributor, &leftAt)

	ownerAcct := seedAccount(t, g, ownerID, "owner")
	leaverAcct := seedAccount(t, g, leaverID, "leaver")
	upsertPosition(t, g, ownerID, ownerAcct.ID, usd, "10")
	upsertPosition(t, g, leaverID, leaverAcct.ID, usd, "9999")
	setShare(t, g, ownerAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, leaverAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	out, err := agg.AccountSummaries(ctx, hh.ID)
	if err != nil {
		t.Fatalf("AccountSummaries: %v", err)
	}
	if len(out) != 1 || out[0].AccountID != ownerAcct.ID {
		t.Fatalf("out = %+v, want one entry for owner only", out)
	}
}

func pendingPortfolio(t *testing.T, db *gorm.DB, userID int64) (*model.Account, *model.PlaidItem) {
	t.Helper()
	item := &model.PlaidItem{UserID: userID, PlaidItemID: fmt.Sprintf("pending-%d", userID), AccessTokenEnc: []byte("fixture"), LastSyncStatus: "error"}
	if err := db.Create(item).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(item) })
	broker := seedAccount(t, db, userID, "broker")
	if err := db.Model(broker).Updates(map[string]any{"account_type": "investment", "plaid_item_id": item.PlaidItemID, "plaid_account_id": item.PlaidItemID + "-broker"}).Error; err != nil {
		t.Fatal(err)
	}
	return broker, item
}

func TestNetWorthPendingPortfolio(t *testing.T) {
	ctx := t.Context()
	agg, db := newAggregator(t)
	user := seedUser(t, db, "investor")
	family := seedHouseholdRow(t, db, user, "family", 30)
	addMember(t, db, family.ID, user, model.RoleOwner, nil)
	cash := seedAccount(t, db, user, "cash")
	usd := cash.PrimaryQuoteAssetID
	setShare(t, db, cash.ID, family.ID, model.VisibilityBalanceOnly)
	upsertPosition(t, db, user, cash.ID, usd, "100")
	seedHoldingTxn(t, db, user, cash.ID, usd, model.KindOpeningBalance, valuation.MonthEndGrid(time.Now(), 2)[0].Add(-time.Hour), "100")
	broker, item := pendingPortfolio(t, db, user)
	val := valuation.NewService(repository.NewPositionRepository(db), repository.NewPriceRepository(db), repository.NewAssetRepository(db), repository.NewAccountRepository(db))
	dash := service.NewDashboardService(repository.NewDashboardRepository(db), repository.NewTransactionRepository(db), repository.NewUserRepository(db), val)
	check := func(personal, shared bool, total string) {
		t.Helper()
		p, err := dash.NetWorth(ctx, user, 2)
		if err != nil || len(p) != 2 || !p[0].Complete || p[0].Total != "100" || p[1].Complete != personal || p[1].Total != total {
			t.Fatalf("personal trend: %+v, %v", p, err)
		}
		h, err := agg.NetWorthTrend(ctx, family.ID, 2)
		if err != nil || len(h) != 2 || !h[0].Complete || h[0].Value != "100" || h[1].Complete != shared || h[1].Value != total {
			t.Fatalf("household trend: %+v, %v", h, err)
		}
	}
	check(false, true, "100")
	setShare(t, db, broker.ID, family.ID, model.VisibilityBalanceAndTxns)
	check(false, false, "100")
	if err := db.Model(item).Update("last_sync_status", "ok").Error; err != nil {
		t.Fatal(err)
	}
	check(false, false, "100")
	upsertPosition(t, db, user, broker.ID, usd, "0")
	check(true, true, "100")
	if err := db.Model(item).Update("last_sync_status", "error").Error; err != nil {
		t.Fatal(err)
	}
	check(true, true, "100")
	if err := db.Model(&model.Position{}).Where("account_id = ? AND asset_id = ?", broker.ID, usd).Update("quantity", "20").Error; err != nil {
		t.Fatal(err)
	}
	seedHoldingTxn(t, db, user, broker.ID, usd, model.KindOpeningBalance, time.Now().UTC(), "20")
	check(true, true, "120")
}

// TestAggregator_NetWorthTrend returns one point per day in the window
// and reflects positions × historical prices.
func TestAggregator_NetWorthTrend(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	ownerID := seedUser(t, g, "nwt-owner")
	hh := seedHouseholdRow(t, g, ownerID, "NWT", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	// Account holds 100 USD + 50 EUR from the start of the year (ledger fold,
	// constant quantity). EUR price appears mid-window and rises.
	acct := seedAccount(t, g, ownerID, "mixed")
	seedHoldingTxn(t, g, ownerID, acct.ID, usd, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "100")
	seedHoldingTxn(t, g, ownerID, acct.ID, eur, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "50")
	setShare(t, g, acct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	// No EUR price in March; 1.0 in April, 2.0 in May.
	insertPrice(t, g, eur, usd, "1.0", time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC))
	insertPrice(t, g, eur, usd, "2.0", time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC))

	// Freeze the clock so the month-end grid is deterministic.
	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })

	out, err := agg.NetWorthTrend(ctx, hh.ID, 3) // Mar, Apr, May
	if err != nil {
		t.Fatalf("NetWorthTrend: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("len(out) = %d, want 3 month-end points", len(out))
	}
	// March: EUR unpriced → incomplete, USD-only 100.
	if out[0].Value != "100" || out[0].Complete {
		t.Errorf("March point = {%s complete:%v}, want {100 false} (EUR unpriced)", out[0].Value, out[0].Complete)
	}
	// April: 100 + 50×1.0 = 150. May: 100 + 50×2.0 = 200.
	if out[1].Value != "150" || !out[1].Complete {
		t.Errorf("April point = {%s complete:%v}, want {150 true}", out[1].Value, out[1].Complete)
	}
	if out[2].Value != "200" || !out[2].Complete {
		t.Errorf("May point = {%s complete:%v}, want {200 true}", out[2].Value, out[2].Complete)
	}
}

// TestAggregator_NetWorthTrend_OpeningBalanceAnchorsDayZero (#528): the
// household trend uses the same day-0 anchor semantics as personal — an
// opening_balance written at link time counts from the account's earliest
// row, so the shared account's March point is balance-before-April-spend,
// not just the March flow.
func TestAggregator_NetWorthTrend_OpeningBalanceAnchorsDayZero(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	ownerID := seedUser(t, g, "nwt-day0-owner")
	hh := seedHouseholdRow(t, g, ownerID, "NWTDay0", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	acct := seedAccount(t, g, ownerID, "linked")
	seedHoldingTxn(t, g, ownerID, acct.ID, usd, model.KindFlow, time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC), "-400.25")
	seedHoldingTxn(t, g, ownerID, acct.ID, usd, model.KindFlow, time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC), "-799.75")
	seedHoldingTxn(t, g, ownerID, acct.ID, usd, model.KindOpeningBalance, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), "6200.00")
	setShare(t, g, acct.ID, hh.ID, model.VisibilityBalanceOnly)

	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	out, err := agg.NetWorthTrend(ctx, hh.ID, 3) // Mar, Apr, May
	if err != nil {
		t.Fatalf("NetWorthTrend: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("len(out) = %d, want 3", len(out))
	}
	want := []string{"5799.75", "5000", "5000"}
	for i, w := range want {
		if !decimal.RequireFromString(out[i].Value).Equal(decimal.RequireFromString(w)) {
			t.Errorf("point[%d] = %s, want %s", i, out[i].Value, w)
		}
	}
}

// TestAggregator_NetWorthTrend_StartsAtFirstSharedMonth (#618): the household
// trend starts at the first month-end the shared set holds anything. A private
// account's older history neither shows nor moves the start, and an empty
// shared set yields no points instead of a run of confident zeros.
func TestAggregator_NetWorthTrend_StartsAtFirstSharedMonth(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	ownerID := seedUser(t, g, "nwt-start-owner")
	hh := seedHouseholdRow(t, g, ownerID, "NWTStart", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)
	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })

	private := seedAccount(t, g, ownerID, "private-old")
	seedHoldingTxn(t, g, ownerID, private.ID, usd, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "9999")
	out, err := agg.NetWorthTrend(ctx, hh.ID, 3)
	if err != nil {
		t.Fatalf("NetWorthTrend: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("no shared accounts: got %+v, want no points", out)
	}

	shared := seedAccount(t, g, ownerID, "shared-new")
	seedHoldingTxn(t, g, ownerID, shared.ID, usd, model.KindOpeningBalance, time.Date(2026, 4, 3, 0, 0, 0, 0, time.UTC), "42.50")
	setShare(t, g, shared.ID, hh.ID, model.VisibilityBalanceOnly)
	out, err = agg.NetWorthTrend(ctx, hh.ID, 3) // Mar, Apr, May
	if err != nil {
		t.Fatalf("NetWorthTrend: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("len(out) = %d (%+v), want 2 (Apr, May)", len(out), out)
	}
	for i, p := range out {
		if p.Date.Month() != time.Month(4+i) || p.Value != "42.5" || !p.Complete {
			t.Errorf("point[%d] = {%s %s %v}, want {month %d 42.5 true}", i, p.Date, p.Value, p.Complete, 4+i)
		}
	}
}

// TestAggregator_NetWorthTrend_InGraceExcluded covers (c) on the trend.
func TestAggregator_NetWorthTrend_InGraceExcluded(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	ownerID := seedUser(t, g, "nwt-grace-owner")
	leaverID := seedUser(t, g, "nwt-grace-leaver")
	hh := seedHouseholdRow(t, g, ownerID, "NWTGrace", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)
	leftAt := time.Now().Add(-3 * 24 * time.Hour)
	addMember(t, g, hh.ID, leaverID, model.RoleContributor, &leftAt)

	ownerAcct := seedAccount(t, g, ownerID, "owner")
	leaverAcct := seedAccount(t, g, leaverID, "leaver")
	seedHoldingTxn(t, g, ownerID, ownerAcct.ID, usd, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "100")
	seedHoldingTxn(t, g, leaverID, leaverAcct.ID, usd, model.KindOpeningBalance, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "9999")
	setShare(t, g, ownerAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, leaverAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	out, err := agg.NetWorthTrend(ctx, hh.ID, 1)
	if err != nil {
		t.Fatalf("NetWorthTrend: %v", err)
	}
	for _, p := range out {
		if p.Value != "100" {
			t.Errorf("point %+v != 100 — in-grace leaver leaked", p)
		}
	}
}

// TestAggregator_NetWorthTrend_PrivateExcluded covers (a) on the historical
// series (#374): an account with no share row, or whose share was dropped,
// never contributes to any month-end point, even though its ledger has
// history in the window.
func TestAggregator_NetWorthTrend_PrivateExcluded(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	ownerID := seedUser(t, g, "nwt-priv-owner")
	hh := seedHouseholdRow(t, g, ownerID, "NWTPrivate", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	shared := seedAccount(t, g, ownerID, "shared")
	balOnly := seedAccount(t, g, ownerID, "balance-only")
	private := seedAccount(t, g, ownerID, "private")
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seedHoldingTxn(t, g, ownerID, shared.ID, usd, model.KindOpeningBalance, jan, "100")
	seedHoldingTxn(t, g, ownerID, balOnly.ID, usd, model.KindOpeningBalance, jan, "25")
	seedHoldingTxn(t, g, ownerID, private.ID, usd, model.KindOpeningBalance, jan, "9999")
	setShare(t, g, shared.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, balOnly.ID, hh.ID, model.VisibilityBalanceOnly)

	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	out, err := agg.NetWorthTrend(ctx, hh.ID, 3)
	if err != nil {
		t.Fatalf("NetWorthTrend: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("len(out) = %d, want 3", len(out))
	}
	for _, p := range out {
		if p.Value != "125" {
			t.Errorf("point %+v != 125 — private account leaked (or balance_only dropped)", p)
		}
	}
}

// TestAggregator_NetWorthTrend_ByKind: each point splits by asset kind (#374
// drill-in), the slices sum to Value, an unpriced kind is flagged incomplete
// without hiding the priced kind, and a private account's kind never appears.
func TestAggregator_NetWorthTrend_ByKind(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	usdt := seedAsset(t, g, "usdt", model.AssetKindCrypto, usd)
	eq := seedAsset(t, g, "BYK-"+fmt.Sprintf("%d", time.Now().UnixNano()), model.AssetKindEquity, usd)
	ownerID := seedUser(t, g, "nwt-kind-owner")
	hh := seedHouseholdRow(t, g, ownerID, "NWTKind", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	shared := seedAccount(t, g, ownerID, "shared")
	private := seedAccount(t, g, ownerID, "private")
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seedHoldingTxn(t, g, ownerID, shared.ID, usd, model.KindOpeningBalance, jan, "100")
	seedHoldingTxn(t, g, ownerID, shared.ID, eur, model.KindOpeningBalance, jan, "50")
	seedHoldingTxn(t, g, ownerID, shared.ID, usdt, model.KindOpeningBalance, jan, "10")
	seedHoldingTxn(t, g, ownerID, private.ID, eq, model.KindOpeningBalance, jan, "7")
	setShare(t, g, shared.ID, hh.ID, model.VisibilityBalanceAndTxns)
	insertPrice(t, g, eur, usd, "2.0", time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC))
	insertPrice(t, g, usdt, usd, "1.03", time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC))

	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	out, err := agg.NetWorthTrend(ctx, hh.ID, 3) // Mar, Apr, May
	if err != nil {
		t.Fatalf("NetWorthTrend: %v", err)
	}
	for i, p := range out {
		sum := decimal.Zero
		for _, k := range p.ByKind {
			if k.Kind == model.AssetKindEquity {
				t.Errorf("point[%d] exposes equity kind from a private account", i)
			}
			sum = sum.Add(decimal.RequireFromString(k.Value))
		}
		if !sum.Equal(decimal.RequireFromString(p.Value)) {
			t.Errorf("point[%d] by_kind sums to %s, value %s", i, sum, p.Value)
		}
	}
	if out[0].Complete || out[0].Value != "100" {
		t.Errorf("March = {%s %v}, want {100 false} (EUR unpriced)", out[0].Value, out[0].Complete)
	}
	if !out[1].Complete || out[1].Value != "210.3" || len(out[1].ByKind) != 1 || out[1].ByKind[0].Kind != "fiat" {
		t.Errorf("April = %+v, want 210.3 complete, including USDT at 1.03 in cash", out[1])
	}
}

// TestAggregator_AccountSummaries_FlagsStalePricing: an account holding an
// asset whose only price is older than the valuation stale window reports
// Complete=false; fresh-priced and primary-currency-only accounts report
// Complete=true (#339, #282 contract).
func TestAggregator_AccountSummaries_FlagsStalePricing(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	fresh := seedAsset(t, g, "FRSH-"+fmt.Sprintf("%d", time.Now().UnixNano()), model.AssetKindEquity, usd)
	stale := seedAsset(t, g, "STAL-"+fmt.Sprintf("%d", time.Now().UnixNano()), model.AssetKindEquity, usd)
	insertPrice(t, g, fresh, usd, "10", time.Now().Add(-time.Hour))
	insertPrice(t, g, stale, usd, "10", time.Now().Add(-30*24*time.Hour)) // outside DefaultStaleWindow

	ownerID := seedUser(t, g, "summ-stale-owner")
	hh := seedHouseholdRow(t, g, ownerID, "SummStale", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	cashAcct := seedAccount(t, g, ownerID, "cash-only")
	freshAcct := seedAccount(t, g, ownerID, "fresh-equity")
	staleAcct := seedAccount(t, g, ownerID, "stale-equity")
	upsertPosition(t, g, ownerID, cashAcct.ID, usd, "100")
	upsertPosition(t, g, ownerID, freshAcct.ID, fresh, "5")
	upsertPosition(t, g, ownerID, staleAcct.ID, stale, "5")
	setShare(t, g, cashAcct.ID, hh.ID, model.VisibilityBalanceOnly)
	setShare(t, g, freshAcct.ID, hh.ID, model.VisibilityBalanceOnly)
	setShare(t, g, staleAcct.ID, hh.ID, model.VisibilityBalanceOnly)

	out, err := agg.AccountSummaries(ctx, hh.ID)
	if err != nil {
		t.Fatalf("AccountSummaries: %v", err)
	}
	byID := map[int64]household.AccountSummary{}
	for _, s := range out {
		byID[s.AccountID] = s
	}
	if !byID[cashAcct.ID].Complete {
		t.Errorf("cash-only account Complete = false, want true (primary currency needs no price)")
	}
	if !byID[freshAcct.ID].Complete {
		t.Errorf("fresh-priced account Complete = false, want true")
	}
	if byID[staleAcct.ID].Complete {
		t.Errorf("stale-priced account Complete = true, want false (only price is 30d old)")
	}
}

// TestAggregator_Dashboard_NetWorthCompleteness: the household headline
// reports complete for fresh/primary-currency positions and partial when a
// shared position's only price predates the stale window (#344).
func TestAggregator_Dashboard_NetWorthCompleteness(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	ownerID := seedUser(t, g, "dash-nwc-owner")
	hh := seedHouseholdRow(t, g, ownerID, "DashNWC", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	cashAcct := seedAccount(t, g, ownerID, "cash")
	upsertPosition(t, g, ownerID, cashAcct.ID, usd, "500")
	setShare(t, g, cashAcct.ID, hh.ID, model.VisibilityBalanceOnly)

	dash, err := agg.Dashboard(ctx, hh.ID, household.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Dashboard: %v", err)
	}
	if dash.NetWorth != "500" || !dash.NetWorthComplete {
		t.Errorf("dashboard = {net_worth:%s complete:%v}, want {500 true}", dash.NetWorth, dash.NetWorthComplete)
	}

	// A stale-priced shared equity flips the headline to partial.
	stale := seedAsset(t, g, "DNWC-"+fmt.Sprintf("%d", time.Now().UnixNano()), model.AssetKindEquity, usd)
	insertPrice(t, g, stale, usd, "10", time.Now().Add(-30*24*time.Hour))
	brkAcct := seedAccount(t, g, ownerID, "brk")
	upsertPosition(t, g, ownerID, brkAcct.ID, stale, "5")
	setShare(t, g, brkAcct.ID, hh.ID, model.VisibilityBalanceOnly)

	dash, err = agg.Dashboard(ctx, hh.ID, household.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Dashboard (stale): %v", err)
	}
	if dash.NetWorthComplete {
		t.Error("net_worth_complete = true, want false (shared equity priced 30d ago)")
	}
}

// TestAggregator_Dashboard_NamesUnpricedAssets: a partial household headline
// names each asset it left out, once, with the currency it's missing a rate
// into (#601). Private accounts and in-grace members' shares contribute
// nothing; once the rate exists the asset drops off the list.
func TestAggregator_Dashboard_NamesUnpricedAssets(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	ownerID := seedUser(t, g, "dash-unp-owner")
	leaverID := seedUser(t, g, "dash-unp-leaver")
	hh := seedHouseholdRow(t, g, ownerID, "DashUnp", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)
	left := time.Now().Add(-24 * time.Hour)
	addMember(t, g, hh.ID, leaverID, model.RoleContributor, &left)

	dash, err := agg.Dashboard(ctx, hh.ID, household.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Dashboard (empty): %v", err)
	}
	if dash.NetWorthUnpriced == nil || len(dash.NetWorthUnpriced) != 0 {
		t.Errorf("complete headline unpriced = %#v, want []", dash.NetWorthUnpriced)
	}

	// A fiat with no rate, held in two shared accounts → listed once.
	fx := seedAsset(t, g, "UNPFX"+suffix[len(suffix)-6:], model.AssetKindFiat, usd)
	a1 := seedAccount(t, g, ownerID, "fx1")
	a2 := seedAccount(t, g, ownerID, "fx2")
	upsertPosition(t, g, ownerID, a1.ID, fx, "100")
	upsertPosition(t, g, ownerID, a2.ID, fx, "50")
	setShare(t, g, a1.ID, hh.ID, model.VisibilityBalanceOnly)
	setShare(t, g, a2.ID, hh.ID, model.VisibilityBalanceAndTxns)
	// Private: an unpriced equity in an unshared account.
	privAsset := seedAsset(t, g, "UNPPRIV-"+suffix, model.AssetKindEquity, usd)
	priv := seedAccount(t, g, ownerID, "priv")
	upsertPosition(t, g, ownerID, priv.ID, privAsset, "1")
	// In grace: the leaver's shared, unpriced crypto.
	graceAsset := seedAsset(t, g, "UNPGRACE-"+suffix, model.AssetKindCrypto, usd)
	graceAcct := seedAccount(t, g, leaverID, "grace")
	upsertPosition(t, g, leaverID, graceAcct.ID, graceAsset, "2")
	setShare(t, g, graceAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	dash, err = agg.Dashboard(ctx, hh.ID, household.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Dashboard (partial): %v", err)
	}
	if dash.NetWorthComplete {
		t.Fatal("net_worth_complete = true, want false")
	}
	want := household.UnpricedAsset{AssetID: fx, Symbol: "UNPFX" + suffix[len(suffix)-6:], Kind: model.AssetKindFiat, Quote: "USD", QuoteAssetID: usd}
	if len(dash.NetWorthUnpriced) != 1 || dash.NetWorthUnpriced[0] != want {
		t.Errorf("unpriced = %#v, want only %#v (private + in-grace excluded, deduped)", dash.NetWorthUnpriced, want)
	}

	// The rate is set: the headline completes and the list empties.
	insertPrice(t, g, fx, usd, "1.25", time.Now())
	dash, err = agg.Dashboard(ctx, hh.ID, household.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Dashboard (rate set): %v", err)
	}
	if !dash.NetWorthComplete || len(dash.NetWorthUnpriced) != 0 || dash.NetWorth != "187.5" {
		t.Errorf("after rate = {%s %v %v}, want {187.5 true []}", dash.NetWorth, dash.NetWorthComplete, dash.NetWorthUnpriced)
	}
}

// seedMerchantTxnH mirrors service.seedMerchantTxn for the household
// package — a transaction carrying merchant/description fields, used by
// TestAggregator_TopMerchants*.
func seedMerchantTxnH(t *testing.T, g *gorm.DB, userID, accountID int64, merchant string, when time.Time, amount string, isTransfer bool) {
	t.Helper()
	amt, _ := decimal.NewFromString(amount)
	tx := &model.Transaction{
		UserID:          userID,
		AccountID:       accountID,
		MerchantName:    &merchant,
		Amount:          amt,
		Source:          "manual",
		TransactionDate: when,
		IsTransfer:      isTransfer,
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed merchant txn: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Transaction{}, tx.ID) })
}

// TestAggregator_CategoryTrend_PrivacyAndTrailingAverage covers (a)/(b): a
// private account never contributes, a balance_only account contributes to
// nothing here (category trend needs txn-level visibility), and only the
// balance_and_txns account's spend feeds the month-over-month series —
// including the this-month vs. trailing-average comparison.
func TestAggregator_CategoryTrend_PrivacyAndTrailingAverage(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	ctxOwner := seedUser(t, g, "ctrend-owner")
	hh := seedHouseholdRow(t, g, ctxOwner, "CTrend", 30)
	addMember(t, g, hh.ID, ctxOwner, model.RoleOwner, nil)

	full := seedAccount(t, g, ctxOwner, "full")
	balOnly := seedAccount(t, g, ctxOwner, "bal-only")
	priv := seedAccount(t, g, ctxOwner, "private")
	setShare(t, g, full.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, balOnly.ID, hh.ID, model.VisibilityBalanceOnly)
	// priv: no share row at all.

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	cat := &model.Category{Name: "CTrendCat-" + suffix, Slug: "ctrend-cat-" + suffix}
	if err := g.Create(cat).Error; err != nil {
		t.Fatalf("seed category: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, cat.ID) })

	seedTxn(t, g, ctxOwner, full.ID, "-100", &cat.ID, time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC))
	seedTxn(t, g, ctxOwner, full.ID, "-100", &cat.ID, time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC))
	seedTxn(t, g, ctxOwner, full.ID, "-300", &cat.ID, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))
	// balance_only + private spend must never surface.
	seedTxn(t, g, ctxOwner, balOnly.ID, "-9999", &cat.ID, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))
	seedTxn(t, g, ctxOwner, priv.ID, "-9999", &cat.ID, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))

	items, err := agg.CategoryTrend(ctx, hh.ID, 3)
	if err != nil {
		t.Fatalf("CategoryTrend: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d categories, want 1; items=%+v", len(items), items)
	}
	if items[0].ThisMonth != "300" {
		t.Errorf("ThisMonth = %s, want 300 (balance_only/private spend must not leak)", items[0].ThisMonth)
	}
	if items[0].TrailingAverage != "100" {
		t.Errorf("TrailingAverage = %s, want 100", items[0].TrailingAverage)
	}
}

// TestAggregator_CategoryTrend_InGraceExcluded covers (c): an in-grace
// leaver's spend must not contribute to the live category trend.
func TestAggregator_CategoryTrend_InGraceExcluded(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	ownerID := seedUser(t, g, "ctrend-grace-owner")
	leaverID := seedUser(t, g, "ctrend-grace-leaver")
	hh := seedHouseholdRow(t, g, ownerID, "CTrendGrace", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)
	leftAt := time.Now().Add(-3 * 24 * time.Hour)
	addMember(t, g, hh.ID, leaverID, model.RoleContributor, &leftAt)

	ownerAcct := seedAccount(t, g, ownerID, "ctrend-owner-acct")
	leaverAcct := seedAccount(t, g, leaverID, "ctrend-leaver-acct")
	setShare(t, g, ownerAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, leaverAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	seedTxn(t, g, ownerID, ownerAcct.ID, "-10", nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))
	seedTxn(t, g, leaverID, leaverAcct.ID, "-9999", nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))

	items, err := agg.CategoryTrend(ctx, hh.ID, 1)
	if err != nil {
		t.Fatalf("CategoryTrend: %v", err)
	}
	if len(items) != 1 || items[0].ThisMonth != "10" {
		t.Errorf("items = %+v, want one category with this_month=10 (in-grace leaver excluded)", items)
	}
}

// TestAggregator_TopMerchants_PrivacyAndGrouping covers (a)/(b): private and
// balance_only spend never surface; balance_and_txns spend groups by
// merchant with count + amount.
func TestAggregator_TopMerchants_PrivacyAndGrouping(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	ownerID := seedUser(t, g, "merch-owner")
	hh := seedHouseholdRow(t, g, ownerID, "Merch", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	full := seedAccount(t, g, ownerID, "merch-full")
	balOnly := seedAccount(t, g, ownerID, "merch-bal-only")
	priv := seedAccount(t, g, ownerID, "merch-private")
	setShare(t, g, full.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, balOnly.ID, hh.ID, model.VisibilityBalanceOnly)

	when := seedWhen()
	seedMerchantTxnH(t, g, ownerID, full.ID, "COSTCO", when, "-50", false)
	seedMerchantTxnH(t, g, ownerID, full.ID, "COSTCO", when, "-25", false)
	seedMerchantTxnH(t, g, ownerID, balOnly.ID, "COSTCO", when, "-9999", false)
	seedMerchantTxnH(t, g, ownerID, priv.ID, "COSTCO", when, "-9999", false)

	items, err := agg.TopMerchants(ctx, hh.ID, time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatalf("TopMerchants: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d merchants, want 1; items=%+v", len(items), items)
	}
	if items[0].Merchant != "COSTCO" || items[0].Amount != "75" || items[0].Count != 2 {
		t.Errorf("item = %+v, want {COSTCO 75 2} (balance_only/private spend must not leak)", items[0])
	}
}

// TestAggregator_TopMerchants_NetsRefundsAndSkipsTransfers (#532):
// household top merchants agree with spend_lines — a refund nets against its
// merchant, a fully refunded merchant drops off, and a card payment filed
// under Transfer never counts as merchant spend (#814).
func TestAggregator_TopMerchants_NetsRefundsAndSkipsTransfers(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	ownerID := seedUser(t, g, "merch-refund-owner")
	hh := seedHouseholdRow(t, g, ownerID, "MerchRefund", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	checking := seedAccount(t, g, ownerID, "merch-refund-checking")
	card := seedAccount(t, g, ownerID, "merch-refund-card")
	setShare(t, g, checking.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, card.ID, hh.ID, model.VisibilityBalanceAndTxns)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	cat := &model.Category{Name: "MerchRefundCat-" + suffix, Slug: "merch-refund-cat-" + suffix}
	if err := g.Create(cat).Error; err != nil {
		t.Fatalf("seed category: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, cat.ID) })

	when := seedWhen()
	seed := func(accountID int64, merchant, amount string, catID *int64) {
		t.Helper()
		m := merchant
		tx := &model.Transaction{
			UserID: ownerID, AccountID: accountID, CategoryID: catID, MerchantName: &m,
			Amount: decimal.RequireFromString(amount), Source: "manual", TransactionDate: when,
		}
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed txn: %v", err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(&model.Transaction{}, tx.ID) })
	}
	seed(card.ID, "OUTDOORCO", "-120.00", &cat.ID)
	seed(card.ID, "OUTDOORCO", "20.00", &cat.ID) // partial refund
	seed(card.ID, "RETURNSHOP", "-30.00", &cat.ID)
	seed(card.ID, "RETURNSHOP", "30.00", &cat.ID) // fully refunded
	// Card payment filed under Transfer, excluded from spending.
	var transfer model.Category
	if err := g.Where("user_id IS NULL AND is_system AND slug = ?", "transfer").Take(&transfer).Error; err != nil {
		t.Fatalf("load Transfer: %v", err)
	}
	seed(checking.ID, "CARD PAYMENT", "-777.00", &transfer.ID)
	seed(card.ID, "CARD PAYMENT", "777.00", &transfer.ID)

	items, err := agg.TopMerchants(ctx, hh.ID, time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatalf("TopMerchants: %v", err)
	}
	if len(items) != 1 || items[0].Merchant != "OUTDOORCO" || items[0].Amount != "100" || items[0].Count != 2 {
		t.Errorf("items = %+v, want only {OUTDOORCO 100 2}", items)
	}
}

// TestAggregator_TopMerchants_InGraceExcluded covers (c) for TopMerchants.
func TestAggregator_TopMerchants_InGraceExcluded(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	ownerID := seedUser(t, g, "merch-grace-owner")
	leaverID := seedUser(t, g, "merch-grace-leaver")
	hh := seedHouseholdRow(t, g, ownerID, "MerchGrace", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)
	leftAt := time.Now().Add(-3 * 24 * time.Hour)
	addMember(t, g, hh.ID, leaverID, model.RoleContributor, &leftAt)

	ownerAcct := seedAccount(t, g, ownerID, "merch-owner-acct")
	leaverAcct := seedAccount(t, g, leaverID, "merch-leaver-acct")
	setShare(t, g, ownerAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, leaverAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	when := seedWhen()
	seedMerchantTxnH(t, g, ownerID, ownerAcct.ID, "OWNERSHOP", when, "-10", false)
	seedMerchantTxnH(t, g, leaverID, leaverAcct.ID, "LEAVERSHOP", when, "-9999", false)

	items, err := agg.TopMerchants(ctx, hh.ID, time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatalf("TopMerchants: %v", err)
	}
	if len(items) != 1 || items[0].Merchant != "OWNERSHOP" {
		t.Errorf("items = %+v, want only OWNERSHOP (in-grace leaver excluded)", items)
	}
}

// TestAggregator_CashFlow_PrivacyAndZeroFill covers (a)/(b) plus the
// zero-fill contract: a quiet month still appears, balance_only/private
// spend never surfaces.
func TestAggregator_CashFlow_PrivacyAndZeroFill(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	ownerID := seedUser(t, g, "cf-owner")
	hh := seedHouseholdRow(t, g, ownerID, "CF", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)

	full := seedAccount(t, g, ownerID, "cf-full")
	balOnly := seedAccount(t, g, ownerID, "cf-bal-only")
	setShare(t, g, full.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, balOnly.ID, hh.ID, model.VisibilityBalanceOnly)

	seedTxn(t, g, ownerID, full.ID, "500", nil, time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC))
	seedTxn(t, g, ownerID, full.ID, "-50", nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))
	seedTxn(t, g, ownerID, balOnly.ID, "-9999", nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))

	rows, err := agg.CashFlow(ctx, hh.ID, 3) // March, April, May
	if err != nil {
		t.Fatalf("CashFlow: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3", len(rows))
	}
	byMonth := map[string]household.CashFlowMonth{}
	for _, r := range rows {
		byMonth[r.Month] = r
	}
	may := byMonth["2026-05-01"]
	if may.Inflow != "500" || may.Outflow != "50" || may.Net != "450" {
		t.Errorf("May = %+v, want inflow=500 outflow=50 net=450 (balance_only spend excluded)", may)
	}
	apr := byMonth["2026-04-01"]
	if apr.Inflow != "0" || apr.Outflow != "0" {
		t.Errorf("April should be zero-padded, got %+v", apr)
	}
}

// TestAggregator_CashFlow_InGraceExcluded covers (c) for CashFlow.
func TestAggregator_CashFlow_InGraceExcluded(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	ownerID := seedUser(t, g, "cf-grace-owner")
	leaverID := seedUser(t, g, "cf-grace-leaver")
	hh := seedHouseholdRow(t, g, ownerID, "CFGrace", 30)
	addMember(t, g, hh.ID, ownerID, model.RoleOwner, nil)
	leftAt := time.Now().Add(-3 * 24 * time.Hour)
	addMember(t, g, hh.ID, leaverID, model.RoleContributor, &leftAt)

	ownerAcct := seedAccount(t, g, ownerID, "cf-owner-acct")
	leaverAcct := seedAccount(t, g, leaverID, "cf-leaver-acct")
	setShare(t, g, ownerAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, leaverAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	seedTxn(t, g, ownerID, ownerAcct.ID, "-10", nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))
	seedTxn(t, g, leaverID, leaverAcct.ID, "-9999", nil, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))

	rows, err := agg.CashFlow(ctx, hh.ID, 1)
	if err != nil {
		t.Fatalf("CashFlow: %v", err)
	}
	if len(rows) != 1 || rows[0].Outflow != "10" {
		t.Errorf("rows = %+v, want outflow=10 (in-grace leaver excluded)", rows)
	}
}

// TestAggregator_CategoryTrend_AveragesOnlySharedHistory (#692): the
// household trailing average spans only months on or after the first flow
// row across the same account set the trend reads — balance_and_txns shares
// of live members. Older rows on a private account, a balance_only account
// or an in-grace leaver's account never pull that start back (privacy), and
// a book that starts this month has nothing to compare with.
func TestAggregator_CategoryTrend_AveragesOnlySharedHistory(t *testing.T) {
	agg, g := newAggregator(t)
	ctx := context.Background()
	agg.SetClock(func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) })
	owner := seedUser(t, g, "ctrend-hist-owner")
	leaver := seedUser(t, g, "ctrend-hist-leaver")
	hh := seedHouseholdRow(t, g, owner, "CTrendHist", 30)
	addMember(t, g, hh.ID, owner, model.RoleOwner, nil)
	leftAt := time.Now().Add(-3 * 24 * time.Hour)
	addMember(t, g, hh.ID, leaver, model.RoleContributor, &leftAt)

	full := seedAccount(t, g, owner, "hist-full")
	balOnly := seedAccount(t, g, owner, "hist-bal-only")
	priv := seedAccount(t, g, owner, "hist-private")
	leaverAcct := seedAccount(t, g, leaver, "hist-leaver")
	setShare(t, g, full.ID, hh.ID, model.VisibilityBalanceAndTxns)
	setShare(t, g, balOnly.ID, hh.ID, model.VisibilityBalanceOnly)
	setShare(t, g, leaverAcct.ID, hh.ID, model.VisibilityBalanceAndTxns)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	cat := &model.Category{Name: "CTrendHist-" + suffix, Slug: "ctrend-hist-" + suffix}
	if err := g.Create(cat).Error; err != nil {
		t.Fatalf("seed category: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, cat.ID) })
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }

	// Before any shared history: none of these may move the start.
	seedTxn(t, g, owner, balOnly.ID, "-1", &cat.ID, day(1, 5))
	seedTxn(t, g, owner, priv.ID, "-1", &cat.ID, day(1, 5))
	seedTxn(t, g, leaver, leaverAcct.ID, "-1", &cat.ID, day(1, 5))

	// No shared flow rows yet in the window's earlier months → nothing to compare.
	seedTxn(t, g, owner, full.ID, "-80", &cat.ID, day(5, 3))
	items, err := agg.CategoryTrend(ctx, hh.ID, 6)
	if err != nil {
		t.Fatalf("CategoryTrend: %v", err)
	}
	if len(items) != 1 || items[0].TrailingMonths != 0 || items[0].TrailingAverage != "0" {
		t.Fatalf("items = %+v, want one category with trailing 0 over 0 months (shared history starts in May)", items)
	}

	// Shared history from March: Mar 50, Apr (quiet, counts as 0) → avg 25 over 2.
	seedTxn(t, g, owner, full.ID, "-50", &cat.ID, day(3, 9))
	items, err = agg.CategoryTrend(ctx, hh.ID, 6)
	if err != nil {
		t.Fatalf("CategoryTrend: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d categories, want 1: %+v", len(items), items)
	}
	if items[0].TrailingAverage != "25" || items[0].TrailingMonths != 2 {
		t.Errorf("trailing = %s over %d months, want 25 over 2 (Mar–Apr; private, balance_only and in-grace rows excluded)",
			items[0].TrailingAverage, items[0].TrailingMonths)
	}
	if items[0].ThisMonth != "80" {
		t.Errorf("ThisMonth = %s, want 80", items[0].ThisMonth)
	}
}
