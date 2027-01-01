package plaid_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
)

// A bank that counts a split without listing it gets the entry from the app at
// the end of either kind of sync. When it lists the split later, its own entry
// takes the place of that one.
func TestSync_SplitTheBankDidNotList(t *testing.T) {
	for _, mode := range []string{"combined", "holdings only"} {
		t.Run(mode, func(t *testing.T) {
			g := openPlaidTestDB(t)
			userID := seedPlaidTestUser(t, g)
			today := time.Now().UTC().Format(time.DateOnly)
			var split, listed atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				const id = "split-broker"
				units, price := 21, 80
				if split.Load() {
					units, price = 168, 10
				}
				securities := []any{
					map[string]any{"security_id": "cash", "ticker_symbol": "USD", "type": "cash", "iso_currency_code": "USD"},
					map[string]any{"security_id": "stock", "ticker_symbol": "SIMSPLIT", "type": "equity", "iso_currency_code": "USD"},
				}
				response := map[string]any{
					"accounts": []any{map[string]any{"account_id": id, "name": "Broker", "type": "investment", "subtype": "brokerage",
						"balances": map[string]any{"current": 1780, "iso_currency_code": "USD"}}},
					"item": map[string]any{"item_id": "review", "products": []string{"investments"}}, "request_id": "test", "securities": securities,
				}
				switch r.URL.Path {
				case "/accounts/get":
				case "/investments/transactions/get":
					trades := []any{}
					if listed.Load() {
						trades = append(trades, map[string]any{"investment_transaction_id": "split-1", "account_id": id, "security_id": "stock", "date": today,
							"name": "Stock split", "quantity": 147, "amount": 0, "price": 0, "fees": 0, "type": "transfer", "subtype": "split", "iso_currency_code": "USD"})
					}
					response["investment_transactions"], response["total_investment_transactions"] = trades, len(trades)
				case "/investments/holdings/get":
					response["holdings"] = []any{
						map[string]any{"account_id": id, "security_id": "cash", "quantity": 100, "institution_price": 1, "institution_value": 100, "iso_currency_code": "USD"},
						map[string]any{"account_id": id, "security_id": "stock", "quantity": units, "institution_price": price, "institution_value": 1680, "iso_currency_code": "USD"},
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(response)
			}))
			t.Cleanup(server.Close)
			svc, _ := brokerageServices(t, g, userID, server.URL)
			sync := func(holdingsOnly bool) {
				t.Helper()
				var err error
				if holdingsOnly {
					_, err = svc.SyncHoldings(t.Context(), userID, "review")
				} else {
					err = svc.SyncItem(t.Context(), userID, "review")
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			sync(false)
			var opening model.Transaction
			if err := g.Where("user_id = ? AND kind = ? AND amount = 21", userID, model.KindOpeningBalance).First(&opening).Error; err != nil {
				t.Fatal(err)
			}
			if err := g.Exec("INSERT INTO stock_splits (asset_id, effective_on, units_after, units_before) VALUES (?, ?, 8, 1)", opening.AssetID, today).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { g.Exec("DELETE FROM stock_splits WHERE asset_id = ?", opening.AssetID) })
			check := func(step string, source string) {
				t.Helper()
				var rows []model.Transaction
				if err := g.Where("account_id = ? AND asset_id = ? AND id <> ?", opening.AccountID, opening.AssetID, opening.ID).Find(&rows).Error; err != nil {
					t.Fatal(err)
				}
				var held model.Position
				if err := g.Where("account_id = ? AND asset_id = ?", opening.AccountID, opening.AssetID).First(&held).Error; err != nil {
					t.Fatal(err)
				}
				if len(rows) != 1 || rows[0].Source != source || rows[0].Amount.String() != "147" || held.Quantity.String() != "168" {
					t.Errorf("%s: %s units and %+v, want 168 and one entry from %s", step, held.Quantity, rows, source)
				}
			}
			split.Store(true)
			sync(mode == "holdings only")
			check("reported", "system")
			sync(mode == "holdings only")
			check("again", "system")
			listed.Store(true)
			sync(false)
			check("listed", "plaid")
			sync(mode == "holdings only")
			check("listed again", "plaid")
		})
	}
}
