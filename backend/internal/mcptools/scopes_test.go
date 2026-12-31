package mcptools_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// keySession signs in as user through a session cookie.
func (w *world) keySession(user int64) string {
	w.Helper()
	token, err := auth.NewToken()
	w.ok(err)
	add(w, model.Session{UserID: user, TokenHash: auth.HashToken(token, secret), ExpiresAt: time.Now().Add(time.Hour)})
	return auth.SessionCookieName + "=" + token
}

// keyRequest sends one JSON request to the key API and returns status and body.
func (w *world) keyRequest(method, path, cookie, body string) (int, []byte) {
	w.Helper()
	req, err := http.NewRequestWithContext(w.Context(), method, w.url+"/api/v1"+path, strings.NewReader(body))
	w.ok(err)
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	res, err := http.DefaultClient.Do(req)
	w.ok(err)
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	w.ok(err)
	return res.StatusCode, raw
}

// limitedKey creates a key with the given scopes and connects an MCP session to it.
func (w *world) limitedKey(user int64, cookie string, scopes []string) (client, string, int64) {
	w.Helper()
	body, _ := json.Marshal(obj{"name": "limited", "full_access": false, "scopes": scopes})
	status, raw := w.keyRequest(http.MethodPost, "/me/mcp-keys", cookie, string(body))
	if status != http.StatusCreated {
		w.Fatalf("create limited key: HTTP %d %s", status, raw)
	}
	var out struct {
		Data struct {
			ID     int64    `json:"id"`
			Key    string   `json:"key"`
			Scopes []string `json:"scopes"`
		} `json:"data"`
	}
	w.ok(json.Unmarshal(raw, &out))
	if len(out.Data.Scopes) != len(scopes) {
		w.Fatalf("created key scopes %v, want %v", out.Data.Scopes, scopes)
	}
	return w.keyClient(out.Data.Key), out.Data.Key, out.Data.ID
}

// keyClient connects an MCP session presenting one key.
func (w *world) keyClient(key string) client {
	w.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(w.Context(), &mcp.StreamableClientTransport{
		Endpoint: w.url + "/api/v1" + mcpserver.Path, HTTPClient: &http.Client{Transport: bearer(key)}, MaxRetries: -1,
	}, nil)
	w.ok(err)
	w.Cleanup(func() { _ = session.Close() })
	return client{w, session}
}

// rejectsTool expects the session not to run a tool it does not expose.
func (c client) rejectsTool(tool string, args obj) (string, bool) {
	c.Helper()
	out, err := c.session.CallTool(c.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return err.Error(), true
	}
	text := ""
	if len(out.Content) > 0 {
		if tc, ok := out.Content[0].(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	return text, out.IsError
}

func (c client) readMap(view string, input obj) obj {
	c.Helper()
	res := c.call("read", obj{"view": view, "input": input})
	data, _ := res["data"].(obj)
	return data
}

func TestKeyScopesAPIValidation(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("scopes-api")
	cookie := w.keySession(user)
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"name":"No scope"}`, http.StatusBadRequest},
		{`{"name":"Empty","full_access":false,"scopes":[]}`, http.StatusBadRequest},
		{`{"name":"Unknown","full_access":false,"scopes":["personal:weather"]}`, http.StatusBadRequest},
		{`{"name":"Household txns","full_access":false,"scopes":["household:transactions"]}`, http.StatusBadRequest},
		{`{"name":"Both","full_access":true,"scopes":["personal:totals"]}`, http.StatusBadRequest},
		{`{"name":"Bad book","scopes":["work:totals"]}`, http.StatusBadRequest},
	} {
		if status, raw := w.keyRequest(http.MethodPost, "/me/mcp-keys", cookie, tc.body); status != tc.code {
			t.Errorf("%s: HTTP %d %s, want %d", tc.body, status, raw, tc.code)
		}
	}
	if _, raw := w.keyRequest(http.MethodGet, "/me/mcp-keys", cookie, ""); strings.Contains(string(raw), "No scope") {
		t.Errorf("a refused request created a key: %s", raw)
	}

	// Scopes are deduplicated and stored in display order; the list shows them.
	status, raw := w.keyRequest(http.MethodPost, "/me/mcp-keys", cookie,
		`{"name":"Scoped","full_access":false,"scopes":["household:budgets","personal:totals","personal:totals"]}`)
	if status != http.StatusCreated {
		t.Fatalf("create scoped: HTTP %d %s", status, raw)
	}
	contains(t, string(raw), `"scopes":["personal:totals","household:budgets"]`)
	_, listing := w.keyRequest(http.MethodGet, "/me/mcp-keys", cookie, "")
	contains(t, string(listing), `"name":"Scoped"`, `"scopes":["personal:totals","household:budgets"]`)
}

func TestLimitedKeyReadsOnlyGranted(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("limited-read")
	w.account(user, "Checking", "checking")
	cookie := w.keySession(user)
	c, _, _ := w.limitedKey(user, cookie, []string{"personal:totals"})
	contains(t, c.read("reports.summary", nil), `"net_worth"`)
	c.refuses("accounts", nil, "Settings → AI assistant access")
	list, err := c.session.ListTools(t.Context(), nil)
	w.ok(err)
	if len(list.Tools) != 1 || list.Tools[0].Name != "read" {
		t.Fatalf("limited tools: %v", list.Tools)
	}
}

func (w *world) assetSymbol(t *testing.T, id int64) string {
	t.Helper()
	var a model.Asset
	w.ok(w.db.First(&a, id).Error)
	return a.Symbol
}
