package mcptools_test

import (
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/gregwym/offbook/backend/internal/service"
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
	full := true
	key, _, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(w.db), secret).Create(w.Context(), user, "", &full, nil)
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
	for i, u := range unwanted {
		if strings.Contains(text, u) {
			t.Errorf("unexpected text #%d found", i+1)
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
	add(w, model.AccountShare{AccountID: h.balance.ID, HouseholdID: h.id, Visibility: model.VisibilityReportsOnly})
	add(w, model.AccountShare{AccountID: h.shared.ID, HouseholdID: h.id, Visibility: model.VisibilityFullRead})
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
	loan := w.account(h.member, "member-loan-account", "loan")
	inputs := map[string]obj{
		"account": account, "loan": {"account_id": loan.ID}, "balance_at": {"account_id": h.theirs.ID, "on": today().AddDate(0, 0, -1).Format(time.DateOnly)},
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
		lacks(t, found[name], "owner-private", "owner-balance-merchant", "saved-bank-token", "saved-prompt-context", "password_hash", "key_hash")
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
		"reports.summary": `"spending":"43"`, "reports.accounts": "owner-balance-account", "reports.merchants": "owner-shared-merchant",
		"reports.portfolio": `"accounts":[]`, "reports.portfolio_activity": `"data":[]`,
		"reports.net_worth": `"total":"-43"`, "reports.recurring": `"data":[]`, "reports.trades": `"source":"`, "reports.allocation": `"source":"`,
		"reports.cash_flow": `"outflow":"43"`, "reports.spending": `"43"`, "reports.category_trend": `"source":"`,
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
	contains(t, c.read("transactions", obj{"merchant": "Cafe", "spending": true, "limit": 1}), `"spend_total":"6.000000000000000002"`, `"spend_currency":"USD"`, `"spend_complete":true`, `"total":2`)
	contains(t, c.read("transactions", obj{"tag": "trip", "search": "caf", "from": today().Format(time.DateOnly)}), `"total":2`, `"amount":"-3.000000000000000001"`)

	c.call("change", obj{"edits": []obj{{"table": "trades", "action": "create", "fields": obj{
		"account_id": account.ID, "side": "buy", "asset_id": stock.ID, "quantity": "2", "price": "24", "trade_date": today().AddDate(0, 0, 1).Format(time.DateOnly)}}}})
	contains(t, c.read("transactions", obj{"group_trades": true, "limit": 1}), `"amount":"-48"`, `"amount":"2"`, `"total":4`)
	add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, AsOf: today(), Price: decimal.NewFromInt(25), Source: "manual"})
	contains(t, c.read("prices", obj{"asset_id": stock.ID, "to": today().AddDate(0, 0, 1).Format(time.DateOnly)}), `"price":"25"`, `"total":1`)

	// A past last day on its own starts at the first of its own month.
	for day, price := range map[string]int64{"2024-02-29": 7, "2024-03-10": 8, "2024-04-01": 9} {
		asOf, err := time.Parse(time.DateOnly, day)
		if err != nil {
			t.Fatal(err)
		}
		add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, AsOf: asOf, Price: decimal.NewFromInt(price), Source: "manual"})
	}
	contains(t, c.read("prices", obj{"asset_id": stock.ID, "to": "2024-03-31"}), `"price":"8"`, `"total":1`)
}

func TestTransactionsView_SpendingConvertsAssetUnits(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("spend-priced")
	account := w.account(user, "Broker", "investment")
	cat := add(w, model.Category{UserID: &user, Name: "Equity tax", Slug: w.unique("equity-tax")})
	stock := add(w, model.Asset{Symbol: w.unique("STK"), Kind: model.AssetKindEquity})
	day := today()
	desc := "synthetic stock tax"
	add(w, model.Transaction{UserID: user, AccountID: account.ID, AssetID: stock.ID, CategoryID: &cat.ID, Source: "manual",
		Kind: model.KindFlow, TransactionDate: day, Amount: decimal.RequireFromString("-10"), Description: &desc})
	add(w, model.Transaction{UserID: user, AccountID: account.ID, AssetID: w.usd, CategoryID: &cat.ID, Source: "manual",
		Kind: model.KindFlow, TransactionDate: day, Amount: decimal.RequireFromString("-20"), Description: &desc})
	c := w.connect(user)

	partial := c.read("transactions", obj{"spending": true, "category_id": cat.ID})
	contains(t, partial, `"spend_total":"20"`, `"spend_currency":"USD"`, `"spend_complete":false`, `"amount":"-10"`, `"asset_id":`)

	add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, AsOf: day, Price: decimal.RequireFromString("50"), Source: "test"})
	full := c.read("transactions", obj{"spending": true, "category_id": cat.ID})
	contains(t, full, `"spend_total":"520"`, `"spend_currency":"USD"`, `"spend_complete":true`)
	lacks(t, full, `"spend_complete":false`)

	contains(t, c.read("transactions", obj{"spending": true, "category_id": cat.ID, "currency": "ZZZ"}),
		`"spend_total":"520"`, `"spend_currency":"USD"`, `"spend_complete":true`)
	plain := c.read("transactions", obj{"currency": "USD", "category_id": cat.ID})
	contains(t, plain, `"total":2`)
	lacks(t, plain, `"spend_total"`, `"spend_currency"`, `"spend_complete"`)

	// A non-USD book converts and labels its figure in its own currency.
	eur := testutil.LookupAssetID(t, w.db, "EUR", model.AssetKindFiat)
	eurUser := w.user("spend-eur")
	if err := w.db.Model(&model.User{}).Where("id = ?", eurUser).Update("primary_currency_asset_id", eur).Error; err != nil {
		t.Fatal(err)
	}
	eurAccount := add(w, model.Account{UserID: eurUser, Name: "Euro cash", InstitutionSlug: "test", AccountType: "checking", PrimaryQuoteAssetID: eur, IsActive: true})
	add(w, model.Transaction{UserID: eurUser, AccountID: eurAccount.ID, AssetID: eur, CategoryID: &cat.ID, Source: "manual",
		Kind: model.KindFlow, TransactionDate: day, Amount: decimal.RequireFromString("-30"), Description: &desc})
	eurClient := w.connect(eurUser)
	contains(t, eurClient.read("transactions", obj{"spending": true, "category_id": cat.ID}),
		`"spend_total":"30"`, `"spend_currency":"EUR"`, `"spend_complete":true`)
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
	signIn := func(name string) (int64, string) {
		user := w.user(name)
		token, err := auth.NewToken()
		w.ok(err)
		add(w, model.Session{UserID: user, TokenHash: auth.HashToken(token, secret), ExpiresAt: time.Now().Add(time.Hour)})
		return user, auth.SessionCookieName + "=" + token
	}
	send := func(method, path, body, header, value string, status int) (string, obj) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, w.url+"/api/v1"+path, strings.NewReader(body))
		w.ok(err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(header, value)
		res, err := http.DefaultClient.Do(req)
		w.ok(err)
		defer func() { _ = res.Body.Close() }()
		raw, err := io.ReadAll(res.Body)
		w.ok(err)
		if res.StatusCode != status || status < 300 && res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: HTTP %d with Cache-Control %q", method, path, res.StatusCode, res.Header.Get("Cache-Control"))
		}
		var out obj
		_ = json.Unmarshal(raw, &out)
		return string(raw), out
	}
	owner, cookie := signIn("settings")
	_, otherCookie := signIn("stranger")
	w.account(owner, "Owner checking", "checking")

	list := func(cookie string) (string, []obj) {
		t.Helper()
		raw, out := send(http.MethodGet, "/me/mcp-keys", "", "Cookie", cookie, http.StatusOK)
		rows, ok := out["data"].([]any)
		if !ok || out["total"] != float64(len(rows)) {
			t.Fatalf("list envelope: data is a list %t, total matches %t", ok, ok && out["total"] == float64(len(rows)))
		}
		found := make([]obj, 0, len(rows))
		for _, row := range rows {
			found = append(found, row.(obj))
		}
		return raw, found
	}
	create := func(cookie, body string) (string, string) {
		t.Helper()
		_, out := send(http.MethodPost, "/me/mcp-keys", body, "Cookie", cookie, http.StatusCreated)
		data := out["data"].(obj)
		return data["key"].(string), fmt.Sprintf("/me/mcp-keys/%.0f", data["id"])
	}
	// reads reports whether the key is accepted at the real MCP endpoint, and
	// reads its owner's records when it is.
	reads := func(key string, want bool) {
		t.Helper()
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: w.url + "/api/v1" + mcpserver.Path, HTTPClient: &http.Client{Transport: bearer(key)}, MaxRetries: -1,
		}, nil)
		if !want {
			if err == nil {
				t.Fatal("a revoked key was accepted")
			}
			send(http.MethodPost, mcpserver.Path, "{}", "Authorization", "Bearer "+key, http.StatusUnauthorized)
			return
		}
		w.ok(err)
		defer func() { _ = session.Close() }()
		if got := (client{w, session}).read("accounts", obj{}); !strings.Contains(got, "Owner checking") {
			t.Fatal("accounts: owner's record missing")
		}
	}

	if _, found := list(cookie); len(found) != 0 {
		t.Fatalf("a new user has %d keys, want 0", len(found))
	}
	first, firstPath := create(cookie, `{"name":"Assistant A","full_access":true}`)
	second, _ := create(cookie, `{"full_access":true}`)
	create(otherCookie, `{"name":"Assistant A","full_access":true}`)
	reads(first, true)

	raw, found := list(cookie)
	if len(found) != 2 || found[0]["name"] != "Assistant A" || found[1]["name"] == "" || found[0]["created_at"] == nil ||
		found[0]["last_used_at"] == nil || found[1]["last_used_at"] != nil {
		got := fmt.Sprintf("after using the first key: %d keys", len(found))
		if len(found) == 2 {
			got += fmt.Sprintf(", first name matches %t, second named %t, first created %t, first used %t, second unused %t",
				found[0]["name"] == "Assistant A", found[1]["name"] != "", found[0]["created_at"] != nil,
				found[0]["last_used_at"] != nil, found[1]["last_used_at"] == nil)
		}
		t.Fatal(got)
	}
	for _, row := range found {
		if len(row) != 5 {
			fields := make([]string, 0, len(row))
			for field := range row {
				fields = append(fields, field)
			}
			slices.Sort(fields)
			t.Fatalf("a key shows %d fields, want name, scopes and times; fields %v", len(row), fields)
		}
		if scopes, ok := row["scopes"].([]any); !ok || len(scopes) != 0 {
			t.Fatalf("a full-access key shows scopes %v, want []", row["scopes"])
		}
	}
	lacks(t, raw, first, second, "hash", auth.HashToken(first, secret), auth.HashToken(second, secret))
	reads(second, true)

	// The key reads records; it cannot manage itself or another key.
	for method, path := range map[string]string{http.MethodGet: "/me/mcp-keys", http.MethodPost: "/me/mcp-keys", http.MethodDelete: firstPath} {
		send(method, path, "{}", "Authorization", "Bearer "+first, http.StatusUnauthorized)
	}
	// Another user neither sees nor revokes it.
	if _, theirs := list(otherCookie); len(theirs) != 1 || theirs[0]["last_used_at"] != nil {
		t.Fatalf("another user sees %d keys, first unused %t", len(theirs), len(theirs) == 1 && theirs[0]["last_used_at"] == nil)
	}
	send(http.MethodDelete, firstPath, "", "Cookie", otherCookie, http.StatusNotFound)
	send(http.MethodDelete, "/me/mcp-keys/none", "", "Cookie", cookie, http.StatusBadRequest)
	// A page from before the upgrade can no longer replace or revoke anything.
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		send(method, "/me/mcp-key", "{}", "Cookie", cookie, http.StatusNotFound)
	}
	reads(first, true)
	reads(second, true)

	send(http.MethodDelete, firstPath, "", "Cookie", cookie, http.StatusNoContent)
	reads(first, false)
	reads(second, true)
	// Trying again from an old list changes nothing.
	send(http.MethodDelete, firstPath, "", "Cookie", cookie, http.StatusNotFound)
	third, _ := create(cookie, `{"name":"Assistant A","full_access":true}`)
	reads(first, false)
	reads(second, true)
	reads(third, true)

	// A form on another site cannot create a key.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, w.url+"/api/v1/me/mcp-keys", strings.NewReader("{}"))
	w.ok(err)
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Cookie", cookie)
	res, err := http.DefaultClient.Do(req)
	w.ok(err)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("plain text create: HTTP %d", res.StatusCode)
	}
	if _, found := list(cookie); len(found) != 2 {
		t.Fatalf("keys after the refused create: %d keys, want 2", len(found))
	}
}

// TestHouseholdSharingLevels_MCPFollowsBook reads shared reports through MCP:
// a reports-only account counts in totals but names no merchant, holding or
// activity, and making it private removes it on the next read.
func TestHouseholdSharingLevels_MCPFollowsBook(t *testing.T) {
	w := newWorld(t, config.Config{})
	h := w.household()
	inv := w.account(h.owner, "owner-reports-brokerage", "investment")
	stock := add(w, model.Asset{Symbol: w.unique("HINV"), Kind: model.AssetKindEquity})
	add(w, model.Position{UserID: h.owner, AccountID: inv.ID, AssetID: stock.ID, Quantity: decimal.NewFromInt(4)})
	add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, AsOf: today(), Price: decimal.NewFromInt(25), Source: "manual"})
	opening := add(w, model.Transaction{UserID: h.owner, AccountID: inv.ID, AssetID: stock.ID, Kind: model.KindOpeningBalance, Source: "manual",
		Amount: decimal.NewFromInt(4), TransactionDate: today().AddDate(0, 0, -2)})
	add(w, model.AccountShare{AccountID: inv.ID, HouseholdID: h.id, Visibility: model.VisibilityReportsOnly})
	c := w.connect(h.member)
	shared := obj{"shared": true}

	summary := c.read("reports.summary", shared)
	contains(t, summary, `"spending":"43"`, `"transaction_count":1`)
	lacks(t, summary, "owner-balance-merchant", "owner-private")
	merchants := c.read("reports.merchants", shared)
	contains(t, merchants, "owner-shared-merchant", service.ReportsOnlyMerchant)
	lacks(t, merchants, "owner-balance-merchant")
	accounts := c.read("reports.accounts", shared)
	contains(t, accounts, "owner-reports-brokerage", `"visibility":"reports_only"`, `"balance":"100"`)
	port := c.read("reports.portfolio", shared)
	contains(t, port, `"end":"100"`, `"holdings":[]`, `"activity":[]`, `"visibility":"reports_only"`)
	lacks(t, port, stock.Symbol, `"quantity":"4"`)
	activity := c.read("reports.portfolio_activity", shared)
	contains(t, activity, `"data":[]`)
	lacks(t, activity, stock.Symbol)

	// Making it private removes the account and its value from the next read.
	w.ok(w.db.Where("account_id = ?", inv.ID).Delete(&model.AccountShare{}).Error)
	accounts = c.read("reports.accounts", shared)
	lacks(t, accounts, "owner-reports-brokerage", stock.Symbol)
	port = c.read("reports.portfolio", shared)
	lacks(t, port, stock.Symbol, `"end":"100"`)
	_ = opening
}
