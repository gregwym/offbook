package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000104_LowersCashOpeningsByLateSales: an opening that still
// holds the money of late sales goes down by it. Any other difference stays,
// and so does an opening the owner confirmed.
func TestMigration000104_LowersCashOpeningsByLateSales(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 103)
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
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	usd := id(`SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat'`)
	gone := id(`INSERT INTO assets (symbol, kind, display_name) VALUES ('GONE', 'equity', 'Gone') RETURNING id`)
	kept := id(`INSERT INTO assets (symbol, kind, display_name) VALUES ('KEPT', 'equity', 'Kept') RETURNING id`)
	user := id(`INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m104@example.test', 'x', 'personal', 'personal', $1) RETURNING id`, usd)

	// The first report has 100 in cash, and the opening was worked out from it.
	// A purchase of KEPT for 20 was absorbed. Sales of GONE for 30 and 12 were not.
	type book struct {
		account, opening int64
		sales            []int64
	}
	build := func(name, opened string) book {
		b := book{account: id(`INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
			VALUES ($1, $2, 'generic', 'investment', $3) RETURNING id`, user, name, usd)}
		report := func(asset int64, quantity string) int64 {
			return id(`INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
				VALUES ($1, $2, $3, $4, '2026-05-14T18:00:00Z', 'plaid') RETURNING id`, user, b.account, asset, quantity)
		}
		entry := func(asset int64, kind, source, amount, day string, cause any) int64 {
			return id(`INSERT INTO transactions (user_id, account_id, asset_id, kind, source, amount, transaction_date, caused_by_observation_id, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '2026-05-15') RETURNING id`, user, b.account, asset, kind, source, amount, day, cause)
		}
		pair := func(one, two int64) {
			exec(`UPDATE transactions SET transfer_pair_id = CASE id WHEN $1 THEN $2::bigint ELSE $1::bigint END, updated_at = '2026-05-15' WHERE id IN ($1, $2)`, one, two)
		}
		cash, units := report(usd, "100"), report(kept, "5")
		b.opening = entry(usd, "opening_balance", "system", opened, "2026-05-02", cash)
		entry(kept, "opening_balance", "system", "3", "2026-05-02", units)
		pair(entry(kept, "trade_leg", "plaid", "2", "2026-05-02", units), entry(usd, "trade_leg", "plaid", "-20", "2026-05-02", cash))
		for _, sale := range [][3]string{{"-3", "30", "2026-05-04"}, {"-1", "12", "2026-04-20"}} {
			money := entry(usd, "trade_leg", "plaid", sale[1], sale[2], nil)
			pair(entry(gone, "trade_leg", "plaid", sale[0], sale[2], nil), money)
			b.sales = append(b.sales, money)
		}
		entry(gone, "opening_balance", "system", "4", "2026-04-20", report(gone, "0"))
		// After the report.
		entry(usd, "flow", "plaid", "7", "2026-05-20", nil)
		exec(`INSERT INTO positions (user_id, account_id, asset_id, quantity)
			SELECT user_id, account_id, asset_id, SUM(amount) FROM transactions WHERE account_id = $1 GROUP BY user_id, account_id, asset_id`, b.account)
		return b
	}
	broken, confirmed, other := build("Broken", "120"), build("Confirmed", "120"), build("Another difference", "121")
	exec(`UPDATE transactions SET acknowledged_at = '2026-05-16' WHERE id = $1`, confirmed.opening)

	mustMigrateTo(t, m, 104)
	for _, c := range []struct {
		name            string
		book            book
		opened, day     string
		cash, everyUnit string
		absorbed        int64
	}{
		{"broken", broken, "78", "2026-04-20", "107", "0", 2},
		{"confirmed", confirmed, "120", "2026-05-02", "149", "0", 0},
		{"another difference", other, "121", "2026-05-02", "150", "0", 0},
	} {
		var opened, day, cash, units string
		var untouched bool
		if err := conn.QueryRow(`SELECT trim_scale(amount)::text, transaction_date::text, updated_at = '2026-05-15' FROM transactions WHERE id = $1`, c.book.opening).Scan(&opened, &day, &untouched); err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRow(`SELECT trim_scale(quantity)::text, (SELECT trim_scale(quantity)::text FROM positions WHERE account_id = $1 AND asset_id = $3)
			FROM positions WHERE account_id = $1 AND asset_id = $2`, c.book.account, usd, gone).Scan(&cash, &units); err != nil {
			t.Fatal(err)
		}
		absorbed := id(`SELECT COUNT(*) FROM transactions WHERE id IN ($1, $2) AND caused_by_observation_id IS NOT NULL`, c.book.sales[0], c.book.sales[1])
		if opened != c.opened || day != c.day || !untouched || cash != c.cash || units != c.everyUnit || absorbed != c.absorbed {
			t.Errorf("%s: opening %s on %s untouched=%v, cash %s, units %s, absorbed %d", c.name, opened, day, untouched, cash, units, absorbed)
		}
	}
}
