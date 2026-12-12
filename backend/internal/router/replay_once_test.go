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
	"github.com/gregwym/offbook/backend/internal/service"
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
	ids := map[string]int64{"USD": usd.ID}
	for _, sym := range []string{"BTC", "USDC", "ADA", "ATOM", "CUR:USD"} {
		kind := model.AssetKindCrypto
		if sym == "CUR:USD" {
			kind = model.AssetKindFiat
		}
		a, err := assets.EnsureBySymbolKind(t.Context(), sym, kind, sym)
		check(err)
		ids[sym] = a.ID
	}
	name, portfolio := "Coinbase", prefix+"-portfolio"
	item := model.PlaidItem{UserID: user.ID, PlaidItemID: prefix, AccessTokenEnc: []byte("fixture"), InstitutionName: &name, InvestmentTransactionsEnabled: true}
	check(db.Create(&item).Error)
	account := model.Account{UserID: user.ID, Name: "fixture", InstitutionSlug: "fixture", AccountType: "investment", PrimaryQuoteAssetID: usd.ID, PlaidItemID: &prefix, PlaidAccountID: &portfolio}
	card := model.Account{UserID: user.ID, Name: "card", InstitutionSlug: "fixture", AccountType: "credit_card", PrimaryQuoteAssetID: usd.ID, PlaidItemID: &prefix}
	check(db.Create(&account).Error)
	check(db.Create(&card).Error)
	check(db.Create(&model.Position{UserID: user.ID, AccountID: card.ID, AssetID: usd.ID, Quantity: decimal.NewFromInt(7)}).Error)
	day := now.Truncate(24 * time.Hour)
	start := day.AddDate(0, 0, -40)
	pins := []any{user.ID, account.ID, portfolio}
	transactions := service.NewTransactionService(repository.NewTransactionRepository(db), repository.NewAccountRepository(db), repository.NewCategoryRepository(db))
	reconciliationID, err := repository.NewCategoryRepository(db).ReconciliationID(t.Context())
	check(err)
	var causes, originals []any
	add := func(sym, kind, amount string, at time.Time, report, ref string) model.Transaction {
		r := model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: ids[sym], Kind: kind, Amount: decimal.RequireFromString(amount), TransactionDate: at, Source: "plaid"}
		if report != "" {
			o := model.AccountBalanceObservation{UserID: user.ID, AccountID: account.ID, AssetID: r.AssetID, Source: "plaid", AsOf: now, ObservedQuantity: decimal.RequireFromString(report)}
			check(db.Create(&o).Error)
			r.Source = "system"
			r.CausedByObservationID = &o.ID
			causes = append(causes, []any{o.ID, o.AssetID, report, now})
		} else {
			id := prefix + ref
			r.PlaidTransactionID = &id
			r.ExternalID = &id
			r.Description = &ref
		}
		check(db.Create(&r).Error)
		// Build the approval from the same read path as the original preview.
		shown, err := transactions.Get(t.Context(), user.ID, r.ID)
		check(err)
		pins = append(pins, []any{r.ID, r.AssetID, shown.CategoryID, kind, amount, at.Format(time.DateOnly), r.Source, r.ExternalID, r.PlaidTransactionID, nil, r.CausedByObservationID, r.Description, r.DescriptionClean})
		return r
	}
	opening := add("CUR:USD", "opening_balance", "0.001", day, "0.001", "")
	add("BTC", "opening_balance", "3", start, "4", "")
	add("USDC", "opening_balance", "7", start, "7", "")
	add("ATOM", "opening_balance", "1", day, "1", "")
	add("BTC", "adjustment", "-2", day, "2", "")
	add("BTC", "adjustment", "3", day, "5", "")
	add("USDC", "adjustment", "-1", day, "6", "")
	add("BTC", "flow", "1", start, "", "btc")
	add("USD", "trade_leg", "-50", start, "", "buy")
	add("ADA", "trade_leg", "-4", start, "", "sale")
	move := func(sym, kind, sub, ref string, cash, units int64) {
		r := add("USD", "flow", fmt.Sprint(cash), start, "", ref)
		id := *r.PlaidTransactionID
		date := start.Format(time.DateOnly)
		source := plaidsource.Row{UserID: user.ID, PlaidItemID: item.ID, AccountID: &account.ID, ProviderAccountID: portfolio, ProviderID: id, Product: "investment", Event: "investment", BookedDate: date, PayloadDigest: id, FirstSeenAt: now, LastSeenAt: now, Outcome: "booked", TransactionID: &r.ID}
		raw := fmt.Sprintf(`{"iso_currency_code":"USD","unofficial_currency_code":null,"investment_transaction_id":%q,"account_id":%q,"security_id":"test","cancel_transaction_id":null,"date":%q,"type":%q,"subtype":%q,"name":%q,"amount":%d,"quantity":%d,"price":1,"fees":0}`, id, portfolio, date, kind, sub, ref, -cash, units)
		security := fmt.Sprintf(`{"iso_currency_code":"USD","unofficial_currency_code":null,"security_id":"test","ticker_symbol":%q,"type":"cryptocurrency"}`, sym)
		check(plaidsource.New(db).Save(t.Context(), source, raw, security))
		var sid int64
		check(db.Table("plaid_source_rows").Where("transaction_id=?", r.ID).Pluck("id", &sid).Error)
		for _, v := range []int64{-cash, units, 1, 0} {
			raw = strings.ReplaceAll(raw, fmt.Sprintf(":%d,", v), fmt.Sprintf(":\"%d\",", v))
		}
		raw = strings.ReplaceAll(raw, `"fees":0}`, `"fees":"0"}`)
		originals = append(originals, []any{sid, r.ID, nil, json.RawMessage(raw), json.RawMessage(security)})
	}
	move("USDC", "transfer", "transfer", "credit", 2, 3)
	move("USDC", "fee", "miscellaneous fee", "charge", -1, -1)
	move("ATOM", "transfer", "transfer", "token", 5, 1)
	move("ADA", "transfer", "transfer", "reward", 2, 4)
	move("ETH2", "transfer", "transfer", "withdraw", -8, -2)
	for _, v := range []struct{ sym, qty string }{{"USD", "-50"}, {"CUR:USD", "0.001"}, {"USDC", "6"}, {"ATOM", "1"}, {"BTC", "5"}, {"ADA", "-4"}} {
		pos := model.Position{UserID: user.ID, AccountID: account.ID, AssetID: ids[v.sym], Quantity: decimal.RequireFromString(v.qty)}
		check(db.Create(&pos).Error)
		pins = append(pins, []any{pos.ID, pos.AssetID, v.qty, v.sym})
		if v.sym == "BTC" {
			pins = append(pins, []string{"2", "4", "5"})
		}
	}
	pins = append(pins, originals...)
	pins = append(pins, causes...)
	raw, err := json.Marshal(pins)
	check(err)
	snapshotOf := func(conn *gorm.DB) string {
		var out string
		for _, table := range []string{"transactions", "positions", "account_balance_observations", "plaid_source_rows"} {
			var result string
			check(conn.Raw("SELECT jsonb_agg(to_jsonb(t) ORDER BY id)::text FROM "+table+" t WHERE user_id=?", user.ID).Scan(&result).Error)
			out += result
		}
		return out
	}
	snapshot := func() string { return snapshotOf(db) }
	cfg := config.Config{SessionSecret: "fixture-transfer-session"}
	engine := router.New(cfg, db)
	approved := router.NewWithReplayScope(cfg, db, fmt.Sprintf("%x", sha256.Sum256(raw)))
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
	// The shipped router must not approve the synthetic account.
	post(path, preview, 409)
	engine = approved
	before := snapshot()
	var out struct{ Data plaid.ReplayReport }
	check(json.Unmarshal(post(path, preview, 200), &out))
	if len(out.Data.Changes) != 12 || snapshot() != before {
		t.Fatal("preview changed the ledger or missed changes")
	}
	body, err := json.Marshal(plaid.ReplayRequest{Action: "apply", Revision: out.Data.Revision})
	check(err)
	run := func(status int) { post(path, string(body), status) }
	post(path, `{"action":"apply","revision":"wrong"}`, 409)
	row := func() *gorm.DB { return db.Model(&model.Transaction{}).Where("id=?", opening.ID) }
	check(row().UpdateColumn("notes", "owner edit").Error)
	stale := snapshot()
	run(409)
	if snapshot() != stale {
		t.Fatal("overwrote manual edit")
	}
	check(row().UpdateColumn("notes", nil).Error)
	// A revised source link, reported cash or ledger close invalidates even a fresh preview.
	for _, edit := range []struct {
		row       any
		condition string
		key       int64
		field     string
		bad, good any
	}{
		// Assigning even the displayed default changes the original record.
		{&model.Transaction{}, "id=?", opening.ID, "category_id", reconciliationID, nil},
		{&model.AccountBalanceObservation{}, "id=?", *opening.CausedByObservationID, "observed_quantity", "1", "0.001"},
		{&model.Position{}, "account_id=? AND quantity<0 AND asset_id=(SELECT primary_quote_asset_id FROM accounts WHERE id=positions.account_id)", account.ID, "quantity", "-51", "-50"},
		{&plaidsource.Row{}, "account_id=?", account.ID, "outcome", "ignored", "booked"},
	} {
		change := func(value any) {
			check(db.Model(edit.row).Where(edit.condition, edit.key).UpdateColumn(edit.field, value).Error)
		}
		change(edit.bad)
		stale = snapshot()
		post(path, preview, 409)
		run(409)
		if snapshot() != stale {
			t.Fatal("changed evidence was overwritten")
		}
		change(edit.good)
	}
	// A normal sync can append an identical cash report without updating a
	// position. Confirm that apply is waiting for that sync before it commits.
	syncTx := db.Begin()
	check(syncTx.Error)
	var done chan struct{}
	defer func() {
		syncTx.Rollback()
		if done != nil {
			<-done
		}
	}()
	check(syncTx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(format('plaid-ledger:%s', ?::bigint), 0))`, user.ID).Error)
	req := httptest.NewRequest("POST", "/api/v1"+path, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	response := httptest.NewRecorder()
	done = make(chan struct{})
	go func() {
		defer close(done)
		engine.ServeHTTP(response, req)
	}()

	deadline := time.After(20 * time.Second)
	for {
		var waiting bool
		check(syncTx.Raw(`SELECT EXISTS (SELECT FROM pg_locks WHERE locktype='advisory' AND NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting).Error)
		if waiting {
			break
		}
		select {
		case <-done:
			t.Fatalf("apply did not wait for sync: %d", response.Code)
		case <-deadline:
			t.Fatal("apply did not reach the sync lock")
		case <-time.After(10 * time.Millisecond):
		}
	}
	extra := model.AccountBalanceObservation{UserID: user.ID, AccountID: account.ID, AssetID: opening.AssetID, ObservedQuantity: opening.Amount, AsOf: now.Add(time.Second), Source: "plaid"}
	check(syncTx.Create(&extra).Error)
	expected := snapshotOf(syncTx)
	check(syncTx.Commit().Error)
	<-done
	if response.Code != http.StatusConflict || snapshot() != expected {
		t.Fatalf("stale apply after sync: status %d, expected 409 and only the new report", response.Code)
	}
	// Resume with a fresh preview that includes both reports.
	out.Data = plaid.ReplayReport{}
	check(json.Unmarshal(post(path, preview, 200), &out))
	if len(out.Data.CashReports) != 2 {
		t.Fatal("new cash report missing from preview")
	}
	body, err = json.Marshal(plaid.ReplayRequest{Action: "apply", Revision: out.Data.Revision})
	check(err)
	before = expected
	const fail = "test:reject_replay_position"
	check(db.Callback().Update().Before("gorm:update").Register(fail, func(tx *gorm.DB) {
		if tx.Statement.Table == "positions" {
			tx.AddError(fmt.Errorf("simulated failure"))
		}
	}))
	run(500)
	check(db.Callback().Update().Remove(fail))
	if snapshot() != before {
		t.Fatal("partial commit")
	}
	run(200)
	after := snapshot()
	run(409)
	if snapshot() != after {
		t.Fatal("replay changed data")
	}
	var entries []model.Transaction
	check(db.Where("account_id=?", account.ID).Find(&entries).Error)
	want := map[int64]string{usd.ID: "50.001", ids["BTC"]: "4", ids["USDC"]: "4", ids["ATOM"]: "0"}
	for _, r := range entries {
		if r.Kind == "adjustment" || r.AssetID == ids["CUR:USD"] {
			t.Fatal("residual adjustment or cash alias")
		}
		if r.Kind == "opening_balance" {
			if r.CategoryID != nil {
				t.Fatal("stored a display-only category")
			}
			if want[r.AssetID] != r.Amount.String() || !r.TransactionDate.Equal(start) {
				t.Fatalf("bad opening: %+v", r)
			}
			delete(want, r.AssetID)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing opening")
	}
	positions, err := repository.NewPositionRepository(db).ListByAccountID(t.Context(), user.ID, account.ID)
	check(err)
	var unknown int
	for _, p := range positions {
		if p.BalanceUnconfirmed {
			unknown++
			asset, err := assets.GetByID(t.Context(), p.AssetID)
			check(err)
			if asset.Symbol != "ETH2" || p.Quantity.String() != "-2" {
				t.Fatal("wrong unresolved asset")
			}
		}
	}
	if unknown != 1 || len(positions) != 6 {
		t.Fatal("wrong positions")
	}
	var obs model.AccountBalanceObservation
	check(db.First(&obs, *opening.CausedByObservationID).Error)
	if obs.AssetID != usd.ID || !obs.AsOf.Equal(now) || obs.ObservedQuantity.String() != "0.001" {
		t.Fatal("lost original cash report")
	}
	var moved model.AccountBalanceObservation
	check(db.First(&moved, extra.ID).Error)
	if moved.AssetID != usd.ID || !moved.AsOf.Equal(extra.AsOf) || !moved.ObservedQuantity.Equal(extra.ObservedQuantity) {
		t.Fatal("new cash report lost or left on the alias")
	}
	var other model.Position
	check(db.Where("account_id=?", card.ID).First(&other).Error)
	if other.Quantity.String() != "7" {
		t.Fatal("changed adjacent card")
	}
}
