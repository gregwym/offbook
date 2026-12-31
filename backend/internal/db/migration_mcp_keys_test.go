package db_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/config"
	dbpkg "github.com/gregwym/offbook/backend/internal/db"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type mcpBearer string

func (b mcpBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// Migration 000101 moves each user's one key digest into its own row, so an
// assistant connected before the upgrade keeps working beside new keys (#957).
func TestMigration000101_NamedMCPKeys(t *testing.T) {
	const secret, oldKey = "upgrade-test-secret", "offbook_key-from-before-the-upgrade"
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, path)
	defer closeFn()
	mustMigrateTo(t, m, 100)
	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	var usd, user, without int64
	if err := conn.QueryRow(`SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat'`).Scan(&usd); err != nil {
		t.Fatal(err)
	}
	insert := `INSERT INTO users (email, password_hash, is_admin, last_scope, default_scope, primary_currency_asset_id, mcp_key_hash)
		VALUES ($1, 'x', FALSE, 'personal', 'personal', $2, $3) RETURNING id`
	if err := conn.QueryRow(insert, "m101@example.test", usd, auth.HashToken(oldKey, secret)).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(insert, "m101-none@example.test", usd, nil).Scan(&without); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id, is_active)
		VALUES ($1, 'Upgraded checking', 'test', 'checking', $2, TRUE)`, user, usd); err != nil {
		t.Fatal(err)
	}

	if err := m.Up(); err != nil {
		t.Fatal(err)
	}

	var rows, ownerless int
	var name, hash string
	var created, used sql.NullTime
	if err := conn.QueryRow(`SELECT COUNT(*) FROM mcp_keys`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM mcp_keys WHERE user_id = $1`, without).Scan(&ownerless); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT name, key_hash, created_at, last_used_at FROM mcp_keys WHERE user_id = $1`, user).
		Scan(&name, &hash, &created, &used); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || ownerless != 0 || name == "" || hash != auth.HashToken(oldKey, secret) || created.Valid || used.Valid {
		t.Fatalf("moved key: %d rows, %d for the user without one, name %q, created %v, used %v", rows, ownerless, name, created, used)
	}

	g, err := dbpkg.Open(ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbpkg.Close(g) }()
	gin.SetMode(gin.TestMode)
	server := httptest.NewServer(router.New(config.Config{SessionSecret: secret, FrontendURL: "http://localhost"}, g))
	defer server.Close()

	session, err := auth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sessions (user_id, token_hash, expires_at) VALUES ($1, $2, $3)`,
		user, auth.HashToken(session, secret), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/api/v1/me/mcp-keys", strings.NewReader(`{"name":"Second","full_access":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var issued struct{ Data struct{ Key string } }
	if err := json.NewDecoder(res.Body).Decode(&issued); err != nil || res.StatusCode != http.StatusCreated || issued.Data.Key == "" {
		t.Fatalf("create: HTTP %d, %v", res.StatusCode, err)
	}

	for label, key := range map[string]string{"old": oldKey, "new": issued.Data.Key} {
		client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: server.URL + "/api/v1/mcp", HTTPClient: &http.Client{Transport: mcpBearer(key)}, MaxRetries: -1,
		}, nil)
		if err != nil {
			t.Fatalf("%s key: %v", label, err)
		}
		out, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "read", Arguments: map[string]any{"view": "accounts", "input": map[string]any{}}})
		if err != nil || out.IsError || !strings.Contains(out.Content[0].(*mcp.TextContent).Text, "Upgraded checking") {
			t.Errorf("%s key cannot read its owner's accounts: %v", label, err)
		}
		_ = client.Close()
	}
}
