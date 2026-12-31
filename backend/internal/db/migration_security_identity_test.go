package db_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

type securityIdentityLegacyCase struct {
	name         string
	userFlow     bool // the mis-created asset has another ledger entry
	confirmed    bool // its opening was confirmed by the owner
	twoOriginals bool // matching trades point to two different assets
	mismatch     bool // opening quantity differs from the original ledger
	foreignObs   bool // a non-Plaid balance observation on it
	stockSplit   bool // a split exists for it
	vesting      bool // vesting evidence points at it
	linkChoice   bool // the owner chose it on the link
	otherChoice  bool // the owner chose it for another activity
	otherLink    bool // another security in the account also maps to it
	fixed        bool
}

type securityIdentityState struct {
	linkAsset, symbol, name                string
	wrongOpening, wrongObs, wrongPositions int64
	origTransactions, origObservations     int64
	origQuantity                           string
	cashRows                               int64
	cashAmount                             string
}

// TestMigration000107_MergesMiscreatedSecurityRows covers the data repair for
// a security that got a second asset when the bank changed its ticker. Every
// guard is exercised with a database that must stay untouched.
func TestMigration000107_MergesMiscreatedSecurityRows(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 106)
	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	id := func(query string, args ...any) (out int64) {
		t.Helper()
		if err := conn.QueryRow(query, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return out
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	usd := id(`SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat'`)

	cases := []securityIdentityLegacyCase{
		{name: "fix", fixed: true},
		{name: "userflow", userFlow: true},
		{name: "confirmed", confirmed: true},
		{name: "twoorig", twoOriginals: true},
		{name: "mismatch", mismatch: true},
		{name: "foreignobs", foreignObs: true},
		{name: "split", stockSplit: true},
		{name: "vesting", vesting: true},
		{name: "linkchoice", linkChoice: true},
		{name: "otherchoice", otherChoice: true},
		{name: "otherlink", otherLink: true},
	}
	type seeded struct {
		securityIdentityLegacyCase
		user, account, item, orig, wrong int64
		secID, label                     string
	}
	var seededCases []seeded
	for _, tc := range cases {
		tag := fmt.Sprintf("M107-%s-%d", tc.name, time.Now().UnixNano())
		user := id(`INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
			VALUES ($1, 'x', 'personal', 'personal', $2) RETURNING id`, tag+"@example.test", usd)
		account := id(`INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
			VALUES ($1, $2, 'fixture', 'investment', $3) RETURNING id`, user, tag, usd)
		item := id(`INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc) VALUES ($1, $2, '\x00') RETURNING id`, user, tag)
		orig := id(`INSERT INTO assets (symbol, kind, display_name) VALUES ($1, 'equity', 'Original') RETURNING id`, tag+"-ORIG")
		wrong := id(`INSERT INTO assets (symbol, kind, display_name) VALUES ($1, 'equity', 'Miscreated') RETURNING id`, tag+"-MIS")
		secID := "sec-" + tag

		// Original asset: an opening and a booked Plaid trade (12.5 units).
		exec(`INSERT INTO transactions (user_id, account_id, asset_id, kind, source, amount, transaction_date)
			VALUES ($1, $2, $3, 'opening_balance', 'system', 10, '2026-04-01')`, user, account, orig)
		origTrade := id(`INSERT INTO transactions (user_id, account_id, asset_id, kind, source, amount, transaction_date)
			VALUES ($1, $2, $3, 'trade_leg', 'plaid', 2.5, '2026-05-01') RETURNING id`, user, account, orig)
		security := fmt.Sprintf(`{"security_id":%q,"ticker_symbol":"%s","type":"equity"}`, secID, tag+"-ORIG")
		exec(`INSERT INTO source_records (user_id, plaid_item_id, account_id, source, provider_account_id, source_key, digest,
				product, event, booked_date, outcome, current, transaction_id, asset_id, amount, security, first_seen_at, last_seen_at)
			VALUES ($1, $2, $3, 'plaid', 'provider-acct', $4, $5, 'investment', 'investment', '2026-05-01', 'booked', true, $6, $7, 2.5, $8, now(), now())`,
			user, item, account, tag+"-trade", "digest-"+tag, origTrade, orig, security)
		exec(`INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
			VALUES ($1, $2, $3, 12.5, '2026-05-02T00:00:00Z', 'plaid')`, user, account, orig)
		if tc.fixed {
			// Cash activity on the same security ID lands on a fiat asset and
			// must not count as a second original asset.
			for _, flow := range []struct {
				kind   string
				subtyp string
				amount string
			}{{"dividend", "dividend", "5"}, {"tax", "tax", "-1"}} {
				cash := id(`INSERT INTO transactions (user_id, account_id, asset_id, kind, source, amount, transaction_date)
					VALUES ($1, $2, $3, 'flow', 'plaid', $4, '2026-05-02') RETURNING id`, user, account, usd, flow.amount)
				exec(`INSERT INTO source_records (user_id, plaid_item_id, account_id, source, provider_account_id, source_key, digest,
						product, event, booked_date, outcome, current, transaction_id, asset_id, amount, security, first_seen_at, last_seen_at)
					VALUES ($1, $2, $3, 'plaid', 'provider-acct', $4, $5, 'investment', 'investment', '2026-05-02', 'booked', true, $6, $7, $8, $9, now(), now())`,
					user, item, account, tag+"-"+flow.kind, "digest-"+flow.kind+"-"+tag, cash, usd, flow.amount, security)
			}
		}
		if tc.twoOriginals {
			other := id(`INSERT INTO assets (symbol, kind, display_name) VALUES ($1, 'equity', 'Other original') RETURNING id`, tag+"-ORIG2")
			otherTrade := id(`INSERT INTO transactions (user_id, account_id, asset_id, kind, source, amount, transaction_date)
				VALUES ($1, $2, $3, 'trade_leg', 'plaid', 1, '2026-05-01') RETURNING id`, user, account, other)
			exec(`INSERT INTO source_records (user_id, plaid_item_id, account_id, source, provider_account_id, source_key, digest,
					product, event, booked_date, outcome, current, transaction_id, asset_id, amount, security, first_seen_at, last_seen_at)
				VALUES ($1, $2, $3, 'plaid', 'provider-acct', $4, $5, 'investment', 'investment', '2026-05-01', 'booked', true, $6, $7, 1, $8, now(), now())`,
				user, item, account, tag+"-trade2", "digest2-"+tag, otherTrade, other, security)
		}
		exec(`INSERT INTO positions (user_id, account_id, asset_id, quantity) VALUES ($1, $2, $3, 12.5)`, user, account, orig)

		// Mis-created asset: one automatic opening and Plaid observations only.
		wrongOpeningAmount := "12.5"
		if tc.mismatch {
			wrongOpeningAmount = "13"
		}
		obs := id(`INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
			VALUES ($1, $2, $3, $4, '2026-05-03T00:00:00Z', 'plaid') RETURNING id`, user, account, wrong, wrongOpeningAmount)
		exec(`INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
			VALUES ($1, $2, $3, $4, '2026-05-04T00:00:00Z', 'plaid')`, user, account, wrong, wrongOpeningAmount)
		exec(`INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
			VALUES ($1, $2, $3, $4, '2026-05-05T00:00:00Z', 'plaid')`, user, account, wrong, wrongOpeningAmount)
		acknowledged := "NULL"
		if tc.confirmed {
			acknowledged = "'2026-05-04T00:00:00Z'"
		}
		exec(`INSERT INTO transactions (user_id, account_id, asset_id, kind, source, amount, transaction_date, caused_by_observation_id, acknowledged_at)
			VALUES ($1, $2, $3, 'opening_balance', 'system', $4, '2026-05-03', $5, `+acknowledged+`)`,
			user, account, wrong, wrongOpeningAmount, obs)
		exec(`INSERT INTO positions (user_id, account_id, asset_id, quantity) VALUES ($1, $2, $3, 12.5)`, user, account, wrong)
		link := id(`INSERT INTO plaid_holding_links (account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, as_of, present, parts)
			VALUES ($1, $2, $3, $4, 'Miscreated', $5, false, '2026-05-03T00:00:00Z', true, '[]') RETURNING id`,
			account, item, secID, tag+"-MIS", wrong)
		if tc.userFlow {
			exec(`INSERT INTO transactions (user_id, account_id, asset_id, kind, source, amount, transaction_date)
				VALUES ($1, $2, $3, 'flow', 'manual', 1, '2026-05-06')`, user, account, wrong)
		}
		if tc.foreignObs {
			exec(`INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
				VALUES ($1, $2, $3, 12.5, '2026-05-06T00:00:00Z', 'csv')`, user, account, wrong)
		}
		if tc.stockSplit {
			exec(`INSERT INTO stock_splits (asset_id, effective_on) VALUES ($1, '2026-05-01')`, wrong)
		}
		if tc.vesting {
			exec(`INSERT INTO holding_vesting_evidence (user_id, account_id, asset_id, as_of, source, state)
				VALUES ($1, $2, $3, '2026-05-03T00:00:00Z', 'plaid', 'complete')`, user, account, wrong)
		}
		if tc.linkChoice {
			exec(`UPDATE plaid_holding_links SET chosen_asset_id = $1 WHERE id = $2`, wrong, link)
		}
		if tc.otherChoice {
			exec(`INSERT INTO activity_asset_choices (user_id, account_id, asset_id, chosen_asset_id) VALUES ($1, $2, $3, $4)`,
				user, account, orig, wrong)
		}
		if tc.otherLink {
			exec(`INSERT INTO plaid_holding_links (account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, as_of, present, parts)
				VALUES ($1, $2, $3, $4, 'Other', $5, false, '2026-05-03T00:00:00Z', true, '[]')`,
				account, item, secID+"-other", tag+"-OTHER", wrong)
		}
		seededCases = append(seededCases, seeded{securityIdentityLegacyCase: tc, user: user, account: account, item: item, orig: orig, wrong: wrong, secID: secID, label: tag + "-MIS"})
	}

	readState := func(s seeded) securityIdentityState {
		t.Helper()
		var state securityIdentityState
		if err := conn.QueryRow(`SELECT CAST(source_asset_id AS text), symbol, security_name FROM plaid_holding_links
			WHERE account_id = $1 AND security_id = $2`, s.account, s.secID).Scan(&state.linkAsset, &state.symbol, &state.name); err != nil {
			t.Fatal(err)
		}
		state.wrongOpening = id(`SELECT count(*) FROM transactions WHERE account_id = $1 AND asset_id = $2`, s.account, s.wrong)
		state.wrongObs = id(`SELECT count(*) FROM account_balance_observations WHERE account_id = $1 AND asset_id = $2`, s.account, s.wrong)
		state.wrongPositions = id(`SELECT count(*) FROM positions WHERE account_id = $1 AND asset_id = $2`, s.account, s.wrong)
		state.cashRows = id(`SELECT count(*) FROM transactions WHERE account_id = $1 AND asset_id = $2`, s.account, usd)
		if err := conn.QueryRow(`SELECT COALESCE(SUM(amount), 0)::text FROM transactions WHERE account_id = $1 AND asset_id = $2`, s.account, usd).Scan(&state.cashAmount); err != nil {
			t.Fatal(err)
		}
		state.origTransactions = id(`SELECT count(*) FROM transactions WHERE account_id = $1 AND asset_id = $2`, s.account, s.orig)
		state.origObservations = id(`SELECT count(*) FROM account_balance_observations WHERE account_id = $1 AND asset_id = $2`, s.account, s.orig)
		if err := conn.QueryRow(`SELECT quantity::text FROM positions WHERE account_id = $1 AND asset_id = $2`, s.account, s.orig).Scan(&state.origQuantity); err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := make([]securityIdentityState, len(seededCases))
	for i, s := range seededCases {
		before[i] = readState(s)
	}

	mustMigrateTo(t, m, 107)

	afterMigrate := make([]securityIdentityState, len(seededCases))
	for i, s := range seededCases {
		got := readState(s)
		afterMigrate[i] = got
		if s.fixed {
			if got.linkAsset != fmt.Sprint(s.orig) || got.symbol != s.label || got.name != "Miscreated" {
				t.Errorf("%s: link = %+v, want source asset %d and unchanged labels", s.name, got, s.orig)
			}
			if got.wrongOpening != 0 || got.wrongObs != 0 || got.wrongPositions != 0 {
				t.Errorf("%s: mis-created rows remain: opening=%d obs=%d positions=%d", s.name, got.wrongOpening, got.wrongObs, got.wrongPositions)
			}
			if got.cashRows != 2 || got.cashAmount != before[i].cashAmount {
				t.Errorf("%s: cash rows changed: before %+v after %+v", s.name, before[i], got)
			}
			if got.origTransactions != before[i].origTransactions || got.origObservations != before[i].origObservations || got.origQuantity != before[i].origQuantity {
				t.Errorf("%s: original rows changed: before %+v after %+v", s.name, before[i], got)
			}
			if n := id(`SELECT count(*) FROM assets WHERE id = $1`, s.wrong); n != 1 {
				t.Errorf("%s: asset row for mis-created asset was removed", s.name)
			}
		} else if got != before[i] {
			t.Errorf("%s: untouched case changed: before %+v after %+v", s.name, before[i], got)
		}
	}

	// Running the same migration again changes nothing.
	sqlBytes, err := os.ReadFile(filepath.Join(migrationsPath, "000107_security_identity.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(string(sqlBytes)); err != nil {
		t.Fatalf("rerun 000107: %v", err)
	}
	for i, s := range seededCases {
		if got := readState(s); got != afterMigrate[i] {
			t.Errorf("%s: rerun changed state: before %+v after %+v", s.name, afterMigrate[i], got)
		}
	}
}
