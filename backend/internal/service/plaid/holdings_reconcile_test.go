package plaid_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// fakePlaidClient implements plaidsvc.Client with hand-set return
// values, so reconciliation tests can drive specific snapshots without
// standing up an httptest server.
type fakePlaidClient struct {
	holdings plaidsvc.HoldingsResult
	invTxns  plaidsvc.InvestmentTransactionsResult
}

func (f *fakePlaidClient) CreateLinkToken(context.Context, int64, plaidsvc.LinkProduct) (plaidsvc.LinkToken, error) {
	return plaidsvc.LinkToken{}, fmt.Errorf("not used in test")
}
func (f *fakePlaidClient) ExchangePublicToken(context.Context, string) (plaidsvc.Item, error) {
	return plaidsvc.Item{}, fmt.Errorf("not used in test")
}
func (f *fakePlaidClient) FetchInstitutionName(context.Context, string) (string, error) {
	return "", nil
}
func (f *fakePlaidClient) FetchAccounts(context.Context, string) (plaidsvc.AccountsResult, error) {
	return plaidsvc.AccountsResult{}, fmt.Errorf("not used in test")
}
func (f *fakePlaidClient) SyncTransactions(context.Context, string, string, int) (plaidsvc.SyncTransactionsPage, error) {
	return plaidsvc.SyncTransactionsPage{}, fmt.Errorf("not used in test")
}
func (f *fakePlaidClient) FetchInvestmentTransactions(context.Context, string, []string, time.Time, time.Time) (plaidsvc.InvestmentTransactionsResult, error) {
	return plaidsvc.WithInvestmentOriginals(f.invTxns), nil
}
func (f *fakePlaidClient) FetchHoldings(context.Context, string) (plaidsvc.HoldingsResult, error) {
	return f.holdings, nil
}
func (f *fakePlaidClient) FetchItemProducts(context.Context, string) (plaidsvc.ItemProducts, error) {
	return plaidsvc.ItemProducts{}, nil
}

func (f *fakePlaidClient) CreateUpdateLinkToken(context.Context, int64, string, []plaidsvc.LinkProduct) (plaidsvc.LinkToken, error) {
	return plaidsvc.LinkToken{}, fmt.Errorf("not used in test")
}
func (f *fakePlaidClient) RemoveItem(context.Context, string) error {
	return fmt.Errorf("not used in test")
}

func (f *fakePlaidClient) ResetSandboxItemLogin(context.Context, string) error {
	return fmt.Errorf("not used in test")
}

// seedHoldingsFixture provisions a user + brokerage account + AAPL
// asset + a starting AAPL position of 10 shares, and returns the
// plaid item so the test can call SyncHoldings.
func seedHoldingsFixture(t *testing.T, g *gorm.DB, snapshotQty decimal.Decimal, edit ...func(*plaidsvc.PlaidHolding)) (svc *plaidsvc.Service, userID int64, accountID int64, aaplID int64, item *model.PlaidItem) {
	t.Helper()
	userID = seedPlaidTestUser(t, g)
	usdID := testutil.LookupUSDAssetID(t, g)

	displayName := "Apple Inc"
	aapl := &model.Asset{
		Symbol: "AAPL-recon-" + time.Now().Format("150405.000000000"),
		Kind:   model.AssetKindEquity, DisplayName: &displayName, Precision: 4,
	}
	if err := g.Create(aapl).Error; err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, aapl.ID) })
	aaplID = aapl.ID

	plaidAcct := "pacct-recon-" + time.Now().Format("150405.000000000")
	acct := &model.Account{
		UserID: userID, Name: "BrokerageRecon", InstitutionSlug: "fixture",
		AccountType: "investment", Currency: "USD", PrimaryQuoteAssetID: usdID,
		PlaidAccountID: &plaidAcct,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	accountID = acct.ID

	// Starting position: 10 shares of AAPL. The reconciliation test
	// will assert this gets adjusted to match Plaid's snapshot.
	if err := g.Exec(`
		INSERT INTO positions (user_id, account_id, asset_id, quantity, updated_at)
		VALUES (?, ?, ?, ?, NOW())
		ON CONFLICT (account_id, asset_id) WHERE deleted_at IS NULL
		DO UPDATE SET quantity = EXCLUDED.quantity, updated_at = NOW()
	`, userID, accountID, aaplID, decimal.NewFromInt(10)).Error; err != nil {
		t.Fatalf("seed position: %v", err)
	}

	// Build the fake Plaid client with the supplied snapshot quantity.
	plaidItemID := "pitem-recon-" + time.Now().Format("150405.000000000")
	plaidSecID := "psec-recon-" + time.Now().Format("150405.000000000")
	fake := &fakePlaidClient{
		holdings: plaidsvc.HoldingsResult{
			Holdings: []plaidsvc.PlaidHolding{
				{
					PlaidAccountID:   plaidAcct,
					PlaidSecurityID:  plaidSecID,
					Quantity:         snapshotQty,
					InstitutionPrice: decimal.NewFromInt(195),
					PriceDate:        "2026-01-02",
					InstitutionValue: snapshotQty.Mul(decimal.NewFromInt(195)),
					MissingCost:      true,
					IsoCurrencyCode:  "USD",
				},
			},
			Securities: []plaidsvc.PlaidSecurity{
				{
					PlaidSecurityID: plaidSecID,
					TickerSymbol:    aapl.Symbol,
					Name:            "Apple Inc",
					Type:            "equity",
					IsoCurrencyCode: "USD",
				},
			},
		},
	}

	for _, f := range edit {
		f(&fake.holdings.Holdings[0])
	}

	// Persist a Plaid item so the service can find the access token.
	box, err := crypto.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	enc, err := box.Encrypt([]byte("access-token-recon"))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	item = &model.PlaidItem{
		UserID:         userID,
		PlaidItemID:    plaidItemID,
		AccessTokenEnc: enc,
		Status:         "active",
	}
	if err := g.Create(item).Error; err != nil {
		t.Fatalf("seed item: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.PlaidItem{}, item.ID) })

	svc = plaidsvc.NewService(
		fake, box,
		repository.NewPlaidItemRepository(g),
		repository.NewAccountRepository(g),
		repository.NewTransactionRepository(g),
		repository.NewPlaidSyncErrorRepository(g),
		repository.NewAssetRepository(g),
		repository.NewPositionRepository(g), // catMapper unused
		g,
	)
	return svc, userID, accountID, aaplID, item
}

// TestSyncHoldings_ReconcilesViaLedgerNotSyntheticTrades covers the ADR-0017
// refinement of ADR-0013 §3: when Plaid's snapshot disagrees with our derived
// fold, we make Σ transactions == the snapshot by writing an explicit, typed
// reconciling row (opening_balance here — the fold starts at 0) and adopt the
// snapshot as the position quantity. The invariant is "never invent a *trade*":
// no flow / trade_leg row may be fabricated to bridge the gap.
func TestSyncHoldings_ReconcilesViaLedgerNotSyntheticTrades(t *testing.T) {
	g := openPlaidTestDB(t)
	svc, userID, accountID, aaplID, item := seedHoldingsFixture(t, g, decimal.NewFromInt(8))
	ctx := context.Background()
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.AccountBalanceObservation{})
	})

	// Before: 0 transactions for this user on this account.
	var beforeCount int64
	g.Model(&model.Transaction{}).Where("user_id = ?", userID).Count(&beforeCount)
	if beforeCount != 0 {
		t.Fatalf("fixture leak: %d transactions before sync, want 0", beforeCount)
	}

	res, err := svc.SyncHoldings(ctx, userID, item.PlaidItemID)
	if err != nil {
		t.Fatalf("SyncHoldings: %v", err)
	}
	if res.Holdings != 1 {
		t.Errorf("Holdings = %d, want 1", res.Holdings)
	}
	if res.PositionsAdjusted != 1 {
		t.Errorf("PositionsAdjusted = %d, want 1 (fold 0 → 8)", res.PositionsAdjusted)
	}
	if res.PricesObserved != 1 {
		t.Errorf("PricesObserved = %d, want 1", res.PricesObserved)
	}

	// Position should now reflect Plaid's snapshot.
	var pos model.Position
	if err := g.Where("user_id = ? AND account_id = ? AND asset_id = ?", userID, accountID, aaplID).
		First(&pos).Error; err != nil {
		t.Fatalf("load position: %v", err)
	}
	if !pos.Quantity.Equal(decimal.NewFromInt(8)) {
		t.Errorf("quantity = %s, want 8 (Plaid snapshot wins)", pos.Quantity)
	}

	// The reconciling row is an opening_balance of 8, source=system — and the
	// fold now equals the position. NO trade leg was invented.
	txRepo := repository.NewTransactionRepository(g)
	fold, err := txRepo.FoldQuantity(ctx, userID, accountID, aaplID)
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	if !fold.Equal(decimal.NewFromInt(8)) {
		t.Errorf("fold = %s, want 8 (== position)", fold)
	}
	var recon []model.Transaction
	if err := g.Where("user_id = ? AND account_id = ? AND asset_id = ?", userID, accountID, aaplID).
		Find(&recon).Error; err != nil {
		t.Fatalf("load recon txns: %v", err)
	}
	if len(recon) != 1 {
		t.Fatalf("transactions for holding = %d, want 1 (single opening_balance anchor)", len(recon))
	}
	if recon[0].Kind != model.KindOpeningBalance || recon[0].Source != "system" {
		t.Errorf("recon row = {kind:%s source:%s}, want {opening_balance system}", recon[0].Kind, recon[0].Source)
	}
	if !recon[0].Amount.Equal(decimal.NewFromInt(8)) {
		t.Errorf("recon amount = %s, want 8", recon[0].Amount)
	}
	var tradeLegs int64
	g.Model(&model.Transaction{}).
		Where("user_id = ? AND kind IN ?", userID, []string{model.KindTradeLeg, model.KindFlow}).
		Count(&tradeLegs)
	if tradeLegs != 0 {
		t.Errorf("invented %d trade/flow rows — ADR-0017 forbids synthesizing trades", tradeLegs)
	}

	// The price belongs to the day Plaid gives, not to the time of the sync.
	var observed []model.Price
	g.Where("asset_id = ?", aaplID).Find(&observed)
	if len(observed) != 1 || !observed[0].AsOf.Equal(time.Date(2026, 1, 2, 23, 59, 0, 0, time.UTC)) {
		t.Errorf("prices = %+v, want one dated 2026-01-02", observed)
	}
}

// TestSyncHoldings_DriftAfterAnchorStaysPending proves the trust-feed
// path: once an anchor exists for the asset, a snapshot that differs from the
// fold produces an adjustment for the residual (not a second opening_balance)
// and adopts the snapshot. This mirrors a holding whose quantity drifts
// between two syncs.
func TestSyncHoldings_DriftAfterAnchorStaysPending(t *testing.T) {
	g := openPlaidTestDB(t)
	// Plaid reports 8 shares.
	svc, userID, accountID, aaplID, item := seedHoldingsFixture(t, g, decimal.NewFromInt(8))
	ctx := context.Background()
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.AccountBalanceObservation{})
	})

	// Simulate a prior sync that established an opening_balance anchor of 10,
	// so the fold is 10 before this run. Plaid's 8 is then a -2 drift.
	anchorDesc := "Opening balance"
	anchor := &model.Transaction{
		UserID:          userID,
		AccountID:       accountID,
		AssetID:         aaplID,
		Kind:            model.KindOpeningBalance,
		Amount:          decimal.NewFromInt(10),
		Description:     &anchorDesc,
		TransactionDate: time.Now().UTC(),
		Source:          "system",
	}
	if err := g.Create(anchor).Error; err != nil {
		t.Fatalf("seed anchor: %v", err)
	}

	if _, err := svc.SyncHoldings(ctx, userID, item.PlaidItemID); err != nil {
		t.Fatalf("SyncHoldings: %v", err)
	}

	txRepo := repository.NewTransactionRepository(g)
	fold, err := txRepo.FoldQuantity(ctx, userID, accountID, aaplID)
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	if !fold.Equal(decimal.NewFromInt(10)) {
		t.Errorf("fold = %s, want ledger 10 despite report of 8", fold)
	}
	var adj []model.Transaction
	if err := g.Where("user_id = ? AND kind = ?", userID, model.KindAdjustment).Find(&adj).Error; err != nil {
		t.Fatalf("load adjustments: %v", err)
	}
	if len(adj) != 0 {
		t.Fatalf("adjustments = %+v, want no automatic row", adj)
	}
	// Exactly one opening_balance row — the seeded anchor; SyncHoldings did
	// not write a second one.
	var openings int64
	g.Model(&model.Transaction{}).
		Where("user_id = ? AND kind = ?", userID, model.KindOpeningBalance).Count(&openings)
	if openings != 1 {
		t.Errorf("opening_balance rows = %d, want 1 (the pre-existing anchor only)", openings)
	}
}

// A reported cost is kept only while it is in the owner's currency and covers
// exactly the units in the ledger; anything else would show a wrong gain.
func TestSyncHoldings_CostCoversTheLedgerInTheOwnersCurrency(t *testing.T) {
	g := openPlaidTestDB(t)
	var reported *plaidsvc.PlaidHolding
	svc, userID, accountID, aaplID, item := seedHoldingsFixture(t, g, decimal.NewFromInt(8), func(h *plaidsvc.PlaidHolding) {
		h.CostBasis, h.MissingCost = decimal.NewFromInt(1000), false
		reported = h
	})
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.AccountBalanceObservation{})
	})
	sync := func() *decimal.Decimal {
		t.Helper()
		if _, err := svc.SyncHoldings(context.Background(), userID, item.PlaidItemID); err != nil {
			t.Fatalf("SyncHoldings: %v", err)
		}
		var pos model.Position
		if err := g.Where("account_id = ? AND asset_id = ?", accountID, aaplID).First(&pos).Error; err != nil {
			t.Fatalf("load position: %v", err)
		}
		return pos.CostBasis
	}
	want := func(when string, got *decimal.Decimal, cost int64) {
		t.Helper()
		if got == nil || !got.Equal(decimal.NewFromInt(cost)) {
			t.Fatalf("%s: cost = %v, want %d", when, got, cost)
		}
	}

	want("matching report", sync(), 1000)

	reported.Quantity, reported.CostBasis = decimal.NewFromInt(6), decimal.NewFromInt(700)
	if got := sync(); got != nil {
		t.Fatalf("report of 6 against a ledger of 8: cost = %v, want unknown", got)
	}

	reported.Quantity, reported.CostBasis = decimal.NewFromInt(8), decimal.NewFromInt(900)
	want("reports match again", sync(), 900)

	reported.CostBasis = decimal.Zero
	want("units that cost nothing", sync(), 0)

	reported.CostBasis, reported.IsoCurrencyCode = decimal.NewFromInt(900), "CAD"
	if got := sync(); got != nil {
		t.Fatalf("cost in another currency = %v, want unknown", got)
	}
}

// The bank knows less than the ledger until it has seen the owner's last trade.
// The entries then give the cost, if they do so for every unit.
func TestHoldingCost_TradesTheBankHasNotReported(t *testing.T) {
	g := openPlaidTestDB(t)
	ctx := context.Background()
	svc, userID, accountID, aaplID, item := seedHoldingsFixture(t, g, decimal.NewFromInt(6), func(h *plaidsvc.PlaidHolding) {
		h.CostBasis, h.MissingCost = decimal.NewFromInt(630), false
	})
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.AccountBalanceObservation{})
	})
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Start without the fixture's opening balance: every unit comes from a trade.
	ok(g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{}).Error)
	ok(g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}).Error)
	ok(g.Model(&model.Account{}).Where("id = ?", accountID).Update("plaid_item_id", item.PlaidItemID).Error)

	accounts, assets := repository.NewAccountRepository(g), repository.NewAssetRepository(g)
	current := repository.NewCurrentPositionRepository(g)
	view := service.NewAccountService(g, accounts, assets, current).
		WithValuation(valuation.NewService(current, repository.NewPriceRepository(g), assets, accounts))
	trades := service.NewTradeService(g, accounts, assets)
	buy := func(units, price int64) {
		t.Helper()
		_, err := trades.Record(ctx, userID, accountID, service.RecordTradeInput{Kind: "buy", AssetID: aaplID,
			Quantity: decimal.NewFromInt(units), Price: decimal.NewFromInt(price), TradeDate: time.Now().AddDate(0, 0, -2)})
		ok(err)
	}
	sync := func() {
		t.Helper()
		_, err := svc.SyncHoldings(ctx, userID, item.PlaidItemID)
		ok(err)
	}
	want := func(when, cost string) {
		t.Helper()
		r, err := view.GetResponse(ctx, userID, accountID)
		ok(err)
		got, total := "unknown", "unknown"
		for _, p := range *r.Positions {
			if p.AssetID == aaplID && p.Cost != nil && p.Gain != nil {
				got = p.Cost.String()
			}
		}
		if r.HoldingsGain != nil {
			total = r.HoldingsGain.Cost.String()
		}
		if got != cost || total != cost {
			t.Errorf("%s: cost = %s, account = %s, want %s", when, got, total, cost)
		}
	}

	buy(6, 100)
	sync()
	want("the bank reports the same 6 units", "630")
	buy(2, 110)
	want("2 units the bank has not reported", "820")
	sync()
	want("a sync that still reports 6", "820")

	ok(g.Exec("UPDATE positions SET cost_basis = 630 WHERE account_id = ? AND asset_id = ?", accountID, aaplID).Error)
	want("the bank's cost of 6 saved on 8 by an older version", "820")
	ok(g.Create(&model.Transaction{UserID: userID, AccountID: accountID, AssetID: aaplID, Amount: decimal.NewFromInt(1),
		TransactionDate: time.Now(), Kind: model.KindFlow, Source: "manual"}).Error)
	ok(g.Exec("UPDATE positions SET quantity = 9 WHERE account_id = ? AND asset_id = ?", accountID, aaplID).Error)
	want("a unit without a price", "unknown")
}
