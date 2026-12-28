package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Migration 000102 adds Stock Splits below Investments, or takes over a
// category of that name with everything filed under it.
func TestMigration000102_StockSplitsCategory(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	for _, existing := range []bool{false, true} {
		ephemeral, cleanup := createEphemeralDB(t, baseURL)
		defer cleanup()
		m, closeFn := newMigrator(t, ephemeral, migrationsPath)
		defer closeFn()
		mustMigrateTo(t, m, 101)
		conn, err := sql.Open("postgres", ephemeral)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		var own, below int64
		if existing {
			if err := conn.QueryRow(`INSERT INTO categories (name, slug) VALUES ('My splits', 'stock-splits') RETURNING id`).Scan(&own); err != nil {
				t.Fatal(err)
			}
			if err := conn.QueryRow(`INSERT INTO categories (name, slug, parent_id) VALUES ('Old', 'old-splits', $1) RETURNING id`, own).Scan(&below); err != nil {
				t.Fatal(err)
			}
		}
		mustMigrateTo(t, m, 102)
		var id int64
		var name, parent string
		var system, uncounted bool
		if err := conn.QueryRow(`SELECT c.id, c.name, p.slug, c.is_system, txn_in_uncounted_category(c.id)
			FROM categories c JOIN categories p ON p.id = c.parent_id WHERE c.slug = 'stock-splits' AND c.deleted_at IS NULL`).
			Scan(&id, &name, &parent, &system, &uncounted); err != nil {
			t.Fatal(err)
		}
		if parent != "investments" || !system || !uncounted || existing && (id != own || name != "My splits") {
			t.Errorf("existing %t: %q (%d) below %s, system %t, uncounted %t", existing, name, id, parent, system, uncounted)
		}
		if existing {
			if err := conn.QueryRow(`SELECT p.slug FROM categories c JOIN categories p ON p.id = c.parent_id WHERE c.id = $1`, below).Scan(&parent); err != nil || parent != "investments" {
				t.Errorf("what was below it is under %q (err %v)", parent, err)
			}
		}
	}
}
