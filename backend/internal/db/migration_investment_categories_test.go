package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000087_FilesTradesAlreadyInTheBook: trades without a category
// go to Investment Buys or Investment Sells. What the owner decided stays, and
// updated_at stays, because undoing an import compares it.
func TestMigration000087_FilesTradesAlreadyInTheBook(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 86)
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
	coin := id(`SELECT id FROM assets WHERE symbol = 'BTC' AND kind = 'crypto'`)
	user := id(`INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m87@example.test', 'x', 'personal', 'personal', $1) RETURNING id`, usd)
	account := id(`INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
		VALUES ($1, 'Broker', 'generic', 'investment', $2) RETURNING id`, user, usd)
	// The list already has a Dividends category with one of its own below it.
	own := id(`INSERT INTO categories (name, slug) VALUES ('Dividends', 'dividends') RETURNING id`)
	below := id(`INSERT INTO categories (name, slug, parent_id) VALUES ('Foreign', 'foreign', $1) RETURNING id`, own)

	leg := func(asset int64, amount, source string, category, method any) int64 {
		return id(`INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, source, transaction_date, category_id, categorization_method, updated_at)
			VALUES ($1, $2, $3, 'trade_leg', $4, $5, '2026-05-01', $6, $7, '2026-05-02') RETURNING id`, user, account, asset, amount, source, category, method)
	}
	trade := func(units, cash, source string, category, method any) [2]int64 {
		legs := [2]int64{leg(coin, units, source, category, method), leg(usd, cash, source, category, method)}
		for i := range legs {
			if _, err := conn.Exec(`UPDATE transactions SET transfer_pair_id = $1, updated_at = '2026-05-02' WHERE id = $2`, legs[1-i], legs[i]); err != nil {
				t.Fatal(err)
			}
		}
		return legs
	}
	fees := id(`SELECT id FROM categories WHERE slug = 'fees-and-charges'`)
	buy, sell := trade("1", "-10", "plaid", nil, nil), trade("-1", "12", "plaid", nil, nil)
	recorded := trade("2", "-20", "manual", nil, "manual")
	left, chosen := trade("3", "-30", "plaid", nil, "manual"), trade("4", "-40", "plaid", fees, "manual")

	check := func(name string, legs [2]int64, slug, method string) {
		t.Helper()
		for _, leg := range legs {
			var gotSlug, gotMethod string
			var untouched bool
			if err := conn.QueryRow(`SELECT COALESCE(c.slug, ''), COALESCE(t.categorization_method, ''), t.updated_at = '2026-05-02'
				FROM transactions t LEFT JOIN categories c ON c.id = t.category_id WHERE t.id = $1`, leg).Scan(&gotSlug, &gotMethod, &untouched); err != nil {
				t.Fatal(err)
			}
			if gotSlug != slug || gotMethod != method || !untouched {
				t.Errorf("%s: %q by %q untouched=%v, want %q by %q", name, gotSlug, gotMethod, untouched, slug, method)
			}
		}
	}
	for range 2 {
		mustMigrateTo(t, m, 87)
		check("buy", buy, "investment-buys", "plaid_default")
		check("sell", sell, "investment-sells", "plaid_default")
		check("recorded by hand", recorded, "investment-buys", "manual")
		check("left uncategorized", left, "", "manual")
		check("chosen", chosen, "fees-and-charges", "manual")
		investments := id(`SELECT id FROM categories WHERE slug = 'investments' AND parent_id IS NULL`)
		for _, c := range []int64{own, below} {
			if parent := id(`SELECT parent_id FROM categories WHERE id = $1`, c); parent != investments {
				t.Errorf("category %d is under %d, want Investments", c, parent)
			}
		}
		if got := id(`SELECT category_id FROM plaid_category_map WHERE plaid_detailed = 'INCOME_DIVIDENDS'`); got != own {
			t.Errorf("bank dividends go to %d, want %d", got, own)
		}
		mustMigrateTo(t, m, 86)
	}
}
