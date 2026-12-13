package router_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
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
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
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
	hash, err := auth.HashPassword("fixture-transfer-pass")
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
		readEntry := func(name string, assetID int64, kind, amount string) model.Transaction {
			t.Helper()
			var tx model.Transaction
			check(db.First(&tx, "user_id = ? AND account_id = ? AND plaid_transaction_id = ?", user.ID, account.ID, prefix+"-"+name).Error)
			if tx.AssetID != assetID || tx.Kind != kind || tx.Amount.String() != amount {
				t.Fatalf("%s: got asset %d kind %s amount %s, want asset %d kind %s amount %s",
					name, tx.AssetID, tx.Kind, tx.Amount, assetID, kind, amount)
			}
			return tx
		}
		debit := readEntry("debit", stable.ID, model.KindFlow, "-80")
		readEntry("credit", stable.ID, model.KindFlow, "10")
		readEntry("fiat-transfer", account.PrimaryQuoteAssetID, model.KindFlow, "-7")
		readEntry("buy:cash", account.PrimaryQuoteAssetID, model.KindTradeLeg, "-20")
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
	corrections := plaid.NewCorrectionReceipts(db)
	selection := []plaid.CorrectionItem{{Action: "offset", TransactionID: debit.ID}}
	planned, err := corrections.Preview(t.Context(), user.ID, selection, 0)
	check(err)
	if len(planned.Lines) != 1 || planned.Lines[0].SourceID == 0 || planned.Lines[0].Date != day(60) || planned.Lines[0].Delta.String() != "80" ||
		len(planned.Positions) != 1 || planned.Positions[0].AssetID != stable.ID || planned.Positions[0].PostedAfter.String() != "130" {
		t.Fatalf("unexpected correction preview: %+v", planned)
	}
	assertLedger(expectedCurrent, 0)

	// Redelivery keeps the same source. Undo must use the persisted receipt.
	orderFor := func(p plaid.CorrectionPreview, op string) plaid.CorrectionOrder {
		t.Helper()
		raw, e := json.Marshal(p)
		check(e)
		order := plaid.CorrectionOrder{OperationID: op}
		check(json.Unmarshal(raw, &order))
		return order
	}
	apply := func(p plaid.CorrectionPreview, op string) plaid.CorrectionReceipt {
		t.Helper()
		receipt, e := corrections.ApplyCorrection(t.Context(), user.ID, orderFor(p, op), p.UndoOf)
		check(e)
		return receipt
	}
	receipt := apply(planned, "offset")
	request("POST", syncPath, "", 204)
	assertLedger("130", 1)
	reverse, err := plaid.NewCorrectionReceipts(db).Preview(t.Context(), user.ID, nil, receipt.ID)
	check(err)
	// A changed source date invalidates a withdrawal even at unchanged quantity.
	targets := []plaid.CorrectionItem{{Action: "withdraw_adjustment", TransactionID: receipt.Changes[0].TransactionID}}
	old, err := corrections.Preview(t.Context(), user.ID, targets, 0)
	check(err)
	move := func(ago int) {
		t.Helper()
		check(db.Model(&plaidsource.Row{}).Where("user_id=? AND id=?", user.ID, planned.Lines[0].SourceID).Update("booked_date", day(ago)).Error)
	}
	move(59)
	if _, err := corrections.WithdrawAdjustments(t.Context(), user.ID, orderFor(old, "stale")); err != plaid.ErrCorrectionConflict {
		t.Fatalf("wrong result after source date changed: %v", err)
	}
	alerts, err := corrections.AdjustmentsToReview(t.Context(), user.ID, account.ID, stable.ID, "", "")
	check(err)
	if len(alerts) != 1 || alerts[0] != targets[0].TransactionID {
		t.Fatalf("wrong alerts %v", alerts)
	}
	move(60)
	apply(reverse, "undo")
	assertLedger(expectedCurrent, 0)

	parsed, err := time.Parse(time.DateOnly, day(61))
	check(err)
	check(db.Create(&model.Price{AssetID: stable.ID, QuoteAssetID: account.PrimaryQuoteAssetID,
		Price: decimal.NewFromFloat(1.25), AsOf: parsed, Source: "manual"}).Error)
	report := func() string {
		return request("GET", "/dashboard/cash-flow?months=4", "", 200).Body.String()
	}
	beforeReport := report()
	beforeHistory := request("GET", "/dashboard/net-worth?months=4", "", 200).Body.String()
	if !strings.Contains(beforeReport, `"outflow":"100"`) || !strings.Contains(beforeReport, `"inflow":"12.5"`) {
		t.Fatalf("cash flow did not value the unit's movements or counted the trade cash leg: %s", beforeReport)
	}

	sourcePath := fmt.Sprintf("/accounts/%d/plaid-sources", account.ID)
	getSources := func() []plaidsource.Row {
		t.Helper()
		var out struct {
			Data []plaidsource.Row `json:"data"`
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
			Data plaidsource.Detail `json:"data"`
		}
		check(json.Unmarshal(request("GET", fmt.Sprintf("%s/%d", sourcePath, source.ID), "", 200).Body.Bytes(), &out))
		archivedRows = append(archivedRows, json.RawMessage(out.Data.Payload))
		if out.Data.Security != "" {
			archivedSecurities[out.Data.Security] = json.RawMessage(out.Data.Security)
		}
		if source.ProviderID == prefix+"-debit" && (len(out.Data.Entries) != 1 || !strings.Contains(out.Data.Payload, "0.123456789012345678")) {
			t.Fatal("the original debit lost precision or its single linked ledger entry")
		}
		if source.BookedDate == day(25) && (source.Outcome != "skipped" || source.Reason == "") {
			t.Fatal("ambiguous transfer did not retain its reason")
		}
	}

	// Model the old entry in a disposable account. Normal sync preserves it;
	// the read-only preview can identify it from the unchanged raw source.
	const note = "fixture owner note"
	check(db.Model(&debit).Updates(map[string]any{"asset_id": account.PrimaryQuoteAssetID, "amount": -104, "notes": note}).Error)
	request("POST", syncPath, "", 204)
	if _, err := corrections.Preview(t.Context(), user.ID, selection, 0); err != plaid.ErrCorrectionSelection {
		t.Fatalf("expected to reject changed source mapping, got %v", err)
	}
	previewURL := fmt.Sprintf("%s/preview?from=%s&to=%s", sourcePath, day(60), day(60))
	var preview struct {
		Data plaid.SourcePreview `json:"data"`
	}
	check(json.Unmarshal(request("GET", previewURL, "", 200).Body.Bytes(), &preview))
	if len(preview.Data.Changes) == 0 || preview.Data.Changes[0].Before == nil ||
		preview.Data.Changes[0].Before.Amount.String() != "-104" ||
		preview.Data.Changes[0].After.Amount.String() != "-80" || preview.Data.Changes[0].After.Symbol != symbols[0] {
		t.Fatalf("the preview did not project the debit from its retained source: %+v", preview.Data)
	}
	check(db.First(&debit, debit.ID).Error)
	if debit.AssetID != account.PrimaryQuoteAssetID || debit.Amount.String() != "-104" || debit.Notes == nil || *debit.Notes != note {
		t.Fatal("sync or preview rewrote an existing ledger entry")
	}
	request("DELETE", fmt.Sprintf("/transactions/%d", debit.ID), "", 204)
	request("POST", syncPath, "", 204)
	check(db.Unscoped().First(&debit, debit.ID).Error)
	if !debit.DeletedAt.Valid || debit.DeletedBy == nil || *debit.DeletedBy != model.DeletedByUser {
		t.Fatal("a sync restored a user-deleted entry")
	}

	// Clear only the derived fixture rows. The real source archive remains
	// intact, and the fixture SDK serves the archived JSON verbatim.
	for _, derived := range []any{&model.Transaction{}, &model.AccountBalanceObservation{}, &model.Position{}} {
		check(db.Unscoped().Where("user_id = ? AND account_id = ?", user.ID, account.ID).Delete(derived).Error)
	}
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
	if report() != beforeReport || request("GET", "/dashboard/net-worth?months=4", "", 200).Body.String() != beforeHistory {
		t.Fatal("replaying the same provider source changed historical balances or cash flow")
	}
	replayed := getSources()
	for i, source := range archive {
		if replayed[i].ID != source.ID || replayed[i].PayloadDigest != source.PayloadDigest {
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
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreateFormFile("file", "fills.csv")
	check(err)
	_, err = fmt.Fprintf(part, "Date,Description,Activity,Asset,Asset Kind,Quantity,Amount\n%s,Trade,buy,%s,crypto,3,-30\n", day(2), symbols[1])
	check(err)
	check(writer.WriteField("commit", "true"))
	check(writer.Close())
	req := httptest.NewRequest("POST", "/api/v1"+detail+"/transactions/import", &form)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.AddCookie(cookie)
	imported := httptest.NewRecorder()
	handler.ServeHTTP(imported, req)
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
	evidencePath := detail + "/transactions/evidence"
	var candidates struct{ Data []service.ActivityEvidence }
	check(json.Unmarshal(request("GET", evidencePath, "", 200).Body.Bytes(), &candidates))
	var decisions []service.EvidenceChoice
	for _, e := range candidates.Data {
		if e.Source != "plaid" || e.Decision != "review" {
			continue
		}
		if len(e.Candidates) != 1 || e.Candidates[0].ID != original.ID || e.Original.Cash == nil || e.Original.Cash.String() != "-30" {
			t.Fatal("missing paired candidate", e)
		}
		decisions = append(decisions, service.EvidenceChoice{ID: e.ID, Version: e.Version, Match: original.ID})
	}
	if len(decisions) != 2 {
		t.Fatalf("wanted two pending fills, got %d", len(decisions))
	}
	decide := func(d service.EvidenceChoice, status int) {
		t.Helper()
		buf, err := json.Marshal(d)
		check(err)
		request("POST", evidencePath, string(buf), status)
	}
	decide(decisions[0], 200)
	decide(decisions[1], 409)
	decisions[1].Match = -1
	decide(decisions[1], 200)
	decide(decisions[1], 409)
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
			if fill.Source == "plaid" && (fill.PlaidTransactionID == nil || leg.PlaidTransactionID == nil || *leg.PlaidTransactionID != *fill.PlaidTransactionID+":cash") {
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
	syncAfterDelete := request("POST", syncPath, "", 502).Body.String()
	if !strings.Contains(syncAfterDelete, "no local account for plaid_account_id") {
		t.Fatalf("expected the disclosed account to stay deleted: %s", syncAfterDelete)
	}
	request("GET", sourcePath, "", 404)
	var retained int64
	check(db.Model(&plaidsource.Row{}).Where("user_id = ? AND account_id = ?", user.ID, account.ID).Count(&retained).Error)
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
