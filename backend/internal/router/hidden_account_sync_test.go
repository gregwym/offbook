package router_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

const emptyBroker = "Fixture Empty"

func (b *relinkBank) hide(hidden bool, names ...string) {
	b.Helper()
	for _, name := range names {
		b.call("PATCH", fmt.Sprintf("/accounts/%d", b.account(name).ID), fields{"is_active": !hidden}, 200, nil)
	}
}

// changing is what differs between two books that say the same: the IDs, and
// when a row was written.
var changing = regexp.MustCompile(`"(\w*id|\w+_at|\w*prices_from|as_of|read_at|key|limited_by)":("[^"]*"|\[[\d,]*\]|\d+|null),?|"?(old|new)-\d{15,}"?`)

// everything is all that the ledger keeps and all that the owner reads.
func (b *relinkBank) everything() []string {
	b.Helper()
	var lines []string
	b.ok(b.db.Raw(`
		WITH mine AS (SELECT * FROM accounts WHERE user_id = @user)
		SELECT concat_ws(' ', 'account', name, account_type, is_active, deleted_at IS NULL) FROM mine
		UNION ALL SELECT concat_ws(' ', 'entry', a.name, t.kind, t.source, t.transaction_date, t.description, s.symbol, t.amount, t.category_id, t.categorization_method, t.deleted_at IS NULL)
			FROM transactions t JOIN mine a ON a.id = t.account_id JOIN assets s ON s.id = t.asset_id
		UNION ALL SELECT concat_ws(' ', 'holds', a.name, s.symbol, p.quantity) FROM positions p JOIN mine a ON a.id = p.account_id JOIN assets s ON s.id = p.asset_id
		UNION ALL SELECT concat_ws(' ', 'reported', a.name, s.symbol, o.observed_quantity, o.source)
			FROM account_balance_observations o JOIN mine a ON a.id = o.account_id JOIN assets s ON s.id = o.asset_id
		UNION ALL SELECT concat_ws(' ', 'record', a.name, r.source_key, r.event, r.outcome, r.current) FROM source_records r JOIN mine a ON a.id = r.account_id
		ORDER BY 1`, map[string]any{"user": b.user.ID}).Scan(&lines).Error)
	const months = "?from=2026-05-01&to=2026-12-20&interval=month"
	for _, path := range []string{"/accounts", "/transactions?limit=100", "/dashboard/summary", "/dashboard/net-worth" + months, "/dashboard/cash-flow" + months, "/dashboard/portfolio" + months,
		"/dashboard/allocation", "/organize", "/plaid/items"} {
		var out any
		b.call("GET", path, nil, 200, &out)
		lines = append(lines, path+" "+asJSON(b.T, out))
	}
	for i, line := range lines {
		lines[i] = changing.ReplaceAllString(line, "")
	}
	return lines
}

// TestHiddenAccount_SyncsLikeAnyOther lets the bank report news about accounts
// that are hidden. Once they are shown again the book must be the same as one
// whose accounts were never hidden.
func TestHiddenAccount_SyncsLikeAnyOther(t *testing.T) {
	openTestDB(t) // skips here too when there is no database: the books below would be empty
	hidden := []string{checking, broker, emptyBroker}
	unnamed := func(c *connection) { c.accounts[0]["mask"] = nil }
	for name, news := range map[string]func(b *relinkBank, c *connection){
		"new, corrected and settled entries, balances and holdings": func(b *relinkBank, c *connection) {
			c.added = []fields{purchase("old-checking", "old-late", "2026-12-01", "Late", 9), purchase("old-checking", "old-fuel", "2026-11-21", "Fuel", 37),
				purchase("old-card", "old-payment", "2026-12-02", "Payment", -30), purchase("old-checking", "old-paid", "2026-12-02", "Card payment", 30)}
			c.modified = []fields{purchase("old-checking", "old-coffee-1", "2026-11-02", "Cafe", 6)}
			c.removed = []string{"old-hold", "old-mistake"}
			c.accounts[0]["balances"] = fields{"current": 940, "iso_currency_code": "USD"}
			c.holdings[0]["quantity"], c.holdings[0]["institution_value"] = 14, 140
			c.trades = append(c.trades, shares("old-broker", "old-more", "2026-12-03"))
			c.accounts = append(c.accounts, bankAccount("old-empty", emptyBroker, "0500", "investment", "brokerage", 0))
			b.sync(c)
			b.sync(c)
		},
		"a new connection with other IDs": func(b *relinkBank, _ *connection) { b.sync(b.connect(secondConnection())) },
		"a new connection that has to ask which account it is": func(b *relinkBank, _ *connection) {
			second := secondConnection()
			unnamed(second)
			b.connect(second)
			path := "/plaid/items/" + second.id + "/relink"
			var review struct {
				Data struct {
					Account  struct{ ID int64 }
					Accounts []struct {
						ID   int64
						Name string
					}
				}
			}
			b.call("GET", path, nil, 200, &review)
			if len(review.Data.Accounts) != 1 || review.Data.Accounts[0].Name != checking {
				b.Fatalf("asked %+v", review.Data)
			}
			b.call("POST", path, fields{"review_id": review.Data.Account.ID, "match_id": review.Data.Accounts[0].ID}, 204, nil)
			b.sync(second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			books := map[bool][]string{}
			for _, hide := range []bool{false, true} {
				t.Run(fmt.Sprintf("hidden=%t", hide), func(t *testing.T) {
					b := newRelinkBank(t)
					first := firstConnection()
					first.accounts = append(first.accounts, bankAccount("old-empty", emptyBroker, "0500", "investment", "brokerage", 0))
					b.connect(first)
					first.accounts = first.accounts[:3]
					if hide {
						b.hide(true, hidden...)
					}
					news(b, first)
					if hide {
						b.staysHidden(hidden)
						b.hide(false, hidden...)
					}
					books[hide] = b.everything()
				})
			}
			if len(books[false]) < 20 {
				t.Fatalf("the book has only %v", books[false])
			}
			same(t, "the book", books[true], books[false])
		})
	}
}

// staysHidden checks what the owner sees while everything but the card is
// hidden, and that the bank added no account.
func (b *relinkBank) staysHidden(names []string) {
	b.Helper()
	var accounts, entries, hidden struct{ Data []fields }
	b.call("GET", "/accounts", nil, 200, &accounts)
	if len(accounts.Data) != 1 || accounts.Data[0]["name"] != card {
		b.Errorf("shows %v", accounts.Data)
	}
	b.call("GET", "/transactions?limit=100", nil, 200, &entries)
	for _, entry := range entries.Data {
		if int64(entry["account_id"].(float64)) != b.account(card).ID {
			b.Errorf("shows the entry %v", entry)
		}
	}
	b.call("GET", "/accounts?is_active=false", nil, 200, &hidden)
	listed := []string{}
	for _, account := range hidden.Data {
		listed = append(listed, account["name"].(string))
		if account["syncing"] != true {
			b.Errorf("%s does not say that it syncs", account["name"])
		}
	}
	slices.Sort(listed)
	same(b.T, "hidden accounts", listed, slices.Sorted(slices.Values(names)))
	var all int64
	b.ok(b.db.Model(&model.Account{}).Where("user_id = ?", b.user.ID).Count(&all).Error)
	if int(all) != len(names)+1 {
		b.Errorf("there are %d accounts", all)
	}
	b.hide(true, card)
	for id, item := range b.listed() {
		if item["replaced"] != true && item["all_hidden"] != true {
			b.Errorf("%s does not say that all its accounts are hidden", id)
		}
	}
	b.hide(false, card)
	marked := map[string]bool{}
	for id, item := range b.listed() {
		feeds, _ := item["hidden_accounts"].([]any)
		for _, name := range feeds {
			marked[name.(string)] = true
		}
		if len(feeds) > 1 && item["all_hidden"] == true { // it feeds the card too
			b.Errorf("%s says that all its accounts are hidden", id)
		}
	}
	same(b.T, "marked in Settings", slices.Sorted(maps.Keys(marked)), slices.Sorted(slices.Values(names)))
}

// TestHiddenAccount_CardStatement settles a statement on a hidden card, which
// is a write like any other.
func TestHiddenAccount_CardStatement(t *testing.T) {
	b := newRelinkBank(t)
	b.connect(firstConnection())
	path := fmt.Sprintf("/accounts/%d/reconciliation/statement", b.account(card).ID)
	b.hide(true, card)
	var preview struct{ Data fields }
	b.call("POST", path, fields{"day": "2026-11-30", "balance": "-60"}, 200, &preview)
	b.call("POST", path, fields{"day": "2026-11-30", "balance": "-60", "save": true, "version": preview.Data["version"]}, 200, nil)
	b.hide(false, card)
	var report struct{ Data any }
	b.call("GET", strings.TrimSuffix(path, "/statement"), nil, 200, &report)
	if !strings.Contains(asJSON(t, report), "2026-11-30") {
		t.Errorf("the statement is missing from %v", report.Data)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
