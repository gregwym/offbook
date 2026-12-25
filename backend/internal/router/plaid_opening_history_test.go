package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestPlaidInvestmentHistory_FirstOpening(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := openTestDB(t)
	now := time.Now().UTC()
	localNow := now.In(time.Local)
	stagedOpeningDay := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	recent := month.AddDate(0, -1, 3)
	older := month.AddDate(0, -2, 3)

	for _, test := range []struct {
		name        string
		staged      bool
		unknownCash bool
		holdingCase string
	}{
		{name: "full history on first sync"},
		{name: "old connection with holdings first and history in batches", staged: true},
		{name: "unknown cash stays unobserved", unknownCash: true},
		{name: "missing quantity without cash then recovery", holdingCase: "missing without cash"},
		{name: "missing quantity with zero cash then recovery", holdingCase: "missing with zero cash"},
		{name: "owner match with a reported zero replaces only the current quantity", holdingCase: "zero"},
		{name: "identical source row is counted once", holdingCase: "duplicate"},
		{name: "conflicting source rows stay unobserved even when their values add up", holdingCase: "conflict"},
		{name: "a total and its components are not three positions", holdingCase: "total and parts"},
		{name: "same symbol different securities require a decision", holdingCase: "ambiguous"},
		{name: "unconfirmed split still imports trades", holdingCase: "unconfirmed"},
		{name: "unconfirmed split does not replace a confirmed balance", holdingCase: "later unconfirmed"},
	} {
		name, staged, unknownCash := test.name, test.staged, test.unknownCash
		t.Run(name, func(t *testing.T) {
			zero := test.holdingCase == "zero"
			missingQuantity := test.holdingCase == "missing without cash" || test.holdingCase == "missing with zero cash"
			split := test.holdingCase == "conflict" || test.holdingCase == "total and parts"
			unconfirmed := test.holdingCase == "unconfirmed" || split || test.holdingCase == "ambiguous"
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			prefix := fmt.Sprintf("first-opening-%d", time.Now().UnixNano())
			password := "fixture-opening-pass"
			hash, err := auth.HashPassword(password)
			check(err)
			user := model.User{Email: prefix + "@example.test", PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
			check(db.Create(&user).Error)
			t.Cleanup(func() {
				for _, row := range []any{&model.Session{}, &model.PlaidSyncError{}, &model.Transaction{}, &model.AccountBalanceObservation{}, &model.Position{}, &model.Account{}, &model.PlaidItem{}} {
					check(db.Unscoped().Where("user_id = ?", user.ID).Delete(row).Error)
				}
				check(db.Unscoped().Delete(&user).Error)
				assets := db.Model(&model.Asset{}).Select("id").Where("symbol IN ?", []string{prefix, prefix + "-B"})
				check(db.Where("asset_id IN (?)", assets).Delete(&model.Price{}).Error)
				check(db.Where("symbol IN ?", []string{prefix, prefix + "-B"}).Delete(&model.Asset{}).Error)
			})

			itemID, accountID := prefix+"-item", prefix+"-portfolio"
			item := map[string]any{"item_id": itemID, "products": []string{"investments"}, "consented_products": []string{"investments"}}
			firstSecurity, otherSecurity, cash := "first-stock", "other-stock", "cash"
			security := func(id, ticker, kind string) map[string]any {
				return map[string]any{"security_id": id, "ticker_symbol": ticker, "isin": "XS0000000001", "type": kind, "iso_currency_code": "USD"}
			}
			securities := []any{security(firstSecurity, prefix, "equity"), security(otherSecurity, prefix, "equity"), security(cash, "USD", "cash")}
			if zero {
				securities[1] = security(otherSecurity, prefix+"-B", "equity")
				securities[1].(map[string]any)["isin"] = "XS0000000002"
			}
			if test.holdingCase == "ambiguous" {
				securities[1].(map[string]any)["isin"] = "XS0000000002"
			}
			holding := func(id string, quantity, price int) map[string]any {
				return map[string]any{"security_id": id, "account_id": accountID, "quantity": quantity, "institution_price": price, "institution_value": quantity * price, "iso_currency_code": "USD"}
			}
			trade := func(id, security string, date time.Time) map[string]any {
				return map[string]any{"investment_transaction_id": prefix + id, "account_id": accountID, "security_id": security,
					"type": "buy", "subtype": "buy", "date": date.Format(time.DateOnly), "quantity": 2, "amount": 20, "price": 10, "name": id, "iso_currency_code": "USD"}
			}
			var phase atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				step := phase.Load()
				cashQuantity := 0
				if staged && step >= 2 {
					cashQuantity = 10
				}
				total, shares := 100+cashQuantity, 10
				if zero {
					total = 120
					if step > 0 {
						total, shares = 20, 0
					}
				}
				if unknownCash || test.holdingCase == "unconfirmed" || (test.holdingCase == "later unconfirmed" && step >= 4) {
					total = 101
				}
				account := map[string]any{"account_id": accountID, "name": "Synthetic brokerage", "type": "investment", "subtype": "brokerage",
					"balances": map[string]any{"current": total, "iso_currency_code": "USD"}}
				response := map[string]any{"request_id": "fixture", "item": item, "accounts": []any{account}}
				switch r.URL.Path {
				case "/item/public_token/exchange":
					response["item_id"], response["access_token"] = itemID, "synthetic-access"
				case "/item/get", "/accounts/get":
				case "/investments/holdings/get":
					cashHolding := holding(cash, cashQuantity, 1)
					if unknownCash {
						cashHolding["quantity"], cashHolding["institution_value"] = nil, nil
					}
					holdings := []any{holding(firstSecurity, 4, 10), holding(otherSecurity, 6, 10), cashHolding}
					switch {
					case zero:
						holdings = []any{holding(firstSecurity, shares, 10), holding(otherSecurity, 2, 10), cashHolding}
					case missingQuantity && step < 4:
						stock := holding(firstSecurity, 10, 10)
						stock["quantity"] = nil
						holdings = []any{stock}
						if test.holdingCase == "missing with zero cash" {
							holdings = append(holdings, cashHolding)
						}
					case unknownCash:
						holdings = []any{holding(firstSecurity, 10, 10), cashHolding}
					case test.holdingCase == "duplicate":
						holdings = []any{holding(firstSecurity, 10, 10), holding(firstSecurity, 10, 10), cashHolding}
					case test.holdingCase == "total and parts":
						holdings = []any{holding(firstSecurity, 10, 10), holding(firstSecurity, 4, 10), holding(firstSecurity, 6, 10), cashHolding}
					case test.holdingCase == "conflict":
						holdings[1] = holding(firstSecurity, 6, 10)
					case test.holdingCase == "later unconfirmed" && step >= 4:
						holdings[0] = holding(firstSecurity, 4, 20)
						holdings[1] = holding(otherSecurity, 8, 30)
					}
					if step%2 == 1 {
						slices.Reverse(holdings)
					}
					response["securities"], response["holdings"] = securities, holdings
				case "/investments/transactions/get":
					if staged && step < 2 {
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(map[string]string{"error_type": "ITEM_ERROR", "error_code": "PRODUCT_NOT_READY"})
						return
					}
					rows := []any{trade("recent", otherSecurity, recent)}
					if !staged || step >= 3 {
						rows = append(rows, trade("older", firstSecurity, older))
					}
					if staged && step >= 4 {
						rows = append([]any{trade("same-day late history", firstSecurity, now)}, rows...)
					}
					response["securities"], response["investment_transactions"], response["total_investment_transactions"] = securities, rows, len(rows)
				default:
					t.Errorf("unexpected upstream path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				check(json.NewEncoder(w).Encode(response))
			}))
			t.Cleanup(upstream.Close)

			app := router.New(config.Config{SessionSecret: "fixture-session", PlaidClientID: "fixture", PlaidSecret: "fixture", PlaidEnv: upstream.URL, PlaidTokenKey: make([]byte, 32)}, db)
			var session *http.Cookie
			call := func(method, path, body string, status int) *httptest.ResponseRecorder {
				t.Helper()
				request := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				if session != nil {
					request.AddCookie(session)
				}
				reply := httptest.NewRecorder()
				app.ServeHTTP(reply, request)
				if reply.Code != status {
					t.Fatalf("%s %s got %d want %d: %s", method, path, reply.Code, status, reply.Body)
				}
				return reply
			}
			session = call(http.MethodPost, "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, user.Email, password), 200).Result().Cookies()[0]
			call(http.MethodPost, "/plaid/link/exchange", `{"public_token":"synthetic-public"}`, 201)
			itemPath := "/plaid/items/" + itemID
			sync := func() { call(http.MethodPost, itemPath+"/sync", "", 204) }
			if staged {
				call(http.MethodPost, itemPath+"/sync", "", 204)
				check(db.Model(&model.PlaidItem{}).Where("user_id = ? AND plaid_item_id = ?", user.ID, itemID).
					Update("investment_transactions_enabled", false).Error)
				sync()
				phase.Store(1)
				sync()
				phase.Store(2)
				sync()
				phase.Store(3)
				sync()
			} else {
				sync()
			}
			var account model.Account
			check(db.First(&account, "user_id = ? AND plaid_account_id = ?", user.ID, accountID).Error)
			readAccount := func() service.AccountResponse {
				var reply struct{ Data service.AccountResponse }
				check(json.Unmarshal(call(http.MethodGet, fmt.Sprintf("/accounts/%d", account.ID), "", 200).Body.Bytes(), &reply))
				return reply.Data
			}
			if zero {
				before := readAccount()
				if before.Balance.String() != "120" || len(before.HoldingSources) != 2 {
					t.Fatalf("expected two holdings worth 120: %+v", before)
				}
				for _, holding := range before.HoldingSources {
					if holding.AutomaticID == nil {
						t.Fatal("expected a match for each security")
					}
					check(db.Create(&model.Price{AssetID: *holding.AutomaticID, QuoteAssetID: account.PrimaryQuoteAssetID, Price: decimal.NewFromInt(10), AsOf: older, Source: "plaid"}).Error)
				}
				source := before.HoldingSources[0]
				if source.Symbol != prefix {
					t.Fatalf("missing first security: %+v", source)
				}
				choice, err := json.Marshal(service.HoldingChoice{ID: source.ID, AsOf: source.AsOf, AssetID: source.AutomaticID})
				check(err)
				call(http.MethodPut, fmt.Sprintf("/accounts/%d/holding-choice", account.ID), string(choice), 204)
				for step := int32(1); step <= 2; step++ {
					phase.Store(step)
					sync()
					view := readAccount()
					if len(view.HoldingSources) != 2 {
						t.Fatalf("missing holding sources: %+v", view.HoldingSources)
					}
					a := view.HoldingSources[0]
					if a.ChosenAssetID == nil || *a.ChosenAssetID != *source.AutomaticID || a.Quantity == nil || !a.Quantity.IsZero() || a.Ledger == nil || a.Ledger.String() != "10" {
						t.Fatalf("expected saved choice, reported zero and ledger 10: %+v", a)
					}
					var summary struct{ Data service.DashboardSummary }
					check(json.Unmarshal(call(http.MethodGet, "/dashboard/summary", "", 200).Body.Bytes(), &summary))
					var history struct{ Data []service.NetWorthPoint }
					check(json.Unmarshal(call(http.MethodGet, "/dashboard/net-worth?"+testutil.LastMonths(1), "", 200).Body.Bytes(), &history))
					if view.Balance.String() != "20" || view.Positions == nil || len(*view.Positions) != 1 || (*view.Positions)[0].Symbol != prefix+"-B" ||
						summary.Data.NetWorth != "20" || len(history.Data) != 2 || history.Data[0].Total != "120" || history.Data[1].Total != "20" {
						t.Errorf("step %d: account=%s net worth=%s history=%+v, want 20, 20 and [120, 20]", step, view.Balance, summary.Data.NetWorth, history.Data)
					}
				}
				return
			}
			if missingQuantity {
				items := call(http.MethodGet, "/plaid/items", "", 200)
				if !strings.Contains(items.Body.String(), `"last_sync_status":"ok_with_errors"`) {
					t.Fatal("missing quantity should warn without losing trades")
				}
				var legs int64
				check(db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", account.ID, model.KindTradeLeg).Count(&legs).Error)
				var reports []model.AccountBalanceObservation
				check(db.Where("account_id = ?", account.ID).Find(&reports).Error)
				if legs != 4 {
					t.Fatalf("got %d trade legs before recovery, want 4", legs)
				}
				if test.holdingCase == "missing with zero cash" {
					if len(reports) != 1 || reports[0].AssetID != account.PrimaryQuoteAssetID || !reports[0].ObservedQuantity.IsZero() {
						t.Fatalf("expected only the reported cash zero, got %v", reports)
					}
				} else if len(reports) != 0 {
					t.Fatalf("unexpected first reports: %v", reports)
				}
			}
			for step := int32(4); step <= 5; step++ {
				phase.Store(step)
				sync()
				wantStatus := "ok"
				if unknownCash || (unconfirmed && !split) || test.holdingCase == "later unconfirmed" {
					wantStatus = "ok_with_errors"
				}
				items := call(http.MethodGet, "/plaid/items", "", 200)
				if !strings.Contains(items.Body.String(), `"last_sync_status":"`+wantStatus+`"`) {
					t.Errorf("snapshot %d: expected %s in Linked Institutions", step, wantStatus)
				}
				if test.holdingCase == "later unconfirmed" {
					if current := readAccount().Balance; !current.Equal(decimal.NewFromInt(100)) {
						t.Fatalf("unconfirmed quotes changed the account balance on snapshot %d: %s, want 100", step, current)
					}
				}
			}

			var stock model.Asset
			check(db.First(&stock, "symbol = ?", prefix).Error)
			check(db.Create(&model.Price{AssetID: stock.ID, QuoteAssetID: account.PrimaryQuoteAssetID, Price: decimal.NewFromInt(10), AsOf: older, Source: "plaid"}).Error)

			var listed struct{ Data []model.Transaction }
			check(json.Unmarshal(call(http.MethodGet, fmt.Sprintf("/transactions?account_id=%d", account.ID), "", 200).Body.Bytes(), &listed))
			opening := make(map[int64]decimal.Decimal)
			adjustments := 0
			stockTraded := decimal.Zero
			for _, row := range listed.Data {
				switch row.Kind {
				case model.KindTradeLeg:
					if row.AssetID == stock.ID && row.Source == "plaid" {
						stockTraded = stockTraded.Add(row.Amount)
					}
				case model.KindOpeningBalance:
					if _, exists := opening[row.AssetID]; exists || (!staged && !row.TransactionDate.Equal(older)) || (staged && !row.TransactionDate.Equal(stagedOpeningDay)) || row.CausedByObservationID == nil || row.Source != "system" {
						t.Fatalf("unexpected opening balance: %+v", row)
					}
					opening[row.AssetID] = row.Amount
				case model.KindAdjustment:
					adjustments++
				}
			}
			wantAdjustments, latestTotal := 0, "100"
			pastTotal, wantCashOpening, openingCount := "100", decimal.NewFromInt(40), 2
			tradeLegs, wantStockOpening := 4, decimal.NewFromInt(6)
			if staged {
				tradeLegs, wantStockOpening, wantCashOpening, openingCount = 6, decimal.NewFromInt(10), decimal.Zero, 1
			}
			if unknownCash {
				pastTotal, latestTotal, wantCashOpening, openingCount = "60", "60", decimal.Zero, 1
			}
			if unconfirmed {
				pastTotal, latestTotal, wantStockOpening, openingCount = "40", "40", decimal.Zero, 1
				if _, found := opening[stock.ID]; found {
					t.Fatal("unconfirmed balance generated an opening")
				}
			}
			if adjustments != wantAdjustments || len(listed.Data) != tradeLegs+openingCount+wantAdjustments || !opening[stock.ID].Equal(wantStockOpening) || !opening[account.PrimaryQuoteAssetID].Equal(wantCashOpening) {
				t.Fatalf("wrong first-import ledger: %d rows, openings %v, %d adjustments", len(listed.Data), opening, adjustments)
			}
			var reconciliation struct{ Data service.ReconciliationReport }
			check(json.Unmarshal(call(http.MethodGet, fmt.Sprintf("/accounts/%d/reconciliation", account.ID), "", 200).Body.Bytes(), &reconciliation))
			stockSnapshots := make(map[time.Time]bool)
			for _, cp := range reconciliation.Data.Checkpoints {
				if unknownCash && cp.AssetID == account.PrimaryQuoteAssetID {
					t.Fatal("an unknown cash balance was recorded as an observation")
				}
				if cp.AssetID == stock.ID {
					if unconfirmed || !cp.ObservedQuantity.Equal(decimal.NewFromInt(10)) || stockSnapshots[cp.AsOf] {
						t.Fatalf("unexpected confirmed balance: %+v", cp)
					}
					stockSnapshots[cp.AsOf] = true
				}
				if !cp.Ledger.Add(cp.Difference).Equal(cp.ObservedQuantity) {
					t.Fatalf("ledger does not match the original observation: %+v", cp)
				}
			}
			if test.holdingCase == "later unconfirmed" && len(stockSnapshots) != 1 {
				t.Fatalf("expected only the original confirmed observation, got %d", len(stockSnapshots))
			}
			if staged {
				// Ten current shares, even though delayed trades add six more to
				// the opening on the ledger. Keep the ledger cash and past months.
				latestTotal = "40"
			}
			if split {
				latestTotal = "100"
			}
			var history struct{ Data []service.NetWorthPoint }
			check(json.Unmarshal(call(http.MethodGet, "/dashboard/net-worth?"+testutil.LastMonths(2), "", 200).Body.Bytes(), &history))
			if len(history.Data) != 3 || history.Data[0].Total != pastTotal || history.Data[1].Total != pastTotal || history.Data[2].Total != latestTotal {
				t.Fatalf("wrong month-end history: %+v", history.Data)
			}
			if unconfirmed {
				// Isolate quantity from the age of the last trade quote.
				check(db.Create(&model.Price{AssetID: stock.ID, QuoteAssetID: account.PrimaryQuoteAssetID, Price: decimal.NewFromInt(10), AsOf: time.Now().UTC(), Source: "manual"}).Error)
			}
			accountView := readAccount()
			if test.holdingCase == "ambiguous" {
				if len(accountView.HoldingSources) != 2 || accountView.HoldingSources[0].TargetID != nil || accountView.HoldingSources[1].TargetID != nil {
					t.Fatal("homonyms merged")
				}
			}
			wantCurrent := latestTotal
			if unknownCash {
				if history.Data[2].Complete || !accountView.Unconfirmed || accountView.BalanceComplete {
					t.Fatal("missing cash marked complete")
				}
			}
			if split {
				wantCurrent = "100"
				if accountView.Positions == nil || len(*accountView.Positions) != 1 || (*accountView.Positions)[0].Quantity.String() != "10" || !accountView.BalanceComplete || !stockTraded.Equal(decimal.NewFromInt(4)) {
					t.Fatalf("expected current 10 on ledger 4: %+v", accountView)
				}
			} else if unconfirmed {
				wantCurrent = "40"
				if history.Data[2].Complete || accountView.BalanceComplete || accountView.Positions == nil ||
					len(*accountView.Positions) != 1 || !(*accountView.Positions)[0].Unconfirmed || !accountView.Unconfirmed || !stockTraded.Equal(decimal.NewFromInt(4)) {
					t.Fatal("unconfirmed holdings must not appear as a confirmed position, but their trades must be imported")
				}
			}
			if accountView.Balance.String() != wantCurrent {
				t.Fatalf("current balance = %s, want %s", accountView.Balance, wantCurrent)
			}
		})
	}
}
