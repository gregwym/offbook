package household_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func TestMCPDebugPlaidSource_OwnedExistingProductsOnly(t *testing.T) {
	ctx := t.Context()
	_, db := newAggregator(t)
	user := seedUser(t, db, "debug-source")
	other := seedUser(t, db, "debug-source-other")
	key := make([]byte, 32)
	box, err := crypto.NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	token, err := box.Encrypt([]byte("local-fake-access-token"))
	if err != nil {
		t.Fatal(err)
	}
	makeConnection := func(owner int64, name, accountType, cursor string) (*model.Account, *model.PlaidItem) {
		t.Helper()
		a := seedAccount(t, db, owner, name)
		itemID, external := name+"-item", name+"-account"
		item := &model.PlaidItem{UserID: owner, PlaidItemID: itemID, AccessTokenEnc: token,
			Cursor: &cursor, Status: "active", InvestmentTransactionsEnabled: true}
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(a).Updates(map[string]any{"account_type": accountType, "plaid_item_id": itemID, "plaid_account_id": external}).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(item) })
		return a, item
	}
	bank, bankItem := makeConnection(user, "reading-card", "credit_card", "private-cursor")
	portfolio, portfolioItem := makeConnection(user, "reading-investment", "investment", "")
	unbilled, _ := makeConnection(user, "unbilled-card", "credit_card", "private-cursor")
	pending, _ := makeConnection(user, "pending-card", "credit_card", "")
	foreign, _ := makeConnection(other, "foreign-card", "credit_card", "private-cursor")
	unverified, _ := makeConnection(user, "unverified-investment", "investment", "")

	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	bankID := "sample-card-transaction"
	txn := &model.Transaction{UserID: user, AccountID: bank.ID, AssetID: bank.PrimaryQuoteAssetID, Source: "plaid",
		TransactionDate: day, Amount: decimal.NewFromInt(7), PlaidTransactionID: &bankID}
	if err := db.Create(txn).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(txn) })
	// A source saved by a real investment sync is proof for this exact Item only.
	sourceAt := day.Add(time.Hour)
	originals := plaidsource.New(db)
	if err := originals.Save(ctx, plaidsource.Row{
		UserID: user, PlaidItemID: portfolioItem.ID, AccountID: &portfolio.ID, ProviderAccountID: "reading-investment-account",
		ProviderID: "sample-investment", Product: "investment", Event: "investment", BookedDate: "2026-12-01",
		PayloadDigest: "archive-inv", FirstRequestID: "saved-request", FirstSeenAt: sourceAt, LastSeenAt: sourceAt, Outcome: "skipped",
	}, `{"investment_transaction_id":"sample-investment","amount":-0.1234567890123456789,"quantity":null,"fees":0}`, ""); err != nil {
		t.Fatal(err)
	}

	var requests, productRequests atomic.Int64
	var currentItem atomic.Value
	currentItem.Store(portfolioItem.PlaidItemID)
	plaid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		itemID := currentItem.Load().(string)
		allowed := "investments"
		accountID := "reading-investment-account"
		switch itemID {
		case "reading-card-item":
			allowed, accountID = "transactions", "reading-card-account"
		case "unbilled-card-item":
			allowed, accountID = "auth", "unbilled-card-account"
		case "pending-card-item":
			allowed, accountID = "transactions", "pending-card-account"
		}
		var request struct {
			Start   string `json:"start_date"`
			End     string `json:"end_date"`
			Options struct {
				Accounts []string `json:"account_ids"`
				Original bool     `json:"include_original_description"`
			} `json:"options"`
			Token string `json:"access_token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Token != "local-fake-access-token" {
			t.Error("Plaid request did not use the saved connection")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		consented := ""
		if itemID == "pending-card-item" {
			consented = fmt.Sprintf(`,"consented_products":[%q]`, allowed)
		}
		item := fmt.Sprintf(`"item":{"item_id":%q,"webhook":null,"error":null,"available_products":[],"billed_products":[%q]%s,"consent_expiration_time":null,"update_type":"background"}`, itemID, allowed, consented)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/item/get" {
			_, _ = fmt.Fprintf(w, `{%s,"status":{"transactions":{"last_successful_update":"2026-12-01T05:06:07Z"}},"request_id":"sample-request"}`, item)
			return
		}
		productRequests.Add(1)
		if !slices.Equal(request.Options.Accounts, []string{accountID}) ||
			(r.URL.Path != "/investments/holdings/get" && (request.Start != "2026-12-01" || request.End != request.Start)) {
			t.Error("provider request did not carry the expected account and dates")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		accounts := fmt.Sprintf(`"accounts":[{"account_id":%q,"balances":{"available":null,"current":0,"limit":null,"iso_currency_code":"USD","unofficial_currency_code":null},"mask":null,"name":"Test","official_name":null,"type":"investment","subtype":"brokerage"}]`, accountID)
		var rows string
		switch r.URL.Path {
		case "/investments/holdings/get":
			rows = `"securities":[],"holdings":[{"account_id":"reading-investment-account","security_id":"sample-security","quantity":-0.1234567890123456789,"institution_price":12,"institution_value":-12,"cost_basis":null,"iso_currency_code":null,"unofficial_currency_code":"BTC"}]`
		case "/investments/transactions/get":
			rows = `"securities":[],"total_investment_transactions":1,"investment_transactions":[{"investment_transaction_id":"sample-investment","account_id":"reading-investment-account","security_id":"sample-security","date":"2026-12-01","name":"Test","quantity":null,"amount":-9.1250000000000001,"price":0,"fees":0,"type":"sell","subtype":"sell","iso_currency_code":"USD","unofficial_currency_code":null}]`
		case "/transactions/get":
			if !request.Options.Original {
				t.Error("missing original description request")
			}
			rows = fmt.Sprintf(`"total_transactions":1,"transactions":[{"account_id":%q,"transaction_id":"sample-card-transaction","original_description":"private-bank-memo","name":"Test","amount":-7.1250000000000001,"iso_currency_code":"USD","unofficial_currency_code":null,"date":"2026-12-01","location":{},"payment_meta":{},"pending":false,"pending_transaction_id":null,"account_owner":null,"authorized_date":null,"authorized_datetime":null,"datetime":null,"payment_channel":"online","transaction_code":null,"offbook_transaction_ids":[987654321]}]`, accountID)
		default:
			t.Error("unexpected Plaid endpoint: " + r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `{%s,%s,%s,"access_token":"provider-echo-never-return","request_id":"sample-request"}`, item, accounts, rows)
	}))
	t.Cleanup(plaid.Close)

	issued, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(db), testSecret).IssueUserKey(ctx, model.MCPDebug, user)
	if err != nil {
		t.Fatal(err)
	}
	readOnly := db.Begin(&sql.TxOptions{ReadOnly: true})
	if readOnly.Error != nil {
		t.Fatal(readOnly.Error)
	}
	t.Cleanup(func() { readOnly.Rollback() })
	cfg := config.Config{SessionSecret: testSecret, FrontendURL: "http://localhost", PlaidClientID: "local-fake-id",
		PlaidSecret: "local-fake-secret", PlaidTokenKey: key, PlaidEnv: plaid.URL}
	router := httptest.NewServer(router.New(cfg, readOnly))
	t.Cleanup(router.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "plaid-source-check", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: router.URL + "/api/v1/mcp",
		HTTPClient: &http.Client{Transport: mcpBearer(issued)}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	read := func(view string, accountID int64, args map[string]any, wantError bool, expected ...string) {
		t.Helper()
		args["view"], args["account_id"] = view, accountID
		out, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "offbook_plaid_source", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if out.IsError != wantError {
			t.Fatalf("%s error=%t, want %t: %+v", view, out.IsError, wantError, out.Content)
		}
		raw, err := json.Marshal(out.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if !wantError && !strings.Contains(string(raw), `"read_at":`) {
			t.Fatal("current response omitted its read timestamp")
		}
		for _, fragment := range expected {
			if !strings.Contains(string(raw), fragment) {
				t.Fatalf("%s missing %q: %s", view, fragment, raw)
			}
		}
		for _, forbidden := range []string{"provider-echo-never-return", "local-fake-access-token", "private-cursor", "private-bank-memo", "original_description", "account_owner", "987654321"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("response returned %q", forbidden)
			}
		}
	}
	read("bank_transactions", foreign.ID, map[string]any{"transaction_id": bankID}, true)
	read("investment_transactions", unverified.ID, map[string]any{"from": "2026-12-01", "to": "2026-12-01"}, true)
	if requests.Load() != 0 {
		t.Fatal("foreign account caused a provider request")
	}
	read("holdings", portfolio.ID, map[string]any{}, false, `"source":"plaid_current"`, `"available":null`, `"current":"0"`, `"quantity":"-0.1234567890123456789"`, `"unofficial_currency_code":"BTC"`)
	read("investment_transactions", portfolio.ID, map[string]any{"from": "2026-12-01", "to": "2026-12-01"}, false, `"type":"sell"`, `"fees":"0"`, `"quantity":null`, `"amount":"-9.1250000000000001"`)
	read("investment_transactions", portfolio.ID, map[string]any{"transaction_id": "sample-investment"}, false, `"investment_transaction_id":"sample-investment"`, `"offbook_transaction_ids":[]`)
	currentItem.Store(bankItem.PlaidItemID)
	read("bank_transactions", bank.ID, map[string]any{"transaction_id": bankID}, false, `"amount":"-7.1250000000000001"`, `"liabilities_billed":false`, `"liabilities_consented":null`,
		fmt.Sprintf(`"offbook_transaction_ids":[%d]`, txn.ID), `"plaid_last_successful_update":"2026-12-01T05:06:07Z"`)
	currentItem.Store("pending-card-item")
	read("bank_transactions", pending.ID, map[string]any{"from": "2026-12-01", "to": "2026-12-01"}, false, `"amount":"-7.1250000000000001"`)
	currentItem.Store("unbilled-card-item")
	read("bank_transactions", unbilled.ID, map[string]any{"from": "2026-12-01", "to": "2026-12-01"}, true)
	if productRequests.Load() != 5 {
		t.Fatalf("wanted five allowed product reads, got %d", productRequests.Load())
	}
	var stored model.PlaidItem
	if err := db.First(&stored, bankItem.ID).Error; err != nil || stored.Cursor == nil || *stored.Cursor != "private-cursor" {
		t.Fatal("saved Plaid cursor changed")
	}
}
