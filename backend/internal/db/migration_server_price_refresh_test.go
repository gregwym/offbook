package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// The server starts with the administrator's choice, whatever others had, and a
// rollback gives everyone the server's.
func TestMigration000113_KeepsAdministratorsChoice(t *testing.T) {
	migrations, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		url, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
		defer cleanup()
		m, closeFn := newMigrator(t, url, migrations)
		defer closeFn()
		mustMigrateTo(t, m, 112)
		conn, err := sql.Open("postgres", url)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.Exec(`
			INSERT INTO users (email, password_hash, is_admin, primary_currency_asset_id)
			SELECT 'person' || n || '@example.test', 'x', n = 1, (SELECT id FROM assets WHERE symbol = 'USD' LIMIT 1) FROM generate_series(1, 3) n;
			INSERT INTO instance_config (id, signup_mode) VALUES (1, 'invite_only');
			INSERT INTO user_settings (user_id, classification_preferences) SELECT id, 'Kept' FROM users WHERE email < 'person3';`); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`UPDATE user_settings s SET auto_price_refresh = (u.is_admin = $1) FROM users u WHERE u.id = s.user_id`, on); err != nil {
			t.Fatal(err)
		}
		mustMigrateTo(t, m, 113)
		var server bool
		if err := conn.QueryRow(`SELECT auto_price_refresh FROM instance_config`).Scan(&server); err != nil || server != on {
			t.Fatalf("server = %v, want %v (%v)", server, on, err)
		}
		mustMigrateTo(t, m, 112)
		var refreshed, kept int
		if err := conn.QueryRow(`SELECT count(*) FILTER (WHERE auto_price_refresh), count(*) FILTER (WHERE classification_preferences = 'Kept') FROM user_settings`).Scan(&refreshed, &kept); err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int{true: 3, false: 0}[on]; refreshed != want || kept != 2 {
			t.Fatalf("after rollback: %d people updated, want %d; %d preferences kept", refreshed, want, kept)
		}
	}
}
