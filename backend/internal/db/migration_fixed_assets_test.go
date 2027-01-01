package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Migration 000116 adds the fixed asset type and the loan link without
// touching existing accounts. Rolling back turns any fixed asset into an
// other account and drops the link; loans keep unsecured = FALSE.
func TestMigration000116_FixedAssets(t *testing.T) {
	migrations, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	url, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, url, migrations)
	defer closeFn()
	mustMigrateTo(t, m, 115)
	conn, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(`
		INSERT INTO users (id, email, password_hash, primary_currency_asset_id)
		SELECT 1, 'assets@example.test', 'x', id FROM assets WHERE symbol = 'USD' LIMIT 1;
		INSERT INTO accounts (id, user_id, name, institution_slug, account_type, primary_quote_asset_id, unsecured)
		SELECT v.id, 1, v.name, v.slug, v.type, a.id, v.unsecured
		FROM (VALUES
			(1::bigint, 'Mortgage', 'home-lender', 'loan', false),
			(2::bigint, 'Student Loan', 'servicer', 'loan', true),
			(3::bigint, 'Other thing', 'manual', 'other', false),
			(4::bigint, 'Checking', 'bank', 'checking', false)
		) AS v(id, name, slug, type, unsecured), (SELECT id FROM assets WHERE symbol = 'USD' LIMIT 1) a;`); err != nil {
		t.Fatal(err)
	}
	mustMigrateTo(t, m, 116)

	var unchanged string
	if err := conn.QueryRow(`
		SELECT string_agg(id || ':' || account_type || ':' || unsecured || ':' || COALESCE(fixed_asset_account_id::text, '-'), ',' ORDER BY id)
		FROM accounts WHERE id <= 4`).Scan(&unchanged); err != nil {
		t.Fatal(err)
	}
	if unchanged != "1:loan:false:-,2:loan:true:-,3:other:false:-,4:checking:false:-" {
		t.Fatalf("legacy accounts after upgrade = %q", unchanged)
	}
	if _, err := conn.Exec(`
		INSERT INTO accounts (id, user_id, name, institution_slug, account_type, primary_quote_asset_id)
		SELECT 5, 1, 'Home', '', 'fixed_asset', id FROM assets WHERE symbol = 'USD' LIMIT 1;
		UPDATE accounts SET fixed_asset_account_id = 5 WHERE id = 1;`); err != nil {
		t.Fatalf("new fixed asset rows: %v", err)
	}
	if _, err := conn.Exec(`
		INSERT INTO accounts (id, user_id, name, institution_slug, account_type, primary_quote_asset_id)
		SELECT 6, 1, 'Bogus', 'manual', 'not_a_type', id FROM assets WHERE symbol = 'USD' LIMIT 1;`); err == nil {
		t.Fatal("account_type check accepted an unknown type")
	}

	mustMigrateTo(t, m, 115)
	var afterDown string
	if err := conn.QueryRow(`
		SELECT string_agg(id || ':' || account_type || ':' || unsecured, ',' ORDER BY id)
		FROM accounts`).Scan(&afterDown); err != nil {
		t.Fatal(err)
	}
	if afterDown != "1:loan:false,2:loan:true,3:other:false,4:checking:false,5:other:false" {
		t.Fatalf("accounts after rollback = %q", afterDown)
	}
	var hasColumn bool
	if err := conn.QueryRow(`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'accounts' AND column_name = 'fixed_asset_account_id')`).Scan(&hasColumn); err != nil || hasColumn {
		t.Fatalf("fixed_asset_account_id still present after rollback: %v (%v)", hasColumn, err)
	}
}
