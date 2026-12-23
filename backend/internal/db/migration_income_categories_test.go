package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000090_FilesWhatAccountsEarned: interest, dividends and rewards
// that are already in the book go to their category under Income. What the
// owner decided stays, and so does updated_at.
func TestMigration000090_FilesWhatAccountsEarned(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, path)
	defer closeFn()
	mustMigrateTo(t, m, 89)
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
	category := func(slug string) int64 {
		return id(`SELECT id FROM categories WHERE slug = $1 AND deleted_at IS NULL`, slug)
	}
	usd := id(`SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat'`)
	user := id(`INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m90@example.test', 'x', 'personal', 'personal', $1) RETURNING id`, usd)
	account := id(`INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
		VALUES ($1, 'Broker', 'generic', 'investment', $2) RETURNING id`, user, usd)
	item := id(`INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc) VALUES ($1, 'm90', '\x00') RETURNING id`, user)
	// The owner already had a Rewards category, and one under Investments.
	rewards := id(`INSERT INTO categories (name, slug) VALUES ('Rewards', 'rewards') RETURNING id`)
	cashback := id(`INSERT INTO categories (name, slug, parent_id) VALUES ('Cashback', 'cashback', $1) RETURNING id`, rewards)
	bonus := id(`INSERT INTO categories (name, slug, parent_id) VALUES ('Bonus', 'bonus', $1) RETURNING id`, category("investments"))

	entries := []struct {
		name, amount, product, payload, category, method string
		want, wantMethod                                 string
		id                                               int64
	}{
		{name: "INTEREST", amount: "3", product: "bank", payload: `{"personal_finance_category":{"primary":"INCOME","detailed":"INCOME_INTEREST_EARNED"}}`, category: "income", method: "plaid_default", want: "interest", wantMethod: "plaid_default"},
		{name: "PAYROLL", amount: "9", product: "bank", payload: `{"personal_finance_category":{"primary":"INCOME","detailed":"INCOME_SALARY"}}`, category: "income", method: "plaid_default", want: "income", wantMethod: "plaid_default"},
		{name: "INTEREST", amount: "3", product: "bank", payload: `{"personal_finance_category":{"primary":"INCOME","detailed":"INCOME_INTEREST_EARNED"}}`, category: "income", method: "manual", want: "income", wantMethod: "manual"},
		{name: "Paid out", amount: "4", product: "investment", payload: `{"type":"cash","subtype":"interest"}`, category: "income", method: "plaid_default", want: "interest", wantMethod: "plaid_default"},
		{name: "Interest", amount: "5", product: "investment", payload: `{"type":"transfer","subtype":"transfer"}`, want: "interest", wantMethod: "plaid_default"},
		{name: "Credit card reward", amount: "6", product: "investment", payload: `{"type":"transfer","subtype":"transfer"}`, want: "rewards", wantMethod: "plaid_default"},
		{name: "EXAMPLE CORP REC 01/02/26 PAY 01/03/26 RATE 0.1", amount: "7", product: "investment", payload: `{"type":"cash","subtype":"deposit"}`, category: "transfer", method: "plaid_default", want: "dividends", wantMethod: "plaid_default"},
		{name: "Interest", amount: "8", product: "investment", payload: `{"type":"transfer","subtype":"transfer"}`, category: "transfer", method: "manual", want: "transfer", wantMethod: "manual"},
		{name: "Interest", amount: "8", product: "investment", payload: `{"type":"transfer","subtype":"transfer"}`, method: "manual", wantMethod: "manual"},
		{name: "Interest", amount: "-8", product: "investment", payload: `{"type":"transfer","subtype":"transfer"}`},
		{name: "CREDIT", amount: "8", product: "investment", payload: `{"type":"transfer","subtype":"transfer"}`},
		{name: "CASH BACK REWARD", amount: "8", product: "bank", payload: `{"personal_finance_category":{"primary":"TRANSFER_IN","detailed":"TRANSFER_IN_OTHER_TRANSFER_IN"}}`, want: "rewards", wantMethod: "plaid_default"},
		{name: "Cash Redemption", amount: "8", product: "bank", payload: `{"personal_finance_category":{"primary":"TRANSFER_IN","detailed":"TRANSFER_IN_OTHER_TRANSFER_IN"}}`, category: "transfer", method: "plaid_default", want: "rewards", wantMethod: "plaid_default"},
		{name: "CASH BACK REWARD", amount: "8", product: "bank", payload: `{"personal_finance_category":{"primary":"TRANSFER_IN","detailed":"TRANSFER_IN_OTHER_TRANSFER_IN"}}`, category: "transfer", method: "manual", want: "transfer", wantMethod: "manual"},
		{name: "CASH BACK REWARD", amount: "8", product: "bank", payload: `{"personal_finance_category":{"primary":"TRANSFER_IN","detailed":"TRANSFER_IN_OTHER_TRANSFER_IN"}}`, category: "transfer", method: "rule", want: "transfer", wantMethod: "rule"},
		{name: "CASH BACK REWARD", amount: "8", product: "bank", payload: `{"personal_finance_category":{"primary":"TRANSFER_IN","detailed":"TRANSFER_IN_OTHER_TRANSFER_IN"}}`, category: "transfer", method: "ai", want: "transfer", wantMethod: "ai"},
		{name: "CASH BACK REWARD", amount: "8", product: "bank", payload: `{"personal_finance_category":{"primary":"TRANSFER_IN","detailed":"TRANSFER_IN_OTHER_TRANSFER_IN"}}`, method: "manual", wantMethod: "manual"},
		{name: "CASH BACK REWARD", amount: "-8", product: "bank", payload: `{"personal_finance_category":{"primary":"TRANSFER_IN","detailed":"TRANSFER_IN_OTHER_TRANSFER_IN"}}`, category: "transfer", method: "plaid_default", want: "transfer", wantMethod: "plaid_default"},
		{name: "FROM REWARDS CHECKING", amount: "8", product: "bank", payload: `{"personal_finance_category":{"primary":"TRANSFER_IN","detailed":"TRANSFER_IN_OTHER_TRANSFER_IN"}}`, category: "transfer", method: "plaid_default", want: "transfer", wantMethod: "plaid_default"},
		{name: "REWARDS CREDIT CARD PAYMENT", amount: "8", product: "bank", payload: `{"personal_finance_category":{"primary":"LOAN_PAYMENTS","detailed":"LOAN_PAYMENTS_CREDIT_CARD_PAYMENT"}}`, category: "transfer", method: "plaid_default", want: "transfer", wantMethod: "plaid_default"},
		{name: "ACH DEPOSIT", amount: "8", product: "investment", payload: `{"type":"cash","subtype":"deposit"}`, category: "transfer", method: "plaid_default", want: "transfer", wantMethod: "plaid_default"},
	}
	for i := range entries {
		e := &entries[i]
		e.id = id(`INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, source, description, transaction_date, category_id, categorization_method, updated_at)
			VALUES ($1, $2, $3, 'flow', $4, 'plaid', $5, '2026-05-01', (SELECT id FROM categories WHERE slug = $6), NULLIF($7, ''), '2026-05-02') RETURNING id`,
			user, account, usd, e.amount, e.name, e.category, e.method)
		id(`INSERT INTO plaid_source_rows (user_id, plaid_item_id, account_id, provider_account_id, provider_id, product, event, booked_date, payload_digest, first_request_id, first_seen_at, last_seen_at, outcome, transaction_id, payload)
			VALUES ($1, $2, $3, 'broker', $4::text, $5, 'added', '2026-05-01', $4::text, 'request', now(), now(), 'booked', $4::bigint, $6) RETURNING id`,
			user, item, account, e.id, e.product, e.payload)
	}

	mustMigrateTo(t, m, 90)
	for _, e := range entries {
		var slug, method string
		var untouched bool
		if err := conn.QueryRow(`SELECT COALESCE(c.slug, ''), COALESCE(t.categorization_method, ''), t.updated_at = '2026-05-02'
			FROM transactions t LEFT JOIN categories c ON c.id = t.category_id WHERE t.id = $1`, e.id).Scan(&slug, &method, &untouched); err != nil {
			t.Fatal(err)
		}
		if slug != e.want || method != e.wantMethod || !untouched {
			t.Errorf("%s %s (%s by %s): %q by %q untouched=%v, want %q by %q", e.name, e.amount, e.category, e.method, slug, method, untouched, e.want, e.wantMethod)
		}
	}
	if category("rewards") != rewards {
		t.Error("the existing Rewards category was not taken over")
	}
	income := category("income")
	for _, c := range []int64{rewards, cashback, bonus, category("interest"), category("dividends")} {
		if parent := id(`SELECT parent_id FROM categories WHERE id = $1`, c); parent != income {
			t.Errorf("category %d is under %d, want Income", c, parent)
		}
	}
	for detail, slug := range map[string]string{"INCOME_INTEREST_EARNED": "interest", "INCOME_DIVIDENDS": "dividends", "INCOME_WAGES": "income"} {
		if got := id(`SELECT category_id FROM plaid_category_map WHERE plaid_detailed = $1`, detail); got != category(slug) {
			t.Errorf("%s goes to %d, want %s", detail, got, slug)
		}
	}
}
