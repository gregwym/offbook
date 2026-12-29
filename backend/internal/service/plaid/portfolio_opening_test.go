package plaid_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func portfolioSecurity(id, symbol, kind string) map[string]any {
	row := map[string]any{"security_id": id, "ticker_symbol": symbol, "type": kind, "iso_currency_code": "USD"}
	if kind == "cash" {
		row["is_cash_equivalent"] = true
	}
	return row
}

func portfolioHolding(accountID, securityID string, quantity, price, value int) map[string]any {
	return map[string]any{
		"account_id": accountID, "security_id": securityID, "quantity": quantity,
		"institution_price": price, "institution_value": value, "iso_currency_code": "USD",
	}
}

type portfolioOpeningFixture struct {
	t            *testing.T
	db           *gorm.DB
	userID       int64
	svc          *plaidsvc.Service
	prefix       string
	itemID       string
	accountID    string
	mu           sync.Mutex
	now          time.Time
	securities   []map[string]any
	holdings     []map[string]any
	transactions []map[string]any
	subtype      string
	total        any
}

func newPortfolioOpeningFixture(t *testing.T, db *gorm.DB, userID int64, prefix string, now time.Time, securities, holdings []map[string]any) *portfolioOpeningFixture {
	t.Helper()
	f := &portfolioOpeningFixture{
		t: t, db: db, userID: userID, prefix: prefix, now: now,
		itemID: prefix + "-item", accountID: prefix + "-account",
		securities: securities, holdings: holdings, transactions: []map[string]any{},
	}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		for _, table := range []string{"ingestion_jobs", "source_records", "plaid_account_links"} {
			if err := db.Exec("DELETE FROM "+table+" WHERE user_id = ?", userID).Error; err != nil {
				t.Errorf("clean %s: %v", table, err)
			}
		}
	})
	f.svc = newOpeningService(t, db, userID, f.itemID, server.URL)
	f.svc.SetClock(func() time.Time { return f.currentNow() })
	return f
}

func (f *portfolioOpeningFixture) currentNow() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *portfolioOpeningFixture) setNow(now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = now
}

func (f *portfolioOpeningFixture) setTransactions(rows ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transactions = rows
}

func (f *portfolioOpeningFixture) setHoldings(rows ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holdings = rows
}

func (f *portfolioOpeningFixture) sync(now time.Time) error {
	f.setNow(now)
	return f.svc.SyncItem(f.t.Context(), f.userID, f.itemID)
}

func (f *portfolioOpeningFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	securities := append([]map[string]any(nil), f.securities...)
	holdings := append([]map[string]any(nil), f.holdings...)
	transactions := append([]map[string]any(nil), f.transactions...)
	f.mu.Unlock()

	total := 0.0
	for _, h := range holdings {
		switch v := h["institution_value"].(type) {
		case int:
			total += float64(v)
		case float64:
			total += v
		case json.Number:
			if d, err := v.Float64(); err == nil {
				total += d
			}
		}
	}
	subtype := f.subtype
	if subtype == "" {
		subtype = "brokerage"
	}
	var balance any = total
	if f.total != nil {
		balance = f.total
	}
	account := map[string]any{
		"account_id": f.accountID, "name": "Synthetic brokerage", "type": "investment", "subtype": subtype,
		"balances": map[string]any{"current": balance, "iso_currency_code": "USD"},
	}
	item := map[string]any{
		"item_id": f.itemID, "products": []string{"investments"}, "consented_products": []string{"investments"},
		"billed_products": []string{"investments"},
	}
	out := map[string]any{"request_id": "fixture", "item": item, "accounts": []any{account}}
	toAny := func(rows []map[string]any) []any {
		out := make([]any, len(rows))
		for i := range rows {
			out[i] = rows[i]
		}
		return out
	}
	switch r.URL.Path {
	case "/item/get", "/accounts/get":
	case "/investments/holdings/get":
		out["securities"], out["holdings"] = toAny(securities), toAny(holdings)
	case "/investments/transactions/get":
		out["securities"], out["investment_transactions"], out["total_investment_transactions"] =
			toAny(securities), toAny(transactions), len(transactions)
	default:
		f.t.Errorf("unexpected Plaid request %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		f.t.Error(err)
	}
}

func openingRows(t *testing.T, db *gorm.DB, accountID int64) map[int64]model.Transaction {
	t.Helper()
	var rows []model.Transaction
	if err := db.Where("account_id = ? AND kind = ?", accountID, model.KindOpeningBalance).Order("asset_id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	out := make(map[int64]model.Transaction, len(rows))
	for _, row := range rows {
		if _, exists := out[row.AssetID]; exists {
			t.Fatalf("duplicate opening for asset %d: %+v", row.AssetID, row)
		}
		out[row.AssetID] = row
	}
	return out
}

func requireOpening(t *testing.T, openings map[int64]model.Transaction, assetID int64, day string, amount string) model.Transaction {
	t.Helper()
	row, ok := openings[assetID]
	if !ok {
		t.Fatalf("missing opening for asset %d", assetID)
	}
	if got := row.TransactionDate.Format(time.DateOnly); got != day || row.Amount.String() != amount {
		t.Fatalf("opening asset %d = %s on %s, want %s on %s", assetID, row.Amount, got, amount, day)
	}
	return row
}

func assetID(t *testing.T, db *gorm.DB, symbol string) int64 {
	t.Helper()
	var a model.Asset
	if err := db.First(&a, "symbol = ?", symbol).Error; err != nil {
		t.Fatalf("asset %s: %v", symbol, err)
	}
	return a.ID
}

func quantitiesAt(t *testing.T, db *gorm.DB, userID int64, at time.Time) map[int64]string {
	t.Helper()
	positions, err := repository.NewDashboardRepository(db).HoldingsAt(t.Context(), repository.ShownAccounts(userID), at)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]string{}
	for _, p := range positions {
		out[p.AssetID] = p.Quantity.String()
	}
	return out
}

func currentAccountBalance(t *testing.T, db *gorm.DB, userID, accountID int64) *service.AccountResponse {
	t.Helper()
	accounts := repository.NewAccountRepository(db)
	assets := repository.NewAssetRepository(db)
	positions := repository.NewCurrentPositionRepository(db)
	val := valuation.NewService(positions, repository.NewPriceRepository(db), assets, accounts)
	details := service.NewAccountService(db, accounts, assets, positions).WithValuation(val)
	resp, err := details.GetResponse(t.Context(), userID, accountID)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func reconciliationDifferences(t *testing.T, db *gorm.DB, userID, accountID int64) map[int64]decimal.Decimal {
	t.Helper()
	accounts := repository.NewAccountRepository(db)
	report, err := service.NewReconciliationService(
		repository.NewTransactionRepository(db), repository.NewBalanceObservationRepository(db), accounts, 0.3,
	).Report(t.Context(), userID, accountID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]decimal.Decimal{}
	for _, cp := range report.Checkpoints {
		if _, seen := out[cp.AssetID]; !seen {
			out[cp.AssetID] = cp.Difference
		}
	}
	return out
}

func openingChildEnv(overrides map[string]string) []string {
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := overrides[name]; !replaced {
			env = append(env, entry)
		}
	}
	for name, value := range overrides {
		env = append(env, name+"="+value)
	}
	return env
}

type openingLocalDayCase struct {
	name, tz             string
	now                  time.Time
	wantDay, activityDay string
}

var openingLocalDayCases = []openingLocalDayCase{
	{"Los Angeles evening crosses the UTC day", "America/Los_Angeles", time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC), "2026-12-13", "2026-11-10"},
	{"Los Angeles month-start dawn", "America/Los_Angeles", time.Date(2026, 7, 1, 7, 30, 0, 0, time.UTC), "2026-07-01", "2026-06-10"},
	{"Los Angeles morning", "America/Los_Angeles", time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC), "2026-12-14", "2026-11-10"},
	{"UTC", "UTC", time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC), "2026-12-14", "2026-11-10"},
	{"positive offset crosses forward", "Asia/Tokyo", time.Date(2026, 6, 30, 20, 0, 0, 0, time.UTC), "2026-07-01", "2026-06-10"},
}

func TestPortfolioOpeningLocalDay(t *testing.T) {
	if name := os.Getenv("OFFBOOK_OPENING_LOCAL_CASE"); name != "" {
		runPortfolioOpeningLocalDayCase(t, name)
		return
	}
	for _, tc := range openingLocalDayCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestPortfolioOpeningLocalDay$", "-test.v")
			cmd.Env = openingChildEnv(map[string]string{"TZ": tc.tz, "OFFBOOK_OPENING_LOCAL_CASE": tc.name})
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("timezone case %s: %v", tc.name, err)
			}
		})
	}
}

func runPortfolioOpeningLocalDayCase(t *testing.T, name string) {
	t.Helper()
	var tc openingLocalDayCase
	found := false
	for _, candidate := range openingLocalDayCases {
		if candidate.name == name {
			tc, found = candidate, true
			break
		}
	}
	if !found {
		t.Fatalf("unknown local-day case %q", name)
	}
	db := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, db)
	prefix := fmt.Sprintf("localday-%d", time.Now().UnixNano())
	secA, secB, secC, secCash := prefix+"-sec-a", prefix+"-sec-b", prefix+"-sec-c", prefix+"-cash"
	symA, symB, symC := prefix+"-A", prefix+"-B", prefix+"-C"
	securities := []map[string]any{
		portfolioSecurity(secA, symA, "equity"), portfolioSecurity(secB, symB, "equity"),
		portfolioSecurity(secC, symC, "equity"), portfolioSecurity(secCash, "USD", "cash"),
	}
	f := newPortfolioOpeningFixture(t, db, userID, prefix, tc.now, securities, []map[string]any{
		portfolioHolding(prefix+"-account", secA, 10, 10, 100),
		portfolioHolding(prefix+"-account", secB, 5, 10, 50),
		portfolioHolding(prefix+"-account", secC, 7, 10, 70),
		portfolioHolding(prefix+"-account", secCash, 100, 1, 100),
	})
	// One earlier security transfer gives A its own activity without touching cash.
	f.setTransactions(map[string]any{
		"investment_transaction_id": prefix + "-transfer", "account_id": f.accountID, "security_id": secA,
		"type": "transfer", "subtype": "transfer", "date": tc.activityDay, "quantity": 2,
		"amount": 0, "price": 10, "fees": 0, "name": "Earlier shares", "iso_currency_code": "USD",
	})
	if err := f.sync(tc.now); err != nil {
		t.Fatal(err)
	}
	var account model.Account
	if err := db.First(&account, "user_id = ? AND plaid_account_id = ?", userID, f.accountID).Error; err != nil {
		t.Fatal(err)
	}
	aID, bID, cID := assetID(t, db, symA), assetID(t, db, symB), assetID(t, db, symC)
	cashID := account.PrimaryQuoteAssetID
	openings := openingRows(t, db, account.ID)
	if len(openings) != 4 {
		t.Fatalf("openings = %+v, want four", openings)
	}
	requireOpening(t, openings, aID, tc.activityDay, "8")
	requireOpening(t, openings, bID, tc.wantDay, "5")
	requireOpening(t, openings, cID, tc.wantDay, "7")
	requireOpening(t, openings, cashID, tc.wantDay, "100")
	for _, asset := range []int64{aID, bID, cID, cashID} {
		if openings[asset].Source != "system" || openings[asset].CausedByObservationID == nil {
			t.Fatalf("opening is not an automatic report opening: %+v", openings[asset])
		}
	}

	// The report instant stays UTC; only the fallback ledger date is local.
	var observations []model.AccountBalanceObservation
	if err := db.Where("user_id = ? AND account_id = ? AND source = 'plaid'", userID, account.ID).
		Order("id ASC").Find(&observations).Error; err != nil {
		t.Fatal(err)
	}
	firstSeen := map[int64]bool{}
	for _, obs := range observations {
		if !firstSeen[obs.AssetID] {
			firstSeen[obs.AssetID] = true
			if !obs.AsOf.Equal(tc.now) {
				t.Errorf("observation for asset %d at %s, want report instant %s", obs.AssetID, obs.AsOf, tc.now)
			}
		}
	}
	if len(firstSeen) != 4 {
		t.Fatalf("first observations cover %d assets, want 4", len(firstSeen))
	}

	var transfer model.Transaction
	if err := db.First(&transfer, "user_id = ? AND "+testutil.BankID, userID, prefix+"-transfer").Error; err != nil {
		t.Fatal(err)
	}
	if transfer.Kind != model.KindFlow || transfer.AssetID != aID || transfer.Amount.String() != "2" || transfer.TransactionDate.Format(time.DateOnly) != tc.activityDay {
		t.Fatalf("earlier transfer = %+v", transfer)
	}

	localDay, err := time.Parse(time.DateOnly, tc.wantDay)
	if err != nil {
		t.Fatal(err)
	}
	sameDay := quantitiesAt(t, db, userID, localDay)
	for asset, want := range map[int64]string{aID: "10", bID: "5", cID: "7", cashID: "100"} {
		if sameDay[asset] != want {
			t.Errorf("quantity on %s for asset %d = %q, want %s", tc.wantDay, asset, sameDay[asset], want)
		}
	}
	// What had no trade was there as well since the first activity (ADR 0053),
	// and nothing is known before it.
	started, err := time.Parse(time.DateOnly, tc.activityDay)
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []time.Time{started, localDay.AddDate(0, 0, -1)} {
		if got := quantitiesAt(t, db, userID, day); !maps.Equal(got, sameDay) {
			t.Errorf("quantities on %s = %v, want %v", day.Format(time.DateOnly), got, sameDay)
		}
	}
	if got := quantitiesAt(t, db, userID, started.AddDate(0, 0, -1)); len(got) > 0 {
		t.Errorf("quantities before the first activity = %v, want none", got)
	}

	diffs := reconciliationDifferences(t, db, userID, account.ID)
	for asset := range map[int64]bool{aID: true, bID: true, cID: true, cashID: true} {
		if !diffs[asset].IsZero() {
			t.Errorf("reconciliation difference for asset %d = %s, want zero", asset, diffs[asset])
		}
	}
	view := currentAccountBalance(t, db, userID, account.ID)
	if view.Balance.String() != "320" {
		t.Fatalf("current balance = %s, want 320", view.Balance)
	}

	// Replay keeps every opening and ledger row unchanged.
	var beforeCount int64
	if err := db.Model(&model.Transaction{}).Where("user_id = ?", userID).Count(&beforeCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.sync(tc.now); err != nil {
		t.Fatal(err)
	}
	after := openingRows(t, db, account.ID)
	for asset, row := range openings {
		if after[asset].ID != row.ID || after[asset].Amount.String() != row.Amount.String() || !after[asset].TransactionDate.Equal(row.TransactionDate) {
			t.Errorf("replay changed opening asset %d: %+v -> %+v", asset, row, after[asset])
		}
	}
	var afterCount int64
	if err := db.Model(&model.Transaction{}).Where("user_id = ?", userID).Count(&afterCount).Error; err != nil {
		t.Fatal(err)
	}
	if afterCount != beforeCount {
		t.Errorf("replay changed ledger rows %d -> %d", beforeCount, afterCount)
	}

}

func TestPortfolioOpeningLateActivity(t *testing.T) {
	if os.Getenv("OFFBOOK_OPENING_LATE_CHILD") == "1" {
		runPortfolioOpeningLateActivityCases(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPortfolioOpeningLateActivity$", "-test.v")
	cmd.Env = openingChildEnv(map[string]string{"TZ": "America/Los_Angeles", "OFFBOOK_OPENING_LATE_CHILD": "1"})
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("late activity subprocess: %v", err)
	}
}

func runPortfolioOpeningLateActivityCases(t *testing.T) {
	t.Helper()
	type lateFixture struct {
		f                         *portfolioOpeningFixture
		account                   model.Account
		stock, cash               int64
		stockOpening, cashOpening int64
		stockID, cashID, day      string
	}
	build := func(t *testing.T, now time.Time, day string, initialCash int) lateFixture {
		t.Helper()
		db := openPlaidTestDB(t)
		userID := seedPlaidTestUser(t, db)
		prefix := fmt.Sprintf("late-%d", time.Now().UnixNano())
		stockSec, cashSec := prefix+"-stock", prefix+"-cash"
		stockSym := prefix + "-S"
		securities := []map[string]any{portfolioSecurity(stockSec, stockSym, "equity"), portfolioSecurity(cashSec, "USD", "cash")}
		f := newPortfolioOpeningFixture(t, db, userID, prefix, now, securities, []map[string]any{
			portfolioHolding(prefix+"-account", stockSec, 10, 10, 100),
			portfolioHolding(prefix+"-account", cashSec, initialCash, 1, initialCash),
		})
		if err := f.sync(now); err != nil {
			t.Fatal(err)
		}
		var account model.Account
		if err := db.First(&account, "user_id = ? AND plaid_account_id = ?", userID, f.accountID).Error; err != nil {
			t.Fatal(err)
		}
		stock, openings := assetID(t, db, stockSym), openingRows(t, db, account.ID)
		return lateFixture{f: f, account: account, stock: stock, cash: account.PrimaryQuoteAssetID,
			stockOpening: openings[stock].ID, cashOpening: openings[account.PrimaryQuoteAssetID].ID,
			stockID: stockSec, cashID: cashSec, day: day}
	}
	buy := func(l lateFixture, date string, qty, amount int) map[string]any {
		return map[string]any{
			"investment_transaction_id": l.f.prefix + "-buy-" + date + "-" + fmt.Sprint(qty, amount),
			"account_id":                l.f.accountID, "security_id": l.stockID, "type": "buy", "subtype": "buy",
			"date": date, "quantity": qty, "amount": amount, "price": 10, "fees": 0, "name": "Late buy", "iso_currency_code": "USD",
		}
	}
	assertExtendedOn := func(t *testing.T, l lateFixture, wantStock, wantCash, stockDay, cashDay string) {
		t.Helper()
		openings := openingRows(t, l.f.db, l.account.ID)
		requireOpening(t, openings, l.stock, stockDay, wantStock)
		requireOpening(t, openings, l.cash, cashDay, wantCash)
		if openings[l.stock].ID != l.stockOpening || openings[l.cash].ID != l.cashOpening {
			t.Fatalf("openings were replaced instead of extended: stock %d->%d cash %d->%d",
				l.stockOpening, openings[l.stock].ID, l.cashOpening, openings[l.cash].ID)
		}
		foldStock, err := repository.NewTransactionRepository(l.f.db).FoldQuantity(t.Context(), l.f.userID, l.account.ID, l.stock)
		if err != nil {
			t.Fatal(err)
		}
		foldCash, err := repository.NewTransactionRepository(l.f.db).FoldQuantity(t.Context(), l.f.userID, l.account.ID, l.cash)
		if err != nil {
			t.Fatal(err)
		}
		if foldStock.String() != "10" || foldCash.String() != "100" {
			t.Fatalf("ledger stock=%s cash=%s, want 10 and 100", foldStock, foldCash)
		}
		diffs := reconciliationDifferences(t, l.f.db, l.f.userID, l.account.ID)
		if !diffs[l.stock].IsZero() || !diffs[l.cash].IsZero() {
			t.Fatalf("reconciliation differences stock=%s cash=%s, want zero", diffs[l.stock], diffs[l.cash])
		}
		view := currentAccountBalance(t, l.f.db, l.f.userID, l.account.ID)
		if view.Balance.String() != "200" {
			t.Fatalf("current valuation = %s, want unchanged 200", view.Balance)
		}
	}
	assertExtended := func(t *testing.T, l lateFixture, wantStock, wantCash, wantDay string) {
		t.Helper()
		assertExtendedOn(t, l, wantStock, wantCash, wantDay, wantDay)
	}

	t.Run("morning and evening reports absorb the covered late buy once", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			now  time.Time
			day  string
		}{
			{"evening report", time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC), "2026-12-13"},
			{"morning report", time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC), "2026-12-14"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l := build(t, tc.now, tc.day, 100)
				requireOpening(t, openingRows(t, l.f.db, l.account.ID), l.stock, tc.day, "10")
				l.f.setTransactions(buy(l, "2026-12-01", 2, 20))
				if err := l.f.sync(tc.now); err != nil {
					t.Fatal(err)
				}
				assertExtended(t, l, "8", "120", "2026-12-01")
				var legs []model.Transaction
				if err := l.f.db.Where("user_id = ? AND account_id = ? AND kind = ?", l.f.userID, l.account.ID, model.KindTradeLeg).Order("asset_id").Find(&legs).Error; err != nil {
					t.Fatal(err)
				}
				if len(legs) != 2 {
					t.Fatalf("trade legs = %d, want 2: %+v", len(legs), legs)
				}
				// A second replay creates nothing and does not deduct again.
				if err := l.f.sync(tc.now); err != nil {
					t.Fatal(err)
				}
				assertExtended(t, l, "8", "120", "2026-12-01")
				var count int64
				if err := l.f.db.Model(&model.Transaction{}).Where("user_id = ? AND account_id = ?", l.f.userID, l.account.ID).Count(&count).Error; err != nil {
					t.Fatal(err)
				}
				if count != 4 { // two openings and two trade legs
					t.Fatalf("replay created extra rows: total %d, want 4", count)
				}
			})
		}
	})

	t.Run("a late sale of a security that is no longer held lowers the cash opening", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 100)
		goneSec, goneSym := l.f.prefix+"-gone", l.f.prefix+"-G"
		l.f.mu.Lock()
		l.f.securities = append(l.f.securities, portfolioSecurity(goneSec, goneSym, "equity"))
		l.f.mu.Unlock()
		sale := func(date string, qty, amount int) map[string]any {
			return map[string]any{
				"investment_transaction_id": l.f.prefix + "-sell-" + date, "account_id": l.f.accountID, "security_id": goneSec,
				"type": "sell", "subtype": "sell", "date": date, "quantity": -qty, "amount": -amount, "price": 10, "fees": 0,
				"name": "Late sale", "iso_currency_code": "USD",
			}
		}
		l.f.setTransactions(sale("2026-12-01", 3, 30), buy(l, "2026-12-02", 2, 20))
		for range 2 { // the second sync changes nothing
			if err := l.f.sync(now); err != nil {
				t.Fatal(err)
			}
			assertExtendedOn(t, l, "8", "90", "2026-12-02", "2026-12-01")
			gone := assetID(t, l.f.db, goneSym)
			requireOpening(t, openingRows(t, l.f.db, l.account.ID), gone, "2026-12-01", "3")
		}
		// History that arrives after that still finds the opening intact.
		l.f.setTransactions(sale("2026-12-01", 3, 30), buy(l, "2026-12-02", 2, 20), buy(l, "2026-11-20", 1, 10), sale("2026-11-10", 4, 40))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		assertExtendedOn(t, l, "7", "60", "2026-11-20", "2026-11-10")
	})

	t.Run("cancelled absorbed trade restores report positions and valuation", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 100)
		buyRow := buy(l, "2026-12-01", 2, 20)
		l.f.setTransactions(buyRow)
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		assertExtended(t, l, "8", "120", "2026-12-01")

		cancel := map[string]any{
			"investment_transaction_id": l.f.prefix + "-cancel-late-buy",
			"account_id":                l.f.accountID,
			"security_id":               l.stockID,
			"type":                      "cancel",
			"subtype":                   "cancel",
			"date":                      "2026-12-01",
			"quantity":                  0,
			"amount":                    0,
			"name":                      "Late buy cancelled",
			"iso_currency_code":         "USD",
			"cancel_transaction_id":     buyRow["investment_transaction_id"],
		}
		l.f.setTransactions(cancel)
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		openings := openingRows(t, l.f.db, l.account.ID)
		requireOpening(t, openings, l.stock, "2026-12-13", "10")
		requireOpening(t, openings, l.cash, "2026-12-13", "100")
		if openings[l.stock].ID != l.stockOpening || openings[l.cash].ID != l.cashOpening {
			t.Fatalf("cancellation replaced the openings: stock %d->%d cash %d->%d",
				l.stockOpening, openings[l.stock].ID, l.cashOpening, openings[l.cash].ID)
		}
		foldStock, err := repository.NewTransactionRepository(l.f.db).FoldQuantity(t.Context(), l.f.userID, l.account.ID, l.stock)
		if err != nil {
			t.Fatal(err)
		}
		foldCash, err := repository.NewTransactionRepository(l.f.db).FoldQuantity(t.Context(), l.f.userID, l.account.ID, l.cash)
		if err != nil {
			t.Fatal(err)
		}
		if foldStock.String() != "10" || foldCash.String() != "100" {
			t.Fatalf("after cancellation ledger stock=%s cash=%s, want 10 and 100", foldStock, foldCash)
		}
		diffs := reconciliationDifferences(t, l.f.db, l.f.userID, l.account.ID)
		if !diffs[l.stock].IsZero() || !diffs[l.cash].IsZero() {
			t.Fatalf("after cancellation reconciliation differences stock=%s cash=%s, want zero", diffs[l.stock], diffs[l.cash])
		}
		view := currentAccountBalance(t, l.f.db, l.f.userID, l.account.ID)
		if view.Balance.String() != "200" {
			t.Fatalf("after cancellation valuation = %s, want report value 200", view.Balance)
		}
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		requireOpening(t, openingRows(t, l.f.db, l.account.ID), l.stock, "2026-12-13", "10")
	})
	t.Run("batched late history deducts only newly booked rows", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 100)
		first := buy(l, "2026-12-01", 2, 20)
		l.f.setTransactions(first)
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		assertExtended(t, l, "8", "120", "2026-12-01")

		second := buy(l, "2026-11-15", 1, 10)
		l.f.setTransactions(first, second) // replaying the first row must not borrow it again
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		assertExtended(t, l, "7", "130", "2026-11-15")
		before := len(openingRows(t, l.f.db, l.account.ID))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		assertExtended(t, l, "7", "130", "2026-11-15")
		if len(openingRows(t, l.f.db, l.account.ID)) != before {
			t.Fatal("replay created another opening")
		}
	})

	t.Run("same-day trade without coverage keeps its difference", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC) // 09:00 PST, local and UTC day 12/14
		l := build(t, now, "2026-12-14", 100)
		l.f.setTransactions(buy(l, "2026-12-14", 2, 20))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		openings := openingRows(t, l.f.db, l.account.ID)
		requireOpening(t, openings, l.stock, "2026-12-14", "10")
		requireOpening(t, openings, l.cash, "2026-12-14", "100")
		diffs := reconciliationDifferences(t, l.f.db, l.f.userID, l.account.ID)
		if diffs[l.stock].String() != "-2" || diffs[l.cash].String() != "20" {
			t.Fatalf("same-day differences stock=%s cash=%s, want -2 and 20", diffs[l.stock], diffs[l.cash])
		}
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		requireOpening(t, openingRows(t, l.f.db, l.account.ID), l.stock, "2026-12-14", "10")
	})

	t.Run("same UTC day with coverage evidence extends", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-14", 100)
		openings := openingRows(t, l.f.db, l.account.ID)
		booked, err := json.Marshal(map[string]any{"booked": []map[string]any{
			{"id": openings[l.stock].ID, "opening_id": openings[l.stock].ID, "anchor": "2026-12-15T00:00:00Z"},
			{"id": openings[l.cash].ID, "opening_id": openings[l.cash].ID, "anchor": "2026-12-15T00:00:00Z"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		job := model.IngestionJob{UserID: l.f.userID, AccountID: &l.account.ID, Source: "csv", Status: "completed", Reconciliation: booked}
		if err := l.f.db.Create(&job).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.f.db.Unscoped().Where("user_id = ?", l.f.userID).Delete(&model.IngestionJob{}) })
		l.f.setTransactions(buy(l, "2026-12-14", 2, 20))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		assertExtended(t, l, "8", "120", "2026-12-14")
	})

	t.Run("same local day in the evening stays ambiguous without coverage", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC) // 12/13 20:00 PST
		l := build(t, now, "2026-12-13", 100)
		l.f.setTransactions(buy(l, "2026-12-13", 2, 20))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		openings := openingRows(t, l.f.db, l.account.ID)
		requireOpening(t, openings, l.stock, "2026-12-13", "10")
		requireOpening(t, openings, l.cash, "2026-12-13", "100")
	})

	t.Run("conflicting partial report preserves the opening", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 100)
		// Duplicate conflicting rows for the stock make the portfolio incomplete.
		l.f.setHoldings(
			portfolioHolding(l.f.accountID, l.stockID, 10, 10, 100),
			portfolioHolding(l.f.accountID, l.stockID, 6, 10, 60),
			portfolioHolding(l.f.accountID, l.cashID, 100, 1, 100),
		)
		l.f.setTransactions(buy(l, "2026-12-01", 2, 20))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		openings := openingRows(t, l.f.db, l.account.ID)
		requireOpening(t, openings, l.stock, "2026-12-13", "10")
		requireOpening(t, openings, l.cash, "2026-12-13", "100")
		diffs := reconciliationDifferences(t, l.f.db, l.f.userID, l.account.ID)
		if diffs[l.stock].IsZero() && diffs[l.cash].IsZero() {
			t.Fatal("conflicting report erased the real differences")
		}
	})

	t.Run("missing cash opening blocks both legs", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 0)
		openings := openingRows(t, l.f.db, l.account.ID)
		if _, found := openings[l.cash]; found {
			t.Fatal("exact zero first cash report should not have created an opening")
		}
		l.f.setTransactions(buy(l, "2026-12-01", 2, 20))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		openings = openingRows(t, l.f.db, l.account.ID)
		requireOpening(t, openings, l.stock, "2026-12-13", "10")
		if _, found := openings[l.cash]; found {
			t.Fatal("late activity created a new cash opening")
		}
	})

	t.Run("acknowledged opening stays fixed", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 100)
		openings := openingRows(t, l.f.db, l.account.ID)
		if err := l.f.db.Model(&model.Transaction{}).
			Where("user_id = ? AND account_id = ? AND kind = ?", l.f.userID, l.account.ID, model.KindOpeningBalance).
			Update("acknowledged_at", now).Error; err != nil {
			t.Fatal(err)
		}
		l.f.setTransactions(buy(l, "2026-12-01", 2, 20))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		after := openingRows(t, l.f.db, l.account.ID)
		requireOpening(t, after, l.stock, "2026-12-13", "10")
		requireOpening(t, after, l.cash, "2026-12-13", "100")
		if after[l.stock].ID != openings[l.stock].ID || after[l.cash].ID != openings[l.cash].ID {
			t.Fatal("acknowledged openings were replaced")
		}
	})

	t.Run("the owner's own amount and an adjustment protect the opening", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 100)
		openings := openingRows(t, l.f.db, l.account.ID)
		if err := l.f.db.Model(&model.Transaction{}).Where("id = ?", openings[l.stock].ID).Update("acknowledged_at", now).Error; err != nil {
			t.Fatal(err)
		}
		l.f.setTransactions(buy(l, "2026-12-01", 2, 20))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		requireOpening(t, openingRows(t, l.f.db, l.account.ID), l.stock, "2026-12-13", "10")

		// An adjustment entry alongside the opening also keeps the difference.
		l2 := build(t, now, "2026-12-13", 100)
		desc := "Confirmed adjustment"
		if err := l2.f.db.Create(&model.Transaction{
			UserID: l2.f.userID, AccountID: l2.account.ID, AssetID: l2.stock, Kind: model.KindAdjustment,
			Amount: decimal.Zero, Description: &desc, TransactionDate: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC), Source: "system",
		}).Error; err != nil {
			t.Fatal(err)
		}
		l2.f.setTransactions(buy(l2, "2026-12-01", 2, 20))
		if err := l2.f.sync(now); err != nil {
			t.Fatal(err)
		}
		requireOpening(t, openingRows(t, l2.f.db, l2.account.ID), l2.stock, "2026-12-13", "10")
	})

	t.Run("other user and account openings stay untouched", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 100)
		otherUser := seedPlaidTestUser(t, l.f.db)
		otherAccount := model.Account{UserID: otherUser, Name: "Other account", AccountType: "investment",
			PrimaryQuoteAssetID: l.cash, PlaidAccountID: &[]string{l.f.prefix + "-other-account"}[0],
			PlaidItemID: &[]string{l.f.prefix + "-other-item"}[0], IsActive: true}
		if err := l.f.db.Create(&otherAccount).Error; err != nil {
			t.Fatal(err)
		}
		desc := "Opening balance"
		objs := []struct {
			user, account int64
		}{{otherUser, otherAccount.ID}, {l.f.userID, 0}}
		for _, obj := range objs {
			if obj.account == 0 {
				second := model.Account{UserID: l.f.userID, Name: "Second account", AccountType: "investment",
					PrimaryQuoteAssetID: l.cash, PlaidAccountID: &[]string{l.f.prefix + "-second-account"}[0],
					PlaidItemID: &[]string{l.f.prefix + "-second-item"}[0], IsActive: true}
				if err := l.f.db.Create(&second).Error; err != nil {
					t.Fatal(err)
				}
				obj.account = second.ID
			}
			obs := model.AccountBalanceObservation{UserID: obj.user, AccountID: obj.account, AssetID: l.stock,
				ObservedQuantity: decimal.NewFromInt(10), AsOf: now, Source: "plaid"}
			if err := l.f.db.Create(&obs).Error; err != nil {
				t.Fatal(err)
			}
			if err := l.f.db.Create(&model.Transaction{UserID: obj.user, AccountID: obj.account, AssetID: l.stock,
				Kind: model.KindOpeningBalance, Amount: decimal.NewFromInt(10), Description: &desc,
				TransactionDate: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC), Source: "system",
				CausedByObservationID: &obs.ID}).Error; err != nil {
				t.Fatal(err)
			}
		}
		var other *model.Account
		for _, candidate := range []string{l.f.prefix + "-other-account", l.f.prefix + "-second-account"} {
			var row model.Account
			if err := l.f.db.First(&row, "plaid_account_id = ?", candidate).Error; err != nil {
				t.Fatal(err)
			}
			other = &row
			l.f.setTransactions(buy(l, "2026-12-01", 2, 20))
			if err := l.f.sync(now); err != nil {
				t.Fatal(err)
			}
			var openings []model.Transaction
			if err := l.f.db.Where("account_id = ? AND asset_id = ? AND kind = ?", other.ID, l.stock, model.KindOpeningBalance).Find(&openings).Error; err != nil {
				t.Fatal(err)
			}
			if len(openings) != 1 || openings[0].Amount.String() != "10" || openings[0].TransactionDate.Format(time.DateOnly) != "2026-12-13" {
				t.Fatalf("another owner/account opening changed: %+v", openings)
			}
			if candidate == l.f.prefix+"-second-account" {
				break
			}
		}
	})

	t.Run("legacy opening stays on replay and uses the same evidence for new history", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC)
		l := build(t, now, "2026-12-13", 100)
		// Simulate an older row stored at the report's UTC day without a report marker.
		if err := l.f.db.Exec("UPDATE transactions SET transaction_date = '2026-12-14' WHERE user_id = ? AND account_id = ? AND kind = 'opening_balance'", l.f.userID, l.account.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := l.f.db.Exec("UPDATE account_balance_observations SET report_kind = NULL WHERE user_id = ? AND account_id = ?", l.f.userID, l.account.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		openings := openingRows(t, l.f.db, l.account.ID)
		requireOpening(t, openings, l.stock, "2026-12-14", "10")
		requireOpening(t, openings, l.cash, "2026-12-14", "100")
		l.f.setTransactions(buy(l, "2026-12-01", 2, 20))
		if err := l.f.sync(now); err != nil {
			t.Fatal(err)
		}
		assertExtended(t, l, "8", "120", "2026-12-01")
	})
}
