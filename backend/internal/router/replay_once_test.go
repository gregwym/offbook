package router_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	unit, err := assets.EnsureBySymbolKind(t.Context(), "USDC", model.AssetKindCrypto, "USD Coin")
	check(err)
	coin, err := assets.EnsureBySymbolKind(t.Context(), "BTC", model.AssetKindCrypto, "Bitcoin")
	check(err)
	var category model.Category
	check(db.First(&category, "slug='transfer' AND is_system").Error)
	dec := decimal.NewFromInt
	seed := func(prefix string) (model.Account, model.Account) {
		name, portfolio := "Coinbase", prefix+"-portfolio"
		item := model.PlaidItem{UserID: user.ID, PlaidItemID: prefix, AccessTokenEnc: []byte("fixture"), InstitutionName: &name, InvestmentTransactionsEnabled: true}
		check(db.Create(&item).Error)
		account := model.Account{UserID: user.ID, Name: "fixture", InstitutionSlug: "fixture", AccountType: "investment", PrimaryQuoteAssetID: usd.ID, PlaidItemID: &prefix, PlaidAccountID: &portfolio}
		card := model.Account{UserID: user.ID, Name: "card", InstitutionSlug: "fixture", AccountType: "credit_card", PrimaryQuoteAssetID: usd.ID, PlaidItemID: &prefix}
		check(db.Create(&account).Error)
		check(db.Create(&card).Error)
		for i := 1; i <= 12; i++ {
			day, id := now.AddDate(0, 0, -30*i), fmt.Sprintf("%s-%d", prefix, i)
			row := model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: usd.ID, Amount: dec(-10), TransactionDate: day, Source: "plaid", PlaidTransactionID: &id}
			check(db.Create(&row).Error)
			check(db.Create(&model.Transaction{UserID: user.ID, AccountID: card.ID, AssetID: usd.ID, Amount: dec(10), TransactionDate: day.AddDate(0, 0, 1), Source: "plaid", CategoryID: &category.ID}).Error)
			date := day.Format(time.DateOnly)
			source := plaidsource.Row{UserID: user.ID, PlaidItemID: item.ID, AccountID: &account.ID, ProviderAccountID: portfolio, ProviderID: id, Product: "investment", Event: "investment", BookedDate: date, PayloadDigest: id, FirstSeenAt: now, LastSeenAt: now, Outcome: "booked", TransactionID: &row.ID}
			payload := fmt.Sprintf(`{"investment_transaction_id":%q,"account_id":%q,"security_id":"unit","date":%q,"type":"transfer","subtype":"transfer","quantity":-10,"amount":10,"fees":0,"name":"debit","price":1,"iso_currency_code":"USD"}`, id, portfolio, date)
			check(plaidsource.New(db).Save(t.Context(), source, payload, `{"security_id":"unit","ticker_symbol":"USDC","type":"cryptocurrency","name":"USD Coin","is_cash_equivalent":true,"iso_currency_code":"USD"}`))
		}
		// No retained source for the valid credit. A later real movement must survive.
		check(db.Create(&model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: unit.ID, TransactionDate: now.AddDate(0, 0, -400), Amount: dec(100), Source: "plaid"}).Error)
		recon, err := repository.NewCategoryRepository(db).ReconciliationID(t.Context())
		check(err)
		observe := func(asset int64, at time.Time, qty, change int64, kind string) {
			obs := model.AccountBalanceObservation{UserID: user.ID, AccountID: account.ID, AssetID: asset, Source: "plaid", ObservedQuantity: dec(qty), AsOf: at}
			check(db.Create(&obs).Error)
			if kind == "" {
				return
			}
			if kind == model.KindOpeningBalance {
				at = now.AddDate(0, 0, -400)
			}
			check(db.Create(&model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: asset, Source: "system", Kind: kind, CategoryID: &recon, TransactionDate: at, Amount: dec(change), CausedByObservationID: &obs.ID}).Error)
		}
		observe(unit.ID, now.AddDate(0, 0, -1), 50, -50, model.KindOpeningBalance)
		observe(unit.ID, now, 45, -5, model.KindAdjustment)
		observe(coin.ID, now, 2, 0, "")
		for i := 1; i <= 68; i++ {
			at := now.Add(time.Duration(i) * time.Microsecond)
			observe(coin.ID, at, 1, -1, model.KindAdjustment)
			observe(coin.ID, at, 2, 1, model.KindAdjustment)
		}
		for id, qty := range map[int64]int64{usd.ID: -120, unit.ID: 45} {
			check(db.Create(&model.Position{UserID: user.ID, AccountID: account.ID, AssetID: id, Quantity: dec(qty)}).Error)
		}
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
		var flows, offsets []int64
		var opening int64
		rows := func(kind string) *gorm.DB {
			return db.Model(&model.Transaction{}).Where("account_id=? AND kind=?", a.ID, kind).Order("id")
		}
		check(rows(model.KindFlow).Where("asset_id=?", usd.ID).Pluck("id", &flows).Error)
		check(rows(model.KindAdjustment).Where("asset_id=?", coin.ID).Pluck("id", &offsets).Error)
		check(rows(model.KindOpeningBalance).Pluck("id", &opening).Error)
		if substitute {
			offsets[len(offsets)-1]++
		}
		raw, err := json.Marshal([]any{user.ID, a.ID, *a.PlaidAccountID, opening, flows, offsets})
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
	check(db.Model(&model.Transaction{}).Where("account_id=? AND kind='adjustment' AND asset_id=?", account.ID, coin.ID).UpdateColumn("reviewed_at", now).Error)
	post(path, preview, 409)
	check(db.Model(&model.Transaction{}).Where("account_id=? AND kind='adjustment' AND asset_id=?", account.ID, coin.ID).UpdateColumn("reviewed_at", nil).Error)
	before := snapshot()
	var out struct{ Data plaid.ReplayReport }
	check(json.Unmarshal(post(path, preview, 200), &out))
	p := out.Data
	if len(p.Transfers) != 12 || len(p.Adjustments) != 136 || p.Opening == 0 || snapshot() != before {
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
	var n int64
	check(db.Model(&model.Transaction{}).Where("account_id=? AND asset_id=? AND amount=-10 AND category_id=?", account.ID, unit.ID, category.ID).Count(&n).Error)
	if n != 12 {
		t.Fatal("wrong transfer count", n)
	}
	check(db.Model(&model.Transaction{}).Where("account_id=? AND kind='adjustment'", account.ID).Count(&n).Error)
	if n != 1 {
		t.Fatal("real change or offsets lost", n)
	}
	var opening model.Transaction
	check(db.First(&opening, p.Opening).Error)
	if !opening.Amount.Equal(dec(70)) {
		t.Fatal("incorrect opening")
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
}
