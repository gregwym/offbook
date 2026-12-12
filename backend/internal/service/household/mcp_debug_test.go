package household_test

import (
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

	manage := func(method string, expected int, withSession bool, bearer string) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/me/mcp-debug-key", strings.NewReader("{}"))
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
			t.Fatalf("%s debug key: HTTP %d, want %d", method, w.Code, expected)
		}
		if withSession && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("debug key response is cacheable")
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
	reportSettings := readKeySession(t, db, engine, testSecret, user)
	reportKey := reportSettings(http.MethodPut, model.ScopePersonal, http.StatusOK)
	if got := manage(http.MethodGet, http.StatusOK, true, ""); got != `{"data":{"active":false}}` {
		t.Fatal("report key activated debug access")
	}
	key := manage(http.MethodPut, http.StatusOK, true, "")
	if got := manage(http.MethodGet, http.StatusOK, true, ""); got != `{"data":{"active":true}}` {
		t.Fatal("debug status must report only whether a key is active")
	}
	for _, candidate := range []string{reportKey, key} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			manage(method, http.StatusUnauthorized, false, candidate)
		}
	}
	var storedHash string
	if err := db.Model(&model.User{}).Select("mcp_debug_key_hash").Where("id = ?", user).Scan(&storedHash).Error; err != nil {
		t.Fatal(err)
	}
	if storedHash != auth.HashToken(key, testSecret) {
		t.Fatal("expected only the hash of the issued key in users")
	}

	// Simulate a restart before using either key. Both resolve from the same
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
	replacement := manage(http.MethodPut, http.StatusOK, true, "")
	refused(debug, key)
	current := client(replacement)
	read(current, map[string]any{}, false)
	manage(http.MethodDelete, http.StatusNoContent, true, "")
	refused(current, replacement)
	tools(report, []string{"budgets", "data_health", "holdings", "overview"})
}
