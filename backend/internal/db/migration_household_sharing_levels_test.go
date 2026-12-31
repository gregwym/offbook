package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000111_HouseholdSharingLevels verifies the two old sharing
// levels both become reports_only: an account shared before now counts in
// every household report without exposing its transactions or holdings.
// Private accounts keep no share row, the row count is unchanged, and the
// table only accepts the two new levels afterwards.
func TestMigration000111_HouseholdSharingLevels(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatalf("resolve migrations path: %v", err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 110)

	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatalf("open ephemeral: %v", err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var assetID, userID, householdID int64
	if err := conn.QueryRowContext(ctx, `SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat' LIMIT 1`).Scan(&assetID); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m111-legacy@example.test', 'x', 'household', 'household', $1)
		RETURNING id`, assetID).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO households (name, created_at, updated_at) VALUES ('Legacy home', NOW(), NOW())
		RETURNING id`).Scan(&householdID); err != nil {
		t.Fatalf("seed household: %v", err)
	}
	account := func(name string) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRowContext(ctx, `
			INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id, is_active)
			VALUES ($1, $2, 'manual', 'checking', $3, true) RETURNING id`, userID, name, assetID).Scan(&id); err != nil {
			t.Fatalf("seed account %s: %v", name, err)
		}
		return id
	}
	balanceOnly, balanceAndTxns, private, fullRead := account("Legacy balance only"), account("Legacy balance and txns"), account("Legacy private"), account("Already new")
	for _, row := range []struct {
		account int64
		level   string
	}{
		{balanceOnly, "balance_only"},
		{balanceAndTxns, "balance_and_txns"},
	} {
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO account_shares (account_id, household_id, visibility) VALUES ($1, $2, $3)`,
			row.account, householdID, row.level); err != nil {
			t.Fatalf("seed %s share: %v", row.level, err)
		}
	}
	_ = private
	var before int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_shares WHERE household_id = $1`, householdID).Scan(&before); err != nil {
		t.Fatalf("count before: %v", err)
	}
	if before != 2 {
		t.Fatalf("seeded shares = %d, want 2", before)
	}

	mustMigrateTo(t, m, 111)

	var after int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_shares WHERE household_id = $1`, householdID).Scan(&after); err != nil {
		t.Fatalf("count after: %v", err)
	}
	if after != before {
		t.Fatalf("share rows after migration = %d, want %d", after, before)
	}
	for _, acct := range []int64{balanceOnly, balanceAndTxns} {
		var got string
		if err := conn.QueryRowContext(ctx, `SELECT visibility FROM account_shares WHERE account_id = $1 AND household_id = $2`, acct, householdID).Scan(&got); err != nil {
			t.Fatalf("read migrated share for %d: %v", acct, err)
		}
		if got != "reports_only" {
			t.Errorf("account %d visibility = %q, want reports_only", acct, got)
		}
	}
	var privateShares int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_shares WHERE account_id = $1`, private).Scan(&privateShares); err != nil {
		t.Fatalf("count private shares: %v", err)
	}
	if privateShares != 0 {
		t.Errorf("private account gained %d share rows, want none", privateShares)
	}

	// The new constraint accepts full_read and refuses the two old values.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO account_shares (account_id, household_id, visibility) VALUES ($1, $2, 'full_read')`,
		fullRead, householdID); err != nil {
		t.Fatalf("insert full_read after migration: %v", err)
	}
	for _, old := range []string{"balance_only", "balance_and_txns"} {
		if _, err := conn.ExecContext(ctx, `
			UPDATE account_shares SET visibility = $1 WHERE account_id = $2 AND household_id = $3`,
			old, fullRead, householdID); err == nil {
			t.Errorf("constraint accepted old level %q after migration", old)
		}
	}
}
