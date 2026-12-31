package plaid_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

func setFixtureSecurities(f *portfolioOpeningFixture, rows ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.securities = rows
}

func fixtureSecurity(id, symbol, kind, currency, name string) map[string]any {
	return map[string]any{
		"security_id": id, "ticker_symbol": symbol, "type": kind,
		"iso_currency_code": currency, "name": name,
	}
}

type fixtureLink struct {
	Symbol        string
	SecurityName  string
	SourceAssetID int64 `gorm:"column:source_asset_id"`
	Quantity      *decimal.Decimal
}

func accountLink(t *testing.T, f *portfolioOpeningFixture, accountID int64, securityID string) fixtureLink {
	t.Helper()
	var row fixtureLink
	err := f.db.Raw(`SELECT symbol, security_name, source_asset_id, quantity
		FROM plaid_holding_links WHERE account_id = ? AND security_id = ?`, accountID, securityID).Scan(&row).Error
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func positionsFor(t *testing.T, f *portfolioOpeningFixture, accountID int64) []model.Position {
	t.Helper()
	var rows []model.Position
	if err := f.db.Where("account_id = ? AND deleted_at IS NULL", accountID).Order("asset_id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func stockPositions(t *testing.T, f *portfolioOpeningFixture, accountID, quoteID int64) []model.Position {
	t.Helper()
	var rows []model.Position
	if err := f.db.Where("account_id = ? AND deleted_at IS NULL AND asset_id <> ?", accountID, quoteID).Order("asset_id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func transactionCount(t *testing.T, f *portfolioOpeningFixture, accountID int64) int64 {
	t.Helper()
	var count int64
	if err := f.db.Model(&model.Transaction{}).Where("account_id = ?", accountID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func latestObservation(t *testing.T, f *portfolioOpeningFixture, accountID, assetID int64) model.AccountBalanceObservation {
	t.Helper()
	var row model.AccountBalanceObservation
	if err := f.db.Where("account_id = ? AND asset_id = ?", accountID, assetID).
		Order("as_of DESC, id DESC").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func observedCount(t *testing.T, f *portfolioOpeningFixture, accountID, assetID int64) int64 {
	t.Helper()
	var count int64
	if err := f.db.Model(&model.AccountBalanceObservation{}).Where("account_id = ? AND asset_id = ?", accountID, assetID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func assetCount(t *testing.T, f *portfolioOpeningFixture, symbol string) int64 {
	t.Helper()
	var count int64
	if err := f.db.Model(&model.Asset{}).Where("symbol = ?", symbol).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func assetPrices(t *testing.T, f *portfolioOpeningFixture, assetID int64) []struct {
	Currency string
	Price    decimal.Decimal
} {
	t.Helper()
	var rows []struct {
		Currency string
		Price    decimal.Decimal
	}
	if err := f.db.Raw(`SELECT q.symbol AS currency, p.price AS price
		FROM prices p JOIN assets q ON q.id = p.quote_asset_id
		WHERE p.asset_id = ? AND p.source = 'plaid' ORDER BY p.id`, assetID).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func accountFor(t *testing.T, f *portfolioOpeningFixture) model.Account {
	t.Helper()
	var account model.Account
	if err := f.db.First(&account, "user_id = ? AND plaid_account_id = ?", f.userID, f.accountID).Error; err != nil {
		t.Fatal(err)
	}
	return account
}

// Criterion 1, 2, 4 and the change back: the same Plaid security keeps its
// asset while the bank changes its ticker, currency and type. New prices stay
// on that asset in the holding row's currency.
func TestSecurityIdentity_TickerCurrencyAndTypeChangesKeepTheAsset(t *testing.T) {
	db := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("secid-%d", time.Now().UnixNano())
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	secID := prefix + "-sec"
	symA, symB := prefix+"-AAA", prefix+"-BBB"
	accountPlaidID := prefix + "-account"

	f := newPortfolioOpeningFixture(t, db, userID, prefix, now, []map[string]any{
		fixtureSecurity(secID, symA, "equity", "USD", "Alpha Name"),
	}, []map[string]any{portfolioHolding(accountPlaidID, secID, 10, 20, 200)})

	if err := f.sync(now); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	account := accountFor(t, f)
	alphaID := assetID(t, db, symA)
	if got := assetCount(t, f, symA); got != 1 {
		t.Fatalf("assets for %s = %d, want 1", symA, got)
	}
	if count := transactionCount(t, f, account.ID); count != 1 {
		t.Fatalf("transactions after first sync = %d, want one opening", count)
	}
	firstObs := latestObservation(t, f, account.ID, alphaID)
	if firstObs.Source != "plaid" || !firstObs.ObservedQuantity.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("first observation = %+v", firstObs)
	}
	link := accountLink(t, f, account.ID, secID)
	if link.SourceAssetID != alphaID || link.Symbol != symA {
		t.Fatalf("link after first sync = %+v, want asset %d", link, alphaID)
	}

	// The bank changes the ticker, security currency and name. The holding row
	// still prices it in USD.
	later := now.Add(time.Hour)
	setFixtureSecurities(f, fixtureSecurity(secID, symB, "equity", "CAD", "Beta Name"))
	f.setHoldings(portfolioHolding(accountPlaidID, secID, 10, 20, 200))
	if err := f.sync(later); err != nil {
		t.Fatalf("sync after ticker change: %v", err)
	}

	if got := assetCount(t, f, symB); got != 0 {
		t.Fatalf("assets for new ticker %s = %d, want none", symB, got)
	}
	if got := assetCount(t, f, symA); got != 1 {
		t.Fatalf("assets for original ticker %s = %d, want 1", symA, got)
	}
	positions := positionsFor(t, f, account.ID)
	if len(positions) != 1 || positions[0].AssetID != alphaID || !positions[0].Quantity.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("positions after ticker change = %+v, want one holding of %d", positions, alphaID)
	}
	if count := transactionCount(t, f, account.ID); count != 1 {
		t.Fatalf("transactions after ticker change = %d, want still one opening", count)
	}
	var adjustments int64
	if err := db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", account.ID, model.KindAdjustment).Count(&adjustments).Error; err != nil {
		t.Fatal(err)
	}
	if adjustments != 0 {
		t.Fatalf("adjustments after ticker change = %d, want 0", adjustments)
	}
	secondObs := latestObservation(t, f, account.ID, alphaID)
	if !secondObs.AsOf.Equal(later) || !secondObs.ObservedQuantity.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("latest observation = %s on %s, want 10 on %s", secondObs.ObservedQuantity, secondObs.AsOf, later)
	}
	if got := observedCount(t, f, account.ID, alphaID); got < 2 {
		t.Fatalf("observations for original asset = %d, want it to keep updating", got)
	}
	link = accountLink(t, f, account.ID, secID)
	if link.SourceAssetID != alphaID || link.Symbol != symB || link.SecurityName != "Beta Name" {
		t.Fatalf("link after ticker change = %+v, want asset %d and latest bank label", link, alphaID)
	}
	view := currentAccountBalance(t, db, userID, account.ID)
	if view.Unconfirmed {
		t.Fatalf("account shows unconfirmed after ticker change: %+v", view)
	}
	if view.HoldingsPending || view.Positions == nil || len(*view.Positions) != 1 || (*view.Positions)[0].AssetID != alphaID || (*view.Positions)[0].Symbol != symA {
		t.Fatalf("account holdings after ticker change = %+v", view.Positions)
	}
	if view.Balance.String() != "200" {
		t.Fatalf("account value after ticker change = %s, want 200", view.Balance)
	}
	var itemStatus string
	if err := db.Raw(`SELECT last_sync_status FROM plaid_items WHERE user_id = ? AND plaid_item_id = ?`, userID, f.itemID).Scan(&itemStatus).Error; err != nil {
		t.Fatal(err)
	}
	if itemStatus != "ok" {
		t.Fatalf("connection status after ticker change = %q, want ok", itemStatus)
	}
	prices := assetPrices(t, f, alphaID)
	if len(prices) == 0 {
		t.Fatal("no prices recorded for the original asset")
	}
	for _, price := range prices {
		if price.Currency != "USD" || !price.Price.Equal(decimal.NewFromInt(20)) {
			t.Fatalf("price for original asset = %s %s, want 20 USD", price.Price, price.Currency)
		}
	}

	// A changed asset type is still the same security.
	typeChange := later.Add(time.Hour)
	setFixtureSecurities(f, fixtureSecurity(secID, symB, "etf", "CAD", "Beta ETF"))
	if err := f.sync(typeChange); err != nil {
		t.Fatalf("sync after type change: %v", err)
	}
	if got := assetCount(t, f, symB); got != 0 {
		t.Fatalf("assets for %s after type change = %d, want none", symB, got)
	}
	var alpha model.Asset
	if err := db.First(&alpha, alphaID).Error; err != nil {
		t.Fatal(err)
	}
	if alpha.Symbol != symA || alpha.Kind != model.AssetKindEquity {
		t.Fatalf("original asset changed: %+v", alpha)
	}
	if positions := positionsFor(t, f, account.ID); len(positions) != 1 || positions[0].AssetID != alphaID || !positions[0].Quantity.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("positions after type change = %+v", positions)
	}
	if count := transactionCount(t, f, account.ID); count != 1 {
		t.Fatalf("transactions after type change = %d, want one opening", count)
	}

	// The ticker changes back. Still one asset, no duplicate row.
	back := typeChange.Add(time.Hour)
	setFixtureSecurities(f, fixtureSecurity(secID, symA, "equity", "USD", "Alpha Name"))
	if err := f.sync(back); err != nil {
		t.Fatalf("sync after reverting ticker: %v", err)
	}
	if got := assetCount(t, f, symA); got != 1 {
		t.Fatalf("assets for %s after reverting = %d, want 1", symA, got)
	}
	if got := assetCount(t, f, symB); got != 0 {
		t.Fatalf("assets for %s after reverting = %d, want none", symB, got)
	}
	if positions := positionsFor(t, f, account.ID); len(positions) != 1 || positions[0].AssetID != alphaID || !positions[0].Quantity.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("positions after reverting = %+v", positions)
	}
	if count := transactionCount(t, f, account.ID); count != 1 {
		t.Fatalf("transactions after reverting = %d, want one opening", count)
	}
	link = accountLink(t, f, account.ID, secID)
	if link.SourceAssetID != alphaID || link.Symbol != symA || link.SecurityName != "Alpha Name" {
		t.Fatalf("link after reverting = %+v", link)
	}
	if obs := latestObservation(t, f, account.ID, alphaID); !obs.AsOf.Equal(back) {
		t.Fatalf("latest observation after reverting = %s, want %s", obs.AsOf, back)
	}

	// Reading the history again after a ticker change keeps the same links and rows.
	setFixtureSecurities(f, fixtureSecurity(secID, symB, "equity", "CAD", "Beta Name"))
	f.setNow(back.Add(time.Hour))
	if err := f.svc.RereadHistory(t.Context(), userID, account.ID); err != nil {
		t.Fatalf("reread history: %v", err)
	}
	if got := assetCount(t, f, symB); got != 0 {
		t.Fatalf("assets for %s after history reread = %d, want none", symB, got)
	}
	if count := transactionCount(t, f, account.ID); count != 1 {
		t.Fatalf("transactions after history reread = %d, want one opening", count)
	}
	if positions := positionsFor(t, f, account.ID); len(positions) != 1 || positions[0].AssetID != alphaID {
		t.Fatalf("positions after history reread = %+v", positions)
	}
}

// A replaced connection binds to the same local account, and the security is
// still recognized by its provider ID.
func TestSecurityIdentity_ReplacedConnectionKeepsTheSecurity(t *testing.T) {
	db := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("secidrelink-%d", time.Now().UnixNano())
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	secID := prefix + "-sec"
	symA, symB := prefix+"-AAA", prefix+"-BBB"
	accountPlaidID := prefix + "-account"

	f := newPortfolioOpeningFixture(t, db, userID, prefix, now, []map[string]any{
		fixtureSecurity(secID, symA, "equity", "USD", "Alpha Name"),
	}, []map[string]any{portfolioHolding(accountPlaidID, secID, 10, 20, 200)})
	if err := f.sync(now); err != nil {
		t.Fatalf("first connection sync: %v", err)
	}
	account := accountFor(t, f)
	alphaID := assetID(t, db, symA)
	beforeTransactions := transactionCount(t, f, account.ID)

	// A new connection reports the same brokerage with the changed ticker.
	replacement := newPortfolioOpeningFixture(t, db, userID, prefix+"-new", now.Add(time.Hour), []map[string]any{
		fixtureSecurity(secID, symB, "equity", "CAD", "Beta Name"),
	}, []map[string]any{portfolioHolding(prefix+"-new-account", secID, 10, 20, 200)})
	if err := replacement.sync(now.Add(time.Hour)); err != nil {
		t.Fatalf("replacement discovery: %v", err)
	}
	review, err := replacement.svc.RelinkReview(t.Context(), userID, replacement.itemID)
	if err != nil || review == nil {
		t.Fatalf("relink review: %+v, %v", review, err)
	}
	if err := replacement.svc.ConfirmRelink(t.Context(), userID, replacement.itemID, plaidsvc.RelinkSelection{
		ReviewID: review.Account.ID, MatchID: &account.ID,
	}); err != nil {
		t.Fatalf("confirm relink: %v", err)
	}
	if err := replacement.sync(now.Add(time.Hour)); err != nil {
		t.Fatalf("replacement connection sync: %v", err)
	}
	if got := assetCount(t, f, symB); got != 0 {
		t.Fatalf("assets for %s after replacement = %d, want none", symB, got)
	}
	if got := stockPositions(t, f, account.ID, account.PrimaryQuoteAssetID); len(got) != 1 || got[0].AssetID != alphaID || !got[0].Quantity.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("positions after replacement = %+v, want one holding of 10 on %d", got, alphaID)
	}
	if count := transactionCount(t, f, account.ID); count != beforeTransactions {
		t.Fatalf("transactions after replacement = %d, want %d", count, beforeTransactions)
	}
	var dump []struct {
		AccountID, PlaidItemID, SourceAssetID int64
		SecurityID, Symbol                    string
	}
	db.Raw(`SELECT account_id, plaid_item_id, source_asset_id, security_id, symbol FROM plaid_holding_links WHERE account_id = ?`, account.ID).Scan(&dump)
	var accts []struct {
		ID, PlaidItemID int64
		PlaidAccountID  string
	}
	db.Raw(`SELECT id, COALESCE(plaid_item_id,0) AS plaid_item_id, COALESCE(plaid_account_id,'') AS plaid_account_id FROM accounts WHERE user_id = ?`, userID).Scan(&accts)
	if link := accountLink(t, f, account.ID, secID); link.SourceAssetID != alphaID || link.Symbol != symB {
		t.Fatalf("link after replacement = %+v, links=%+v accounts=%+v, want asset %d labelled %s", link, dump, accts, alphaID, symB)
	}
	if link := accountLink(t, replacement, account.ID, secID); link.SourceAssetID != alphaID {
		t.Fatalf("link read via replacement = %+v, want asset %d", link, alphaID)
	}
}

// Sync leaves an owner's manual choice over the automatic asset alone.
func TestSecurityIdentity_SyncKeepsOwnerChoice(t *testing.T) {
	db := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("secidchoice-%d", time.Now().UnixNano())
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	secID := prefix + "-sec"
	symA, symB, symChoice := prefix+"-AAA", prefix+"-BBB", prefix+"-CHOICE"
	accountPlaidID := prefix + "-account"

	f := newPortfolioOpeningFixture(t, db, userID, prefix, now, []map[string]any{
		fixtureSecurity(secID, symA, "equity", "USD", "Alpha Name"),
	}, []map[string]any{portfolioHolding(accountPlaidID, secID, 10, 20, 200)})
	if err := f.sync(now); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	account := accountFor(t, f)
	alphaID := assetID(t, db, symA)
	assets := repository.NewAssetRepository(db)
	choiceName := "Owner choice"
	choice, err := assets.EnsureBySymbolKind(t.Context(), symChoice, model.AssetKindEquity, choiceName)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE plaid_holding_links SET chosen_asset_id = ? WHERE account_id = ? AND security_id = ?`,
		choice.ID, account.ID, secID).Error; err != nil {
		t.Fatal(err)
	}

	setFixtureSecurities(f, fixtureSecurity(secID, symB, "equity", "CAD", "Beta Name"))
	f.setNow(now.Add(time.Hour))
	if err := f.sync(now.Add(time.Hour)); err != nil {
		t.Fatalf("sync after ticker change: %v", err)
	}
	if got := assetCount(t, f, symB); got != 0 {
		t.Fatalf("assets for %s = %d, want none", symB, got)
	}
	var row struct {
		SourceAssetID int64
		ChosenAssetID *int64
	}
	if err := db.Raw(`SELECT source_asset_id, chosen_asset_id FROM plaid_holding_links WHERE account_id = ? AND security_id = ?`,
		account.ID, secID).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.SourceAssetID != alphaID || row.ChosenAssetID == nil || *row.ChosenAssetID != choice.ID {
		t.Fatalf("link after sync = %+v, want source %d and chosen %d", row, alphaID, choice.ID)
	}
}

// Criterion 3: a trade reported after the ticker change is booked under the
// original asset and the report reconciles with the ledger.
func TestSecurityIdentity_TradeAfterTickerChangeStaysWithTheAsset(t *testing.T) {
	db := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("secidtrade-%d", time.Now().UnixNano())
	first := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	secID := prefix + "-sec"
	symA, symB := prefix+"-AAA", prefix+"-BBB"
	accountPlaidID := prefix + "-account"

	f := newPortfolioOpeningFixture(t, db, userID, prefix, first, []map[string]any{
		fixtureSecurity(secID, symA, "equity", "USD", "Alpha Name"),
	}, []map[string]any{portfolioHolding(accountPlaidID, secID, 10, 20, 200)})
	if err := f.sync(first); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	account := accountFor(t, f)
	alphaID := assetID(t, db, symA)

	second := first.Add(24 * time.Hour)
	setFixtureSecurities(f, fixtureSecurity(secID, symB, "equity", "CAD", "Beta Name"))
	f.setHoldings(portfolioHolding(accountPlaidID, secID, 15, 20, 300))
	f.setTransactions(
		map[string]any{
			"investment_transaction_id": prefix + "-buy",
			"account_id":                f.accountID,
			"security_id":               secID,
			"type":                      "buy",
			"subtype":                   "buy",
			"date":                      "2026-06-11",
			"quantity":                  5,
			"amount":                    100,
			"price":                     20,
			"fees":                      0,
			"name":                      "Second purchase",
			"iso_currency_code":         "USD",
		},
		cashActivity(prefix+"-div", f.accountID, secID, "dividend", "Dividend", "2026-06-11", -5),
		cashActivity(prefix+"-tax", f.accountID, secID, "tax", "Withholding tax", "2026-06-11", 1),
	)
	if err := f.sync(second); err != nil {
		t.Fatalf("sync with trade after ticker change: %v", err)
	}

	if got := assetCount(t, f, symB); got != 0 {
		t.Fatalf("assets for %s = %d, want none", symB, got)
	}
	var securityLegs []model.Transaction
	if err := db.Where("account_id = ? AND asset_id = ? AND kind = ?", account.ID, alphaID, model.KindTradeLeg).Find(&securityLegs).Error; err != nil {
		t.Fatal(err)
	}
	if len(securityLegs) != 1 || !securityLegs[0].Amount.Equal(decimal.NewFromInt(5)) {
		t.Fatalf("trade legs on original asset = %+v, want one buy of 5", securityLegs)
	}
	var otherLegs int64
	if err := db.Model(&model.Transaction{}).Where("account_id = ? AND asset_id NOT IN (?, ?) AND kind = ?",
		account.ID, alphaID, account.PrimaryQuoteAssetID, model.KindTradeLeg).Count(&otherLegs).Error; err != nil {
		t.Fatal(err)
	}
	if otherLegs != 0 {
		t.Fatalf("trade legs on another equity asset = %d, want 0", otherLegs)
	}
	var cashFlows int64
	if err := db.Model(&model.Transaction{}).
		Where("account_id = ? AND asset_id = ? AND kind = ?", account.ID, account.PrimaryQuoteAssetID, model.KindFlow).
		Count(&cashFlows).Error; err != nil {
		t.Fatal(err)
	}
	if cashFlows != 2 {
		t.Fatalf("cash rows on the account currency = %d, want the dividend and tax rows", cashFlows)
	}
	positions := stockPositions(t, f, account.ID, account.PrimaryQuoteAssetID)
	if len(positions) != 1 || positions[0].AssetID != alphaID || !positions[0].Quantity.Equal(decimal.NewFromInt(15)) {
		t.Fatalf("positions = %+v, want one holding of 15 on %d", positions, alphaID)
	}
	fold, err := repository.NewTransactionRepository(db).FoldQuantity(t.Context(), userID, account.ID, alphaID)
	if err != nil {
		t.Fatal(err)
	}
	if !fold.Equal(decimal.NewFromInt(15)) {
		t.Fatalf("ledger quantity = %s, want 15", fold)
	}
	if diff := reconciliationDifferences(t, db, userID, account.ID)[alphaID]; !diff.IsZero() {
		t.Fatalf("reconciliation difference = %s, want 0", diff)
	}
	if link := accountLink(t, f, account.ID, secID); link.SourceAssetID != alphaID || link.Symbol != symB {
		t.Fatalf("link = %+v, want asset %d labelled %s", link, alphaID, symB)
	}
	prices := assetPrices(t, f, alphaID)
	if len(prices) == 0 {
		t.Fatal("no price recorded")
	}
	if last := prices[len(prices)-1]; last.Currency != "USD" || !last.Price.Equal(decimal.NewFromInt(20)) {
		t.Fatalf("latest price = %s %s, want 20 USD", last.Price, last.Currency)
	}
}

// The holding row sets the price currency; the security is the fallback and
// USD the last one.
func TestHoldingPriceCurrencyPrefersTheHoldingRow(t *testing.T) {
	cases := []struct {
		name         string
		securityCur  string
		holdingCur   string
		wantPriceCur string
	}{
		{"holding row wins over security", "CAD", "USD", "USD"},
		{"security is the fallback", "CAD", "", "CAD"},
		{"USD is the last fallback", "", "", "USD"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openPlaidTestDB(t)
			userID := seedPlaidTestUser(t, db)
			prefix := fmt.Sprintf("pricecur-%d-%d", time.Now().UnixNano(), i)
			now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			secID := prefix + "-sec"
			symbol := prefix + "-SYM"
			accountPlaidID := prefix + "-account"
			security := map[string]any{"security_id": secID, "ticker_symbol": symbol, "type": "equity", "name": "Currency fixture"}
			if tc.securityCur != "" {
				security["iso_currency_code"] = tc.securityCur
			}
			holding := map[string]any{
				"account_id": accountPlaidID, "security_id": secID, "quantity": 10,
				"institution_price": 20, "institution_value": 200,
			}
			if tc.holdingCur != "" {
				holding["iso_currency_code"] = tc.holdingCur
			}
			f := newPortfolioOpeningFixture(t, db, userID, prefix, now, []map[string]any{security}, []map[string]any{holding})
			if err := f.sync(now); err != nil {
				t.Fatalf("sync: %v", err)
			}
			prices := assetPrices(t, f, assetID(t, db, symbol))
			if len(prices) != 1 || prices[0].Currency != tc.wantPriceCur || !prices[0].Price.Equal(decimal.NewFromInt(20)) {
				t.Fatalf("prices = %+v, want one 20 %s", prices, tc.wantPriceCur)
			}
		})
	}
}

// Criterion 5: an unseen security still resolves by symbol or is created, and
// two unseen security IDs sharing a ticker keep the existing shared-candidate
// handling.
func TestSecurityIdentity_UnseenSecuritiesUseSymbolLookup(t *testing.T) {
	db := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("secidnew-%d", time.Now().UnixNano())
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	accountPlaidID := prefix + "-account"
	existingSym, newSym, sharedSym := prefix+"-OLD", prefix+"-NEW", prefix+"-DUP"

	assets := repository.NewAssetRepository(db)
	name := "Existing fixture"
	existing, err := assets.EnsureBySymbolKind(t.Context(), existingSym, model.AssetKindEquity, name)
	if err != nil {
		t.Fatal(err)
	}

	secs := []string{prefix + "-old", prefix + "-new", prefix + "-shared-1", prefix + "-shared-2"}
	f := newPortfolioOpeningFixture(t, db, userID, prefix, now, []map[string]any{
		fixtureSecurity(secs[0], existingSym, "equity", "USD", "Existing fixture"),
		fixtureSecurity(secs[1], newSym, "equity", "USD", "New fixture"),
		fixtureSecurity(secs[2], sharedSym, "equity", "USD", "Shared one"),
		fixtureSecurity(secs[3], sharedSym, "equity", "USD", "Shared two"),
	}, []map[string]any{
		portfolioHolding(accountPlaidID, secs[0], 4, 10, 40),
		portfolioHolding(accountPlaidID, secs[1], 3, 10, 30),
		portfolioHolding(accountPlaidID, secs[2], 2, 10, 20),
		portfolioHolding(accountPlaidID, secs[3], 2, 10, 20),
	})
	if err := f.sync(now); err != nil {
		t.Fatalf("sync: %v", err)
	}
	account := accountFor(t, f)
	if got := assetCount(t, f, existingSym); got != 1 {
		t.Fatalf("assets for existing ticker = %d, want 1", got)
	}
	if link := accountLink(t, f, account.ID, secs[0]); link.SourceAssetID != existing.ID {
		t.Fatalf("link for unseen security with existing ticker = %+v, want existing asset %d", link, existing.ID)
	}
	newAssetID := assetID(t, db, newSym)
	if link := accountLink(t, f, account.ID, secs[1]); link.SourceAssetID != newAssetID {
		t.Fatalf("link for brand new security = %+v, want new asset %d", link, newAssetID)
	}
	if got := assetCount(t, f, sharedSym); got != 1 {
		t.Fatalf("assets for shared ticker = %d, want one shared asset", got)
	}
	sharedID := assetID(t, db, sharedSym)
	if link := accountLink(t, f, account.ID, secs[2]); link.SourceAssetID != sharedID {
		t.Fatalf("first shared-ticker link = %+v, want %d", link, sharedID)
	}
	if link := accountLink(t, f, account.ID, secs[3]); link.SourceAssetID != sharedID {
		t.Fatalf("second shared-ticker link = %+v, want %d", link, sharedID)
	}
	var item model.PlaidItem
	if err := db.Where("user_id = ? AND plaid_item_id = ?", userID, f.itemID).First(&item).Error; err != nil {
		t.Fatal(err)
	}
	if item.LastSyncStatus != "ok_with_errors" || item.LastSyncError == nil || !strings.Contains(*item.LastSyncError, sharedSym) {
		t.Fatalf("two different security IDs sharing a ticker should keep the review notice: status=%s error=%v", item.LastSyncStatus, item.LastSyncError)
	}
}

func cashActivity(id, accountID, securityID, subtype, name, date string, amount int) map[string]any {
	return map[string]any{
		"investment_transaction_id": id, "account_id": accountID, "security_id": securityID,
		"type": "cash", "subtype": subtype, "date": date, "quantity": 0,
		"amount": amount, "price": 0, "fees": 0, "name": name, "iso_currency_code": "USD",
	}
}

func migrationSQL(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "..", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Criterion 6 and 7: a mis-created duplicate is merged back by the same sync
// transaction shape the migration repairs, and the next sync adds nothing.
func TestSecurityIdentity_MigrationStateReconcilesOnNextSync(t *testing.T) {
	db := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("secrepair-%d", time.Now().UnixNano())
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	secID := prefix + "-sec"
	origSym, wrongSym := prefix+"-ORIG", prefix+"-MIS"
	accountPlaidID := prefix + "-account"

	f := newPortfolioOpeningFixture(t, db, userID, prefix, now, []map[string]any{
		fixtureSecurity(secID, origSym, "equity", "USD", "Original Name"),
	}, []map[string]any{portfolioHolding(accountPlaidID, secID, 10, 20, 200)})
	if err := f.sync(now); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	account := accountFor(t, f)
	origID := assetID(t, db, origSym)

	// A later Plaid buy gives the original asset a booked investment original
	// carrying the security ID.
	bought := now.Add(time.Hour)
	f.setTransactions(
		map[string]any{
			"investment_transaction_id": prefix + "-buy",
			"account_id":                f.accountID, "security_id": secID,
			"type": "buy", "subtype": "buy", "date": "2026-06-01", "quantity": 1, "amount": 20,
			"price": 20, "fees": 0, "name": "Later buy", "iso_currency_code": "USD",
		},
		cashActivity(prefix+"-div", f.accountID, secID, "dividend", "Dividend", "2026-06-01", -5),
		cashActivity(prefix+"-tax", f.accountID, secID, "tax", "Withholding tax", "2026-06-01", 1),
	)
	f.setHoldings(portfolioHolding(accountPlaidID, secID, 11, 20, 220))
	if err := f.sync(bought); err != nil {
		t.Fatalf("second sync: %v", err)
	}

	// Recreate what the old resolver left behind: a second asset holding only
	// an automatic opening and Plaid observations for the same security.
	if err := db.Exec(`INSERT INTO assets (symbol, kind, display_name) VALUES (?, 'equity', 'Miscreated')`, wrongSym).Error; err != nil {
		t.Fatal(err)
	}
	wrongID := assetID(t, db, wrongSym)
	var obs model.AccountBalanceObservation
	if err := db.Raw(`INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
		VALUES (?, ?, ?, 11, ?, 'plaid') RETURNING id`, userID, account.ID, wrongID, bought.Add(2*time.Hour)).Scan(&obs).Error; err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if err := db.Exec(`INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
			VALUES (?, ?, ?, 11, ?, 'plaid')`, userID, account.ID, wrongID, bought.Add(time.Duration(2+i)*time.Hour)).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec(`INSERT INTO transactions (user_id, account_id, asset_id, kind, source, amount, transaction_date, caused_by_observation_id)
		VALUES (?, ?, ?, 'opening_balance', 'system', 11, '2026-06-02', ?)`, userID, account.ID, wrongID, obs.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO positions (user_id, account_id, asset_id, quantity) VALUES (?, ?, ?, 11)`, userID, account.ID, wrongID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE plaid_holding_links SET source_asset_id = ?, symbol = ? WHERE account_id = ? AND security_id = ?`,
		wrongID, wrongSym, account.ID, secID).Error; err != nil {
		t.Fatal(err)
	}

	cashRows := func() int64 {
		t.Helper()
		var count int64
		if err := db.Model(&model.Transaction{}).
			Where("account_id = ? AND asset_id = ? AND kind = ?", account.ID, account.PrimaryQuoteAssetID, model.KindFlow).
			Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		return count
	}
	if got := cashRows(); got != 2 {
		t.Fatalf("cash rows before migration = %d, want the dividend and tax rows", got)
	}
	beforeO := quantitiesAt(t, db, userID, bought)
	beforeOrigTransactions := transactionCount(t, f, account.ID)
	beforeObs := observedCount(t, f, account.ID, origID)

	if err := db.Exec(migrationSQL(t, "000107_security_identity.up.sql")).Error; err != nil {
		t.Fatalf("apply migration 000107: %v", err)
	}
	if link := accountLink(t, f, account.ID, secID); link.SourceAssetID != origID {
		t.Fatalf("link after migration = %+v, want original asset %d", link, origID)
	}
	if got := assetCount(t, f, wrongSym); got != 1 {
		t.Fatalf("asset row for mis-created asset = %d, want kept", got)
	}
	if got := stockPositions(t, f, account.ID, account.PrimaryQuoteAssetID); len(got) != 1 || got[0].AssetID != origID {
		t.Fatalf("positions after migration = %+v, want only %d", got, origID)
	}
	if count := transactionCount(t, f, account.ID); count != beforeOrigTransactions-1 {
		t.Fatalf("transactions after migration = %d, want %d", count, beforeOrigTransactions-1)
	}
	if got := observedCount(t, f, account.ID, wrongID); got != 0 {
		t.Fatalf("observations on mis-created asset after migration = %d, want 0", got)
	}
	if got := observedCount(t, f, account.ID, origID); got != beforeObs {
		t.Fatalf("observations on original asset = %d, want %d", got, beforeObs)
	}
	if got := cashRows(); got != 2 {
		t.Fatalf("cash rows after migration = %d, want the dividend and tax rows unchanged", got)
	}
	afterO := quantitiesAt(t, db, userID, bought)
	if got := afterO[origID]; got != beforeO[origID] {
		t.Fatalf("original quantity on report day = %q, want %q", got, beforeO[origID])
	}
	if got := afterO[wrongID]; got != "" {
		t.Fatalf("mis-created asset still appears in history: %q", got)
	}

	// Reapplying the migration changes nothing.
	var txBefore, obsBefore, posBefore, linksBefore int64
	for _, q := range []struct {
		table string
		dst   *int64
	}{
		{"transactions", &txBefore}, {"account_balance_observations", &obsBefore}, {"positions", &posBefore}, {"plaid_holding_links", &linksBefore},
	} {
		if err := db.Table(q.table).Where("account_id = ?", account.ID).Count(q.dst).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec(migrationSQL(t, "000107_security_identity.up.sql")).Error; err != nil {
		t.Fatalf("rerun migration 000107: %v", err)
	}
	for _, q := range []struct {
		table string
		was   int64
	}{
		{"transactions", txBefore}, {"account_balance_observations", obsBefore}, {"positions", posBefore}, {"plaid_holding_links", linksBefore},
	} {
		var nowCount int64
		if err := db.Table(q.table).Where("account_id = ?", account.ID).Count(&nowCount).Error; err != nil {
			t.Fatal(err)
		}
		if nowCount != q.was {
			t.Fatalf("%s count after rerun = %d, want %d", q.table, nowCount, q.was)
		}
	}

	// The next sync after the migration books nothing new and reconciles.
	next := bought.Add(24 * time.Hour)
	f.setTransactions()
	f.setHoldings(portfolioHolding(accountPlaidID, secID, 11, 20, 220))
	if err := f.sync(next); err != nil {
		t.Fatalf("sync after migration: %v", err)
	}
	if count := transactionCount(t, f, account.ID); count != txBefore {
		t.Fatalf("transactions after next sync = %d, want %d", count, txBefore)
	}
	if got := stockPositions(t, f, account.ID, account.PrimaryQuoteAssetID); len(got) != 1 || got[0].AssetID != origID || !got[0].Quantity.Equal(decimal.NewFromInt(11)) {
		t.Fatalf("positions after next sync = %+v, want one holding of 11 on %d", got, origID)
	}
	if diff := reconciliationDifferences(t, db, userID, account.ID)[origID]; !diff.IsZero() {
		t.Fatalf("reconciliation difference after next sync = %s, want 0", diff)
	}
	if link := accountLink(t, f, account.ID, secID); link.SourceAssetID != origID {
		t.Fatalf("link after next sync = %+v, want %d", link, origID)
	}
}
