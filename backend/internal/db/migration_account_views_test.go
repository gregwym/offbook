package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Tab order and saved reports move from the browser to the account. Up keeps
// every existing setting and adds empty places for the new ones; down drops
// only the new table and columns, so everyone returns to the default order with
// no saved reports.
func TestMigration000114_AccountViews(t *testing.T) {
	migrations, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	url, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, url, migrations)
	defer closeFn()
	mustMigrateTo(t, m, 113)
	conn, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(`
		INSERT INTO users (id, email, password_hash, primary_currency_asset_id)
		SELECT 1, 'account-views@example.test', 'x', id FROM assets WHERE symbol = 'USD' LIMIT 1;
		INSERT INTO user_settings (user_id, classification_preferences, long_term_tax_rate)
		VALUES (1, 'Costco is Groceries.', 20);`); err != nil {
		t.Fatal(err)
	}
	mustMigrateTo(t, m, 114)
	var prefs string
	var rate float64
	var personal, household sql.NullString
	if err := conn.QueryRow(`
		SELECT classification_preferences, long_term_tax_rate::float8, nav_order_personal::text, nav_order_household::text
		FROM user_settings WHERE user_id = 1`).Scan(&prefs, &rate, &personal, &household); err != nil {
		t.Fatal(err)
	}
	if prefs != "Costco is Groceries." || rate != 20 || personal.Valid || household.Valid {
		t.Fatalf("prefs=%q rate=%v personal=%v household=%v", prefs, rate, personal, household)
	}
	var reportID int64
	if err := conn.QueryRow(`
		INSERT INTO saved_reports (user_id, scope, name, query)
		VALUES (1, 'personal', 'Groceries', 'tab=spending&category_id=1')
		RETURNING id`).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE user_settings
		SET nav_order_personal = '["budgets","insights","settings"]'::jsonb,
		    nav_order_household = '["goals","settings"]'::jsonb
		WHERE user_id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO saved_reports (user_id, scope, name, query) VALUES (1, 'personal', 'Bad', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO saved_reports (user_id, scope, name, query) VALUES (999999, 'personal', 'Orphan', 'x')`); err == nil {
		t.Fatal("a saved report without its user was accepted")
	}
	if _, err := conn.Exec(`INSERT INTO saved_reports (user_id, scope, name, query) VALUES (1, 'shared', 'Bad', 'x')`); err == nil {
		t.Fatal("a saved report outside personal/household was accepted")
	}

	// Deleting the account deletes the saved reports with it.
	if _, err := conn.Exec(`DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := conn.QueryRow(`SELECT count(*) FROM saved_reports WHERE user_id = 1`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("saved reports left after deleting the user: %d (%v)", left, err)
	}

	mustMigrateTo(t, m, 113)
	var columns, table int
	if err := conn.QueryRow(`
		SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'user_settings' AND column_name IN ('nav_order_personal', 'nav_order_household')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_name = 'saved_reports'`).Scan(&table); err != nil {
		t.Fatal(err)
	}
	if columns != 0 || table != 0 {
		t.Fatalf("after rollback: %d new columns, %d saved_reports table", columns, table)
	}
}
