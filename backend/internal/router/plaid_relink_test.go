package router_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type fields = map[string]any

// connection is what one bank connection reports. Its item ID is also its
// public token.
type connection struct {
	id       string
	accounts []fields
	history  []fields // the bank's current list, sent when reading from the start
	added    []fields // what changed since, sent once
	modified []fields
	removed  []string
	holdings []fields
	trades   []fields
	gone     bool // removed at Plaid
	expires  any  // consent_expiration_time
}

// relinkBank is a bank the owner connects to more than once.
type relinkBank struct {
	*testing.T
	db          *gorm.DB
	user        model.User
	app         http.Handler
	session     *http.Cookie
	connections map[string]*connection
	refuse      string // the Plaid error code every /item/remove answers with
}

func newRelinkBank(t *testing.T) *relinkBank {
	t.Helper()
	b := &relinkBank{T: t, db: openTestDB(t), connections: map[string]*connection{}}
	hash, err := testutil.PasswordHash("synthetic-only-password")
	b.ok(err)
	b.user = model.User{Email: fmt.Sprintf("relink-%d@example.test", time.Now().UnixNano()), PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
	b.ok(b.db.Create(&b.user).Error)
	t.Cleanup(func() {
		b.ok(b.db.Where("user_id = ?", b.user.ID).Delete(&model.Account{}).Error)
		b.ok(b.db.Where("user_id = ?", b.user.ID).Delete(&model.PlaidItem{}).Error)
	})
	server := httptest.NewServer(http.HandlerFunc(b.serve))
	t.Cleanup(server.Close)
	b.app = router.New(config.Config{SessionSecret: "synthetic-only-session", PlaidClientID: "fixture", PlaidSecret: "fixture",
		PlaidEnv: server.URL, PlaidTokenKey: make([]byte, 32)}, b.db)
	b.call("POST", "/auth/signin", fields{"email": b.user.Email, "password": "synthetic-only-password"}, 200, nil)
	return b
}

func (b *relinkBank) ok(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func (b *relinkBank) serve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AccessToken string `json:"access_token"`
		PublicToken string `json:"public_token"`
		Cursor      string `json:"cursor"`
	}
	b.ok(json.NewDecoder(r.Body).Decode(&in))
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/link/token/create" {
		b.ok(json.NewEncoder(w).Encode(fields{"link_token": "link-fixture", "expiration": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "request_id": "fixture"}))
		return
	}
	c := b.connections[in.AccessToken+in.PublicToken]
	code := ""
	if c.gone {
		code = "ITEM_NOT_FOUND"
	} else if r.URL.Path == "/item/remove" {
		code = b.refuse
	}
	if code != "" {
		w.WriteHeader(http.StatusBadRequest)
		b.ok(json.NewEncoder(w).Encode(fields{"error_type": "ITEM_ERROR", "error_code": code,
			"error_message": "private " + in.AccessToken, "display_message": nil, "request_id": "fixture"}))
		return
	}
	products := []string{"transactions"}
	if len(c.holdings) > 0 {
		products = append(products, "investments")
	}
	out := fields{"request_id": "fixture", "accounts": c.accounts,
		"item": fields{"item_id": c.id, "institution_id": "ins_fixture", "institution_name": "Fixture Bank", "products": products, "consented_products": products, "consent_expiration_time": c.expires}}
	securities := []fields{{"security_id": "equity", "name": "Fixture Fund", "type": "equity", "ticker_symbol": "FTEQ", "iso_currency_code": "USD", "close_price": 10}}
	switch r.URL.Path {
	case "/item/public_token/exchange":
		out = fields{"access_token": c.id, "item_id": c.id, "request_id": "fixture"}
	case "/item/get", "/accounts/get":
	case "/item/remove":
		c.gone, out = true, fields{"request_id": "fixture"}
	case "/investments/holdings/get":
		out["holdings"], out["securities"] = c.holdings, securities
	case "/investments/transactions/get":
		out["investment_transactions"], out["total_investment_transactions"], out["securities"] = c.trades, len(c.trades), securities
	case "/transactions/sync":
		removed := []fields{}
		for _, id := range c.removed {
			removed = append(removed, fields{"transaction_id": id})
		}
		out = fields{"added": c.added, "modified": c.modified, "removed": removed}
		if in.Cursor == "" {
			out = fields{"added": c.history, "modified": []fields{}, "removed": []fields{}}
		}
		c.added, c.modified, c.removed = []fields{}, []fields{}, nil
		out["next_cursor"], out["has_more"], out["request_id"], out["transactions_update_status"] = "read", false, "fixture", "HISTORICAL_UPDATE_COMPLETE"
	default:
		b.Errorf("unexpected provider route %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
	b.ok(json.NewEncoder(w).Encode(out))
}

func (b *relinkBank) call(method, path string, body any, want int, into any) {
	b.Helper()
	raw, err := json.Marshal(body)
	b.ok(err)
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	if b.session != nil {
		req.AddCookie(b.session)
	}
	res := httptest.NewRecorder()
	b.app.ServeHTTP(res, req)
	if res.Code != want {
		b.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
	}
	if cookies := res.Result().Cookies(); b.session == nil && len(cookies) > 0 {
		b.session = cookies[0]
	}
	if into != nil {
		b.ok(json.Unmarshal(res.Body.Bytes(), into))
	}
}

// connect links a connection and syncs it once.
func (b *relinkBank) connect(c *connection) *connection {
	b.Helper()
	c.id = fmt.Sprintf("%s-%d", c.id, time.Now().UnixNano())
	c.added, c.modified = []fields{}, []fields{}
	b.connections[c.id] = c
	b.call("POST", "/plaid/link/exchange", fields{"public_token": c.id}, 201, nil)
	b.sync(c)
	return c
}

func (b *relinkBank) sync(c *connection) {
	b.Helper()
	b.call("POST", "/plaid/items/"+c.id+"/sync", nil, 204, nil)
}

func (b *relinkBank) account(name string) model.Account {
	b.Helper()
	var rows []model.Account
	b.ok(b.db.Where("user_id = ? AND name = ?", b.user.ID, name).Find(&rows).Error)
	if len(rows) != 1 {
		b.Fatalf("there are %d accounts named %q", len(rows), name)
	}
	return rows[0]
}

// ledger lists the bank entries of an account as "day name amount".
func (b *relinkBank) ledger(name string) []string {
	b.Helper()
	out := []string{}
	for _, row := range b.entries(name) {
		out = append(out, fmt.Sprintf("%s %s %s", row.TransactionDate.Format(time.DateOnly), *row.Description, row.Amount))
	}
	slices.Sort(out)
	return out
}

func (b *relinkBank) entries(name string) []model.Transaction {
	b.Helper()
	var rows []model.Transaction
	b.ok(b.db.Where("account_id = ? AND source = 'plaid'", b.account(name).ID).Order("transaction_date, id").Find(&rows).Error)
	return rows
}

func (b *relinkBank) holds(name, symbol, want string) {
	b.Helper()
	var got decimal.Decimal
	b.ok(b.db.Raw(`SELECT COALESCE(SUM(p.quantity), 0) FROM positions p JOIN assets a ON a.id = p.asset_id
		WHERE p.account_id = ? AND a.symbol = ?`, b.account(name).ID, symbol).Row().Scan(&got))
	if got.String() != want {
		b.Errorf("%s holds %s %s, want %s", name, got, symbol, want)
	}
}

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %v\nwant %v", what, got, want)
	}
}

const (
	checking = "Fixture Checking"
	card     = "Fixture Card"
	broker   = "Fixture Brokerage"
)

func bankAccount(id, name string, mask any, kind, subtype string, balance float64) fields {
	return fields{"account_id": id, "name": name, "mask": mask, "type": kind, "subtype": subtype,
		"balances": fields{"current": balance, "iso_currency_code": "USD"}}
}

func purchase(account, id, day, name string, amount float64) fields {
	return fields{"account_id": account, "transaction_id": id, "date": day, "name": name, "amount": amount, "iso_currency_code": "USD", "pending": false}
}

// firstConnection has two equal coffees, a pending fuel hold, a card charge
// and a share purchase.
func firstConnection() *connection {
	hold := purchase("old-checking", "old-hold", "2026-11-20", "Fuel", 40)
	hold["pending"] = true
	return &connection{
		id: "old",
		accounts: []fields{
			bankAccount("old-checking", checking, "0200", "depository", "checking", 1000),
			bankAccount("old-card", card, "0300", "credit", "credit card", 60),
			bankAccount("old-broker", broker, "0400", "investment", "brokerage", 100),
		},
		history: []fields{
			purchase("old-checking", "old-coffee-1", "2026-11-02", "Cafe", 5),
			purchase("old-checking", "old-coffee-2", "2026-11-02", "Cafe", 5),
			purchase("old-checking", "old-mistake", "2026-11-03", "Mistake", 8), hold,
			purchase("old-card", "old-dinner", "2026-11-05", "Dinner", 60),
		},
		holdings: []fields{{"account_id": "old-broker", "security_id": "equity", "quantity": 10, "institution_price": 10, "institution_value": 100, "iso_currency_code": "USD"}},
		trades:   []fields{shares("old-broker", "old-shares", "2026-11-04")},
	}
}

func shares(account, id, day string) fields {
	return fields{"account_id": account, "investment_transaction_id": id, "security_id": "equity", "name": "Buy shares", "type": "buy", "subtype": "buy",
		"quantity": 4, "price": 10, "amount": 40, "fees": 0, "iso_currency_code": "USD", "date": day}
}

// secondConnection reports the same accounts under other IDs, one purchase a
// day later, the fuel settled at another price, and more history.
func secondConnection() *connection {
	return &connection{
		id: "new",
		accounts: []fields{
			bankAccount("new-checking", checking, "0200", "depository", "checking", 950),
			bankAccount("new-card", card, "0300", "credit", "credit card", 60),
			bankAccount("new-broker", broker, "0400", "investment", "brokerage", 100),
		},
		history: []fields{
			purchase("new-checking", "new-coffee-1", "2026-11-02", "CAFE 001", 5),
			purchase("new-checking", "new-coffee-2", "2026-11-03", "CAFE 001", 5),
			purchase("new-checking", "new-mistake", "2026-11-03", "Mistake", 8),
			purchase("new-checking", "new-fuel", "2026-11-21", "Fuel", 37),
			purchase("new-checking", "new-early", "2026-06-01", "Early", 25),
			purchase("new-card", "new-dinner", "2026-11-05", "Dinner", 60),
		},
		holdings: []fields{{"account_id": "new-broker", "security_id": "equity", "quantity": 10, "institution_price": 10, "institution_value": 100, "iso_currency_code": "USD"}},
		trades:   []fields{shares("new-broker", "new-shares", "2026-11-04")},
	}
}

func TestReplacingAConnection(t *testing.T) {
	b := newRelinkBank(t)
	first := b.connect(firstConnection())
	before := b.entries(checking)
	coffees := []int64{before[0].ID, before[1].ID}
	b.call("PATCH", fmt.Sprintf("/transactions/%d", coffees[0]), fields{"notes": "with a friend"}, 200, nil)
	b.call("DELETE", fmt.Sprintf("/transactions/%d", before[2].ID), nil, 204, nil)
	trade := b.entries(broker)

	second := b.connect(secondConnection())
	want := []string{"2026-06-01 Early -25", "2026-11-02 Cafe -5", "2026-11-02 Cafe -5", "2026-11-21 Fuel -37"}
	same(t, "checking", b.ledger(checking), want)
	same(t, "card", b.ledger(card), []string{"2026-11-05 Dinner -60"})
	if after := b.entries(broker); len(after) != len(trade) || after[0].ID != trade[0].ID || !strings.HasPrefix(testutil.BankIDOf(t, b.db, after[0].ID), "new-shares") {
		t.Errorf("the trade was not carried over: %+v", after)
	}
	b.holds(checking, "USD", "950")
	b.holds(card, "USD", "-60")
	b.holds(broker, "FTEQ", "10")
	var noted model.Transaction
	b.ok(b.db.First(&noted, coffees[0]).Error)
	if noted.Notes == nil || *noted.Notes != "with a friend" {
		t.Error("a note was lost")
	}

	t.Run("an entry lists what both connections said, wherever it is kept", func(t *testing.T) {
		listed := func(account, entry int64) []string {
			var out struct{ Data []model.SourceRecord }
			b.call("GET", fmt.Sprintf("/accounts/%d/source-records?transaction_id=%d", account, entry), nil, 200, &out)
			var lines []string
			for _, row := range out.Data {
				var detail struct{ Data struct{ Entries []fields } }
				b.call("GET", fmt.Sprintf("/accounts/%d/source-records/%d", account, row.ID), nil, 200, &detail)
				lines = append(lines, fmt.Sprintf("%s %s current=%v entries=%d", strings.TrimRight(row.SourceKey, "-0123456789"), row.Outcome, row.Current, len(detail.Data.Entries)))
			}
			slices.Sort(lines)
			return lines
		}
		want := []string{"new-coffee booked current=true entries=1", "old-coffee booked current=false entries=1"}
		same(t, "sources", listed(b.account(checking).ID, coffees[0]), want)
		move := func(account int64) {
			b.ok(b.db.Model(&model.Transaction{}).Where("id = ?", coffees[0]).Update("account_id", account).Error)
		}
		move(b.account(card).ID)
		same(t, "sources after a move", listed(b.account(card).ID, coffees[0]), want)
		b.sync(second)
		same(t, "card", b.ledger(card), []string{"2026-11-02 Cafe -5", "2026-11-05 Dinner -60"})
		move(b.account(checking).ID)
	})
	t.Run("later changes find the carried entries", func(t *testing.T) {
		second.modified = []fields{purchase("new-checking", testutil.BankIDOf(t, b.db, noted.ID), "2026-11-02", "CAFE 001", 6)}
		second.removed = []string{"new-dinner"}
		b.sync(second)
		b.ok(b.db.First(&noted, coffees[0]).Error)
		if noted.Amount.String() != "-6" || *noted.Notes != "with a friend" {
			t.Errorf("the correction left %s with note %q", noted.Amount, *noted.Notes)
		}
		same(t, "card", b.ledger(card), []string{})
	})
	t.Run("the older connection stands by", func(t *testing.T) {
		held := b.ledger(checking)
		first.added = []fields{purchase("old-checking", "old-late", "2026-12-01", "Late", 9)}
		first.removed = []string{"old-coffee-1"}
		b.sync(first)
		same(t, "checking", b.ledger(checking), held)
		var items struct{ Data []fields }
		b.call("GET", "/plaid/items", nil, 200, &items)
		for _, item := range items.Data {
			if replaced := item["replaced"] == true; replaced != (item["plaid_item_id"] == first.id) {
				t.Errorf("%s replaced: %v", item["plaid_item_id"], item["replaced"])
			}
		}
	})
	t.Run("the older connection takes over once the newer one is gone", func(t *testing.T) {
		b.call("DELETE", "/plaid/items/"+second.id, nil, 204, nil)
		first.history = append(first.history[:4:4], purchase("old-checking", "old-late", "2026-12-01", "Late", 9))
		first.history[3]["pending"] = false
		b.sync(first)
		ledger := b.ledger(checking)
		for _, line := range []string{"2026-06-01 Early -25", "2026-12-01 Late -9"} {
			if !slices.Contains(ledger, line) {
				t.Errorf("%q is missing from %v", line, ledger)
			}
		}
		if n := len(slices.DeleteFunc(ledger, func(line string) bool { return !strings.Contains(line, "Cafe") })); n != 2 {
			t.Errorf("%d coffees", n)
		}
	})
}

// The same connection can come back with another account ID, for example after
// the bank changes its login.
func TestAccountIDChange(t *testing.T) {
	b := newRelinkBank(t)
	c := firstConnection()
	c.accounts[0]["persistent_account_id"] = "lasting"
	b.connect(c)
	before := b.entries(checking)
	c.accounts[0]["account_id"] = "moved-checking"
	c.added = []fields{purchase("moved-checking", "old-next", "2026-12-01", "Next", 3)}
	b.sync(c)
	after := b.entries(checking)
	if len(after) != len(before)+1 || after[0].ID != before[0].ID || *b.account(checking).PlaidAccountID != "moved-checking" {
		t.Errorf("entries went from %d to %d", len(before), len(after))
	}
}

// The same last digits are not enough when the name or the type differs, and
// without them only the owner can tell which account it is. The others do not
// wait for the answer.
func TestAskWhichAccount(t *testing.T) {
	const renamed = "Renamed by the bank"
	for _, tc := range []struct {
		name     string
		changed  fields
		isNew    bool
		unlisted bool // the first connection left no record of the names it used
	}{
		{"no last digits, same account", fields{"mask": nil}, false, false},
		{"another type, same account", fields{"subtype": "savings"}, false, false},
		{"another name, same account", fields{"name": renamed}, false, false},
		{"another name, new account", fields{"name": renamed}, true, false},
		{"another name, none on record", fields{"name": renamed}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newRelinkBank(t)
			b.connect(firstConnection())
			if tc.unlisted {
				b.ok(b.db.Exec("DELETE FROM plaid_account_links WHERE user_id = ?", b.user.ID).Error)
			}
			second := secondConnection()
			maps.Copy(second.accounts[0], tc.changed)
			b.connect(second)
			if carried := b.entries(card); testutil.BankIDOf(t, b.db, carried[0].ID) != "new-dinner" {
				t.Error("the card waited for another account's answer")
			}
			path := "/plaid/items/" + second.id + "/relink"
			var review struct {
				Data *struct {
					Account  struct{ ID int64 }
					Accounts []struct {
						ID   int64
						Name string
					}
				}
			}
			b.call("GET", path, nil, 200, &review)
			if review.Data == nil || len(review.Data.Accounts) != 1 || review.Data.Accounts[0].Name != checking {
				t.Fatalf("asked %+v", review.Data)
			}
			b.call("POST", path, fields{"review_id": review.Data.Account.ID, "match_id": b.account(card).ID}, 409, nil)
			if tc.isNew {
				b.call("POST", path, fields{"review_id": review.Data.Account.ID, "new": true}, 204, nil)
			} else {
				b.call("POST", path, fields{"review_id": review.Data.Account.ID, "match_id": review.Data.Accounts[0].ID}, 204, nil)
			}
			b.sync(second)
			b.call("GET", path, nil, 200, &review)
			if review.Data != nil {
				t.Errorf("asked again: %+v", review.Data)
			}
			if !tc.isNew {
				if len(b.entries(checking)) != 5 {
					t.Errorf("checking has %v", b.ledger(checking))
				}
				return
			}
			if len(b.entries(checking)) != 4 || len(b.entries(renamed)) != 5 {
				t.Errorf("checking has %v, the new account %v", b.ledger(checking), b.ledger(renamed))
			}
		})
	}
}
