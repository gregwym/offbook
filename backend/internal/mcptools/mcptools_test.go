package mcptools_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(testutil.RunWithTestDB(m))
}

const secret = "mcp-tools-test-secret"

type obj = map[string]any

// world is a running Offbook with its database.
type world struct {
	*testing.T
	db  *gorm.DB
	url string
	usd int64
}

func newWorld(t *testing.T, cfg config.Config) *world {
	t.Helper()
	db := testutil.OpenTestDB(t)
	cfg.SessionSecret, cfg.FrontendURL = secret, "http://localhost"
	server := httptest.NewServer(router.New(cfg, db))
	t.Cleanup(server.Close)
	return &world{T: t, db: db, url: server.URL, usd: testutil.LookupUSDAssetID(t, db)}
}

func (w *world) ok(err error) {
	w.Helper()
	if err != nil {
		w.Fatal(err)
	}
}

func add[T any](w *world, row T) *T {
	w.Helper()
	w.ok(w.db.Create(&row).Error)
	return &row
}

func (w *world) unique(name string) string { return fmt.Sprintf("%s-%d", name, time.Now().UnixNano()) }

func (w *world) user(name string) int64 {
	w.Helper()
	return add(w, model.User{Email: w.unique(name) + "@example.test", PasswordHash: "x", LastScope: model.ScopePersonal,
		DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: w.usd}).ID
}

func (w *world) account(user int64, name, kind string) *model.Account {
	w.Helper()
	return add(w, model.Account{UserID: user, Name: name, InstitutionSlug: "test", AccountType: kind, PrimaryQuoteAssetID: w.usd, IsActive: true})
}

func (w *world) entry(a *model.Account, merchant, amount string, on time.Time) *model.Transaction {
	w.Helper()
	return add(w, model.Transaction{UserID: a.UserID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Source: "manual", Kind: model.KindFlow,
		TransactionDate: on, Amount: decimal.RequireFromString(amount), MerchantName: &merchant, Tags: model.Tags{"trip"}})
}

func today() time.Time { return time.Now().UTC().Truncate(24 * time.Hour) }

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// client is one user's MCP session.
type client struct {
	*world
	session *mcp.ClientSession
}

func (w *world) connect(user int64) client {
	w.Helper()
	key, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(w.db), secret).Issue(w.Context(), user)
	w.ok(err)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(w.Context(), &mcp.StreamableClientTransport{
		Endpoint: w.url + "/api/v1" + mcpserver.Path, HTTPClient: &http.Client{Transport: bearer(key)}, MaxRetries: -1,
	}, nil)
	w.ok(err)
	w.Cleanup(func() { _ = session.Close() })
	return client{w, session}
}

func (c client) try(tool string, args obj) (text string, failed bool) {
	c.Helper()
	out, err := c.session.CallTool(c.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	c.ok(err)
	return out.Content[0].(*mcp.TextContent).Text, out.IsError
}

func (c client) call(tool string, args obj) obj {
	c.Helper()
	text, failed := c.try(tool, args)
	if failed {
		c.Fatalf("%s %v: %s", tool, args, text)
	}
	var out obj
	c.ok(json.Unmarshal([]byte(text), &out))
	return out
}

func (c client) read(view string, input obj) string {
	c.Helper()
	text, failed := c.try("read", obj{"view": view, "input": input})
	if failed {
		c.Errorf("%s %v: %s", view, input, text)
	}
	return text
}

// refuses expects an error written for the client, not a hidden failure.
func (c client) refuses(view string, input obj, want string) {
	c.Helper()
	text, failed := c.try("read", obj{"view": view, "input": input})
	if !failed || !strings.Contains(text, want) || strings.Contains(text, "could not complete") {
		c.Errorf("%s %v: got %s, want a refusal with %q", view, input, text, want)
	}
}

func contains(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("missing %s in %s", w, text)
		}
	}
}

func lacks(t *testing.T, text string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(text, u) {
			t.Errorf("found %s in %s", u, text)
		}
	}
}

func TestTools(t *testing.T) {
	w := newWorld(t, config.Config{})
	list, err := w.connect(w.user("tools")).session.ListTools(t.Context(), nil)
	w.ok(err)
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Annotations.ReadOnlyHint != (tool.Name == "read") {
			t.Errorf("%s read-only hint is %t", tool.Name, tool.Annotations.ReadOnlyHint)
		}
	}
	if !slices.Equal(names, []string{"change", "read", "refresh", "undo"}) {
		t.Fatalf("tools %v", names)
	}
}

// household puts an owner and a member together. Each has a private account;
// the owner also shares one account with entries and one with only its balance.
type household struct {
	owner, member, id                  int64
	private, balance, shared, theirs   *model.Account
	membership                         *model.HouseholdMember
	ownThread, sharedThread, oldThread int64
}

func (w *world) household() household {
	w.Helper()
	h := household{owner: w.user("owner"), member: w.user("member")}
	h.id = add(w, model.Household{Name: "Home"}).ID
	add(w, model.HouseholdMember{HouseholdID: h.id, UserID: h.owner, Role: model.RoleOwner, JoinedAt: today()})
	h.membership = add(w, model.HouseholdMember{HouseholdID: h.id, UserID: h.member, Role: model.RoleContributor, JoinedAt: today()})
	h.private = w.account(h.owner, "owner-private-account", "checking")
	h.balance = w.account(h.owner, "owner-balance-account", "checking")
	h.shared = w.account(h.owner, "owner-shared-account", "checking")
	h.theirs = w.account(h.member, "member-private-account", "checking")
	add(w, model.AccountShare{AccountID: h.balance.ID, HouseholdID: h.id, Visibility: model.VisibilityBalanceOnly})
	add(w, model.AccountShare{AccountID: h.shared.ID, HouseholdID: h.id, Visibility: model.VisibilityBalanceAndTxns})
	for _, a := range []*model.Account{h.private, h.balance, h.shared, h.theirs} {
		w.entry(a, strings.Replace(a.Name, "account", "merchant", 1), "-21.5", today())
		add(w, model.Position{UserID: a.UserID, AccountID: a.ID, AssetID: w.usd, Quantity: decimal.RequireFromString("-21.5")})
	}
	thread := func(user int64, household *int64, text string) int64 {
		row := add(w, model.AIThread{UserID: user, HouseholdID: household, SharedWithHousehold: household != nil, Title: &text})
		add(w, model.AIMessage{ThreadID: row.ID, Role: "assistant", Content: text + " answer", ContextSnapshot: json.RawMessage(`{"note":"saved-prompt-context"}`)})
		return row.ID
	}
	old := add(w, model.Household{Name: "Before"}).ID
	h.ownThread, h.sharedThread, h.oldThread = thread(h.member, nil, "member-own"), thread(h.owner, &h.id, "owner-shared-thread"), thread(h.member, &old, "former-home")
	return h
}

// TestEveryView reads each view as a member whose household partner has
// private records. A new view has to be added here with its input.
func TestEveryView(t *testing.T) {
	w := newWorld(t, config.Config{})
	h := w.household()
	c := w.connect(h.member)
	made := c.call("change", obj{"operation_id": "setup", "edits": []obj{
		{"table": "budgets", "action": "create", "fields": obj{"category_id": 1, "amount": "50"}},
		{"table": "savings_goals", "action": "create", "fields": obj{"name": "Boat", "target_amount": "9", "contribute": "2"}},
		{"table": "categorization_rules", "action": "create", "fields": obj{"pattern": "ferry", "category_id": 1}},
		{"table": "balance_reports", "action": "create", "fields": obj{"account_id": h.theirs.ID, "balance": "4"}},
	}})
	ids := made["ids"].([]any)
	goal := add(w, model.SavingsGoal{HouseholdID: &h.id, Name: "Shared boat", TargetAmount: decimal.NewFromInt(10)})
	item := add(w, model.PlaidItem{UserID: h.member, PlaidItemID: w.unique("item"), AccessTokenEnc: []byte("saved-bank-token"), Status: "active"})
	add(w, model.PlaidSyncError{UserID: h.member, PlaidItemID: item.ID, RawPayload: json.RawMessage("{}"), ErrorCode: "x", ErrorMessage: "one-sync-problem"})
	job := add(w, model.IngestionJob{UserID: h.member, AccountID: &h.theirs.ID, Source: "pdf", Status: "completed", Extraction: json.RawMessage(`{"rows":[{"description":"statement-line"}]}`)})
	entry := w.entry(h.theirs, "ferry", "-3", today())

	account, bank := obj{"account_id": h.theirs.ID}, obj{"item_id": item.PlaidItemID}
	inputs := map[string]obj{
		"account": account, "balance_at": {"account_id": h.theirs.ID, "on": today().AddDate(0, 0, -1).Format(time.DateOnly)},
		"prices": {"asset_id": w.usd}, "transaction": {"transaction_id": entry.ID}, "reconciliation": account,
		"category_usage": {"category_id": 1}, "budgets.limits": {"budget_id": ids[0]},
		"savings_goals.contributions": {"goal_id": ids[1]},
		"account_shares":              account, "advisor.messages": {"thread_id": h.ownThread},
		"sync.errors": bank, "sync.account_links": bank,
		"bank.originals": account, "imports": account, "imports.jobs": account, "imports.rows": {"account_id": h.theirs.ID, "job_id": job.ID},
		"record": {"table": "accounts", "id": h.theirs.ID}, "receipt": {"operation_id": "setup"},
	}
	// These need a bank that answers or a saved original; see bank_test.go.
	elsewhere := []string{"bank.current", "bank.original"}
	found := map[string]string{}
	for _, v := range c.call("read", nil)["data"].([]any) {
		view := v.(obj)
		name := view["view"].(string)
		if view["about"] == "" {
			t.Errorf("%s is not described", name)
		}
		if name == "reports.net_worth" {
			about := view["about"].(string)
			if strings.Contains(about, "no change in net worth") || !strings.Contains(about, "newly counted") {
				t.Errorf("reports.net_worth about still suggests subtracting joined: %s", about)
			}
		}
		if found[name] != "" {
			t.Errorf("two views are called %s", name)
		}
		if slices.Contains(elsewhere, name) {
			continue
		}
		found[name] = c.read(name, inputs[name])
		contains(t, found[name], `"source":"`, `"read_at":"`)
		lacks(t, found[name], "owner-private", "owner-balance-merchant", "saved-bank-token", "saved-prompt-context", "password_hash", "mcp_key_hash")
		lacks(t, found[name], "owner-shared-account", "owner-shared-merchant")
	}
	for name := range inputs {
		if found[name] == "" {
			t.Errorf("no view is called %s", name)
		}
	}
	for name, want := range map[string]string{
		"accounts": "member-private-account", "positions": `"value":"4"`, "transactions": "ferry", "tags": `"count":2`,
		"budgets": `"amount":"50"`, "savings_goals": "Boat", "rules": "ferry", "assets": `"symbol":"USD"`, "settings": `"default_scope":"personal"`,
		"reports.merchants": "ferry", "reports.summary": "-", "advisor.threads": "member-own", "advisor.messages": "member-own answer",
		"household":        `"members":`,
		"sync.connections": item.PlaidItemID, "sync.errors": "one-sync-problem", "imports.rows": "statement-line",
		"receipts": `"total":1`, "receipt": "budget_amounts", "record": `"name":"member-private-account"`, "records": "balance_reports", "reconciliation": `"observed_quantity":"4"`,
	} {
		contains(t, found[name], want)
	}
	for name, want := range map[string]string{
		"reports.summary": `"spending":"21.5"`, "reports.accounts": "owner-balance-account", "reports.merchants": "owner-shared-merchant",
		"reports.portfolio": `"accounts":[]`, "reports.portfolio_activity": `"data":[]`,
		"reports.net_worth": `"total":"-43"`, "reports.recurring": `"data":[]`, "reports.trades": `"source":"`, "reports.allocation": `"source":"`,
		"reports.cash_flow": `"outflow":"21.5"`, "reports.spending": `"21.5"`, "reports.category_trend": `"source":"`,
		"budgets": `"data":[]`, "budgets.spend": `"data":[]`, "savings_goals": "Shared boat", "savings_goals.contributions": `"data":[]`,
		"advisor.threads": "owner-shared-thread",
	} {
		input := obj{"shared": true}
		if name == "savings_goals.contributions" {
			input["goal_id"] = goal.ID
		}
		got := c.read(name, input)
		contains(t, got, want)
		if name == "reports.cash_flow" {
			contains(t, got, `"month":"`+today().Format("2006-01")+`-01"`)
		}
		lacks(t, got, "owner-private", "member-private", "owner-balance-merchant", "member-own", "former-home")
	}
}

func TestReadRefusals(t *testing.T) {
	w := newWorld(t, config.Config{})
	h := w.household()
	c := w.connect(h.member)
	theirs := obj{"account_id": h.private.ID}
	entry := w.entry(h.private, "x", "1", today())
	budget := add(w, model.Budget{UserID: &h.owner, CategoryID: 1, Period: "monthly", Amount: decimal.NewFromInt(1)})
	goal := add(w, model.SavingsGoal{UserID: &h.owner, Name: "g", TargetAmount: decimal.NewFromInt(1)})
	job := add(w, model.IngestionJob{UserID: h.owner, AccountID: &h.private.ID, Source: "pdf", Status: "completed", Extraction: json.RawMessage(`{"rows":[]}`)})
	for view, input := range map[string]obj{
		"account": theirs, "reconciliation": theirs, "account_shares": theirs, "imports": theirs, "bank.originals": theirs,
		"balance_at":  {"account_id": h.private.ID, "on": "2026-01-01"},
		"transaction": {"transaction_id": entry.ID}, "record": {"table": "transactions", "id": entry.ID},
		"budgets.limits": {"budget_id": budget.ID}, "savings_goals.contributions": {"goal_id": goal.ID},
		"bank.current": {"account_id": h.private.ID, "records": "holdings"}, "bank.original": {"account_id": h.private.ID, "source_id": 1},
		"imports.rows": {"account_id": h.private.ID, "job_id": job.ID}, "advisor.messages": {"thread_id": h.oldThread},
	} {
		c.refuses(view, input, "")
	}
	for _, view := range []string{"positions", "transactions"} {
		contains(t, c.read(view, theirs), `"data":[]`)
	}
	for _, tc := range []struct {
		view  string
		input obj
		want  string
	}{
		{"everything", nil, "unknown view"},
		{"transactions", obj{"acount_id": 1}, "invalid input"},
		{"transactions", obj{"from": "2026-02-02", "to": "2026-02-01"}, "to is before from"},
		{"transactions", obj{"asset_id": w.usd}, "needs account_id"},
		{"transactions", obj{"merchant": "x"}, "need spending"},
		{"transactions", obj{"category_id": 1, "uncategorized": true}, "choose category_id or uncategorized"},
		{"transactions", obj{"categorization_method": "magic"}, "must be"},
		{"balance_at", obj{"account_id": h.theirs.ID, "on": "2999-01-01"}, "past day"},
		{"reports.summary", obj{"period": "decade"}, "period must be"},
		{"reports.summary", obj{"shared": true, "period": "decade"}, "period must be"},
		{"receipt", nil, "receipt_id or operation_id"},
		{"record", obj{"table": "users", "id": h.member}, "unknown table"},
	} {
		c.refuses(tc.view, tc.input, tc.want)
	}
}

func TestTransactionsView(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("entries")
	account := w.account(user, "Broker", "investment")
	stock := add(w, model.Asset{Symbol: w.unique("STK"), Kind: model.AssetKindEquity})
	for range 2 {
		w.entry(account, "Cafe", "-3.000000000000000001", today())
	}
	w.entry(account, "Pay", "50", today())
	c := w.connect(user)
	contains(t, c.read("transactions", obj{"merchant": "Cafe", "spending": true, "limit": 1}), `"spend_total":"6.000000000000000002"`, `"total":2`)
	contains(t, c.read("transactions", obj{"tag": "trip", "search": "caf", "from": today().Format(time.DateOnly)}), `"total":2`, `"amount":"-3.000000000000000001"`)

	c.call("change", obj{"edits": []obj{{"table": "trades", "action": "create", "fields": obj{
		"account_id": account.ID, "side": "buy", "asset_id": stock.ID, "quantity": "2", "price": "24", "trade_date": today().AddDate(0, 0, 1).Format(time.DateOnly)}}}})
	contains(t, c.read("transactions", obj{"group_trades": true, "limit": 1}), `"amount":"-48"`, `"amount":"2"`, `"total":4`)
	add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, AsOf: today(), Price: decimal.NewFromInt(25), Source: "manual"})
	contains(t, c.read("prices", obj{"asset_id": stock.ID, "to": today().AddDate(0, 0, 1).Format(time.DateOnly)}), `"price":"25"`, `"total":1`)
}

func TestPortfolioViews(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("portfolio")
	account := w.account(user, "Broker", "investment")
	w.entry(account, "First deposit", "50", today().AddDate(-2, 0, 0))
	w.entry(account, "Second deposit", "30", today().AddDate(0, -1, 0))
	add(w, model.Position{UserID: user, AccountID: account.ID, AssetID: w.usd, Quantity: decimal.NewFromInt(80)})
	c := w.connect(user)
	contains(t, c.read("reports.portfolio", nil), `"start":"50"`, `"end":"80"`, `"interval":"month"`, `"return":"0"`)
	contains(t, c.read("reports.portfolio", obj{"account_id": account.ID, "from": today().AddDate(-3, 0, 0).Format(time.DateOnly), "to": today().AddDate(-1, 0, 0).Format(time.DateOnly)}),
		`"start":"0"`, `"end":"50"`, `"current":false`)
	activity := c.read("reports.portfolio_activity", obj{"kind": "deposits", "limit": 1})
	contains(t, activity, "Second deposit", `"total":1`)
	lacks(t, activity, "First deposit")
	contains(t, c.read("reports.portfolio_activity", obj{"from": today().AddDate(-3, 0, 0).Format(time.DateOnly), "limit": 1, "offset": 1}), "First deposit", `"total":2`)
	c.refuses("reports.portfolio", obj{"account_id": w.account(user, "Wallet", "checking").ID}, "not an investment account")
	c.refuses("reports.portfolio_activity", obj{"kind": "magic"}, "kind must be")
}

func TestHouseholdFollowsMembership(t *testing.T) {
	w := newWorld(t, config.Config{})
	h := w.household()
	c := w.connect(h.member)
	shared := obj{"shared": true}
	contains(t, c.read("reports.accounts", shared), "owner-shared-account", "owner-balance-account")
	contains(t, c.read("advisor.messages", obj{"thread_id": h.sharedThread}), "owner-shared-thread answer")
	contains(t, c.read("advisor.messages", obj{"thread_id": h.ownThread}), "member-own answer")
	c.refuses("advisor.messages", obj{"thread_id": h.oldThread}, "conversation not found")

	w.ok(w.db.Delete(h.membership).Error)
	c.refuses("household", nil, "not in a household")
	for _, view := range []string{"reports.accounts", "reports.merchants", "budgets", "savings_goals", "advisor.threads"} {
		c.refuses(view, shared, "not in a household")
	}
	c.refuses("advisor.messages", obj{"thread_id": h.sharedThread}, "conversation not found")
}

func TestChangeAndUndo(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("changes")
	c := w.connect(user)
	request := obj{"operation_id": "first", "edits": []obj{{"table": "accounts", "action": "create", "fields": obj{
		"name": "Wallet", "institution_slug": "manual", "account_type": "cash", "opening_balance": "10.000000000000000001"}}}}
	request["preview"] = true
	if seen := c.call("change", request); seen["receipt_id"] != nil || seen["preview"] != true {
		t.Fatalf("preview %v", seen)
	}
	lacks(t, c.read("accounts", nil), "Wallet")
	delete(request, "preview")
	receipt := c.call("change", request)
	if again := c.call("change", request); again["receipt_id"] != receipt["receipt_id"] {
		t.Fatalf("a retry made receipt %v", again["receipt_id"])
	}
	contains(t, c.read("accounts", nil), `"balance":"10.000000000000000001"`)

	other := w.connect(w.user("stranger"))
	if text, failed := other.try("undo", obj{"receipt_id": receipt["receipt_id"]}); !failed || !strings.Contains(text, "receipt not found") {
		t.Errorf("another user's undo: %s", text)
	}
	undone := c.call("undo", obj{"receipt_id": receipt["receipt_id"]})
	lacks(t, c.read("accounts", nil), "Wallet")
	contains(t, c.read("deleted.accounts", nil), "Wallet")
	c.call("undo", obj{"receipt_id": undone["receipt_id"]})
	contains(t, c.read("accounts", nil), "Wallet")
	contains(t, c.read("receipts", nil), `"total":3`)
	if text, failed := c.try("change", obj{"edits": []obj{{"table": "accounts", "action": "create", "fields": obj{"name": "x"}}}}); !failed || !strings.Contains(text, "is required") {
		t.Errorf("an incomplete create: %s", text)
	}
	if text, failed := c.try("refresh", obj{"prices": true, "item_id": "a"}); !failed || !strings.Contains(text, "choose one") {
		t.Errorf("an ambiguous refresh: %s", text)
	}
}

func TestKeySettings(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("settings")
	token, err := auth.NewToken()
	w.ok(err)
	add(w, model.Session{UserID: user, TokenHash: auth.HashToken(token, secret), ExpiresAt: time.Now().Add(time.Hour)})
	send := func(method string, status int, header, value string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, w.url+"/api/v1/me/mcp-key", strings.NewReader("{}"))
		w.ok(err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(header, value)
		res, err := http.DefaultClient.Do(req)
		w.ok(err)
		defer func() { _ = res.Body.Close() }()
		var body struct{ Data obj }
		_ = json.NewDecoder(res.Body).Decode(&body)
		if res.StatusCode != status || status < 300 && res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: HTTP %d with Cache-Control %q", method, res.StatusCode, res.Header.Get("Cache-Control"))
		}
		return fmt.Sprint(body.Data["active"], " ", body.Data["key"])
	}
	cookie := auth.SessionCookieName + "=" + token
	if got := send(http.MethodGet, http.StatusOK, "Cookie", cookie); got != "false <nil>" {
		t.Fatal(got)
	}
	issued := strings.Fields(send(http.MethodPut, http.StatusOK, "Cookie", cookie))
	if got := send(http.MethodGet, http.StatusOK, "Cookie", cookie); got != "true <nil>" {
		t.Fatal(got)
	}
	// The key reads records; it cannot manage itself.
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		send(method, http.StatusUnauthorized, "Authorization", "Bearer "+issued[len(issued)-1])
	}
	send(http.MethodDelete, http.StatusNoContent, "Cookie", cookie)
	if got := send(http.MethodGet, http.StatusOK, "Cookie", cookie); got != "false <nil>" {
		t.Fatal(got)
	}
}
