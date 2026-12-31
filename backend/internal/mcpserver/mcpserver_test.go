package mcpserver_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/service"
)

// keys knows one key per user; "broken" makes the store fail.
type keys map[string]int64

func (k keys) Authenticate(_ context.Context, key string) (int64, []string, bool, error) {
	if key == "broken" {
		return 0, nil, false, errors.New("database password is hunter2")
	}
	id, known := k[key]
	return id, nil, known, nil
}

type sample struct {
	Name string        `json:"name"`
	On   mcpserver.Day `json:"on,omitzero"`
	ID   mcpserver.ID  `json:"id,omitempty"`
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func serve(t *testing.T, logged *[]string) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	mcpserver.NewHandler(mcpserver.Options{
		Version: "test", Instructions: "Hello", Keys: keys{"one": 1, "two": 2},
		Logf: func(format string, args ...any) { *logged = append(*logged, fmt.Sprintf(format, args...)) },
		Tools: []mcpserver.Tool{
			mcpserver.NewTool("look", "Look", "Reads.", mcpserver.Effect{}, func(_ context.Context, userID int64, in sample) (any, error) {
				switch in.Name {
				case "missing":
					return nil, service.NewInputError("no record %s", in.Name)
				case "crash":
					return nil, errors.New("row belongs to jane@example.test")
				case "sql":
					return nil, fmt.Errorf("save account: %w", &pgconn.PgError{Code: "23514", ConstraintName: "accounts_private_check", Message: "new row violates check constraint", Detail: "Key (name)=(PRIVATE-SQL-9184)"})
				case "huge":
					return strings.Repeat("x", 1<<20), nil
				}
				return map[string]any{"user": userID, "name": in.Name}, nil
			}),
			mcpserver.NewTool("write", "Write", "Writes.", mcpserver.Effect{Writes: true, Destroys: true}, func(context.Context, int64, struct{}) (any, error) {
				return nil, errors.New("connection lost")
			}),
		},
	}).Register(engine.Group("/api"))
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	return server
}

func connect(t *testing.T, server *httptest.Server, key string) *mcp.ClientSession {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: server.URL + "/api" + mcpserver.Path, HTTPClient: &http.Client{Transport: bearer(key)}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func call(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) (text string, failed bool) {
	t.Helper()
	out, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return out.Content[0].(*mcp.TextContent).Text, out.IsError
}

func TestCredentials(t *testing.T) {
	var logged []string
	server := serve(t, &logged)
	for _, tc := range []struct {
		name    string
		headers []string
		status  int
	}{
		{"none", nil, http.StatusUnauthorized},
		{"another scheme", []string{"Basic one"}, http.StatusUnauthorized},
		{"empty", []string{"Bearer "}, http.StatusUnauthorized},
		{"unknown", []string{"Bearer three"}, http.StatusUnauthorized},
		{"two headers", []string{"Bearer one", "Bearer two"}, http.StatusUnauthorized},
		{"too long", []string{"Bearer " + strings.Repeat("x", 513)}, http.StatusUnauthorized},
		{"store down", []string{"Bearer broken"}, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/api/mcp", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header["Authorization"] = tc.headers
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != tc.status || res.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("status %d with Cache-Control %q", res.StatusCode, res.Header.Get("Cache-Control"))
			}
			if (res.Header.Get("WWW-Authenticate") != "") != (tc.status == http.StatusUnauthorized) {
				t.Errorf("challenge %q", res.Header.Get("WWW-Authenticate"))
			}
		})
	}
}

func TestEachKeyActsForItsUser(t *testing.T) {
	var logged []string
	server := serve(t, &logged)
	one, two := connect(t, server, "one"), connect(t, server, "two")
	for session, want := range map[*mcp.ClientSession]string{one: `"user":1`, two: `"user":2`} {
		if text, failed := call(t, session, "look", map[string]any{"name": "a"}); failed || !strings.Contains(text, want) {
			t.Errorf("got %s, want %s", text, want)
		}
	}
}

func TestToolDescriptions(t *testing.T) {
	var logged []string
	list, err := connect(t, serve(t, &logged), "one").ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	look, write := list.Tools[0].Annotations, list.Tools[1].Annotations
	if !look.ReadOnlyHint || *look.DestructiveHint || write.ReadOnlyHint || !*write.DestructiveHint {
		t.Errorf("look %+v, write %+v", look, write)
	}
}

func TestInputIsStrict(t *testing.T) {
	var logged []string
	session := connect(t, serve(t, &logged), "one")
	for _, args := range []map[string]any{
		{}, {"name": 5}, {"name": "a", "nmae": "b"}, {"name": "a", "id": 0}, {"name": "a", "id": "7"}, {"name": "a", "on": "2026-02-30"}, {"name": "a", "on": "yesterday"},
	} {
		if text, failed := call(t, session, "look", args); !failed || !strings.HasPrefix(text, "invalid input") {
			t.Errorf("%v: %s", args, text)
		}
	}
	if text, failed := call(t, session, "look", map[string]any{"name": "a", "on": nil, "id": 7}); failed {
		t.Error(text)
	}
}

func TestFailuresAreSafeToShow(t *testing.T) {
	var logged []string
	session := connect(t, serve(t, &logged), "one")
	for _, tc := range []struct{ tool, name, want string }{
		{"look", "missing", "no record missing"},
		{"look", "crash", "could not complete this read"},
		{"look", "sql", "could not complete this read"},
		{"look", "huge", "too large"},
		{"write", "", "could not confirm the result"},
	} {
		args := map[string]any{}
		if tc.name != "" {
			args["name"] = tc.name
		}
		if text, failed := call(t, session, tc.tool, args); !failed || !strings.Contains(text, tc.want) {
			t.Errorf("%s %s: %s", tc.tool, tc.name, text)
		} else if tc.name == "sql" {
			for _, leak := range []string{"SQLSTATE", "23514", "accounts_private_check", "PRIVATE-SQL-9184", "pgconn"} {
				if strings.Contains(text, leak) {
					t.Errorf("tool error leaked %q: %s", leak, text)
				}
			}
		}
	}
	if out := strings.Join(logged, "\n"); !strings.Contains(out, "look failed") || strings.Contains(out, "jane@") || strings.Contains(out, "connection lost") {
		t.Errorf("log: %s", out)
	}
}

func TestRequestSizeLimit(t *testing.T) {
	var logged []string
	server := serve(t, &logged)
	session := connect(t, server, "one")
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "look", Arguments: map[string]any{"name": strings.Repeat("x", 1<<20)}}); err == nil {
		t.Error("an oversized request was accepted")
	}
}
