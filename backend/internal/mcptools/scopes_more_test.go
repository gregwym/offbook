package mcptools_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/mcpscope"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// viewMeta in the external test mirrors the category table from the requirement.
type limitedMeta struct {
	category  string
	shared    bool
	household bool
	either    bool
}

func limitedViewMeta() map[string]limitedMeta {
	m := map[string]limitedMeta{
		"categories": {category: mcpscope.Always}, "assets": {category: mcpscope.Always}, "settings": {category: mcpscope.Always},
		"reports.summary":    {category: mcpscope.Totals, shared: true, household: true},
		"reports.net_worth":  {category: mcpscope.Totals, shared: true, household: true},
		"reports.cash_flow":  {category: mcpscope.Totals, shared: true, household: true},
		"reports.allocation": {category: mcpscope.Totals, shared: true, household: true},
		"accounts":           {category: mcpscope.Accounts}, "account": {category: mcpscope.Accounts},
		"balance_at": {category: mcpscope.Accounts}, "loan": {category: mcpscope.Accounts},
		"account_shares":         {category: mcpscope.Accounts},
		"reports.accounts":       {category: mcpscope.Accounts, shared: true, household: true},
		"household":              {category: mcpscope.Accounts, household: true, either: true},
		"reports.spending":       {category: mcpscope.Spending, shared: true, household: true},
		"reports.category_trend": {category: mcpscope.Spending, shared: true, household: true},
		"reports.merchants":      {category: mcpscope.Spending, shared: true, household: true},
		"reports.recurring":      {category: mcpscope.Spending, shared: true, household: true},
		"transactions":           {category: mcpscope.Transactions}, "transaction": {category: mcpscope.Transactions},
		"tags": {category: mcpscope.Transactions}, "category_usage": {category: mcpscope.Transactions},
		"rules": {category: mcpscope.Transactions}, "suggestions": {category: mcpscope.Transactions},
		"improvements": {category: mcpscope.Transactions},
		"positions":    {category: mcpscope.Investments}, "prices": {category: mcpscope.Investments},
		"reports.portfolio":           {category: mcpscope.Investments, shared: true, household: true},
		"reports.portfolio_activity":  {category: mcpscope.Investments, shared: true, household: true},
		"reports.trades":              {category: mcpscope.Investments, shared: true, household: true},
		"budgets":                     {category: mcpscope.Budgets, shared: true, household: true},
		"budgets.limits":              {category: mcpscope.Budgets, shared: true, household: true},
		"budgets.spend":               {category: mcpscope.Budgets, shared: true, household: true},
		"budgets.month":               {category: mcpscope.Budgets, shared: true, household: true},
		"savings_goals":               {category: mcpscope.Budgets, shared: true, household: true},
		"savings_goals.contributions": {category: mcpscope.Budgets, shared: true, household: true},
		"reconciliation":              {category: mcpscope.SourceRecords},
		"bank.current":                {category: mcpscope.SourceRecords}, "bank.originals": {category: mcpscope.SourceRecords},
		"bank.original":    {category: mcpscope.SourceRecords},
		"sync.connections": {category: mcpscope.SourceRecords}, "sync.errors": {category: mcpscope.SourceRecords},
		"sync.account_links": {category: mcpscope.SourceRecords},
		"imports":            {category: mcpscope.SourceRecords}, "imports.jobs": {category: mcpscope.SourceRecords},
		"imports.rows": {category: mcpscope.SourceRecords},
		"records":      {category: mcpscope.SourceRecords}, "record": {category: mcpscope.SourceRecords},
		"receipts": {category: mcpscope.SourceRecords}, "receipt": {category: mcpscope.SourceRecords},
		"deleted.accounts": {category: mcpscope.SourceRecords}, "deleted.transactions": {category: mcpscope.SourceRecords},
		"advisor.threads":  {category: mcpscope.SourceRecords, shared: true},
		"advisor.messages": {category: mcpscope.SourceRecords},
	}
	return m
}

// TestLimitedKeyScopeMatrix checks every view against every grantable scope on
// both books: granted can read, missing is refused with the category, book and
// settings hint, and the no-view list matches what can be read.
func TestLimitedKeyScopeMatrix(t *testing.T) {
	b := newBank(t)
	w := b.world
	h := w.household()
	full := w.connect(h.member)
	made := full.call("change", obj{"operation_id": "setup", "edits": []obj{
		{"table": "budgets", "action": "create", "fields": obj{"category_id": 1, "amount": "50"}},
		{"table": "savings_goals", "action": "create", "fields": obj{"name": "Boat", "target_amount": "9", "contribute": "2"}},
		{"table": "categorization_rules", "action": "create", "fields": obj{"pattern": "ferry", "category_id": 1}},
		{"table": "balance_reports", "action": "create", "fields": obj{"account_id": h.theirs.ID, "balance": "4"}},
	}})
	ids := made["ids"].([]any)
	goal := add(w, model.SavingsGoal{HouseholdID: &h.id, Name: "Shared boat", TargetAmount: decimal.NewFromInt(10)})
	homeBudget := add(w, model.Budget{HouseholdID: &h.id, CategoryID: 1, Period: "monthly", Amount: decimal.NewFromInt(50)})
	item := add(w, model.PlaidItem{UserID: h.member, PlaidItemID: w.unique("item"), AccessTokenEnc: []byte("saved-bank-token"), Status: "active"})
	add(w, model.PlaidSyncError{UserID: h.member, PlaidItemID: item.ID, RawPayload: json.RawMessage("{}"), ErrorCode: "x", ErrorMessage: "one-sync-problem"})
	job := add(w, model.IngestionJob{UserID: h.member, AccountID: &h.theirs.ID, Source: "pdf", Status: "completed", Extraction: json.RawMessage(`{"rows":[{"description":"statement-line"}]}`)})
	entry := w.entry(h.theirs, "ferry", "-3", today())
	loan := w.account(h.member, "member-loan-account", "loan")
	account := obj{"account_id": h.theirs.ID}
	bank := obj{"item_id": item.PlaidItemID}
	inputs := map[string]obj{
		"account": account, "loan": {"account_id": loan.ID},
		"balance_at": {"account_id": h.theirs.ID, "on": today().AddDate(0, 0, -1).Format(time.DateOnly)},
		"prices":     {"asset_id": w.usd}, "transaction": {"transaction_id": entry.ID}, "reconciliation": account,
		"category_usage": {"category_id": 1}, "budgets.limits": {"budget_id": ids[0]},
		"savings_goals.contributions": {"goal_id": ids[1]},
		"account_shares":              account, "advisor.messages": {"thread_id": h.ownThread},
		"sync.errors": bank, "sync.account_links": bank,
		"bank.originals": account, "imports": account, "imports.jobs": account,
		"imports.rows": {"account_id": h.theirs.ID, "job_id": job.ID},
		"record":       {"table": "accounts", "id": h.theirs.ID}, "receipt": {"operation_id": "setup"},
	}
	_ = goal
	b.product = "transactions"
	card, cardItem := b.connection(h.member, "matrix-card", "credit_card")
	bankEntry := b.booked(card, "matrix-lunch", "-7")
	b.original(card, cardItem, "matrix-lunch", "bank", `{"transaction_id":"matrix-lunch"}`, &bankEntry.ID)
	original := full.call("read", obj{"view": "bank.originals", "input": obj{"account_id": card.ID}})["data"].([]any)[0].(obj)
	inputs["bank.current"] = obj{"account_id": card.ID, "records": "bank_transactions", "plaid_transaction_id": "matrix-lunch"}
	inputs["bank.original"] = obj{"account_id": card.ID, "source_id": original["id"]}
	cookie := w.keySession(h.member)
	metas := limitedViewMeta()
	grants := []struct{ book, cat string }{
		{mcpscope.Personal, mcpscope.Totals}, {mcpscope.Personal, mcpscope.Accounts},
		{mcpscope.Personal, mcpscope.Spending}, {mcpscope.Personal, mcpscope.Transactions},
		{mcpscope.Personal, mcpscope.Investments}, {mcpscope.Personal, mcpscope.Budgets},
		{mcpscope.Personal, mcpscope.SourceRecords},
		{mcpscope.Household, mcpscope.Totals}, {mcpscope.Household, mcpscope.Accounts},
		{mcpscope.Household, mcpscope.Spending}, {mcpscope.Household, mcpscope.Investments},
		{mcpscope.Household, mcpscope.Budgets},
	}
	for _, g := range grants {
		t.Run(g.book+":"+g.cat, func(t *testing.T) {
			c, _, _ := w.limitedKey(h.member, cookie, []string{g.book + ":" + g.cat})
			listed := map[string]obj{}
			listRes := c.call("read", nil)
			for _, item := range listRes["data"].([]any) {
				v := item.(obj)
				listed[v["view"].(string)] = v
			}
			expectedListed := []string{}
			for name, meta := range metas {
				allowed := false
				switch {
				case meta.category == mcpscope.Always:
					allowed = true
				case meta.either:
					allowed = meta.category == g.cat
				case meta.shared && g.book == mcpscope.Household:
					allowed = meta.household && meta.category == g.cat
				default:
					allowed = g.book == mcpscope.Personal && meta.category == g.cat
				}
				if allowed {
					expectedListed = append(expectedListed, name)
				}
				callInput := obj{}
				for k, v := range inputs[name] {
					callInput[k] = v
				}
				if meta.shared && g.book == mcpscope.Household {
					callInput["shared"] = true
					if name == "budgets.limits" {
						callInput["budget_id"] = homeBudget.ID
					}
					if name == "savings_goals.contributions" {
						callInput["goal_id"] = goal.ID
					}
				}
				text, failed := c.try("read", obj{"view": name, "input": callInput})
				if allowed {
					if failed {
						t.Errorf("%s should be readable by %s:%s: %s", name, g.book, g.cat, text)
						continue
					}
					contains(t, text, `"source":"`, `"read_at":"`)
				} else {
					if !failed || !strings.Contains(text, mcpscope.Label(meta.category)) ||
						!strings.Contains(text, "Settings → AI assistant access") || strings.Contains(text, "could not complete") {
						t.Errorf("%s should be refused to %s:%s with category, book and settings hint: %s",
							name, g.book, g.cat, text)
					}
				}
			}
			slices.Sort(expectedListed)
			gotListed := make([]string, 0, len(listed))
			for name := range listed {
				gotListed = append(gotListed, name)
			}
			slices.Sort(gotListed)
			if !slices.Equal(gotListed, expectedListed) {
				t.Errorf("read list %v, want %v", gotListed, expectedListed)
			}
			for name, meta := range metas {
				if !meta.shared {
					continue
				}
				v, ok := listed[name]
				if !ok {
					continue
				}
				about, _ := v["about"].(string)
				want := "This key can read: Household."
				if g.book == mcpscope.Personal {
					want = "This key can read: Mine."
				}
				if !strings.Contains(about, want) {
					t.Errorf("%s about %q missing %q", name, about, want)
				}
			}
		})
	}
}

func TestLimitedKeyRefusesWrites(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("limited-writes")
	account := w.account(user, "Checking", "checking")
	cookie := w.keySession(user)
	full := w.connect(user)
	receipt := full.call("change", obj{"operation_id": "seed", "edits": []obj{{
		"table": "accounts", "action": "create", "fields": obj{"name": "Wallet", "institution_slug": "manual", "account_type": "cash", "opening_balance": "10"},
	}}})
	c, _, _ := w.limitedKey(user, cookie, []string{"personal:totals"})
	for _, tool := range []string{"change", "undo", "refresh"} {
		switch tool {
		case "change":
			text, failed := c.rejectsTool(tool, obj{"edits": []obj{{"table": "accounts", "action": "create", "fields": obj{"name": "Intruder", "institution_slug": "manual", "account_type": "cash", "opening_balance": "9"}}}})
			if !failed || text == "" {
				t.Errorf("%s was not rejected: %s", tool, text)
			}
		case "undo":
			text, failed := c.rejectsTool(tool, obj{"receipt_id": receipt["receipt_id"]})
			if !failed || text == "" {
				t.Errorf("%s was not rejected: %s", tool, text)
			}
		case "refresh":
			text, failed := c.rejectsTool(tool, obj{"prices": true})
			if !failed || text == "" {
				t.Errorf("%s was not rejected: %s", tool, text)
			}
		}
	}
	// Cached-tool clients reaching records or receipts are refused by scope too.
	for _, view := range []string{"record", "receipt"} {
		c.refuses(view, obj{"table": "accounts", "id": account.ID, "operation_id": "seed"}, "Settings → AI assistant access")
	}
	// The ledger is unchanged.
	raw := full.read("accounts", nil)
	if strings.Contains(raw, "Intruder") || !strings.Contains(raw, "Wallet") || !strings.Contains(raw, "Checking") {
		t.Errorf("limited writes changed accounts: %s", raw)
	}
	if got := full.read("receipts", nil); !strings.Contains(got, `"total":1`) {
		t.Errorf("limited undo/reactivity changed receipts: %s", got)
	}
}

func TestLimitedKeyScopeChangesTakeEffect(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("scope-edit")
	w.account(user, "Checking", "checking")
	cookie := w.keySession(user)
	c, key, id := w.limitedKey(user, cookie, []string{"personal:totals"})
	c.refuses("accounts", nil, "Settings → AI assistant access")
	contains(t, c.read("reports.summary", nil), `"net_worth"`)

	// Add Accounts; the same key and client can read accounts at once.
	body, _ := json.Marshal(obj{"full_access": false, "scopes": []string{"personal:accounts", "personal:totals"}})
	status, raw := w.keyRequest(http.MethodPatch, "/me/mcp-keys/"+itoa(id), cookie, string(body))
	if status != http.StatusOK {
		t.Fatalf("PATCH scopes: HTTP %d %s", status, raw)
	}
	var updated struct {
		Data struct {
			ID     int64    `json:"id"`
			Scopes []string `json:"scopes"`
		} `json:"data"`
	}
	w.ok(json.Unmarshal(raw, &updated))
	if updated.Data.ID != id || !slices.Equal(updated.Data.Scopes, []string{"personal:totals", "personal:accounts"}) {
		t.Fatalf("PATCH response: %s", raw)
	}
	contains(t, c.read("accounts", nil), "Checking")

	// Remove Accounts; the same key is refused again.
	body = []byte(`{"full_access":false,"scopes":["personal:totals"]}`)
	if status, raw = w.keyRequest(http.MethodPatch, "/me/mcp-keys/"+itoa(id), cookie, string(body)); status != http.StatusOK {
		t.Fatalf("PATCH remove: HTTP %d %s", status, raw)
	}
	c.refuses("accounts", nil, "Settings → AI assistant access")

	// Promote to full access: write tools appear on the same key. Then limit it again.
	body = []byte(`{"full_access":true}`)
	if status, raw = w.keyRequest(http.MethodPatch, "/me/mcp-keys/"+itoa(id), cookie, string(body)); status != http.StatusOK {
		t.Fatalf("PATCH full: HTTP %d %s", status, raw)
	}
	list, err := c.session.ListTools(t.Context(), nil)
	w.ok(err)
	if len(list.Tools) != 4 {
		t.Fatalf("full access key tools: %d, want 4", len(list.Tools))
	}
	body = []byte(`{"full_access":false,"scopes":["personal:totals"]}`)
	if status, raw = w.keyRequest(http.MethodPatch, "/me/mcp-keys/"+itoa(id), cookie, string(body)); status != http.StatusOK {
		t.Fatalf("PATCH limit: HTTP %d %s", status, raw)
	}
	list, err = c.session.ListTools(t.Context(), nil)
	w.ok(err)
	if len(list.Tools) != 1 || list.Tools[0].Name != "read" {
		t.Fatalf("limited tools after PATCH: %v", list.Tools)
	}
	// Validation and ownership on PATCH.
	for _, tc := range []struct {
		path string
		body string
		code int
	}{
		{"/me/mcp-keys/" + itoa(id), `{"name":"No scope"}`, http.StatusBadRequest},
		{"/me/mcp-keys/" + itoa(id), `{"full_access":false,"scopes":["personal:weather"]}`, http.StatusBadRequest},
		{"/me/mcp-keys/" + itoa(id), `{"full_access":true,"scopes":["personal:totals"]}`, http.StatusBadRequest},
		{"/me/mcp-keys/999999", `{"full_access":true}`, http.StatusNotFound},
	} {
		if status, raw := w.keyRequest(http.MethodPatch, tc.path, cookie, tc.body); status != tc.code {
			t.Errorf("PATCH %s %s: HTTP %d %s, want %d", tc.path, tc.body, status, raw, tc.code)
		}
	}
	other := w.user("intruder")
	body = []byte(`{"full_access":true}`)
	if status, _ := w.keyRequest(http.MethodPatch, "/me/mcp-keys/"+itoa(id), w.keySession(other), string(body)); status != http.StatusNotFound {
		t.Errorf("another user's PATCH: HTTP %d, want 404", status)
	}
	// Revoke still works and the key is gone.
	if status, raw := w.keyRequest(http.MethodDelete, "/me/mcp-keys/"+itoa(id), cookie, ""); status != http.StatusNoContent {
		t.Fatalf("DELETE: HTTP %d %s", status, raw)
	}
	_ = key
}

func itoa(v int64) string { return decimal.NewFromInt(v).String() }

func TestLimitedKeyDataIsolation(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("isolation")
	cookie := w.keySession(user)
	checking := w.account(user, "Checking", "checking")
	brokerage := w.account(user, "Brokerage", "investment")
	stock := add(w, model.Asset{Symbol: w.unique("STK"), Kind: model.AssetKindEquity})
	unpriced := add(w, model.Asset{Symbol: w.unique("NOP"), Kind: model.AssetKindEquity})
	cat := add(w, model.Category{UserID: &user, Name: "Food", Slug: w.unique("food")})
	trip := model.Tags{"trip"}
	// Checking: old opening 1200 plus 200 spending today -> balance 1000.
	w.entry(checking, "Opening pay", "1200", today().AddDate(0, -4, 0))
	add(w, model.Position{UserID: user, AccountID: checking.ID, AssetID: w.usd, Quantity: decimal.NewFromInt(1000)})
	cafe := add(w, model.Transaction{UserID: user, AccountID: checking.ID, AssetID: w.usd, CategoryID: &cat.ID,
		Source: "manual", Kind: model.KindFlow, TransactionDate: today(), Amount: decimal.RequireFromString("-200"),
		MerchantName: new("Cafe"), Tags: trip})
	// Investment account: 10 shares at 50 = 500, plus one unpriced share (complete=false).
	date := today().AddDate(0, 0, -10)
	buy := add(w, model.Transaction{UserID: user, AccountID: brokerage.ID, AssetID: stock.ID,
		Source: "manual", Kind: model.KindFlow, TransactionDate: date, Amount: decimal.NewFromInt(10),
		Description: new("Bought shares"), Tags: trip})
	add(w, model.Transaction{UserID: user, AccountID: brokerage.ID, AssetID: w.usd, CategoryID: &cat.ID,
		Source: "manual", Kind: model.KindFlow, TransactionDate: date.AddDate(0, 0, 2), Amount: decimal.Zero,
		Description: new("Dividend"), Tags: trip})
	add(w, model.Position{UserID: user, AccountID: brokerage.ID, AssetID: stock.ID, Quantity: decimal.NewFromInt(10)})
	add(w, model.Position{UserID: user, AccountID: brokerage.ID, AssetID: unpriced.ID, Quantity: decimal.NewFromInt(1)})
	add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, AsOf: date, Price: decimal.NewFromInt(50), Source: "manual"})
	// A savings account whose history starts inside the net-worth window makes a
	// joined entry appear with its account name and asset kind.
	savings := w.account(user, "New savings", "savings")
	obs := add(w, model.AccountBalanceObservation{UserID: user, AccountID: savings.ID, AssetID: w.usd,
		ObservedQuantity: decimal.NewFromInt(100), AsOf: date, Source: "plaid"})
	add(w, model.Transaction{UserID: user, AccountID: savings.ID, AssetID: w.usd, Kind: model.KindOpeningBalance,
		Source: "system", Amount: decimal.NewFromInt(100), TransactionDate: date, CausedByObservationID: &obs.ID})

	// Totals only: summary gives net worth and spending, no category breakdown,
	// no unpriced asset names; accounts is refused.
	// last_30d keeps the two cash rows in the period on any day; the default
	// current_month drops the ones from the previous month on its first days.
	totals, _, _ := w.limitedKey(user, cookie, []string{"personal:totals"})
	summary := totals.readMap("reports.summary", obj{"period": "last_30d"})
	if summary["net_worth"] != "1500" || summary["spending"] != "200" {
		t.Errorf("summary net worth/spending: %v / %v", summary["net_worth"], summary["spending"])
	}
	if summary["transaction_count"] != float64(2) {
		t.Errorf("summary without Investments transaction_count %v, want 2 (cash rows only)", summary["transaction_count"])
	}
	if _, ok := summary["by_category"]; ok {
		t.Errorf("summary without Spending still has by_category: %v", summary["by_category"])
	}
	if _, ok := summary["net_worth_unpriced"]; ok {
		t.Errorf("summary without Investments still names unpriced assets: %v", summary["net_worth_unpriced"])
	}
	if summary["net_worth_complete"] != false {
		t.Errorf("summary should keep the incomplete marker: %v", summary["net_worth_complete"])
	}
	totals.refuses("accounts", nil, "Mine (personal) Accounts")
	totals.refuses("reports.summary", obj{"shared": true}, "Household Totals")
	netWorth := totals.call("read", obj{"view": "reports.net_worth", "input": obj{"months": 6}})["data"].([]any)
	joinedCount := 0
	for _, p := range netWorth {
		joined, _ := p.(obj)["joined"].([]any)
		for _, item := range joined {
			j := item.(obj)
			joinedCount++
			if _, ok := j["account_id"]; ok {
				t.Errorf("joined leaks account_id without Accounts: %v", j)
			}
			if _, ok := j["name"]; ok {
				t.Errorf("joined leaks account name without Accounts: %v", j)
			}
			if _, ok := j["kind"]; ok {
				t.Errorf("joined leaks asset kind without Investments: %v", j)
			}
		}
	}
	if joinedCount == 0 {
		t.Errorf("expected joined values to test field removal: %s", totals.read("reports.net_worth", obj{"months": 6}))
	}

	// Totals + Accounts + Transactions, no Investments: account has balance but no
	// holdings; transactions and counts exclude investment accounts and non-cash assets.
	noInv, _, _ := w.limitedKey(user, cookie, []string{"personal:totals", "personal:accounts", "personal:transactions"})
	accounts := noInv.call("read", obj{"view": "accounts", "input": nil})["data"].([]any)
	for _, item := range accounts {
		a := item.(obj)
		for _, field := range []string{"positions", "holding_sources", "holdings_gain", "unpriced_assets"} {
			if _, ok := a[field]; ok {
				t.Errorf("accounts without Investments leaks %s: %v", field, a)
			}
		}
		if a["name"] == "Brokerage" && a["balance"] != "500" {
			t.Errorf("brokerage balance %v, want 500", a["balance"])
		}
	}
	detail := noInv.readMap("account", obj{"account_id": brokerage.ID})
	if detail["balance"] != "500" {
		t.Errorf("account detail balance %v, want 500", detail["balance"])
	}
	for _, field := range []string{"positions", "holding_sources", "holdings_gain", "unpriced_assets"} {
		if _, ok := detail[field]; ok {
			t.Errorf("account detail without Investments leaks %s", field)
		}
	}
	bal := noInv.readMap("balance_at", obj{"account_id": brokerage.ID, "on": today().AddDate(0, 0, -1).Format(time.DateOnly)})
	if positions, ok := bal["positions"].([]any); !ok || len(positions) != 0 {
		t.Errorf("balance_at without Investments positions: %v", bal["positions"])
	}
	// net_worth joined keeps account name (Accounts granted) but no asset kind.
	for _, p := range noInv.call("read", obj{"view": "reports.net_worth", "input": obj{"months": 6}})["data"].([]any) {
		joined, _ := p.(obj)["joined"].([]any)
		for _, item := range joined {
			j := item.(obj)
			if _, ok := j["kind"]; ok {
				t.Errorf("joined leaks kind without Investments: %v", j)
			}
			if _, ok := j["name"]; !ok {
				t.Errorf("joined with Accounts should keep account name: %v", j)
			}
		}
	}

	listText := noInv.read("transactions", obj{"limit": 50})
	contains(t, listText, `"total":3`, "Checking", `"account_name":"Checking"`, "Cafe", "Opening pay")
	lacks(t, listText, "Bought shares", "Dividend", "Brokerage")
	contains(t, listText, "New savings")
	lacks(t, listText, `"balance"`)
	contains(t, noInv.read("transactions", obj{"search": "Cafe"}), `"total":1`, "Cafe")
	contains(t, noInv.read("transactions", obj{"search": "Bought"}), `"total":0`)
	contains(t, noInv.read("transactions", obj{"tag": "trip"}), `"total":2`, "Cafe")
	contains(t, noInv.read("tags", nil), `"name":"trip"`, `"count":2`)
	usage := noInv.readMap("category_usage", obj{"category_id": cat.ID})
	if usage["transactions"] != float64(1) {
		t.Errorf("category_usage without Investments counted %v transactions, want 1", usage["transactions"])
	}
	noInv.refuses("transaction", obj{"transaction_id": buy.ID}, "no matching record")
	contains(t, noInv.read("transaction", obj{"transaction_id": cafe.ID}), "Cafe", `"account_name":"Checking"`)
	// transactions spending total also excludes investment rows.
	spendRes := noInv.call("read", obj{"view": "transactions", "input": obj{"spending": true}})
	if spendRes["spend_total"] != "200" {
		t.Errorf("spend_total without Investments %v, want 200", spendRes["spend_total"])
	}

	// Totals + Spending: summary keeps by_category.
	withSpend, _, _ := w.limitedKey(user, cookie, []string{"personal:totals", "personal:spending"})
	s2 := withSpend.readMap("reports.summary", nil)
	if _, ok := s2["by_category"]; !ok {
		t.Errorf("summary with Spending has no by_category")
	}
	contains(t, withSpend.read("reports.summary", nil), "Food")

	// With Investments: holdings, investment transactions, tags and usage appear.
	withInv, _, _ := w.limitedKey(user, cookie, []string{"personal:totals", "personal:accounts", "personal:transactions", "personal:investments"})
	detail = withInv.readMap("account", obj{"account_id": brokerage.ID})
	if positions, ok := detail["positions"].([]any); !ok || len(positions) != 2 {
		t.Errorf("account detail with Investments positions %v, want 2", detail["positions"])
	}
	bal = withInv.readMap("balance_at", obj{"account_id": brokerage.ID, "on": today().AddDate(0, 0, -1).Format(time.DateOnly)})
	if positions, ok := bal["positions"].([]any); !ok || len(positions) != 1 {
		t.Errorf("balance_at with Investments positions %v, want 1", bal["positions"])
	}
	listText = withInv.read("transactions", obj{"limit": 50})
	contains(t, listText, `"total":5`, "Bought shares", "Dividend", "Brokerage")
	contains(t, withInv.read("transactions", obj{"search": "Bought"}), `"total":1`, "Bought shares")
	contains(t, withInv.read("transaction", obj{"transaction_id": buy.ID}), "Bought shares", `"account_name":"Brokerage"`)
	contains(t, withInv.read("tags", nil), `"name":"trip"`, `"count":4`)
	usage = withInv.readMap("category_usage", obj{"category_id": cat.ID})
	if usage["transactions"] != float64(2) {
		t.Errorf("category_usage with Investments counted %v transactions, want 2", usage["transactions"])
	}
	for _, p := range withInv.call("read", obj{"view": "reports.net_worth", "input": obj{"months": 6}})["data"].([]any) {
		joined, _ := p.(obj)["joined"].([]any)
		for _, item := range joined {
			j := item.(obj)
			if _, ok := j["kind"]; !ok {
				t.Errorf("joined with Investments should keep kind: %v", j)
			}
		}
	}
	summary = withInv.readMap("reports.summary", obj{"period": "last_30d"})
	if summary["transaction_count"] != float64(4) {
		t.Errorf("summary with Investments transaction_count %v, want 4", summary["transaction_count"])
	}
	if _, ok := summary["net_worth_unpriced"]; !ok {
		t.Errorf("summary with Investments should list unpriced assets")
	} else {
		contains(t, withInv.read("reports.summary", nil), unpriced.Symbol)
	}

	// Household: balance-only investment account counts in reports.accounts but
	// not in reports.portfolio; household-only keys never fall back to personal.
	h := w.household()
	ownerInv := w.account(h.owner, "owner-brokerage", "investment")
	invStock := add(w, model.Asset{Symbol: w.unique("HSK"), Kind: model.AssetKindEquity})
	add(w, model.Position{UserID: h.owner, AccountID: ownerInv.ID, AssetID: invStock.ID, Quantity: decimal.NewFromInt(10)})
	add(w, model.Price{AssetID: invStock.ID, QuoteAssetID: w.usd, AsOf: today(), Price: decimal.NewFromInt(50), Source: "manual"})
	add(w, model.Transaction{UserID: h.owner, AccountID: ownerInv.ID, AssetID: invStock.ID, Kind: model.KindOpeningBalance, Source: "manual",
		Amount: decimal.NewFromInt(10), TransactionDate: today().AddDate(0, 0, -2)})
	add(w, model.AccountShare{AccountID: ownerInv.ID, HouseholdID: h.id, Visibility: model.VisibilityReportsOnly})
	memberCookie := w.keySession(h.member)
	hh, _, _ := w.limitedKey(h.member, memberCookie, []string{"household:accounts"})
	hh.refuses("accounts", nil, "Mine (personal) Accounts")
	hh.refuses("account", obj{"account_id": ownerInv.ID}, "Settings → AI assistant access")
	hh.refuses("reports.accounts", nil, "shared: true")
	contains(t, hh.read("reports.accounts", obj{"shared": true}), "owner-brokerage", `"balance":"500"`)
	contains(t, hh.read("household", nil), `"members"`)
	// Household Accounts + Investments: the reports-only portfolio counts its
	// value in the totals, but shows no holding, activity or holding name.
	hhInv, _, _ := w.limitedKey(h.member, memberCookie, []string{"household:accounts", "household:investments"})
	contains(t, hhInv.read("reports.accounts", obj{"shared": true}), "owner-brokerage", `"balance":"500"`)
	port := hhInv.read("reports.portfolio", obj{"shared": true})
	contains(t, port, `"holdings":[]`, `"activity":[]`, `"end":"500"`, `"value":"500"`, `"visibility":"reports_only"`)
	lacks(t, port, invStock.Symbol, `"quantity":"10"`)
	// Without Accounts the portfolio also hides which account it is.
	hhInvNoAccounts, _, _ := w.limitedKey(h.member, memberCookie, []string{"household:investments"})
	port = hhInvNoAccounts.read("reports.portfolio", obj{"shared": true})
	lacks(t, port, "owner-brokerage", invStock.Symbol, `"accounts"`)
	// Leaving the household keeps household views refused; it never reads personal.
	w.ok(w.db.Delete(h.membership).Error)
	hhInv.refuses("reports.accounts", obj{"shared": true}, "not in a household")
	hhInv.refuses("household", nil, "not in a household")
}

// afterTaxFixture seeds one brokerage with a known-cost holding and one
// unknown-cost holding, sets both tax rates and returns the fixture.
func afterTaxFixture(t *testing.T) (w *world, user int64, cookie string, broker *model.Account, known, unknown int64) {
	t.Helper()
	w = newWorld(t, config.Config{})
	user = w.user("after-tax")
	cookie = w.keySession(user)
	broker = w.account(user, "Broker", "investment")
	w.ok(w.db.Model(broker).Update("tax_treatment", model.TaxTreatmentTaxable).Error)
	knownAsset := add(w, model.Asset{Symbol: w.unique("KNOWN"), Kind: model.AssetKindEquity})
	unknownAsset := add(w, model.Asset{Symbol: w.unique("UNKNOWN"), Kind: model.AssetKindEquity})
	known, unknown = knownAsset.ID, unknownAsset.ID
	add(w, model.Price{AssetID: known, QuoteAssetID: w.usd, AsOf: today().AddDate(0, 0, -2), Price: decimal.NewFromInt(50), Source: "test"})
	add(w, model.Price{AssetID: unknown, QuoteAssetID: w.usd, AsOf: today().AddDate(0, 0, -2), Price: decimal.NewFromInt(100), Source: "test"})
	add(w, model.Transaction{UserID: user, AccountID: broker.ID, AssetID: w.usd, Kind: model.KindOpeningBalance,
		Source: "manual", Amount: decimal.NewFromInt(1000), TransactionDate: today().AddDate(0, -2, 0)})
	trade := func(asset int64, qty, cash string, day time.Time) {
		t.Helper()
		a := add(w, model.Transaction{UserID: user, AccountID: broker.ID, AssetID: asset, Kind: model.KindTradeLeg,
			Source: "manual", Amount: decimal.RequireFromString(qty), TransactionDate: day})
		b := add(w, model.Transaction{UserID: user, AccountID: broker.ID, AssetID: w.usd, Kind: model.KindTradeLeg,
			Source: "manual", Amount: decimal.RequireFromString("-" + cash), TransactionDate: day})
		w.ok(w.db.Model(a).Update("transfer_pair_id", b.ID).Error)
		w.ok(w.db.Model(b).Update("transfer_pair_id", a.ID).Error)
	}
	trade(known, "2", "40", today().AddDate(0, -1, 10))
	transferCat := categoryID(t, w, model.TransferCategorySlug)
	add(w, model.Transaction{UserID: user, AccountID: broker.ID, AssetID: unknown, CategoryID: &transferCat,
		Kind: model.KindFlow, Source: "manual", Amount: decimal.NewFromInt(5), TransactionDate: today().AddDate(0, -1, 5)})
	// Settle current positions from the ledger, as the app does.
	w.ok(w.db.Exec(`INSERT INTO positions (user_id, account_id, asset_id, quantity)
		SELECT user_id, account_id, asset_id, SUM(amount) FROM transactions
		WHERE user_id = ? AND deleted_at IS NULL GROUP BY 1, 2, 3`, user).Error)
	longRate, shortRate := decimal.NewFromInt(20), decimal.NewFromInt(35)
	_, err := service.NewUserSettingsService(repository.NewUserSettingsRepository(w.db)).Update(t.Context(), user,
		service.UserSettingsChange{LongTermTaxRate: &longRate, ShortTermTaxRate: &shortRate})
	w.ok(err)
	return w, user, cookie, broker, known, unknown
}

// TestLimitedKeyAfterTaxSummary covers #1271's after_tax details: without
// Investments only the six aggregate fields remain; with Investments the
// holdings list (known cost), unknown-cost list, gains, rates and taxed
// amounts all return.
func TestLimitedKeyAfterTaxSummary(t *testing.T) {
	w, user, cookie, broker, knownID, unknownID := afterTaxFixture(t)
	known, unknown := w.assetSymbol(t, knownID), w.assetSymbol(t, unknownID)

	totals, _, _ := w.limitedKey(user, cookie, []string{"personal:totals"})
	summaryText := totals.read("reports.summary", nil)
	summary := totals.readMap("reports.summary", nil)
	afterTax, ok := summary["after_tax"].(obj)
	if !ok {
		t.Fatalf("summary without Investments has no after_tax aggregate: %s", summaryText)
	}
	allowed := map[string]bool{"currency": true, "net_worth": true, "estimated_tax": true, "after_tax": true, "needs_rates": true, "complete": true}
	for field := range afterTax {
		if !allowed[field] {
			t.Errorf("after_tax leaks %s without Investments: %v", field, afterTax[field])
		}
	}
	for _, field := range []string{"currency", "net_worth", "needs_rates", "complete"} {
		if _, ok := afterTax[field]; !ok {
			t.Errorf("after_tax is missing aggregate field %s: %v", field, afterTax)
		}
	}
	if afterTax["complete"] != false {
		t.Errorf("after_tax should stay marked incomplete while a cost is unknown: %v", afterTax)
	}
	lacks(t, summaryText, known, unknown, "Broker", "holdings", "unknown_cost", "long_term_rate", "short_term_rate", "long_term_gain", "short_term_gain", "taxed_long_term_gain", "taxed_short_term_gain", "taxed_withdrawal_value")

	fullInv, _, _ := w.limitedKey(user, cookie, []string{"personal:totals", "personal:investments", "personal:accounts"})
	summaryText = fullInv.read("reports.summary", nil)
	summary = fullInv.readMap("reports.summary", nil)
	afterTax, ok = summary["after_tax"].(obj)
	if !ok {
		t.Fatalf("summary with Investments has no after_tax: %s", summaryText)
	}
	for _, field := range []string{"holdings", "unknown_cost", "long_term_rate", "short_term_rate", "long_term_gain", "short_term_gain", "unused_loss", "taxed_long_term_gain", "taxed_short_term_gain", "taxed_withdrawal_value"} {
		if _, ok := afterTax[field]; !ok {
			t.Errorf("after_tax with Investments is missing %s: %v", field, afterTax)
		}
	}
	holdings, _ := afterTax["holdings"].([]any)
	if len(holdings) != 1 {
		t.Errorf("after_tax holdings = %v, want one known-cost holding", afterTax["holdings"])
	} else {
		h := holdings[0].(obj)
		if h["symbol"] != known || h["account_name"] != "Broker" {
			t.Errorf("after_tax holding = %v, want %s at Broker", h, known)
		}
	}
	unknownList, _ := afterTax["unknown_cost"].([]any)
	if len(unknownList) != 1 || unknownList[0].(obj)["symbol"] != unknown {
		t.Errorf("after_tax unknown_cost = %v, want %s", afterTax["unknown_cost"], unknown)
	}
	_ = broker
}

// TestLimitedKeySettingsTaxRates covers #1271's other MCP fields: tax rates in
// settings and tax_treatment on accounts stay behind Investments.
func TestLimitedKeySettingsTaxRates(t *testing.T) {
	w, user, cookie, broker, _, _ := afterTaxFixture(t)
	totals, _, _ := w.limitedKey(user, cookie, []string{"personal:totals"})
	prefs, ok := totals.readMap("settings", nil)["preferences"].(obj)
	if !ok {
		t.Fatalf("settings has no preferences object")
	}
	for _, field := range []string{"long_term_tax_rate", "short_term_tax_rate"} {
		if _, ok := prefs[field]; ok {
			t.Errorf("settings leaks %s without Investments: %v", field, prefs[field])
		}
	}
	acctKey, _, _ := w.limitedKey(user, cookie, []string{"personal:accounts"})
	lacks(t, acctKey.read("account", obj{"account_id": broker.ID}), "tax_treatment")

	fullInv, _, _ := w.limitedKey(user, cookie, []string{"personal:totals", "personal:investments", "personal:accounts"})
	prefs = fullInv.readMap("settings", nil)["preferences"].(obj)
	for _, field := range []string{"long_term_tax_rate", "short_term_tax_rate"} {
		if _, ok := prefs[field]; !ok {
			t.Errorf("settings with Investments is missing %s: %v", field, prefs)
		}
	}
	contains(t, fullInv.read("account", obj{"account_id": broker.ID}), `"tax_treatment":"taxable"`)
}

// TestLimitedKeyAccountHidesHoldingsNotices covers the holdings details that
// ride on an account: a skipped-holding sync notice and the vesting reason
// naming units held. Without Investments neither may appear in accounts or
// account.
func TestLimitedKeyAccountHidesHoldingsNotices(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("account-notices")
	cookie := w.keySession(user)
	acct := w.account(user, "Broker", "investment")
	symbol := w.unique("VST")
	stock := add(w, model.Asset{Symbol: symbol, Kind: model.AssetKindEquity})
	add(w, model.Price{AssetID: stock.ID, QuoteAssetID: w.usd, AsOf: today().AddDate(0, 0, -2), Price: decimal.NewFromInt(50), Source: "test"})
	add(w, model.Position{UserID: user, AccountID: acct.ID, AssetID: stock.ID, Quantity: decimal.NewFromInt(10)})
	notice := service.HoldingNoticeLine(acct.ID, symbol, "Missing quantity", time.Time{})
	item := add(w, model.PlaidItem{UserID: user, PlaidItemID: w.unique("item"), AccessTokenEnc: []byte("fixture"),
		Status: "active", LastSyncStatus: "ok_with_errors", LastSyncError: &notice})
	w.ok(w.db.Model(acct).Update("plaid_item_id", item.PlaidItemID).Error)
	total := decimal.NewFromInt(10)
	vested, zero := decimal.NewFromInt(4), decimal.Zero
	add(w, model.HoldingVestingEvidence{UserID: user, AccountID: acct.ID, AssetID: stock.ID,
		AsOf: today().AddDate(0, 0, -2), Source: "plaid", State: model.VestingPartial,
		Quantity: &total, VestedQuantity: &vested, UnvestedQuantity: &zero, Reason: "Bank reports partial vesting"})
	stmtVested, stmtUnvested := decimal.NewFromInt(3), decimal.NewFromInt(2)
	add(w, model.HoldingVestingEvidence{UserID: user, AccountID: acct.ID, AssetID: stock.ID,
		AsOf: today().AddDate(0, 0, -1), Source: model.VestingSourceStatement, State: model.VestingComplete,
		Quantity: &total, VestedQuantity: &stmtVested, UnvestedQuantity: &stmtUnvested})

	full := w.connect(user)
	fullDetail := full.read("account", obj{"account_id": acct.ID})
	contains(t, fullDetail, `"holdings_notice"`, symbol, "Missing quantity", `"vesting_reason"`,
		"reports 3 vested and 2 unvested units for 10 units held")
	contains(t, full.read("accounts", nil), `"holdings_notice"`, symbol)

	acctOnly, _, _ := w.limitedKey(user, cookie, []string{"personal:accounts"})
	lacks(t, acctOnly.read("accounts", nil), "holdings_notice", "vesting_reason", "reports 3 vested", "Missing quantity")
	lacks(t, acctOnly.read("account", obj{"account_id": acct.ID}), "holdings_notice", "vesting_reason", "reports 3 vested", "Missing quantity")

	withInv, _, _ := w.limitedKey(user, cookie, []string{"personal:accounts", "personal:investments"})
	contains(t, withInv.read("accounts", nil), `"holdings_notice"`, symbol, "Missing quantity")
	contains(t, withInv.read("account", obj{"account_id": acct.ID}), `"holdings_notice"`, `"vesting_reason"`,
		"reports 3 vested and 2 unvested units for 10 units held")
}

// TestLimitedKeyImprovementsHideBudgets covers a merged-category suggestion:
// its budget moves and budget count stay behind Budgets.
func TestLimitedKeyImprovementsHideBudgets(t *testing.T) {
	w := newWorld(t, config.Config{})
	user := w.user("improvements")
	cookie := w.keySession(user)
	w.ok(w.db.Model(&model.User{}).Where("id = ?", user).Update("is_admin", true).Error)
	root := categoryID(t, w, "groceries")
	shopping := categoryID(t, w, "shopping")
	twin := add(w, model.Category{Name: "Groceries", Slug: w.unique("twin"), ParentID: &shopping})
	checking := w.account(user, "Checking", "checking")
	add(w, model.Transaction{UserID: user, AccountID: checking.ID, AssetID: w.usd, CategoryID: &root,
		Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString("-5"), TransactionDate: today()})
	add(w, model.Budget{UserID: &user, CategoryID: twin.ID, Amount: decimal.NewFromInt(100), Period: "monthly", IsActive: true})
	key := fmt.Sprintf("merge:%d:%d", min(root, twin.ID), max(root, twin.ID))
	add(w, model.SuggestionReview{UserID: user, Offered: []string{key}, Dismissed: map[string]int{},
		Overlaps: json.RawMessage(`[]`)})

	txOnly, _, _ := w.limitedKey(user, cookie, []string{"personal:transactions"})
	out := txOnly.read("improvements", nil)
	contains(t, out, "Same name in two places")
	lacks(t, out, `"budgets"`, `"budget_moves"`)

	withBudgets, _, _ := w.limitedKey(user, cookie, []string{"personal:transactions", "personal:budgets"})
	out = withBudgets.read("improvements", nil)
	contains(t, out, "Same name in two places", `"budgets":1`, `"budget_moves"`)
}
