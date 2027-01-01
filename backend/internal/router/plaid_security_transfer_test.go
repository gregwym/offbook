package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func TestPlaidSecurityTransfers_ReplayFromRetainedSources(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := openTestDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hash, err := testutil.PasswordHash("fixture-transfer-pass")
	check(err)
	now := time.Now().UTC()
	prefix := fmt.Sprintf("transfer-%d", now.UnixNano())
	user := model.User{Email: prefix + "@example.test", PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
	check(db.Create(&user).Error)
	symbols := []string{prefix + "-unit", fmt.Sprintf("C%d", now.UnixNano())}
	t.Cleanup(func() {
		for _, row := range []any{&model.Session{}, &model.Transaction{}, &model.AccountBalanceObservation{}, &model.Position{}, &model.IngestionJob{}, &model.Account{}, &model.PlaidItem{}} {
			check(db.Unscoped().Where("user_id = ?", user.ID).Delete(row).Error)
		}
		check(db.Unscoped().Delete(&user).Error)
		assets := db.Model(&model.Asset{}).Select("id").Where("symbol IN ?", symbols)
		check(db.Where("asset_id IN (?)", assets).Delete(&model.Price{}).Error)
		check(db.Where("symbol IN ?", symbols).Delete(&model.Asset{}).Error)
	})
	day := func(ago int) string { return now.AddDate(0, 0, -ago).Format(time.DateOnly) }
	itemID, portfolioID := prefix+"-item", prefix+"-portfolio"
	unit := map[string]any{"security_id": "unit", "ticker_symbol": symbols[0], "type": "cryptocurrency",
		"name": "Fictional unit", "is_cash_equivalent": true, "iso_currency_code": "USD"}
	coin := map[string]any{"security_id": "coin", "ticker_symbol": symbols[1], "type": "cryptocurrency",
		"name": "Fictional coin", "iso_currency_code": "USD"}
	cash := map[string]any{"security_id": "cash", "ticker_symbol": "USD", "type": "cash", "name": "Dollar",
		"is_cash_equivalent": true, "iso_currency_code": "USD"}
	row := func(id, kind, subtype, security string, ago int, quantity, amount, fees any) map[string]any {
		return map[string]any{"investment_transaction_id": prefix + "-" + id, "account_id": portfolioID,
			"security_id": security, "type": kind, "subtype": subtype, "date": day(ago), "name": id,
			"quantity": quantity, "amount": amount, "fees": fees, "price": 1, "iso_currency_code": "USD",
			"fixture_exact": json.Number("0.123456789012345678")}
	}
	totalRows := 9
	var rows any = []any{
		row("debit", "transfer", "transfer", "unit", 60, -80, 104, 0),
		row("credit", "transfer", "transfer", "unit", 31, 10, 0, 0),
		row("buy", "buy", "buy", "coin", 21, 2, 20, 0),
		row("fiat-transfer", "transfer", "transfer", "cash", 22, -7, 7, nil),
		row("unknown-quantity", "transfer", "transfer", "unit", 25, nil, 100, 0),
		row("unknown-fee", "transfer", "transfer", "unit", 25, -5, 5, nil),
		row("charged-fee", "transfer", "transfer", "unit", 25, -5, 5, 1),
		row("conflicting-sign", "transfer", "transfer", "unit", 25, -5, -5, 0),
		row("unknown-security", "transfer", "transfer", "unlisted", 25, -5, 5, 0),
	}
	var securities any = []any{unit, coin, cash}
	omitLegacy := false
	quantity := 50
	var mu sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		brokerage := map[string]any{"account_id": portfolioID, "name": "Fictional exchange", "type": "investment", "subtype": "brokerage",
			"balances": map[string]any{"current": 999, "iso_currency_code": "USD"}}
		item := map[string]any{"item_id": itemID, "products": []string{"investments"}, "consented_products": []string{"investments"}}
		result := map[string]any{"request_id": "fixture-transfer", "item": item, "accounts": []any{brokerage}}
		switch r.URL.Path {
		case "/item/public_token/exchange":
			result["item_id"], result["access_token"] = itemID, "fixture-access"
		case "/accounts/get", "/item/get":
		case "/investments/holdings/get":
			result["securities"] = []any{unit, coin}
			result["holdings"] = []any{
				map[string]any{"security_id": "unit", "account_id": portfolioID, "quantity": quantity, "institution_price": 1.25, "iso_currency_code": "USD"},
				map[string]any{"security_id": "coin", "account_id": portfolioID, "quantity": 2, "institution_price": 11, "iso_currency_code": "USD"},
			}
			if omitLegacy {
				result["holdings"] = result["holdings"].([]any)[1:]
				result["securities"] = []any{coin}
			}
		case "/investments/transactions/get":
			result["total_investment_transactions"], result["investment_transactions"], result["securities"] = totalRows, rows, securities
		default:
			t.Errorf("unexpected fixture route %s", r.URL.Path)
			w.WriteHeader(404)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	}))
	t.Cleanup(upstream.Close)
	handler := router.New(config.Config{SessionSecret: "fixture-transfer-session", PlaidClientID: "fixture", PlaidSecret: "fixture",
		PlaidEnv: upstream.URL, PlaidTokenKey: make([]byte, 32)}, db)
	var cookie *http.Cookie
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, status, rec.Body)
		}
		return rec
	}
	cookie = request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":"fixture-transfer-pass"}`, user.Email), 200).Result().Cookies()[0]
	request("POST", "/plaid/link/exchange", `{"public_token":"fixture-public"}`, 201)
	syncPath := "/plaid/items/" + itemID + "/sync"
	request("POST", syncPath, "", 204)
	var account model.Account
	check(db.First(&account, "user_id = ? AND plaid_account_id = ?", user.ID, portfolioID).Error)
	var stable model.Asset
	check(db.First(&stable, "symbol = ?", symbols[0]).Error)
	const expectedCurrent = "50"
	assertLedger := func(wantCurrent string, adjustmentCount int64) model.Transaction {
		t.Helper()
		readEntry := func(which, name string, assetID int64, kind, amount string) model.Transaction {
			t.Helper()
			var tx model.Transaction
			check(db.First(&tx, "user_id = ? AND account_id = ? AND "+which, user.ID, account.ID, prefix+"-"+name).Error)
			if tx.AssetID != assetID || tx.Kind != kind || tx.Amount.String() != amount {
				t.Fatalf("%s: got asset %d kind %s amount %s, want asset %d kind %s amount %s",
					name, tx.AssetID, tx.Kind, tx.Amount, assetID, kind, amount)
			}
			return tx
		}
		debit := readEntry(testutil.BankID, "debit", stable.ID, model.KindFlow, "-80")
		readEntry(testutil.BankID, "credit", stable.ID, model.KindFlow, "10")
		readEntry(testutil.BankID, "fiat-transfer", account.PrimaryQuoteAssetID, model.KindFlow, "-7")
		readEntry(testutil.BankCash, "buy", account.PrimaryQuoteAssetID, model.KindTradeLeg, "-20")
		var count int64
		entries := func() *gorm.DB {
			return db.Model(&model.Transaction{}).Where("user_id = ? AND account_id = ?", user.ID, account.ID)
		}
		check(entries().Where("source = 'plaid'").Count(&count).Error)
		if count != 5 {
			t.Fatalf("expected exactly two security transfers, one fiat movement and two trade legs, got %d", count)
		}
		check(entries().Where("kind = ?", model.KindAdjustment).Count(&count).Error)
		if count != adjustmentCount {
			t.Fatalf("adjustments: got %d, want %d", count, adjustmentCount)
		}
		var opening model.Transaction
		check(entries().First(&opening, "asset_id = ? AND kind = ?", stable.ID, model.KindOpeningBalance).Error)
		if opening.Amount.String() != "120" || opening.TransactionDate.Format(time.DateOnly) != day(60) {
			t.Fatalf("opening: %s on %s, want 120 on %s", opening.Amount, opening.TransactionDate, day(60))
		}
		var position model.Position
		check(db.First(&position, "user_id = ? AND account_id = ? AND asset_id = ?", user.ID, account.ID, stable.ID).Error)
		if position.Quantity.String() != wantCurrent {
			t.Fatalf("ending quantity: %s, want %s", position.Quantity, wantCurrent)
		}
		check(db.Model(&model.AccountBalanceObservation{}).
			Where("user_id = ? AND account_id = ? AND asset_id = ?", user.ID, account.ID, account.PrimaryQuoteAssetID).
			Count(&count).Error)
		if count != 0 {
			t.Fatal("a partial portfolio snapshot invented a cash balance")
		}
		return debit
	}
	debit := assertLedger(expectedCurrent, 0)

	parsed, err := time.Parse(time.DateOnly, day(61))
	check(err)
	check(db.Create(&model.Price{AssetID: stable.ID, QuoteAssetID: account.PrimaryQuoteAssetID,
		Price: decimal.NewFromFloat(1.25), AsOf: parsed, Source: "manual"}).Error)
	report := func() string {
		return request("GET", "/dashboard/cash-flow?"+testutil.LastMonths(4), "", 200).Body.String()
	}
	beforeReport := report()
	beforeHistory := request("GET", "/dashboard/net-worth?"+testutil.LastMonths(3), "", 200).Body.String()
	if !strings.Contains(beforeReport, `"outflow":"100"`) || !strings.Contains(beforeReport, `"inflow":"12.5"`) {
		t.Fatalf("cash flow did not value the unit's movements or counted the trade cash leg: %s", beforeReport)
	}

	sourcePath := fmt.Sprintf("/accounts/%d/source-records", account.ID)
	getSources := func() []model.SourceRecord {
		t.Helper()
		var out struct {
			Data []model.SourceRecord `json:"data"`
		}
		check(json.Unmarshal(request("GET", sourcePath, "", 200).Body.Bytes(), &out))
		if len(out.Data) != 9 {
			t.Fatalf("expected nine retained sources, got %d", len(out.Data))
		}
		return out.Data
	}
	archive := getSources()
	var archivedRows []json.RawMessage
	archivedSecurities := make(map[string]json.RawMessage)
	for _, source := range archive {
		var out struct {
			Data sources.Detail `json:"data"`
		}
		check(json.Unmarshal(request("GET", fmt.Sprintf("%s/%d", sourcePath, source.ID), "", 200).Body.Bytes(), &out))
		archivedRows = append(archivedRows, json.RawMessage(out.Data.Payload))
		if out.Data.Security != "" {
			archivedSecurities[out.Data.Security] = json.RawMessage(out.Data.Security)
		}
		if source.SourceKey == prefix+"-debit" && (len(out.Data.Entries) != 1 || !strings.Contains(out.Data.Payload, "0.123456789012345678")) {
			t.Fatal("the original debit lost precision or its single linked ledger entry")
		}
		if source.BookedDate == day(25) && (source.Outcome != "skipped" || source.Reason == "") {
			t.Fatal("ambiguous transfer did not retain its reason")
		}
	}

	// An entry the owner corrected stays as they left it.
	const note = "fixture owner note"
	check(db.Model(&debit).Updates(map[string]any{"asset_id": account.PrimaryQuoteAssetID, "amount": -104, "notes": note}).Error)
	request("POST", syncPath, "", 204)
	check(db.First(&debit, debit.ID).Error)
	if debit.AssetID != account.PrimaryQuoteAssetID || debit.Amount.String() != "-104" || debit.Notes == nil || *debit.Notes != note {
		t.Fatal("sync rewrote an existing ledger entry")
	}
	request("DELETE", fmt.Sprintf("/transactions/%d", debit.ID), "", 204)
	for range 3 {
		request("POST", syncPath, "", 204)
	}
	var again int64
	check(db.Model(&model.Transaction{}).Where("user_id = ? AND "+testutil.BankID, user.ID, prefix+"-debit").Count(&again).Error)
	check(db.Unscoped().First(&debit, debit.ID).Error)
	if again != 0 || !debit.DeletedAt.Valid || debit.DeletedBy == nil || *debit.DeletedBy != model.DeletedByUser {
		t.Fatal("a sync restored a user-deleted entry")
	}

	// Clear only the derived fixture rows. The real source archive remains
	// intact, and the fixture SDK serves the archived JSON verbatim.
	for _, derived := range []any{&model.Transaction{}, &model.AccountBalanceObservation{}, &model.Position{}} {
		check(db.Unscoped().Where("user_id = ? AND account_id = ?", user.ID, account.ID).Delete(derived).Error)
	}
	check(db.Model(&model.SourceRecord{}).Where("user_id = ?", user.ID).Updates(map[string]any{"current": false, "outcome": model.SourceSkipped}).Error)
	mu.Lock()
	rows = archivedRows
	var catalog []json.RawMessage
	for _, raw := range archivedSecurities {
		catalog = append(catalog, raw)
	}
	securities = catalog
	mu.Unlock()
	for range 2 {
		request("POST", syncPath, "", 204)
		assertLedger(expectedCurrent, 0)
	}
	if report() != beforeReport || request("GET", "/dashboard/net-worth?"+testutil.LastMonths(3), "", 200).Body.String() != beforeHistory {
		t.Fatal("replaying the same provider source changed historical balances or cash flow")
	}
	replayed := getSources()
	for i, source := range archive {
		if replayed[i].ID != source.ID {
			t.Fatal("rebuilding the fixture did not keep the same archived sources")
		}
	}

	mu.Lock()
	quantity = 45
	mu.Unlock()
	for range 2 {
		request("POST", syncPath, "", 204)
		assertLedger(expectedCurrent, 0)
		body := request("GET", fmt.Sprintf("/accounts/%d/reconciliation", account.ID), "", 200).Body.String()
		if !strings.Contains(body, `"observed_quantity":"45"`) || !strings.Contains(body, `"difference":"-5"`) {
			t.Fatal("missing difference for transfer")
		}
	}

	// No report for a code with historical movements. Only the comparison
	// follows the owner's choice. Replay must not count the current units twice.
	mu.Lock()
	omitLegacy = true
	mu.Unlock()
	request("POST", syncPath, "", 204)
	detail := fmt.Sprintf("/accounts/%d", account.ID)
	inspect := func() (service.HoldingSource, service.HoldingSource, service.AccountResponse) {
		t.Helper()
		var out struct{ Data service.AccountResponse }
		check(json.Unmarshal(request("GET", detail, "", 200).Body.Bytes(), &out))
		var past, current service.HoldingSource
		for _, h := range out.Data.HoldingSources {
			if h.Symbol == stable.Symbol && h.ActivityOnly {
				past = h
			}
			if h.Symbol == symbols[1] && !h.ActivityOnly {
				current = h
			}
		}
		if past.ID >= 0 || past.Quantity != nil || past.ActivityUnits == nil || current.TargetID == nil {
			t.Fatalf("expected an editable historical source and a current report: %+v", out.Data.HoldingSources)
		}
		return past, current, out.Data
	}
	past, current, _ := inspect()
	// Without a price of its own the old code leaves the past incomplete.
	check(db.Where("asset_id = ?", stable.ID).Delete(&model.Price{}).Error)
	check(db.Create(&model.Price{AssetID: *current.TargetID, QuoteAssetID: account.PrimaryQuoteAssetID,
		Price: decimal.NewFromInt(3), AsOf: parsed, Source: "fixture"}).Error)
	complete := func(path string) bool {
		t.Helper()
		var out struct{ Data []struct{ Complete bool } }
		check(json.Unmarshal(request("GET", path, "", 200).Body.Bytes(), &out))
		return len(out.Data) > 1 && !slices.ContainsFunc(out.Data[:len(out.Data)-1], func(m struct{ Complete bool }) bool { return !m.Complete })
	}
	pastReports := []string{"/dashboard/cash-flow?" + testutil.LastMonths(4), "/dashboard/net-worth?" + testutil.LastMonths(3)}
	for _, path := range pastReports {
		if complete(path) {
			t.Fatalf("%s valued a code without a price or match", path)
		}
	}
	held := func() (ids []int64) {
		t.Helper()
		assets, err := repository.NewPositionRepository(db).HeldAssets(t.Context(), repository.ShownAccounts(user.ID))
		check(err)
		for _, a := range assets {
			ids = append(ids, a.AssetID)
		}
		return ids
	}
	if !slices.Contains(held(), stable.ID) {
		t.Fatal("expected closes to be needed for the unmatched code")
	}
	choice := func(source service.HoldingSource, asset int64, status int) {
		t.Helper()
		body, err := json.Marshal(service.HoldingChoice{ID: source.ID, AsOf: source.AsOf, Previous: source.ChosenAssetID, AssetID: &asset})
		check(err)
		request("PUT", detail+"/holding-choice", string(body), status)
	}
	choice(past, *current.TargetID, 204)
	choice(past, *current.TargetID, 409)
	request("POST", syncPath, "", 204)
	chosen, reported, view := inspect()
	if chosen.ChosenAssetID == nil || *chosen.ChosenAssetID != *current.TargetID || reported.Ledger == nil || !reported.Ledger.Equal(current.Ledger.Add(*past.ActivityUnits)) {
		t.Fatal("activity choice lost on replay")
	}
	// The match values the past too: units, income and closes follow the coin.
	// Cash moved by the Plaid trades has no balance report, so net worth marks
	// months from day(22) on as unconfirmed; check the months before it.
	netWorthPastComplete := func() bool {
		var out struct {
			Data []struct {
				Date     string
				Complete bool
			}
		}
		check(json.Unmarshal(request("GET", "/dashboard/net-worth?"+testutil.LastMonths(3), "", 200).Body.Bytes(), &out))
		checked := false
		for _, m := range out.Data {
			if m.Date >= day(22) {
				continue
			}
			if !m.Complete {
				return false
			}
			checked = true
		}
		return checked
	}
	for _, path := range pastReports {
		ok := complete(path)
		if strings.HasPrefix(path, "/dashboard/net-worth") {
			ok = netWorthPastComplete()
		}
		if !ok {
			t.Fatalf("%s ignores the match: %s", path, request("GET", path, "", 200).Body)
		}
	}
	if body := report(); !strings.Contains(body, `"outflow":"240"`) || !strings.Contains(body, `"inflow":"30"`) {
		t.Fatalf("matched movements are not valued as the coin: %s", body)
	}
	if ids := held(); slices.Contains(ids, stable.ID) || !slices.Contains(ids, *current.TargetID) {
		t.Fatalf("closes needed for %v", ids)
	}
	count := 0
	for _, p := range *view.Positions {
		if p.AssetID == stable.ID {
			t.Fatal("historical units counted twice")
		}
		if p.AssetID == *current.TargetID {
			count++
			if p.Quantity.String() != "2" {
				t.Fatal("incorrect current quantity")
			}
		}
	}
	if count != 1 {
		t.Fatal("expected one current holding")
	}
	choice(chosen, 0, 204)
	reset, _, _ := inspect()
	if reset.ChosenAssetID != nil {
		t.Fatal("automatic match not restored")
	}

	// A CSV supports one of two equal fills. The other must post both legs.
	imported := statementfile.Upload(t, func(req *http.Request) *httptest.ResponseRecorder {
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}, account.ID, "fills.csv", fmt.Appendf(nil, "Date,Description,Activity,Asset,Asset Kind,Quantity,Amount\n%s,Trade,buy,%s,crypto,3,-30\n", day(2), symbols[1]), map[string]string{"commit": "true"})
	if imported.Code != 200 {
		t.Fatal(imported.Code, imported.Body)
	}
	var original model.Transaction
	check(db.First(&original, "user_id=? AND account_id=? AND kind=? AND amount=? AND source='csv'", user.ID, account.ID, model.KindTradeLeg, 3).Error)
	for _, name := range []string{"equal-first", "equal-second"} {
		encoded, err := json.Marshal(row(name, "buy", "buy", "coin", 2, 3, 30, 0))
		check(err)
		archivedRows = append(archivedRows, encoded)
	}
	mu.Lock()
	rows = archivedRows
	totalRows = len(archivedRows)
	mu.Unlock()
	request("POST", syncPath, "", 204)
	// One of them is the CSV's trade, and the other is an entry of its own.
	var evidence struct{ Data []service.ActivityEvidence }
	check(json.Unmarshal(request("GET", detail+"/transactions/evidence", "", 200).Body.Bytes(), &evidence))
	linked := 0
	for _, e := range evidence.Data {
		if e.Source != "plaid" {
			continue
		}
		if e.Outcome != model.SourceLinked || e.TransactionID == nil || *e.TransactionID != original.ID || e.CashTransactionID == nil || *e.CashTransactionID != *original.TransferPairID {
			t.Fatal("the fill is not the CSV's trade", e)
		}
		linked++
	}
	if linked != 1 {
		t.Fatalf("wanted one linked fill, got %d", linked)
	}
	for range 2 {
		request("POST", syncPath, "", 204)
		var fills []model.Transaction
		check(db.Where("user_id=? AND account_id=? AND amount=? AND kind=?", user.ID, account.ID, 3, model.KindTradeLeg).Find(&fills).Error)
		if len(fills) != 2 {
			t.Fatalf("got %d equal fills", len(fills))
		}
		for _, fill := range fills {
			if fill.TransferPairID == nil {
				t.Fatal("missing cash leg")
			}
			var leg model.Transaction
			check(db.First(&leg, *fill.TransferPairID).Error)
			if leg.TransferPairID == nil || *leg.TransferPairID != fill.ID || leg.AssetID != account.PrimaryQuoteAssetID || leg.Amount.String() != "-30" || leg.Source != fill.Source {
				t.Fatal("invalid cash leg", leg)
			}
			if fill.Source == "plaid" && (testutil.BankIDOf(t, db, fill.ID) == "" || testutil.BankIDOf(t, db, leg.ID) != testutil.BankIDOf(t, db, fill.ID)) {
				t.Fatal("missing provider identity on trade")
			}
		}
	}

	// Delete account hides the old account, but its ledger and source IDs
	// remain. Account discovery must not be mistaken for a clean replay.
	itemRepo := repository.NewPlaidItemRepository(db)
	connection, err := itemRepo.GetByPlaidItemID(t.Context(), user.ID, itemID)
	check(err)
	const cursor = "existing-bank-cursor"
	check(db.Model(connection).Update("cursor", cursor).Error)
	request("DELETE", fmt.Sprintf("/accounts/%d", account.ID), "", 204)
	request("GET", sourcePath, "", 404)
	request("POST", syncPath, "", 204)
	request("GET", sourcePath, "", 404)
	var retained int64
	check(db.Model(&model.SourceRecord{}).Where("user_id = ? AND account_id = ? AND source = 'plaid'", user.ID, account.ID).Count(&retained).Error)
	if retained != int64(totalRows) {
		t.Fatalf("account deletion removed the retained evidence: %d", retained)
	}
	connection, err = itemRepo.GetByPlaidItemID(t.Context(), user.ID, itemID)
	check(err)
	if connection.Cursor == nil || *connection.Cursor != cursor {
		t.Fatal("account deletion reset the connection's bank cursor")
	}
	check(db.Model(&model.Account{}).Where("user_id = ? AND plaid_account_id = ?", user.ID, portfolioID).Count(&retained).Error)
	if retained != 0 {
		t.Fatal("the next sync recreated the deleted account")
	}
}
