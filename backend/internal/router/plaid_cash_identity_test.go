package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestPlaidCashIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	recent := month.AddDate(0, -1, 3)
	older := month.AddDate(0, -2, 3)

	for _, variant := range []string{"existing split cash", "new account"} {
		t.Run(variant, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			prefix := fmt.Sprintf("cash-identity-%d", time.Now().UnixNano())
			password := "fixture-opening-pass"
			hash, err := auth.HashPassword(password)
			check(err)
			user := model.User{Email: prefix + "@example.test", PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
			check(db.Create(&user).Error)
			itemID, accountID := prefix+"-item", prefix+"-portfolio"
			item := map[string]any{"item_id": itemID, "products": []string{"investments"}, "consented_products": []string{"investments"}}

			legacy := variant == "existing split cash"
			var phase atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")

				ticker, quantity, total := "CUR:USD", 0.0045, 125.0045
				if phase.Load() == 2 {
					ticker = "USD"
					if legacy {
						// A transient discrepancy while the split awaits repair.
						quantity, total = 1.0045, 126.0045
					}
				}
				account := map[string]any{"account_id": accountID, "name": "Synthetic brokerage", "type": "investment", "subtype": "brokerage",
					"balances": map[string]any{"current": total, "iso_currency_code": "USD"}}
				granted := item
				if phase.Load() == 0 {
					granted = map[string]any{"item_id": itemID, "products": []string{"transactions"}, "consented_products": []string{"transactions"}}
				}
				response := map[string]any{"request_id": "fixture", "item": granted, "accounts": []any{account}}
				securities := []any{map[string]any{"security_id": "same-cash", "type": "cash", "iso_currency_code": "USD", "ticker_symbol": ticker},
					map[string]any{"security_id": "coin", "type": "cryptocurrency", "iso_currency_code": "USD", "ticker_symbol": "USDC", "is_cash_equivalent": true}}
				switch r.URL.Path {
				case "/item/public_token/exchange":
					response["item_id"], response["access_token"] = itemID, "synthetic-access"
				case "/item/get", "/accounts/get":
				case "/investments/holdings/get":
					response["securities"] = securities
					response["holdings"] = []any{
						map[string]any{"security_id": "same-cash", "account_id": accountID, "quantity": quantity, "institution_price": 1, "institution_value": quantity, "iso_currency_code": "USD"},
						map[string]any{"security_id": "coin", "account_id": accountID, "quantity": 125, "institution_price": 1, "institution_value": 125, "iso_currency_code": "USD"}}
				case "/investments/transactions/get":
					rows := []any{
						map[string]any{"investment_transaction_id": prefix + "cash", "security_id": "same-cash", "account_id": accountID, "type": "cash", "subtype": "deposit", "date": older.Format(time.DateOnly), "quantity": 100, "amount": -100, "price": 1, "fees": 0, "name": "deposit", "iso_currency_code": "USD"},
						map[string]any{"investment_transaction_id": prefix + "buy", "security_id": "coin", "account_id": accountID, "type": "buy", "subtype": "buy", "date": recent.Format(time.DateOnly), "quantity": 125, "amount": 125, "price": 1, "fees": 0, "name": "buy", "iso_currency_code": "USD"}}
					response["securities"], response["investment_transactions"], response["total_investment_transactions"] = securities, rows, len(rows)
				default:
					t.Errorf("unexpected upstream path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Error(err)
				}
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

			// The account exists before the bank shares its holdings.
			sync()
			var account model.Account
			check(db.First(&account, "user_id = ? AND plaid_account_id = ?", user.ID, accountID).Error)
			cashID := account.PrimaryQuoteAssetID
			wantOpening := "25.0045"
			var soldID int64
			if legacy {
				old, err := repository.NewAssetRepository(db).EnsureBySymbolKind(t.Context(), "CUR:USD", model.AssetKindFiat, "Cash")
				check(err)
				cashID, wantOpening = old.ID, "0.0045"
				obs := model.AccountBalanceObservation{UserID: user.ID, AccountID: account.ID, AssetID: cashID, ObservedQuantity: decimal.RequireFromString(wantOpening), Source: "plaid", AsOf: now.Add(-time.Hour)}
				check(db.Create(&obs).Error)
				check(db.Create(&model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: cashID, Amount: obs.ObservedQuantity, Kind: model.KindOpeningBalance, TransactionDate: obs.AsOf, Source: "system", CausedByObservationID: &obs.ID}).Error)
				check(db.Create(&model.Position{UserID: user.ID, AccountID: account.ID, AssetID: cashID, Quantity: obs.ObservedQuantity}).Error)

				// A stale position after a sale still needs the complete snapshot.
				sold, err := repository.NewAssetRepository(db).EnsureBySymbolKind(t.Context(), "SOLD", model.AssetKindEquity, "Sold")
				check(err)
				soldID = sold.ID
				for _, amount := range []int64{4, -4} {
					id := fmt.Sprintf("%s-stock-%d", prefix, amount)
					leg := model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: soldID,
						Amount: decimal.NewFromInt(amount), Kind: model.KindTradeLeg, TransactionDate: recent, Source: "plaid"}
					check(db.Create(&leg).Error)
					testutil.SeedBankRecord(t, db, &leg, id)
				}
				check(db.Create(&model.Position{UserID: user.ID, AccountID: account.ID, AssetID: soldID, Quantity: decimal.NewFromInt(4)}).Error)
			}
			for pass := 1; pass <= 3; pass++ {
				phase.Store(int32(pass))
				sync()
				if legacy {
					var sold model.Position
					check(db.First(&sold, "account_id = ? AND asset_id = ?", account.ID, soldID).Error)
					if !sold.Quantity.IsZero() {
						t.Errorf("sync %d: sold position still has %s shares", pass, sold.Quantity)
					}
				}
				var coin model.Asset
				check(db.First(&coin, "symbol = ? AND kind = ?", "USDC", model.AssetKindCrypto).Error)
				var listed struct{ Data []model.Transaction }
				check(json.Unmarshal(call(http.MethodGet, fmt.Sprintf("/transactions?account_id=%d", account.ID), "", 200).Body.Bytes(), &listed))
				openings := 0
				for _, row := range listed.Data {
					switch row.Kind {
					case model.KindAdjustment:
						t.Fatalf("sync %d generated adjustment %s", pass, row.Amount)
					case model.KindOpeningBalance:
						if row.AssetID == coin.ID && row.Amount.IsZero() {
							continue
						}
						openings++
						if row.AssetID != cashID || row.Amount.String() != wantOpening {
							t.Fatalf("sync %d opening asset=%d amount=%s, want asset=%d amount=%s", pass, row.AssetID, row.Amount, cashID, wantOpening)
						}
					}
				}
				if openings != 1 {
					t.Fatalf("sync %d: got %d cash openings", pass, openings)
				}
				var held model.Position
				check(db.First(&held, "account_id = ? AND asset_id = ?", account.ID, coin.ID).Error)
				if held.Quantity.String() != "125" {
					t.Fatalf("USDC position = %s", held.Quantity)
				}
				observations, err := repository.NewBalanceObservationRepository(db).ListByAccountAsset(t.Context(), user.ID, account.ID, cashID)
				check(err)
				wantCount, wantReport := pass, "0.0045"
				if legacy {
					wantCount++
					if pass == 2 {
						wantReport = "1.0045"
					}
				}
				if len(observations) != wantCount || observations[0].ObservedQuantity.String() != wantReport {
					t.Fatalf("sync %d: want %d cash observations, latest %s, got %+v", pass, wantCount, wantReport, observations)
				}
			}
			if legacy {
				return
			}
			var coin model.Asset
			check(db.First(&coin, "symbol = ? AND kind = ?", "USDC", model.AssetKindCrypto).Error)
			check(db.Create(&model.Price{AssetID: coin.ID, QuoteAssetID: account.PrimaryQuoteAssetID, Price: decimal.NewFromInt(1), AsOf: recent, Source: "plaid"}).Error)
			var history struct{ Data []service.NetWorthPoint }
			check(json.Unmarshal(call(http.MethodGet, "/dashboard/net-worth?"+testutil.LastMonths(2), "", 200).Body.Bytes(), &history))
			var summary struct{ Data service.AccountResponse }
			check(json.Unmarshal(call(http.MethodGet, fmt.Sprintf("/accounts/%d", account.ID), "", 200).Body.Bytes(), &summary))
			if !summary.Data.BalanceComplete || summary.Data.Balance.String() != "125.0045" || len(history.Data) != 3 {
				t.Fatalf("balance=%s complete=%v history=%+v", summary.Data.Balance, summary.Data.BalanceComplete, history.Data)
			}
			for _, point := range history.Data {
				if point.Total != summary.Data.Balance.String() {
					t.Fatalf("month-end differs from fixed-price account balance: %+v", point)
				}
			}
		})
	}
}
