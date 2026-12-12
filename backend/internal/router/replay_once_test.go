package router_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

func TestReplayOnce(t *testing.T) {
	db := openTestDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hash, err := auth.HashPassword("fixture-transfer-pass")
	check(err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	prefix := fmt.Sprintf("replay-%d", now.UnixNano())
	user := model.User{Email: prefix + "@example.test", PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
	check(db.Create(&user).Error)
	t.Cleanup(func() {
		for _, row := range []any{&model.Session{}, &model.PlaidItem{}, &model.Transaction{}, &model.AccountBalanceObservation{}, &model.Position{}, &model.Account{}} {
			check(db.Unscoped().Where("user_id=?", user.ID).Delete(row).Error)
		}
		check(db.Unscoped().Delete(&user).Error)
	})
	assets := repository.NewAssetRepository(db)
	usd, err := assets.GetBySymbolKind(t.Context(), "USD", model.AssetKindFiat)
	check(err)
	var coins []*model.Asset
	for _, sym := range []string{"BTC", "ETH", "SOL"} {
		asset, err := assets.EnsureBySymbolKind(t.Context(), sym, model.AssetKindCrypto, sym)
		check(err)
		coins = append(coins, asset)
	}
	recon, err := repository.NewCategoryRepository(db).ReconciliationID(t.Context())
	check(err)
	dec := decimal.NewFromInt
	pinned := map[int64][]string{}
	seed := func(prefix string) (model.Account, model.Account) {
		name, portfolio := "Coinbase", prefix+"-portfolio"
		item := model.PlaidItem{UserID: user.ID, PlaidItemID: prefix, AccessTokenEnc: []byte("fixture"), InstitutionName: &name, InvestmentTransactionsEnabled: true}
		check(db.Create(&item).Error)
		account := model.Account{UserID: user.ID, Name: "fixture", InstitutionSlug: "fixture", AccountType: "investment", PrimaryQuoteAssetID: usd.ID, PlaidItemID: &prefix, PlaidAccountID: &portfolio}
		card := model.Account{UserID: user.ID, Name: "card", InstitutionSlug: "fixture", AccountType: "credit_card", PrimaryQuoteAssetID: usd.ID, PlaidItemID: &prefix}
		check(db.Create(&account).Error)
		check(db.Create(&card).Error)
		today := now.Truncate(24 * time.Hour)
		prior := today.AddDate(0, 0, -7)
		earlier := today.AddDate(0, 0, -18)
		for i, coin := range coins {
			tradeID := prefix + coin.Symbol + "-trade"
			check(db.Create(&model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: coin.ID, Amount: dec(6), TransactionDate: prior, Source: "plaid", PlaidTransactionID: &tradeID}).Error)
			observe := func(at time.Time, qty, v int64, kind string, day time.Time) model.Transaction {
				obs := model.AccountBalanceObservation{UserID: user.ID, AccountID: account.ID, AssetID: coin.ID, Source: "plaid", ObservedQuantity: dec(qty), AsOf: at}
				check(db.Create(&obs).Error)
				row := model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: coin.ID, Source: "system", CategoryID: &recon, Kind: kind, TransactionDate: day, Amount: dec(v), CausedByObservationID: &obs.ID}
				check(db.Create(&row).Error)
				return row
			}
			o := observe(now, 1, -5, model.KindOpeningBalance, prior)
			adj := observe(now, 9, 8, model.KindAdjustment, today)
			observe(now.Add(time.Second), 10, 1, model.KindAdjustment, today)
			pinned[account.ID] = append(pinned[account.ID], fmt.Sprintf("O/%d/%d/%d/%d/%s/-5/8", o.ID, adj.ID, *o.CausedByObservationID, *adj.CausedByObservationID, prior.Format(time.DateOnly)))
			check(db.Create(&model.Position{UserID: user.ID, AccountID: account.ID, AssetID: coin.ID, Quantity: dec(10)}).Error)
			send := func(suffix, qty string, cash int64, day time.Time) {
				id := tradeID + suffix
				desc := "fixture"
				trow := model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: usd.ID, Amount: dec(cash), TransactionDate: day, Source: "plaid", PlaidTransactionID: &id, Description: &desc}
				check(db.Create(&trow).Error)
				date := day.Format(time.DateOnly)
				source := plaidsource.Row{UserID: user.ID, PlaidItemID: item.ID, AccountID: &account.ID, ProviderAccountID: portfolio, ProviderID: id, Product: "investment", Event: "investment", BookedDate: date, PayloadDigest: id, FirstSeenAt: now, LastSeenAt: now, Outcome: "booked", TransactionID: &trow.ID}
				body := fmt.Sprintf(`{"investment_transaction_id":%q,"account_id":%q,"security_id":"fixture","date":%q,"type":"transfer","subtype":"transfer","quantity":%s,"amount":%d,"fees":0,"name":"fixture","price":1,"iso_currency_code":"USD"}`, id, portfolio, date, qty, -cash)
				security := fmt.Sprintf(`{"security_id":"fixture","ticker_symbol":%q,"type":"cryptocurrency","name":"coin","iso_currency_code":"USD"}`, coin.Symbol)
				check(plaidsource.New(db).Save(t.Context(), source, body, security))
				var sourceID int64
				check(db.Table("plaid_source_rows").Where("transaction_id=?", trow.ID).Pluck("id", &sourceID).Error)
				pinned[account.ID] = append(pinned[account.ID], fmt.Sprintf("%d/%d/%s/%s/%d/%s", trow.ID, sourceID, date, coin.Symbol, cash, qty))
			}
			if i == 0 {
				send("a", "0.1234567890123456", 2, prior)
				send("b", "0.1234567890123456", 2, prior)
			} else {
				send("c", "-0.5", -12, earlier)
			}
		}
		check(db.Create(&model.Position{UserID: user.ID, AccountID: account.ID, AssetID: usd.ID, Quantity: dec(-20)}).Error)
		return account, card
	}
	account, card := seed(prefix)
	other, _ := seed(prefix + "-other")
	snapshot := func() string {
		var out string
		for _, table := range []string{"transactions", "positions", "account_balance_observations", "plaid_source_rows"} {
			var result string
			check(db.Raw("SELECT jsonb_agg(to_jsonb(t) ORDER BY id)::text FROM "+table+" t WHERE user_id=?", user.ID).Scan(&result).Error)
			out += result
		}
		return out
	}
	cfg := config.Config{SessionSecret: "fixture-transfer-session"}
	engine := router.New(cfg, db)
	scope := func(a model.Account, substitute bool) string {
		t.Helper()
		pins := slices.Clone(pinned[a.ID])
		slices.Sort(pins)
		if substitute {
			pins[0] += "-substitute"
		}
		raw, err := json.Marshal([]any{user.ID, a.ID, *a.PlaidAccountID, pins})
		check(err)
		return fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	approved := router.NewWithReplayScope(cfg, db, scope(account, false))
	second := router.NewWithReplayScope(cfg, db, scope(other, false))
	wrongRow := router.NewWithReplayScope(cfg, db, scope(account, true))
	var cookie *http.Cookie
	post := func(path, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s: got %d want %d: %s", path, rec.Code, status, rec.Body)
		}
		if path == "/auth/signin" {
			cookie = rec.Result().Cookies()[0]
		}
		return rec.Body.Bytes()
	}
	path := fmt.Sprintf("/accounts/%d/plaid-sources/replay-once", account.ID)
	const preview = `{"action":"preview"}`
	post(path, preview, 401)
	post("/auth/signin", fmt.Sprintf(`{"email":%q,"password":"fixture-transfer-pass"}`, user.Email), 200)
	post("/accounts/999999999/plaid-sources/replay-once", preview, 404)
	post(fmt.Sprintf("/accounts/%d/plaid-sources/replay-once", card.ID), preview, 409)
	// The shipped router must not approve either synthetic account.
	post(path, preview, 409)
	otherPath := fmt.Sprintf("/accounts/%d/plaid-sources/replay-once", other.ID)
	post(otherPath, preview, 409)
	engine = approved
	check(db.Model(&model.Transaction{}).Where("account_id=? AND kind='adjustment' AND asset_id=?", account.ID, coins[0].ID).UpdateColumn("reviewed_at", now).Error)
	post(path, preview, 409)
	check(db.Model(&model.Transaction{}).Where("account_id=? AND kind='adjustment' AND asset_id=?", account.ID, coins[0].ID).UpdateColumn("reviewed_at", nil).Error)
	before := snapshot()
	var out struct{ Data plaid.ReplayReport }
	check(json.Unmarshal(post(path, preview, 200), &out))
	p := out.Data
	if len(p.Transfers) != 4 || len(p.Adjustments) != 3 || len(p.Openings) != 3 || snapshot() != before {
		t.Fatal("incorrect preview")
	}
	run := func(action string, status int) {
		t.Helper()
		body, err := json.Marshal(plaid.ReplayRequest{Action: action, Revision: p.Revision, Batch: p.Batch})
		check(err)
		post(path, string(body), status)
	}
	// Even a valid revision for another fully qualifying account is insufficient.
	engine = second
	var otherPreview struct{ Data plaid.ReplayReport }
	check(json.Unmarshal(post(otherPath, preview, 200), &otherPreview))
	body, err := json.Marshal(plaid.ReplayRequest{Action: "apply", Revision: otherPreview.Data.Revision, Batch: otherPreview.Data.Batch})
	check(err)
	engine = approved
	post(otherPath, preview, 409)
	post(otherPath, string(body), 409)
	engine = wrongRow
	post(path, preview, 409)
	run("apply", 409)
	if snapshot() != before {
		t.Fatal("out-of-scope write")
	}
	engine = approved
	// A preview goes stale even when the edited row is outside the write set.
	later := db.Model(&model.Transaction{}).Where("account_id=? AND kind='adjustment' AND amount=1", account.ID)
	check(later.UpdateColumn("notes", "manual").Error)
	stale := snapshot()
	run("apply", 409)
	if snapshot() != stale {
		t.Fatal("stale preview wrote to the ledger")
	}
	check(db.Model(&model.Transaction{}).Where("account_id=? AND kind='adjustment' AND amount=1", account.ID).UpdateColumn("notes", nil).Error)
	// Inject a failure at the last write, after ledger updates and removals.
	const fail = "test:reject_replay_position"
	check(db.Callback().Update().Before("gorm:update").Register(fail, func(tx *gorm.DB) {
		if tx.Statement.Table == "positions" {
			tx.AddError(fmt.Errorf("simulated failure"))
		}
	}))
	run("apply", 500)
	check(db.Callback().Update().Remove(fail))
	if snapshot() != before {
		t.Fatal("partial batch committed")
	}
	run("apply", 200)
	applied := snapshot()
	engine = second
	run("restore", 409)
	engine = wrongRow
	run("restore", 409)
	if snapshot() != applied {
		t.Fatal("out-of-scope restore")
	}
	engine = approved
	var cash model.Position
	check(db.First(&cash, "account_id=? AND asset_id=?", account.ID, usd.ID).Error)
	if !cash.Quantity.IsZero() {
		t.Fatal("incorrect quote position")
	}
	run("apply", 409)
	if len(p.Openings) != 3 || !p.CashChange.Equal(dec(20)) {
		t.Fatal("unexpected plan")
	}
	for i, coin := range coins {
		var opening model.Transaction
		check(db.First(&opening, "account_id=? AND kind='opening_balance' AND asset_id=?", account.ID, coin.ID).Error)
		expected, days := "3.5", 18
		if i == 0 {
			expected, days = "2.7530864219753088", 7
		}
		if opening.Amount.String() != expected || opening.TransactionDate.Format(time.DateOnly) != now.AddDate(0, 0, -days).Format(time.DateOnly) {
			t.Fatal("opening", opening.Amount, opening.TransactionDate)
		}
		var units decimal.Decimal
		check(db.Model(&model.Transaction{}).Where("account_id=? AND asset_id=?", account.ID, coin.ID).Select("sum(amount)").Scan(&units).Error)
		if !units.Equal(dec(10)) {
			t.Fatal("ending balance changed")
		}
	}
	var n int64
	check(db.Model(&model.Transaction{}).Where("account_id=? AND asset_id=? AND kind='flow' AND amount=?", account.ID, coins[0].ID, "0.1234567890123456").Count(&n).Error)
	if n != 2 {
		t.Fatal("lost same-day rewards")
	}
	check(db.Model(&model.Transaction{}).Where("account_id=? AND kind='adjustment' AND amount=1", account.ID).Count(&n).Error)
	if n != 3 {
		t.Fatal("changed later adjustments")
	}
	check(db.Model(&model.Transaction{}).Where("id=?", p.Transfers[0]).UpdateColumn("notes", "edit").Error)
	edited := snapshot()
	run("restore", 409)
	if snapshot() != edited {
		t.Fatal("overwrote later edit")
	}
	check(db.Model(&model.Transaction{}).Where("id=?", p.Transfers[0]).UpdateColumn("notes", nil).Error)
	run("restore", 200)
	if snapshot() != before {
		t.Fatal("did not restore original rows")
	}
	run("restore", http.StatusConflict)
	// Recreate the service to ensure rejection survives a process restart.
	engine = router.NewWithReplayScope(cfg, db, scope(account, false))
	run("apply", http.StatusConflict)
	if snapshot() != before {
		t.Fatal("resubmission changed the restored ledger")
	}
}
