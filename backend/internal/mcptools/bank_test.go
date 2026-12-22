package mcptools_test

import (
	"encoding/json"
	"fmt"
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
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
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
	if r.URL.Path != "/item/get" && r.URL.Path != "/transactions/sync" && !slices.Equal(in.Options.Accounts, []string{in.Token + "-account"}) {
		b.Errorf("%s asked for accounts %v", r.URL.Path, in.Options.Accounts)
	}
	switch r.URL.Path {
	case "/item/get":
		fmt.Fprintf(w, `{%s}`, item)
	case "/investments/holdings/get":
		fmt.Fprintf(w, `{%s,"accounts":[{"account_id":"%s-account","balances":{"available":null,"current":0}}],"securities":[],
			"holdings":[{"account_id":"%[2]s-account","security_id":"s","quantity":-0.1234567890123456789,"institution_value":-12}]}`, item, in.Token)
	case "/investments/transactions/get":
		fmt.Fprintf(w, `{%s,"securities":[],"total_investment_transactions":1,"investment_transactions":[
			{"investment_transaction_id":"sale","account_id":"%s-account","date":"2026-12-01","quantity":null,"amount":-9.1250000000000001,"type":"sell"}]}`, item, in.Token)
	case "/transactions/get":
		fmt.Fprintf(w, `{%s,"total_transactions":1,"transactions":[
			{"transaction_id":"lunch","account_id":"%s-account","original_description":"bank-memo","account_owner":"bank-owner","name":"Lunch","amount":7.1250000000000001,"date":"2026-12-01","pending":false}]}`, item, in.Token)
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
	return add(b.world, model.Transaction{UserID: a.UserID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Source: "plaid", Kind: model.KindFlow,
		TransactionDate: december, Amount: decimal.RequireFromString(amount), PlaidTransactionID: &id})
}

func (b *bank) original(a *model.Account, item *model.PlaidItem, id, product, payload string, entry *int64) {
	b.Helper()
	outcome := "skipped"
	if entry != nil {
		outcome = "booked"
	}
	b.ok(plaidsource.New(b.db).Save(b.Context(), plaidsource.Row{UserID: a.UserID, PlaidItemID: item.ID, AccountID: &a.ID, ProviderAccountID: *a.PlaidAccountID,
		ProviderID: id, Product: product, Event: map[string]string{"bank": "added", "investment": "investment"}[product], BookedDate: "2026-12-01", PayloadDigest: id,
		FirstRequestID: "r", FirstSeenAt: december, LastSeenAt: december, Outcome: outcome, TransactionID: entry}, payload, ""))
}

func TestBankCurrent(t *testing.T) {
	b := newBank(t)
	user := b.user("bank")
	c := b.connect(user)
	card, _ := b.connection(user, "card", "credit_card")
	broker, brokerItem := b.connection(user, "broker", "investment")
	untouched, _ := b.connection(user, "untouched", "investment")
	foreign, _ := b.connection(b.user("other"), "foreign", "credit_card")
	b.original(broker, brokerItem, "sale", "investment", `{"investment_transaction_id":"sale"}`, nil)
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
	lacks(t, lunch, "bank-memo", "bank-owner", "bank-secret", "saved-cursor")
	c.refuses("bank.current", ask(broker, "holdings", nil), "does not already use")

	b.product = "investments"
	contains(t, c.read("bank.current", ask(broker, "holdings", nil)), `"quantity":"-0.1234567890123456789"`, `"available":null`)
	contains(t, c.read("bank.current", ask(broker, "investment_transactions", day)), `"amount":"-9.1250000000000001"`, `"quantity":null`)
}

func TestBankOriginals(t *testing.T) {
	b := newBank(t)
	user := b.user("saved")
	c := b.connect(user)
	card, item := b.connection(user, "saved-card", "credit_card")
	entry := b.booked(card, "lunch", "-7")
	b.original(card, item, "lunch", "bank", `{"transaction_id":"lunch","account_id":"saved-card-account","date":"2026-12-01","amount":7.0000000000000001,"original_description":"bank-memo","account_owner":"bank-owner"}`, &entry.ID)
	b.original(card, item, "dinner", "bank", `{"transaction_id":"dinner","account_id":"saved-card-account","date":"2026-12-01","amount":11.250000000000000001,"name":"Dinner"}`, nil)

	contains(t, c.read("bank.originals", obj{"account_id": card.ID, "transaction_id": entry.ID}), `"total":1`, `"provider_id":"lunch"`)
	list := c.call("read", obj{"view": "bank.originals", "input": obj{"account_id": card.ID, "unbooked_only": true}})
	dinner := list["data"].([]any)[0].(obj)["id"]
	contains(t, c.read("bank.original", obj{"account_id": card.ID, "source_id": dinner}), `"amount":"11.250000000000000001"`, "plaid_saved_by_offbook_sync")
	replay := c.read("bank.replay", obj{"account_id": card.ID, "from": "2026-12-01", "to": "2026-12-01"})
	contains(t, replay, `"amount":"-11.250000000000000001"`)
	lacks(t, replay, "bank-memo", "bank-owner")
}

func TestRefillOriginals(t *testing.T) {
	b := newBank(t)
	b.product = "transactions"
	user := b.user("refill")
	c := b.connect(user)
	card, item := b.connection(user, "refill-card", "credit_card")
	saved, early := b.booked(card, "saved", "-7"), b.booked(card, "early", "-7")
	b.booked(card, "changed", "-7")
	b.booked(card, "gone", "-7")
	line := func(id, amount, more string) string {
		return fmt.Sprintf(`{"account_id":"refill-card-account","amount":%s,"date":"2026-12-01","iso_currency_code":"USD","pending":false,"transaction_id":%q%s}`, amount, id, more)
	}
	b.original(card, item, "saved", "bank", line("saved", "7", ""), &saved.ID)
	memo := `,"original_description":"bank-memo"`
	pages := map[string]string{
		"":     fmt.Sprintf(`{"added":[%s],"modified":[],"removed":[],"has_more":true,"next_cursor":"next","request_id":"a"}`, line("saved", "7", memo)),
		"next": fmt.Sprintf(`{"added":[%s,%s,%s],"modified":[],"removed":[],"has_more":false,"next_cursor":"end","request_id":"b"}`, line("early", "7", memo), line("changed", "9", memo), line("unknown", "1", memo)),
	}
	b.history = func(cursor string) string { return pages[cursor] }
	refill := func() string {
		t.Helper()
		out, err := json.Marshal(c.call("refresh", obj{"account_id": card.ID}))
		b.ok(err)
		lacks(t, string(out), "bank-memo")
		return string(out)
	}
	contains(t, refill(), `"filled_descriptions":1`, `"added_originals":1`, `"different_revision":1`, `"ledger_without_unique_match":1`, `"unmatched_or_ambiguous":1`)
	contains(t, refill(), `"filled_descriptions":0`, `"added_originals":0`, `"already_saved":2`)

	// Entries and the sync position stay as they were.
	for _, row := range []*model.Transaction{saved, early} {
		var now model.Transaction
		b.ok(b.db.First(&now, row.ID).Error)
		if !now.Amount.Equal(row.Amount) || now.UpdatedAt.UnixMicro() != row.UpdatedAt.UnixMicro() {
			t.Errorf("entry %d changed", row.ID)
		}
	}
	var after model.PlaidItem
	b.ok(b.db.First(&after, item.ID).Error)
	if *after.Cursor != "saved-cursor" {
		t.Errorf("sync position is now %s", *after.Cursor)
	}

	other := b.connect(b.user("other"))
	if text, failed := other.try("refresh", obj{"account_id": card.ID}); !failed || !strings.Contains(text, "no active Plaid connection") {
		t.Errorf("another user's refill: %s", text)
	}
	b.ok(b.db.Model(item).UpdateColumn("last_sync_status", "syncing").Error)
	if text, failed := c.try("refresh", obj{"account_id": card.ID}); !failed || !strings.Contains(text, "is syncing") {
		t.Errorf("a refill during a sync: %s", text)
	}
}
