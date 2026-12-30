package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Migration 000106 adds the two Housing subcategories and the ledger link to
// loan payments in place of the one-row principal link. It rolls back and
// forward again in an isolated database.
func TestMigration000106_LoanPaymentLedgerRoundTrip(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 105)
	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	hasColumn := func(table, column string) bool {
		t.Helper()
		var n int
		if err := conn.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_name = $1 AND column_name = $2`, table, column).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	subcategories := func() int {
		t.Helper()
		var n int
		if err := conn.QueryRow(`SELECT count(*) FROM categories c JOIN categories p ON p.id = c.parent_id
			WHERE p.slug = 'housing' AND c.slug IN ('mortgage-interest', 'escrow') AND c.is_system AND c.deleted_at IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("up to 106: %v", err)
	}
	if subcategories() != 2 || !hasColumn("transactions", "loan_payment_id") || !hasColumn("transactions", "loan_payment_part") ||
		hasColumn("loan_payments", "principal_transaction_id") {
		t.Fatalf("106 schema or categories wrong: subcategories=%d", subcategories())
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down to 105: %v", err)
	}
	if subcategories() != 0 || hasColumn("transactions", "loan_payment_id") || hasColumn("transactions", "loan_payment_part") ||
		!hasColumn("loan_payments", "principal_transaction_id") {
		t.Fatalf("down from 106 did not restore 105: subcategories=%d", subcategories())
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("up to 106 again: %v", err)
	}
	if subcategories() != 2 {
		t.Fatalf("categories after up again = %d, want 2", subcategories())
	}
}
