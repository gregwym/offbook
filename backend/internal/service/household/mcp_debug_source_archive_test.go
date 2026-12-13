package household_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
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
	for _, tc := range []struct {
		id, date, difference string
		booked               bool
	}{
		{"unbooked", "2026-12-02", "-11.250000000000000001", false},
		{"rounded", "2026-12-03", "-0.000000000000000001", true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			row := plaidsource.Row{
				UserID: user, PlaidItemID: item.ID, AccountID: &bank.ID, ProviderAccountID: "archive-card-account",
				ProviderID: tc.id, Product: "bank", Event: "added", BookedDate: tc.date, PayloadDigest: tc.id,
				FirstRequestID: "preview", FirstSeenAt: sourceAt, LastSeenAt: sourceAt, Outcome: "skipped",
			}
			if tc.booked {
				date, err := time.Parse(time.DateOnly, tc.date)
				if err != nil {
					t.Fatal(err)
				}
				description := "Books"
				prior := &model.Transaction{UserID: user, AccountID: bank.ID, AssetID: bank.PrimaryQuoteAssetID, Source: "plaid",
					TransactionDate: date, Amount: decimal.RequireFromString("-11.25"), PlaidTransactionID: &tc.id,
					Kind: model.KindFlow, Description: &description}
				if err := db.Create(prior).Error; err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Unscoped().Delete(prior) })
				row.Outcome, row.TransactionID = "booked", &prior.ID
			}
			raw := `{"transaction_id":"` + tc.id + `","account_id":"archive-card-account","date":"` + tc.date + `","amount":11.250000000000000001,"name":"Books","holder_name":"hidden-holder","routing_number":"hidden-routing","account_number":"hidden-account","location":{"address":"hidden-address"}}`
			if err := source.Save(ctx, row, raw, ""); err != nil {
				t.Fatal(err)
			}
			cs := openReadOnlyKey(t, db, user, model.MCPUnified)
			args := map[string]any{"account_id": bank.ID, "from": tc.date, "to": tc.date}
			out, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "read_plaid_preview", Arguments: args})
			if err != nil || out.IsError {
				t.Fatalf("preview: %v %+v", err, out)
			}
			wire, err := json.Marshal(out)
			if err != nil || strings.Contains(string(wire), "hidden-") {
				t.Fatal("unexpected raw source field")
			}
			var res struct{ Data plaid.SourcePreview }
			body, err := json.Marshal(out.StructuredContent)
			if err != nil || json.Unmarshal(body, &res) != nil {
				t.Fatal("invalid preview")
			}
			p := res.Data
			if p.Sources != 1 || len(p.Excluded) != 0 || len(p.Changes) != 1 || len(p.Balances) != 1 ||
				p.Changes[0].After == nil || p.Changes[0].After.Amount.String() != "-11.250000000000000001" ||
				p.Balances[0].Difference.String() != tc.difference {
				t.Fatalf("want balance difference %s, got %s", tc.difference, body)
			}
			before := p.Changes[0].Before
			if (before != nil) != tc.booked || (tc.booked && (before.ID != *row.TransactionID || before.Amount.String() != "-11.25")) {
				t.Fatalf("wrong prior entry: %s", body)
			}
		})
	}
	t.Run("preview", func(t *testing.T) {
		cs := openReadOnlyKey(t, db, user, model.MCPUnified)
		for _, tc := range []struct {
			id               int64
			from             string
			archived, denied bool
		}{
			{bank.ID, "2026-12-01", false, false}, {bank.ID, "2026-12-01", true, false},
			{foreign.ID, "2026-12-01", true, true}, {foreign.ID, "2026-12-01", false, true},
			{bank.ID, "2026-12-02", false, true}, {bank.ID, "", true, true},
		} {
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_plaid_preview", Arguments: map[string]any{"account_id": tc.id, "from": tc.from, "to": "2026-12-01", "archived_history": tc.archived}})
			if err != nil || res.IsError != tc.denied {
				t.Fatalf("preview %+v: %v %+v", tc, err, res)
			}
			raw, err := json.Marshal(res)
			if err != nil || strings.Contains(string(raw), "hidden-") || strings.Contains(string(raw), "archive-echo-never-return") {
				t.Fatal("unexpected raw source field")
			}
			if !tc.denied {
				want := "mapping_failed"
				if tc.archived {
					want = "no_active_source"
				}
				if !strings.Contains(string(raw), want) {
					t.Fatalf("missing preview result: %s", want)
				}
			}
		}
	})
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
