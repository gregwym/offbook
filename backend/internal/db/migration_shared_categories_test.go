package db_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000078_SharedCategoriesCompatibility verifies legacy custom
// categories become part of the shared catalog without changing IDs or
// references: colliding slugs are made globally unique while role slugs stay
// reserved, same-name different-parent categories remain separate, duplicate
// siblings stay present and distinguishable, and down/up round-trips work.
func TestMigration000078_SharedCategoriesCompatibility(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatalf("resolve migrations path: %v", err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 77)

	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatalf("open ephemeral: %v", err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var usd, userA, userB int64
	if err := conn.QueryRowContext(ctx, `SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat' LIMIT 1`).Scan(&usd); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	for _, u := range []struct {
		id    *int64
		email string
	}{{&userA, "m78-a@example.test"}, {&userB, "m78-b@example.test"}} {
		if err := conn.QueryRowContext(ctx, `
			INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
			VALUES ($1, 'x', 'personal', 'personal', $2) RETURNING id`, u.email, usd).Scan(u.id); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}
	var food, travel int64
	checkRow := func(dst *int64, query string, args ...any) {
		t.Helper()
		if err := conn.QueryRowContext(ctx, query, args...).Scan(dst); err != nil {
			t.Fatalf("query %s: %v", query, err)
		}
	}
	checkRow(&food, `SELECT id FROM categories WHERE slug = 'food-and-dining' AND user_id IS NULL`)
	checkRow(&travel, `SELECT id FROM categories WHERE slug = 'travel' AND user_id IS NULL`)

	mkCategory := func(owner any, name, slug string, parent *int64) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRowContext(ctx, `
			INSERT INTO categories (user_id, parent_id, name, slug, is_system)
			VALUES ($1, $2, $3, $4, FALSE) RETURNING id`, owner, parent, name, slug).Scan(&id); err != nil {
			t.Fatalf("seed category %s/%s: %v", name, slug, err)
		}
		return id
	}
	// Same name under different parents, and the same legacy per-owner slug.
	coffeeA := mkCategory(userA, "Coffee", "coffee", &food)
	coffeeB := mkCategory(userB, "Coffee", "coffee", &travel)
	// User B already owns a numeric-suffixed slug alongside the base slug.
	// The old per-owner unique index allowed this; migration must resolve it
	// without colliding with that live row.
	coffee2B := mkCategory(userB, "Coffee Two", "coffee-2", nil)
	// A legacy custom category whose old owner-local slug collides with a
	// protected system role slug.
	customTransfer := mkCategory(userA, "Team", "transfer", nil)
	// Same name, same parent across two legacy owners: both stay, one gains a
	// distinguishing suffix.
	siblingA := mkCategory(userA, "Shared Sibling", "sib-a", nil)
	siblingB := mkCategory(userB, "Shared Sibling", "sib-b", nil)

	// References to the original category IDs.
	var acct, txnID, ruleID, rule2ID, budgetID int64
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
		VALUES ($1, 'm78-checking', 'fixture', 'checking', $2) RETURNING id`, userA, usd).Scan(&acct); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO transactions (user_id, account_id, asset_id, category_id, amount, source, transaction_date)
		VALUES ($1, $2, $3, $4, -12, 'manual', '2026-05-10') RETURNING id`, userA, acct, usd, coffeeA).Scan(&txnID); err != nil {
		t.Fatalf("seed transaction: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO categorization_rules (user_id, pattern, category_id, match_type)
		VALUES ($1, 'M78', $2, 'contains') RETURNING id`, userB, coffeeA).Scan(&ruleID); err != nil {
		t.Fatalf("seed rule: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO categorization_rules (user_id, pattern, category_id, match_type)
		VALUES ($1, 'M78TWO', $2, 'contains') RETURNING id`, userB, coffee2B).Scan(&rule2ID); err != nil {
		t.Fatalf("seed suffixed rule: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO budgets (user_id, category_id, period, amount)
		VALUES ($1, $2, 'monthly', 50) RETURNING id`, userB, coffeeB).Scan(&budgetID); err != nil {
		t.Fatalf("seed budget: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO plaid_category_map (plaid_primary, plaid_detailed, category_id)
		VALUES ('M78_PRIMARY', 'M78_PRIMARY_DETAIL', $1)`, coffeeB); err != nil {
		t.Fatalf("seed plaid mapping: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO ai_categorization_verdicts (user_id, merchant_key, category_id, confidence, provider, pattern)
		VALUES ($1, 'm78-verdict', $2, 0.9, 'fixture', jsonb_build_object('ref', 0, 'category_slug', 'coffee', 'confidence', 0.9))`, userA, coffeeA); err != nil {
		t.Fatalf("seed verdict: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO ai_categorization_verdicts (user_id, merchant_key, category_id, confidence, provider, pattern)
		VALUES ($1, 'm78-role-collision', $2, 0.9, 'fixture', jsonb_build_object('ref', 0, 'category_slug', 'transfer', 'confidence', 0.9))`, userA, customTransfer); err != nil {
		t.Fatalf("seed role-collision verdict: %v", err)
	}

	mustMigrateTo(t, m, 78)

	read := func(id int64) (name, slug string, parent sql.NullInt64, owner sql.NullInt64) {
		t.Helper()
		if err := conn.QueryRowContext(ctx, `SELECT name, slug, parent_id, user_id FROM categories WHERE id = $1 AND deleted_at IS NULL`, id).
			Scan(&name, &slug, &parent, &owner); err != nil {
			t.Fatalf("read category %d: %v", id, err)
		}
		return
	}
	nameA, slugA, parentA, _ := read(coffeeA)
	nameB, slugB, parentB, _ := read(coffeeB)
	_, slug2B, _, _ := read(coffee2B)
	if nameA != "Coffee" || nameB != "Coffee" || slugA == slugB || slugA != "coffee" || !strings.HasPrefix(slugB, "coffee-") {
		t.Fatalf("legacy same-name categories merged or slug not unique: A=%s/%s B=%s/%s", nameA, slugA, nameB, slugB)
	}
	if slug2B != "coffee-2" || slugB == slug2B || slugB == "coffee-2" {
		t.Fatalf("existing numeric-suffixed slug changed or collided: renamed=%q existing=%q", slugB, slug2B)
	}
	var liveCats, distinctSlugs int
	if err := conn.QueryRowContext(ctx, `SELECT count(*), count(DISTINCT slug) FROM categories WHERE deleted_at IS NULL`).Scan(&liveCats, &distinctSlugs); err != nil {
		t.Fatalf("count live categories: %v", err)
	}
	if liveCats != distinctSlugs {
		t.Fatalf("live slugs not globally unique after up: rows=%d distinct=%d", liveCats, distinctSlugs)
	}
	if !parentA.Valid || parentA.Int64 != food || !parentB.Valid || parentB.Int64 != travel {
		t.Fatalf("parents changed: A=%v B=%v", parentA, parentB)
	}
	_, customTransferSlug, _, _ := read(customTransfer)
	var systemTransferSlug string
	if err := conn.QueryRowContext(ctx, `SELECT slug FROM categories WHERE slug = 'transfer' AND user_id IS NULL AND is_system`).Scan(&systemTransferSlug); err != nil {
		t.Fatalf("system transfer role lost: %v", err)
	}
	if systemTransferSlug != "transfer" || customTransferSlug == "transfer" || customTransferSlug == "" {
		t.Fatalf("role slug collision: system=%q custom=%q", systemTransferSlug, customTransferSlug)
	}
	var verdictPattern string
	if err := conn.QueryRowContext(ctx, `SELECT pattern::text FROM ai_categorization_verdicts WHERE merchant_key = 'm78-role-collision'`).Scan(&verdictPattern); err != nil {
		t.Fatalf("read collision verdict: %v", err)
	}
	if !strings.Contains(verdictPattern, customTransferSlug) || strings.Contains(verdictPattern, `"category_slug": "transfer"`) {
		t.Fatalf("cached verdict slug not updated with renamed category: %s want %s", verdictPattern, customTransferSlug)
	}
	sibAName, sibASlug, _, _ := read(siblingA)
	sibBName, sibBSlug, _, _ := read(siblingB)
	if sibASlug == sibBSlug || sibAName == sibBName || !strings.Contains(sibAName, "Shared Sibling") || !strings.Contains(sibBName, "Shared Sibling") {
		t.Fatalf("duplicate siblings not preserved/distinguishable: A=%s/%s B=%s/%s", sibAName, sibASlug, sibBName, sibBSlug)
	}

	// Old references still point at the same category IDs.
	var gotCat int64
	checkRow(&gotCat, `SELECT category_id FROM transactions WHERE id = $1`, txnID)
	if gotCat != coffeeA {
		t.Fatalf("transaction reference=%d want %d", gotCat, coffeeA)
	}
	checkRow(&gotCat, `SELECT category_id FROM categorization_rules WHERE id = $1`, ruleID)
	if gotCat != coffeeA {
		t.Fatalf("rule reference=%d want %d", gotCat, coffeeA)
	}
	checkRow(&gotCat, `SELECT category_id FROM categorization_rules WHERE id = $1`, rule2ID)
	if gotCat != coffee2B {
		t.Fatalf("suffixed rule reference=%d want %d", gotCat, coffee2B)
	}
	checkRow(&gotCat, `SELECT category_id FROM budgets WHERE id = $1`, budgetID)
	if gotCat != coffeeB {
		t.Fatalf("budget reference=%d want %d", gotCat, coffeeB)
	}
	checkRow(&gotCat, `SELECT category_id FROM plaid_category_map WHERE plaid_primary = 'M78_PRIMARY'`)
	if gotCat != coffeeB {
		t.Fatalf("plaid map reference=%d want %d", gotCat, coffeeB)
	}
	checkRow(&gotCat, `SELECT category_id FROM ai_categorization_verdicts WHERE merchant_key = 'm78-verdict'`)
	if gotCat != coffeeA {
		t.Fatalf("AI cache reference=%d want %d", gotCat, coffeeA)
	}

	// Global slug uniqueness rejects a duplicate live slug.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO categories (name, slug, is_system) VALUES ('Duplicate slug', 'coffee', FALSE)`); err == nil {
		t.Fatal("global slug uniqueness not enforced after up")
	}
	var indexDef string
	if err := conn.QueryRowContext(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'uq_categories_slug'`).Scan(&indexDef); err != nil {
		t.Fatalf("read slug index: %v", err)
	}
	if strings.Contains(indexDef, "COALESCE") || !strings.Contains(indexDef, "(slug)") {
		t.Fatalf("slug index still per-owner: %s", indexDef)
	}

	// Downgrade restores the old owner-scoped index and keeps every row/ref.
	mustMigrateTo(t, m, 77)
	if err := conn.QueryRowContext(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'uq_categories_slug'`).Scan(&indexDef); err != nil {
		t.Fatalf("read old slug index: %v", err)
	}
	if !strings.Contains(indexDef, "COALESCE") {
		t.Fatalf("down did not restore per-owner slug index: %s", indexDef)
	}
	for _, id := range []int64{coffeeA, coffeeB, coffee2B, customTransfer, siblingA, siblingB, txnID} {
		var count int
		table := "categories"
		if id == txnID {
			table = "transactions"
		}
		if err := conn.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE id = $1`, table), id).Scan(&count); err != nil || count != 1 {
			t.Fatalf("row %s/%d lost on down: count=%d err=%v", table, id, count, err)
		}
	}

	// Re-applying the migration is clean and references remain intact.
	mustMigrateTo(t, m, 78)
	checkRow(&gotCat, `SELECT category_id FROM transactions WHERE id = $1`, txnID)
	if gotCat != coffeeA {
		t.Fatalf("transaction reference after re-up=%d want %d", gotCat, coffeeA)
	}
	checkRow(&gotCat, `SELECT category_id FROM categorization_rules WHERE id = $1`, rule2ID)
	if gotCat != coffee2B {
		t.Fatalf("suffixed rule reference after re-up=%d want %d", gotCat, coffee2B)
	}
	if got := scalarInt(t, conn, `SELECT count(*) FROM categories WHERE id IN (`+fmt.Sprintf("%d,%d,%d,%d,%d,%d", coffeeA, coffeeB, coffee2B, customTransfer, siblingA, siblingB)+`) AND deleted_at IS NULL`); got != 6 {
		t.Fatalf("preserved categories after re-up=%d want 6", got)
	}
}
