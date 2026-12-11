package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/mcpserver/mcpservertest"
)

// fixture serves the endpoint through Gin exactly as the router would mount
// it: on /api/v1, outside the session middleware.
type fixture struct {
	grants  *mcpservertest.Grants
	reports *mcpservertest.Reports
	url     string
	logs    *lockedBuffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{grants: mcpservertest.NewGrants(), reports: mcpservertest.NewReports(), logs: &lockedBuffer{}}
	h, err := mcpserver.NewHandler(f.grants, f.reports, mcpserver.Options{
		Version: "test",
		Logf:    func(format string, args ...any) { fmt.Fprintf(f.logs, format+"\n", args...) },
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	h.Register(engine.Group("/api/v1"))
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)
	f.url = srv.URL + "/api/v1" + mcpserver.Path
	return f
}

// switchableToken lets one client session present a different credential on
// later requests.
type switchableToken struct {
	mu    sync.Mutex
	token string
}

func (s *switchableToken) set(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = token
}

func (s *switchableToken) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	token := s.token
	s.mu.Unlock()
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	return http.DefaultTransport.RoundTrip(r)
}

// connect opens a session with the official Go SDK client.
func (f *fixture) connect(t *testing.T, token string) (*mcp.ClientSession, *switchableToken) {
	t.Helper()
	tok := &switchableToken{token: token}
	client := mcp.NewClient(&mcp.Implementation{Name: "offbook-test", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   f.url,
		HTTPClient: &http.Client{Transport: tok},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, tok
}

func (f *fixture) post(t *testing.T, method string, header http.Header) *http.Response {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	req, err := http.NewRequest(method, f.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func callStructured[T any](t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) T {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("call %s: tool error: %s", name, textOf(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("call %s: decode structuredContent: %v", name, err)
	}
	return out
}

func textOf(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestHandler_RejectsMissingOrMalformedCredential(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name   string
		method string
		auth   []string
	}{
		{"no header", http.MethodPost, nil},
		{"no header GET", http.MethodGet, nil},
		{"no header DELETE", http.MethodDelete, nil},
		{"basic scheme", http.MethodPost, []string{"Basic dXNlcjpwYXNz"}},
		{"empty bearer", http.MethodPost, []string{"Bearer "}},
		{"scheme only", http.MethodPost, []string{"Bearer"}},
		{"two tokens", http.MethodPost, []string{"Bearer a b"}},
		{"two headers", http.MethodPost, []string{"Bearer a", "Bearer b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := f.post(t, tc.method, http.Header{"Authorization": tc.auth})
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", resp.StatusCode)
			}
			if got := resp.Header.Values("WWW-Authenticate"); !slices.Equal(got, []string{"Bearer"}) {
				t.Fatalf("WWW-Authenticate = %q, want exactly [Bearer] for a preconfigured key without OAuth discovery", got)
			}
			var body map[string]string
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body["code"] != "MCP_UNAUTHORIZED" {
				t.Fatalf("body = %v (%v), want code MCP_UNAUTHORIZED", body, err)
			}
			if got := resp.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
		})
	}
	if n := f.reports.Reads(); n != 0 {
		t.Fatalf("reports read %d times, want 0", n)
	}
}

func TestHandler_OnlyPostWithABoundedBody(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.grants.Issue(mcpservertest.Personal)
	auth := http.Header{"Authorization": {"Bearer " + secret}}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			resp := f.post(t, method, auth)
			if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "POST" {
				t.Fatalf("status = %d, Allow = %q; want 405 and POST", resp.StatusCode, resp.Header.Get("Allow"))
			}
			if got := resp.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
		})
	}
	t.Run("body over 1 MiB", func(t *testing.T) {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_pad":"` + strings.Repeat("x", 1<<20) + `"}}`
		req, err := http.NewRequest(http.MethodPost, f.url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = http.Header{
			"Authorization": {"Bearer " + secret},
			"Content-Type":  {"application/json"},
			"Accept":        {"application/json, text/event-stream"},
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", resp.StatusCode)
		}
	})
	if n := f.reports.Reads(); n != 0 {
		t.Fatalf("reports read %d times, want 0", n)
	}
}

func TestHandler_RejectsUnknownAndRevokedCredentials(t *testing.T) {
	f := newFixture(t)
	secret, id := f.grants.Issue(mcpservertest.Personal)
	f.grants.Revoke(id)
	for name, token := range map[string]string{"unknown": "obk_mcp_not-a-real-credential", "revoked": secret} {
		t.Run(name, func(t *testing.T) {
			resp := f.post(t, http.MethodPost, http.Header{"Authorization": {"Bearer " + token}})
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", resp.StatusCode)
			}
			if got := resp.Header.Get("WWW-Authenticate"); got != `Bearer error="invalid_token"` {
				t.Fatalf("WWW-Authenticate = %q", got)
			}
			if strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource_metadata") {
				t.Fatal("challenge advertises OAuth metadata")
			}
		})
	}
	if strings.Contains(f.logs.String(), secret) {
		t.Fatal("a secret reached the log")
	}
}

func TestHandler_NoOAuthDiscovery(t *testing.T) {
	f := newFixture(t)
	base := strings.TrimSuffix(f.url, "/api/v1"+mcpserver.Path)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: status = %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestHandler_CredentialStoreDownIs503WithoutDetails(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.grants.Issue(mcpservertest.Personal)
	f.grants.FailResolve(errors.New("dial tcp 10.0.0.5:5432: connection refused"))
	resp := f.post(t, http.MethodPost, http.Header{"Authorization": {"Bearer " + secret}})
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	if strings.Contains(buf.String(), "10.0.0.5") {
		t.Fatalf("response leaks the internal error: %s", buf.String())
	}
	if !strings.Contains(f.logs.String(), "connection refused") || strings.Contains(f.logs.String(), secret) {
		t.Fatalf("log should name the failure and never the secret: %q", f.logs.String())
	}
}

var writeName = regexp.MustCompile(`^(create|update|delete|set|add|remove|import|sync|write|upsert|insert|post|put|patch|move|transfer|pay)_`)

func TestHandler_ListsOnlyReadOnlyTools(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.grants.Issue(mcpservertest.Personal)
	cs, _ := f.connect(t, secret)

	ir := cs.InitializeResult()
	if ir.ServerInfo.Name != "offbook" || ir.Capabilities.Tools == nil {
		t.Fatalf("initialize = %+v", ir)
	}
	if ir.Capabilities.Resources != nil || ir.Capabilities.Prompts != nil {
		t.Fatalf("only tools should be offered: %+v", ir.Capabilities)
	}

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		a := tool.Annotations
		if a == nil || !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: annotations = %+v, want read-only, non-destructive, closed-world", tool.Name, a)
		}
		if writeName.MatchString(tool.Name) {
			t.Errorf("%s looks like a write tool", tool.Name)
		}
		var in struct {
			Type                 string         `json:"type"`
			Properties           map[string]any `json:"properties"`
			AdditionalProperties *bool          `json:"additionalProperties"`
		}
		raw, _ := json.Marshal(tool.InputSchema)
		if err := json.Unmarshal(raw, &in); err != nil {
			t.Fatal(err)
		}
		if in.Type != "object" || in.AdditionalProperties == nil || *in.AdditionalProperties {
			t.Errorf("%s: input schema %s must be a closed object", tool.Name, raw)
		}
		for prop := range in.Properties {
			if regexp.MustCompile(`(?i)user|household|ledger|account|member|sql|query|filter`).MatchString(prop) {
				t.Errorf("%s: input %q could select data outside the credential's ledger", tool.Name, prop)
			}
		}
		if tool.OutputSchema == nil {
			t.Errorf("%s: no output schema", tool.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"budgets", "data_health", "holdings", "overview"}; !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	if n := f.reports.Reads(); n != 0 {
		t.Fatalf("listing tools read %d reports, want 0", n)
	}
}

func TestHandler_CallsReturnTheLedgerReports(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.grants.Issue(mcpservertest.Personal)
	cs, _ := f.connect(t, secret)
	want := f.reports.Books[mcpservertest.Personal]

	if got := callStructured[mcpservertest.Overview](t, cs, "overview", nil); got != want.Overview {
		t.Errorf("overview = %+v, want %+v", got, want.Overview)
	}
	for _, args := range []map[string]any{nil, {"month": mcpservertest.CurrentMonth}} {
		got := callStructured[mcpservertest.Budgets](t, cs, "budgets", args)
		if got.TotalSpent != "1137.25" || len(got.Budgets) != 2 || got.Budgets[0] != want.Budgets[mcpservertest.CurrentMonth].Budgets[0] {
			t.Errorf("budgets(%v) = %+v", args, got)
		}
	}
	if got := callStructured[mcpservertest.Budgets](t, cs, "budgets", map[string]any{"month": "2026-02"}); got.Month != "2026-02" || len(got.Budgets) != 0 {
		t.Errorf("budgets for an empty month = %+v", got)
	}
	holdings := callStructured[mcpservertest.Holdings](t, cs, "holdings", nil)
	if holdings.Complete || holdings.Positions[1].Quantity != "0.051234567890123456" || holdings.Positions[1].Priced {
		t.Errorf("holdings = %+v: decimals must survive exactly and unpriced must stay flagged", holdings)
	}
	health := callStructured[mcpservertest.DataHealth](t, cs, "data_health", map[string]any{})
	if health.NeedsAttention != 1 || !slices.Equal(health.UnpricedAssets, []string{"SYNTH-COIN"}) {
		t.Errorf("data_health = %+v", health)
	}
}

func TestHandler_DerivesTheLedgerOnEveryRequest(t *testing.T) {
	f := newFixture(t)
	personal, _ := f.grants.Issue(mcpservertest.Personal)
	household, householdID := f.grants.Issue(mcpservertest.Household)
	cs, tok := f.connect(t, personal)

	if got := callStructured[mcpservertest.Overview](t, cs, "overview", nil); got.Ledger != "personal" {
		t.Fatalf("first call read %q", got.Ledger)
	}
	tok.set(household)
	if got := callStructured[mcpservertest.Overview](t, cs, "overview", nil); got.Ledger != "household" || got.NetWorth != "152004.10" {
		t.Fatalf("same session, household credential, read %+v", got)
	}
	f.grants.Revoke(householdID)
	before := f.reports.Reads()
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "overview"}); err == nil {
		t.Fatal("a revoked credential still read the ledger")
	}
	if f.reports.Reads() != before {
		t.Fatal("a revoked credential reached the reports")
	}
}

func TestHandler_RechecksEligibilityBeforeEachRead(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.grants.Issue(mcpservertest.Household)
	cs, _ := f.connect(t, secret)
	_ = callStructured[mcpservertest.Overview](t, cs, "overview", nil)

	f.grants.SetAllowed(mcpservertest.Household, false) // e.g. the user left the household
	before := f.reports.Reads()
	for _, tool := range []string{"overview", "budgets", "holdings", "data_health"} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if !res.IsError || res.StructuredContent != nil {
			t.Fatalf("%s: want a tool error without data, got %+v", tool, res)
		}
	}
	if f.reports.Reads() != before {
		t.Fatal("an ineligible grant reached the reports")
	}

	f.grants.SetAllowed(mcpservertest.Household, true) // rejoined
	_ = callStructured[mcpservertest.Overview](t, cs, "overview", nil)
}

func TestHandler_RejectsArgumentsThatSelectData(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.grants.Issue(mcpservertest.Personal)
	cs, _ := f.connect(t, secret)
	tests := []struct {
		tool string
		args map[string]any
	}{
		{"overview", map[string]any{"household_id": 7}},
		{"overview", map[string]any{"user_id": 102}},
		{"holdings", map[string]any{"ledger": "household"}},
		{"data_health", map[string]any{"sql": "select 1"}},
		{"budgets", map[string]any{"month": "2026-11", "user_id": 102}},
		{"budgets", map[string]any{"month": "2026-13"}},
		{"budgets", map[string]any{"month": "2026-11'; drop table budgets; --"}},
		{"budgets", map[string]any{"month": 202611}},
	}
	before := f.reports.Reads()
	for _, tc := range tests {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Fatalf("%s(%v): %v", tc.tool, tc.args, err)
		}
		if !res.IsError {
			t.Errorf("%s(%v) was accepted", tc.tool, tc.args)
		}
	}
	if f.reports.Reads() != before {
		t.Fatal("a rejected call reached the reports")
	}
}

func TestHandler_ReportFailureHidesDetails(t *testing.T) {
	f := newFixture(t)
	unknown := mcpserver.Ledger{UserID: 999} // no synthetic book, so the reader fails
	secret, _ := f.grants.Issue(unknown)
	cs, _ := f.connect(t, secret)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "overview"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || strings.Contains(textOf(res), "999") {
		t.Fatalf("want a generic tool error, got %q", textOf(res))
	}
	if !strings.Contains(f.logs.String(), "no synthetic book") {
		t.Fatalf("log = %q, want the reader error", f.logs.String())
	}
}

// emptyReports returns nil pointers, the way a buggy adapter might.
type emptyReports struct{}

func (emptyReports) Overview(context.Context, mcpserver.Ledger) (*mcpservertest.Overview, error) {
	return nil, nil
}
func (emptyReports) Budgets(context.Context, mcpserver.Ledger, string) (*mcpservertest.Budgets, error) {
	return nil, nil
}
func (emptyReports) Holdings(context.Context, mcpserver.Ledger) (*mcpservertest.Holdings, error) {
	return nil, nil
}
func (emptyReports) DataHealth(context.Context, mcpserver.Ledger) (*mcpservertest.DataHealth, error) {
	return nil, nil
}

func TestHandler_NilReportIsAnErrorNotZeros(t *testing.T) {
	grants := mcpservertest.NewGrants()
	h, err := mcpserver.NewHandler(grants, emptyReports{}, mcpserver.Options{})
	if err != nil {
		t.Fatalf("pointer report types should be accepted: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	secret, _ := grants.Issue(mcpservertest.Personal)
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "t"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &http.Client{Transport: &switchableToken{token: secret}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "overview"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || res.StructuredContent != nil {
		t.Fatalf("nil report became %+v", res)
	}
}

// listReports has a report that is a JSON array, which structuredContent
// cannot carry.
type listReports struct{ emptyReports }

func (listReports) Overview(context.Context, mcpserver.Ledger) ([]string, error) { return nil, nil }

func TestNewHandler_RejectsNonObjectReports(t *testing.T) {
	var reports mcpserver.Reports[[]string, *mcpservertest.Budgets, *mcpservertest.Holdings, *mcpservertest.DataHealth] = listReports{}
	if _, err := mcpserver.NewHandler(mcpservertest.NewGrants(), reports, mcpserver.Options{}); err == nil {
		t.Fatal("NewHandler accepted an array report")
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
