package plaid_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func TestBrokerageRoundedSales(t *testing.T) {
	for _, scenario := range []string{"first sync", "existing sales", "short sale", "reported short", "missing price"} {
		t.Run(scenario, func(t *testing.T) {
			g := openPlaidTestDB(t)
			ctx := context.Background()
			uid := seedPlaidTestUser(t, g)
			const id = "rounding-broker"
			first := "SIMSALEA"
			if scenario == "reported short" {
				first = "SIMSHORT"
			}
			now := time.Now().UTC()
			security := func(symbol, kind string) map[string]any {
				return map[string]any{"security_id": symbol, "ticker_symbol": symbol, "type": kind, "iso_currency_code": "USD"}
			}
			holding := func(symbol string, qty int, price, value any) map[string]any {
				return map[string]any{"account_id": id, "security_id": symbol, "quantity": qty, "institution_price": price, "institution_value": value, "iso_currency_code": "USD"}
			}
			trade := func(symbol, kind, subtype string, qty, days int) map[string]any {
				return map[string]any{
					"account_id": id, "security_id": symbol, "investment_transaction_id": kind + symbol,
					"type": kind, "subtype": subtype, "quantity": qty, "amount": qty, "price": 1,
					"date": now.AddDate(0, 0, -days).Format(time.DateOnly), "name": kind, "iso_currency_code": "USD",
				}
			}
			securities := []any{security("USD", "cash"), security("SIMKEEP", "equity"), security(first, "equity"), security("SIMSALEB", "equity"), security("SIMNOPRICE", "equity")}
			var stage atomic.Value
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				step := stage.Load().(string)
				total := json.Number("112.35")
				holdings := []any{holding("USD", 100, 1, 100), holding("SIMKEEP", 1, json.Number("12.348"), json.Number("12.348"))}
				subtype := "sell"
				switch scenario {
				case "short sale":
					subtype = "sell short"
				case "reported short":
					total = "109.35"
					holdings = append(holdings, holding(first, -3, 1, -3))
				case "missing price":
					total = "113.35"
					holdings = append(holdings, holding("SIMNOPRICE", 1, nil, 1))
				}
				switch step {
				case "precise":
					total = "112.350000000000000001"
				case "mismatch":
					total = "112.34"
				case "missing value":
					holdings = append(holdings, holding("SIMNOPRICE", 0, nil, nil))
				case "missing cash":
					total, holdings = "12.35", holdings[1:]
				}
				acct := map[string]any{
					"account_id": id, "type": "investment", "subtype": "brokerage", "name": "Broker",
					"balances": map[string]any{"current": total, "available": 100, "iso_currency_code": "USD"},
				}
				response := map[string]any{"accounts": []any{acct}, "item": map[string]any{"item_id": "review", "products": []string{"investments"}}, "request_id": "fixture"}
				switch r.URL.Path {
				case "/accounts/get":
				case "/investments/holdings/get":
					response["holdings"], response["securities"] = holdings, securities
				case "/investments/transactions/get":
					rows := []any{trade(first, "sell", subtype, -3, 3), trade("SIMSALEB", "sell", "sell", -7, 4)}
					if step == "empty history" {
						rows = []any{}
					}
					if step == "backfill" {
						rows = append(rows, trade(first, "buy", "buy", 3, 8), trade("SIMSALEB", "buy", "buy", 2, 8))
					}
					response["investment_transactions"], response["total_investment_transactions"], response["securities"] = rows, len(rows), securities
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(response)
			}))
			t.Cleanup(server.Close)
			svc, _ := brokerageServices(t, g, uid, server.URL)
			accounts := repository.NewAccountRepository(g)
			assets := repository.NewAssetRepository(g)
			positions := repository.NewCurrentPositionRepository(g)
			prices := valuation.NewService(positions, repository.NewPriceRepository(g), assets, accounts)
			detail := service.NewAccountService(g, accounts, assets, positions).WithValuation(prices)
			dashboard := service.NewDashboardService(repository.NewDashboardRepository(g), repository.NewTransactionRepository(g), repository.NewUserRepository(g), prices).WithAssetRepo(assets)
			syncAndCheck := func(step, one, two, value string, unconfirmed bool, missing string) {
				t.Helper()
				stage.Store(step)
				if err := svc.SyncItem(ctx, uid, "review"); err != nil {
					t.Fatal(err)
				}
				account, err := accounts.FindByPlaidAccountID(ctx, uid, id)
				if err != nil {
					t.Fatal(err)
				}
				for symbol, want := range map[string]string{first: one, "SIMSALEB": two} {
					asset, err := assets.GetBySymbolKind(ctx, symbol, model.AssetKindEquity)
					if err != nil {
						t.Fatal(err)
					}
					var pos model.Position
					if err := g.Where("account_id=? AND asset_id=?", account.ID, asset.ID).First(&pos).Error; err != nil {
						t.Fatal(err)
					}
					var rows []model.Transaction
					if err := g.Where("account_id=? AND asset_id=?", account.ID, asset.ID).Order("transaction_date,kind,id").Find(&rows).Error; err != nil {
						t.Fatal(err)
					}
					got := ""
					for _, row := range rows {
						if row.Kind == model.KindOpeningBalance {
							if row.CausedByObservationID == nil || row.Source != "system" || !row.TransactionDate.Equal(rows[0].TransactionDate) {
								t.Fatalf("%s: opening lacks evidence", step)
							}
							got += "opening " + row.Amount.String() + " "
						} else if row.Kind == model.KindTradeLeg {
							got += "trade " + row.Amount.String() + " "
						} else {
							t.Fatalf("unexpected %s", row.Kind)
						}
					}
					got += "held " + pos.Quantity.String()
					if got != want {
						t.Errorf("%s %s: %s, want %s", step, symbol, got, want)
					}
				}
				view, err := detail.GetResponse(ctx, uid, account.ID)
				if err != nil {
					t.Fatal(err)
				}
				summary, err := dashboard.Summarize(ctx, uid, service.PeriodCurrentMonth)
				if err != nil {
					t.Fatal(err)
				}
				complete := !unconfirmed && missing == ""
				if view.Balance.String() != value || view.BalanceComplete != complete || view.Unconfirmed != unconfirmed || summary.NetWorth != value || summary.NetWorthComplete != complete {
					t.Errorf("%s: account %s complete=%t unconfirmed=%t net worth %s complete=%t", step, view.Balance, view.BalanceComplete, view.Unconfirmed, summary.NetWorth, summary.NetWorthComplete)
				}
				for _, list := range [][]service.UnpricedAsset{view.UnpricedAssets, summary.NetWorthUnpriced} {
					if (missing == "" && len(list) != 0) || (missing != "" && (len(list) != 1 || list[0].Symbol != missing)) {
						t.Errorf("%s: price prompts %+v, want %q", step, list, missing)
					}
				}
			}
			const closedOne = "opening 3 trade -3 held 0"
			const closedTwo = "opening 7 trade -7 held 0"
			switch scenario {
			case "short sale", "reported short":
				reported := scenario == "reported short"
				value := "112.348"
				if reported {
					value = "109.348"
				}
				for _, step := range []string{"first", "empty history"} {
					syncAndCheck(step, "trade -3 held -3", closedTwo, value, !reported, "")
				}
				return
			case "missing price":
				syncAndCheck("first", closedOne, closedTwo, "112.348", false, "SIMNOPRICE")
				return
			case "existing sales":
				for _, step := range []string{"mismatch", "precise", "missing value", "missing cash"} {
					syncAndCheck(step, "trade -3 held -3", "trade -7 held -7", "112.348", true, "")
				}
				syncAndCheck("empty history", closedOne, closedTwo, "112.348", false, "")
			default:
				syncAndCheck("first", closedOne, closedTwo, "112.348", false, "")
			}
			syncAndCheck("replay", closedOne, closedTwo, "112.348", false, "")
			for range 2 {
				syncAndCheck("backfill", "opening 0 trade 3 trade -3 held 0", "opening 5 trade 2 trade -7 held 0", "112.348", false, "")
			}
		})
	}
}
