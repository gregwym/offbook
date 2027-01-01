package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// guardKind is one category of data a book accumulates. A read must issue the
// same SQL whether the book has one or three of each, one kind at a time.
type guardKind string

const (
	guardAccounts     guardKind = "accounts"
	guardHoldings     guardKind = "priced holdings"
	guardTransactions guardKind = "transactions"
	guardImports      guardKind = "waiting imports"
)

var guardKinds = []guardKind{guardAccounts, guardHoldings, guardTransactions, guardImports}

// guardExtra adds n more rows of kind to a shelf without touching the other
// three kinds. The base shelf has one of each (one priced holding, one waiting
// import, one account of each kind and one ledger of entries), so n=2 makes
// the 1 vs 3 comparison.
func guardExtra(t *testing.T, s *shelf, kind guardKind, n int) {
	t.Helper()
	switch kind {
	case guardAccounts:
		for i := range n {
			acc := s.account(fmt.Sprintf("extra-%d", i), fmt.Sprintf("Extra account %d", i), "checking", false)
			s.share(acc, model.VisibilityFullRead)
		}
	case guardHoldings:
		for i := range n {
			guardAddHolding(t, s, i, "usd")
		}
	case guardTransactions:
		var checking model.Account
		s.ok(s.db.First(&checking, s.id("checking")).Error)
		for i := range n {
			s.flow(&checking, fmt.Sprintf("Extra flow %d", i), "-3", 1, "food")
		}
	case guardImports:
		var checking model.Account
		s.ok(s.db.First(&checking, s.id("checking")).Error)
		for range n {
			s.statement("", &checking)
		}
	}
}

// newGuardShelf is newShelf with the shared catalogues it adds to the test
// database removed again when the test ends, so other tests keep seeing only
// the categories, rates and assets they seeded.
func newGuardShelf(t *testing.T, rec *testutil.SQLRecorder) *shelf {
	t.Helper()
	// Plaid is a local server that reports the bank records the shelf holds.
	var s *shelf
	bank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.guardBank(w, r) }))
	t.Cleanup(bank.Close)
	tokenKey := make([]byte, 32)
	s = newShelfWithConfig(t, config.Config{
		SessionSecret: "hidden-account-test", FrontendURL: "http://localhost",
		PlaidClientID: "guard-client", PlaidSecret: "guard-secret",
		PlaidEnv: bank.URL, PlaidTokenKey: tokenKey,
	}, rec)
	t.Cleanup(func() {
		for _, name := range []string{"animals", "pets"} {
			if id, ok := s.ids[name].(int64); ok {
				s.db.Unscoped().Where("id = ?", id).Delete(&model.Category{})
			}
		}
	})

	// A local provider lets GET /ai/connections/:id/models succeed without
	// reaching the network.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"guard-model"}]}`))
	}))
	t.Cleanup(upstream.Close)
	created := s.do(s.owner, "POST", "/ai/connections", fmt.Sprintf(
		`{"name":"Guard provider","protocol":"openai","endpoint":%q,"api_key":"guard-key"}`, upstream.URL+"/v1"))
	if created.Code != http.StatusCreated {
		s.Fatalf("create guard AI connection: %d %s", created.Code, created.Body)
	}
	var aiConn struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	s.ok(json.Unmarshal(created.Body.Bytes(), &aiConn))
	s.ids["aiconn"] = aiConn.Data.ID
	t.Cleanup(func() { s.db.Unscoped().Where("id = ?", aiConn.Data.ID).Delete(&model.AIConnection{}) })

	// Bank state for /plaid/items, its errors and relink review, and the
	// sync.* views.
	var item model.PlaidItem
	s.ok(s.db.Where("user_id = ? AND plaid_item_id = ?", s.owner.ID, s.ids["connection"]).First(&item).Error)
	box, err := crypto.NewSecretBox(tokenKey)
	s.ok(err)
	token, err := box.Encrypt([]byte("guard-token"))
	s.ok(err)
	s.ok(s.db.Model(&item).Updates(map[string]any{"access_token_enc": token, "investment_transactions_enabled": true}).Error)
	broker := s.account("broker", "Linked portfolio", "investment", true)
	s.open(broker, "500", 4)
	guardAddBankRow(s, "broker", "investment", 0)
	guardAddBankRow(s, "checking", "bank", 0)
	s.ids["bankrow"] = guardBankRowID(s, "checking", 0)
	syncErr := put(s, "", model.PlaidSyncError{
		UserID: s.owner.ID, PlaidItemID: item.ID, RawPayload: json.RawMessage(`{}`),
		ErrorCode: model.PlaidSyncErrorCodeValidation, ErrorMessage: "guard sample", OccurredAt: time.Now().UTC(),
	})
	t.Cleanup(func() { s.db.Unscoped().Where("id = ?", syncErr.ID).Delete(&model.PlaidSyncError{}) })
	externalID := fmt.Sprintf("guard-unresolved-%d", s.owner.ID)
	s.ok(s.db.Exec(`INSERT INTO plaid_account_links
		(user_id, plaid_item_id, external_id, institution, name, account_type, currency)
		VALUES (?, ?, ?, 'sample', 'Old checking', 'checking', 'USD')`,
		s.owner.ID, item.ID, externalID).Error)
	t.Cleanup(func() {
		s.db.Unscoped().Exec(`DELETE FROM plaid_account_links WHERE user_id = ? AND external_id = ?`, s.owner.ID, externalID)
	})

	// A household budget and goal, so the household pass of budgets.limits and
	// savings_goals.contributions is a real request too.
	var householdBudget model.Budget
	s.ok(s.db.Where("household_id = ?", s.id("home")).First(&householdBudget).Error)
	s.ids["householdbudget"] = householdBudget.ID
	householdGoal := put(s, "householdgoal", model.SavingsGoal{HouseholdID: new(s.id("home")), Name: "Household trip", TargetAmount: decimal.NewFromInt(1200)})
	t.Cleanup(func() { s.db.Unscoped().Where("id = ?", householdGoal.ID).Delete(&model.SavingsGoal{}) })

	// A loan account, so both loan reads succeed on a real book.
	loan := s.account("loan", "Mortgage", "loan", false)
	s.open(loan, "-100000", 12)

	// A change receipt with one changed transaction, for MCP records, receipt
	// and receipts and GET /changes/runs.
	receipt := put(s, "receipt", model.ChangeReceipt{
		UserID: s.owner.ID, Origin: model.OriginBulkEdit,
		OperationHash: bytes.Repeat([]byte{3}, 32), RequestDigest: bytes.Repeat([]byte{4}, 32),
	})
	s.ok(s.db.Exec(`INSERT INTO record_changes (receipt_id, table_name, row_id, owner_id, after)
		VALUES (?, 'transactions', ?, ?, '{"id":0}'::jsonb)`, receipt.ID, s.id("pay"), s.owner.ID).Error)
	t.Cleanup(func() {
		s.db.Exec(`DELETE FROM record_changes WHERE receipt_id = ?`, receipt.ID)
		s.db.Unscoped().Where("id = ?", receipt.ID).Delete(&model.ChangeReceipt{})
	})
	return s
}

// guardBank answers as Plaid for the shelf's connection: one row for each bank
// record saved for the requested account.
func (s *shelf) guardBank(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Options struct {
			Accounts []string `json:"account_ids"`
		} `json:"options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		s.Errorf("%s: %v", r.URL.Path, err)
	}
	reply := map[string]any{"request_id": "guard", "item": map[string]any{
		"item_id": s.ids["connection"], "billed_products": []string{"transactions", "investments"}}}
	if len(in.Options.Accounts) == 1 {
		account := in.Options.Accounts[0]
		var keys []string
		if err := s.db.Model(&model.SourceRecord{}).Joins("JOIN accounts a ON a.id = source_records.account_id").
			Where("a.user_id = ? AND a.plaid_account_id = ?", s.owner.ID, account).Order("source_records.id").Pluck("source_key", &keys).Error; err != nil {
			s.Error(err)
		}
		bankRows, trades, holdings := []any{}, []any{}, []any{}
		for _, key := range keys {
			bankRows = append(bankRows, map[string]any{"transaction_id": key, "account_id": account, "name": "Guard", "amount": 3, "date": "2026-01-01", "pending": false})
			trades = append(trades, map[string]any{"investment_transaction_id": key, "account_id": account, "date": "2026-01-01", "amount": 3, "type": "cash"})
			holdings = append(holdings, map[string]any{"account_id": account, "security_id": key, "quantity": 1, "institution_value": 1})
		}
		reply["transactions"], reply["total_transactions"] = bankRows, len(keys)
		reply["investment_transactions"], reply["total_investment_transactions"] = trades, len(keys)
		reply["holdings"], reply["securities"] = holdings, []any{}
		reply["accounts"] = []any{map[string]any{"account_id": account, "balances": map[string]any{"current": 0}}}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(reply); err != nil {
		s.Error(err)
	}
}

func guardBankRowID(s *shelf, account string, i int) string {
	return fmt.Sprintf("guard-%s-%d-%d", account, s.owner.ID, i)
}

// guardAddBankRow books one more entry that the bank connection reports.
func guardAddBankRow(s *shelf, account, product string, i int) {
	s.Helper()
	var a model.Account
	s.ok(s.db.First(&a, s.id(account)).Error)
	var item model.PlaidItem
	s.ok(s.db.Where("user_id = ? AND plaid_item_id = ?", s.owner.ID, s.ids["connection"]).First(&item).Error)
	event := map[string]string{"bank": "added", "investment": "investment"}[product]
	record := testutil.SeedBankRecord(s, s.db, s.flow(&a, fmt.Sprintf("Bank row %d", i), "-3", 1, "food"), guardBankRowID(s, account, i))
	s.ok(s.db.Model(record).Updates(map[string]any{"product": product, "event": event,
		"plaid_item_id": item.ID, "provider_account_id": *a.PlaidAccountID}).Error)
}

// guardAddHolding adds one priced holding to the portfolio. quote says which
// price it has: "usd" (direct), "unpriced" (no price at all, old data) or
// "foreign" (quoted only in EUR, so its USD value takes two prices).
func guardAddHolding(t *testing.T, s *shelf, i int, quote string) {
	t.Helper()
	usd := s.id("usd")
	symbol := fmt.Sprintf("Q%d%d", s.owner.ID, i)
	quoteAsset := usd
	if quote == "foreign" {
		quoteAsset = testutil.LookupAssetID(t, s.db, "EUR", "fiat")
	}
	asset := put(s, "", model.Asset{Symbol: symbol, Kind: model.AssetKindEquity, DisplayName: &symbol, Precision: 8, QuoteCurrencyAssetID: &quoteAsset})
	source := fmt.Sprintf("guard-%d", s.owner.ID)
	if quote != "unpriced" {
		for m := range 14 {
			put(s, "", model.Price{AssetID: asset.ID, QuoteAssetID: quoteAsset, AsOf: monthsAgo(m), Price: decimal.NewFromInt(int64(30 - m)), Source: source})
		}
	}
	if quote == "foreign" {
		for m := range 14 {
			put(s, "", model.Price{AssetID: quoteAsset, QuoteAssetID: usd, AsOf: monthsAgo(m), Price: decimal.RequireFromString("1.10"), Source: source})
		}
	}
	var portfolio model.Account
	s.ok(s.db.First(&portfolio, s.id("portfolio")).Error)
	s.trade(&portfolio, asset.ID, 1)
	t.Cleanup(func() {
		var txIDs []int64
		s.db.Model(&model.Transaction{}).Where("user_id = ? AND asset_id = ?", s.owner.ID, asset.ID).Pluck("id", &txIDs)
		if len(txIDs) > 0 {
			s.db.Unscoped().Where("user_id = ? AND (id IN ? OR transfer_pair_id IN ?)", s.owner.ID, txIDs, txIDs).Delete(&model.Transaction{})
		}
		s.db.Unscoped().Where("asset_id = ? OR quote_asset_id = ?", asset.ID, asset.ID).Delete(&model.Price{})
		s.db.Unscoped().Where("asset_id = ?", asset.ID).Delete(&model.Position{})
		s.db.Unscoped().Where("id = ?", asset.ID).Delete(&model.Asset{})
		if quote == "foreign" {
			s.db.Unscoped().Where("asset_id = ? AND quote_asset_id = ? AND source = ?", quoteAsset, usd, source).Delete(&model.Price{})
		}
	})
}

// guardExtraMembers adds people to the owner's household without adding any
// accounts or data of their own.
func guardExtraMembers(t *testing.T, s *shelf, n int) {
	t.Helper()
	var membership model.HouseholdMember
	s.ok(s.db.Where("user_id = ?", s.owner.ID).First(&membership).Error)
	hash, err := testutil.PasswordHash(shelfPassword)
	s.ok(err)
	usd := s.id("usd")
	for i := range n {
		u := put(s, "", model.User{Email: fmt.Sprintf("extra%d-%d-%d@example.test", s.owner.ID, i, time.Now().UnixNano()),
			PasswordHash: hash, PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal})
		put(s, "", model.HouseholdMember{HouseholdID: membership.HouseholdID, UserID: u.ID, Role: model.RoleContributor, JoinedAt: monthsAgo(2)})
		id := u.ID
		t.Cleanup(func() {
			s.db.Unscoped().Where("user_id = ?", id).Delete(&model.HouseholdMember{})
			s.db.Unscoped().Where("id = ?", id).Delete(&model.User{})
		})
	}
}

// guardVariant is one way to add rows while comparing the same reads. The
// first four are the four data kinds; the rest cover old data, what the bank
// reports live and other household members.
type guardVariant struct {
	name          string
	householdOnly bool
	add           func(t *testing.T, s *shelf)
}

func guardVariants() []guardVariant {
	var out []guardVariant
	for _, kind := range guardKinds {
		kind := kind
		out = append(out, guardVariant{name: string(kind), add: func(t *testing.T, s *shelf) {
			guardExtra(t, s, kind, 2)
		}})
	}
	return append(out,
		guardVariant{name: "priced holdings with an unpriced third", add: func(t *testing.T, s *shelf) {
			guardAddHolding(t, s, 0, "usd")
			guardAddHolding(t, s, 1, "unpriced")
		}},
		guardVariant{name: "priced holdings with a foreign-quote-only third", add: func(t *testing.T, s *shelf) {
			guardAddHolding(t, s, 0, "usd")
			guardAddHolding(t, s, 1, "foreign")
		}},
		guardVariant{name: "rows the bank reports", add: func(_ *testing.T, s *shelf) {
			for i := range 2 {
				guardAddBankRow(s, "checking", "bank", i+1)
				guardAddBankRow(s, "broker", "investment", i+1)
			}
		}},
		guardVariant{name: "household members", householdOnly: true, add: func(t *testing.T, s *shelf) {
			guardExtraMembers(t, s, 2)
		}},
	)
}

// guardSample is one registered request of one read.
type guardSample struct {
	read string // registry entry, e.g. "GET /dashboard/summary" or "MCP reports.summary"
	ask  string // one of its request samples
	rest bool
	name string // the REST route or MCP view
	verb string // REST method
}

// guardMoreSamples gives the reads whose hidden-account rule is "except" a
// successful request for the guard. They live here instead of in restReads /
// mcpReads so the hidden-account tests keep only their own samples.
var guardMoreSamples = map[string][]string{
	"GET /plaid/items":                         {"/plaid/items"},
	"GET /plaid/items/:item_id/errors":         {"/plaid/items/{connection}/errors"},
	"GET /plaid/items/:item_id/relink":         {"/plaid/items/{connection}/relink"},
	"GET /categories/:id/usage":                {"/categories/{food}/usage"},
	"GET /changes/runs":                        {"/changes/runs"},
	"GET /ai/connections/:id/models":           {"/ai/connections/{aiconn}/models"},
	"GET /health":                              {"/health"},
	"GET /me/mcp-keys":                         {"/me/mcp-keys"},
	"GET /accounts/:id/loan":                   {"/accounts/{loan}/loan"},
	"GET /savings-goals/:id/contributions":     {"/savings-goals/{householdgoal}/contributions"},
	"GET /household/accounts/:id/transactions": {"/household/accounts/{checking}/transactions"},

	"MCP bank.current": {
		`{"account_id":{checking},"records":"bank_transactions","from":"{january}","to":"{lastmonth}"}`,
		`{"account_id":{checking},"records":"bank_transactions","plaid_transaction_id":"{bankrow}"}`,
		`{"account_id":{broker},"records":"investment_transactions","from":"{january}","to":"{lastmonth}"}`,
		`{"account_id":{broker},"records":"holdings"}`,
	},
	"MCP loan":                        {`{"account_id":{loan}}`},
	"MCP budgets.limits":              {`{"budget_id":{householdbudget}}`},
	"MCP savings_goals.contributions": {`{"goal_id":{householdgoal}}`},
	"MCP sync.connections":            {`{}`},
	"MCP sync.errors":                 {`{"item_id":"{connection}"}`},
	"MCP sync.account_links":          {`{"item_id":"{connection}"}`},
	"MCP category_usage":              {`{"category_id":{food}}`},
	"MCP records":                     {`{}`},
	"MCP record":                      {`{"table":"transactions","id":{pay}}`},
	"MCP receipts":                    {`{}`},
	"MCP receipt":                     {`{"receipt_id":{receipt}}`},
}

// guardNoSample names a registered read that cannot have a successful request
// sample, with the reason. GET /mcp is the transport endpoint itself: the
// server is stateless, so its GET returns 405 by protocol; the actual MCP
// reads are the views in mcpReads, each covered by its own sample.
var guardNoSample = map[string]string{
	"GET /mcp": "stateless MCP endpoint: GET returns 405 by protocol; its reads are the mcpReads views",
}

func guardSamples() []guardSample {
	var out []guardSample
	for _, kind := range slices.Sorted(maps.Keys(restReads)) {
		r := restReads[kind]
		verb, path, _ := strings.Cut(kind, " ")
		for _, ask := range slices.Concat(r.asks, r.fixed, guardMoreSamples[kind]) {
			out = append(out, guardSample{read: kind, ask: ask, rest: true, verb: verb, name: path})
		}
	}
	for _, view := range slices.Sorted(maps.Keys(mcpReads)) {
		r := mcpReads[view]
		for _, ask := range slices.Concat(r.asks, r.fixed, guardMoreSamples["MCP "+view]) {
			out = append(out, guardSample{read: "MCP " + view, ask: ask, name: view})
		}
	}
	return out
}

// mcpSharedViews returns the MCP views whose input accepts shared, read from
// the server's own view list. Only those can run a household pass.
func (s *shelf) mcpSharedViews() map[string]bool {
	s.Helper()
	text, isErr := s.view(s.owner, "", "")
	if isErr {
		s.Fatalf("list MCP views: %s", text)
	}
	var list struct {
		Data []struct {
			View  string            `json:"view"`
			Input map[string]string `json:"input"`
		} `json:"data"`
	}
	s.ok(json.Unmarshal([]byte(text), &list))
	out := map[string]bool{}
	for _, v := range list.Data {
		if _, ok := v.Input["shared"]; ok {
			out[v.View] = true
		}
	}
	return out
}

// guardScopeOverrides narrows a sample that only works in one book: a
// household report rejects group_by=merchant or the full transaction list, and
// the personal goal/budget sample is not visible in the household book (or the
// other way around).
var guardScopeOverrides = map[string][]bool{
	"GET /reports/summary\x00/reports/summary{year}&group_by=merchant":                     {false},
	"GET /savings-goals/:id/contributions\x00/savings-goals/{goal}/contributions":          {false},
	"GET /savings-goals/:id/contributions\x00/savings-goals/{householdgoal}/contributions": {true},
	"MCP budgets.limits\x00{\"budget_id\":{budget}}":                                       {false},
	"MCP budgets.limits\x00{\"budget_id\":{householdbudget}}":                              {true},
	"MCP savings_goals.contributions\x00{\"goal_id\":{goal}}":                              {false},
	"MCP savings_goals.contributions\x00{\"goal_id\":{householdgoal}}":                     {true},
}

// guardScopes is personal for every sample, and household for REST requests
// and for MCP views that accept shared, unless the sample names one book.
func guardScopes(sample guardSample, sharedMCP map[string]bool) []bool {
	if scopes, ok := guardScopeOverrides[sample.read+"\x00"+sample.ask]; ok {
		return scopes
	}
	if sample.rest || sharedMCP[sample.name] {
		return []bool{false, true}
	}
	return []bool{false}
}

// guardFill puts placeholders into a request for the counting shelf. Hidden
// accounts x* become an ID that does not exist, since the counting shelf has
// no hidden accounts.
func (s *shelf) guardFill(ask string) string {
	return placeholder.ReplaceAllStringFunc(ask, func(m string) string {
		name := strings.Trim(m, "{}")
		if strings.HasPrefix(name, "x") {
			return fmt.Sprint(unknown)
		}
		id, ok := s.ids[name]
		if !ok {
			s.Fatalf("%s: nothing is called %s", ask, name)
		}
		return fmt.Sprint(id)
	})
}

// runGuardSample issues the request as the owner in the personal book, or in
// the household book when household is true. It fails when the request itself
// fails, so a rejected sample cannot quietly pass with no SQL.
func (s *shelf) runGuardSample(sample guardSample, household bool) error {
	s.Helper()
	ask := s.guardFill(sample.ask)
	if sample.rest {
		path, body, _ := strings.Cut(ask, " ")
		if household {
			sep := "?"
			if strings.Contains(path, "?") {
				sep = "&"
			}
			path += sep + "scope=household"
		}
		res := s.do(s.owner, sample.verb, path, body)
		if res.Code < 200 || res.Code >= 300 {
			body := strings.TrimSpace(res.Body.String())
			if len(body) > 200 {
				body = body[:200]
			}
			return fmt.Errorf("HTTP %d: %s", res.Code, body)
		}
		return nil
	}
	input := ask
	if household {
		args := map[string]any{}
		s.ok(json.Unmarshal([]byte(input), &args))
		args["shared"] = true
		raw, err := json.Marshal(args)
		s.ok(err)
		input = string(raw)
	}
	text, isErr := s.view(s.owner, sample.name, input)
	if isErr {
		if len(text) > 200 {
			text = text[:200]
		}
		return fmt.Errorf("MCP error: %s", text)
	}
	return nil
}

func scopeName(household bool) string {
	if household {
		return "household"
	}
	return "personal"
}

// queryFailure describes a read whose query count grew, or "" when the two
// counts match. extra lists the queries the larger book issued that the
// smaller one did not.
func queryFailure(read string, kind guardKind, scope string, one, three []string) string {
	if len(one) == len(three) {
		return ""
	}
	fewer := map[string]int{}
	for _, q := range one {
		fewer[querySkeleton(q)]++
	}
	var extra []string
	for _, q := range three {
		key := querySkeleton(q)
		if fewer[key] > 0 {
			fewer[key]--
			continue
		}
		extra = append(extra, strings.Join(strings.Fields(q), " "))
	}
	if len(extra) == 0 {
		extra = []string{"(no query was added; the larger book issued fewer, so a query was saved instead)"}
	}
	return fmt.Sprintf("read %s grew with %s (%s scope): 1 item issued %d SQL statements, 3 items issued %d; extra query: %s",
		read, kind, scope, len(one), len(three), strings.Join(extra, " | "))
}

// querySkeleton erases literal values so the same statement on two books with
// different IDs has the same shape.
func querySkeleton(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	q = placeholderValue.ReplaceAllString(q, "?")
	q = numericPlaceholder.ReplaceAllString(q, "$?")
	q = stringLiteral.ReplaceAllString(q, "?")
	q = numberLiteral.ReplaceAllString(q, "?")
	return q
}

var (
	placeholderValue   = regexp.MustCompile(`\$\d+\$`)
	numericPlaceholder = regexp.MustCompile(`\$\d+`)
	stringLiteral      = regexp.MustCompile(`'(?:[^']|'')*'`)
	numberLiteral      = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
)

func TestQueryGuard_EveryReadHasASample(t *testing.T) {
	seen := map[string]int{}
	for _, sample := range guardSamples() {
		seen[sample.read]++
	}
	for _, kind := range slices.Sorted(maps.Keys(restReads)) {
		checkGuardSample(t, kind, seen, guardNoSample)
	}
	for _, view := range slices.Sorted(maps.Keys(mcpReads)) {
		checkGuardSample(t, "MCP "+view, seen, guardNoSample)
	}
	for read, reason := range guardNoSample {
		if _, ok := seen[read]; ok {
			t.Errorf("%s has samples, so remove it from guardNoSample", read)
		}
		if strings.TrimSpace(reason) == "" {
			t.Errorf("%s is in guardNoSample without a reason", read)
		}
		if strings.HasPrefix(read, "MCP ") {
			if _, ok := mcpReads[strings.TrimPrefix(read, "MCP ")]; !ok {
				t.Errorf("guardNoSample %s is not a registered MCP view", read)
			}
		} else if _, ok := restReads[read]; !ok {
			t.Errorf("guardNoSample %s is not a registered route", read)
		}
	}
}

func checkGuardSample(t *testing.T, read string, seen map[string]int, noSample map[string]string) {
	t.Helper()
	if seen[read] > 0 {
		return
	}
	if reason := strings.TrimSpace(noSample[read]); reason != "" {
		return
	}
	t.Errorf("read %s has no guard sample that succeeds: add one to guardMoreSamples or list why in guardNoSample", read)
}

func TestQueryGuard_QueryCountDoesNotGrowWithData(t *testing.T) {
	samples := guardSamples()
	baseRec := testutil.NewSQLRecorder()
	base := newGuardShelf(t, baseRec)
	sharedMCP := base.mcpSharedViews()
	type namedVariant struct {
		variant guardVariant
		rec     *testutil.SQLRecorder
		shelf   *shelf
	}
	variants := guardVariants()
	built := make([]namedVariant, 0, len(variants))
	for _, variant := range variants {
		rec := testutil.NewSQLRecorder()
		s := newGuardShelf(t, rec)
		variant.add(t, s)
		built = append(built, namedVariant{variant: variant, rec: rec, shelf: s})
	}

	type key struct {
		sample    int
		household bool
	}
	baseline := map[key][]string{}
	for i, sample := range samples {
		for _, household := range guardScopes(sample, sharedMCP) {
			baseRec.Reset()
			if err := base.runGuardSample(sample, household); err != nil {
				t.Fatalf("guard sample %s %s (%s scope) failed: %v", sample.read, sample.ask, scopeName(household), err)
			}
			baseline[key{i, household}] = baseRec.Statements()
		}
	}

	for _, b := range built {
		for i, sample := range samples {
			read := sample.read + " " + sample.ask
			for _, household := range guardScopes(sample, sharedMCP) {
				if b.variant.householdOnly && !household {
					continue
				}
				b.rec.Reset()
				if err := b.shelf.runGuardSample(sample, household); err != nil {
					t.Errorf("guard sample %s %s on %s (%s scope) failed: %v", sample.read, sample.ask, b.variant.name, scopeName(household), err)
					continue
				}
				got := b.rec.Statements()
				want := baseline[key{i, household}]
				kindLabel := guardKind(b.variant.name)
				if msg := queryFailure(read, kindLabel, scopeName(household), want, got); msg != "" {
					t.Error(msg)
				}
			}
		}
	}
}

// A deliberately looping read must be caught with the read's name, the data
// kind, both counts and the repeated query.
func TestQueryGuard_ReportsLoopingRead(t *testing.T) {
	baseRec := testutil.NewSQLRecorder()
	base := newGuardShelf(t, baseRec)
	threeRec := testutil.NewSQLRecorder()
	three := newGuardShelf(t, threeRec)
	guardExtra(t, three, guardHoldings, 2)

	loop := func(s *shelf) {
		var positions []int64
		s.ok(s.served.Raw(`SELECT id FROM positions WHERE account_id = ? AND deleted_at IS NULL ORDER BY id`, s.id("portfolio")).Scan(&positions).Error)
		for _, id := range positions {
			var n int
			s.ok(s.served.Raw(`SELECT count(*) FROM assets WHERE id = ?`, id).Scan(&n).Error)
		}
	}
	baseRec.Reset()
	loop(base)
	one := baseRec.Statements()
	threeRec.Reset()
	loop(three)
	many := threeRec.Statements()
	msg := queryFailure("synthetic looping read", guardHoldings, "personal", one, many)
	if msg == "" {
		t.Fatal("a read that queries once per holding was not caught")
	}
	for _, want := range []string{"synthetic looping read", "priced holdings", fmt.Sprintf("%d SQL statements", len(one)), fmt.Sprintf("%d;", len(many)), "SELECT count(*) FROM assets WHERE id"} {
		if !strings.Contains(msg, want) {
			t.Errorf("failure message does not mention %q: %s", want, msg)
		}
	}
}

// growingTables are the append-only ledgers and histories named in
// docs/db/schema.md that keep growing with use: entries and their splits,
// prices, bank originals and imported lines, import attempts, balance
// observations, loan and vesting histories, assistant messages, change
// receipts, price-name lookups, sync errors and sessions. Small reference,
// settings and one-row-per-account tables (categories, assets, user_settings,
// instance_config, holding_vesting_accounts) are not checked here.
var growingTables = map[string]bool{
	"transactions":                 true,
	"transaction_splits":           true,
	"prices":                       true,
	"source_records":               true,
	"ingestion_jobs":               true,
	"account_balance_observations": true,
	"balance_anchors":              true,
	"loan_payments":                true,
	"loan_terms":                   true,
	"holding_vesting_evidence":     true,
	"ai_messages":                  true,
	"change_receipts":              true,
	"record_changes":               true,
	"csv_display_names":            true,
	"csv_display_name_calls":       true,
	"plaid_sync_errors":            true,
	"sessions":                     true,
	"saved_reports":                true,
}

type planCheck struct {
	seqTables []string
	err       error
}

func isReadQuery(q string) bool {
	upper := strings.ToUpper(strings.TrimSpace(q))
	return strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "WITH")
}

// explainReadQuery runs EXPLAIN on a read inside the transaction whose
// enable_seqscan is already off. GENERIC_PLAN explains a statement with
// placeholders without needing their values. A Seq Scan under that setting
// means no index was usable, not that the table happens to be small.
func explainReadQuery(conn *pgconn.PgConn, query string) planCheck {
	query = placeholderDollar.ReplaceAllStringFunc(query, func(m string) string {
		return "$" + strings.Trim(m, "$")
	})
	results, err := conn.Exec(context.Background(), "EXPLAIN (FORMAT JSON, GENERIC_PLAN) "+query).ReadAll()
	if err != nil {
		return planCheck{err: err}
	}
	if len(results) == 0 {
		return planCheck{err: fmt.Errorf("EXPLAIN returned no result")}
	}
	if results[0].Err != nil {
		return planCheck{err: results[0].Err}
	}
	if len(results[0].Rows) == 0 || len(results[0].Rows[0]) == 0 {
		return planCheck{err: fmt.Errorf("EXPLAIN returned no plan")}
	}
	var plan any
	if err := json.Unmarshal(results[0].Rows[0][0], &plan); err != nil {
		return planCheck{err: err}
	}
	tables := map[string]bool{}
	collectSeqScans(plan, tables)
	out := make([]string, 0, len(tables))
	for table := range tables {
		out = append(out, table)
	}
	slices.Sort(out)
	return planCheck{seqTables: out}
}

func collectSeqScans(v any, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		if x["Node Type"] == "Seq Scan" {
			if rel, ok := x["Relation Name"].(string); ok {
				out[rel] = true
			}
		}
		for _, value := range x {
			collectSeqScans(value, out)
		}
	case []any:
		for _, value := range x {
			collectSeqScans(value, out)
		}
	}
}

var placeholderDollar = regexp.MustCompile(`\$\d+\$`)

// seqScanException is a read whose query needs an index this change does not
// add. The reason and the follow-up issue are listed in the registry and the
// PR; every other Seq Scan on a growing table fails.
type seqScanException struct {
	read     string
	table    string
	contains string
	reason   string
}

var seqScanExceptions = []seqScanException{
	{
		read: "MCP deleted.transactions", table: "transactions", contains: "deleted_at IS NOT NULL",
		reason: "transactions indexes are partial on deleted_at IS NULL or lack user_id; deleted entries need a new partial index on (user_id, deleted_at DESC, id DESC) WHERE deleted_at IS NOT NULL. Follow-up: #1302.",
	},
}

func allowedSeqScan(read, table, query string) string {
	base := read
	if i := strings.Index(base, " ("); i >= 0 {
		base = base[:i]
	}
	for _, e := range seqScanExceptions {
		if (e.read == "any" || e.read == base) && e.table == table && strings.Contains(query, e.contains) {
			return e.reason
		}
	}
	return ""
}

// seqScanFailure reports a read that EXPLAIN shows scanning a growing table,
// naming the read, the table and the query.
func seqScanFailure(read string, res planCheck, rawQuery string) string {
	query := strings.Join(strings.Fields(rawQuery), " ")
	if res.err != nil {
		return fmt.Sprintf("could not EXPLAIN read %s query %s: %v", read, query, res.err)
	}
	var out []string
	for _, table := range res.seqTables {
		if !growingTables[table] || allowedSeqScan(read, table, query) != "" {
			continue
		}
		out = append(out, fmt.Sprintf("read %s scans growing table %s with Seq Scan: %s", read, table, query))
	}
	return strings.Join(out, "\n")
}

func openExplainTransaction(t *testing.T) *pgconn.PgConn {
	t.Helper()
	cfg, err := pgconn.ParseConfig(testutil.TestDatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgconn.ConnectConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	run := func(q string) {
		if _, err := conn.Exec(context.Background(), q).ReadAll(); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	run("BEGIN")
	run("SET LOCAL enable_seqscan = off")
	t.Cleanup(func() { _, _ = conn.Exec(context.Background(), "ROLLBACK").ReadAll() })
	return conn
}

func TestQueryGuard_NoSeqScanOnGrowingTables(t *testing.T) {
	samples := guardSamples()
	rec := testutil.NewSQLRecorder()
	s := newGuardShelf(t, rec)
	sharedMCP := s.mcpSharedViews()
	conn := openExplainTransaction(t)

	type verdict struct {
		check planCheck
		sql   string
	}
	cache := map[string]verdict{}
	reported := map[string]bool{}
	for _, sample := range samples {
		for _, household := range guardScopes(sample, sharedMCP) {
			rec.Reset()
			if err := s.runGuardSample(sample, household); err != nil {
				t.Fatalf("guard sample %s %s (%s scope) failed: %v", sample.read, sample.ask, scopeName(household), err)
			}
			for _, q := range rec.Statements() {
				if !isReadQuery(q) {
					continue
				}
				key := querySkeleton(q)
				v, ok := cache[key]
				if !ok {
					v = verdict{check: explainReadQuery(conn, q), sql: q}
					cache[key] = v
				}
				read := sample.read + " (" + scopeName(household) + ")"
				msg := seqScanFailure(read, v.check, v.sql)
				if msg == "" {
					continue
				}
				dedupe := read + "|" + key + "|" + fmt.Sprint(v.check)
				if reported[dedupe] {
					continue
				}
				reported[dedupe] = true
				t.Error(msg)
			}
		}
	}
}

// A query with no usable index must be reported with the read, table and
// query.
func TestQueryGuard_ReportsUnindexedQuery(t *testing.T) {
	conn := openExplainTransaction(t)
	query := `SELECT * FROM "transactions" WHERE "transactions"."description" = 'synthetic-unindexed'`
	res := explainReadQuery(conn, query)
	msg := seqScanFailure("synthetic unindexed read", res, query)
	if msg == "" {
		t.Fatal("a query with no index was not caught")
	}
	for _, want := range []string{"synthetic unindexed read", "transactions", "Seq Scan", query} {
		if !strings.Contains(msg, want) {
			t.Errorf("failure message does not mention %q: %s", want, msg)
		}
	}
}
