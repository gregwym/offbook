package mcptools_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

// The vested part of a grant is what the owner holds: its cost and gain show on
// MCP positions, the account page and reports.portfolio, whatever the unvested
// part is worth. A bank cost only counts when it covers those same owned
// shares (#1273).
func TestOwnedCostMCP(t *testing.T) {
	type scenario struct {
		name               string
		ledger             []string // released batches, in shares
		total              string   // reported total held, including unvested
		evidence           string   // "complete", "partial" or ""
		bankQuantity       string
		bankCost           string
		wantCost, wantGain string
	}
	for _, tc := range []scenario{
		{name: "vested part of a grant", ledger: []string{"20", "20"}, total: "100", evidence: "complete", wantCost: "400", wantGain: "80"},
		{name: "bank reports the whole grant", ledger: []string{"20", "20"}, total: "100", evidence: "complete",
			bankQuantity: "100", bankCost: "1000", wantCost: "400", wantGain: "80"},
		{name: "bank reports the owned shares", ledger: []string{"20", "20"}, total: "100", evidence: "complete",
			bankQuantity: "40", bankCost: "390", wantCost: "390", wantGain: "90"},
		{name: "ledger short of owned shares is unknown", ledger: []string{"15", "15"}, total: "100", evidence: "complete"},
		{name: "partial vesting is unknown", ledger: []string{"20", "20"}, total: "100", evidence: "partial"},
		{name: "ordinary holding keeps its cost", ledger: []string{"20", "20"}, total: "40", wantCost: "400", wantGain: "80"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, config.Config{})
			user := w.user("owned-cost")
			plan := w.account(user, "Synthetic plan", "investment")
			symbol := w.unique("OWNED")
			stock := add(w, model.Asset{Symbol: symbol, Kind: model.AssetKindEquity, DisplayName: &symbol})
			income := categoryID(t, w, model.IncomeCategorySlug)
			now := time.Now().UTC()
			day1, day2 := now.AddDate(0, 0, -7), now.AddDate(0, 0, -4)
			for _, p := range []struct {
				day   time.Time
				price string
			}{{day1, "10"}, {day2, "10"}, {now.Add(-time.Hour), "12"}} {
				add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, Price: decimal.RequireFromString(p.price), AsOf: p.day, Source: "test"})
			}
			for i, amount := range tc.ledger {
				day := day1
				if i > 0 {
					day = day2
				}
				add(w, model.Transaction{UserID: user, AccountID: plan.ID, AssetID: stock.ID, CategoryID: &income, Kind: model.KindFlow,
					Amount: decimal.RequireFromString(amount), TransactionDate: day, Source: "manual"})
			}
			add(w, model.Position{UserID: user, AccountID: plan.ID, AssetID: stock.ID, Quantity: decimal.RequireFromString(tc.total)})
			t.Cleanup(func() {
				w.db.Unscoped().Where("account_id = ?", plan.ID).Delete(&model.HoldingVestingEvidence{})
				w.db.Unscoped().Exec("DELETE FROM plaid_holding_links WHERE account_id = ?", plan.ID)
			})
			q, v, u := decimal.RequireFromString(tc.total), decimal.RequireFromString("40"), decimal.RequireFromString("60")
			zero := decimal.Zero
			switch tc.evidence {
			case "complete":
				add(w, model.HoldingVestingEvidence{UserID: user, AccountID: plan.ID, AssetID: stock.ID, AsOf: now.Add(-2 * time.Hour), Source: "plaid",
					Quantity: &q, VestedQuantity: &v, UnvestedQuantity: &u, UnknownQuantity: &zero, Currency: "USD", State: model.VestingComplete, StockPlan: true})
			case "partial":
				add(w, model.HoldingVestingEvidence{UserID: user, AccountID: plan.ID, AssetID: stock.ID, AsOf: now.Add(-2 * time.Hour), Source: "plaid",
					Quantity: &q, VestedQuantity: &v, UnvestedQuantity: &u, UnknownQuantity: &zero, Currency: "USD", State: model.VestingComplete, StockPlan: true})
				add(w, model.HoldingVestingEvidence{UserID: user, AccountID: plan.ID, AssetID: stock.ID, AsOf: now.Add(-time.Hour), Source: "plaid",
					Quantity: &q, UnknownQuantity: &q, Currency: "USD", State: model.VestingUnknown, Reason: "Vesting details missing from this report", StockPlan: true})
			}
			if tc.bankQuantity != "" {
				itemID := w.unique("owned-cost-item")
				item := add(w, model.PlaidItem{UserID: user, PlaidItemID: itemID, AccessTokenEnc: []byte("fixture")})
				w.ok(w.db.Exec(`INSERT INTO plaid_holding_links (account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, as_of, present, quantity, parts)
					VALUES (?, ?, 'owned', ?, 'Owned', ?, false, ?, true, ?, ?)`,
					plan.ID, item.ID, symbol, stock.ID, now, tc.bankQuantity,
					`[{"quantity":"`+tc.bankQuantity+`","cost":"`+tc.bankCost+`"}]`).Error)
			}

			check := func(surface string, got *decimal.Decimal) {
				t.Helper()
				if tc.wantCost == "" {
					if got != nil {
						t.Errorf("%s cost = %s, want unknown", surface, got)
					}
				} else if got == nil || !got.Equal(decimal.RequireFromString(tc.wantCost)) {
					t.Errorf("%s cost = %v, want %s", surface, got, tc.wantCost)
				}
			}
			checkGain := func(surface string, got *decimal.Decimal) {
				t.Helper()
				if tc.wantGain == "" {
					if got != nil {
						t.Errorf("%s gain = %s, want unknown", surface, got)
					}
				} else if got == nil || !got.Equal(decimal.RequireFromString(tc.wantGain)) {
					t.Errorf("%s gain = %v, want %s", surface, got, tc.wantGain)
				}
			}

			c := w.connect(user)
			var positions struct {
				Data []struct {
					CostBasis *decimal.Decimal `json:"cost_basis"`
					Value     *decimal.Decimal `json:"value"`
				} `json:"data"`
			}
			w.ok(json.Unmarshal([]byte(c.read("positions", obj{})), &positions))
			if len(positions.Data) != 1 {
				t.Fatalf("MCP positions = %+v, want one", positions.Data)
			}
			check("MCP positions", positions.Data[0].CostBasis)
			if positions.Data[0].Value == nil || !positions.Data[0].Value.Equal(decimal.NewFromInt(480)) {
				t.Errorf("MCP positions value = %v, want 480", positions.Data[0].Value)
			}

			var account struct {
				Data struct {
					Positions []struct {
						Cost *decimal.Decimal `json:"cost"`
						Gain *decimal.Decimal `json:"gain"`
					} `json:"positions"`
					HoldingsGain *struct {
						Cost decimal.Decimal `json:"cost"`
						Gain decimal.Decimal `json:"gain"`
					} `json:"holdings_gain"`
				} `json:"data"`
			}
			w.ok(json.Unmarshal([]byte(c.read("account", obj{"account_id": plan.ID})), &account))
			if len(account.Data.Positions) != 1 {
				t.Fatalf("MCP account positions = %+v, want one", account.Data.Positions)
			}
			check("MCP account", account.Data.Positions[0].Cost)
			checkGain("MCP account", account.Data.Positions[0].Gain)
			if tc.wantGain == "" {
				if account.Data.HoldingsGain != nil {
					t.Errorf("MCP account holdings gain = %+v, want unknown", account.Data.HoldingsGain)
				}
			} else if account.Data.HoldingsGain == nil || !account.Data.HoldingsGain.Cost.Equal(decimal.RequireFromString(tc.wantCost)) ||
				!account.Data.HoldingsGain.Gain.Equal(decimal.RequireFromString(tc.wantGain)) {
				t.Errorf("MCP account holdings gain = %+v, want cost %s gain %s", account.Data.HoldingsGain, tc.wantCost, tc.wantGain)
			}

			var portfolio struct {
				Data struct {
					Holdings []struct {
						Cost  *decimal.Decimal `json:"cost"`
						Value *decimal.Decimal `json:"value"`
					} `json:"holdings"`
				} `json:"data"`
			}
			w.ok(json.Unmarshal([]byte(c.read("reports.portfolio", obj{})), &portfolio))
			if len(portfolio.Data.Holdings) != 1 {
				t.Fatalf("reports.portfolio holdings = %+v, want one", portfolio.Data.Holdings)
			}
			check("reports.portfolio", portfolio.Data.Holdings[0].Cost)
			if portfolio.Data.Holdings[0].Value == nil || !portfolio.Data.Holdings[0].Value.Equal(decimal.NewFromInt(480)) {
				t.Errorf("reports.portfolio value = %v, want 480", portfolio.Data.Holdings[0].Value)
			}
		})
	}
}
