package mcptools_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// A security the bank reports in several rows is one merged holding. Its cost is
// the bank's when every row has one, else the ledger's when it holds the same
// units, else unknown. Investments, the account page and MCP agree (#1261).
func TestMergedHoldingCost_SameOnEverySurface(t *testing.T) {
	for _, tc := range []struct {
		name, parts, quantity string
		want                  string // empty when unknown
	}{
		{"bank without a cost uses the ledger", `[{"quantity":"60"},{"quantity":"40"}]`, "100", "1000"},
		{"one row without a cost uses the ledger", `[{"quantity":"60","cost":"700"},{"quantity":"40"}]`, "100", "1000"},
		{"bank cost on every row wins", `[{"quantity":"60","cost":"700"},{"quantity":"40","cost":"500"}]`, "100", "1200"},
		{"ledger for other units is unknown", `[{"quantity":"60"},{"quantity":"50"}]`, "110", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, config.Config{})
			user := w.user("merged-cost")
			broker := w.account(user, "Synthetic plan", "investment")
			itemID := w.unique("merged-cost-item")
			w.ok(w.db.Model(broker).Updates(obj{"plaid_item_id": itemID, "plaid_account_id": itemID + "-account"}).Error)
			item := add(w, model.PlaidItem{UserID: user, PlaidItemID: itemID, AccessTokenEnc: []byte("fixture"), Status: "active"})
			symbol := w.unique("MERGED")
			stock := add(w, model.Asset{Symbol: symbol, Kind: model.AssetKindEquity, DisplayName: &symbol})
			rewards := categoryID(t, w, model.RewardsCategorySlug)
			day := today().AddDate(0, 0, -2)
			add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, Price: decimal.NewFromInt(10), AsOf: day, Source: "test"})
			add(w, model.Transaction{UserID: user, AccountID: broker.ID, AssetID: stock.ID, CategoryID: &rewards, Kind: model.KindFlow,
				Amount: decimal.NewFromInt(100), TransactionDate: day, Source: "manual"})
			add(w, model.Position{UserID: user, AccountID: broker.ID, AssetID: stock.ID, Quantity: decimal.NewFromInt(100)})
			w.ok(w.db.Exec(`INSERT INTO plaid_holding_links (account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, as_of, present, quantity, parts)
				VALUES (?, ?, 'merged', ?, 'Merged', ?, false, ?, true, ?, ?)`,
				broker.ID, item.ID, symbol, stock.ID, time.Now().UTC(), tc.quantity, tc.parts).Error)

			check := func(surface string, got *decimal.Decimal) {
				t.Helper()
				if tc.want == "" {
					if got != nil {
						t.Errorf("%s cost = %s, want unknown", surface, got)
					}
				} else if got == nil || !got.Equal(decimal.RequireFromString(tc.want)) {
					t.Errorf("%s cost = %v, want %s", surface, got, tc.want)
				}
			}
			current := repository.NewCurrentPositionRepository(w.db)
			assets, accounts := repository.NewAssetRepository(w.db), repository.NewAccountRepository(w.db)
			page, err := service.NewAccountService(w.db, accounts, assets, current).
				WithValuation(valuation.NewService(current, repository.NewPriceRepository(w.db), assets, accounts)).
				GetResponse(t.Context(), user, broker.ID)
			w.ok(err)
			if page.Positions == nil || len(*page.Positions) != 1 {
				t.Fatalf("account page positions = %+v, want one", page.Positions)
			}
			check("account page", (*page.Positions)[0].Cost)

			c := w.connect(user)
			var positions struct {
				Data []struct {
					CostBasis *decimal.Decimal `json:"cost_basis"`
				} `json:"data"`
			}
			w.ok(json.Unmarshal([]byte(c.read("positions", obj{})), &positions))
			if len(positions.Data) != 1 {
				t.Fatalf("MCP positions = %+v, want one", positions.Data)
			}
			check("MCP positions", positions.Data[0].CostBasis)
			var portfolio struct {
				Data struct {
					Holdings []struct {
						Cost *decimal.Decimal `json:"cost"`
					} `json:"holdings"`
				} `json:"data"`
			}
			w.ok(json.Unmarshal([]byte(c.read("reports.portfolio", obj{})), &portfolio))
			if len(portfolio.Data.Holdings) != 1 {
				t.Fatalf("Investments holdings = %+v, want one", portfolio.Data.Holdings)
			}
			check("Investments", portfolio.Data.Holdings[0].Cost)
		})
	}
}
