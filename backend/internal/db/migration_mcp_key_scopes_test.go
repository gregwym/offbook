package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Migration 000110 adds nullable key scopes: existing keys become full access,
// and down removes limited keys before dropping the column so an older version
// can never treat them as full access.
func TestMigration000110_KeyScopes(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, path)
	defer closeFn()
	mustMigrateTo(t, m, 109)
	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	var usd, user int64
	if err := conn.QueryRow(`SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat'`).Scan(&usd); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`INSERT INTO users (email, password_hash, is_admin, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m110@example.test', 'x', FALSE, 'personal', 'personal', $1) RETURNING id`, usd).Scan(&user); err != nil {
		t.Fatal(err)
	}
	var fullID, limitedID int64
	if err := conn.QueryRow(`INSERT INTO mcp_keys (user_id, name, key_hash) VALUES ($1, 'Existing key', 'hash-full') RETURNING id`, user).Scan(&fullID); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`INSERT INTO mcp_keys (user_id, name, key_hash) VALUES ($1, 'Second', 'hash-limited') RETURNING id`, user).Scan(&limitedID); err != nil {
		t.Fatal(err)
	}

	// Pin 110: later migrations may have no down file of their own.
	mustMigrateTo(t, m, 110)
	var fullScopes, limitedScopes sql.NullString
	if err := conn.QueryRow(`SELECT scopes::text FROM mcp_keys WHERE id = $1`, fullID).Scan(&fullScopes); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT scopes::text FROM mcp_keys WHERE id = $1`, limitedID).Scan(&limitedScopes); err != nil {
		t.Fatal(err)
	}
	if fullScopes.Valid || limitedScopes.Valid {
		t.Fatalf("existing keys got scopes %v and %v, want both NULL (full access)", fullScopes, limitedScopes)
	}
	// A limited key is rejected if empty.
	if _, err := conn.Exec(`UPDATE mcp_keys SET scopes = '{}' WHERE id = $1`, limitedID); err == nil {
		t.Fatal("an empty scope array was stored; empty must be NULL")
	}
	if _, err := conn.Exec(`UPDATE mcp_keys SET scopes = '{personal:totals}' WHERE id = $1`, limitedID); err != nil {
		t.Fatal(err)
	}

	// Down removes the limited key, keeps the full-access key and drops the column.
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	var fullCount, limitedCount, columns int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM mcp_keys WHERE id = $1`, fullID).Scan(&fullCount); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM mcp_keys WHERE id = $1`, limitedID).Scan(&limitedCount); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_name = 'mcp_keys' AND column_name = 'scopes'`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if fullCount != 1 || limitedCount != 0 || columns != 0 {
		t.Fatalf("after down: full %d (want 1), limited %d (want 0), scopes columns %d (want 0)", fullCount, limitedCount, columns)
	}
}
