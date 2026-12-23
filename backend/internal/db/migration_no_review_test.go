package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000091_KeepsOpenQuestions: entries that waited for review with
// the bank's category still wait, now as a guess. Categories and updated_at
// stay, a rule that only marked entries reviewed is gone, and an import still
// knows which entries the owner had marked since.
func TestMigration000091_KeepsOpenQuestions(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, path)
	defer closeFn()
	mustMigrateTo(t, m, 90)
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
	food := id(`SELECT id FROM categories WHERE slug = 'groceries' AND deleted_at IS NULL`)
	user := id(`INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m91@example.test', 'x', 'personal', 'personal', $1) RETURNING id`, usd)
	account := id(`INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
		VALUES ($1, 'Card', 'generic', 'credit_card', $2) RETURNING id`, user, usd)
	entries := []struct {
		name               string
		category           bool
		method             string
		reviewed, restored bool
		want               string
		id                 int64
	}{
		{name: "waiting", category: true, method: "plaid_default", want: "guess"},
		{name: "seen", category: true, method: "plaid_default", reviewed: true, want: "plaid_default"},
		{name: "chosen", category: true, method: "manual", want: "manual"},
		{name: "came back", category: true, method: "manual", restored: true, want: "guess"},
		{name: "came back and seen", category: true, method: "manual", restored: true, reviewed: true, want: "manual"},
		{name: "nothing known", want: ""},
	}
	for i := range entries {
		e := &entries[i]
		e.id = id(`INSERT INTO transactions (user_id, account_id, asset_id, amount, source, kind, transaction_date, description,
				category_id, categorization_method, reviewed_at, restored_after_user_delete_at, updated_at)
			VALUES ($1, $2, $3, -1, 'plaid', 'flow', '2026-01-02', $4, CASE WHEN $5 THEN $6::bigint END, NULLIF($7, ''),
				CASE WHEN $8 THEN now() END, CASE WHEN $9 THEN now() END, '2026-01-03') RETURNING id`,
			user, account, usd, e.name, e.category, food, e.method, e.reviewed, e.restored)
	}
	for name, action := range map[string]string{"only review": "", "tags too": "work"} {
		id(`INSERT INTO categorization_rules (user_id, pattern, match_type, mark_reviewed, add_tags)
			VALUES ($1, $2, 'contains', TRUE, array_remove(ARRAY[$3], '')) RETURNING id`, user, name, action)
	}
	// The import booked "waiting", "seen" after a mark of its own, and "chosen".
	// The owner marked "seen" later and took the mark off "chosen".
	job := id(`INSERT INTO ingestion_jobs (user_id, account_id, source, status, reconciliation) VALUES ($1, $2, 'csv', 'completed', jsonb_build_object(
		'version', 'kept', 'booked', jsonb_build_array(
			jsonb_build_object('id', $3::bigint, 'updated', '2026-01-03T00:00:00Z'),
			jsonb_build_object('id', $4::bigint, 'updated', '2026-01-03T00:00:00Z', 'reviewed', TRUE, 'opening_id', 7),
			jsonb_build_object('id', $5::bigint, 'updated', '2026-01-03T00:00:00Z', 'reviewed', TRUE)))) RETURNING id`,
		user, account, entries[0].id, entries[1].id, entries[2].id)
	plain := id(`INSERT INTO ingestion_jobs (user_id, account_id, source, status, reconciliation) VALUES ($1, $2, 'csv', 'completed', '{"version": "x"}') RETURNING id`, user, account)

	mustMigrateTo(t, m, 91)
	if id(`SELECT count(*) FROM ingestion_jobs WHERE id = $1 AND reconciliation ->> 'version' = 'kept'
			AND reconciliation -> 'booked' -> 0 ->> 'updated' = '2026-01-03T00:00:00Z'
			AND reconciliation -> 'booked' -> 1 ->> 'updated' = '0001-01-01T00:00:00Z' AND reconciliation -> 'booked' -> 1 ->> 'opening_id' = '7'
			AND reconciliation -> 'booked' -> 2 ->> 'updated' = '0001-01-01T00:00:00Z'`, job) != 1 {
		t.Error("the import lost which entries the owner had marked")
	}
	if id(`SELECT count(*) FROM ingestion_jobs WHERE id = $1 AND reconciliation = '{"version": "x"}'`, plain) != 1 {
		t.Error("an import without entries changed")
	}
	for _, e := range entries {
		if id(`SELECT count(*) FROM transactions WHERE id = $1 AND COALESCE(categorization_method, '') = $2
			AND (category_id IS NOT NULL) = $3 AND updated_at = '2026-01-03'`, e.id, e.want, e.category) != 1 {
			t.Errorf("%s: want %q", e.name, e.want)
		}
	}
	if id(`SELECT count(*) FROM categorization_rules WHERE user_id = $1 AND deleted_at IS NULL`, user) != 1 {
		t.Error("only the rule with another action is left")
	}
}
