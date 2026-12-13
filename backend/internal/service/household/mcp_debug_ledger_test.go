package household_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func TestMCPDebugLedger_ReadOnlyFiltersAndSources(t *testing.T) {
	ctx := t.Context()
	_, db := newAggregator(t)
	user := seedUser(t, db, "mcp-ledger-holder")
	other := seedUser(t, db, "mcp-ledger-other")
	account := seedAccount(t, db, user, "test ledger")
	foreign := seedAccount(t, db, other, "test other ledger")
	day := time.Date(2026, 10, 10, 12, 30, 0, 0, time.UTC)
	asset := seedAsset(t, db, fmt.Sprintf("MCP-LEDGER-EQUITY-%d", user), model.AssetKindEquity, account.PrimaryQuoteAssetID)
	upsertPosition(t, db, user, account.ID, asset, "2")

	merchant, note, private := "debug cafe", "ledger review note", "foreign memo"
	makeTransaction := func(who int64, a *model.Account, memo *string, date time.Time) *model.Transaction {
		t.Helper()
		row := &model.Transaction{UserID: who, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID,
			Source: "manual", TransactionDate: date, Amount: decimal.RequireFromString("-3.001"), MerchantName: &merchant,
			Notes: memo, Tags: model.Tags{"debug-tag"}}
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(row) })
		return row
	}
	entry := makeTransaction(user, account, &note, day)
	makeTransaction(user, account, &note, day.AddDate(0, 0, 1))
	foreignEntry := makeTransaction(other, foreign, &private, day)
	split := &model.TransactionSplit{UserID: user, TransactionID: entry.ID, Amount: entry.Amount, Note: &note}
	if err := db.Create(split).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(split) })
	for _, asOf := range []time.Time{day, day.AddDate(0, 0, 1)} {
		obs := &model.AccountBalanceObservation{UserID: user, AccountID: account.ID, AssetID: asset,
			AsOf: asOf, ObservedQuantity: decimal.NewFromInt(2), Source: "plaid"}
		if err := db.Create(obs).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(obs) })
	}
	price := &model.Price{AssetID: asset, QuoteAssetID: account.PrimaryQuoteAssetID, AsOf: day,
		Price: decimal.RequireFromString("10.123456789012345678"), Source: "manual"}
	if err := db.Create(price).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Delete(price) })
	cfg := config.Config{SessionSecret: testSecret, FrontendURL: "http://localhost"}
	token, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(db), testSecret).IssueUserKey(ctx, model.MCPDebug, user)
	if err != nil {
		t.Fatal(err)
	}

	// Sessionless MCP calls must succeed on a connection that rejects all SQL
	// writes, including session touches and any implicit service updates.
	readOnly := db.Begin(&sql.TxOptions{ReadOnly: true})
	if readOnly.Error != nil {
		t.Fatal(readOnly.Error)
	}
	t.Cleanup(func() { readOnly.Rollback() })
	srv := httptest.NewServer(router.New(cfg, readOnly))
	t.Cleanup(srv.Close)
	c := mcp.NewClient(&mcp.Implementation{Name: "offbook-ledger-check", Version: "1"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + "/api/v1/mcp",
		HTTPClient: &http.Client{Transport: mcpBearer(token)}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	for _, tc := range []struct {
		name, tool string
		args       map[string]any
		contains   []string
		wantError  bool
	}{
		{"transaction search", "offbook_transactions", map[string]any{"account_id": account.ID,
			"from": "2026-10-10", "to": "2026-10-10", "tag": "debug-tag", "search": "cafe"},
			[]string{`"total":1`, `"splits":`, `"amount":"-3.001"`, note}, false},
		{"foreign transaction", "offbook_transactions", map[string]any{"transaction_id": foreignEntry.ID}, nil, true},
		{"tag counts", "offbook_transaction_tags", map[string]any{}, []string{`"count":2`, "debug-tag"}, false},
		{"positions", "offbook_positions", map[string]any{"account_id": account.ID}, []string{`"quantity":"2"`}, false},
		{"reconciliation", "offbook_reconciliation", map[string]any{"account_id": account.ID, "to": "2026-10-10"},
			[]string{`"total":1`, `"observed_quantity":"2"`, `"source":"plaid"`}, false},
		{"foreign reconciliation", "offbook_reconciliation", map[string]any{"account_id": foreign.ID}, nil, true},
		{"dated prices", "offbook_prices", map[string]any{"account_id": account.ID, "asset_id": asset, "from": "2026-10-10", "to": "2026-10-10"},
			[]string{`"total":1`, `"price":"10.123456789012345678"`}, false},
		{"foreign prices", "offbook_prices", map[string]any{"account_id": foreign.ID, "asset_id": asset, "from": "2026-10-10", "to": "2026-10-10"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatal(err)
			}
			if out.IsError != tc.wantError {
				t.Fatalf("tool error %t, want %t (%+v)", out.IsError, tc.wantError, out.Content)
			}
			raw, err := json.Marshal(out.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			for _, fragment := range tc.contains {
				if !strings.Contains(string(raw), fragment) {
					t.Fatalf("expected %q in structured response: %s", fragment, raw)
				}
			}
			if strings.Contains(string(raw), private) {
				t.Fatal("returned another user's notes")
			}
		})
	}
}
