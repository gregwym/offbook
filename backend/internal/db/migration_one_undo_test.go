package db_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/service/records"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000093_RunsCanStillBeUndone: runs from before the migration
// become receipts, and the one undo puts back what each of them changed.
func TestMigration000093_RunsCanStillBeUndone(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, path)
	defer closeFn()
	mustMigrateTo(t, m, 92)
	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	id := func(query string, args ...any) (id int64) {
		t.Helper()
		if err := conn.QueryRow(query, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return id
	}
	usd := id(`SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat'`)
	user := id(`INSERT INTO users (email, password_hash, is_admin, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m93@example.test', 'x', TRUE, 'personal', 'personal', $1) RETURNING id`, usd)
	account := id(`INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
		VALUES ($1, 'checking', 'generic', 'checking', $2) RETURNING id`, user, usd)
	category := func(slug string) int64 {
		return id(`INSERT INTO categories (name, slug) VALUES ($1::text, $1::text) RETURNING id`, slug)
	}
	before, after, made := category("m93-before"), category("m93-after"), category("m93-made")
	entry := func(category int64) int64 {
		return id(`INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, source, transaction_date, category_id, categorization_method, hidden_at, tags)
			VALUES ($1, $2, $3, 'flow', -5, 'plaid', '2026-05-01', $4, 'rule', '2026-05-02 03:04:05.678+00', '{new}') RETURNING id`, user, account, usd, category)
	}
	run := func(scope string, created, undone string) int64 {
		return id(`INSERT INTO rule_apply_runs (user_id, scope, rows_changed, created_categories, undone_at) VALUES ($1, $2, 1, $3, NULLIF($4, '')::timestamptz) RETURNING id`, user, scope, created, undone)
	}
	// The run found the entry in the before category, visible and without tags.
	change := func(run, entry int64) {
		id(`INSERT INTO rule_apply_changes (run_id, transaction_id, prev_category_id, prev_categorization_method, applied_updated_at)
			SELECT $1, id, $2, 'plaid_default', updated_at FROM transactions WHERE id = $3 RETURNING id`, run, before, entry)
	}
	rules := run("all", "{}", "")
	same, edited := entry(after), entry(after)
	change(rules, same)
	change(rules, edited)
	if _, err := conn.Exec(`UPDATE transactions SET category_id = $1, categorization_method = 'manual', updated_at = now() + interval '1 minute' WHERE id = $2`, made, edited); err != nil {
		t.Fatal(err)
	}
	organized := entry(made)
	renamed := category("m93-renamed")
	change(run("organize", fmt.Sprintf("{%d,%d}", made, renamed), ""), organized)
	if _, err := conn.Exec(`UPDATE categories SET name = 'My own name', updated_at = now() + interval '1 minute' WHERE id = $1`, renamed); err != nil {
		t.Fatal(err)
	}
	taken := entry(before)
	change(run("auto", "{}", "2026-05-03"), taken)

	mustMigrateTo(t, m, 93)
	mustMigrateTo(t, m, 112) // the undo code reads the newest tables
	db, err := gorm.Open(postgres.Open(ephemeral), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if pool, err := db.DB(); err == nil {
		defer func() { _ = pool.Close() }()
	}
	svc := records.New(db, nil)
	last := func() records.Run {
		t.Helper()
		runs, err := svc.LastRuns(t.Context(), user)
		if err != nil || len(runs) != 1 {
			t.Fatalf("runs to undo: %+v, %v; the automatic one was undone before", runs, err)
		}
		return runs[0]
	}
	undo := func(run records.Run) (restored, kept int) {
		t.Helper()
		out, err := svc.Undo(t.Context(), user, run.ID, false)
		if err != nil {
			t.Fatal(err)
		}
		return len(out.Changes), len(out.Kept)
	}
	state := func(entry int64) (out string) {
		t.Helper()
		if err := conn.QueryRow(`SELECT concat_ws(' ', c.slug, t.categorization_method, CASE WHEN t.hidden_at IS NULL THEN 'visible' ELSE 'hidden' END, t.tags)
			FROM transactions t LEFT JOIN categories c ON c.id = t.category_id AND c.deleted_at IS NULL WHERE t.id = $1`, entry).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// The category Organize made is in use by the edited entry, so it stays.
	if r := last(); r.Origin != "organize" || r.Changed != 1 {
		t.Errorf("last run %+v", r)
	}
	if restored, kept := undo(last()); restored != 1 || kept != 1 {
		t.Errorf("Organize: restored %d and kept %d, want 1 and its category", restored, kept)
	}
	if left := id(`SELECT count(*) FROM categories WHERE id = $1 AND name = 'My own name' AND deleted_at IS NULL`, renamed); left != 1 {
		t.Error("undoing Organize removed a category the owner had renamed")
	}
	if r := last(); r.Origin != "rules" || r.Changed != 2 {
		t.Errorf("last run %+v", r)
	}
	if restored, kept := undo(last()); restored != 1 || kept != 1 {
		t.Errorf("rules: restored %d and kept %d, want 1 and 1", restored, kept)
	}
	for entry, want := range map[int64]string{
		same: "m93-before plaid_default visible {}", organized: "m93-before plaid_default visible {}",
		edited: "m93-made manual hidden {new}", taken: "m93-before rule hidden {new}",
	} {
		if got := state(entry); got != want {
			t.Errorf("entry %d is %q, want %q", entry, got, want)
		}
	}
}
