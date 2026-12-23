package db_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000092_OneTableForWhatSourcesSaid: every bank ID, saved
// original and imported line that was in the book ends up as one kind of
// record behind its entry.
func TestMigration000092_OneTableForWhatSourcesSaid(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, path)
	defer closeFn()
	mustMigrateTo(t, m, 91)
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
	stock := id(`INSERT INTO assets (symbol, kind) VALUES ('ZZTEST', 'equity') RETURNING id`)
	user := id(`INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m92@example.test', 'x', 'personal', 'personal', $1) RETURNING id`, usd)
	account := func(name, kind string) int64 {
		return id(`INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id, plaid_account_id)
			VALUES ($1, $2::text, 'generic', $3, $4, 'bank-' || $2::text) RETURNING id`, user, name, kind, usd)
	}
	checking, broker, savings := account("checking", "checking"), account("broker", "investment"), account("savings", "savings")
	first := id(`INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc) VALUES ($1, 'm92-first', '\x00') RETURNING id`, user)
	second := id(`INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc) VALUES ($1, 'm92-second', '\x00') RETURNING id`, user)
	job := id(`INSERT INTO ingestion_jobs (user_id, account_id, source, file_name, status) VALUES ($1, $2, 'csv', 'may.csv', 'completed') RETURNING id`, user, checking)

	entry := func(account, asset int64, amount, source, name, bankID string) int64 {
		return id(`INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, source, description, transaction_date, plaid_transaction_id, external_id)
			VALUES ($1, $2, $3, CASE WHEN $2::bigint = $8::bigint THEN 'trade_leg' ELSE 'flow' END, $4, $5, $6, '2026-05-01', NULLIF($7::text, ''), NULLIF($7::text, '')) RETURNING id`,
			user, account, asset, amount, source, name, bankID, broker)
	}
	record := func(item int64, account any, product, key, digest, amount, name, outcome, reason, at string, transaction int64) int64 {
		return id(`INSERT INTO plaid_source_rows (user_id, plaid_item_id, account_id, provider_account_id, provider_id, product, event, booked_date, payload_digest, first_request_id, first_seen_at, last_seen_at, outcome, reason, transaction_id, payload)
			VALUES ($1, $2, $3, 'bank', $4, $5, 'added', '2026-05-01', $6, 'request', $7::timestamptz, $7::timestamptz, $8, $9, NULLIF($10::bigint, 0), json_build_object('amount', $11::numeric, 'name', $12::text)) RETURNING id`,
			user, item, account, key, product, digest, at, outcome, reason, transaction, amount, name)
	}
	evidence := func(account int64, source, key, decision string, job any, transaction int64, withdrawn bool) int64 {
		return id(`INSERT INTO activity_evidence (user_id, account_id, source, source_key, digest, job_id, line, asset_id, amount, posted, transaction_id, decision, original, withdrawn_at)
			VALUES ($1, $2, $3, $4, 'digest', $5, 3, $6, -7, '2026-05-01', NULLIF($7::bigint, 0), $8, '{"description":"LUNCH"}', CASE WHEN $9::boolean THEN now() END) RETURNING id`,
			user, account, source, key, job, usd, transaction, decision, withdrawn)
	}

	dinner := entry(checking, usd, "-5", "plaid", "DINNER", "posted")
	record(first, checking, "bank", "pending", "p", "5", "DINNER", "booked", "", "2026-05-01", dinner)
	record(first, checking, "bank", "posted", "v1", "5", "DINNER", "booked", "", "2026-05-02", dinner)
	record(first, checking, "bank", "posted", "v2", "5", "DINNER", "booked", "", "2026-05-03", dinner)
	// Two equal coffees, seen again by a connection that was never set up.
	coffees := []int64{entry(checking, usd, "-3", "plaid", "COFFEE", "c1"), entry(checking, usd, "-3", "plaid", "COFFEE", "c2")}
	for i, n := range []string{"n1", "n2", "n3"} {
		record(second, checking, "bank", n, n, "3", "Coffee", "pending_review", "account_or_history_review", fmt.Sprintf("2026-06-0%d", i+1), 0)
	}
	shares, cash := entry(broker, stock, "2", "plaid", "BUY", "trade"), entry(broker, usd, "-20", "plaid", "BUY", "trade:cash")
	record(first, broker, "investment", "trade", "t", "20", "BUY", "booked", "", "2026-05-01", shares)
	lunch := entry(checking, usd, "-7", "csv", "LUNCH", "")
	record(first, checking, "bank", "lunch", "l", "7", "LUNCH", "linked", "", "2026-05-01", lunch)
	evidence(checking, "csv", "line-3", "created", job, lunch, false)
	evidence(checking, "csv", "undone", "created", job, 0, true)
	evidence(checking, "plaid", "lunch", "linked", nil, lunch, false)
	record(first, checking, "bank", "unsure", "u", "7", "LUNCH", "pending_review", "", "2026-05-01", 0)
	evidence(checking, "plaid", "unsure", "review", nil, 0, false)
	// Moved by the owner: the bank still reports it for the checking account.
	rent := entry(savings, usd, "-8", "plaid", "RENT", "rent")
	record(first, checking, "bank", "rent", "r", "8", "RENT", "booked", "", "2026-05-01", rent)
	// Reported again while the connection followed none of the accounts.
	record(second, nil, "bank", "rent", "r", "8", "RENT", "pending_review", "no_account", "2026-05-02", 0)
	// A trade a file brought in and the bank reported too.
	fileShares, fileCash := entry(broker, stock, "4", "csv", "BUY", ""), entry(broker, usd, "-40", "csv", "BUY", "")
	if _, err := conn.Exec(`UPDATE transactions SET transfer_pair_id = CASE id WHEN $1 THEN $2::bigint ELSE $1 END WHERE id IN ($1, $2)`, fileShares, fileCash); err != nil {
		t.Fatal(err)
	}
	evidence(broker, "csv", "line-4", "created", job, fileShares, false)
	record(first, broker, "investment", "both", "b", "40", "BUY", "linked", "", "2026-05-01", fileShares)
	evidence(broker, "plaid", "both", "linked", nil, fileShares, false)
	groceries := entry(checking, usd, "-9", "csv", "GROCERIES", "")
	if _, err := conn.Exec(`UPDATE transactions SET import_job_id = $1 WHERE id = $2`, job, groceries); err != nil {
		t.Fatal(err)
	}

	mustMigrateTo(t, m, 92)
	if got := id(`SELECT account_id FROM source_records WHERE source_key = 'rent' AND current`); got != checking {
		t.Errorf("the record of a moved entry is in account %d, want %d: the next sync looks for it there", got, checking)
	}
	rows, err := conn.Query(`SELECT concat_ws(' ', s.source, s.source_key, CASE WHEN s.current THEN 'current' END, s.outcome, NULLIF(s.reason, ''), s.amount::float8, 'job=' || (s.job_id = $1)),
			COALESCE(s.transaction_id, 0), COALESCE(s.cash_transaction_id, 0)
		FROM source_records s ORDER BY s.source DESC, s.source_key, s.id`, job)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	type link struct{ entry, cash int64 }
	got := map[string]link{}
	for rows.Next() {
		var text string
		var l link
		if err := rows.Scan(&text, &l.entry, &l.cash); err != nil {
			t.Fatal(err)
		}
		if _, ok := got[text]; ok {
			text += " again"
		}
		got[text] = l
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := map[string]link{
		"plaid pending booked -5":                                                     {dinner, 0},
		"plaid posted booked -5":                                                      {dinner, 0},
		"plaid posted current booked -5":                                              {dinner, 0},
		"plaid c1 current booked no_original -3":                                      {coffees[0], 0},
		"plaid c2 current booked no_original -3":                                      {coffees[1], 0},
		"plaid n1 linked other_connection -3":                                         {coffees[0], 0},
		"plaid n2 linked other_connection -3":                                         {coffees[1], 0},
		"plaid n3 pending_review account_or_history_review -3":                        {},
		"plaid trade current booked 2":                                                {shares, cash},
		"plaid lunch current linked -7":                                               {lunch, 0},
		"plaid unsure current pending_review possible_overlap -7":                     {},
		"plaid rent pending_review no_account":                                        {},
		"plaid rent current booked -8":                                                {rent, 0},
		"plaid both current linked -7":                                                {fileShares, fileCash},
		"csv line-4 current booked -7 job=true":                                       {fileShares, fileCash},
		"csv line-3 current booked -7 job=true":                                       {lunch, 0},
		"csv undone booked -7 job=true":                                               {},
		fmt.Sprintf("csv entry:%d current booked no_original -9 job=true", groceries): {groceries, 0},
	}
	for text, l := range want {
		if g, ok := got[text]; !ok || g != l {
			t.Errorf("%s: links %v (found %v), want %v", text, g, ok, l)
		}
	}
	for text, l := range got {
		if _, ok := want[text]; !ok {
			t.Errorf("unexpected record %s %v", text, l)
		}
	}
}
