package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Existing student and personal loans become debt with no asset behind it.
// Every other loan, and every other account, stays as it is.
func TestMigration000115_UnsecuredLoans(t *testing.T) {
	migrations, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	url, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, url, migrations)
	defer closeFn()
	mustMigrateTo(t, m, 114)
	conn, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(`
		INSERT INTO users (id, email, password_hash, primary_currency_asset_id)
		SELECT 1, 'loans@example.test', 'x', id FROM assets WHERE symbol = 'USD' LIMIT 1;
		INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
		SELECT 1, v.name, v.slug, v.type, a.id
		FROM (VALUES
			('Mortgage', 'home-lender', 'loan'),
			('Car', 'auto-finance', 'loan'),
			('Federal Student Loan', 'servicer', 'loan'),
			('Loan', 'personal loan co', 'loan'),
			('Student Housing Mortgage', 'lender', 'loan'),
			('Student Checking', 'bank', 'checking')
		) AS v(name, slug, type), (SELECT id FROM assets WHERE symbol = 'USD' LIMIT 1) a;`); err != nil {
		t.Fatal(err)
	}
	mustMigrateTo(t, m, 115)
	var unsecured string
	if err := conn.QueryRow(`SELECT string_agg(name, ', ' ORDER BY id) FROM accounts WHERE unsecured`).Scan(&unsecured); err != nil {
		t.Fatal(err)
	}
	if unsecured != "Federal Student Loan, Loan" {
		t.Fatalf("unsecured = %q", unsecured)
	}
	mustMigrateTo(t, m, 114)
	var accounts int
	if err := conn.QueryRow(`SELECT count(*) FROM accounts`).Scan(&accounts); err != nil || accounts != 6 {
		t.Fatalf("accounts after rollback = %d (%v)", accounts, err)
	}
}
