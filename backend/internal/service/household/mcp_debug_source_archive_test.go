package household_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
)

func TestMCPDebugPlaidArchive_SavedOriginalOnly(t *testing.T) {
	ctx := t.Context()
	_, db := newAggregator(t)
	user := seedUser(t, db, "archive-owner")
	other := seedUser(t, db, "archive-other")
	bank := seedAccount(t, db, user, "archive-card")
	portfolio := seedAccount(t, db, user, "archive-portfolio")
	foreign := seedAccount(t, db, other, "foreign-archive")
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	sourceAt := day.Add(time.Hour)
	bankID := "sample-card-transaction"
	txn := &model.Transaction{UserID: user, AccountID: bank.ID, AssetID: bank.PrimaryQuoteAssetID, Source: "plaid",
		TransactionDate: day, Amount: decimal.NewFromInt(7), PlaidTransactionID: &bankID}
	if err := db.Create(txn).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(txn) })
	item := &model.PlaidItem{UserID: user, PlaidItemID: "already-disconnected-card", AccessTokenEnc: []byte("unused"), Status: "disconnected"}
	if err := db.Create(item).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(item) })
	source := plaidsource.New(db)
	if err := source.Save(ctx, plaidsource.Row{
		UserID: user, PlaidItemID: item.ID, AccountID: &bank.ID, ProviderAccountID: "archive-card-account",
		ProviderID: bankID, Product: "bank", Event: "modified", BookedDate: "2026-12-01", PayloadDigest: "archive-bank",
		FirstRequestID: "saved-request", FirstSeenAt: sourceAt, LastSeenAt: sourceAt, Outcome: "booked", TransactionID: &txn.ID,
	}, `{"transaction_id":"sample-card-transaction","amount":-7.1250000000000002,"access_token":"archive-echo-never-return","holder_name":"hidden-holder","account_number":"hidden-account","routing_number":"hidden-routing","location":{"address":"hidden-address"},"offbook_transaction_ids":[987654321]}`, ""); err != nil {
		t.Fatal(err)
	}
	if err := source.Save(ctx, plaidsource.Row{
		UserID: user, PlaidItemID: item.ID, AccountID: &bank.ID, ProviderAccountID: "archive-card-account",
		ProviderID: bankID, Product: "bank", Event: "added", BookedDate: "2026-12-01", PayloadDigest: "archive-before-correction",
		FirstRequestID: "saved-request-before", FirstSeenAt: day, LastSeenAt: day, Outcome: "skipped",
	}, `{"transaction_id":"sample-card-transaction","amount":-7.00}`, ""); err != nil {
		t.Fatal(err)
	}
	var saved int64
	if err := db.Model(&plaidsource.Row{}).Where("user_id = ? AND plaid_item_id = ? AND event = ?", user, item.ID, "modified").Pluck("id", &saved).Error; err != nil {
		t.Fatal(err)
	}
	for kind, name := range map[model.MCPKeyKind]string{model.MCPDebug: "offbook_plaid_archive", model.MCPUnified: "read_plaid_originals"} {
		t.Run(name, func(t *testing.T) {
			session := openReadOnlyKey(t, db, user, kind)
			for _, tc := range []struct {
				args      map[string]any
				wantError bool
				want      []string
			}{
				{map[string]any{"account_id": bank.ID, "source_id": saved}, false, []string{
					`"source":"plaid_saved_by_offbook_sync"`, `"read_at":`, `"first_seen_at":"2026-12-01T01:00:00Z"`, `"event":"modified"`, `"amount":"-7.1250000000000002"`, `"offbook_entries":`}},
				{map[string]any{"account_id": bank.ID, "transaction_id": txn.ID, "plaid_transaction_id": bankID, "from": "2026-12-01", "to": "2026-12-01"}, false, []string{`"total":1`, `"outcome":"booked"`}},
				{map[string]any{"account_id": bank.ID, "plaid_transaction_id": bankID}, false, []string{`"total":2`, `"event":"modified"`, `"event":"added"`}},
				{map[string]any{"account_id": bank.ID, "plaid_transaction_id": "another-provider-id"}, false, []string{`"total":0`}},
				{map[string]any{"account_id": portfolio.ID, "source_id": saved}, true, nil},
				{map[string]any{"account_id": foreign.ID}, true, nil},
			} {
				res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: tc.args})
				if err != nil || res.IsError != tc.wantError {
					t.Fatalf("archive access failed: %v (%+v)", err, res)
				}
				wire, err := json.Marshal(res)
				if err != nil || strings.Contains(string(wire), "hidden-") {
					t.Fatal("private field in source response")
				}
				raw, err := json.Marshal(res.StructuredContent)
				if err != nil {
					t.Fatal(err)
				}
				for _, fragment := range tc.want {
					if !strings.Contains(string(raw), fragment) {
						t.Fatalf("archive missing %q: %s", fragment, raw)
					}
				}
				if strings.Contains(string(raw), "archive-echo-never-return") || strings.Contains(string(raw), "offbook_transaction_ids") {
					t.Fatal("archive returned an unlisted field")
				}
			}
		})
	}
}
