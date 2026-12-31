package mcptools_test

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

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

var december = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// bank answers as Plaid. Its connections are named after the item they serve.
type bank struct {
	*world
	key     []byte
	url     string
	product string // what every connection is billed for
	history func(cursor string) string
	paths   []string
}

func newBank(t *testing.T) *bank {
	t.Helper()
	b := &bank{key: make([]byte, 32)}
	server := httptest.NewServer(http.HandlerFunc(b.serve))
	t.Cleanup(server.Close)
	b.url = server.URL
	b.world = newWorld(t, config.Config{PlaidClientID: "id", PlaidSecret: "secret", PlaidTokenKey: b.key, PlaidEnv: server.URL})
	return b
}

func (b *bank) serve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token   string `json:"access_token"`
		Cursor  string `json:"cursor"`
		Options struct {
			Accounts []string `json:"account_ids"`
		} `json:"options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		b.Error(err)
	}
	b.paths = append(b.paths, r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	item := fmt.Sprintf(`"item":{"item_id":%q,"billed_products":[%q],"access_token":"bank-secret"},"request_id":"r"`, in.Token, b.product)
	if r.URL.Path != "/item/get" && r.URL.Path != "/accounts/get" && r.URL.Path != "/transactions/sync" && !slices.Equal(in.Options.Accounts, []string{in.Token + "-account"}) {
		b.Errorf("%s asked for accounts %v", r.URL.Path, in.Options.Accounts)
	}
	switch r.URL.Path {
	case "/item/get":
		fmt.Fprintf(w, `{%s}`, item)
	case "/investments/holdings/get":
		fmt.Fprintf(w, `{%s,"accounts":[{"account_id":"%s-account","balances":{"available":null,"current":0}}],"securities":[],
			"holdings":[{"account_id":"%[2]s-account","security_id":"s","quantity":-0.1234567890123456789,"institution_value":-12}]}`, item, in.Token)
	case "/investments/transactions/get":
		fmt.Fprintf(w, `{%s,"securities":[],"total_investment_transactions":2,"investment_transactions":[
			{"investment_transaction_id":"sale","account_id":"%s-account","date":"2026-12-01","quantity":null,"amount":-9.1250000000000001,"type":"sell"},
			{"investment_transaction_id":"undo","cancel_transaction_id":"sale","account_id":"%[2]s-account","date":"2026-12-01","quantity":null,"amount":9,"type":"cancel"}]}`, item, in.Token)
	case "/transactions/get":
		fmt.Fprintf(w, `{%s,"total_transactions":2,"transactions":[
			{"transaction_id":"lunch","account_id":"%s-account","original_description":"bank-memo","account_owner":"bank-owner","name":"Lunch","amount":7.1250000000000001,"date":"2026-12-01","pending":false},
			{"transaction_id":"snack","account_id":"%[2]s-account","name":"Snack","amount":2,"date":"2026-12-01","pending":false}]}`, item, in.Token)
	case "/accounts/get":
		fmt.Fprintf(w, `{%s,"accounts":[{"account_id":"%s-account","name":"Card","type":"credit","subtype":"credit card","balances":{"current":null,"iso_currency_code":"USD"}}]}`, item, in.Token)
	case "/transactions/sync":
		fmt.Fprint(w, b.history(in.Cursor))
	default:
		http.NotFound(w, r)
	}
}

// connection links a new account to a bank connection of the same name.
func (b *bank) connection(user int64, name, kind string) (*model.Account, *model.PlaidItem) {
	b.Helper()
	box, err := crypto.NewSecretBox(b.key)
	b.ok(err)
	token, err := box.Encrypt([]byte(name))
	b.ok(err)
	account := b.account(user, name, kind)
	b.ok(b.db.Model(account).Updates(obj{"plaid_item_id": name, "plaid_account_id": name + "-account"}).Error)
	item := add(b.world, model.PlaidItem{UserID: user, PlaidItemID: name, AccessTokenEnc: token, Cursor: new("saved-cursor"),
		Status: "active", LastSyncStatus: "ok", InvestmentTransactionsEnabled: true})
	return account, item
}

func (b *bank) booked(a *model.Account, id, amount string) *model.Transaction {
	b.Helper()
	entry := add(b.world, model.Transaction{UserID: a.UserID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Source: "plaid", Kind: model.KindFlow,
		TransactionDate: december, Amount: decimal.RequireFromString(amount)})
	testutil.SeedBankRecord(b, b.db, entry, id)
	return entry
}

func (b *bank) original(a *model.Account, item *model.PlaidItem, id, product, payload string, entry *int64) {
	b.Helper()
	outcome := "skipped"
	if entry != nil {
		outcome = "booked"
		b.ok(b.db.Delete(&model.SourceRecord{}, "transaction_id = ?", *entry).Error)
	}
	b.ok(sources.New(b.db).Save(b.Context(), &model.SourceRecord{Source: model.SourcePlaid, Current: entry != nil, UserID: a.UserID, PlaidItemID: &item.ID, AccountID: &a.ID, ProviderAccountID: *a.PlaidAccountID,
		SourceKey: id, Product: product, Event: map[string]string{"bank": "added", "investment": "investment"}[product], BookedDate: "2026-12-01", Digest: id,
		FirstRequestID: "r", FirstSeenAt: december, LastSeenAt: december, Outcome: outcome, TransactionID: entry}, sources.Saved{Payload: payload}))
}

func TestBankCurrent(t *testing.T) {
	b := newBank(t)
	user := b.user("bank")
	c := b.connect(user)
	card, _ := b.connection(user, "card", "credit_card")
	broker, brokerItem := b.connection(user, "broker", "investment")
	untouched, _ := b.connection(user, "untouched", "investment")
	foreign, _ := b.connection(b.user("other"), "foreign", "credit_card")
	sold := b.booked(broker, "sale", "9")
	b.original(broker, brokerItem, "sale", "investment", `{"investment_transaction_id":"sale"}`, &sold.ID)
	entry := b.booked(card, "lunch", "-7")
	day := obj{"from": "2026-12-01", "to": "2026-12-01"}
	ask := func(a *model.Account, records string, more obj) obj {
		in := obj{"account_id": a.ID, "records": records}
		for k, v := range more {
			in[k] = v
		}
		return in
	}

	// Nothing leaves Offbook for these.
	c.refuses("bank.current", ask(foreign, "bank_transactions", day), "no active Plaid connection")
	c.refuses("bank.current", ask(untouched, "investment_transactions", day), "does not already use")
	c.refuses("bank.current", ask(card, "bank_transactions", obj{"plaid_transaction_id": "never seen"}), "give both dates")
	if len(b.paths) != 0 {
		t.Fatalf("asked the bank for %v", b.paths)
	}

	b.product = "transactions"
	lunch := c.read("bank.current", ask(card, "bank_transactions", obj{"plaid_transaction_id": "lunch"}))
	contains(t, lunch, `"source":"plaid_current"`, `"amount":"7.1250000000000001"`, fmt.Sprintf(`"offbook_transaction_ids":[%d]`, entry.ID))
	lacks(t, lunch, "bank-memo", "bank-owner", "bank-secret", "saved-cursor", "Snack")
	// Each row of a page keeps its own entries, and one not in Offbook has none.
	contains(t, c.read("bank.current", ask(card, "bank_transactions", day)), fmt.Sprintf(`"offbook_transaction_ids":[%d]`, entry.ID), `"offbook_transaction_ids":[]`)
	c.refuses("bank.current", ask(broker, "holdings", nil), "does not already use")

	b.product = "investments"
	contains(t, c.read("bank.current", ask(broker, "holdings", nil)), `"quantity":"-0.1234567890123456789"`, `"available":null`)
	trades := c.read("bank.current", ask(broker, "investment_transactions", day))
	contains(t, trades, `"amount":"-9.1250000000000001"`, `"quantity":null`)
	if n := strings.Count(trades, fmt.Sprintf(`"offbook_transaction_ids":[%d]`, sold.ID)); n != 2 {
		t.Errorf("the sale and its cancellation should both show entry %d: %s", sold.ID, trades)
	}
}

func TestBankOriginals(t *testing.T) {
	b := newBank(t)
	user := b.user("saved")
	c := b.connect(user)
	card, item := b.connection(user, "saved-card", "credit_card")
	entry := b.booked(card, "lunch", "-7")
	b.original(card, item, "lunch", "bank", `{"transaction_id":"lunch","account_id":"saved-card-account","date":"2026-12-01","amount":7.0000000000000001,"original_description":"bank-memo","account_owner":"bank-owner"}`, &entry.ID)
	b.original(card, item, "dinner", "bank", `{"transaction_id":"dinner","account_id":"saved-card-account","date":"2026-12-01","amount":11.250000000000000001,"name":"Dinner"}`, nil)

	contains(t, c.read("bank.originals", obj{"account_id": card.ID, "transaction_id": entry.ID}), `"total":1`, `"source_key":"lunch"`)
	list := c.call("read", obj{"view": "bank.originals", "input": obj{"account_id": card.ID, "unbooked_only": true}})
	dinner := list["data"].([]any)[0].(obj)["id"]
	contains(t, c.read("bank.original", obj{"account_id": card.ID, "source_id": dinner}), `"amount":"11.250000000000000001"`, "saved_by_offbook")
}

func TestReadHistoryAgain(t *testing.T) {
	b := newBank(t)
	b.product = "transactions"
	user := b.user("again")
	c := b.connect(user)
	card, item := b.connection(user, "again-card", "credit_card")
	same, changed, deleted := b.booked(card, "same", "-7"), b.booked(card, "changed", "-7"), b.booked(card, "deleted", "-7")
	c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "delete", "id": deleted.ID}}})
	line := func(id, amount string) string {
		return fmt.Sprintf(`{"account_id":"again-card-account","amount":%s,"date":"2026-12-01","iso_currency_code":"USD","pending":false,"transaction_id":%q}`, amount, id)
	}
	b.original(card, item, "changed", "bank", line("changed", "7"), &changed.ID)
	b.history = func(cursor string) string {
		if cursor != "" {
			t.Errorf("read from %q, not from the start", cursor)
		}
		return fmt.Sprintf(`{"added":[%s,%s,%s,%s],"modified":[],"removed":[],"has_more":false,"next_cursor":"end","request_id":"r"}`,
			line("same", "7"), line("changed", "9"), line("deleted", "7"), line("missing", "1"))
	}
	c.call("refresh", obj{"account_id": card.ID})

	amounts := map[string]string{}
	var rows []model.Transaction
	b.ok(b.db.Where("account_id = ? AND source = 'plaid'", card.ID).Find(&rows).Error)
	for _, row := range rows {
		amounts[testutil.BankIDOf(t, b.db, row.ID)] = row.Amount.String()
	}
	if want := map[string]string{"same": "-7", "changed": "-9", "missing": "-1"}; !maps.Equal(amounts, want) {
		t.Errorf("entries are %v, want %v", amounts, want)
	}
	contains(t, c.read("bank.originals", obj{"account_id": card.ID, "transaction_id": same.ID}), `"total":2`, `"event":"added","request_id":"r"`)

	other := b.connect(b.user("other"))
	if text, failed := other.try("refresh", obj{"account_id": card.ID}); !failed || !strings.Contains(text, "no active Plaid connection") {
		t.Errorf("another user's refresh: %s", text)
	}
	b.ok(b.db.Model(item).UpdateColumn("last_sync_status", "syncing").Error)
	if text, failed := c.try("refresh", obj{"account_id": card.ID}); !failed || !strings.Contains(text, "is syncing") {
		t.Errorf("a refresh during a sync: %s", text)
	}
}

// An explicitly requested MCP refresh or reread still runs on a paused
// connection and leaves the pause and reminder delay in place.
func TestSyncPreferencesPausedRefresh(t *testing.T) {
	b := newBank(t)
	b.product = "transactions"
	user := b.user("paused")
	t.Cleanup(func() {
		b.db.Unscoped().Where("user_id = ?", user).Delete(&model.Transaction{})
		b.db.Unscoped().Where("user_id = ?", user).Delete(&model.AccountBalanceObservation{})
		b.db.Unscoped().Where("user_id = ?", user).Delete(&model.Position{})
		b.db.Unscoped().Where("user_id = ?", user).Delete(&model.PlaidItem{})
		b.db.Unscoped().Where("user_id = ?", user).Delete(&model.Account{})
		b.db.Unscoped().Delete(&model.User{}, user)
	})
	c := b.connect(user)
	card, item := b.connection(user, "paused-card", "credit_card")
	b.ok(b.db.Model(&model.PlaidItem{}).Where("id = ?", item.ID).
		UpdateColumns(map[string]any{"sync_paused": true, "reauth_reminder_days": 7}).Error)
	b.history = func(string) string {
		return `{"added":[],"modified":[],"removed":[],"has_more":false,"next_cursor":"cursor-done","request_id":"r"}`
	}

	contains(t, c.read("sync.connections", obj{}), `"sync_paused":true`, `"reauth_reminder_days":7`)
	c.call("refresh", obj{"item_id": item.PlaidItemID})
	c.call("refresh", obj{"account_id": card.ID})

	var stored model.PlaidItem
	b.ok(b.db.First(&stored, item.ID).Error)
	if !stored.SyncPaused || stored.ReauthReminderDays != 7 {
		t.Errorf("refresh changed preferences: paused=%v days=%d", stored.SyncPaused, stored.ReauthReminderDays)
	}
}
