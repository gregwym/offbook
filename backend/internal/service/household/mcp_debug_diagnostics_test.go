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

func TestMCPDebugDiagnostics_SavedStateWithOwningGrant(t *testing.T) {
	ctx := t.Context()
	_, db := newAggregator(t)
	user := seedUser(t, db, "debug-diagnostics")
	other := seedUser(t, db, "debug-diagnostics-other")
	own := seedAccount(t, db, user, "diagnostic-owned")
	foreign := seedAccount(t, db, other, "diagnostic-foreign")
	deleted := seedAccount(t, db, user, "diagnostic-deleted")

	create := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Unscoped().Delete(row).Error; err != nil {
				t.Error(err)
			}
		})
	}
	ownJob := &model.IngestionJob{UserID: user, AccountID: &own.ID, Source: "pdf", Status: "extracted",
		Extraction: json.RawMessage(`{"rows":[{"line":1,"date":"2026-12-01T00:00:00Z","amount":"-4.125","description":"parsed ledger sample"}],"headers":["never return raw headers"],"doc_totals":["-4.125"]}`)}
	create(ownJob)
	foreignJob := &model.IngestionJob{UserID: other, AccountID: &foreign.ID, Source: "pdf", Status: "extracted"}
	create(foreignJob)

	day := time.Now().UTC().Truncate(time.Second)
	reason := model.DeletedBySync
	tx := &model.Transaction{UserID: user, AccountID: own.ID, AssetID: own.PrimaryQuoteAssetID, Source: "manual",
		TransactionDate: day, Amount: decimal.NewFromInt(1), DeletedBy: &reason}
	create(tx)
	for _, row := range []any{deleted, tx} {
		if err := db.Delete(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	run := &model.RuleApplyRun{UserID: user, Scope: "all", RowsChanged: 1}
	create(run)
	create(&model.RuleApplyChange{RunID: run.ID, TransactionID: tx.ID, AppliedUpdatedAt: day, PrevTags: model.Tags{"old-debug-tag"}})

	cursor := "hidden-plaid-cursor"
	item := &model.PlaidItem{UserID: user, PlaidItemID: fmt.Sprintf("diagnostic-owned-%d", user), Status: "active", Cursor: &cursor, AccessTokenEnc: []byte("hidden-plaid-secret")}
	create(item)
	foreignItem := &model.PlaidItem{UserID: other, PlaidItemID: fmt.Sprintf("diagnostic-foreign-%d", other), Status: "active", AccessTokenEnc: []byte("foreign-plaid-secret")}
	create(foreignItem)
	pid := "stable-account-sample"
	if err := db.Model(own).Update("plaid_persistent_id", pid).Error; err != nil {
		t.Fatal(err)
	}
	insertLink := func(owner int64, row *model.PlaidItem, accountID int64, externalID string) int64 {
		t.Helper()
		var linkID int64
		query := `INSERT INTO plaid_account_links
			(user_id,plaid_item_id,external_id,account_id,institution,name,account_type,currency)
			VALUES (?,?,?,?, 'fixture','test','checking','USD') RETURNING id`
		if err := db.Raw(query, owner, row.ID, externalID, accountID).Scan(&linkID).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Exec("DELETE FROM plaid_account_links WHERE id = ?", linkID).Error; err != nil {
				t.Error(err)
			}
		})
		return linkID
	}
	link := insertLink(user, item, own.ID, "test-account-link")
	insertLink(other, foreignItem, foreign.ID, "test-foreign-link")
	if err := db.Exec(`INSERT INTO plaid_transaction_links
		(user_id,account_link_id,external_id,date,description,amount)
		VALUES (?,?,'test-transaction-link','2026-12-01','sample link',-4.125)`, user, link).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec("DELETE FROM plaid_transaction_links WHERE account_link_id = ?", link).Error; err != nil {
			t.Error(err)
		}
	})
	create(&model.PlaidSyncError{UserID: user, PlaidItemID: item.ID, ErrorCode: model.PlaidSyncErrorCodeMapping, ErrorMessage: "sample mapping error",
		RawPayload: json.RawMessage(`{"PlaidTransactionID":"sample-error-row","Amount":"-4.125","source_provider_id":"before-relink-id","source_digest":"omit-secret-echo"}`)})

	unified := openReadOnlyKey(t, db, user, model.MCPUnified)
	for _, sample := range []struct {
		account, job int64
		bad          bool
	}{{own.ID, ownJob.ID, false}, {foreign.ID, foreignJob.ID, true}} {
		result, err := unified.CallTool(ctx, &mcp.CallToolParams{Name: "sources", Arguments: map[string]any{"action": "read_imports", "input": map[string]any{"view": "staged_rows", "account_id": sample.account, "job_id": sample.job}}})
		if err != nil || result.IsError != sample.bad {
			t.Fatal(result, err)
		}
		data, _ := json.Marshal(result.StructuredContent)
		if !sample.bad && !strings.Contains(string(data), "parsed ledger sample") {
			t.Fatal(string(data))
		}
	}
	issued, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(db), testSecret).IssueUserKey(ctx, model.MCPDebug, user)
	if err != nil {
		t.Fatal(err)
	}
	readOnly := db.Begin(&sql.TxOptions{ReadOnly: true})
	if readOnly.Error != nil {
		t.Fatal(readOnly.Error)
	}
	t.Cleanup(func() { readOnly.Rollback() })
	srv := httptest.NewServer(router.New(config.Config{SessionSecret: testSecret, FrontendURL: "http://localhost"}, readOnly))
	t.Cleanup(srv.Close)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "offbook-diagnostics-check", Version: "1"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + "/api/v1/mcp", HTTPClient: &http.Client{Transport: mcpBearer(issued)}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	for _, tc := range []struct {
		tool, view string
		args       map[string]any
		expected   []string
		wantError  bool
	}{
		{"offbook_imports", "history", map[string]any{"account_id": own.ID}, []string{`"total":0`}, false},
		{"offbook_imports", "jobs", map[string]any{"account_id": own.ID}, []string{`"total":1`, `"status":"extracted"`}, false},
		{"offbook_imports", "staged_rows", map[string]any{"account_id": own.ID, "job_id": ownJob.ID}, []string{"parsed ledger sample", `"amount":"-4.125"`}, false},
		{"offbook_imports", "staged_rows", map[string]any{"account_id": foreign.ID, "job_id": foreignJob.ID}, nil, true},
		{"offbook_history", "deleted_accounts", map[string]any{"account_id": deleted.ID}, []string{deleted.Name, `"deleted_at":`}, false},
		{"offbook_history", "deleted_transactions", map[string]any{"account_id": own.ID}, []string{`"deleted_by":"sync"`, `"deleted_at":`}, false},
		{"offbook_history", "deleted_positions", map[string]any{"account_id": own.ID}, []string{`"total":0`}, false},
		{"offbook_history", "rule_changes", map[string]any{"run_id": run.ID}, []string{"old-debug-tag"}, false},
		{"offbook_history", "transfer_candidates", nil, []string{`"total":0`}, false},
		{"offbook_history", "transfer_dismissals", nil, []string{`"total":0`}, false},
		{"offbook_sync", "connections", nil, []string{`"has_transaction_cursor":true`, item.PlaidItemID}, false},
		{"offbook_sync", "errors", map[string]any{"item_id": item.PlaidItemID}, []string{`"source":"offbook_sync_error"`, `"normalized_transaction":`, `"sample-error-row"`, `"plaid_source_transaction_id":"before-relink-id"`}, false},
		{"offbook_sync", "account_links", map[string]any{"item_id": item.PlaidItemID}, []string{`"total":1`, "test-account-link", pid}, false},
		{"offbook_sync", "transaction_links", map[string]any{"item_id": item.PlaidItemID}, []string{`"total":1`, `"amount":"-4.125"`, "test-transaction-link"}, false},
		{"offbook_sync", "account_links", map[string]any{"item_id": foreignItem.PlaidItemID}, []string{`"total":0`}, false},
		{"offbook_sync", "relink_review", map[string]any{"item_id": foreignItem.PlaidItemID}, nil, true},
	} {
		t.Run(fmt.Sprintf("%s/%s/%v", tc.tool, tc.view, tc.args), func(t *testing.T) {
			if tc.args == nil {
				tc.args = map[string]any{}
			}
			tc.args["view"] = tc.view
			result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError != tc.wantError {
				t.Fatalf("error=%t, want %t: %+v", result.IsError, tc.wantError, result.Content)
			}
			raw, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			for _, fragment := range tc.expected {
				if !strings.Contains(string(raw), fragment) {
					t.Fatalf("missing %q: %s", fragment, raw)
				}
			}
			for _, forbidden := range []string{"never return raw headers", "omit-secret-echo", "hidden-plaid-cursor", "hidden-plaid-secret", "foreign-plaid-secret", "test-foreign-link"} {
				if strings.Contains(string(raw), forbidden) {
					t.Fatalf("returned %q", forbidden)
				}
			}
		})
	}
}
