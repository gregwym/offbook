package db_test

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Migration 000117 adds the Fixed assets system category and the payment asset
// links. An existing category with the same slug keeps its id and flows and
// becomes the system category; what was under it moves up one level. On a
// clean database the category is created at the top level. Rolling back drops
// the links and returns flows in the tree to uncategorized.
func TestMigration000117_AssetPayments(t *testing.T) {
	migrations, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	url, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, url, migrations)
	defer closeFn()
	mustMigrateTo(t, m, 116)
	conn, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(`
		INSERT INTO users (id, email, password_hash, primary_currency_asset_id)
		SELECT 1, 'assets@example.test', 'x', id FROM assets WHERE symbol = 'USD' LIMIT 1;
		INSERT INTO accounts (id, user_id, name, institution_slug, account_type, primary_quote_asset_id)
		SELECT 1, 1, 'Checking', 'fixture', 'checking', id FROM assets WHERE symbol = 'USD' LIMIT 1;`); err != nil {
		t.Fatalf("legacy seed: %v", err)
	}
	var groceries, shopping, existing, child int64
	if err := conn.QueryRow(`SELECT id FROM categories WHERE slug = 'groceries' AND deleted_at IS NULL`).Scan(&groceries); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT id FROM categories WHERE slug = 'shopping' AND deleted_at IS NULL`).Scan(&shopping); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`
		INSERT INTO categories (name, slug, icon, color, is_system, parent_id)
		VALUES ('My fixed things', 'fixed-assets', 'home', '#111111', FALSE, $1)
		RETURNING id`, shopping).Scan(&existing); err != nil {
		t.Fatalf("existing same-slug category: %v", err)
	}
	if err := conn.QueryRow(`
		INSERT INTO categories (name, slug, icon, color, is_system, parent_id)
		VALUES ('Old child', 'old-fixed-child', 'car', '#222222', FALSE, $1)
		RETURNING id`, existing).Scan(&child); err != nil {
		t.Fatalf("child category: %v", err)
	}
	// A flow in the existing category, one in its child, one untouched flow,
	// and a split with one line in the category.
	var plain, childTx, untouched, splitTx int64
	insertTx := func(day, amount string, cat any) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRow(`
			INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, category_id)
			SELECT 1, 1, primary_quote_asset_id, 'flow', $1, $2, 'manual', $3
			FROM accounts WHERE id = 1 RETURNING id`, amount, day, cat).Scan(&id); err != nil {
			t.Fatalf("insert tx: %v", err)
		}
		return id
	}
	plain = insertTx("2026-12-05T00:00:00Z", "-500", existing)
	childTx = insertTx("2026-12-06T00:00:00Z", "-300", child)
	untouched = insertTx("2026-12-07T00:00:00Z", "-100", groceries)
	splitTx = insertTx("2026-12-08T00:00:00Z", "-200", groceries)
	if _, err := conn.Exec(`
		INSERT INTO transaction_splits (transaction_id, user_id, category_id, amount) VALUES
		($1, 1, $2, -120), ($1, 1, $3, -80)`, splitTx, existing, groceries); err != nil {
		t.Fatalf("insert splits: %v", err)
	}

	mustMigrateTo(t, m, 117)
	var parentNull, isSystem bool
	var afterID int64
	var afterParent sql.NullInt64
	var afterName, afterIcon, afterColor string
	if err := conn.QueryRow(`SELECT id, name, icon, color, parent_id IS NULL, is_system FROM categories WHERE slug = 'fixed-assets' AND deleted_at IS NULL`).
		Scan(&afterID, &afterName, &afterIcon, &afterColor, &parentNull, &isSystem); err != nil {
		t.Fatalf("fixed-assets category after upgrade: %v", err)
	}
	if afterID != existing || !parentNull || !isSystem {
		t.Fatalf("fixed-assets = id %d (want existing %d), parent null %v, system %v", afterID, existing, parentNull, isSystem)
	}
	if afterName != "My fixed things" {
		t.Errorf("existing category name = %q, want it kept", afterName)
	}
	if err := conn.QueryRow(`SELECT parent_id FROM categories WHERE id = $1`, child).Scan(&afterParent); err != nil {
		t.Fatal(err)
	}
	if afterParent.Valid {
		t.Errorf("existing child parent = %v, want top level", afterParent.Int64)
	}
	var stored string
	if err := conn.QueryRow(`SELECT COALESCE(category_id::text, '-') FROM transactions WHERE id = $1`, plain).Scan(&stored); err != nil || stored != itoa(existing) {
		t.Errorf("flow in existing category = %s (%v), want %d", stored, err, existing)
	}
	if err := conn.QueryRow(`SELECT COALESCE(category_id::text, '-') FROM transactions WHERE id = $1`, childTx).Scan(&stored); err != nil || stored != itoa(child) {
		t.Errorf("flow in child = %s (%v), want %d", stored, err, child)
	}
	if err := conn.QueryRow(`SELECT COALESCE(category_id::text, '-') FROM transactions WHERE id = $1`, untouched).Scan(&stored); err != nil || stored != itoa(groceries) {
		t.Errorf("untouched flow = %s (%v), want %d", stored, err, groceries)
	}
	var splitCat string
	if err := conn.QueryRow(`SELECT COALESCE(category_id::text, '-') FROM transaction_splits WHERE transaction_id = $1 AND category_id = $2`, splitTx, existing).Scan(&splitCat); err != nil || splitCat != itoa(existing) {
		t.Errorf("split line in existing category = %q (%v), want %d", splitCat, err, existing)
	}
	var hasCols bool
	if err := conn.QueryRow(`SELECT COUNT(*) = 2 FROM information_schema.columns
		WHERE table_name IN ('transactions', 'transaction_splits') AND column_name = 'fixed_asset_account_id'`).Scan(&hasCols); err != nil || !hasCols {
		t.Fatalf("fixed_asset_account_id columns present = %v (%v)", hasCols, err)
	}
	var newChild int64
	if err := conn.QueryRow(`
		INSERT INTO categories (name, slug, icon, color, is_system, parent_id)
		VALUES ('New child', 'new-fixed-child', 'car', '#222222', FALSE, $1) RETURNING id`, existing).Scan(&newChild); err != nil {
		t.Fatalf("new child category: %v", err)
	}
	var u1, u2, u3, u4 bool
	_ = conn.QueryRow(`SELECT txn_in_uncounted_category($1)`, existing).Scan(&u1)
	_ = conn.QueryRow(`SELECT txn_in_uncounted_category($1)`, newChild).Scan(&u2)
	_ = conn.QueryRow(`SELECT txn_in_uncounted_category($1)`, groceries).Scan(&u3)
	// The old child moved up next to Fixed assets, so it is an ordinary
	// category now and keeps its flows.
	_ = conn.QueryRow(`SELECT txn_in_uncounted_category($1)`, child).Scan(&u4)
	if !u1 || !u2 || u3 || u4 {
		t.Fatalf("uncounted check = fixed %v, child %v, groceries %v, moved-up child %v", u1, u2, u3, u4)
	}
	// spend_lines follows the function: the flow in Fixed assets is a
	// transfer (not spending or income), while the moved-up child's flow is not.
	var transfer, childTransfer bool
	if err := conn.QueryRow(`SELECT is_transfer FROM spend_lines WHERE user_id = 1 AND id = $1`, plain).Scan(&transfer); err != nil || !transfer {
		t.Errorf("fixed asset flow is_transfer = %v (%v), want true", transfer, err)
	}
	if err := conn.QueryRow(`SELECT is_transfer FROM spend_lines WHERE user_id = 1 AND id = $1`, childTx).Scan(&childTransfer); err != nil || childTransfer {
		t.Errorf("moved-up child flow is_transfer = %v (%v), want false", childTransfer, err)
	}
	if _, err := conn.Exec(`DELETE FROM categories WHERE id = $1`, newChild); err != nil {
		t.Fatal(err)
	}

	// The asset link columns accept a value and stay nullable.
	if _, err := conn.Exec(`UPDATE transactions SET fixed_asset_account_id = 1 WHERE id = $1`, plain); err != nil {
		t.Fatalf("set link: %v", err)
	}

	mustMigrateTo(t, m, 116)
	var plainCat sql.NullInt64
	if err := conn.QueryRow(`SELECT category_id FROM transactions WHERE id = $1`, plain).Scan(&plainCat); err != nil {
		t.Fatal(err)
	}
	if plainCat.Valid {
		t.Errorf("fixed asset flow category after rollback = %d, want NULL", plainCat.Int64)
	}
	var movedCat sql.NullInt64
	if err := conn.QueryRow(`SELECT category_id FROM transactions WHERE id = $1`, childTx).Scan(&movedCat); err != nil || !movedCat.Valid || movedCat.Int64 != child {
		t.Errorf("moved-up child flow after rollback = %v (%v), want its category %d kept", movedCat, err, child)
	}
	var splitNull int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM transaction_splits WHERE transaction_id = $1 AND category_id IS NULL`, splitTx).Scan(&splitNull); err != nil || splitNull != 1 {
		t.Errorf("split fixed line after rollback null = %d (%v), want 1", splitNull, err)
	}
	var groceriesCat sql.NullInt64
	if err := conn.QueryRow(`SELECT category_id FROM transactions WHERE id = $1`, untouched).Scan(&groceriesCat); err != nil || !groceriesCat.Valid || groceriesCat.Int64 != groceries {
		t.Errorf("untouched flow after rollback = %v (%v), want %d", groceriesCat, err, groceries)
	}
	var deleted bool
	if err := conn.QueryRow(`SELECT deleted_at IS NOT NULL AND is_system FROM categories WHERE id = $1`, existing).Scan(&deleted); err != nil || !deleted {
		t.Errorf("system category soft-deleted = %v (%v)", deleted, err)
	}
	var hasColsAfter bool
	if err := conn.QueryRow(`SELECT COUNT(*) = 0 FROM information_schema.columns
		WHERE table_name IN ('transactions', 'transaction_splits') AND column_name = 'fixed_asset_account_id'`).Scan(&hasColsAfter); err != nil || !hasColsAfter {
		t.Errorf("link columns dropped = %v (%v)", hasColsAfter, err)
	}
	var restored bool
	if err := conn.QueryRow(`SELECT NOT txn_in_uncounted_category($1)`, existing).Scan(&restored); err != nil || !restored {
		t.Errorf("uncounted function restored = %v (%v)", restored, err)
	}

	// A clean database gets the top-level Fixed assets system category.
	cleanURL, cleanUp := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanUp()
	cm, cclose := newMigrator(t, cleanURL, migrations)
	defer cclose()
	mustMigrateTo(t, cm, 117)
	cconn, err := sql.Open("postgres", cleanURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cconn.Close() }()
	if err := cconn.QueryRow(`SELECT name, icon, color, parent_id IS NULL, is_system
		FROM categories WHERE slug = 'fixed-assets' AND deleted_at IS NULL`).
		Scan(&afterName, &afterIcon, &afterColor, &parentNull, &isSystem); err != nil {
		t.Fatalf("clean fixed-assets category: %v", err)
	}
	if afterName != "Fixed assets" || afterIcon != "home" || afterColor != "#64748B" || !parentNull || !isSystem {
		t.Errorf("clean fixed-assets = %q/%q/%q parent null %v system %v", afterName, afterIcon, afterColor, parentNull, isSystem)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
