package router_test

import (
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

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// A read says how a route or an MCP view treats a hidden account. Every one
// must have an entry, so a new one that shows accounts cannot forget to hide
// them.
type read struct {
	// asks are requests that see the accounts. Showing the account changes the
	// answer, and hiding it brings back the answer of a book without it.
	asks []string
	// fixed are requests that no account changes.
	fixed []string
	// names are requests for the hidden account or something in it. The answer
	// is the one for an ID that does not exist.
	names []string
	// except says why a hidden account may show here.
	except string
}

// In a request {name} stands for an ID of the book, and one that starts with
// x belongs to a hidden account.
var restReads = map[string]read{
	"GET /accounts":              {asks: []string{"/accounts", "/accounts?account_type=credit_card", "/accounts?is_active=true"}},
	"GET /accounts/:id":          {fixed: []string{"/accounts/{portfolio}"}, names: []string{"/accounts/{xcard}", "/accounts/{xportfolio}"}},
	"GET /accounts/:id/identity": {fixed: []string{"/accounts/{checking}/identity"}, names: []string{"/accounts/{xcard}/identity"}},
	"GET /accounts/:id/loan":     {names: []string{"/accounts/{xcard}/loan"}},
	"GET /accounts/:id/reconciliation": {asks: []string{"/accounts/{checking}/reconciliation"}, fixed: []string{"/accounts/{portfolio}/reconciliation"},
		names: []string{"/accounts/{xcard}/reconciliation", "/accounts/{xportfolio}/reconciliation"}},
	"GET /accounts/:id/shares": {fixed: []string{"/accounts/{checking}/shares"}, names: []string{"/accounts/{xcard}/shares"}},
	"GET /accounts/:id/source-records": {fixed: []string{"/accounts/{checking}/source-records?transaction_id={pay}"},
		names: []string{"/accounts/{xcard}/source-records?transaction_id={xspend}"}},
	"GET /accounts/:id/source-records/:record_id": {fixed: []string{"/accounts/{checking}/source-records/{record}"},
		names: []string{"/accounts/{xcard}/source-records/{xrecord}"}},
	"GET /accounts/:id/transactions/evidence": {fixed: []string{"/accounts/{portfolio}/transactions/evidence"}, names: []string{"/accounts/{xportfolio}/transactions/evidence"}},

	"GET /transactions": {
		asks: []string{"/transactions", "/transactions?search=cafe", "/transactions?tag=trip", "/transactions?unsettled=true", "/transactions?group_trades=true",
			"/transactions?spending=true", "/transactions?spending=true&merchant=Blue+Cafe", "/transactions?category_id={food}"},
		names: []string{"/transactions?account_id={xcard}", "/transactions?transaction_id={xspend}", "/transactions?account_id={xportfolio}&asset_id={fund}"},
	},
	"GET /transactions/tags": {asks: []string{"/transactions/tags"}},

	"GET /dashboard/summary":            {asks: []string{"/dashboard/summary", "/dashboard/summary?period=ytd", "/dashboard/summary?period=last_30d"}},
	"GET /dashboard/history":            {asks: []string{"/dashboard/history"}},
	"GET /dashboard/accounts":           {asks: []string{"/dashboard/accounts"}},
	"GET /dashboard/account-changes":    {asks: []string{"/dashboard/account-changes?from={lastmonth}"}},
	"GET /dashboard/allocation":         {asks: []string{"/dashboard/allocation"}},
	"GET /dashboard/cash-flow":          {asks: []string{"/dashboard/cash-flow{year}"}},
	"GET /dashboard/net-worth":          {asks: []string{"/dashboard/net-worth{year}"}},
	"GET /dashboard/principal-paid":     {fixed: []string{"/dashboard/principal-paid{year}"}},
	"GET /dashboard/recurring":          {asks: []string{"/dashboard/recurring"}},
	"GET /dashboard/spend-by-category":  {asks: []string{"/dashboard/spend-by-category{year}"}},
	"GET /dashboard/top-merchants":      {asks: []string{"/dashboard/top-merchants{year}"}},
	"GET /dashboard/portfolio":          {asks: []string{"/dashboard/portfolio{year}"}, names: []string{"/dashboard/portfolio{year}&account_id={xportfolio}"}},
	"GET /dashboard/portfolio/activity": {asks: []string{"/dashboard/portfolio/activity{year}"}, names: []string{"/dashboard/portfolio/activity{year}&account_id={xportfolio}"}},

	"GET /reports/summary":      {asks: []string{"/reports/summary{year}", "/reports/summary{year}&group_by=merchant"}, names: []string{"/reports/summary{year}&account_id={xcard}"}},
	"GET /reports/options":      {asks: []string{"/reports/options"}},
	"GET /reports/transactions": {asks: []string{"/reports/transactions{year}&direction=spending"}, names: []string{"/reports/transactions{year}&direction=spending&account_id={xcard}"}},

	"GET /budgets":                         {fixed: []string{"/budgets"}},
	"GET /budgets/spend":                   {asks: []string{"/budgets/spend"}},
	"GET /budgets/summary":                 {asks: []string{"/budgets/summary"}},
	"GET /savings-goals":                   {fixed: []string{"/savings-goals"}},
	"GET /savings-goals/:id/contributions": {fixed: []string{"/savings-goals/{goal}/contributions"}},
	"GET /categories":                      {fixed: []string{"/categories"}},
	"GET /categorization-rules":            {fixed: []string{"/categorization-rules"}},
	"POST /categorization-rules/preview":   {asks: []string{`/categorization-rules/preview {"pattern":"cafe","match_type":"contains","category_id":{food}}`}},

	"GET /organize":             {asks: []string{"/organize"}},
	"GET /organize/suggestions": {asks: []string{"/organize/suggestions"}},
	"GET /organize/run":         {asks: []string{"/organize/run"}},

	"GET /imports":     {fixed: []string{"/imports?account_id={checking}"}, names: []string{"/imports?account_id={xcard}"}},
	"GET /imports/:id": {fixed: []string{"/imports/{job}"}, names: []string{"/imports/{xjob}"}},

	"GET /household":                           {fixed: []string{"/household"}},
	"GET /household/account-shares":            {asks: []string{"/household/account-shares"}},
	"GET /household/accounts/:id/transactions": {names: []string{"/household/accounts/{xcard}/transactions", "/household/accounts/{xportfolio}/transactions"}},
	"GET /assets":                              {fixed: []string{"/assets"}},
	"GET /me":                                  {fixed: []string{"/me"}},
	"GET /me/scope":                            {fixed: []string{"/me/scope"}},
	"GET /me/settings":                         {fixed: []string{"/me/settings"}},
	"GET /me/saved-reports":                    {fixed: []string{"/me/saved-reports"}},
	"GET /server/settings":                     {fixed: []string{"/server/settings"}},
	"GET /ai/settings":                         {fixed: []string{"/ai/settings"}},
	"GET /setup/status":                        {fixed: []string{"/setup/status"}},
	"GET /plaid/items/:item_id/errors":         {except: "Settings shows the state of a connection, whose accounts may be hidden"},
	"GET /plaid/items/:item_id/relink":         {except: "Settings asks which accounts to follow again, and a hidden one stays the same account"},
	"GET /plaid/items":                         {except: "Settings shows the state of a connection, whose accounts may be hidden"},
	"GET /categories/:id/usage":                {except: "counts what deleting the category changes, on hidden accounts too"},
	"GET /changes/runs":                        {except: "the history of changes stays complete"},

	"GET /ai/connections/:id/models": {except: "asks an AI provider for its models"},
	"GET /health":                    {except: "has no user"},
	"GET /me/mcp-keys":               {except: "says when each key was last used"},
	"GET /mcp":                       {except: "is where the views below are read"},
}

// mcpReads are the views of the MCP read tool with their input.
var mcpReads = map[string]read{
	"accounts":       {asks: []string{`{}`, `{"account_type":"credit_card"}`, `{"is_active":true}`}},
	"account":        {fixed: []string{`{"account_id":{portfolio}}`}, names: []string{`{"account_id":{xcard}}`, `{"account_id":{xportfolio}}`}},
	"balance_at":     {fixed: []string{`{"account_id":{portfolio},"on":"{lastmonth}"}`}, names: []string{`{"account_id":{xportfolio},"on":"{lastmonth}"}`}},
	"positions":      {asks: []string{`{}`}, names: []string{`{"account_id":{xportfolio}}`}},
	"prices":         {fixed: []string{`{"asset_id":{fund},"from":"{january}"}`}},
	"loan":           {names: []string{`{"account_id":{xcard}}`}},
	"transactions":   {asks: []string{`{}`, `{"unsettled":true}`, `{"spending":true}`, `{"tag":"trip"}`}, names: []string{`{"account_id":{xcard}}`}},
	"transaction":    {fixed: []string{`{"transaction_id":{pay}}`}, names: []string{`{"transaction_id":{xspend}}`}},
	"tags":           {asks: []string{`{}`}},
	"reconciliation": {asks: []string{`{"account_id":{checking}}`}, names: []string{`{"account_id":{xcard}}`}},

	"categories":                  {fixed: []string{`{}`}},
	"rules":                       {fixed: []string{`{}`}},
	"suggestions":                 {asks: []string{`{}`}},
	"improvements":                {asks: []string{`{}`}},
	"budgets":                     {fixed: []string{`{}`, `{"shared":true}`}},
	"budgets.limits":              {fixed: []string{`{"budget_id":{budget}}`}},
	"budgets.spend":               {asks: []string{`{}`, `{"shared":true}`}},
	"budgets.month":               {asks: []string{`{}`, `{"shared":true}`}},
	"savings_goals":               {fixed: []string{`{}`, `{"shared":true}`}},
	"savings_goals.contributions": {fixed: []string{`{"goal_id":{goal}}`}},
	"assets":                      {fixed: []string{`{}`}},
	"settings":                    {fixed: []string{`{}`}},
	"advisor.threads":             {fixed: []string{`{}`}},
	"advisor.messages":            {fixed: []string{`{"thread_id":{thread}}`}},

	"reports.summary":            {asks: []string{`{}`, `{"shared":true}`}},
	"reports.accounts":           {asks: []string{`{}`, `{"shared":true}`}},
	"reports.allocation":         {asks: []string{`{}`, `{"shared":true}`}},
	"reports.net_worth":          {asks: []string{`{"months":12}`, `{"months":12,"shared":true}`}},
	"reports.cash_flow":          {asks: []string{`{"months":12}`, `{"months":12,"shared":true}`}},
	"reports.spending":           {asks: []string{`{"from":"{january}"}`, `{"from":"{january}","shared":true}`}},
	"reports.category_trend":     {asks: []string{`{"months":12}`, `{"months":12,"shared":true}`}},
	"reports.merchants":          {asks: []string{`{"from":"{january}"}`, `{"from":"{january}","shared":true}`}},
	"reports.recurring":          {asks: []string{`{}`, `{"shared":true}`}},
	"reports.trades":             {asks: []string{`{"from":"{january}"}`, `{"from":"{january}","shared":true}`}},
	"reports.portfolio":          {asks: []string{`{}`, `{"shared":true}`}, names: []string{`{"account_id":{xportfolio}}`}},
	"reports.portfolio_activity": {asks: []string{`{}`, `{"shared":true}`}, names: []string{`{"account_id":{xportfolio}}`}},

	"household":      {fixed: []string{`{}`}},
	"account_shares": {fixed: []string{`{"account_id":{checking}}`}, names: []string{`{"account_id":{xcard}}`}},

	"bank.current":   {names: []string{`{"account_id":{xcard},"records":"bank_transactions","from":"{january}","to":"{lastmonth}"}`}},
	"bank.originals": {fixed: []string{`{"account_id":{checking}}`}, names: []string{`{"account_id":{xcard}}`}},
	"bank.original":  {fixed: []string{`{"account_id":{checking},"source_id":{record}}`}, names: []string{`{"account_id":{xcard},"source_id":{xrecord}}`}},
	"imports":        {fixed: []string{`{"account_id":{checking}}`}, names: []string{`{"account_id":{xcard}}`}},
	"imports.jobs":   {fixed: []string{`{"account_id":{checking}}`}, names: []string{`{"account_id":{xcard}}`}},
	"imports.rows":   {fixed: []string{`{"account_id":{checking},"job_id":{job}}`}, names: []string{`{"account_id":{xcard},"job_id":{xjob}}`}},

	"deleted.accounts":     {fixed: []string{`{}`}},
	"deleted.transactions": {asks: []string{`{}`}, names: []string{`{"account_id":{xcard}}`}},

	"sync.connections":   {except: "the state of a connection, whose accounts may be hidden"},
	"sync.errors":        {except: "the state of a connection, whose accounts may be hidden"},
	"sync.account_links": {except: "which bank account each account follows, hidden or not"},
	"category_usage":     {except: "counts what deleting the category changes, on hidden accounts too"},
	"records":            {except: "names the tables, not what is in them"},
	"record":             {except: "what the change tool can edit or show again"},
	"receipts":           {except: "the history of changes stays complete"},
	"receipt":            {except: "the history of changes stays complete"},
}

// shelf is one Offbook with a household, whose owner has a book of accounts.
type shelf struct {
	*testing.T
	db     *gorm.DB
	served *gorm.DB
	api    http.Handler
	server *httptest.Server
	owner  *model.User
	member *model.User
	ids    map[string]any
	cookie map[int64]*http.Cookie
	mcp    map[int64]*mcp.ClientSession
}

const shelfPassword = "synthetic-hidden-account-password"

func (s *shelf) ok(err error) {
	s.Helper()
	if err != nil {
		s.Fatal(err)
	}
}

func put[T any](s *shelf, name string, row T) *T {
	s.Helper()
	s.ok(s.db.Create(&row).Error)
	if name != "" {
		data, err := json.Marshal(row)
		s.ok(err)
		var saved struct{ ID int64 }
		s.ok(json.Unmarshal(data, &saved))
		s.ids[name] = saved.ID
	}
	return &row
}

func monthsAgo(n int) time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month()-time.Month(n), 1, 0, 0, 0, 0, time.UTC)
}

func newShelf(t *testing.T, rec ...*testutil.SQLRecorder) *shelf {
	t.Helper()
	return newShelfWithConfig(t, config.Config{SessionSecret: "hidden-account-test", FrontendURL: "http://localhost"}, rec...)
}

func newShelfWithConfig(t *testing.T, cfg config.Config, rec ...*testutil.SQLRecorder) *shelf {
	t.Helper()
	s := &shelf{T: t, db: openTestDB(t), cookie: map[int64]*http.Cookie{}, mcp: map[int64]*mcp.ClientSession{}}
	s.served = s.db
	if len(rec) > 0 && rec[0] != nil {
		s.served = s.db.Session(&gorm.Session{Logger: rec[0]})
	}
	s.api = router.New(cfg, s.served)
	s.server = httptest.NewServer(s.api)
	t.Cleanup(s.server.Close)

	// Setting up a server writes this row before anybody can sign in.
	s.ok(s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.InstanceConfig{ID: 1, SignupMode: model.SignupModeInviteOnly}).Error)

	usd := testutil.LookupUSDAssetID(t, s.db)
	year := time.Now().UTC().AddDate(-1, 0, 0).Format(time.DateOnly)
	s.ids = map[string]any{"usd": usd, "january": year, "lastmonth": monthsAgo(1).Format(time.DateOnly),
		"year": "?from=" + year + "&to=" + time.Now().UTC().Format(time.DateOnly) + "&interval=month"}
	for name, slug := range map[string]string{"food": "groceries", "shopping": "shopping", "transfer": "transfer", "income": "income"} {
		var id int64
		s.ok(s.db.Raw("SELECT id FROM categories WHERE slug = ? AND deleted_at IS NULL", slug).Scan(&id).Error)
		if id == 0 {
			t.Fatalf("no category %s", slug)
		}
		s.ids[name] = id
	}
	unique := fmt.Sprintf("%d", time.Now().UnixNano())
	put(s, "animals", model.Category{Name: "Pets " + unique, Slug: "a" + unique, ParentID: new(s.id("food"))})
	put(s, "pets", model.Category{Name: "Pets " + unique, Slug: "b" + unique, ParentID: new(s.id("shopping"))})
	fund := put(s, "fund", model.Asset{Symbol: "F" + unique, Kind: model.AssetKindEquity, DisplayName: new("Sample fund")})
	put(s, "gold", model.Asset{Symbol: "G" + unique, Kind: model.AssetKindEquity, DisplayName: new("Sample gold")})
	for n := range 14 {
		for _, asset := range []string{"fund", "gold"} {
			put(s, "", model.Price{AssetID: s.id(asset), QuoteAssetID: usd, AsOf: monthsAgo(n), Price: decimal.NewFromInt(int64(20 - n)), Source: "manual"})
		}
	}
	hash, err := testutil.PasswordHash(shelfPassword)
	s.ok(err)
	user := func(name string) *model.User {
		return put(s, name, model.User{Email: name + unique + "@example.test", PasswordHash: hash, PrimaryCurrencyAssetID: usd,
			LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal})
	}
	s.owner, s.member = user("owner"), user("member")
	s.ok(s.db.Model(s.owner).Update("is_admin", true).Error) // and may change the shared categories
	for _, u := range []*model.User{s.owner, s.member} {
		s.cookie[u.ID] = s.do(nil, "POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, u.Email, shelfPassword)).Result().Cookies()[0]
		key, _, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(s.db), cfg.SessionSecret).Create(t.Context(), u.ID, "", new(true), nil)
		s.ok(err)
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: s.server.URL + "/api/v1" + mcpserver.Path, HTTPClient: &http.Client{Transport: bearer(key)}, MaxRetries: -1,
		}, nil)
		s.ok(err)
		t.Cleanup(func() { _ = session.Close() })
		s.mcp[u.ID] = session
	}

	home := put(s, "home", model.Household{Name: "Home"})
	put(s, "", model.HouseholdMember{HouseholdID: home.ID, UserID: s.owner.ID, Role: model.RoleOwner, JoinedAt: monthsAgo(3)})
	put(s, "", model.HouseholdMember{HouseholdID: home.ID, UserID: s.member.ID, Role: model.RoleContributor, JoinedAt: monthsAgo(3)})
	put(s, "item", model.PlaidItem{UserID: s.owner.ID, PlaidItemID: "item-" + unique, AccessTokenEnc: []byte("x"), Status: "active",
		LastSyncStatus: "ok", InstitutionName: new("Sample bank")})
	s.ids["connection"] = "item-" + unique
	// The scheduler of another test must not try to sync it.
	t.Cleanup(func() { s.db.Exec("DELETE FROM plaid_items WHERE user_id = ?", s.owner.ID) })

	// The accounts that stay.
	checking := s.account("checking", "Checking", "checking", true)
	s.open(checking, "1000", 6)
	s.ids["pay"] = s.flow(checking, "Payroll", "2500", 1, "income").ID
	s.ids["record"] = testutil.SeedBankRecord(t, s.db, s.flow(checking, "Corner Cafe", "-12", 1, "food", "trip"), "pay-"+unique).ID
	s.flow(checking, "Mystery shop", "-31", 1, "")
	s.flow(checking, "Card payment", "-300", 1, "transfer") // to the card that addAccounts adds
	s.report(checking, usd, "3400")
	s.statement("job", checking)
	portfolio := s.account("portfolio", "Portfolio", "investment", false)
	s.open(portfolio, "500", 4)
	s.trade(portfolio, fund.ID, 3)
	s.share(checking, model.VisibilityFullRead)
	s.share(portfolio, model.VisibilityReportsOnly)

	put(s, "budget", model.Budget{UserID: &s.owner.ID, CategoryID: s.id("food"), Period: "monthly", Amount: decimal.NewFromInt(100), IsActive: true})
	put(s, "", model.Budget{HouseholdID: &home.ID, CategoryID: s.id("food"), Period: "monthly", Amount: decimal.NewFromInt(200), IsActive: true})
	put(s, "goal", model.SavingsGoal{UserID: &s.owner.ID, Name: "Trip", TargetAmount: decimal.NewFromInt(900)})
	// What Organize offered: one category twice, and one tag in two spellings.
	s.flow(checking, "Vet", "-21", 2, "animals", "trips")
	s.flow(checking, "Groomer", "-22", 2, "animals", "trip")
	s.flow(checking, "Pet shop", "-23", 2, "pets")
	put(s, "", model.SuggestionReview{UserID: s.owner.ID, Offered: []string{"merge_tag:trips", fmt.Sprintf("merge:%d:%d", s.id("animals"), s.id("pets"))},
		Dismissed: map[string]int{}, Overlaps: json.RawMessage("[]")})
	put(s, "", model.ClassificationRun{UserID: s.owner.ID, Trigger: model.ClassifyOwner, State: model.RunPaused, Total: 9, Remaining: 4, Failed: 2})
	put(s, "thread", model.AIThread{UserID: s.owner.ID, Title: new("Saved")})
	put(s, "", model.CategorizationRule{UserID: s.owner.ID, Pattern: "corner", MatchType: "contains", CategoryID: new(s.id("food")), IsActive: true})
	return s
}

func (s *shelf) id(name string) int64 { return s.ids[name].(int64) }

func (s *shelf) account(name, title, kind string, linked bool) *model.Account {
	s.Helper()
	row := model.Account{UserID: s.owner.ID, Name: title, InstitutionSlug: "sample", AccountType: kind, PrimaryQuoteAssetID: s.id("usd"), IsActive: true}
	if linked {
		row.PlaidItemID, row.PlaidAccountID = new(s.ids["connection"].(string)), new(name+"-"+s.ids["connection"].(string))
	}
	return put(s, name, row)
}

func (s *shelf) entry(a *model.Account, asset int64, kind, name, amount string, on time.Time) *model.Transaction {
	return &model.Transaction{UserID: s.owner.ID, AccountID: a.ID, AssetID: asset, Kind: kind, Source: "manual", TransactionDate: on,
		Amount: decimal.RequireFromString(amount), MerchantName: &name, Description: &name}
}

func (s *shelf) open(a *model.Account, amount string, months int) {
	s.Helper()
	row := s.entry(a, s.id("usd"), model.KindOpeningBalance, "Opening", amount, monthsAgo(months))
	row.Source = "system"
	s.ok(s.db.Create(row).Error)
}

// flow is money in or out on the first day of a month, or without a category
// when none is named.
func (s *shelf) flow(a *model.Account, name, amount string, months int, category string, tags ...string) *model.Transaction {
	s.Helper()
	row := s.entry(a, s.id("usd"), model.KindFlow, name, amount, monthsAgo(months))
	row.Tags = tags
	if category != "" {
		row.CategoryID, row.CategorizationMethod = new(s.id(category)), new("manual")
	}
	s.ok(s.db.Create(row).Error)
	s.rebuild(a)
	return row
}

func (s *shelf) trade(a *model.Account, asset int64, months int) {
	s.Helper()
	bought := s.entry(a, asset, model.KindTradeLeg, "Buy", "4", monthsAgo(months))
	s.ok(repository.NewTransactionRepository(s.db).CreateTradePair(s.Context(), bought,
		s.entry(a, s.id("usd"), model.KindTradeLeg, "Buy", "-40", monthsAgo(months))))
	s.rebuild(a)
}

func (s *shelf) rebuild(a *model.Account) {
	s.Helper()
	s.ok(s.db.Exec("DELETE FROM positions WHERE account_id = ?", a.ID).Error)
	s.ok(s.db.Exec(`INSERT INTO positions (user_id, account_id, asset_id, quantity) SELECT user_id, account_id, asset_id, sum(amount)
		FROM transactions WHERE account_id = ? AND deleted_at IS NULL GROUP BY 1, 2, 3`, a.ID).Error)
}

// report is a balance the bank gave, which need not agree with the ledger.
func (s *shelf) report(a *model.Account, asset int64, amount string) {
	s.Helper()
	put(s, "", model.AccountBalanceObservation{UserID: s.owner.ID, AccountID: a.ID, AssetID: asset,
		ObservedQuantity: decimal.RequireFromString(amount), AsOf: time.Now().UTC(), Source: "plaid"})
}

func (s *shelf) share(a *model.Account, visibility string) {
	s.Helper()
	put(s, "", model.AccountShare{AccountID: a.ID, HouseholdID: s.id("home"), Visibility: visibility})
}

// statement is an import that waits for its preview to be confirmed.
func (s *shelf) statement(name string, a *model.Account) {
	s.Helper()
	put(s, name, model.IngestionJob{UserID: s.owner.ID, AccountID: &a.ID, Source: "pdf", Status: "extracted", FileName: new("statement.pdf"),
		Extraction: json.RawMessage(`{"source":"pdf","rows":[{"line":1,"date":"2026-05-15T00:00:00Z","amount":"-4.50","description":"Coffee"}]}`)})
}

// addAccounts gives the owner the two accounts that the test hides: a card on
// the same connection as Checking, and a portfolio with older history.
func (s *shelf) addAccounts() {
	s.Helper()
	card := s.account("xcard", "Second card", "credit_card", true)
	s.open(card, "-200", 9)
	for n := range 4 {
		s.flow(card, "Blue Cafe", "-45", n, "food", "trip", "trips")
	}
	spend := s.flow(card, "Odd Cafe", "-7", 0, "food")
	s.ids["xspend"] = spend.ID
	s.ids["xrecord"] = testutil.SeedBankRecord(s, s.db, spend, "spend-"+s.ids["connection"].(string)).ID
	s.flow(card, "Unknown stall", "-19", 0, "")
	s.flow(card, "Unknown kiosk", "-18", 0, "")
	s.flow(card, "Mystery shop", "-9", 0, "shopping") // which suggests a category for the one in Checking
	s.flow(card, "Second vet", "-25", 0, "pets")
	s.flow(card, "Card payment", "300", 1, "transfer") // the other side of the one in Checking
	s.ok(s.db.Delete(s.flow(card, "Gone", "-3", 0, "")).Error)
	s.rebuild(card)
	s.report(card, s.id("usd"), "-150")
	s.statement("xjob", card)
	portfolio := s.account("xportfolio", "Second portfolio", "investment", false)
	s.open(portfolio, "800", 11)
	s.trade(portfolio, s.id("fund"), 10)
	s.trade(portfolio, s.id("gold"), 2)
	s.share(card, model.VisibilityFullRead)
	s.share(portfolio, model.VisibilityFullRead)
}

func (s *shelf) do(as *model.User, method, path, body string) *httptest.ResponseRecorder {
	s.Helper()
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if as != nil {
		req.AddCookie(s.cookie[as.ID])
	}
	res := httptest.NewRecorder()
	s.api.ServeHTTP(res, req)
	return res
}

func (s *shelf) hide(name string, hidden bool) {
	s.Helper()
	res := s.do(s.owner, "PATCH", fmt.Sprintf("/accounts/%d", s.id(name)), fmt.Sprintf(`{"is_active":%t}`, !hidden))
	if res.Code != http.StatusOK {
		s.Fatalf("hide %s: %d %s", name, res.Code, res.Body)
	}
}

var placeholder = regexp.MustCompile(`\{([a-z]+)\}`)

// unknown is an ID that nothing has.
const unknown = 987654321

// fill puts IDs into a request. With missing, an ID of a hidden account
// becomes one that does not exist.
func (s *shelf) fill(ask string, missing bool) string {
	return placeholder.ReplaceAllStringFunc(ask, func(m string) string {
		name := strings.Trim(m, "{}")
		if missing && strings.HasPrefix(name, "x") {
			return fmt.Sprint(unknown)
		}
		id, ok := s.ids[name]
		if !ok {
			s.Fatalf("%s: nothing is called %s", ask, name)
		}
		return fmt.Sprint(id)
	})
}

// answer is what everybody who can ask gets: the owner about the own book and
// the household's, and another member about the household's.
func (s *shelf) answer(kind, ask string, missing bool) string {
	s.Helper()
	ask = s.fill(ask, missing)
	var out strings.Builder
	if method, _, rest := strings.Cut(kind, " "); rest {
		path, body, _ := strings.Cut(ask, " ")
		join := "?"
		if strings.Contains(path, "?") {
			join = "&"
		}
		for _, r := range []*httptest.ResponseRecorder{
			s.do(s.owner, method, path, body), s.do(s.owner, method, path+join+"scope=household", body), s.do(s.member, method, path+join+"scope=household", body),
		} {
			fmt.Fprintln(&out, r.Code, readAt.ReplaceAllString(r.Body.String(), ""))
		}
		return out.String()
	}
	for _, u := range []*model.User{s.owner, s.member} {
		text, _ := s.view(u, kind, ask)
		fmt.Fprintln(&out, readAt.ReplaceAllString(text, ""))
	}
	return out.String()
}

// readAt is when the answer was made, and updated when an account was last
// changed, which hiding it does.
var (
	readAt  = regexp.MustCompile(`"(read_at|ledger_as_of)":"[^"]*",`)
	updated = regexp.MustCompile(`"updated_at":"[^"]*"`)
)

// apart shows where two answers begin to differ.
func apart(want, got string) string {
	at := 0
	for at < min(len(want), len(got)) && want[at] == got[at] {
		at++
	}
	cut := func(s string) string { return s[max(0, min(at, len(s))-60):min(len(s), at+160)] }
	return fmt.Sprintf("\n want …%s\n got  …%s", cut(want), cut(got))
}

func (s *shelf) view(as *model.User, view, input string) (string, bool) {
	s.Helper()
	args := map[string]any{}
	if view != "" {
		args = map[string]any{"view": view, "input": json.RawMessage(input)}
	}
	res, err := s.mcp[as.ID].CallTool(s.Context(), &mcp.CallToolParams{Name: "read", Arguments: args})
	s.ok(err)
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// TestHiddenAccount_EveryReadIsClassified fails when somebody adds a way to
// read without saying what it does with a hidden account.
func TestHiddenAccount_EveryReadIsClassified(t *testing.T) {
	s := newShelf(t)
	routes := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(dumpRoutes(router.New(config.Config{SessionSecret: "x"}, s.db))), "\n") {
		line = strings.Replace(line, " /api/v1", " ", 1)
		if strings.HasPrefix(line, "GET ") || strings.HasSuffix(line, "/preview") {
			routes[line] = true
		}
	}
	text, _ := s.view(s.owner, "", "")
	var list struct{ Data []struct{ View string } }
	s.ok(json.Unmarshal([]byte(text), &list))
	views := map[string]bool{}
	for _, v := range list.Data {
		views[v.View] = true
	}
	for name, known := range map[string]struct {
		found map[string]bool
		table map[string]read
	}{"route": {routes, restReads}, "MCP view": {views, mcpReads}} {
		if len(known.found) == 0 {
			t.Errorf("found no %s", name)
		}
		for _, k := range slices.Sorted(maps.Keys(known.found)) {
			if v, ok := known.table[k]; !ok || len(v.asks)+len(v.fixed)+len(v.names) == 0 && v.except == "" {
				t.Errorf("%s %s: say in this file how it treats a hidden account", name, k)
			}
		}
		for k := range known.table {
			if !known.found[k] {
				t.Errorf("%s %s is gone", name, k)
			}
		}
	}
}

// TestHiddenAccount_ReadsAsIfItNeverExisted compares every read of a book with
// two hidden accounts with the same book before they were added.
func TestHiddenAccount_ReadsAsIfItNeverExisted(t *testing.T) {
	s := newShelf(t)
	each := func(do func(kind string, r read)) {
		for _, table := range []map[string]read{restReads, mcpReads} {
			for _, kind := range slices.Sorted(maps.Keys(table)) {
				do(kind, table[kind])
			}
		}
	}
	never, shown := map[string]string{}, map[string]string{}
	each(func(kind string, r read) {
		for _, ask := range slices.Concat(r.asks, r.fixed) {
			never[kind+ask] = s.answer(kind, ask, false)
		}
	})
	s.addAccounts()
	each(func(kind string, r read) {
		for _, ask := range slices.Concat(r.asks, r.fixed, r.names) {
			shown[kind+ask] = s.answer(kind, ask, false)
		}
		for _, ask := range r.asks {
			if shown[kind+ask] == never[kind+ask] {
				t.Errorf("%s %s: the accounts change nothing here, so the test proves nothing", kind, ask)
			}
		}
		for _, ask := range r.fixed {
			if shown[kind+ask] != never[kind+ask] {
				t.Errorf("%s %s: the accounts change this%s", kind, ask, apart(never[kind+ask], shown[kind+ask]))
			}
		}
		for _, ask := range r.names {
			if kind != "bank.current" && shown[kind+ask] == s.answer(kind, ask, true) {
				t.Errorf("%s %s: finds nothing while the account is shown, so the test proves nothing", kind, ask)
			}
		}
	})

	s.hide("xcard", true)
	s.hide("xportfolio", true)
	each(func(kind string, r read) {
		for _, ask := range slices.Concat(r.asks, r.fixed) {
			if got := s.answer(kind, ask, false); got != never[kind+ask] {
				t.Errorf("%s %s: not as if the accounts never existed%s", kind, ask, apart(never[kind+ask], got))
			}
		}
		for _, ask := range r.names {
			if got, want := s.answer(kind, ask, false), s.answer(kind, ask, true); got != want {
				t.Errorf("%s %s: not as an unknown one%s", kind, ask, apart(want, got))
			}
		}
	})

	s.hide("xcard", false)
	s.hide("xportfolio", false)
	each(func(kind string, r read) {
		for _, ask := range slices.Concat(r.asks, r.fixed, r.names) {
			want, got := updated.ReplaceAllString(shown[kind+ask], ""), updated.ReplaceAllString(s.answer(kind, ask, false), "")
			if got != want {
				t.Errorf("%s %s: not as before it was hidden%s", kind, ask, apart(want, got))
			}
		}
	})
}

// TestHiddenAccount_ListedOnlyToShowItAgain covers the places that do speak of
// a hidden account, to its owner alone and without an amount.
func TestHiddenAccount_ListedOnlyToShowItAgain(t *testing.T) {
	s := newShelf(t)
	s.addAccounts()
	card, portfolio := s.id("xcard"), s.id("xportfolio")
	s.hide("xcard", true)
	s.hide("xportfolio", true)
	want := []string{
		fmt.Sprintf(`{"id":%d,"name":"Second card","institution_slug":"sample","account_type":"credit_card","last_four":null,"plaid_item_id":%q,"is_active":false,"syncing":true}`, card, s.ids["connection"]),
		fmt.Sprintf(`{"id":%d,"name":"Second portfolio","institution_slug":"sample","account_type":"investment","last_four":null,"plaid_item_id":null,"is_active":false,"syncing":false}`, portfolio),
	}
	for who, answer := range map[string]string{
		"REST": s.do(s.owner, "GET", "/accounts?is_active=false", "").Body.String(),
		"MCP":  first(s.view(s.owner, "accounts", `{"is_active":false}`)),
	} {
		var out struct{ Data []json.RawMessage }
		s.ok(json.Unmarshal([]byte(answer), &out))
		var rows []string
		for _, row := range out.Data {
			rows = append(rows, string(row))
		}
		slices.Sort(rows)
		if !slices.Equal(rows, want) {
			t.Errorf("%s lists %v\nwant %v", who, rows, want)
		}
	}
	for _, answer := range []string{s.do(s.member, "GET", "/accounts?is_active=false", "").Body.String(), first(s.view(s.member, "accounts", `{"is_active":false}`))} {
		if strings.Contains(answer, "Second") {
			t.Errorf("another member reads %s", answer)
		}
	}
	if res := s.do(s.member, "PATCH", fmt.Sprintf("/accounts/%d", card), `{"is_active":true}`); res.Code != http.StatusNotFound {
		t.Errorf("another member shows it: %d %s", res.Code, res.Body)
	}

	t.Run("a goal and a rule stay linked to it", func(t *testing.T) {
		goal := put(s, "", model.SavingsGoal{UserID: &s.owner.ID, Name: "Boat", TargetAmount: decimal.NewFromInt(9), AccountID: &portfolio})
		rule := put(s, "", model.CategorizationRule{UserID: s.owner.ID, Pattern: "ferry", MatchType: "contains", CategoryID: new(s.id("food")), AccountID: &card, IsActive: true})
		for path, body := range map[string]string{
			fmt.Sprintf("/savings-goals/%d", goal.ID):        fmt.Sprintf(`{"name":"Sailing boat","account_id":%d}`, portfolio),
			fmt.Sprintf("/categorization-rules/%d", rule.ID): fmt.Sprintf(`{"pattern":"ferries","account_id":%d}`, card),
		} {
			if res := s.do(s.owner, "PATCH", path, body); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"account_id":`+strings.TrimSuffix(strings.Split(body, `"account_id":`)[1], "}")) {
				t.Errorf("%s: %d %s", path, res.Code, res.Body)
			}
		}
	})
	t.Run("the change tool shows it, and undo hides it again", func(t *testing.T) {
		call := func(tool, input string) string {
			res, err := s.mcp[s.owner.ID].CallTool(s.Context(), &mcp.CallToolParams{Name: tool, Arguments: json.RawMessage(input)})
			s.ok(err)
			text := res.Content[0].(*mcp.TextContent).Text
			if res.IsError {
				t.Fatalf("%s: %s", tool, text)
			}
			return text
		}
		shown := func() bool {
			return s.do(s.owner, "GET", fmt.Sprintf("/accounts/%d", card), "").Code == http.StatusOK
		}
		var made struct {
			Receipt int64 `json:"receipt_id"`
		}
		s.ok(json.Unmarshal([]byte(call("change", fmt.Sprintf(`{"edits":[{"table":"accounts","action":"update","id":%d,"fields":{"is_active":true}}]}`, card))), &made))
		if !shown() {
			t.Error("it is still hidden")
		}
		call("undo", fmt.Sprintf(`{"receipt_id":%d}`, made.Receipt))
		if shown() {
			t.Error("undo left it shown")
		}
	})
}

func first(text string, _ bool) string { return text }
