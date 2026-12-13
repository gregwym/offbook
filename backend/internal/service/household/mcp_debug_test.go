package household_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func TestMCPDebugKey_IndependentOwnedRead(t *testing.T) {
	_, db := newAggregator(t)
	user := seedUser(t, db, "debug-reader")
	other := seedUser(t, db, "debug-other")
	own := seedAccount(t, db, user, "debug-owned")
	foreign := seedAccount(t, db, other, "debug-private")
	cfg := config.Config{SessionSecret: testSecret, FrontendURL: "http://localhost"}
	engine := router.New(cfg, db)
	sessionToken, err := auth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	session := &model.Session{UserID: user, TokenHash: auth.HashToken(sessionToken, testSecret), ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.Create(session).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Delete(session) })

	manageKey := func(path, method string, expected int, withSession bool, bearer string) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/me/"+path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if withSession {
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: sessionToken})
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != expected {
			t.Fatalf("%s %s: HTTP %d, want %d", method, path, w.Code, expected)
		}
		if withSession && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("key response is cacheable")
		}
		if method != http.MethodPut || expected != http.StatusOK {
			return w.Body.String()
		}
		var response struct{ Data struct{ Key string } }
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Data.Key == "" {
			t.Fatal("issue response did not include a key")
		}
		return response.Data.Key
	}
	manage := func(method string, expected int, withSession bool, bearer string) string {
		t.Helper()
		return manageKey("mcp-debug-key", method, expected, withSession, bearer)
	}
	unified := func(method string, expected int) string {
		t.Helper()
		return manageKey("mcp-unified-key", method, expected, true, "")
	}
	reportSettings := readKeySession(t, db, engine, testSecret, user)
	reportKey := reportSettings(http.MethodPut, model.ScopePersonal, http.StatusOK)
	if got := manage(http.MethodGet, http.StatusOK, true, ""); got != `{"data":{"active":false}}` {
		t.Fatal("report key activated debug access")
	}
	key := manage(http.MethodPut, http.StatusOK, true, "")
	if got := manage(http.MethodGet, http.StatusOK, true, ""); got != `{"data":{"active":true}}` {
		t.Fatal("debug status must report only whether a key is active")
	}
	if unified(http.MethodGet, http.StatusOK) != `{"data":{"active":false}}` {
		t.Fatal("unexpected unified access")
	}
	token := unified(http.MethodPut, http.StatusOK)
	if unified(http.MethodGet, http.StatusOK) != `{"data":{"active":true}}` {
		t.Fatal("status must only report access")
	}
	var hash string
	if err := db.Model(&model.User{}).Select("mcp_unified_key_hash").Where("id = ?", user).Scan(&hash).Error; err != nil || hash != auth.HashToken(token, testSecret) {
		t.Fatal("missing unified key hash")
	}
	for _, candidate := range []string{reportKey, key, token} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			manage(method, http.StatusUnauthorized, false, candidate)
			manageKey("mcp-unified-key", method, http.StatusUnauthorized, false, candidate)
		}
	}
	var storedHash string
	if err := db.Model(&model.User{}).Select("mcp_debug_key_hash").Where("id = ?", user).Scan(&storedHash).Error; err != nil {
		t.Fatal(err)
	}
	if storedHash != auth.HashToken(key, testSecret) {
		t.Fatal("expected only the hash of the issued key in users")
	}

	// Simulate a restart before using the keys. They resolve from the same
	// persistent state; neither needs an authenticated browser session.
	srv := httptest.NewServer(router.New(cfg, db))
	t.Cleanup(srv.Close)
	client := func(token string) *mcp.ClientSession {
		t.Helper()
		c := mcp.NewClient(&mcp.Implementation{Name: "offbook-integration-test", Version: "1"}, nil)
		cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: srv.URL + "/api/v1/mcp", HTTPClient: &http.Client{Transport: mcpBearer(token)}, MaxRetries: -1,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}
	tools := func(cs *mcp.ClientSession, expected []string) {
		t.Helper()
		rows, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(rows.Tools))
		for _, tool := range rows.Tools {
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Fatalf("tool %s is not marked read-only", tool.Name)
			}
			if tool.Name == "offbook_transactions" || tool.Name == "offbook_household" || tool.Name == "offbook_dashboard" {
				schema, err := json.Marshal(tool.InputSchema)
				var input struct{ Properties map[string]any }
				if err != nil || json.Unmarshal(schema, &input) != nil || input.Properties == nil {
					t.Fatalf("cannot inspect %s inputs", tool.Name)
				}
				field := "limit"
				if tool.Name == "offbook_transactions" {
					field = "spending"
				}
				if _, ok := input.Properties[field]; ok {
					t.Fatalf("unexpected %s on legacy %s", field, tool.Name)
				}
			}
			names = append(names, tool.Name)
		}
		if !reflect.DeepEqual(names, expected) {
			t.Fatalf("tool list %v, want %v", names, expected)
		}
	}
	debug := client(key)
	report := client(reportKey)
	tools(debug, []string{"offbook_accounts", "offbook_advisor", "offbook_balance_at", "offbook_budgets", "offbook_categories", "offbook_categorization", "offbook_dashboard", "offbook_history", "offbook_household", "offbook_imports", "offbook_plaid_archive", "offbook_plaid_source", "offbook_positions", "offbook_preferences", "offbook_prices", "offbook_reconciliation", "offbook_savings_goals", "offbook_sync", "offbook_transaction_tags", "offbook_transactions"})
	tools(report, []string{"budgets", "data_health", "holdings", "overview"})
	read := func(cs *mcp.ClientSession, args map[string]any, expectError bool) string {
		t.Helper()
		out, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "offbook_accounts", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if out.IsError != expectError {
			t.Fatalf("account read error=%t, want %t", out.IsError, expectError)
		}
		raw, err := json.Marshal(out.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), key) || strings.Contains(string(raw), storedHash) || strings.Contains(string(raw), foreign.Name) {
			t.Fatal("account read contained a private record or credential")
		}
		return string(raw)
	}
	if data := read(debug, map[string]any{}, false); !strings.Contains(data, own.Name) || !strings.Contains(data, `"source":"offbook"`) || !strings.Contains(data, `"total":1`) {
		t.Fatal("account listing did not identify its data and source")
	}
	read(debug, map[string]any{"account_id": foreign.ID}, true)
	read(debug, map[string]any{"account_id": own.ID}, false)
	if _, err := report.CallTool(t.Context(), &mcp.CallToolParams{Name: "offbook_accounts"}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatal("report key should be unable to call the accounts tool")
	}

	refused := func(cs *mcp.ClientSession, token string) {
		t.Helper()
		if _, err := cs.ListTools(t.Context(), nil); err == nil {
			t.Fatal("existing MCP client accepted a revoked key")
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("revoked key HTTP %d, want 401", w.Code)
		}
	}
	t.Run("unified", func(t *testing.T) {
		cs := client(token)
		// Expected destructive flag per grant. Only correction writes have receipts.
		corrections := map[string]bool{
			"apply_correction": false, "recover_bank_entries": false, "undo_correction": true,
			"withdraw_adjustments": true, "revise_opening": true, "withdraw_opening": true,
		}
		actions := map[string]bool{
			"refill_plaid_originals": false,
			"create_account":         false, "update_account": true, "delete_account": true, "report_balance": false, "confirm_difference": false,
			"create_transaction": false, "edit_transaction": true, "revise_transaction": true, "delete_transaction": true,
			"split_transaction": true, "review_transactions": true, "bulk_edit_transactions": true, "undo_bulk_edit": true,
			"confirm_transfer": true, "dismiss_transfer": true, "unlink_transfer": true,
		}
		names := []string{"read_accounts", "read_plaid_preview", "read_correction_receipt", "read_correction_preview"}
		for name := range corrections {
			names = append(names, name)
		}
		for name := range actions {
			names = append(names, name)
		}
		for _, old := range []*mcp.ClientSession{debug, report} {
			for _, name := range names {
				if _, err := old.CallTool(t.Context(), &mcp.CallToolParams{Name: name}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
					t.Fatalf("old key could invoke %s", name)
				}
			}
		}
		rows, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows.Tools) != 31+len(corrections)+len(actions) {
			t.Fatalf("unexpected tool count %d", len(rows.Tools))
		}
		for _, tool := range rows.Tools {
			destructive, receipt := corrections[tool.Name]
			edit, action := actions[tool.Name]
			if receipt || action {
				a := tool.Annotations
				if a == nil || a.ReadOnlyHint || a.IdempotentHint != receipt || a.DestructiveHint == nil || *a.DestructiveHint != (destructive || edit) {
					t.Fatalf("incorrect write annotations %s", tool.Name)
				}
				continue
			}
			if !strings.HasPrefix(tool.Name, "read_") || tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || strings.Contains(tool.Name, "pii") {
				t.Fatalf("unexpected tool %s", tool.Name)
			}
		}
		pii := repository.NewPIIRepository(db)
		t.Cleanup(func() {
			if err := pii.DeleteAll(context.Background(), "account", own.ID); err != nil {
				t.Error(err)
			}
		})
		for _, field := range []string{"holder_name", "account_number", "routing_number", "address"} {
			if err := pii.Set(t.Context(), "account", own.ID, field, "hidden-"+field); err != nil {
				t.Fatal(err)
			}
		}
		call := func(name string, args map[string]any, wantError bool) string {
			t.Helper()
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
			if err != nil || res.IsError != wantError {
				t.Fatalf("%s: %v, %+v", name, err, res)
			}
			raw, err := json.Marshal(res)
			if err != nil || strings.Contains(string(raw), "hidden-") || strings.Contains(string(raw), foreign.Name) || strings.Contains(string(raw), hash) || strings.Contains(string(raw), token) {
				t.Fatalf("%s exposed private data", name)
			}
			return string(raw)
		}
		thread := &model.AIThread{UserID: user}
		if err := db.Create(thread).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(thread) })
		msg := &model.AIMessage{ThreadID: thread.ID, Role: "assistant", Content: "answer shown", ContextSnapshot: json.RawMessage(`{"account":{"address":"hidden-snapshot"}}`)}
		if err := db.Create(msg).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(msg) })
		if !strings.Contains(call("read_advisor", map[string]any{"thread_id": thread.ID}, false), "answer shown") {
			t.Fatal("missing advisor message")
		}
		call("read_accounts", nil, false)
		if !strings.Contains(call("read_accounts", map[string]any{"account_id": own.ID}, false), own.Name) {
			t.Fatal("missing own account")
		}
		call("read_accounts", map[string]any{"account_id": foreign.ID}, true)
		call("read_household_overview", nil, true)
		family := seedHouseholdRow(t, db, other, "Test household", 30)
		addMember(t, db, family.ID, other, model.RoleOwner, nil)
		member := addMember(t, db, family.ID, user, model.RoleContributor, nil)
		for _, book := range []string{"personal", "household"} {
			for _, name := range []string{"overview", "budgets", "holdings", "data_health"} {
				if !strings.Contains(call("read_"+book+"_"+name, nil, false), `"book":"`+book+`"`) {
					t.Fatalf("wrong book for %s %s", book, name)
				}
			}
		}
		if err := db.Model(member).Update("left_at", time.Now().UTC()).Error; err != nil {
			t.Fatal(err)
		}
		call("read_household_overview", nil, true)
		call("read_personal_overview", nil, false)
		fresh := unified(http.MethodPut, http.StatusOK)
		refused(cs, token)
		next := client(fresh)
		unified(http.MethodDelete, http.StatusNoContent)
		refused(next, fresh)
		read(debug, map[string]any{}, false)
	})
	replacement := manage(http.MethodPut, http.StatusOK, true, "")
	refused(debug, key)
	current := client(replacement)
	read(current, map[string]any{}, false)
	manage(http.MethodDelete, http.StatusNoContent, true, "")
	refused(current, replacement)
	tools(report, []string{"budgets", "data_health", "holdings", "overview"})
}
